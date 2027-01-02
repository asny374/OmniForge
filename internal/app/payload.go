package app

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	wailsruntime "github.com/wailsapp/wails/v2/pkg/runtime"

	"omniforge/internal/core/apperr"
	"omniforge/internal/core/checkpoint"
	"omniforge/internal/core/payload"
	"omniforge/internal/core/taskqueue"
	"time"
)

const payloadReportsDir = "payload-reports"

// PayloadExtractExport wraps a completed async payload.bin partition extraction task.
type PayloadExtractExport struct {
	Report    *payload.ExtractReport `json:"report"`
	OutputDir string                 `json:"outputDir"`
	ReportDir string                 `json:"reportDir"`
}

// PayloadStructureExport wraps a completed async payload.bin structural generation task.
type PayloadStructureExport struct {
	Result    *payload.StructuralBuildResult `json:"result"`
	OutputDir string                         `json:"outputDir"`
	ReportDir string                         `json:"reportDir"`
}

// PickPayloadFile opens a native file dialog to pick a payload.bin or OTA .zip containing payload.bin.
func (s *Service) PickPayloadFile() Response[string] {
	ctx := s.wailsCtx()
	if ctx == nil {
		return errResp[string](s.logger, "payload", apperr.New(apperr.CodeInternalError, "桌面窗口尚未就绪。", "nil wailsCtx"))
	}
	picked, err := wailsruntime.OpenFileDialog(ctx, wailsruntime.OpenDialogOptions{
		Title: "选择 A/B OTA payload.bin 或包含 payload.bin 的卡刷包 ZIP",
		Filters: []wailsruntime.FileFilter{
			{DisplayName: "OTA Payload (payload.bin / *.zip)", Pattern: "payload.bin;*.bin;*.zip"},
			{DisplayName: "所有文件 (*.*)", Pattern: "*.*"},
		},
	})
	if err != nil {
		return errResp[string](s.logger, "payload", apperr.Wrap(apperr.CodeInvalidPath, "打开 payload.bin 选择器失败。", "", err))
	}
	return okResp(picked)
}

// PickXZBinary opens a native file dialog to pick an optional external xz.exe accelerator.
func (s *Service) PickXZBinary() Response[string] {
	ctx := s.wailsCtx()
	if ctx == nil {
		return errResp[string](s.logger, "payload", apperr.New(apperr.CodeInternalError, "桌面窗口尚未就绪。", "nil wailsCtx"))
	}
	picked, err := wailsruntime.OpenFileDialog(ctx, wailsruntime.OpenDialogOptions{
		Title: "选择外部原生 xz.exe（可选加速）",
		Filters: []wailsruntime.FileFilter{
			{DisplayName: "可执行文件 (*.exe)", Pattern: "*.exe"},
			{DisplayName: "所有文件 (*.*)", Pattern: "*.*"},
		},
	})
	if err != nil {
		return errResp[string](s.logger, "payload", apperr.Wrap(apperr.CodeInvalidPath, "打开 xz.exe 选择器失败。", "", err))
	}
	return okResp(picked)
}

// PickPayloadPartitionImages opens a multi-file dialog to select raw partition images for structural payload.bin generation.
func (s *Service) PickPayloadPartitionImages() Response[[]string] {
	ctx := s.wailsCtx()
	if ctx == nil {
		return errResp[[]string](s.logger, "payload", apperr.New(apperr.CodeInternalError, "桌面窗口尚未就绪。", "nil wailsCtx"))
	}
	picked, err := wailsruntime.OpenMultipleFilesDialog(ctx, wailsruntime.OpenDialogOptions{
		Title: "选择用于 payload.bin 结构生成的分区镜像（仅结构生成，无厂商签名）",
		Filters: []wailsruntime.FileFilter{
			{DisplayName: "分区镜像 (*.img)", Pattern: "*.img"},
			{DisplayName: "所有文件 (*.*)", Pattern: "*.*"},
		},
	})
	if err != nil {
		return errResp[[]string](s.logger, "payload", apperr.Wrap(apperr.CodeInvalidPath, "打开分区镜像多选框失败。", "", err))
	}
	return okResp(picked)
}

// InspectPayload inspects a payload.bin or OTA ZIP strictly read-only.
func (s *Service) InspectPayload(path string) Response[payload.PayloadInspection] {
	res, err := payload.Inspect(context.Background(), path)
	if err != nil {
		return errResp[payload.PayloadInspection](s.logger, "payload", err)
	}
	return okResp(*res)
}

// ExtractPayloadPartitions asynchronously extracts selected (or all) partitions from payload.bin / OTA ZIP.
func (s *Service) ExtractPayloadPartitions(inputPath string, partitions []string, outputRoot, xzToolPath string) Response[string] {
	return s.ExtractPayloadPartitionsAllowIncremental(inputPath, partitions, outputRoot, xzToolPath, false)
}

// ExtractPayloadPartitionsAllowIncremental extracts partitions from payload.bin / OTA ZIP,
// optionally allowing user-confirmed continuation on incremental/delta payloads.
func (s *Service) ExtractPayloadPartitionsAllowIncremental(inputPath string, partitions []string, outputRoot, xzToolPath string, allowIncremental bool) Response[string] {
	s.workspaceMu.RLock()
	defer s.workspaceMu.RUnlock()
	if strings.TrimSpace(inputPath) == "" {
		return errResp[string](s.logger, "payload", apperr.New(apperr.CodeInvalidPath, "请先选择 payload.bin 或 OTA ZIP 文件。", ""))
	}
	outRoot := strings.TrimSpace(outputRoot)
	if outRoot == "" {
		outRoot = s.settingsMgr.Get().Paths.ProjectsDir
	}

	taskName := fmt.Sprintf("OTA Payload 提取 (%s)", filepath.Base(inputPath))
	s.logger.Info("payload", fmt.Sprintf("提交 OTA Payload 提取任务 (%s)", filepath.Base(inputPath)),
		fmt.Sprintf("input=%s partitions=%v outRoot=%s xzTool=%q", inputPath, partitions, outRoot, strings.TrimSpace(xzToolPath)))
	taskID, err := s.queue.Submit("payload_extract", taskName, func(ctx context.Context, rep taskqueue.Reporter) (any, error) {
		if err := os.MkdirAll(outRoot, 0o755); err != nil {
			return nil, apperr.Wrap(apperr.CodeImageUnpackFailed, "无法创建 Payload 提取根目录。", outRoot, err)
		}
		outDir, err := createReadableDir(outRoot, "Payload提取", romWorkspaceLabel(inputPath))
		if err != nil {
			return nil, apperr.Wrap(apperr.CodeImageUnpackFailed, "无法创建 Payload 提取受管目录。", outRoot, err)
		}

		// Create resumable checkpoint record before extraction begins (Spec Section 5 & 9).
		var cpID string
		var cpTok uint64
		defer func() {
			if cpID != "" && cpTok != 0 {
				s.releaseCheckpoint(cpID, cpTok)
			}
		}()
		if s.checkpoints != nil {
			if insp, iErr := payload.Inspect(ctx, inputPath); iErr == nil {
				wantSet := make(map[string]struct{}, len(partitions))
				for _, p := range partitions {
					if t := strings.TrimSpace(p); t != "" {
						wantSet[strings.ToLower(t)] = struct{}{}
					}
				}
				steps := make([]checkpoint.StepRecord, 0, len(insp.Partitions))
				for _, p := range insp.Partitions {
					if len(wantSet) > 0 {
						if _, ok := wantSet[strings.ToLower(p.Name)]; !ok {
							continue
						}
					}
					steps = append(steps, checkpoint.StepRecord{
						Key:    p.Name,
						Label:  p.Name + ".img",
						Status: checkpoint.StepPending,
					})
				}
				cpID = s.nextCheckpointID("cp-payload")
				if tok, ok := s.claimCheckpoint(cpID); ok {
					cpTok = tok
					s.markCheckpointStarted(cpID, cpTok)
				} else {
					cpID = ""
				}
				if sErr := s.checkpoints.Save(&checkpoint.TaskCheckpoint{
					SchemaVersion: checkpoint.SchemaVersion,
					ID:            cpID,
					Kind:          checkpoint.KindPayloadExtract,
					Title:         fmt.Sprintf("OTA Payload 提取 · %s", filepath.Base(inputPath)),
					InputPath:     filepath.Clean(inputPath),
					OutputDir:     outDir,
					Params: map[string]any{
						"xzToolPath":       strings.TrimSpace(xzToolPath),
						"manifestSha256":   insp.ManifestSHA256,
						"inputFileSize":    insp.FileSize,
						"containerKind":    insp.ContainerKind,
						"allowIncremental": allowIncremental,
					},
					Status: checkpoint.StatusInProgress,
					Steps:  steps,
				}); sErr != nil {
					s.logger.Warn("checkpoint", apperr.CodeStateSaveFailed, "创建 Payload 断点检查点失败", sErr.Error())
				}
			}
		}

		res, err := payload.ExtractPartitions(ctx, inputPath, partitions, outDir, payload.ExtractOptions{
			XZToolPath:       strings.TrimSpace(xzToolPath),
			AllowIncremental: allowIncremental,
			OnByteProgress: func(done, total int64) {
				if br, ok := rep.(taskqueue.ByteProgressReporter); ok {
					br.ReportBytes(done, total, "")
				}
			},
			OnPartitionDone: func(p payload.ExtractedPartition) {
				if cpID != "" && s.checkpoints != nil {
					if _, mErr := s.checkpoints.MarkStep(cpID, p.Name, func(st *checkpoint.StepRecord) {
						st.Status = checkpoint.StepCompleted
						st.OutputPath = p.OutputPath
						st.SHA256 = p.ActualSHA256
						st.BytesWritten = p.SizeBytes
						st.ElapsedMs = p.ElapsedMs
						st.CompletedAt = time.Now().Format(time.RFC3339)
					}); mErr != nil {
						s.logger.Warn("checkpoint", apperr.CodeStateSaveFailed, "更新 Payload 分区断点失败", mErr.Error())
					}
				}
			},
		}, func(pct float64, msg string) {
			rep.Report(pct, msg)
		})
		if err != nil {
			if cpID != "" && s.checkpoints != nil {
				if cp, gErr := s.checkpoints.Get(cpID); gErr == nil {
					if ctx.Err() != nil {
						cp.Status = checkpoint.StatusInterrupted
						cp.LastError = "任务已中断，已完成分区已保留，可一键断点续做"
					} else {
						cp.Status = checkpoint.StatusFailed
						cp.LastError = apperr.ToPublic(err).UserMessage
					}
					if sErr := s.checkpoints.Save(cp); sErr != nil {
						s.logger.Warn("checkpoint", apperr.CodeStateSaveFailed, "保存 Payload 失败/中断检查点失败", sErr.Error())
					}
					// Keep partial outDir intact whenever at least one partition finished so resume skips it!
					if cp.CompletedCnt == 0 {
						_ = os.RemoveAll(outDir)
					} else if rErr := s.recordProjectOutput(outDir); rErr != nil {
						s.logger.Warn("payload", apperr.CodeStateSaveFailed, "登记部分 Payload 输出目录失败", rErr.Error())
					}
					return nil, err
				}
			}
			_ = os.RemoveAll(outDir)
			return nil, err
		}

		if rErr := s.recordProjectOutput(outDir); rErr != nil {
			s.logger.Warn("payload", apperr.CodeStateSaveFailed, "登记 Payload 提取输出目录失败", rErr.Error())
		}

		if cpID != "" && s.checkpoints != nil {
			if cp, gErr := s.checkpoints.Get(cpID); gErr == nil {
				cp.Status = checkpoint.StatusCompleted
				cp.Percent = 100
				cp.CompletedAt = time.Now().Format(time.RFC3339)
				if sErr := s.checkpoints.Save(cp); sErr != nil {
					s.logger.Warn("checkpoint", apperr.CodeStateSaveFailed, "保存 Payload 完成检查点失败", sErr.Error())
				}
			}
		}

		reportDir := s.archivePayloadReport("提取-", res, res.ReportMDPath)
		s.logger.Info("payload", fmt.Sprintf("payload.bin 提取完成（%d 分区，%.1f MB/s，XZ=%s）", len(res.Partitions), res.OverallThroughput, res.XZDecoderMode),
			fmt.Sprintf("input=%s\noutDir=%s\nreportDir=%s\ntotalBytes=%d\npartitions=%d", inputPath, outDir, reportDir, res.TotalBytes, len(res.Partitions)))
		return PayloadExtractExport{
			Report:    res,
			OutputDir: outDir,
			ReportDir: reportDir,
		}, nil
	})
	if err != nil {
		return errResp[string](s.logger, "payload", err)
	}
	return okResp(taskID)
}

// GeneratePayloadStructure asynchronously builds an unsigned structural payload.bin from raw partition images
// and clearly records Spec Section 11 item 1 signing limitations.
func (s *Service) GeneratePayloadStructure(partitionPaths []string, outputRoot string) Response[string] {
	s.workspaceMu.RLock()
	defer s.workspaceMu.RUnlock()
	cleanPaths := make([]string, 0, len(partitionPaths))
	for _, p := range partitionPaths {
		if t := strings.TrimSpace(p); t != "" {
			cleanPaths = append(cleanPaths, t)
		}
	}
	if len(cleanPaths) == 0 {
		return errResp[string](s.logger, "payload", apperr.New(apperr.CodeInvalidPath, "请至少选择一个有效的分区 .img 文件用于 payload.bin 结构生成。", ""))
	}
	partitionPaths = cleanPaths
	outRoot := strings.TrimSpace(outputRoot)
	if outRoot == "" {
		outRoot = s.settingsMgr.Get().Paths.ProjectsDir
	}

	taskID, err := s.queue.Submit("payload_generate", fmt.Sprintf("Payload 结构生成 (%d 分区 · 无签名)", len(partitionPaths)), func(ctx context.Context, rep taskqueue.Reporter) (any, error) {
		if err := os.MkdirAll(outRoot, 0o755); err != nil {
			return nil, apperr.Wrap(apperr.CodeImageRepackFailed, "无法创建 Payload 结构生成根目录。", outRoot, err)
		}
		structLabel := fmt.Sprintf("%d分区", len(partitionPaths))
		if len(partitionPaths) == 1 {
			structLabel = inferPartitionLabelFromSource(partitionPaths[0])
		}
		outDir, err := createReadableDir(outRoot, "Payload结构", structLabel)
		if err != nil {
			return nil, apperr.Wrap(apperr.CodeImageRepackFailed, "无法创建 Payload 结构受管目录。", outRoot, err)
		}

		res, err := payload.BuildStructuralPayload(ctx, partitionPaths, outDir, 4096, func(pct float64, msg string) {
			rep.Report(pct, msg)
		})
		if err != nil {
			_ = os.RemoveAll(outDir)
			return nil, err
		}
		if rErr := s.recordProjectOutput(outDir); rErr != nil {
			s.logger.Warn("payload", apperr.CodeStateSaveFailed, "登记 Payload 结构输出目录失败", rErr.Error())
		}
		reportDir := s.archivePayloadReport("结构-", res, "")
		s.logger.Warn("payload", "", fmt.Sprintf("已生成无签名结构 payload.bin（%d 分区）：%s", res.PartitionCount, res.SigningLimitation), res.OutputPath)
		return PayloadStructureExport{
			Result:    res,
			OutputDir: outDir,
			ReportDir: reportDir,
		}, nil
	})
	if err != nil {
		return errResp[string](s.logger, "payload", err)
	}
	return okResp(taskID)
}

// InspectRemotePayloadURL inspects a remote HTTP/HTTPS OTA ZIP or raw payload.bin via HTTP Range strictly read-only.
func (s *Service) InspectRemotePayloadURL(rawURL string) Response[payload.PayloadInspection] {
	res, err := payload.InspectRemotePayload(context.Background(), rawURL)
	if err != nil {
		return errResp[payload.PayloadInspection](s.logger, "payload", err)
	}
	s.logger.Info("payload", fmt.Sprintf("远程 OTA Payload 解析完成（%s，共 %d 分区）", res.ContainerKind, len(res.Partitions)),
		fmt.Sprintf("url=%s size=%d incremental=%t", res.InputPath, res.FileSize, res.IsIncremental))
	return okResp(res)
}

// ExtractRemotePayloadPartitions asynchronously extracts selected partitions directly from a remote
// HTTP/HTTPS OTA ZIP or raw payload.bin URL via HTTP Range requests into a managed `Payload远程提取-*` directory.
func (s *Service) ExtractRemotePayloadPartitions(req payload.RemoteExtractRequest, outputRoot string) Response[string] {
	s.workspaceMu.RLock()
	defer s.workspaceMu.RUnlock()

	if strings.TrimSpace(req.URL) == "" {
		return errResp[string](s.logger, "payload", apperr.New(apperr.CodeInvalidPath, "请提供远程 OTA ZIP 或 payload.bin 的 HTTP/HTTPS 链接。", ""))
	}
	outRoot := strings.TrimSpace(outputRoot)
	if outRoot == "" {
		outRoot = strings.TrimSpace(req.OutputDir)
	}
	if outRoot == "" {
		outRoot = s.settingsMgr.Get().Paths.ProjectsDir
	}

	runReq := req
	taskName := "远程 OTA Payload 提取"
	if len(runReq.Partitions) > 0 {
		taskName = fmt.Sprintf("远程 OTA Payload 提取（%d 分区）", len(runReq.Partitions))
	}

	taskID, err := s.queue.Submit("payload_remote_extract", taskName, func(ctx context.Context, rep taskqueue.Reporter) (any, error) {
		rep.Report(1, "正在准备远程 Payload 提取目录")
		if err := os.MkdirAll(outRoot, 0o755); err != nil {
			return nil, apperr.Wrap(apperr.CodeImageUnpackFailed, "无法创建远程 Payload 提取根目录。", outRoot, err)
		}
		canonRoot, err := canonicalDir(outRoot)
		if err != nil {
			return nil, err
		}
		outDir, err := createReadableDir(canonRoot, "Payload远程提取", romWorkspaceLabel(runReq.URL))
		if err != nil {
			return nil, apperr.Wrap(apperr.CodeImageUnpackFailed, "无法创建远程 Payload 受管目录。", canonRoot, err)
		}
		canonDir, cErr := canonicalDir(outDir)
		if cErr != nil {
			canonDir = outDir
		}
		if err := s.recordProjectOutput(canonDir); err != nil {
			_ = os.RemoveAll(outDir)
			return nil, err
		}
		complete := false
		defer func() {
			if !complete {
				_ = os.RemoveAll(outDir)
				s.removeProjectOutputRecord(canonDir)
			}
		}()

		runReq.OutputDir = outDir
		res, err := payload.ExtractRemotePayload(ctx, runReq, rep.Report)
		if err != nil {
			return nil, err
		}
		complete = true
		s.logger.Info("payload", fmt.Sprintf("远程 OTA Payload 提取完成（%d 分区，HTTP 传输 %d 字节 / %d 次请求）",
			len(res.Partitions), res.HTTPBytesTransferred, res.HTTPRequests),
			fmt.Sprintf("url=%s outDir=%s totalBytes=%d", res.URL, res.OutputDir, res.TotalBytes))
		return res, nil
	})
	if err != nil {
		return errResp[string](s.logger, "payload", err)
	}
	return okResp(taskID)
}

func (s *Service) archivePayloadReport(prefix string, payloadObj any, mdPath string) string {
	root := filepath.Join(s.dataRoot, payloadReportsDir)
	_ = os.MkdirAll(root, 0o755)
	dir, err := os.MkdirTemp(root, prefix)
	if err != nil {
		return root
	}
	if raw, jErr := json.MarshalIndent(payloadObj, "", "  "); jErr == nil {
		_ = os.WriteFile(filepath.Join(dir, "payload-report.json"), raw, 0o644)
	}
	if mdPath != "" {
		if raw, err := os.ReadFile(mdPath); err == nil {
			_ = os.WriteFile(filepath.Join(dir, "payload-report.md"), raw, 0o644)
		}
	}
	return dir
}
