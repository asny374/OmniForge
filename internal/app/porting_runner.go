package app

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"omniforge/internal/core/apperr"
	"omniforge/internal/core/bootimg"
	"omniforge/internal/core/porting"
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
	if s.portingSnaps == nil || s.portingStore == nil {
		s.workspaceMu.RUnlock()
		return errResp[porting.Board](s.logger, "porting", apperr.New(apperr.CodeInternalError, "移植快照服务未初始化。", ""))
	}
	s.portingRunMu.Lock()
	_, boardRunning := s.portingActiveBoards[boardID]
	s.portingRunMu.Unlock()
	if boardRunning {
		s.workspaceMu.RUnlock()
		return errResp[porting.Board](s.logger, "porting", apperr.New(apperr.CodeBlocked, "当前移植看板正在运行中，请先等待完成或停止运行后再回滚快照。", boardID))
	}
	board, err := s.portingStore.Get(boardID)
	if err != nil {
		s.workspaceMu.RUnlock()
		return errResp[porting.Board](s.logger, "porting", err)
	}
	allowedRoots := collectBoardAllowedWorkRoots(&board)
	lockCtx, lockCancel := context.WithTimeout(context.Background(), 30*time.Second)
	unlockRoots, lErr := s.lockProjectContexts(lockCtx, allowedRoots)
	lockCancel()
	if lErr != nil {
		s.workspaceMu.RUnlock()
		return errResp[porting.Board](s.logger, "porting", lErr)
	}

	// Re-check active board status after acquiring project locks.
	s.portingRunMu.Lock()
	_, boardRunning = s.portingActiveBoards[boardID]
	s.portingRunMu.Unlock()
	if boardRunning {
		unlockRoots()
		s.workspaceMu.RUnlock()
		return errResp[porting.Board](s.logger, "porting", apperr.New(apperr.CodeBlocked, "当前移植看板正在运行中，请先等待完成或停止运行后再回滚快照。", boardID))
	}

	manifest, err := s.portingSnaps.Restore(boardID, snapshotID, allowedRoots)
	unlockRoots()
	s.workspaceMu.RUnlock()
	if err != nil {
		return errResp[porting.Board](s.logger, "porting", err)
	}

	// Re-fetch latest board under write lock so concurrent edits to other cards are preserved cleanly.
	s.workspaceMu.Lock()
	latest, gErr := s.portingStore.Get(boardID)
	if gErr != nil {
		s.workspaceMu.Unlock()
		return errResp[porting.Board](s.logger, "porting", gErr)
	}
	for i := range latest.Cards {
		if latest.Cards[i].SnapshotID == snapshotID {
			latest.Cards[i].Status = porting.StatusConfigured
			latest.Cards[i].Subtitle = fmt.Sprintf("已回滚到执行前状态（%s）", manifest.RestoredAt)
		}
	}
	saved, err := s.portingStore.Save(latest)
	s.workspaceMu.Unlock()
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
	lockCtx, lockCancel := context.WithTimeout(context.Background(), 30*time.Second)
	unlockRoots, lErr := s.lockProjectContexts(lockCtx, allowedRoots)
	lockCancel()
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
	var lockTargets []string
	if target := derivePortingCardWriteLockTarget(board, card, projects); target != "" {
		lockTargets = append(lockTargets, target)
	}
	if card.Type == porting.CardOutputSuper {
		donorRoot, baseRoot := resolveBoardRoots(board)
		lockTargets = append(lockTargets, collectBoardRepackWorkTrees(board, donorRoot, baseRoot)...)
	}
	alreadyLocked := make(map[string]bool, len(lockTargets))
	if len(lockTargets) > 0 {
		// Acquire ALL targets in ONE canonical sorted multi-lock call so CardOutputSuper never nests locks out of order.
		unlock, err := s.lockProjectContexts(ctx, lockTargets)
		if err != nil {
			return porting.CardRunSummary{}, "", err
		}
		defer unlock()
		for _, lt := range lockTargets {
			if k := projectLockKey(lt); k != "" {
				alreadyLocked[k] = true
			}
		}
	}
	if err := ctx.Err(); err != nil {
		return porting.CardRunSummary{}, "", err
	}
	return s.executeSinglePortingCard(ctx, board, card, rep, keyPath, keySHA, approved, alreadyLocked)
}
