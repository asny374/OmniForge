package app

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"time"

	"omniforge/internal/core/apperr"
	"omniforge/internal/core/checkpoint"
	"omniforge/internal/core/payload"
	"omniforge/internal/core/taskqueue"
)

const checkpointsDir = "checkpoints"

var checkpointIDSeq atomic.Uint64

func (s *Service) nextCheckpointID(prefix string) string {
	return fmt.Sprintf("%s-%d-%d", prefix, time.Now().UnixNano(), checkpointIDSeq.Add(1))
}

type activeCheckpointClaim struct {
	token   uint64
	taskID  string
	started bool
}

func (s *Service) claimCheckpoint(cpID string) (uint64, bool) {
	s.cpMu.Lock()
	defer s.cpMu.Unlock()
	if s.activeCheckpoints == nil {
		s.activeCheckpoints = make(map[string]*activeCheckpointClaim)
	}
	if _, busy := s.activeCheckpoints[cpID]; busy {
		return 0, false
	}
	s.cpSeq++
	tok := s.cpSeq
	s.activeCheckpoints[cpID] = &activeCheckpointClaim{token: tok}
	return tok, true
}

func (s *Service) bindCheckpointTask(cpID string, tok uint64, taskID string) {
	if cpID == "" || taskID == "" {
		return
	}
	var rollbackID string
	s.cpMu.Lock()
	claim := s.activeCheckpoints[cpID]
	if claim != nil && claim.token == tok {
		claim.taskID = taskID
		if s.taskCheckpoints == nil {
			s.taskCheckpoints = make(map[string]string)
		}
		s.taskCheckpoints[taskID] = cpID
		// If the queued task was cancelled before bind ran, immediately release & roll back.
		if !claim.started && s.queue != nil {
			if snap, ok := s.queue.Get(taskID); ok && snap.Status == taskqueue.StatusCancelled && snap.StartedAt == "" {
				delete(s.activeCheckpoints, cpID)
				delete(s.taskCheckpoints, taskID)
				rollbackID = cpID
			}
		}
	}
	s.cpMu.Unlock()
	if rollbackID != "" {
		s.rollbackCheckpointToInterrupted(rollbackID, "排队中的断点续做任务已取消，可重新续做")
	}
}

func (s *Service) markCheckpointStarted(cpID string, tok uint64) {
	if cpID == "" {
		return
	}
	s.cpMu.Lock()
	if claim := s.activeCheckpoints[cpID]; claim != nil && claim.token == tok {
		claim.started = true
	}
	s.cpMu.Unlock()
}

func (s *Service) releaseCheckpoint(cpID string, tok uint64) {
	if cpID == "" {
		return
	}
	s.cpMu.Lock()
	if claim := s.activeCheckpoints[cpID]; claim != nil && (tok == 0 || claim.token == tok) {
		if claim.taskID != "" {
			delete(s.taskCheckpoints, claim.taskID)
		}
		delete(s.activeCheckpoints, cpID)
	}
	s.cpMu.Unlock()
}

func (s *Service) rollbackCheckpointToInterrupted(cpID, reason string) {
	if cpID == "" || s.checkpoints == nil {
		return
	}
	latest, err := s.checkpoints.Get(cpID)
	if err != nil || latest == nil {
		return
	}
	if latest.Status == checkpoint.StatusInProgress {
		latest.Status = checkpoint.StatusInterrupted
		if reason != "" {
			latest.LastError = reason
		}
		if sErr := s.checkpoints.Save(latest); sErr != nil {
			s.logger.Warn("checkpoint", apperr.CodeStateSaveFailed, "回滚断点状态为已中断失败", sErr.Error())
		}
	}
}

func (s *Service) onTaskSnapshot(snap taskqueue.TaskSnapshot) {
	if snap.Status == taskqueue.StatusCancelled && snap.StartedAt == "" {
		s.handleQueuedCheckpointCancel(snap.ID)
	}
	s.updateTrayForTask(snap)
}

func (s *Service) handleQueuedCheckpointCancel(taskID string) {
	if taskID == "" {
		return
	}
	var rollbackID string
	s.cpMu.Lock()
	if cpID, ok := s.taskCheckpoints[taskID]; ok {
		claim := s.activeCheckpoints[cpID]
		if claim != nil && claim.taskID == taskID && !claim.started {
			// Verify the task was cancelled while queued (never started).
			if s.queue != nil {
				if snap, exists := s.queue.Get(taskID); exists && snap.Status == taskqueue.StatusCancelled && snap.StartedAt == "" {
					delete(s.activeCheckpoints, cpID)
					delete(s.taskCheckpoints, taskID)
					rollbackID = cpID
				}
			}
		}
	}
	s.cpMu.Unlock()
	if rollbackID != "" {
		s.rollbackCheckpointToInterrupted(rollbackID, "排队中的断点续做任务已取消，可重新续做")
	}
}

// ListTaskCheckpoints returns all persisted resumable task checkpoints (newest first).
func (s *Service) ListTaskCheckpoints() Response[[]checkpoint.TaskCheckpoint] {
	if s.checkpoints == nil {
		return okResp([]checkpoint.TaskCheckpoint{})
	}
	list, err := s.checkpoints.List()
	if err != nil {
		return errResp[[]checkpoint.TaskCheckpoint](s.logger, "checkpoint", err)
	}
	return okResp(list)
}

// DeleteTaskCheckpoint removes one persisted checkpoint record from disk (does not delete user output files).
// Check and deletion happen atomically under cpMu so an active run cannot lose its checkpoint mid-flight.
func (s *Service) DeleteTaskCheckpoint(id string) Response[bool] {
	if s.checkpoints == nil {
		return okResp(false)
	}
	cleanID := strings.TrimSpace(id)
	s.cpMu.Lock()
	defer s.cpMu.Unlock()
	if _, active := s.activeCheckpoints[cleanID]; active {
		return errResp[bool](s.logger, "checkpoint", apperr.New(apperr.CodeBlocked, "该断点正在被运行中的任务占用，请等待任务结束或取消后再删除。", cleanID))
	}
	if err := s.checkpoints.Delete(cleanID); err != nil {
		return errResp[bool](s.logger, "checkpoint", err)
	}
	return okResp(true)
}

// ClearCompletedCheckpoints removes all completed checkpoint records from disk.
func (s *Service) ClearCompletedCheckpoints() Response[int] {
	if s.checkpoints == nil {
		return okResp(0)
	}
	n, err := s.checkpoints.ClearCompleted()
	if err != nil {
		return errResp[int](s.logger, "checkpoint", err)
	}
	return okResp(n)
}

// ResumeTaskCheckpoint resumes an interrupted or failed long-running task from its persisted checkpoint,
// verifying intact already-completed step outputs on disk so completed work is skipped (Spec Section 5 & 9).
func (s *Service) ResumeTaskCheckpoint(id string) Response[string] {
	if s.checkpoints == nil {
		return errResp[string](s.logger, "checkpoint", apperr.New(apperr.CodeInternalError, "断点存储未初始化。", ""))
	}
	cleanID := strings.TrimSpace(id)
	tok, claimed := s.claimCheckpoint(cleanID)
	if !claimed {
		return errResp[string](s.logger, "checkpoint", apperr.New(apperr.CodeStateSaveFailed, "该任务正在运行中，请勿重复启动。", cleanID))
	}
	cp, err := s.checkpoints.Get(cleanID)
	if err != nil {
		s.releaseCheckpoint(cleanID, tok)
		return errResp[string](s.logger, "checkpoint", err)
	}
	if cp.Status == checkpoint.StatusCompleted {
		s.releaseCheckpoint(cleanID, tok)
		return errResp[string](s.logger, "checkpoint", apperr.New(apperr.CodeInvalidPath, "该任务检查点已完成，无需续做。", cleanID))
	}
	if cp.Status == checkpoint.StatusInProgress {
		s.releaseCheckpoint(cleanID, tok)
		return errResp[string](s.logger, "checkpoint", apperr.New(apperr.CodeStateSaveFailed, "该任务正在运行中，请勿重复启动。", cleanID))
	}

	switch cp.Kind {
	case checkpoint.KindPayloadExtract:
		return s.resumePayloadExtractCheckpoint(cp, tok)
	case checkpoint.KindSchemeRun:
		return s.resumeSchemeCheckpoint(cp, tok)
	default:
		s.releaseCheckpoint(cleanID, tok)
		return errResp[string](s.logger, "checkpoint", apperr.New(apperr.CodeUnsupportedFormat, fmt.Sprintf("不支持续做任务类型：%s", cp.Kind), cp.Kind))
	}
}

func (s *Service) resumePayloadExtractCheckpoint(cp *checkpoint.TaskCheckpoint, tok uint64) Response[string] {
	submitted := false
	markedInProgress := false
	defer func() {
		if !submitted {
			if markedInProgress {
				s.rollbackCheckpointToInterrupted(cp.ID, "断点续做任务未能入队，已恢复为可续做状态")
			}
			s.releaseCheckpoint(cp.ID, tok)
		}
	}()

	s.workspaceMu.RLock()
	defer s.workspaceMu.RUnlock()
	xzTool, _ := cp.Params["xzToolPath"].(string)
	allowIncremental, _ := cp.Params["allowIncremental"].(bool)

	// Re-inspect the current input payload BEFORE trusting any previously extracted partition
	// so swapping a different firmware package into InputPath can NEVER mix partitions across packages.
	insp, iErr := payload.Inspect(context.Background(), cp.InputPath)
	if iErr != nil {
		return errResp[string](s.logger, "checkpoint", iErr)
	}
	if expectedManifest, _ := cp.Params["manifestSha256"].(string); strings.TrimSpace(expectedManifest) != "" {
		if !strings.EqualFold(strings.TrimSpace(expectedManifest), insp.ManifestSHA256) {
			return errResp[string](s.logger, "checkpoint", apperr.New(
				apperr.CodeCorruptedInput,
				"当前输入文件与断点记录的原固件包不一致（Payload 清单指纹已变更），已拒绝断点续做以防止混用不同固件包的分区。",
				fmt.Sprintf("input=%s expectedManifest=%s actualManifest=%s", cp.InputPath, expectedManifest, insp.ManifestSHA256),
			))
		}
	}
	if rawSize, ok := cp.Params["inputFileSize"]; ok {
		var expectedSize int64
		switch v := rawSize.(type) {
		case float64:
			expectedSize = int64(v)
		case int64:
			expectedSize = v
		case int:
			expectedSize = int64(v)
		}
		if expectedSize > 0 && expectedSize != insp.FileSize {
			return errResp[string](s.logger, "checkpoint", apperr.New(
				apperr.CodeCorruptedInput,
				"当前输入文件大小与断点记录的原固件包不一致，已拒绝断点续做以防止混用不同固件包的分区。",
				fmt.Sprintf("input=%s expectedSize=%d actualSize=%d", cp.InputPath, expectedSize, insp.FileSize),
			))
		}
	}

	curPartMap := make(map[string]payload.PartitionSummary, len(insp.Partitions))
	for _, p := range insp.Partitions {
		curPartMap[strings.ToLower(p.Name)] = p
	}

	// Verify already-completed partitions on disk (with SHA-256 check) AND cross-check against
	// the current payload manifest's declared partition size and SHA-256!
	skipMap, remaining := checkpoint.VerifyCompletedSteps(cp, true)
	for key, rec := range skipMap {
		curPart, exists := curPartMap[strings.ToLower(key)]
		if !exists {
			return errResp[string](s.logger, "checkpoint", apperr.New(
				apperr.CodeCorruptedInput,
				fmt.Sprintf("当前固件包中已不存在断点记录的已完成分区 %q，疑似更换了不同固件包，已拒绝续做以防混用分区。", key),
				cp.InputPath,
			))
		}
		if curPart.SizeBytes > 0 && uint64(rec.BytesWritten) != curPart.SizeBytes {
			return errResp[string](s.logger, "checkpoint", apperr.New(
				apperr.CodeCorruptedInput,
				fmt.Sprintf("已提取分区 %q 的字节数（%d）与当前固件包清单声明（%d）不一致，疑似更换了不同固件包，已拒绝续做。", key, rec.BytesWritten, curPart.SizeBytes),
				cp.InputPath,
			))
		}
		if curPart.DeclaredSHA256 != "" && !strings.EqualFold(rec.SHA256, curPart.DeclaredSHA256) {
			return errResp[string](s.logger, "checkpoint", apperr.New(
				apperr.CodeCorruptedInput,
				fmt.Sprintf("已提取分区 %q 的 SHA-256 与当前固件包清单声明不一致，疑似更换了不同固件包，已拒绝续做以防混用分区。", key),
				fmt.Sprintf("partition=%s cached=%s manifest=%s", key, rec.SHA256, curPart.DeclaredSHA256),
			))
		}
	}
	if cp.Params == nil {
		cp.Params = make(map[string]any)
	}
	cp.Params["manifestSha256"] = insp.ManifestSHA256
	cp.Params["inputFileSize"] = insp.FileSize
	cp.Params["containerKind"] = insp.ContainerKind
	cp.ResumedTimes++
	cp.Status = checkpoint.StatusInProgress
	cp.LastError = ""
	if err := s.checkpoints.Save(cp); err != nil {
		return errResp[string](s.logger, "checkpoint", err)
	}
	markedInProgress = true

	taskName := fmt.Sprintf("断点续做 · %s（跳过 %d / 剩余 %d 分区）", filepath.Base(cp.InputPath), len(skipMap), len(remaining))
	taskID, err := s.queue.Submit("payload_extract", taskName, func(ctx context.Context, rep taskqueue.Reporter) (any, error) {
		s.markCheckpointStarted(cp.ID, tok)
		finished := false
		defer func() {
			if !finished {
				s.rollbackCheckpointToInterrupted(cp.ID, "断点续做任务中断，已恢复为可续做状态")
			}
			s.releaseCheckpoint(cp.ID, tok)
		}()

		if err := os.MkdirAll(cp.OutputDir, 0o755); err != nil {
			return nil, apperr.Wrap(apperr.CodeImageUnpackFailed, "无法恢复输出目录。", cp.OutputDir, err)
		}
		if err := s.recordProjectOutput(cp.OutputDir); err != nil {
			s.logger.Warn("checkpoint", apperr.CodeStateSaveFailed, "登记断点续做输出目录失败", err.Error())
		}

		var extractedParts []payload.ExtractedPartition
		for _, st := range cp.Steps {
			if rec, skipped := skipMap[st.Key]; skipped {
				curPart := curPartMap[strings.ToLower(rec.Key)]
				declared := curPart.DeclaredSHA256
				verified := declared != "" && strings.EqualFold(rec.SHA256, declared)
				extractedParts = append(extractedParts, payload.ExtractedPartition{
					Name:           rec.Key,
					OutputPath:     rec.OutputPath,
					SizeBytes:      rec.BytesWritten,
					DeclaredSHA256: declared,
					ActualSHA256:   rec.SHA256,
					Verified:       verified,
					ElapsedMs:      0,
				})
			}
		}

		var repRes *payload.ExtractReport
		if len(remaining) > 0 {
			var skippedBytes int64
			for _, p := range extractedParts {
				skippedBytes += p.SizeBytes
			}
			rep.Report(5, fmt.Sprintf("断点续做：已验证跳过 %d 个已完成分区，继续提取剩余 %d 个分区", len(skipMap), len(remaining)))
			subRes, eErr := payload.ExtractPartitions(ctx, cp.InputPath, remaining, cp.OutputDir, payload.ExtractOptions{
				XZToolPath:       strings.TrimSpace(xzTool),
				AllowIncremental: allowIncremental,
				OnByteProgress: func(done, total int64) {
					if br, ok := rep.(taskqueue.ByteProgressReporter); ok {
						br.ReportBytes(skippedBytes+done, skippedBytes+total, "")
					}
				},
				OnPartitionDone: func(p payload.ExtractedPartition) {
					if _, mErr := s.checkpoints.MarkStep(cp.ID, p.Name, func(st *checkpoint.StepRecord) {
						st.Status = checkpoint.StepCompleted
						st.OutputPath = p.OutputPath
						st.SHA256 = p.ActualSHA256
						st.BytesWritten = p.SizeBytes
						st.ElapsedMs = p.ElapsedMs
						st.CompletedAt = time.Now().Format(time.RFC3339)
						st.ErrorMessage = ""
					}); mErr != nil {
						s.logger.Warn("checkpoint", apperr.CodeStateSaveFailed, "更新断点续做分区进度失败", mErr.Error())
					}
				},
			}, func(pct float64, msg string) {
				rep.Report(pct, msg)
			})
			if eErr != nil {
				latest, _ := s.checkpoints.Get(cp.ID)
				if latest != nil {
					if ctx.Err() != nil {
						latest.Status = checkpoint.StatusInterrupted
						latest.LastError = "任务被中断，已完成分区已保留，可继续断点续做"
					} else {
						latest.Status = checkpoint.StatusFailed
						latest.LastError = apperr.ToPublic(eErr).UserMessage
					}
					if sErr := s.checkpoints.Save(latest); sErr != nil {
						s.logger.Warn("checkpoint", apperr.CodeStateSaveFailed, "保存中断/失败断点状态失败", sErr.Error())
					}
					finished = true
				}
				return nil, eErr
			}
			extractedParts = append(extractedParts, subRes.Partitions...)
			repRes = subRes
			repRes.Partitions = extractedParts
		} else {
			var totalBytes int64
			for _, p := range extractedParts {
				totalBytes += p.SizeBytes
			}
			repRes = &payload.ExtractReport{
				InputPath:     cp.InputPath,
				ContainerKind: "payload_bin",
				OutputDir:     cp.OutputDir,
				XZDecoderMode: "resumed_cached",
				Partitions:    extractedParts,
				TotalBytes:    totalBytes,
				CompletedAt:   time.Now().Format(time.RFC3339),
			}
			rep.Report(100, fmt.Sprintf("所有 %d 个分区均已验证完整存在，无需重复提取", len(extractedParts)))
		}

		latest, _ := s.checkpoints.Get(cp.ID)
		if latest != nil {
			latest.Status = checkpoint.StatusCompleted
			latest.Percent = 100
			latest.CompletedAt = time.Now().Format(time.RFC3339)
			latest.LastError = ""
			if sErr := s.checkpoints.Save(latest); sErr != nil {
				s.logger.Warn("checkpoint", apperr.CodeStateSaveFailed, "保存已完成断点状态失败", sErr.Error())
			}
		}
		finished = true

		reportDir := s.archivePayloadReport("续做提取-", repRes, repRes.ReportMDPath)
		s.logger.Info("checkpoint", fmt.Sprintf("断点续做完成（%s：跳过 %d 分区，新提 %d 分区）", cp.ID, len(skipMap), len(remaining)), cp.OutputDir)
		return PayloadExtractExport{
			Report:    repRes,
			OutputDir: cp.OutputDir,
			ReportDir: reportDir,
		}, nil
	})
	if err != nil {
		return errResp[string](s.logger, "checkpoint", err)
	}
	submitted = true
	s.bindCheckpointTask(cp.ID, tok, taskID)
	return okResp(taskID)
}

func (s *Service) resumeSchemeCheckpoint(cp *checkpoint.TaskCheckpoint, tok uint64) Response[string] {
	rawYAML, _ := cp.Params["rawYaml"].(string)
	schemeID, _ := cp.Params["schemeId"].(string)
	model, _ := cp.Params["model"].(string)
	version, _ := cp.Params["version"].(string)
	var partitions []string
	if rawParts, ok := cp.Params["partitions"].([]any); ok {
		for _, item := range rawParts {
			if str, ok := item.(string); ok && strings.TrimSpace(str) != "" {
				partitions = append(partitions, str)
			}
		}
	}
	outRoot := filepath.Dir(cp.OutputDir)
	confirmed, _ := cp.Params["confirmRunCommand"].(bool)
	var approvedHashes []string
	if rawHashes, ok := cp.Params["approvedCommandHashes"].([]any); ok {
		for _, item := range rawHashes {
			if str, ok := item.(string); ok && strings.TrimSpace(str) != "" {
				approvedHashes = append(approvedHashes, strings.TrimSpace(str))
			}
		}
	}
	// REQ-08: Fail CLOSED if scheme inspection fails or if checkpoint lacks matching approvedCommandHashes.
	if confirmed {
		insp := s.InspectSchemeRunCommandsDetailed(schemeID, rawYAML)
		if !insp.OK {
			confirmed = false
		} else if len(insp.Data.Commands) > 0 {
			if verifyApprovedCommandHashes(insp.Data.Commands, approvedHashes) != nil {
				confirmed = false
			}
		}
	}

	return s.runSchemePipelineWithCheckpoint(SchemeRunRequest{
		SchemeID:              schemeID,
		RawYAML:               rawYAML,
		PackagePath:           cp.InputPath,
		Model:                 model,
		Version:               version,
		Partitions:            partitions,
		OutputRoot:            outRoot,
		ConfirmRunCommand:     confirmed,
		ApprovedCommandHashes: approvedHashes,
	}, cp.ID, tok)
}
