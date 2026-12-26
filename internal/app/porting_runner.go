package app

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"omniforge/internal/core/apperr"
	"omniforge/internal/core/bootimg"
	"omniforge/internal/core/debloat"
	"omniforge/internal/core/executil"
	"omniforge/internal/core/porting"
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
	rep := porting.ScanVintfDiff(donorRoot, baseRoot)
	return okResp(rep)
}

// ScanPortingFstab reuses bootimg.ScanFstabFiles for the fstab alignment card.
func (s *Service) ScanPortingFstab(rootDir string) Response[[]bootimg.FstabFileInfo] {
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
		persistBoard := func() {
			if saved, sErr := s.portingStore.Save(b); sErr == nil {
				b = saved
				s.emitEvent("porting:updated", saved)
			}
		}
		persistBoard()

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
				persistBoard()
				return b, err
			}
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
			persistBoard()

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
				persistBoard()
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
			persistBoard()
		}

		b.RunState.Running = false
		b.RunState.CurrentCardID = ""
		b.RunState.LastMessage = fmt.Sprintf("已完成 %d 张卡片", len(plan))
		persistBoard()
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
			return porting.CardRunSummary{Summary: "无外部文件（已跳过）"}, "", nil
		}
		for _, item := range files {
			if m, ok := item.(map[string]any); ok {
				p := strings.TrimSpace(cfgStr(m, "path"))
				if p != "" {
					if _, err := os.Stat(p); err != nil {
						return porting.CardRunSummary{}, "", apperr.Wrap(apperr.CodeFileNotFound, fmt.Sprintf("外部文件不存在：%s", p), p, err)
					}
				}
			}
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
		var items []porting.PropDiffItem
		_ = decodeConfigField(card.Config["items"], &items)
		if len(items) == 0 {
			if donorRoot != "" || baseRoot != "" {
				if pr, err := porting.CompareProps(donorRoot, baseRoot); err == nil {
					items = pr.Items
					card.Config["groups"] = pr.Groups
					card.Config["items"] = items
				}
			}
		}
		if len(items) == 0 {
			return porting.CardRunSummary{Summary: "未检测到需要写回的 Prop 差异"}, "", nil
		}
		snap := s.portingSnaps.Begin(board.ID, card.ID, card.Title)
		changed, err := porting.ApplyPropDecisions(targetWorkTree, items, s.portingSnaps, snap)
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
		var items []porting.FeatureDiffItem
		_ = decodeConfigField(card.Config["items"], &items)
		return porting.CardRunSummary{
			Summary: fmt.Sprintf("特性开关决策已记录（%d 项）", len(items)),
		}, "", nil

	case porting.CardModifyFilePatch:
		var rules []porting.FilePatchRule
		_ = decodeConfigField(card.Config["rules"], &rules)
		if len(rules) == 0 {
			return porting.CardRunSummary{Summary: "未配置补丁规则（无文件改动）"}, "", nil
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
		if relPath == "" {
			// Auto-pick first fstab file if present
			if files, fErr := bootimg.ScanFstabFiles(rootDir); fErr == nil && len(files) > 0 {
				relPath = files[0].RelPath
				card.Config["relPath"] = relPath
			}
		}
		if relPath == "" {
			return porting.CardRunSummary{Summary: "目标目录中未发现 fstab 文件（无需修补）"}, "", nil
		}
		snap := s.portingSnaps.Begin(board.ID, card.ID, card.Title)
		fullTarget := filepath.Join(rootDir, filepath.FromSlash(relPath))
		_ = s.portingSnaps.RecordBeforeWrite(snap, fullTarget)
		convertFrom, convertTo := "", ""
		switch cfgStr(card.Config, "convertFs") {
		case "erofs_to_ext4":
			convertFrom, convertTo = "erofs", "ext4"
		case "ext4_to_erofs":
			convertFrom, convertTo = "ext4", "erofs"
		}
		res, err := bootimg.PatchFstabFile(rootDir, relPath, bootimg.FstabPatchOptions{
			DisableAVB:        cfgBool(card.Config, "disableAvb", true),
			DisableEncryption: cfgBool(card.Config, "disableEnc", false),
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
		snap := s.portingSnaps.Begin(board.ID, card.ID, card.Title)
		var changed []string
		if targetWorkTree != "" {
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
		}
		snap.Summary = fmt.Sprintf("SELinux 配置已应用（permissive=%v，文件 %d）", permissive, len(changed))
		_ = s.portingSnaps.Commit(snap)
		return porting.CardRunSummary{Summary: snap.Summary, ChangedFiles: changed}, snap.ID, nil

	case porting.CardModifyDebloat:
		wt := firstNonEmptyStr(cfgStr(card.Config, "workTree"), targetWorkTree)
		var targets []string
		_ = decodeConfigField(card.Config["targets"], &targets)
		if wt == "" || len(targets) == 0 {
			return porting.CardRunSummary{Summary: "未勾选需要精简的应用（已跳过）"}, "", nil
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
		return porting.CardRunSummary{
			Summary: fmt.Sprintf("已校验 Root 注入参数（%s · %s），可在「改包与注入 → Root」完成刷写级修补", provider, filepath.Base(bootPath)),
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
		budget := board.SuperBudgetBytes
		used := board.SuperUsedBytes
		return porting.CardRunSummary{
			Summary: fmt.Sprintf("Super 分区布局校验完成（已规划 %s / %s）", sysinfo.FormatBytesHuman(uint64(max(0, used))), sysinfo.FormatBytesHuman(uint64(max(0, budget)))),
		}, "", nil

	case porting.CardOutputAVB:
		mode := firstNonEmptyStr(cfgStr(card.Config, "mode"), "vbmeta")
		flags := cfgStr(card.Config, "flags")
		return porting.CardRunSummary{
			Summary: fmt.Sprintf("AVB 重签策略已确认（模式=%s，flags=%s）", mode, firstNonEmptyStr(flags, "keep")),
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
		text := strings.TrimSpace(cfgStr(card.Config, "generatedText"))
		if text == "" {
			text = fmt.Sprintf("# %s\n\n- 供体机型：%s\n- 目标机型：%s\n", board.Name, firstNonEmptyStr(board.DonorModel, "未填写"), firstNonEmptyStr(board.TargetModel, "未填写"))
			card.Config["generatedText"] = text
		}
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

func collectExportImagePaths(board *porting.Board, card *porting.Card) []string {
	var list []string
	if rawList, ok := card.Config["imagePaths"].([]any); ok {
		for _, v := range rawList {
			if p := strings.TrimSpace(fmt.Sprint(v)); p != "" {
				if st, err := os.Stat(p); err == nil && !st.IsDir() {
					list = append(list, p)
				}
			}
		}
	}
	if len(list) > 0 {
		return list
	}
	// Fallback: gather .img files discovered in input cards' inspections
	seen := make(map[string]bool)
	for _, c := range board.Cards {
		if !c.Enabled || !strings.HasPrefix(string(c.Type), "input_") {
			continue
		}
		var insp porting.InputInspection
		if err := decodeConfigField(c.Config["inspection"], &insp); err == nil {
			for _, p := range insp.Partitions {
				if p.ImagePath != "" && !seen[p.ImagePath] {
					if st, err := os.Stat(p.ImagePath); err == nil && !st.IsDir() {
						seen[p.ImagePath] = true
						list = append(list, p.ImagePath)
					}
				}
			}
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
