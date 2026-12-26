package app

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"omniforge/internal/core/apperr"
	"omniforge/internal/core/avb"
	"omniforge/internal/core/bootimg"
	"omniforge/internal/core/debloat"
	"omniforge/internal/core/executil"
	"omniforge/internal/core/porting"
	"omniforge/internal/core/superimage"
	"omniforge/internal/core/sysinfo"
	"omniforge/internal/core/taskqueue"
)

// ValidatePortingBoard checks configuration completeness before running a board (non-blocking).
func (s *Service) ValidatePortingBoard(boardID string) Response[[]porting.ValidationIssue] {
	s.workspaceMu.RLock()
	defer s.workspaceMu.RUnlock()
	if s.portingStore == nil {
		return errResp[[]porting.ValidationIssue](s.logger, "porting", apperr.New(apperr.CodeInternalError, "移植看板存储未初始化。", ""))
	}
	board, err := s.portingStore.Get(boardID)
	if err != nil {
		return errResp[[]porting.ValidationIssue](s.logger, "porting", err)
	}
	return okResp(porting.ValidateBoardBeforeRun(board))
}

// ScanPortingVintf scans etc/vintf/*.xml differences between donorRoot and baseRoot.
func (s *Service) ScanPortingVintf(donorRoot, baseRoot string) Response[porting.VintfDiffReport] {
	if strings.TrimSpace(donorRoot) == "" && strings.TrimSpace(baseRoot) == "" {
		return errResp[porting.VintfDiffReport](s.logger, "porting", apperr.New(apperr.CodeInvalidPath, "请先指定供体或底包解包目录后再扫描 VINTF 差异。", ""))
	}
	rep := porting.ScanVintfDiff(donorRoot, baseRoot)
	return okResp(rep)
}

// ScanPortingFstab reuses bootimg.ScanFstabFiles for the fstab alignment card.
func (s *Service) ScanPortingFstab(rootDir string) Response[[]bootimg.FstabFileInfo] {
	if strings.TrimSpace(rootDir) == "" {
		return errResp[[]bootimg.FstabFileInfo](s.logger, "porting", apperr.New(apperr.CodeInvalidPath, "请先指定要扫描 fstab 的解包目录。", ""))
	}
	files, err := bootimg.ScanFstabFiles(rootDir)
	if err != nil {
		return errResp[[]bootimg.FstabFileInfo](s.logger, "porting", err)
	}
	return okResp(files)
}

// ListPortingSnapshots lists pre-card snapshots recorded for boardID.
func (s *Service) ListPortingSnapshots(boardID string) Response[[]porting.SnapshotManifest] {
	if s.portingSnaps == nil {
		return okResp([]porting.SnapshotManifest{})
	}
	list, err := s.portingSnaps.List(boardID)
	if err != nil {
		return errResp[[]porting.SnapshotManifest](s.logger, "porting", err)
	}
	return okResp(list)
}

// RollbackPortingSnapshot reverts all worktree files touched by snapshotID without deleting user external files.
func (s *Service) RollbackPortingSnapshot(boardID, snapshotID string) Response[porting.Board] {
	s.workspaceMu.Lock()
	defer s.workspaceMu.Unlock()
	if s.portingSnaps == nil || s.portingStore == nil {
		return errResp[porting.Board](s.logger, "porting", apperr.New(apperr.CodeInternalError, "移植快照服务未初始化。", ""))
	}
	manifest, err := s.portingSnaps.Restore(boardID, snapshotID)
	if err != nil {
		return errResp[porting.Board](s.logger, "porting", err)
	}
	board, err := s.portingStore.Get(boardID)
	if err != nil {
		return errResp[porting.Board](s.logger, "porting", err)
	}
	for i := range board.Cards {
		if board.Cards[i].SnapshotID == snapshotID {
			board.Cards[i].Status = porting.StatusConfigured
			board.Cards[i].Subtitle = fmt.Sprintf("已回滚到执行前状态（%s）", manifest.RestoredAt)
		}
	}
	saved, err := s.portingStore.Save(board)
	if err != nil {
		return errResp[porting.Board](s.logger, "porting", err)
	}
	s.logger.Info("porting", fmt.Sprintf("已回滚移植卡片快照：%s（%d 项文件）", manifest.CardTitle, len(manifest.Entries)), snapshotID)
	s.emitEvent("porting:updated", saved)
	return okResp(saved)
}

// RollbackPortingSingleFile reverts a single file within a card's snapshot (File Patch single-item rollback).
func (s *Service) RollbackPortingSingleFile(boardID, snapshotID, targetPath string) Response[bool] {
	s.workspaceMu.Lock()
	defer s.workspaceMu.Unlock()
	if s.portingSnaps == nil {
		return errResp[bool](s.logger, "porting", apperr.New(apperr.CodeInternalError, "移植快照服务未初始化。", ""))
	}
	if err := s.portingSnaps.RestoreSingleFile(boardID, snapshotID, targetPath); err != nil {
		return errResp[bool](s.logger, "porting", err)
	}
	s.logger.Info("porting", "已回滚单个补丁文件", targetPath)
	return okResp(true)
}

// RunPortingCard executes ONE card asynchronously and emits live porting:updated events.
func (s *Service) RunPortingCard(boardID, cardID string) Response[string] {
	return s.submitPortingExecution(boardID, cardID, true)
}

// RunPortingBoard executes enabled cards sequentially in ColumnOrder × intra-column order.
// When startFromCardID is non-empty, execution resumes from that card (e.g. after fixing a failed step).
// On failure, execution stops immediately at that card and marks it failed without running subsequent cards.
func (s *Service) RunPortingBoard(boardID, startFromCardID string) Response[string] {
	return s.submitPortingExecution(boardID, startFromCardID, false)
}

func (s *Service) submitPortingExecution(boardID, targetCardID string, singleOnly bool) Response[string] {
	s.workspaceMu.RLock()
	if s.portingStore == nil {
		s.workspaceMu.RUnlock()
		return errResp[string](s.logger, "porting", apperr.New(apperr.CodeInternalError, "移植看板存储未初始化。", ""))
	}
	board, err := s.portingStore.Get(boardID)
	s.workspaceMu.RUnlock()
	if err != nil {
		return errResp[string](s.logger, "porting", err)
	}

	preOrdered := board.ExecutionOrder()
	var prePlan []porting.Card
	if singleOnly {
		for _, c := range preOrdered {
			if c.ID == targetCardID {
				prePlan = append(prePlan, c)
				break
			}
		}
		if len(prePlan) == 0 {
			return errResp[string](s.logger, "porting", apperr.New(apperr.CodeFileNotFound, "找不到指定的移植卡片。", targetCardID))
		}
	} else {
		started := strings.TrimSpace(targetCardID) == ""
		for _, c := range preOrdered {
			if !started {
				if c.ID == targetCardID {
					started = true
				} else {
					continue
				}
			}
			if c.Enabled {
				prePlan = append(prePlan, c)
			}
		}
		if len(prePlan) == 0 {
			return errResp[string](s.logger, "porting", apperr.New(apperr.CodeInvalidPath, "当前看板没有任何可执行的启用卡片，请先添加并配置步骤卡片。", boardID))
		}
	}

	title := fmt.Sprintf("执行移植看板 · %s", board.Name)
	if singleOnly {
		for _, c := range board.Cards {
			if c.ID == targetCardID {
				title = fmt.Sprintf("单步执行 · %s", c.Title)
				break
			}
		}
	}

	taskID, err := s.queue.Submit("porting_run", title, func(ctx context.Context, rep taskqueue.Reporter) (any, error) {
		b, gErr := s.portingStore.Get(boardID)
		if gErr != nil {
			return nil, gErr
		}
		ordered := b.ExecutionOrder()
		var plan []porting.Card
		if singleOnly {
			for _, c := range ordered {
				if c.ID == targetCardID {
					plan = append(plan, c)
					break
				}
			}
			if len(plan) == 0 {
				return nil, apperr.New(apperr.CodeFileNotFound, "找不到指定的移植卡片。", targetCardID)
			}
		} else {
			started := strings.TrimSpace(targetCardID) == ""
			for _, c := range ordered {
				if !started {
					if c.ID == targetCardID {
						started = true
					} else {
						continue
					}
				}
				if c.Enabled {
					plan = append(plan, c)
				}
			}
			if len(plan) == 0 {
				return nil, apperr.New(apperr.CodeInvalidPath, "当前没有可执行的启用卡片。", boardID)
			}
		}

		b.RunState = &porting.BoardRunState{
			Running:      true,
			TotalEnabled: len(plan),
			LastRunAt:    time.Now().Format("2006-01-02 15:04:05"),
		}
		// Merge-on-save under workspaceMu so concurrent user edits to other cards while running
		// are never overwritten by the runner goroutine.
		persistBoard := func(updatedCardID string) {
			s.workspaceMu.Lock()
			latest, gErr := s.portingStore.Get(boardID)
			if gErr != nil {
				latest = b
			}
			latest.RunState = b.RunState
			if b.SuperBudgetBytes > 0 {
				latest.SuperBudgetBytes = b.SuperBudgetBytes
			}
			if b.SuperUsedBytes > 0 {
				latest.SuperUsedBytes = b.SuperUsedBytes
			}
			if updatedCardID != "" {
				for _, src := range b.Cards {
					if src.ID == updatedCardID {
						for i := range latest.Cards {
							if latest.Cards[i].ID == updatedCardID {
								latest.Cards[i] = src
								break
							}
						}
						break
					}
				}
			}
			saved, sErr := s.portingStore.Save(latest)
			s.workspaceMu.Unlock()
			if sErr == nil {
				b = saved
				s.emitEvent("porting:updated", saved)
			}
		}
		persistBoard("")

		findIdx := func(id string) int {
			for i := range b.Cards {
				if b.Cards[i].ID == id {
					return i
				}
			}
			return -1
		}

		for stepIdx, card := range plan {
			if err := ctx.Err(); err != nil {
				b.RunState.Running = false
				b.RunState.CurrentCardID = ""
				b.RunState.LastMessage = "任务已取消"
				persistBoard("")
				return b, err
			}
			// Reload latest card config before executing so edits made to upcoming cards take effect.
			s.workspaceMu.RLock()
			if fresh, fErr := s.portingStore.Get(boardID); fErr == nil {
				b.Cards = fresh.Cards
			}
			s.workspaceMu.RUnlock()

			cIdx := findIdx(card.ID)
			if cIdx < 0 {
				continue
			}

			pct := float64(stepIdx) / float64(len(plan)) * 100.0
			rep.Report(pct, fmt.Sprintf("[%d/%d] 正在执行：%s", stepIdx+1, len(plan), b.Cards[cIdx].Title))
			startedAt := time.Now()
			b.Cards[cIdx].Status = porting.StatusRunning
			b.RunState.CurrentCardID = b.Cards[cIdx].ID
			b.RunState.FailedCardID = ""
			persistBoard(b.Cards[cIdx].ID)

			summary, snapID, runErr := s.executeSinglePortingCard(ctx, &b, &b.Cards[cIdx], rep)
			elapsed := time.Since(startedAt).Milliseconds()
			finishedStr := time.Now().Format("2006-01-02 15:04:05")

			if runErr != nil {
				ae := apperr.AsError(runErr)
				b.Cards[cIdx].Status = porting.StatusFailed
				b.Cards[cIdx].Subtitle = "失败：" + ae.UserMessage
				b.Cards[cIdx].LastRun = &porting.CardRunSummary{
					StartedAt:    startedAt.Format("2006-01-02 15:04:05"),
					FinishedAt:   finishedStr,
					ElapsedMs:    elapsed,
					ErrorCode:    ae.Code,
					ErrorMessage: ae.UserMessage,
				}
				if snapID != "" {
					b.Cards[cIdx].SnapshotID = snapID
				}
				b.RunState.Running = false
				b.RunState.CurrentCardID = ""
				b.RunState.FailedCardID = b.Cards[cIdx].ID
				b.RunState.LastMessage = fmt.Sprintf("在「%s」停止：%s", b.Cards[cIdx].Title, ae.UserMessage)
				persistBoard(b.Cards[cIdx].ID)
				return nil, runErr
			}

			b.Cards[cIdx].Status = porting.StatusSucceeded
			if summary.Summary != "" {
				b.Cards[cIdx].Subtitle = summary.Summary
			}
			summary.StartedAt = startedAt.Format("2006-01-02 15:04:05")
			summary.FinishedAt = finishedStr
			summary.ElapsedMs = elapsed
			b.Cards[cIdx].LastRun = &summary
			if snapID != "" {
				b.Cards[cIdx].SnapshotID = snapID
			}
			b.RunState.CompletedCount = stepIdx + 1
			persistBoard(b.Cards[cIdx].ID)
		}

		b.RunState.Running = false
		b.RunState.CurrentCardID = ""
		b.RunState.LastMessage = fmt.Sprintf("已完成 %d 张卡片", len(plan))
		persistBoard("")
		rep.Report(100, fmt.Sprintf("移植看板执行完成（%d 张卡）", len(plan)))
		return b, nil
	})
	if err != nil {
		return errResp[string](s.logger, "porting", err)
	}
	return okResp(taskID)
}

func (s *Service) executeSinglePortingCard(
	ctx context.Context,
	board *porting.Board,
	card *porting.Card,
	rep taskqueue.Reporter,
) (porting.CardRunSummary, string, error) {
	if card.Config == nil {
		card.Config = map[string]any{}
	}
	donorRoot, baseRoot := resolveBoardRoots(board)
	targetWorkTree := strings.TrimSpace(cfgStr(card.Config, "targetRoot"))
	if targetWorkTree == "" {
		targetWorkTree = firstNonEmptyStr(baseRoot, donorRoot)
	}

	switch card.Type {
	case porting.CardInputDonor, porting.CardInputBase, porting.CardInputGSI, porting.CardInputProject:
		src := strings.TrimSpace(cfgStr(card.Config, "sourcePath"))
		if src == "" {
			return porting.CardRunSummary{}, "", apperr.New(apperr.CodeInvalidPath, fmt.Sprintf("卡片「%s」尚未选择输入包或目录。", card.Title), card.ID)
		}
		role := cfgStr(card.Config, "role")
		if role == "" {
			if card.Type == porting.CardInputBase {
				role = "base"
			} else if card.Type == porting.CardInputGSI {
				role = "gsi"
			} else {
				role = "donor"
			}
		}
		insp, err := porting.InspectInputSource(ctx, src, role)
		if err != nil {
			return porting.CardRunSummary{}, "", err
		}
		card.Config["inspection"] = insp
		if insp.Kind == "directory" {
			card.Config["unpackedRoot"] = insp.SourcePath
		}
		if role == "base" && insp.SuperBudgetBytes > 0 {
			board.SuperBudgetBytes = insp.SuperBudgetBytes
		}
		return porting.CardRunSummary{
			Summary: fmt.Sprintf("已校验 %s（%d 个分区）", insp.PackageName, insp.PartitionCount),
		}, "", nil

	case porting.CardInputExternal:
		files, _ := card.Config["files"].([]any)
		if len(files) == 0 {
			files, _ = card.Config["externalFiles"].([]any)
		}
		if len(files) == 0 {
			return porting.CardRunSummary{}, "", apperr.New(apperr.CodeInvalidPath, "外部文件卡片尚未添加任何文件，请先添加外部文件或关闭此卡开关。", card.ID)
		}
		var snap *porting.SnapshotManifest
		var changed []string
		for _, item := range files {
			m, ok := item.(map[string]any)
			if !ok {
				continue
			}
			p := strings.TrimSpace(cfgStr(m, "path"))
			if p == "" {
				return porting.CardRunSummary{}, "", apperr.New(apperr.CodeInvalidPath, "外部文件列表存在未选择本地路径的条目，请先重选文件。", card.ID)
			}
			st, err := os.Stat(p)
			if err != nil {
				return porting.CardRunSummary{}, "", apperr.Wrap(apperr.CodeFileNotFound, fmt.Sprintf("外部文件不存在：%s", p), p, err)
			}
			tgt := strings.TrimSpace(cfgStr(m, "target"))
			if tgt == "" || st.IsDir() {
				continue
			}
			if targetWorkTree == "" {
				return porting.CardRunSummary{}, "", apperr.New(apperr.CodeInvalidPath, fmt.Sprintf("外部文件「%s」指定了目标路径 %s，但当前看板尚无已解包目标工作树。", filepath.Base(p), tgt), card.ID)
			}
			rel := strings.TrimLeft(strings.ReplaceAll(tgt, "\\", "/"), "/")
			if strings.Contains(rel, "..") {
				return porting.CardRunSummary{}, "", apperr.New(apperr.CodeInvalidPath, fmt.Sprintf("外部文件目标路径不允许路径穿越：%s", tgt), tgt)
			}
			dst := filepath.Join(filepath.Clean(targetWorkTree), filepath.FromSlash(rel))
			if strings.HasSuffix(tgt, "/") || strings.HasSuffix(tgt, `\`) {
				dst = filepath.Join(dst, filepath.Base(p))
			} else if dstSt, dErr := os.Stat(dst); dErr == nil && dstSt.IsDir() {
				dst = filepath.Join(dst, filepath.Base(p))
			}
			if snap == nil {
				snap = s.portingSnaps.Begin(board.ID, card.ID, card.Title)
			}
			if err := s.portingSnaps.RecordBeforeWrite(snap, dst); err != nil {
				return porting.CardRunSummary{}, "", err
			}
			if err := copyFilePorting(p, dst); err != nil {
				return porting.CardRunSummary{}, "", apperr.Wrap(apperr.CodeStateSaveFailed, fmt.Sprintf("复制外部文件到 %s 失败。", rel), dst, err)
			}
			changed = append(changed, dst)
		}
		if snap != nil && len(changed) > 0 {
			snap.Summary = fmt.Sprintf("已校验 %d 个外部文件并写入 %d 个目标文件", len(files), len(changed))
			_ = s.portingSnaps.Commit(snap)
			return porting.CardRunSummary{Summary: snap.Summary, ChangedFiles: changed}, snap.ID, nil
		}
		return porting.CardRunSummary{Summary: fmt.Sprintf("已校验 %d 个外部文件就绪", len(files))}, "", nil

	case porting.CardDecisionPartitions:
		var rows []porting.PartitionDecisionRow
		if err := decodeConfigField(card.Config["rows"], &rows); err != nil || len(rows) == 0 {
			// Auto-compute default partition plan if user runs a template without manually clicking scan first
			plan := porting.BuildPartitionDecisionPlan(
				inspectBoardSide(ctx, board, "donor"),
				inspectBoardSide(ctx, board, "base"),
				inspectBoardSide(ctx, board, "gsi"),
				board.PortType,
			)
			rows = plan.Rows
			card.Config["rows"] = rows
			board.SuperBudgetBytes = plan.SuperBudgetBytes
			board.SuperUsedBytes = plan.SuperUsedBytes
		}
		if len(rows) == 0 {
			return porting.CardRunSummary{}, "", apperr.New(apperr.CodeInvalidPath, "尚未导入包含有效分区的供体包、底包或 GSI，无法执行分区取舍。", card.ID)
		}
		donorCnt, baseCnt := 0, 0
		for _, r := range rows {
			if r.Action == "donor" {
				donorCnt++
			} else if r.Action == "base" {
				baseCnt++
			}
		}
		return porting.CardRunSummary{
			Summary: fmt.Sprintf("分区策略已锁定：%d 分区（供体 %d · 目标 %d）", len(rows), donorCnt, baseCnt),
		}, "", nil

	case porting.CardDecisionProps:
		propDonor := firstNonEmptyStr(cfgStr(card.Config, "donorRoot"), donorRoot)
		propBase := firstNonEmptyStr(cfgStr(card.Config, "baseRoot"), baseRoot)
		propTarget := firstNonEmptyStr(targetWorkTree, propBase, propDonor)
		var items []porting.PropDiffItem
		_ = decodeConfigField(card.Config["items"], &items)
		if len(items) == 0 {
			if propDonor == "" && propBase == "" {
				return porting.CardRunSummary{}, "", apperr.New(apperr.CodeInvalidPath, "Prop 合并卡片缺少供体或目标已解包工程目录，请先导入并解包固件。", card.ID)
			}
			pr, err := porting.CompareProps(propDonor, propBase)
			if err != nil {
				return porting.CardRunSummary{}, "", err
			}
			items = pr.Items
			card.Config["groups"] = pr.Groups
			card.Config["items"] = items
		}
		if len(items) == 0 {
			return porting.CardRunSummary{}, "", apperr.New(apperr.CodeFileNotFound, "在指定工程目录中未扫描到任何 .prop 差异项，请确认已选择正确的已解包分区目录。", card.ID)
		}
		snap := s.portingSnaps.Begin(board.ID, card.ID, card.Title)
		changed, err := porting.ApplyPropDecisions(propTarget, items, s.portingSnaps, snap)
		if err != nil {
			return porting.CardRunSummary{}, "", err
		}
		snap.Summary = fmt.Sprintf("应用 %d 项 Prop 合并决策，改动 %d 个文件", len(items), len(changed))
		_ = s.portingSnaps.Commit(snap)
		return porting.CardRunSummary{
			Summary:      snap.Summary,
			ChangedFiles: changed,
		}, snap.ID, nil

	case porting.CardDecisionFeatures:
		featDonor := firstNonEmptyStr(cfgStr(card.Config, "donorRoot"), donorRoot)
		featBase := firstNonEmptyStr(cfgStr(card.Config, "baseRoot"), baseRoot)
		featTarget := firstNonEmptyStr(targetWorkTree, featBase, featDonor)
		var items []porting.FeatureDiffItem
		_ = decodeConfigField(card.Config["items"], &items)
		if len(items) == 0 {
			if featDonor == "" && featBase == "" {
				return porting.CardRunSummary{}, "", apperr.New(apperr.CodeInvalidPath, "特性开关卡片缺少供体或目标已解包工程目录，请先导入并解包固件。", card.ID)
			}
			fr, err := porting.CompareFeatures(featDonor, featBase)
			if err != nil {
				return porting.CardRunSummary{}, "", err
			}
			items = fr.Items
			card.Config["items"] = items
		}
		if len(items) == 0 {
			return porting.CardRunSummary{}, "", apperr.New(apperr.CodeFileNotFound, "在指定工程目录中未扫描到任何特性 XML 差异项，请确认已选择正确的已解包目录。", card.ID)
		}
		if featTarget == "" {
			return porting.CardRunSummary{}, "", apperr.New(apperr.CodeInvalidPath, "特性开关缺少目标已解包工作树目录，无法写回 XML 改动。", card.ID)
		}
		snap := s.portingSnaps.Begin(board.ID, card.ID, card.Title)
		changed, err := porting.ApplyFeatureDecisions(featDonor, featTarget, items, s.portingSnaps, snap)
		if err != nil {
			return porting.CardRunSummary{}, "", err
		}
		if len(changed) == 0 {
			return porting.CardRunSummary{Summary: fmt.Sprintf("特性开关已核对（%d 项，无 XML 变更）", len(items))}, "", nil
		}
		snap.Summary = fmt.Sprintf("已写回特性开关决策，改动 %d 个 XML 文件", len(changed))
		_ = s.portingSnaps.Commit(snap)
		return porting.CardRunSummary{Summary: snap.Summary, ChangedFiles: changed}, snap.ID, nil

	case porting.CardModifyFilePatch:
		var rules []porting.FilePatchRule
		_ = decodeConfigField(card.Config["rules"], &rules)
		if len(rules) == 0 {
			return porting.CardRunSummary{}, "", apperr.New(apperr.CodeInvalidPath, "文件补丁卡片尚未配置任何补丁规则，请先添加规则或关闭此卡开关。", card.ID)
		}
		snap := s.portingSnaps.Begin(board.ID, card.ID, card.Title)
		changed, err := porting.ApplyFilePatches(donorRoot, targetWorkTree, rules, s.portingSnaps, snap)
		if err != nil {
			return porting.CardRunSummary{}, "", err
		}
		snap.Summary = fmt.Sprintf("执行 %d 条文件补丁规则，改动 %d 个文件", len(rules), len(changed))
		_ = s.portingSnaps.Commit(snap)
		return porting.CardRunSummary{
			Summary:      snap.Summary,
			ChangedFiles: changed,
		}, snap.ID, nil

	case porting.CardModifyFstab:
		relPath := strings.TrimSpace(cfgStr(card.Config, "relPath"))
		rootDir := firstNonEmptyStr(cfgStr(card.Config, "rootDir"), targetWorkTree)
		if rootDir == "" {
			return porting.CardRunSummary{}, "", apperr.New(apperr.CodeInvalidPath, "fstab 对齐卡片未指定已解包目录，请先导入工程或在卡片详情中选择扫描目录。", card.ID)
		}
		if relPath == "" {
			// Auto-pick first fstab file if present
			if files, fErr := bootimg.ScanFstabFiles(rootDir); fErr == nil && len(files) > 0 {
				relPath = files[0].RelPath
				card.Config["relPath"] = relPath
			}
		}
		if relPath == "" {
			return porting.CardRunSummary{}, "", apperr.New(apperr.CodeFileNotFound, fmt.Sprintf("在目录「%s」中未找到任何 fstab 文件，无法执行修补。", rootDir), rootDir)
		}
		disableAvb := cfgBool(card.Config, "disableAvb", true)
		disableEnc := cfgBool(card.Config, "disableEnc", false)
		convertFrom, convertTo := "", ""
		switch cfgStr(card.Config, "convertFs") {
		case "erofs_to_ext4":
			convertFrom, convertTo = "erofs", "ext4"
		case "ext4_to_erofs":
			convertFrom, convertTo = "ext4", "erofs"
		}
		if !disableAvb && !disableEnc && convertFrom == "" {
			return porting.CardRunSummary{}, "", apperr.New(apperr.CodeInvalidPath, "请至少勾选一项 fstab 修补选项（移除 AVB / 强制加密 / 文件系统转换）。", card.ID)
		}
		snap := s.portingSnaps.Begin(board.ID, card.ID, card.Title)
		fullTarget := filepath.Join(rootDir, filepath.FromSlash(relPath))
		_ = s.portingSnaps.RecordBeforeWrite(snap, fullTarget)
		res, err := bootimg.PatchFstabFile(rootDir, relPath, bootimg.FstabPatchOptions{
			DisableAVB:        disableAvb,
			DisableEncryption: disableEnc,
			ConvertFsFrom:     convertFrom,
			ConvertFsTo:       convertTo,
		})
		if err != nil {
			return porting.CardRunSummary{}, "", err
		}
		snap.Summary = fmt.Sprintf("已修补 %s（改动 %d 行）", relPath, res.ChangedLines)
		_ = s.portingSnaps.Commit(snap)
		return porting.CardRunSummary{
			Summary:      snap.Summary,
			ChangedFiles: []string{fullTarget},
		}, snap.ID, nil

	case porting.CardModifyVintf:
		mergeHals := cfgBool(card.Config, "mergeMissingHals", true)
		relaxMatrix := cfgBool(card.Config, "relaxMatrix", false)
		if !mergeHals && !relaxMatrix {
			return porting.CardRunSummary{}, "", apperr.New(apperr.CodeInvalidPath, "VINTF 卡片未勾选任何处理选项，请至少勾选合并 HAL 或放宽 matrix。", card.ID)
		}
		if mergeHals && !relaxMatrix && donorRoot == "" {
			return porting.CardRunSummary{}, "", apperr.New(apperr.CodeInvalidPath, "合并供体 HAL 需要先在输入列提供供体已解包目录。", card.ID)
		}
		snap := s.portingSnaps.Begin(board.ID, card.ID, card.Title)
		changed, err := porting.ApplyVintfMerge(donorRoot, targetWorkTree, mergeHals, relaxMatrix, s.portingSnaps, snap)
		if err != nil {
			return porting.CardRunSummary{}, "", err
		}
		snap.Summary = fmt.Sprintf("VINTF 处理完成，更新 %d 个 XML 文件", len(changed))
		_ = s.portingSnaps.Commit(snap)
		return porting.CardRunSummary{
			Summary:      snap.Summary,
			ChangedFiles: changed,
		}, snap.ID, nil

	case porting.CardModifySELinux:
		permissive := cfgBool(card.Config, "permissive", false)
		policyFile := strings.TrimSpace(cfgStr(card.Config, "policyPatchPath"))
		if targetWorkTree == "" {
			return porting.CardRunSummary{}, "", apperr.New(apperr.CodeInvalidPath, "SELinux 配置卡片缺少目标已解包工作树目录，请先导入并解包固件。", card.ID)
		}
		if !permissive && policyFile == "" {
			return porting.CardRunSummary{}, "", apperr.New(apperr.CodeInvalidPath, "SELinux 卡片未开启 Permissive 且未导入策略补丁文件，请先配置或关闭此卡开关。", card.ID)
		}
		snap := s.portingSnaps.Begin(board.ID, card.ID, card.Title)
		var changed []string
		if permissive {
			cfgDst := filepath.Join(targetWorkTree, "etc", "selinux", "omniforge_selinux_mode.conf")
			_ = s.portingSnaps.RecordBeforeWrite(snap, cfgDst)
			if err := os.MkdirAll(filepath.Dir(cfgDst), 0o755); err != nil {
				return porting.CardRunSummary{}, "", err
			}
			if err := os.WriteFile(cfgDst, []byte("SELINUX=permissive\nANDROIDBOOT_CMDLINE_APPEND=androidboot.selinux=permissive\n"), 0o644); err != nil {
				return porting.CardRunSummary{}, "", err
			}
			changed = append(changed, cfgDst)
		}
		if policyFile != "" {
			dst := filepath.Join(targetWorkTree, "etc", "selinux", filepath.Base(policyFile))
			_ = s.portingSnaps.RecordBeforeWrite(snap, dst)
			raw, rErr := os.ReadFile(policyFile)
			if rErr != nil {
				return porting.CardRunSummary{}, "", apperr.Wrap(apperr.CodeFileNotFound, "找不到 SELinux 策略补丁文件。", policyFile, rErr)
			}
			if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
				return porting.CardRunSummary{}, "", err
			}
			if err := os.WriteFile(dst, raw, 0o644); err != nil {
				return porting.CardRunSummary{}, "", err
			}
			changed = append(changed, dst)
		}
		snap.Summary = fmt.Sprintf("SELinux 配置已应用（permissive=%v，文件 %d）", permissive, len(changed))
		_ = s.portingSnaps.Commit(snap)
		return porting.CardRunSummary{Summary: snap.Summary, ChangedFiles: changed}, snap.ID, nil

	case porting.CardModifyDebloat:
		wt := firstNonEmptyStr(cfgStr(card.Config, "workTree"), targetWorkTree)
		var targets []string
		_ = decodeConfigField(card.Config["targets"], &targets)
		if wt == "" {
			return porting.CardRunSummary{}, "", apperr.New(apperr.CodeInvalidPath, "应用精简卡片未选择分区工作树目录，请先导入工程或在卡片详情中指定目录。", card.ID)
		}
		if len(targets) == 0 {
			return porting.CardRunSummary{}, "", apperr.New(apperr.CodeInvalidPath, "应用精简卡片尚未填写任何待精简应用路径，请先配置清单或关闭此卡开关。", card.ID)
		}
		mode := firstNonEmptyStr(cfgStr(card.Config, "mode"), "module")
		partName := filepath.Base(wt)
		if mode == "remove" {
			snap := s.portingSnaps.Begin(board.ID, card.ID, card.Title)
			for _, rel := range targets {
				_ = s.portingSnaps.RecordBeforeWrite(snap, filepath.Join(wt, filepath.FromSlash(rel)))
			}
			rmRes, err := debloat.RemoveFromWorkTree(ctx, wt, partName, targets)
			if err != nil {
				return porting.CardRunSummary{}, "", err
			}
			snap.Summary = fmt.Sprintf("已直接移除 %d 个预装应用目录", rmRes.RemovedCount)
			_ = s.portingSnaps.Commit(snap)
			return porting.CardRunSummary{Summary: snap.Summary}, snap.ID, nil
		}
		scanRes, selectedApps, err := debloat.SelectApps(ctx, wt, partName, targets)
		if err != nil {
			return porting.CardRunSummary{}, "", err
		}
		outZip := filepath.Join(s.settingsMgr.Get().Paths.ProjectsDir, "porting-outputs", sanitizeDirToken(board.Name, "port"), "debloat-module.zip")
		uniqZip, _, err := sysinfo.ResolveUniqueOutputPath(outZip)
		if err != nil {
			return porting.CardRunSummary{}, "", err
		}
		modRes, err := debloat.BuildModuleZIP(ctx, scanRes, selectedApps, uniqZip)
		if err != nil {
			return porting.CardRunSummary{}, "", err
		}
		return porting.CardRunSummary{
			Summary:     fmt.Sprintf("已生成无损精简模块（%d 项）", len(modRes.Apps)),
			OutputPaths: []string{modRes.ZipPath},
		}, "", nil

	case porting.CardModifyRoot:
		bootPath := strings.TrimSpace(cfgStr(card.Config, "bootPath"))
		payloadPath := strings.TrimSpace(cfgStr(card.Config, "payloadPath"))
		provider := firstNonEmptyStr(cfgStr(card.Config, "provider"), "magisk")
		if bootPath == "" || payloadPath == "" {
			return porting.CardRunSummary{}, "", apperr.New(apperr.CodeInvalidPath, "Root 注入卡片需要指定 boot/init_boot 镜像和 Root 载荷包。", card.ID)
		}
		outDir, _, err := sysinfo.ResolveUniqueOutputPath(filepath.Join(s.settingsMgr.Get().Paths.ProjectsDir, "porting-outputs", sanitizeDirToken(board.Name, "port"), "root"))
		if err != nil {
			return porting.CardRunSummary{}, "", err
		}
		if err := os.MkdirAll(outDir, 0o755); err != nil {
			return porting.CardRunSummary{}, "", err
		}
		injRes, err := bootimg.InjectRoot(ctx, bootimg.RootInjectRequest{
			Provider:         provider,
			InputImagePath:   bootPath,
			PayloadPath:      payloadPath,
			AuxLKMPath:       strings.TrimSpace(cfgStr(card.Config, "auxLkmPath")),
			KPToolsPath:      strings.TrimSpace(cfgStr(card.Config, "kpToolsPath")),
			SuperKey:         strings.TrimSpace(cfgStr(card.Config, "superKey")),
			OutputDir:        outDir,
			KeepVerity:       cfgBool(card.Config, "keepVerity", false),
			KeepForceEncrypt: cfgBool(card.Config, "keepForceEncrypt", false),
			PatchVBMetaFlag:  cfgBool(card.Config, "patchVbmetaFlag", false),
			RecoveryMode:     cfgBool(card.Config, "recoveryMode", false),
			PreserveSize:     cfgBool(card.Config, "preserveSize", true),
		}, s.runner)
		if err != nil {
			_ = os.RemoveAll(outDir)
			return porting.CardRunSummary{}, "", err
		}
		return porting.CardRunSummary{
			Summary:     fmt.Sprintf("Root 注入完成（%s -> %s）", provider, filepath.Base(injRes.OutputImagePath)),
			OutputPaths: []string{injRes.OutputImagePath},
		}, "", nil

	case porting.CardModifyScript:
		cmdStr := strings.TrimSpace(cfgStr(card.Config, "command"))
		if cmdStr == "" {
			return porting.CardRunSummary{}, "", apperr.New(apperr.CodeInvalidPath, "自定义命令不能为空。", card.ID)
		}
		workDir := firstNonEmptyStr(cfgStr(card.Config, "workDir"), targetWorkTree, s.settingsMgr.Get().Paths.ProjectsDir)
		res, err := s.runner.Run(ctx, executil.Request{
			BinaryPath:  "powershell.exe",
			Args:        []string{"-NoProfile", "-ExecutionPolicy", "Bypass", "-Command", cmdStr},
			WorkDir:     workDir,
			Timeout:     10 * time.Minute,
			OutputLimit: 65536,
		})
		if err != nil {
			return porting.CardRunSummary{}, "", apperr.Wrap(apperr.CodeToolNonZeroExit, fmt.Sprintf("自定义脚本退出异常：%s", res.CombinedOutput()), cmdStr, err)
		}
		return porting.CardRunSummary{
			Summary: fmt.Sprintf("自定义脚本执行完成（%d ms）", res.Elapsed.Milliseconds()),
		}, "", nil

	case porting.CardOutputSuper:
		superSrc := strings.TrimSpace(cfgStr(card.Config, "superSourcePath"))
		if superSrc == "" {
			superSrc = findBoardPartitionImage(board, "super", "base")
		}
		if superSrc == "" {
			return porting.CardRunSummary{}, "", apperr.New(apperr.CodeInvalidPath, "Super 重组需要指定目标底包 super.img（可在卡片详情手动选择，或在输入列选择含 super.img 的底包；若无需重组请关闭此卡开关）。", card.ID)
		}
		supImg, err := superimage.Open(ctx, superSrc, 0)
		if err != nil {
			return porting.CardRunSummary{}, "", err
		}
		defer supImg.Close()
		tools, err := s.tools.EnsurePartitionTools(s.settingsMgr.Get().Paths.ToolsWorkDir)
		if err != nil {
			return porting.CardRunSummary{}, "", err
		}
		// Match board's selected partition images against super.img logical partition names.
		selectedImgs := collectExportImagePaths(board, nil)
		replMap := make(map[string]string)
		for _, imgPath := range selectedImgs {
			pn := normalizePartToken(filepath.Base(imgPath))
			if pn != "" && pn != "super" {
				replMap[pn] = imgPath
			}
		}
		var replacements []superimage.Replacement
		for _, p := range supImg.Layout.Partitions {
			norm := normalizePartToken(p.Name)
			if rp, ok := replMap[norm]; ok {
				replacements = append(replacements, superimage.Replacement{Partition: p.Name, Path: rp})
			}
		}
		outDir, _, err := sysinfo.ResolveUniqueOutputPath(filepath.Join(s.settingsMgr.Get().Paths.ProjectsDir, "porting-outputs", sanitizeDirToken(board.Name, "port"), "super"))
		if err != nil {
			return porting.CardRunSummary{}, "", err
		}
		if err := os.MkdirAll(outDir, 0o755); err != nil {
			return porting.CardRunSummary{}, "", err
		}
		outPath := filepath.Join(outDir, "super.img")
		repackRes, err := supImg.RepackWithOptions(ctx, tools, s.runner, outPath, superimage.RepackOptions{
			Replacements:     replacements,
			OutputSparseMode: firstNonEmptyStr(cfgStr(card.Config, "sparseMode"), "keep"),
			AllowResize:      cfgBool(card.Config, "allowResize", true),
		}, rep.Report)
		if err != nil {
			_ = os.RemoveAll(outDir)
			return porting.CardRunSummary{}, "", err
		}
		return porting.CardRunSummary{
			Summary:     fmt.Sprintf("Super 重组完成（替换 %d 个逻辑分区，输出 %s）", len(replacements), sysinfo.FormatBytesHuman(uint64(max(int64(0), repackRes.SizeBytes)))),
			OutputPaths: []string{repackRes.ImagePath},
		}, "", nil

	case porting.CardOutputAVB:
		vbmetaSrc := strings.TrimSpace(cfgStr(card.Config, "sourcePath"))
		if vbmetaSrc == "" {
			vbmetaSrc = findBoardPartitionImage(board, "vbmeta", "base")
		}
		if vbmetaSrc == "" {
			return porting.CardRunSummary{}, "", apperr.New(apperr.CodeInvalidPath, "AVB 重签需要指定 vbmeta.img（可在卡片详情中选择，或确保底包包含 vbmeta.img；若不需要重签请关闭此卡开关）。", card.ID)
		}
		keyPath := strings.TrimSpace(cfgStr(card.Config, "keyPath"))
		keySHA := strings.TrimSpace(cfgStr(card.Config, "keySha256"))
		if keyPath == "" || keySHA == "" {
			if keys := s.ListAVBKeys(); keys.OK && len(keys.Data) > 0 {
				keyPath = keys.Data[0].Path
				keySHA = keys.Data[0].SHA256
			}
		}
		if keyPath == "" || keySHA == "" {
			return porting.CardRunSummary{}, "", apperr.New(apperr.CodeInvalidPath, "AVB 重签需要指定签名密钥（请先在「AVB 签名」页导入签名密钥，或在卡片详情中选择密钥）。", card.ID)
		}
		outDir, _, err := sysinfo.ResolveUniqueOutputPath(filepath.Join(s.settingsMgr.Get().Paths.ProjectsDir, "porting-outputs", sanitizeDirToken(board.Name, "port"), "avb"))
		if err != nil {
			return porting.CardRunSummary{}, "", err
		}
		if err := os.MkdirAll(outDir, 0o755); err != nil {
			return porting.CardRunSummary{}, "", err
		}
		outPath := filepath.Join(outDir, filepath.Base(vbmetaSrc))
		flagsStr := strings.TrimSpace(cfgStr(card.Config, "flags"))
		if flagsStr != "" && flagsStr != "keep" {
			fVal, pErr := strconv.ParseUint(flagsStr, 10, 32)
			if pErr != nil || fVal > uint64(avb.FlagDisableAll) {
				_ = os.RemoveAll(outDir)
				return porting.CardRunSummary{}, "", apperr.New(apperr.CodeAVBDescriptorFailed, fmt.Sprintf("无效的 AVB flags 值：%s（仅支持 keep / 0 / 1 / 2 / 3）。", flagsStr), card.ID)
			}
			_, err = avb.SignStandaloneWithFlags(ctx, vbmetaSrc, keyPath, keySHA, uint32(fVal), outPath, rep.Report)
		} else {
			_, err = avb.SignStandalone(ctx, vbmetaSrc, keyPath, keySHA, outPath, rep.Report)
		}
		if err != nil {
			_ = os.RemoveAll(outDir)
			return porting.CardRunSummary{}, "", err
		}
		return porting.CardRunSummary{
			Summary:     fmt.Sprintf("AVB 重签完成（%s，flags=%s）", filepath.Base(outPath), firstNonEmptyStr(flagsStr, "keep")),
			OutputPaths: []string{outPath},
		}, "", nil

	case porting.CardOutputExportFastboot, porting.CardOutputExportRecovery, porting.CardOutputExportDSU, porting.CardOutputExportImages:
		imgs := collectExportImagePaths(board, card)
		if len(imgs) == 0 {
			return porting.CardRunSummary{}, "", apperr.New(apperr.CodeInvalidPath, fmt.Sprintf("「%s」未找到可导出的 .img 分区镜像，请先在卡片详情中选择镜像或确保输入包含镜像。", card.Title), card.ID)
		}
		outRoot := firstNonEmptyStr(cfgStr(card.Config, "outputDir"), filepath.Join(s.settingsMgr.Get().Paths.ProjectsDir, "porting-outputs"))
		stem := sanitizeDirToken(board.Name, "omniforge-port")
		rep.Report(70, fmt.Sprintf("正在打包导出（%d 个镜像）…", len(imgs)))

		switch card.Type {
		case porting.CardOutputExportFastboot:
			outDir, err := porting.ExportFastbootFolder(imgs, filepath.Join(outRoot, stem+"-fastboot"), board.Name)
			if err != nil {
				return porting.CardRunSummary{}, "", err
			}
			return porting.CardRunSummary{Summary: fmt.Sprintf("已导出线刷包目录（%d 镜像）", len(imgs)), OutputPaths: []string{outDir}}, "", nil
		case porting.CardOutputExportRecovery:
			outZip, err := porting.ExportRecoveryZip(imgs, filepath.Join(outRoot, stem+"-recovery.zip"), board.Name)
			if err != nil {
				return porting.CardRunSummary{}, "", err
			}
			return porting.CardRunSummary{Summary: fmt.Sprintf("已导出卡刷包：%s", filepath.Base(outZip)), OutputPaths: []string{outZip}}, "", nil
		case porting.CardOutputExportDSU:
			outZip, err := porting.ExportDSUZip(imgs, filepath.Join(outRoot, stem+"-dsu.zip"))
			if err != nil {
				return porting.CardRunSummary{}, "", err
			}
			return porting.CardRunSummary{Summary: fmt.Sprintf("已导出 DSU 包：%s", filepath.Base(outZip)), OutputPaths: []string{outZip}}, "", nil
		default:
			expDir, _, err := sysinfo.ResolveUniqueOutputPath(filepath.Join(outRoot, stem+"-images"))
			if err != nil {
				return porting.CardRunSummary{}, "", err
			}
			if err := os.MkdirAll(expDir, 0o755); err != nil {
				return porting.CardRunSummary{}, "", err
			}
			var exported []string
			for _, img := range imgs {
				dst, _, uErr := sysinfo.ResolveUniqueOutputPath(filepath.Join(expDir, filepath.Base(img)))
				if uErr != nil {
					return porting.CardRunSummary{}, "", uErr
				}
				raw, rErr := os.ReadFile(img)
				if rErr != nil {
					return porting.CardRunSummary{}, "", rErr
				}
				if wErr := os.WriteFile(dst, raw, 0o644); wErr != nil {
					return porting.CardRunSummary{}, "", wErr
				}
				exported = append(exported, dst)
			}
			return porting.CardRunSummary{Summary: fmt.Sprintf("已导出 %d 个分区镜像到目录", len(exported)), OutputPaths: []string{expDir}}, "", nil
		}

	case porting.CardOutputReleaseNotes:
		hasContent := strings.TrimSpace(firstNonEmptyStr(cfgStr(card.Config, "donorModel"), board.DonorModel)) != "" ||
			strings.TrimSpace(firstNonEmptyStr(cfgStr(card.Config, "targetModel"), board.TargetModel)) != "" ||
			strings.TrimSpace(cfgStr(card.Config, "knownIssues")) != "" ||
			strings.TrimSpace(cfgStr(card.Config, "extraNotes")) != ""
		if !hasContent {
			var cl []porting.HardwareCheckItem
			_ = decodeConfigField(card.Config["checklist"], &cl)
			for _, it := range cl {
				if it.Status == "ok" || it.Status == "warn" || strings.TrimSpace(it.Note) != "" {
					hasContent = true
					break
				}
			}
		}
		if !hasContent {
			return porting.CardRunSummary{}, "", apperr.New(apperr.CodeInvalidPath, "发布说明卡片尚未填写供体/目标机型、已知问题或勾选任何硬件测试项，请先补充内容后再生成。", card.ID)
		}
		text := porting.RenderReleaseNotesMarkdown(*board, *card)
		card.Config["generatedText"] = text
		return porting.CardRunSummary{Summary: "发布说明文本已生成，可直接复制"}, "", nil
	}

	return porting.CardRunSummary{Summary: "步骤执行完成"}, "", nil
}

func resolveBoardRoots(b *porting.Board) (donorRoot, baseRoot string) {
	for _, c := range b.Cards {
		if !c.Enabled {
			continue
		}
		u := firstNonEmptyStr(cfgStr(c.Config, "unpackedRoot"), cfgStr(c.Config, "sourcePath"))
		if u == "" {
			continue
		}
		if st, err := os.Stat(u); err != nil || !st.IsDir() {
			continue
		}
		switch c.Type {
		case porting.CardInputDonor, porting.CardInputGSI:
			if donorRoot == "" {
				donorRoot = u
			}
		case porting.CardInputBase:
			if baseRoot == "" {
				baseRoot = u
			}
		case porting.CardInputProject:
			if cfgStr(c.Config, "role") == "base" {
				if baseRoot == "" {
					baseRoot = u
				}
			} else if donorRoot == "" {
				donorRoot = u
			}
		}
	}
	return donorRoot, baseRoot
}

func inspectBoardSide(ctx context.Context, b *porting.Board, role string) *porting.InputInspection {
	for _, c := range b.Cards {
		if !c.Enabled {
			continue
		}
		matches := (role == "donor" && c.Type == porting.CardInputDonor) ||
			(role == "base" && c.Type == porting.CardInputBase) ||
			(role == "gsi" && c.Type == porting.CardInputGSI)
		if !matches {
			continue
		}
		src := strings.TrimSpace(cfgStr(c.Config, "sourcePath"))
		if src == "" {
			continue
		}
		if insp, err := porting.InspectInputSource(ctx, src, role); err == nil {
			return &insp
		}
	}
	return nil
}

func normalizePartToken(fileName string) string {
	n := strings.ToLower(strings.TrimSpace(fileName))
	n = strings.TrimSuffix(n, ".img")
	n = strings.TrimSuffix(n, ".raw")
	n = strings.TrimSuffix(n, "_a")
	n = strings.TrimSuffix(n, "_b")
	return n
}

func copyFilePorting(src, dst string) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
		return err
	}
	out, err := os.OpenFile(dst, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o644)
	if err != nil {
		return err
	}
	_, cpErr := io.Copy(out, in)
	clErr := out.Close()
	if cpErr != nil {
		return cpErr
	}
	return clErr
}

func findBoardPartitionImage(board *porting.Board, targetPart, preferRole string) string {
	targetNorm := normalizePartToken(targetPart)
	var fallback string
	for _, c := range board.Cards {
		if !c.Enabled || !strings.HasPrefix(string(c.Type), "input_") {
			continue
		}
		isPreferred := (preferRole == "base" && c.Type == porting.CardInputBase) ||
			(preferRole == "donor" && (c.Type == porting.CardInputDonor || c.Type == porting.CardInputGSI))
		if src := strings.TrimSpace(cfgStr(c.Config, "sourcePath")); src != "" {
			if st, err := os.Stat(src); err == nil && !st.IsDir() && normalizePartToken(filepath.Base(src)) == targetNorm {
				if isPreferred {
					return src
				}
				if fallback == "" {
					fallback = src
				}
			}
		}
		var insp porting.InputInspection
		if err := decodeConfigField(c.Config["inspection"], &insp); err == nil {
			for _, p := range insp.Partitions {
				if p.ImagePath != "" && normalizePartToken(p.Name) == targetNorm {
					if st, err := os.Stat(p.ImagePath); err == nil && !st.IsDir() {
						if isPreferred {
							return p.ImagePath
						}
						if fallback == "" {
							fallback = p.ImagePath
						}
					}
				}
			}
		}
	}
	return fallback
}

func collectExportImagePaths(board *porting.Board, card *porting.Card) []string {
	// 1. Explicit per-card image list always takes priority if configured.
	if card != nil {
		var explicit []string
		seenPart := make(map[string]bool)
		if rawList, ok := card.Config["imagePaths"].([]any); ok {
			for _, v := range rawList {
				if p := strings.TrimSpace(fmt.Sprint(v)); p != "" {
					if st, err := os.Stat(p); err == nil && !st.IsDir() {
						pn := normalizePartToken(filepath.Base(p))
						if pn != "" && seenPart[pn] {
							continue
						}
						if pn != "" {
							seenPart[pn] = true
						}
						explicit = append(explicit, p)
					}
				}
			}
		}
		if len(explicit) > 0 {
			return explicit
		}
	}

	// 2. Collect upstream produced images from Modify/Output cards (super / vbmeta / patched boot) first.
	byPart := make(map[string]string)
	var order []string
	putImg := func(part, imgPath string, overwrite bool) {
		if part == "" || imgPath == "" {
			return
		}
		st, err := os.Stat(imgPath)
		if err != nil || st.IsDir() {
			return
		}
		if _, exists := byPart[part]; !exists {
			order = append(order, part)
			byPart[part] = imgPath
		} else if overwrite {
			byPart[part] = imgPath
		}
	}

	for _, c := range board.Cards {
		if !c.Enabled || c.LastRun == nil {
			continue
		}
		if c.Type == porting.CardOutputSuper || c.Type == porting.CardOutputAVB || c.Type == porting.CardModifyRoot {
			for _, outP := range c.LastRun.OutputPaths {
				if strings.HasSuffix(strings.ToLower(outP), ".img") {
					putImg(normalizePartToken(filepath.Base(outP)), outP, true)
				}
			}
		}
	}

	// 3. Build donor and base image maps from enabled input cards.
	donorImgs := make(map[string]string)
	baseImgs := make(map[string]string)
	var inputOrder []string
	recordInput := func(target map[string]string, part, imgPath string) {
		if part == "" || imgPath == "" {
			return
		}
		if st, err := os.Stat(imgPath); err != nil || st.IsDir() {
			return
		}
		if _, ok := target[part]; !ok {
			target[part] = imgPath
			inputOrder = append(inputOrder, part)
		}
	}

	for _, c := range board.Cards {
		if !c.Enabled || !strings.HasPrefix(string(c.Type), "input_") {
			continue
		}
		isBase := c.Type == porting.CardInputBase || (c.Type == porting.CardInputProject && cfgStr(c.Config, "role") == "base")
		destMap := donorImgs
		if isBase {
			destMap = baseImgs
		}
		var insp porting.InputInspection
		if err := decodeConfigField(c.Config["inspection"], &insp); err == nil {
			for _, p := range insp.Partitions {
				recordInput(destMap, normalizePartToken(p.Name), p.ImagePath)
			}
		}
	}

	// 4. Respect decision_partitions choices (donor / base / merge / drop) if present!
	var decisionRows []porting.PartitionDecisionRow
	for _, c := range board.Cards {
		if c.Enabled && c.Type == porting.CardDecisionPartitions {
			_ = decodeConfigField(c.Config["rows"], &decisionRows)
			if len(decisionRows) > 0 {
				break
			}
		}
	}

	if len(decisionRows) > 0 {
		for _, r := range decisionRows {
			pn := normalizePartToken(r.Name)
			switch r.Action {
			case "drop":
				continue
			case "donor":
				if p := donorImgs[pn]; p != "" {
					putImg(pn, p, false)
				} else if p := baseImgs[pn]; p != "" {
					putImg(pn, p, false)
				}
			default: // "base" | "merge"
				if p := baseImgs[pn]; p != "" {
					putImg(pn, p, false)
				} else if p := donorImgs[pn]; p != "" {
					putImg(pn, p, false)
				}
			}
		}
	} else {
		// No partition decision card configured: deduplicate by partition name (prefer base for low-level, donor otherwise).
		for _, pn := range inputOrder {
			if p := baseImgs[pn]; p != "" {
				putImg(pn, p, false)
			} else if p := donorImgs[pn]; p != "" {
				putImg(pn, p, false)
			}
		}
	}

	list := make([]string, 0, len(order))
	for _, pn := range order {
		if p := byPart[pn]; p != "" {
			list = append(list, p)
		}
	}
	return list
}

func decodeConfigField(raw any, out any) error {
	if raw == nil {
		return fmt.Errorf("nil")
	}
	b, err := json.Marshal(raw)
	if err != nil {
		return err
	}
	return json.Unmarshal(b, out)
}

func cfgStr(m map[string]any, key string) string {
	if m == nil {
		return ""
	}
	v, ok := m[key]
	if !ok || v == nil {
		return ""
	}
	if s, ok := v.(string); ok {
		return s
	}
	return fmt.Sprint(v)
}

func cfgBool(m map[string]any, key string, def bool) bool {
	if m == nil {
		return def
	}
	v, ok := m[key]
	if !ok || v == nil {
		return def
	}
	if b, ok := v.(bool); ok {
		return b
	}
	return def
}

func firstNonEmptyStr(vals ...string) string {
	for _, v := range vals {
		if t := strings.TrimSpace(v); t != "" {
			return t
		}
	}
	return ""
}
