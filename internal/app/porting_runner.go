package app

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"omniforge/internal/core/apperr"
	"omniforge/internal/core/avb"
	"omniforge/internal/core/bootimg"
	"omniforge/internal/core/debloat"
	"omniforge/internal/core/devicelog"
	"omniforge/internal/core/executil"
	"omniforge/internal/core/forceadb"
	"omniforge/internal/core/fsctx"
	"omniforge/internal/core/porting"
	"omniforge/internal/core/safepath"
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
		if list == nil {
			return errResp[[]porting.SnapshotManifest](s.logger, "porting", err)
		}
		// A damaged or redirected sibling should not hide the remaining usable snapshots.
		if s.logger != nil {
			s.logger.LogError("porting", err)
		}
	}
	return okResp(list)
}

// collectBoardAllowedWorkRoots gathers every valid worktree root configured on a porting board
// so snapshot restore is strictly confined to the board's own worktrees.
func collectBoardAllowedWorkRoots(board *porting.Board) []string {
	if board == nil {
		return nil
	}
	seen := make(map[string]struct{})
	var roots []string
	add := func(raw string) {
		trimmed := strings.TrimSpace(raw)
		if trimmed == "" {
			return
		}
		key := projectLockKey(trimmed)
		if key == "" {
			return
		}
		if _, ok := seen[key]; ok {
			return
		}
		seen[key] = struct{}{}
		roots = append(roots, trimmed)
	}
	donorRoot, baseRoot := resolveBoardRoots(board)
	add(donorRoot)
	add(baseRoot)
	for i := range board.Cards {
		c := &board.Cards[i]
		for _, k := range []string{"targetRoot", "rootDir", "workTree", "workDir", "baseRoot", "donorRoot", "unpackedRoot", "targetDir"} {
			add(cfgStr(c.Config, k))
		}
	}
	return roots
}

// RollbackPortingSnapshot reverts all worktree files touched by snapshotID without deleting user external files.
// Blocks when the board is actively running and acquires sorted project locks on all allowedRoots
// so rollback can never race with concurrent card writes on the same worktree.
func (s *Service) RollbackPortingSnapshot(boardID, snapshotID string) Response[porting.Board] {
	s.workspaceMu.RLock()
	defer s.workspaceMu.RUnlock()
	if s.portingSnaps == nil || s.portingStore == nil {
		return errResp[porting.Board](s.logger, "porting", apperr.New(apperr.CodeInternalError, "移植快照服务未初始化。", ""))
	}
	s.portingRunMu.Lock()
	_, boardRunning := s.portingActiveBoards[boardID]
	s.portingRunMu.Unlock()
	if boardRunning {
		return errResp[porting.Board](s.logger, "porting", apperr.New(apperr.CodeBlocked, "当前移植看板正在运行中，请先等待完成或停止运行后再回滚快照。", boardID))
	}
	board, err := s.portingStore.Get(boardID)
	if err != nil {
		return errResp[porting.Board](s.logger, "porting", err)
	}
	allowedRoots := collectBoardAllowedWorkRoots(&board)
	unlockRoots, lErr := s.lockProjectContexts(context.Background(), allowedRoots)
	if lErr != nil {
		return errResp[porting.Board](s.logger, "porting", lErr)
	}
	defer unlockRoots()

	// Re-check active board status after acquiring project locks.
	s.portingRunMu.Lock()
	_, boardRunning = s.portingActiveBoards[boardID]
	s.portingRunMu.Unlock()
	if boardRunning {
		return errResp[porting.Board](s.logger, "porting", apperr.New(apperr.CodeBlocked, "当前移植看板正在运行中，请先等待完成或停止运行后再回滚快照。", boardID))
	}

	manifest, err := s.portingSnaps.Restore(boardID, snapshotID, allowedRoots)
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
	s.workspaceMu.RLock()
	defer s.workspaceMu.RUnlock()
	if s.portingSnaps == nil || s.portingStore == nil {
		return errResp[bool](s.logger, "porting", apperr.New(apperr.CodeInternalError, "移植快照服务未初始化。", ""))
	}
	s.portingRunMu.Lock()
	_, boardRunning := s.portingActiveBoards[boardID]
	s.portingRunMu.Unlock()
	if boardRunning {
		return errResp[bool](s.logger, "porting", apperr.New(apperr.CodeBlocked, "当前移植看板正在运行中，请先等待完成或停止运行后再回滚单个文件。", boardID))
	}
	board, err := s.portingStore.Get(boardID)
	if err != nil {
		return errResp[bool](s.logger, "porting", err)
	}
	allowedRoots := collectBoardAllowedWorkRoots(&board)
	unlockRoots, lErr := s.lockProjectContexts(context.Background(), allowedRoots)
	if lErr != nil {
		return errResp[bool](s.logger, "porting", lErr)
	}
	defer unlockRoots()

	s.portingRunMu.Lock()
	_, boardRunning = s.portingActiveBoards[boardID]
	s.portingRunMu.Unlock()
	if boardRunning {
		return errResp[bool](s.logger, "porting", apperr.New(apperr.CodeBlocked, "当前移植看板正在运行中，请先等待完成或停止运行后再回滚单个文件。", boardID))
	}

	if err := s.portingSnaps.RestoreSingleFile(boardID, snapshotID, targetPath, allowedRoots); err != nil {
		return errResp[bool](s.logger, "porting", err)
	}
	s.logger.Info("porting", "已回滚单个补丁文件", targetPath)
	return okResp(true)
}

// RunPortingCard executes ONE card asynchronously and emits live porting:updated events.
func (s *Service) RunPortingCard(boardID, cardID string) Response[string] {
	return s.submitPortingExecution(boardID, cardID, true, s.askScriptConsent)
}

// RunPortingBoard executes enabled cards sequentially in ColumnOrder × intra-column order.
// When startFromCardID is non-empty, execution resumes from that card (e.g. after fixing a failed step).
// On failure, execution stops immediately at that card and marks it failed without running subsequent cards.
func (s *Service) RunPortingBoard(boardID, startFromCardID string) Response[string] {
	return s.submitPortingExecution(boardID, startFromCardID, false, s.askScriptConsent)
}

func (s *Service) submitPortingExecution(boardID, targetCardID string, singleOnly bool, ask func(string) (bool, error)) Response[string] {
	// Hold workspaceMu.RLock across queue submission so FactoryReset/DataCleanup cannot race with enqueue.
	s.workspaceMu.RLock()
	defer s.workspaceMu.RUnlock()
	if s.portingStore == nil {
		return errResp[string](s.logger, "porting", apperr.New(apperr.CodeInternalError, "移植看板存储未初始化。", ""))
	}
	board, err := s.portingStore.Get(boardID)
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

	approved, err := confirmPlan(&board, prePlan, s.settingsMgr.Get().Paths.ProjectsDir, ask)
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

	// Reserve board execution atomically under portingRunMu BEFORE enqueueing so fast-finishing
	// tasks can never race and get resurrected, and queued cancels always clean up via OnDone.
	s.portingRunMu.Lock()
	if s.portingActiveBoards == nil {
		s.portingActiveBoards = make(map[string]string)
	}
	if s.portingTaskBoards == nil {
		s.portingTaskBoards = make(map[string]string)
	}
	if s.portingCancelPending == nil {
		s.portingCancelPending = make(map[string]bool)
	}
	if _, busy := s.portingActiveBoards[boardID]; busy {
		s.portingRunMu.Unlock()
		return errResp[string](s.logger, "porting", apperr.New(apperr.CodeBlocked, "该移植看板正在执行中，请等待当前运行结束或先点击停止执行。", boardID))
	}
	s.portingActiveBoards[boardID] = ""
	delete(s.portingCancelPending, boardID)
	s.portingRunMu.Unlock()

	var registeredTaskID string
	// GetTasks can observe a terminal status before OnDone fires. Release
	// at worker return, retaining OnDone for jobs cancelled before dispatch.
	// A late callback must never release a subsequent run's reservation.
	releaseBoard := sync.OnceFunc(func() {
		s.portingRunMu.Lock()
		if cur, ok := s.portingActiveBoards[boardID]; ok && cur == registeredTaskID {
			delete(s.portingActiveBoards, boardID)
			delete(s.portingCancelPending, boardID)
		}
		delete(s.portingTaskBoards, registeredTaskID)
		s.portingRunMu.Unlock()
	})

	var cancelImmediately bool
	taskID, err := s.queue.SubmitWithHooks("porting_run", title, func(ctx context.Context, rep taskqueue.Reporter) (any, error) {
		defer releaseBoard()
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

		// The board may have changed while the job was queued.
		for i := range plan {
			if err := approved.check(&b, &plan[i], s.settingsMgr.Get().Paths.ProjectsDir); err != nil {
				return nil, err
			}
		}
		b.RunState = &porting.BoardRunState{
			Running:      true,
			TotalEnabled: len(plan),
			LastRunAt:    time.Now().Format("2006-01-02 15:04:05"),
		}
		// Merge-on-save under workspaceMu so concurrent user edits to other cards while running
		// are never overwritten by the runner goroutine. Never overwrite on read failure!
		budgetBefore, usedBefore := b.SuperBudgetBytes, b.SuperUsedBytes
		persistBoard := func(progress, before *porting.Card) error {
			s.workspaceMu.Lock()
			defer s.workspaceMu.Unlock()
			latest, gErr := s.portingStore.Get(boardID)
			if gErr != nil {
				s.logger.LogError("porting", apperr.Wrap(apperr.CodeStateSaveFailed, "读取最新移植看板状态失败，已放弃覆盖以免丢失并发修改。", boardID, gErr))
				return gErr
			}
			latest.RunState = b.RunState
			if b.SuperBudgetBytes != budgetBefore && latest.SuperBudgetBytes == budgetBefore {
				latest.SuperBudgetBytes = b.SuperBudgetBytes
			}
			if b.SuperUsedBytes != usedBefore && latest.SuperUsedBytes == usedBefore {
				latest.SuperUsedBytes = b.SuperUsedBytes
			}
			if progress != nil {
				for i := range latest.Cards {
					if latest.Cards[i].ID == progress.ID {
						approved.mergeProgress(&latest, &latest.Cards[i], *progress, before, s.settingsMgr.Get().Paths.ProjectsDir)
						break
					}
				}
			}
			saved, sErr := s.portingStore.Save(latest)
			if sErr != nil {
				s.logger.LogError("porting", apperr.Wrap(apperr.CodeStateSaveFailed, "持久化移植看板状态失败。", boardID, sErr))
				return sErr
			}
			b = saved
			budgetBefore, usedBefore = saved.SuperBudgetBytes, saved.SuperUsedBytes
			s.emitEvent("porting:updated", saved)
			return nil
		}
		if pErr := persistBoard(nil, nil); pErr != nil {
			return nil, apperr.Wrap(apperr.CodeStateSaveFailed, "无法持久化移植看板启动状态，已中止执行以免状态错乱。", boardID, pErr)
		}
		terminalPersisted := false
		defer func() {
			if !terminalPersisted && b.RunState != nil && b.RunState.Running {
				b.RunState.Running = false
				b.RunState.CurrentCardID = ""
				if b.RunState.LastMessage == "" {
					b.RunState.LastMessage = "任务异常中止"
				}
				if pErr := persistBoard(nil, nil); pErr != nil {
					s.logger.LogError("porting", apperr.Wrap(apperr.CodeStateSaveFailed, "异常退出时重置看板运行状态失败。", boardID, pErr))
				}
			}
		}()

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
				if pErr := persistBoard(nil, nil); pErr != nil {
					return nil, apperr.Wrap(apperr.CodeStateSaveFailed, "任务已取消，但持久化看板取消状态失败。", boardID, pErr)
				}
				terminalPersisted = true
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

			// F3: Honor card-level pauseBeforeRun breakpoint during multi-card board runs
			// (unless the user explicitly resumed starting from this exact card).
			if !singleOnly && cfgBool(b.Cards[cIdx].Config, "pauseBeforeRun", false) && !(stepIdx == 0 && targetCardID == b.Cards[cIdx].ID) {
				pct := float64(stepIdx) / float64(len(plan)) * 100.0
				b.RunState.Running = false
				b.RunState.CurrentCardID = b.Cards[cIdx].ID
				b.RunState.LastMessage = fmt.Sprintf("已在断点「%s」暂停，核对后可点击「从此卡继续执行」", b.Cards[cIdx].Title)
				if pErr := persistBoard(nil, nil); pErr != nil {
					return nil, apperr.Wrap(apperr.CodeStateSaveFailed, "断点暂停时保存看板状态失败。", boardID, pErr)
				}
				terminalPersisted = true
				rep.Report(pct, b.RunState.LastMessage)
				return b, nil
			}

			pct := float64(stepIdx) / float64(len(plan)) * 100.0
			rep.Report(pct, fmt.Sprintf("[%d/%d] 正在执行：%s", stepIdx+1, len(plan), b.Cards[cIdx].Title))
			startedAt := time.Now()
			b.Cards[cIdx].Status = porting.StatusRunning
			b.RunState.CurrentCardID = b.Cards[cIdx].ID
			b.RunState.FailedCardID = ""
			if pErr := persistBoard(&b.Cards[cIdx], nil); pErr != nil {
				return nil, apperr.Wrap(apperr.CodeStateSaveFailed, "更新卡片运行中状态失败，已中止执行。", boardID, pErr)
			}

			// Persisting progress can also pull in the latest card edits.
			cIdx = findIdx(card.ID)
			if cIdx < 0 {
				continue
			}
			before := b.Cards[cIdx]
			before.Config = maps.Clone(before.Config)
			summary, snapID, runErr := s.runPortingCardWithLock(ctx, &b, &b.Cards[cIdx], rep, approved)
			elapsed := time.Since(startedAt).Milliseconds()
			finishedStr := time.Now().Format("2006-01-02 15:04:05")

			if runErr != nil {
				ae := apperr.AsError(runErr)
				if errors.Is(runErr, context.Canceled) {
					ae = apperr.New(apperr.CodeTaskCancelled, "任务已取消。", card.ID)
				}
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
				if pErr := persistBoard(&b.Cards[cIdx], &before); pErr != nil {
					return nil, apperr.Wrap(apperr.CodeStateSaveFailed,
						fmt.Sprintf("卡片执行失败（%s），且保存看板状态失败：%s", ae.UserMessage, pErr.Error()),
						boardID, runErr)
				}
				terminalPersisted = true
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
			if pErr := persistBoard(&b.Cards[cIdx], &before); pErr != nil {
				return nil, apperr.Wrap(apperr.CodeStateSaveFailed,
					fmt.Sprintf("卡片「%s」执行后持久化看板状态失败，已中止后续步骤。", b.Cards[cIdx].Title),
					boardID, pErr)
			}
		}

		b.RunState.Running = false
		b.RunState.CurrentCardID = ""
		b.RunState.LastMessage = fmt.Sprintf("已完成 %d 张卡片", len(plan))
		if pErr := persistBoard(nil, nil); pErr != nil {
			return nil, apperr.Wrap(apperr.CodeStateSaveFailed, "看板卡片已执行完毕，但保存最终状态失败，请检查数据目录权限。", boardID, pErr)
		}
		terminalPersisted = true
		rep.Report(100, fmt.Sprintf("移植看板执行完成（%d 张卡）", len(plan)))
		return b, nil
	}, taskqueue.SubmitHooks{
		OnBeforeEnqueue: func(tid string) {
			registeredTaskID = tid
			s.portingRunMu.Lock()
			s.portingActiveBoards[boardID] = tid
			s.portingTaskBoards[tid] = boardID
			if s.portingCancelPending[boardID] {
				delete(s.portingCancelPending, boardID)
				cancelImmediately = true
			}
			s.portingRunMu.Unlock()
		},
		OnDone: func(string, taskqueue.Status) {
			releaseBoard()
		},
	})
	if err != nil {
		releaseBoard()
		return errResp[string](s.logger, "porting", err)
	}
	if cancelImmediately {
		_ = s.queue.Cancel(taskID)
	}
	return okResp(taskID)
}

// derivePortingCardWriteLockTarget computes the exact workspace/worktree or output directory that
// a porting card will write to (matching executeSinglePortingCard's target resolution across all
// mutating and output card types) so concurrent boards or tasks targeting the same directory are serialized.
func derivePortingCardWriteLockTarget(board *porting.Board, card *porting.Card, projectsDir ...string) string {
	if board == nil || card == nil {
		return ""
	}
	projDir := ""
	if len(projectsDir) > 0 {
		projDir = strings.TrimSpace(projectsDir[0])
	}
	donorRoot, baseRoot := resolveBoardRoots(board)
	targetWorkTree := strings.TrimSpace(cfgStr(card.Config, "targetRoot"))
	if targetWorkTree == "" {
		targetWorkTree = firstNonEmptyStr(baseRoot, donorRoot)
	}
	switch card.Type {
	case porting.CardInputDonor, porting.CardInputBase, porting.CardInputGSI, porting.CardInputProject,
		porting.CardDecisionPartitions,
		porting.CardOutputReleaseNotes:
		return ""
	case porting.CardModifyRoot, porting.CardOutputSuper, porting.CardOutputAVB:
		if projDir != "" {
			return filepath.Join(projDir, "porting-outputs", sanitizeDirToken(board.Name, "port"))
		}
		return sanitizeDirToken(board.Name, "port")
	case porting.CardOutputExportFastboot, porting.CardOutputExportRecovery,
		porting.CardOutputExportDSU, porting.CardOutputExportImages:
		outRoot := firstNonEmptyStr(cfgStr(card.Config, "outputDir"), filepath.Join(projDir, "porting-outputs"))
		return filepath.Join(outRoot, sanitizeDirToken(board.Name, "omniforge-port"))
	case porting.CardInputExternal:
		return targetWorkTree
	case porting.CardDecisionProps:
		propDonor := firstNonEmptyStr(cfgStr(card.Config, "donorRoot"), donorRoot)
		propBase := firstNonEmptyStr(cfgStr(card.Config, "baseRoot"), baseRoot)
		return firstNonEmptyStr(targetWorkTree, propBase, propDonor)
	case porting.CardDecisionFeatures:
		featDonor := firstNonEmptyStr(cfgStr(card.Config, "donorRoot"), donorRoot)
		featBase := firstNonEmptyStr(cfgStr(card.Config, "baseRoot"), baseRoot)
		return firstNonEmptyStr(targetWorkTree, featBase, featDonor)
	case porting.CardModifyFilePatch, porting.CardModifyVintf, porting.CardModifySELinux:
		return targetWorkTree
	case porting.CardModifyFstab:
		return firstNonEmptyStr(cfgStr(card.Config, "rootDir"), targetWorkTree)
	case porting.CardModifyForceADB:
		return firstNonEmptyStr(cfgStr(card.Config, "workTree"), targetWorkTree)
	case porting.CardModifyDebloat:
		return firstNonEmptyStr(cfgStr(card.Config, "workTree"), targetWorkTree)
	case porting.CardModifyScript:
		return firstNonEmptyStr(cfgStr(card.Config, "workDir"), targetWorkTree, projDir)
	default:
		return firstNonEmptyStr(
			cfgStr(card.Config, "targetRoot"),
			cfgStr(card.Config, "rootDir"),
			cfgStr(card.Config, "workTree"),
			cfgStr(card.Config, "workDir"),
			cfgStr(card.Config, "targetDir"),
			cfgStr(card.Config, "unpackedRoot"),
			targetWorkTree,
		)
	}
}

// Refusal, lock contention and execution errors share one terminal state
// transition. Always release the project lock before persisting progress.
func (s *Service) runPortingCardWithLock(ctx context.Context, board *porting.Board, card *porting.Card, rep taskqueue.Reporter, approved scriptApprovals) (porting.CardRunSummary, string, error) {
	projects := s.settingsMgr.Get().Paths.ProjectsDir
	if err := approved.check(board, card, projects); err != nil {
		return porting.CardRunSummary{}, "", err
	}
	// Resolve default AVB key before locking (workspaceMu -> projectLockEntry).
	var keyPath, keySHA string
	if card.Type == porting.CardOutputAVB &&
		(strings.TrimSpace(cfgStr(card.Config, "keyPath")) == "" ||
			strings.TrimSpace(cfgStr(card.Config, "keySha256")) == "") {
		if keys := s.ListAVBKeys(); keys.OK && len(keys.Data) > 0 {
			keyPath, keySHA = keys.Data[0].Path, keys.Data[0].SHA256
		}
	}
	if target := derivePortingCardWriteLockTarget(board, card, projects); target != "" {
		unlock, err := s.lockProjectContext(ctx, target)
		if err != nil {
			return porting.CardRunSummary{}, "", err
		}
		defer unlock()
	}
	if err := ctx.Err(); err != nil {
		return porting.CardRunSummary{}, "", err
	}
	return s.executeSinglePortingCard(ctx, board, card, rep, keyPath, keySHA, approved)
}

func (s *Service) executeSinglePortingCard(
	ctx context.Context,
	board *porting.Board,
	card *porting.Card,
	rep taskqueue.Reporter,
	fallbackAVBKeyPath string,
	fallbackAVBKeySHA string,
	approved scriptApprovals,
) (result porting.CardRunSummary, snapshotID string, runErr error) {
	var snap *porting.SnapshotManifest
	// A later target can be rejected after earlier writes. Undo them using the
	// in-memory entries even if the final manifest itself could not be saved.
	defer func() {
		if runErr == nil || snap == nil || len(snap.Entries) == 0 {
			return
		}
		if undoErr := s.portingSnaps.RevertPending(snap, collectBoardAllowedWorkRoots(board)); undoErr != nil {
			snap.Summary = "卡片执行中断，自动回滚未完成"
			if saveErr := s.portingSnaps.Commit(snap); saveErr != nil {
				runErr = apperr.Wrap(apperr.CodeStateSaveFailed, "卡片执行失败，自动回滚和快照清单保存均失败。请保留快照目录并检查日志。", snap.ID, fmt.Errorf("%w; rollback: %v; manifest: %v", runErr, undoErr, saveErr))
				return
			}
			snapshotID = snap.ID
			runErr = apperr.Wrap(apperr.CodeStateSaveFailed, "卡片执行失败，未能自动回滚。已保留快照，请检查工作树后手动恢复。", snap.ID, fmt.Errorf("%w; rollback: %v", runErr, undoErr))
		}
	}()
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
			if cErr := s.portingSnaps.Commit(snap); cErr != nil {
				s.logger.LogError("porting", apperr.Wrap(apperr.CodeStateSaveFailed, "提交移植快照失败。", card.ID, cErr))
				return porting.CardRunSummary{}, "", apperr.Wrap(apperr.CodeStateSaveFailed, "提交移植步骤快照失败，已停止以免无法回滚。", card.ID, cErr)
			}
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
		snap = s.portingSnaps.Begin(board.ID, card.ID, card.Title)
		changed, err := porting.ApplyPropDecisions(propTarget, items, s.portingSnaps, snap)
		if err != nil {
			return porting.CardRunSummary{}, "", err
		}
		snap.Summary = fmt.Sprintf("应用 %d 项 Prop 合并决策，改动 %d 个文件", len(items), len(changed))
		if cErr := s.portingSnaps.Commit(snap); cErr != nil {
			s.logger.LogError("porting", apperr.Wrap(apperr.CodeStateSaveFailed, "提交移植快照失败。", card.ID, cErr))
			return porting.CardRunSummary{}, "", apperr.Wrap(apperr.CodeStateSaveFailed, "提交移植步骤快照失败，已停止以免无法回滚。", card.ID, cErr)
		}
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
		snap = s.portingSnaps.Begin(board.ID, card.ID, card.Title)
		changed, err := porting.ApplyFeatureDecisions(featDonor, featTarget, items, s.portingSnaps, snap)
		if err != nil {
			return porting.CardRunSummary{}, "", err
		}
		if len(changed) == 0 {
			return porting.CardRunSummary{Summary: fmt.Sprintf("特性开关已核对（%d 项，无 XML 变更）", len(items))}, "", nil
		}
		snap.Summary = fmt.Sprintf("已写回特性开关决策，改动 %d 个 XML 文件", len(changed))
		if cErr := s.portingSnaps.Commit(snap); cErr != nil {
			s.logger.LogError("porting", apperr.Wrap(apperr.CodeStateSaveFailed, "提交移植快照失败。", card.ID, cErr))
			return porting.CardRunSummary{}, "", apperr.Wrap(apperr.CodeStateSaveFailed, "提交移植步骤快照失败，已停止以免无法回滚。", card.ID, cErr)
		}
		return porting.CardRunSummary{Summary: snap.Summary, ChangedFiles: changed}, snap.ID, nil

	case porting.CardModifyFilePatch:
		var rules []porting.FilePatchRule
		_ = decodeConfigField(card.Config["rules"], &rules)
		if len(rules) == 0 {
			return porting.CardRunSummary{}, "", apperr.New(apperr.CodeInvalidPath, "文件补丁卡片尚未配置任何补丁规则，请先添加规则或关闭此卡开关。", card.ID)
		}
		snap = s.portingSnaps.Begin(board.ID, card.ID, card.Title)
		changed, err := porting.ApplyFilePatches(donorRoot, targetWorkTree, rules, s.portingSnaps, snap)
		if err != nil {
			return porting.CardRunSummary{}, "", err
		}
		snap.Summary = fmt.Sprintf("执行 %d 条文件补丁规则，改动 %d 个文件", len(rules), len(changed))
		if cErr := s.portingSnaps.Commit(snap); cErr != nil {
			s.logger.LogError("porting", apperr.Wrap(apperr.CodeStateSaveFailed, "提交移植快照失败。", card.ID, cErr))
			return porting.CardRunSummary{}, "", apperr.Wrap(apperr.CodeStateSaveFailed, "提交移植步骤快照失败，已停止以免无法回滚。", card.ID, cErr)
		}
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
		cleanRel := filepath.Clean(filepath.FromSlash(strings.TrimLeft(strings.ReplaceAll(strings.TrimSpace(relPath), "\\", "/"), "/")))
		if cleanRel == "" || cleanRel == "." || strings.Contains(cleanRel, ":") || !filepath.IsLocal(cleanRel) {
			return porting.CardRunSummary{}, "", apperr.New(apperr.CodeInvalidPath, "fstab 目标相对路径非法或包含目录穿越，已拒绝执行。", relPath)
		}
		snap = s.portingSnaps.Begin(board.ID, card.ID, card.Title)
		fullTarget := filepath.Join(rootDir, cleanRel)
		if rErr := s.portingSnaps.RecordBeforeWrite(snap, fullTarget); rErr != nil {
			return porting.CardRunSummary{}, "", apperr.Wrap(apperr.CodeStateSaveFailed, "记录 fstab 修改前快照失败，已停止以免无法回滚。", fullTarget, rErr)
		}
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
		if cErr := s.portingSnaps.Commit(snap); cErr != nil {
			s.logger.LogError("porting", apperr.Wrap(apperr.CodeStateSaveFailed, "提交移植快照失败。", card.ID, cErr))
			return porting.CardRunSummary{}, "", apperr.Wrap(apperr.CodeStateSaveFailed, "提交移植步骤快照失败，已停止以免无法回滚。", card.ID, cErr)
		}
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
		snap = s.portingSnaps.Begin(board.ID, card.ID, card.Title)
		changed, err := porting.ApplyVintfMerge(donorRoot, targetWorkTree, mergeHals, relaxMatrix, s.portingSnaps, snap)
		if err != nil {
			return porting.CardRunSummary{}, "", err
		}
		snap.Summary = fmt.Sprintf("VINTF 处理完成，更新 %d 个 XML 文件", len(changed))
		if cErr := s.portingSnaps.Commit(snap); cErr != nil {
			s.logger.LogError("porting", apperr.Wrap(apperr.CodeStateSaveFailed, "提交移植快照失败。", card.ID, cErr))
			return porting.CardRunSummary{}, "", apperr.Wrap(apperr.CodeStateSaveFailed, "提交移植步骤快照失败，已停止以免无法回滚。", card.ID, cErr)
		}
		return porting.CardRunSummary{
			Summary:      snap.Summary,
			ChangedFiles: changed,
		}, snap.ID, nil

	case porting.CardModifySELinux:
		permissive := cfgBool(card.Config, "permissive", false)
		policyFile := strings.TrimSpace(cfgStr(card.Config, "policyPatchPath"))
		inlineRules := strings.TrimSpace(cfgStr(card.Config, "inlineRules"))
		targetPolicyRel := strings.TrimSpace(cfgStr(card.Config, "targetPolicyRelPath"))
		var parsedRules []devicelog.SELinuxAllowRule
		var selectedRuleIDs []string
		_ = decodeConfigField(card.Config["avcRules"], &parsedRules)
		_ = decodeConfigField(card.Config["avcSelectedIds"], &selectedRuleIDs)
		if targetWorkTree == "" {
			return porting.CardRunSummary{}, "", apperr.New(apperr.CodeInvalidPath, "SELinux 配置卡片缺少目标已解包工作树目录，请先导入并解包固件。", card.ID)
		}
		if !permissive && policyFile == "" && inlineRules == "" && len(selectedRuleIDs) == 0 {
			return porting.CardRunSummary{}, "", apperr.New(apperr.CodeInvalidPath, "SELinux 卡片未开启 Permissive 且未导入策略补丁、内联规则或勾选 avc 候选规则，请先配置或关闭此卡开关。", card.ID)
		}
		snap = s.portingSnaps.Begin(board.ID, card.ID, card.Title)
		var changed []string
		if permissive {
			cfgDst := filepath.Join(targetWorkTree, "etc", "selinux", "omniforge_selinux_mode.conf")
			if rErr := s.portingSnaps.RecordBeforeWrite(snap, cfgDst); rErr != nil {
				return porting.CardRunSummary{}, "", apperr.Wrap(apperr.CodeStateSaveFailed, "记录 SELinux 配置快照失败，已停止。", cfgDst, rErr)
			}
			if err := os.MkdirAll(filepath.Dir(cfgDst), 0o755); err != nil {
				return porting.CardRunSummary{}, "", err
			}
			if err := os.WriteFile(cfgDst, []byte("SELINUX=permissive\nANDROIDBOOT_CMDLINE_APPEND=androidboot.selinux=permissive\n"), 0o644); err != nil {
				return porting.CardRunSummary{}, "", err
			}
			changed = append(changed, cfgDst)
		}
		if len(selectedRuleIDs) > 0 && len(parsedRules) > 0 {
			prev, pErr := devicelog.BuildSELinuxPatchPreview(targetWorkTree, targetPolicyRel, cfgStr(card.Config, "targetPolicyFormat"), parsedRules, selectedRuleIDs)
			if pErr != nil {
				return porting.CardRunSummary{}, "", pErr
			}
			if prev.AddedCount > 0 {
				if rErr := s.portingSnaps.RecordBeforeWrite(snap, prev.TargetAbsPath); rErr != nil {
					return porting.CardRunSummary{}, "", apperr.Wrap(apperr.CodeStateSaveFailed, "记录 SELinux 策略快照失败，已停止。", prev.TargetAbsPath, rErr)
				}
				if err := safepath.MkdirAllInRoot(targetWorkTree, filepath.Dir(prev.TargetAbsPath), 0o755); err != nil {
					return porting.CardRunSummary{}, "", err
				}
				if err := safepath.WriteFileInRoot(targetWorkTree, prev.TargetAbsPath, []byte(prev.PatchedContent), 0o644); err != nil {
					return porting.CardRunSummary{}, "", err
				}
				changed = append(changed, prev.TargetAbsPath)
			}
		}
		if policyFile != "" {
			dst := filepath.Join(targetWorkTree, "etc", "selinux", filepath.Base(policyFile))
			if rErr := s.portingSnaps.RecordBeforeWrite(snap, dst); rErr != nil {
				return porting.CardRunSummary{}, "", apperr.Wrap(apperr.CodeStateSaveFailed, "记录 SELinux 补丁快照失败，已停止。", dst, rErr)
			}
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
		if inlineRules != "" {
			dst := filepath.Join(targetWorkTree, "etc", "selinux", "omniforge_inline_selinux.te")
			if rErr := s.portingSnaps.RecordBeforeWrite(snap, dst); rErr != nil {
				return porting.CardRunSummary{}, "", apperr.Wrap(apperr.CodeStateSaveFailed, "记录 SELinux 补丁快照失败，已停止。", dst, rErr)
			}
			if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
				return porting.CardRunSummary{}, "", err
			}
			if err := os.WriteFile(dst, []byte(inlineRules+"\n"), 0o644); err != nil {
				return porting.CardRunSummary{}, "", err
			}
			changed = append(changed, dst)
		}
		snap.Summary = fmt.Sprintf("SELinux 配置已应用（permissive=%v，文件 %d）", permissive, len(changed))
		if cErr := s.portingSnaps.Commit(snap); cErr != nil {
			s.logger.LogError("porting", apperr.Wrap(apperr.CodeStateSaveFailed, "提交移植快照失败。", card.ID, cErr))
			return porting.CardRunSummary{}, "", apperr.Wrap(apperr.CodeStateSaveFailed, "提交移植步骤快照失败，已停止以免无法回滚。", card.ID, cErr)
		}
		return porting.CardRunSummary{Summary: snap.Summary, ChangedFiles: changed}, snap.ID, nil

	case porting.CardModifyForceADB:
		presetID := forceadb.PresetID(firstNonEmptyStr(cfgStr(card.Config, "presetId"), string(forceadb.PresetColorOS1516)))
		exportMod := cfgBool(card.Config, "exportAsModule", presetID != forceadb.PresetRamdiskRescue)
		if presetID == forceadb.PresetRamdiskRescue {
			exportMod = false
		}
		wt := firstNonEmptyStr(cfgStr(card.Config, "workTree"), targetWorkTree)
		outDir := firstNonEmptyStr(cfgStr(card.Config, "outputDir"), filepath.Join(s.settingsMgr.Get().Paths.ProjectsDir, "porting-exports"))
		codename := strings.TrimSpace(cfgStr(card.Config, "deviceCodename"))
		patchInitRC := cfgBool(card.Config, "patchInitRc", false)

		if !exportMod && strings.TrimSpace(wt) != "" {
			snap = s.portingSnaps.Begin(board.ID, card.ID, card.Title)
			// Snapshot every build.prop / default.prop / prop.default discovered under wt (matching forceadb.Apply),
			// plus init.rc and unconditionally prop.default for PresetRamdiskRescue (recording ExistedBefore=false when absent).
			walkErr := filepath.WalkDir(wt, func(p string, d os.DirEntry, wErr error) error {
				if wErr != nil {
					return wErr
				}
				if d.Type()&os.ModeSymlink != 0 {
					if d.IsDir() {
						return filepath.SkipDir
					}
					return nil
				}
				if d.IsDir() {
					return nil
				}
				base := strings.ToLower(d.Name())
				if base == "build.prop" || base == "default.prop" || base == "prop.default" {
					if rErr := s.portingSnaps.RecordBeforeWrite(snap, p); rErr != nil {
						return rErr
					}
				}
				return nil
			})
			if walkErr != nil {
				return porting.CardRunSummary{}, "", apperr.Wrap(apperr.CodeStateSaveFailed, "扫描并记录强开 ADB 前 prop 快照失败，已停止。", wt, walkErr)
			}
			if presetID == forceadb.PresetRamdiskRescue {
				if rErr := s.portingSnaps.RecordBeforeWrite(snap, filepath.Join(wt, "prop.default")); rErr != nil {
					return porting.CardRunSummary{}, "", apperr.Wrap(apperr.CodeStateSaveFailed, "记录 ramdisk prop.default 前快照失败，已停止。", wt, rErr)
				}
				if patchInitRC {
					if rErr := s.portingSnaps.RecordBeforeWrite(snap, filepath.Join(wt, "init.rc")); rErr != nil {
						return porting.CardRunSummary{}, "", apperr.Wrap(apperr.CodeStateSaveFailed, "记录 ramdisk init.rc 前快照失败，已停止。", wt, rErr)
					}
				}
			}
		}

		res, err := forceadb.Apply(forceadb.ApplyRequest{
			PresetID:       presetID,
			WorkTreeDir:    wt,
			OutputDir:      outDir,
			DeviceCodename: codename,
			ExportAsModule: exportMod,
			PatchInitRC:    patchInitRC,
		})
		if err != nil {
			return porting.CardRunSummary{}, "", err
		}
		snapID := ""
		if snap != nil && len(res.ModifiedFiles) > 0 {
			snap.Summary = res.Summary
			if cErr := s.portingSnaps.Commit(snap); cErr != nil {
				s.logger.LogError("porting", apperr.Wrap(apperr.CodeStateSaveFailed, "提交移植快照失败。", card.ID, cErr))
				return porting.CardRunSummary{}, "", apperr.Wrap(apperr.CodeStateSaveFailed, "提交移植步骤快照失败，已停止以免无法回滚。", card.ID, cErr)
			}
			snapID = snap.ID
		}
		var outputs []string
		if res.OutputZipPath != "" {
			outputs = []string{res.OutputZipPath}
		}
		return porting.CardRunSummary{
			Summary:      res.Summary,
			ChangedFiles: res.ModifiedFiles,
			OutputPaths:  outputs,
		}, snapID, nil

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
			snap = s.portingSnaps.Begin(board.ID, card.ID, card.Title)
			for _, rel := range targets {
				if rErr := s.portingSnaps.RecordBeforeWrite(snap, filepath.Join(wt, filepath.FromSlash(rel))); rErr != nil {
					return porting.CardRunSummary{}, "", apperr.Wrap(apperr.CodeStateSaveFailed, "记录精简删除前快照失败，已中止删除以免无法回滚。", rel, rErr)
				}
			}
			rmRes, err := debloat.RemoveFromWorkTree(ctx, wt, partName, targets)
			if err != nil {
				return porting.CardRunSummary{}, "", err
			}
			snap.Summary = fmt.Sprintf("已直接移除 %d 个预装应用目录", rmRes.RemovedCount)
			if cErr := s.portingSnaps.Commit(snap); cErr != nil {
				s.logger.LogError("porting", apperr.Wrap(apperr.CodeStateSaveFailed, "提交移植快照失败。", card.ID, cErr))
				return porting.CardRunSummary{}, "", apperr.Wrap(apperr.CodeStateSaveFailed, "提交移植步骤快照失败，已停止以免无法回滚。", card.ID, cErr)
			}
			return porting.CardRunSummary{Summary: snap.Summary}, snap.ID, nil
		}
		scanRes, selectedApps, err := debloat.SelectApps(ctx, wt, partName, targets)
		if err != nil {
			return porting.CardRunSummary{}, "", err
		}
		debloatDir, _, err := sysinfo.ReserveUniqueDir(filepath.Join(s.settingsMgr.Get().Paths.ProjectsDir, "porting-outputs", sanitizeDirToken(board.Name, "port"), "debloat"))
		if err != nil {
			return porting.CardRunSummary{}, "", err
		}
		uniqZip := filepath.Join(debloatDir, "debloat-module.zip")
		modRes, err := debloat.BuildModuleZIP(ctx, scanRes, selectedApps, uniqZip)
		if err != nil {
			_ = os.RemoveAll(debloatDir)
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
		outDir, _, err := sysinfo.ReserveUniqueDir(filepath.Join(s.settingsMgr.Get().Paths.ProjectsDir, "porting-outputs", sanitizeDirToken(board.Name, "port"), "root"))
		if err != nil {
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
		projects := s.settingsMgr.Get().Paths.ProjectsDir
		if err := approved.check(board, card, projects); err != nil {
			return porting.CardRunSummary{}, "", err
		}
		if err := approved.checkStored(s.portingStore, board.ID, card.ID, projects); err != nil {
			return porting.CardRunSummary{}, "", err
		}
		cmdStr, workDir, digest := scriptDetails(board, card, projects)
		// Never copy user scripts, command-line arguments or their output into logs.
		res, err := executil.NewRunner(nil).Run(ctx, executil.Request{
			BinaryPath:  "powershell.exe",
			Args:        []string{"-NoProfile", "-ExecutionPolicy", "Bypass", "-Command", cmdStr},
			WorkDir:     workDir,
			Timeout:     10 * time.Minute,
			OutputLimit: 65536,
		})
		s.logger.Info("porting", "已执行本次确认的脚本", fmt.Sprintf("board=%s card=%s digest=%x exit=%d success=%t", board.ID, card.ID, digest, res.ExitCode, err == nil))
		if err != nil {
			if ctx.Err() != nil {
				return porting.CardRunSummary{}, "", ctx.Err()
			}
			return porting.CardRunSummary{}, "", apperr.New(apperr.CodeToolNonZeroExit, "自定义脚本执行失败，请检查脚本及运行目录。", card.ID)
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
		// Match board's selected partition images against super.img logical partition names,
		// and automatically repack any modified unpacked worktrees (ext4/EROFS) into fresh .img files first.
		selectedImgs := collectExportImagePaths(board, nil)
		replMap := make(map[string]string)
		for _, imgPath := range selectedImgs {
			pn := normalizePartToken(filepath.Base(imgPath))
			if pn != "" && pn != "super" {
				replMap[pn] = imgPath
			}
		}
		repackedParts, rErr := s.repackModifiedBoardWorkTrees(ctx, board, donorRoot, baseRoot, rep)
		if rErr != nil {
			return porting.CardRunSummary{}, "", rErr
		}
		var repackedList []string
		for pn, rp := range repackedParts {
			replMap[pn] = rp
			repackedList = append(repackedList, rp)
		}
		var replacements []superimage.Replacement
		for _, p := range supImg.Layout.Partitions {
			norm := normalizePartToken(p.Name)
			if rp, ok := replMap[norm]; ok {
				replacements = append(replacements, superimage.Replacement{Partition: p.Name, Path: rp})
			}
		}
		outDir, _, err := sysinfo.ReserveUniqueDir(filepath.Join(s.settingsMgr.Get().Paths.ProjectsDir, "porting-outputs", sanitizeDirToken(board.Name, "port"), "super"))
		if err != nil {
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
		outPaths := append([]string{repackRes.ImagePath}, repackedList...)
		summary := fmt.Sprintf("Super 重组完成（替换 %d 个逻辑分区，输出 %s）", len(replacements), sysinfo.FormatBytesHuman(uint64(max(int64(0), repackRes.SizeBytes))))
		if len(repackedList) > 0 {
			summary = fmt.Sprintf("Super 重组完成（自动回打包 %d 个已改分区 + 替换 %d 个逻辑分区，输出 %s）", len(repackedList), len(replacements), sysinfo.FormatBytesHuman(uint64(max(int64(0), repackRes.SizeBytes))))
		}
		return porting.CardRunSummary{
			Summary:     summary,
			OutputPaths: outPaths,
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
			keyPath = fallbackAVBKeyPath
			keySHA = fallbackAVBKeySHA
		}
		if keyPath == "" || keySHA == "" {
			return porting.CardRunSummary{}, "", apperr.New(apperr.CodeInvalidPath, "AVB 重签需要指定签名密钥（请先在「AVB 签名」页导入签名密钥，或在卡片详情中选择密钥）。", card.ID)
		}
		outDir, _, err := sysinfo.ReserveUniqueDir(filepath.Join(s.settingsMgr.Get().Paths.ProjectsDir, "porting-outputs", sanitizeDirToken(board.Name, "port"), "avb"))
		if err != nil {
			return porting.CardRunSummary{}, "", err
		}
		outPath := filepath.Join(outDir, filepath.Base(vbmetaSrc))
		flagsStr := strings.TrimSpace(cfgStr(card.Config, "flags"))
		updateHashes := cfgBool(card.Config, "updatePartitionHashes", true)
		var updatedParts []string
		if flagsStr != "" && flagsStr != "keep" {
			fVal, pErr := strconv.ParseUint(flagsStr, 10, 32)
			if pErr != nil || fVal > uint64(avb.FlagDisableAll) {
				_ = os.RemoveAll(outDir)
				return porting.CardRunSummary{}, "", apperr.New(apperr.CodeAVBDescriptorFailed, fmt.Sprintf("无效的 AVB flags 值：%s（仅支持 keep / 0 / 1 / 2 / 3）。", flagsStr), card.ID)
			}
			_, err = avb.SignStandaloneWithFlags(ctx, vbmetaSrc, keyPath, keySHA, uint32(fVal), outPath, rep.Report)
		} else {
			// When keeping flags and vbmeta has hash descriptors matching board partition images,
			// update each matching partition hash descriptor before final signing.
			curSrc := vbmetaSrc
			if updateHashes {
				if vbInsp, iErr := avb.InspectImage(ctx, curSrc); iErr == nil && vbInsp.Metadata != nil {
					candImgs := collectExportImagePaths(board, nil)
					stepIdx := 0
					for _, imgPath := range candImgs {
						pn := normalizePartToken(filepath.Base(imgPath))
						if pn == "" || pn == "super" || pn == "vbmeta" {
							continue
						}
						if !avb.SupportsPartitionHashUpdate(*vbInsp.Metadata, pn) {
							continue
						}
						stepIdx++
						stepOut := filepath.Join(outDir, fmt.Sprintf(".vbmeta-step-%d.img", stepIdx))
						if _, uErr := avb.SignWithPartitionHash(ctx, curSrc, pn, imgPath, keyPath, keySHA, stepOut, rep.Report); uErr != nil {
							_ = os.RemoveAll(outDir)
							return porting.CardRunSummary{}, "", uErr
						}
						curSrc = stepOut
						updatedParts = append(updatedParts, pn)
					}
				}
			}
			if len(updatedParts) > 0 {
				if err = os.Rename(curSrc, outPath); err != nil {
					_ = os.RemoveAll(outDir)
					return porting.CardRunSummary{}, "", err
				}
				// Clean intermediate step files
				for _, de := range func() []os.DirEntry { e, _ := os.ReadDir(outDir); return e }() {
					if strings.HasPrefix(de.Name(), ".vbmeta-step-") {
						_ = os.Remove(filepath.Join(outDir, de.Name()))
					}
				}
			} else {
				_, err = avb.SignStandalone(ctx, vbmetaSrc, keyPath, keySHA, outPath, rep.Report)
			}
		}
		if err != nil {
			_ = os.RemoveAll(outDir)
			return porting.CardRunSummary{}, "", err
		}
		sumMsg := fmt.Sprintf("AVB 重签完成（%s，flags=%s）", filepath.Base(outPath), firstNonEmptyStr(flagsStr, "keep"))
		if len(updatedParts) > 0 {
			sumMsg = fmt.Sprintf("AVB 重签完成（%s，已同步更新分区哈希：%s）", filepath.Base(outPath), strings.Join(updatedParts, ", "))
		}
		return porting.CardRunSummary{
			Summary:     sumMsg,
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
			inactiveSafe := cfgBool(card.Config, "inactiveSlotSafe", false)
			outDir, err := porting.ExportFastbootFolderWithOptions(imgs, filepath.Join(outRoot, stem+"-fastboot"), board.Name, porting.FastbootExportOptions{
				InactiveSlotSafe: inactiveSafe,
			})
			if err != nil {
				return porting.CardRunSummary{}, "", err
			}
			msg := fmt.Sprintf("已导出线刷包目录（%d 镜像）", len(imgs))
			if inactiveSafe {
				msg += "（含 A/B 非活动槽安全刷写与回滚脚本）"
			}
			return porting.CardRunSummary{Summary: msg, OutputPaths: []string{outDir}}, "", nil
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
			expDir, _, err := sysinfo.ReserveUniqueDir(filepath.Join(outRoot, stem+"-images"))
			if err != nil {
				return porting.CardRunSummary{}, "", err
			}
			var exported []string
			for _, img := range imgs {
				dstFile, dst, _, uErr := sysinfo.ReserveUniqueFile(filepath.Join(expDir, filepath.Base(img)), 0o644)
				if uErr != nil {
					_ = os.RemoveAll(expDir)
					return porting.CardRunSummary{}, "", uErr
				}
				srcF, oErr := os.Open(img)
				if oErr != nil {
					_ = dstFile.Close()
					_ = os.RemoveAll(expDir)
					return porting.CardRunSummary{}, "", oErr
				}
				_, cpErr := io.Copy(dstFile, srcF)
				_ = srcF.Close()
				clErr := dstFile.Close()
				if cpErr != nil || clErr != nil {
					_ = os.RemoveAll(expDir)
					if cpErr != nil {
						return porting.CardRunSummary{}, "", cpErr
					}
					return porting.CardRunSummary{}, "", clErr
				}
				exported = append(exported, dst)
			}
			return porting.CardRunSummary{Summary: fmt.Sprintf("已导出 %d 个分区镜像到目录", len(exported)), OutputPaths: []string{expDir}}, "", nil
		}

	case porting.CardOutputReleaseNotes:
		hasContent := strings.TrimSpace(firstNonEmptyStr(cfgStr(card.Config, "donorModel"), board.DonorModel)) != "" ||
			strings.TrimSpace(firstNonEmptyStr(cfgStr(card.Config, "targetModel"), board.TargetModel)) != "" ||
			strings.TrimSpace(cfgStr(card.Config, "requiredBaseVersion")) != "" ||
			strings.TrimSpace(cfgStr(card.Config, "selinuxMode")) != "" ||
			strings.TrimSpace(cfgStr(card.Config, "knownIssues")) != "" ||
			strings.TrimSpace(cfgStr(card.Config, "wontFix")) != "" ||
			strings.TrimSpace(cfgStr(card.Config, "flashSteps")) != "" ||
			strings.TrimSpace(cfgStr(card.Config, "rollbackNote")) != "" ||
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

	return porting.CardRunSummary{}, "", apperr.New(apperr.CodeUnsupportedFormat, fmt.Sprintf("未知或暂不支持的移植卡片类型：%s", card.Type), card.ID)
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

	hasSuper := byPart["super"] != ""
	isFastbootExport := card != nil && card.Type == porting.CardOutputExportFastboot
	superDynamicSet := make(map[string]bool)
	for _, r := range decisionRows {
		if r.InSuper {
			superDynamicSet[normalizePartToken(r.Name)] = true
		}
	}

	list := make([]string, 0, len(order))
	seenPaths := make(map[string]bool, len(order))
	for _, pn := range order {
		if isFastbootExport && hasSuper && pn != "super" && superDynamicSet[pn] {
			continue
		}
		if p := byPart[pn]; p != "" {
			id := pathIdentity(p)
			if seenPaths[id] {
				continue
			}
			seenPaths[id] = true
			list = append(list, p)
		}
	}
	return list
}

// repackModifiedBoardWorkTrees finds unpacked OmniForge partition worktrees (with context/meta.json)
// that were modified by upstream porting cards (prop merge, file patch, fstab, selinux, debloat, etc.)
// and repacks them into fresh ext4/EROFS .img files so CardOutputSuper packs the modified trees.
func (s *Service) repackModifiedBoardWorkTrees(ctx context.Context, board *porting.Board, donorRoot, baseRoot string, rep taskqueue.Reporter) (map[string]string, error) {
	out := make(map[string]string)
	if board == nil {
		return out, nil
	}
	// Collect all file paths modified by upstream cards on this board.
	var touched []string
	for _, c := range board.Cards {
		if !c.Enabled || c.LastRun == nil {
			continue
		}
		for _, f := range c.LastRun.ChangedFiles {
			if strings.TrimSpace(f) != "" {
				touched = append(touched, filepath.Clean(f))
			}
		}
	}
	if len(touched) == 0 {
		return out, nil
	}

	// Map partition name -> chosen side root based on decision_partitions (default donor for system/product, base otherwise).
	sideByPart := make(map[string]string)
	for _, c := range board.Cards {
		if c.Enabled && c.Type == porting.CardDecisionPartitions {
			var rows []porting.PartitionDecisionRow
			if decodeConfigField(c.Config["rows"], &rows) == nil {
				for _, r := range rows {
					pn := normalizePartToken(r.Name)
					if r.Action == "donor" && donorRoot != "" {
						sideByPart[pn] = donorRoot
					} else if (r.Action == "base" || r.Action == "merge") && baseRoot != "" {
						sideByPart[pn] = baseRoot
					}
				}
			}
		}
	}

	// Discover candidate partition projects under donorRoot and baseRoot whose WorkTree contains any touched file.
	roots := []string{}
	if donorRoot != "" {
		roots = append(roots, donorRoot)
	}
	if baseRoot != "" && !strings.EqualFold(filepath.Clean(baseRoot), filepath.Clean(donorRoot)) {
		roots = append(roots, baseRoot)
	}

	toolsDir := s.settingsMgr.Get().Paths.ToolsWorkDir
	seenWorkTree := make(map[string]bool)
	for _, root := range roots {
		partRoots := []string{
			filepath.Join(root, wsDirPartitions),
			filepath.Join(root, "partitions"),
			root,
		}
		for _, pr := range partRoots {
			entries, err := os.ReadDir(pr)
			if err != nil {
				continue
			}
			for _, de := range entries {
				if !de.IsDir() {
					continue
				}
				candDir := filepath.Join(pr, de.Name())
				wtDir := filepath.Join(candDir, "work")
				ctxDir := filepath.Join(candDir, "context")
				if st, sErr := os.Stat(wtDir); sErr != nil || !st.IsDir() {
					continue
				}
				bundle, bErr := fsctx.Load(ctxDir)
				if bErr != nil {
					continue
				}
				wtKey := pathIdentity(wtDir)
				if seenWorkTree[wtKey] {
					continue
				}
				seenWorkTree[wtKey] = true

				pn := normalizePartToken(bundle.Meta.PartitionName)
				if pn == "" {
					pn = normalizePartToken(de.Name())
				}
				if chosenRoot, ok := sideByPart[pn]; ok && !strings.EqualFold(filepath.Clean(chosenRoot), filepath.Clean(root)) {
					continue
				}
				// Check whether any touched file lies inside wtDir (or candDir).
				isTouched := false
				cleanWT := filepath.Clean(wtDir)
				for _, tf := range touched {
					if rel, rErr := filepath.Rel(cleanWT, tf); rErr == nil && rel != "." && filepath.IsLocal(rel) {
						isTouched = true
						break
					}
				}
				if !isTouched {
					continue
				}

				proj := partitionProject{
					Dir:        candDir,
					WorkTree:   wtDir,
					ContextDir: ctxDir,
				}
				unlock, lErr := s.lockProjectContext(ctx, wtDir)
				if lErr != nil {
					return nil, lErr
				}
				switch strings.ToLower(bundle.Meta.FilesystemType) {
				case "erofs":
					exp, rErr := s.executeErofsRepackLocked(ctx, rep, proj, toolsDir, ErofsRepackOptions{
						WorkTree:         wtDir,
						OutputFileName:   pn + ".img",
						OutputSparseMode: "raw",
					})
					unlock()
					if rErr != nil {
						return nil, rErr
					}
					out[pn] = exp.Outcome.ImagePath
				case "ext4":
					exp, rErr := s.executeExt4RepackLocked(ctx, rep, proj, toolsDir, Ext4RepackOptions{
						WorkTree:         wtDir,
						OutputFileName:   pn + ".img",
						SizeMode:         "auto",
						OutputSparseMode: "raw",
					})
					unlock()
					if rErr != nil {
						return nil, rErr
					}
					out[pn] = exp.ImagePath
				default:
					unlock()
				}
			}
		}
	}
	return out, nil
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
