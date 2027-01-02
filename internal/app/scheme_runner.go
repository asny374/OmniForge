package app

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	wailsruntime "github.com/wailsapp/wails/v2/pkg/runtime"

	"omniforge/internal/core/apperr"
	"omniforge/internal/core/checkpoint"
	"omniforge/internal/core/rommeta"
	"omniforge/internal/core/scheme"
	"omniforge/internal/core/settings"
	"omniforge/internal/core/taskqueue"
)

const (
	schemeReportsDir      = "scheme-reports"
	maxSchemeRunCmdArgs   = 64
	maxSchemeRunCmdArgLen = 4096
)

// SchemeRunRequest configures a real execution of a YAML scheme pipeline (Spec Section 4).
type SchemeRunRequest struct {
	SchemeID              string   `json:"schemeId,omitempty"`
	RawYAML               string   `json:"rawYaml,omitempty"`
	PackagePath           string   `json:"packagePath"`
	Model                 string   `json:"model,omitempty"`
	Version               string   `json:"version,omitempty"`
	Partitions            []string `json:"partitions,omitempty"`
	OutputRoot            string   `json:"outputRoot,omitempty"`
	ConfirmRunCommand     bool     `json:"confirmRunCommand,omitempty"`
	ApprovedCommandHashes []string `json:"approvedCommandHashes,omitempty"`
}

// SchemeRunExport wraps a completed scheme pipeline execution with persisted JSON & Markdown reports.
type SchemeRunExport struct {
	scheme.RunReport
	ReportDir    string `json:"reportDir"`
	ReportPath   string `json:"reportPath"`
	MarkdownPath string `json:"markdownPath"`
}

// PickSchemeInputFile opens a native Windows file picker for a single partition image or fastboot package.
func (s *Service) PickSchemeInputFile() Response[string] {
	ctx := s.wailsCtx()
	if ctx == nil {
		return errResp[string](s.logger, "scheme", apperr.New(apperr.CodeInternalError, "桌面窗口尚未就绪。", ""))
	}
	picked, err := wailsruntime.OpenFileDialog(ctx, wailsruntime.OpenDialogOptions{
		Title: "选择要运行方案管线的固件包或分区镜像",
		Filters: []wailsruntime.FileFilter{
			{DisplayName: "固件包与分区镜像", Pattern: "*.img;*.tgz;*.tar.gz;*.zip;*.bin;*.raw"},
			{DisplayName: "全部文件", Pattern: "*.*"},
		},
	})
	if err != nil {
		return errResp[string](s.logger, "scheme", apperr.Wrap(apperr.CodeInvalidPath, "无法打开方案输入文件选择框。", "", err))
	}
	return okResp(picked)
}

// RunSchemePipeline executes a saved or inline YAML scheme's pipeline asynchronously via taskqueue,
// invoking real OmniForge engines (unpack, propedit, debloat, confirmed run_command,
// ext4/EROFS repack, reunpack verification, and templated export).
func (s *Service) RunSchemePipeline(req SchemeRunRequest) Response[string] {
	return s.runSchemePipelineWithCheckpoint(req, "", 0)
}

// InspectSchemeRunCommands returns all run_command lines declared in a scheme (including nested
// for_each_partition steps) so the UI can show an explicit security confirmation before execution.
func (s *Service) InspectSchemeRunCommands(schemeID, rawYAML string) Response[[]string] {
	s.workspaceMu.RLock()
	defer s.workspaceMu.RUnlock()

	var doc scheme.Document
	if strings.TrimSpace(rawYAML) != "" {
		parsed, err := scheme.ParseYAML([]byte(rawYAML))
		if err != nil {
			return errResp[[]string](s.logger, "scheme", err)
		}
		doc = parsed
	} else if strings.TrimSpace(schemeID) != "" {
		if s.schemeStore == nil {
			return errResp[[]string](s.logger, "scheme", apperr.New(apperr.CodeInternalError, "方案仓库未初始化。", ""))
		}
		entry, err := s.schemeStore.Get(schemeID)
		if err != nil {
			return errResp[[]string](s.logger, "scheme", err)
		}
		doc = entry.Document
	} else {
		return okResp([]string{})
	}
	return okResp(collectPipelineRunCommands(doc.Pipeline))
}

func collectPipelineRunCommands(steps []scheme.PipelineStep) []string {
	var cmds []string
	for _, st := range steps {
		if strings.TrimSpace(st.Step) == "run_command" {
			cmdPath := ""
			var args []string
			if st.Params != nil {
				if rawCmd, ok := st.Params["cmd"]; ok && rawCmd != nil {
					cmdPath = strings.TrimSpace(fmt.Sprint(rawCmd))
				}
				if rawArgs, ok := st.Params["args"]; ok && rawArgs != nil {
					args = toStringSlice(rawArgs, nil)
				}
			}
			line := cmdPath
			if len(args) > 0 {
				line = strings.TrimSpace(line + " " + strings.Join(args, " "))
			}
			if line == "" {
				line = "(未指定命令)"
			} else if strings.Contains(line, "${") {
				line += "（含模板变量，运行时将按实际参数展开）"
			}
			cmds = append(cmds, line)
		}
		if len(st.Steps) > 0 {
			cmds = append(cmds, collectPipelineRunCommands(st.Steps)...)
		}
	}
	return cmds
}

func validatePartitionName(part string) error {
	trimmed := strings.TrimSpace(part)
	if trimmed == "" {
		return apperr.New(apperr.CodeInvalidPath, "分区名称不能为空。", part)
	}
	if _, err := validateLocalFileName(trimmed); err != nil {
		return apperr.New(apperr.CodeInvalidPath, fmt.Sprintf("分区名称 %q 非法：必须是单个本地名称，禁止包含路径分隔符、..、冒号或 Windows 保留名。", part), part)
	}
	if _, err := validateLocalFileName(trimmed + ".img"); err != nil {
		return apperr.New(apperr.CodeInvalidPath, fmt.Sprintf("分区名称 %q 不能用作本地镜像文件名。", part), part)
	}
	return nil
}

func pipelineRequiresPackageInput(steps []scheme.PipelineStep) bool {
	for _, st := range steps {
		switch strings.TrimSpace(st.Step) {
		case "unpack_package", "unpack_image":
			return true
		}
		if len(st.Steps) > 0 && pipelineRequiresPackageInput(st.Steps) {
			return true
		}
	}
	return false
}

func validatePipelineLiteralPartitions(steps []scheme.PipelineStep) error {
	for _, st := range steps {
		if st.Params != nil {
			if raw, ok := st.Params["partition"]; ok && raw != nil {
				val := strings.TrimSpace(fmt.Sprint(raw))
				if val != "" && !strings.Contains(val, "${") {
					if err := validatePartitionName(val); err != nil {
						return err
					}
				}
			}
		}
		if len(st.Steps) > 0 {
			if err := validatePipelineLiteralPartitions(st.Steps); err != nil {
				return err
			}
		}
	}
	return nil
}

func writeFileAtomic(dst string, data []byte, perm os.FileMode) error {
	dir := filepath.Dir(dst)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, ".omniforge-*.tmp")
	if err != nil {
		return err
	}
	tmpPath := tmp.Name()
	ok := false
	defer func() {
		if !ok {
			_ = tmp.Close()
			_ = os.Remove(tmpPath)
		}
	}()
	if _, err := tmp.Write(data); err != nil {
		return err
	}
	if err := tmp.Sync(); err != nil {
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	_ = os.Chmod(tmpPath, perm)
	if err := os.Rename(tmpPath, dst); err != nil {
		return err
	}
	ok = true
	return nil
}

type preparedSchemeRun struct {
	req        SchemeRunRequest
	doc        scheme.Document
	schemeID   string
	pkgPath    string
	model      string
	version    string
	cfg        settings.GlobalSettings
	outputRoot string
	partitions []string
}

func (s *Service) prepareSchemePipelineLocked(req SchemeRunRequest, resumeCPID string) (preparedSchemeRun, error) {
	var doc scheme.Document
	schemeID := strings.TrimSpace(req.SchemeID)
	if strings.TrimSpace(req.RawYAML) != "" {
		parsed, err := scheme.ParseYAML([]byte(req.RawYAML))
		if err != nil {
			return preparedSchemeRun{}, err
		}
		doc = parsed
	} else if schemeID != "" {
		entry, err := s.schemeStore.Get(schemeID)
		if err != nil {
			return preparedSchemeRun{}, err
		}
		doc = entry.Document
	} else {
		return preparedSchemeRun{}, apperr.New(apperr.CodeConfigParseFailed, "请先选择要运行的方案或提供有效 YAML。", "")
	}

	if len(doc.Pipeline) == 0 {
		return preparedSchemeRun{}, apperr.New(apperr.CodeConfigParseFailed, "该方案没有配置任何管线步骤，无法执行。", schemeID)
	}
	if err := validatePipelineLiteralPartitions(doc.Pipeline); err != nil {
		return preparedSchemeRun{}, err
	}
	if !req.ConfirmRunCommand {
		if runCmds := collectPipelineRunCommands(doc.Pipeline); len(runCmds) > 0 {
			preview := strings.Join(runCmds, " ; ")
			return preparedSchemeRun{}, apperr.New(
				apperr.CodeBlocked,
				fmt.Sprintf("该方案包含 %d 条外部命令（run_command）：%s。为防止不受信任的方案执行任意命令，请先核对命令并在确认后执行。", len(runCmds), preview),
				schemeID,
			)
		}
	}

	pkgPath := strings.TrimSpace(req.PackagePath)
	if pkgPath == "" && resumeCPID == "" && pipelineRequiresPackageInput(doc.Pipeline) {
		return preparedSchemeRun{}, apperr.New(apperr.CodeInvalidPath, "该方案包含解包步骤，请先选择输入的固件包或分区镜像文件。", schemeID)
	}
	if pkgPath != "" {
		absPkg, err := filepath.Abs(filepath.Clean(pkgPath))
		if err != nil {
			return preparedSchemeRun{}, apperr.Wrap(apperr.CodeInvalidPath, "无法解析输入包路径。", pkgPath, err)
		}
		if _, err := os.Stat(absPkg); err != nil {
			return preparedSchemeRun{}, apperr.Wrap(apperr.CodeFileNotFound, "指定的方案输入文件不存在。", absPkg, err)
		}
		pkgPath = absPkg
	}

	model := strings.TrimSpace(req.Model)
	version := strings.TrimSpace(req.Version)
	if pkgPath != "" && (model == "" || version == "") {
		meta := rommeta.Inspect(filepath.Base(pkgPath))
		if model == "" && meta.ModelCode != "" {
			model = meta.ModelCode
		}
		if version == "" && meta.Version != "" {
			version = meta.Version
		}
	}

	cfg := s.settingsMgr.Get()
	outputRoot := strings.TrimSpace(req.OutputRoot)
	if outputRoot == "" {
		outputRoot = cfg.Paths.ProjectsDir
	}
	partitions := make([]string, 0, len(req.Partitions))
	for _, rawPart := range req.Partitions {
		p := strings.TrimSpace(rawPart)
		if p == "" {
			continue
		}
		if err := validatePartitionName(p); err != nil {
			return preparedSchemeRun{}, err
		}
		partitions = append(partitions, p)
	}

	return preparedSchemeRun{
		req:        req,
		doc:        doc,
		schemeID:   schemeID,
		pkgPath:    pkgPath,
		model:      model,
		version:    version,
		cfg:        cfg,
		outputRoot: outputRoot,
		partitions: partitions,
	}, nil
}

// executeSchemePipelineInline executes a prepared scheme pipeline directly on the caller's goroutine
// without enqueueing onto the bounded taskqueue, avoiding worker-starvation deadlocks when invoked
// from parent batch tasks.
func (s *Service) executeSchemePipelineInline(ctx context.Context, rep taskqueue.Reporter, prep preparedSchemeRun, resumeCPID string, resumeTok uint64) (SchemeRunExport, error) {
	if resumeCPID != "" {
		s.markCheckpointStarted(resumeCPID, resumeTok)
	}
	var (
		runOutDir         string
		cpID              = resumeCPID
		ownedCPTok        = resumeTok
		initialState      *scheme.PipelineState
		verifiedCompleted = make(map[string]checkpoint.StepRecord)
		finished          = false
	)
	defer func() {
		if !finished && cpID != "" {
			s.rollbackCheckpointToInterrupted(cpID, "方案管线任务中断，已恢复为可续做状态")
		}
		if cpID != "" && ownedCPTok != 0 {
			s.releaseCheckpoint(cpID, ownedCPTok)
		}
	}()

	doc := prep.doc
	schemeID := prep.schemeID
	pkgPath := prep.pkgPath
	model := prep.model
	version := prep.version
	cfg := prep.cfg
	outputRoot := prep.outputRoot
	partitions := prep.partitions

	if cpID != "" && s.checkpoints != nil {
		loaded, gErr := s.checkpoints.Get(cpID)
		if gErr != nil {
			return SchemeRunExport{}, gErr
		}
		runOutDir = strings.TrimSpace(loaded.OutputDir)
		if runOutDir == "" {
			return SchemeRunExport{}, apperr.New(apperr.CodeInvalidPath, "断点检查点缺少原执行输出目录，无法续做。", cpID)
		}
		if err := os.MkdirAll(runOutDir, 0755); err != nil {
			return SchemeRunExport{}, apperr.Wrap(apperr.CodeStateSaveFailed, "无法恢复方案执行输出目录。", runOutDir, err)
		}
		if err := s.recordProjectOutput(runOutDir); err != nil {
			s.logger.Warn("checkpoint", apperr.CodeStateSaveFailed, "登记方案续做输出目录失败", err.Error())
		}

		// Hydrate saved PipelineState so skipped completed steps provide their full cross-step context.
		stateFile := filepath.Join(runOutDir, "scheme-state.json")
		hasState := false
		if rawState, rErr := os.ReadFile(stateFile); rErr == nil {
			var st scheme.PipelineState
			if json.Unmarshal(rawState, &st) == nil {
				initialState = &st
				hasState = true
			}
		}

		// Verify completed steps while respecting multi-step writes to the same OutputPath
		// and causal invalidation of subsequent steps so an earlier step can never re-run
		// while a later step is skipped.
		verifiedCompleted = resolveVerifiedSchemeSteps(loaded.Steps, hasState)

		loaded.ResumedTimes++
		loaded.Status = checkpoint.StatusInProgress
		loaded.LastError = ""
		if sErr := s.checkpoints.Save(loaded); sErr != nil {
			s.logger.Warn("checkpoint", apperr.CodeStateSaveFailed, "更新方案续做检查点失败", sErr.Error())
		}
	} else {
		if err := os.MkdirAll(outputRoot, 0755); err != nil {
			return SchemeRunExport{}, apperr.Wrap(apperr.CodeInvalidPath, "无法创建方案执行根目录。", outputRoot, err)
		}
		rootDir, err := canonicalDir(outputRoot)
		if err != nil {
			return SchemeRunExport{}, err
		}
		runLabel := strings.TrimSpace(doc.Meta.Name)
		if runLabel == "" {
			runLabel = schemeID
		}
		runOutDir, err = createReadableDir(rootDir, "方案执行", runLabel)
		if err != nil {
			return SchemeRunExport{}, apperr.Wrap(apperr.CodeStateSaveFailed, "无法创建方案执行输出目录。", rootDir, err)
		}
		if err := s.recordProjectOutput(runOutDir); err != nil {
			_ = os.RemoveAll(runOutDir)
			return SchemeRunExport{}, err
		}

		if s.checkpoints != nil {
			initSteps := initialSchemeCheckpointSteps(doc.Pipeline, partitions)
			cpID = fmt.Sprintf("cp-scheme-%d", time.Now().UnixNano())
			if tok, ok := s.claimCheckpoint(cpID); ok {
				ownedCPTok = tok
				s.markCheckpointStarted(cpID, ownedCPTok)
			}
			if prep.req.ConfirmRunCommand {
				approvedHashes := append([]string(nil), prep.req.ApprovedCommandHashes...)
				if len(approvedHashes) == 0 {
					for _, ci := range collectStructuredRunCommands(doc.Pipeline, "user") {
						approvedHashes = append(approvedHashes, ci.Hash)
					}
				}
				prep.req.ApprovedCommandHashes = approvedHashes
			}
			cp := &checkpoint.TaskCheckpoint{
				SchemaVersion: checkpoint.SchemaVersion,
				ID:            cpID,
				Kind:          checkpoint.KindSchemeRun,
				Title:         fmt.Sprintf("方案管线 · %s", doc.Meta.Name),
				InputPath:     pkgPath,
				OutputDir:     runOutDir,
				Params: map[string]any{
					"schemeId":              schemeID,
					"rawYaml":               prep.req.RawYAML,
					"model":                 model,
					"version":               version,
					"partitions":            partitions,
					"confirmRunCommand":     prep.req.ConfirmRunCommand,
					"approvedCommandHashes": prep.req.ApprovedCommandHashes,
				},
				Status: checkpoint.StatusInProgress,
				Steps:  initSteps,
			}
			if sErr := s.checkpoints.Save(cp); sErr != nil {
				s.logger.Warn("checkpoint", apperr.CodeStateSaveFailed, "保存方案管线检查点失败", sErr.Error())
			}
		}
	}

	runInput := scheme.RunInput{
		SchemeID:    schemeID,
		PackagePath: pkgPath,
		Model:       model,
		Version:     version,
		Partitions:  partitions,
		OutputDir:   runOutDir,
	}

	baseHandler := s.buildSchemeStepHandler(cfg, doc, runOutDir)
	stateFilePath := filepath.Join(runOutDir, "scheme-state.json")

	var onProgress func(float64, string)
	if rep != nil {
		onProgress = rep.Report
	}

	runReport, execErr := scheme.ExecuteWithOptions(ctx, doc, runInput, baseHandler, scheme.ExecuteOptions{
		InitialState: initialState,
		OnProgress:   onProgress,
		ShouldSkipStep: func(stepKey string, step scheme.PipelineStep, partition string) (scheme.ResumedStep, bool) {
			rec, ok := verifiedCompleted[stepKey]
			if !ok {
				return scheme.ResumedStep{}, false
			}
			var arts []string
			if rec.OutputPath != "" {
				arts = []string{rec.OutputPath}
			}
			return scheme.ResumedStep{
				Summary:   fmt.Sprintf("断点续做：已完成步骤 %s 校验完整并跳过", step.Step),
				Artifacts: arts,
			}, true
		},
		OnStepFinished: func(stepKey string, step scheme.PipelineStep, partition string, state *scheme.PipelineState, summary string, artifacts []string, elapsedMs int64, hErr error) {
			if hErr == nil && state != nil {
				if rawState, mErr := json.MarshalIndent(state, "", "  "); mErr == nil {
					if wErr := writeFileAtomic(stateFilePath, rawState, 0o644); wErr != nil {
						s.logger.Warn("checkpoint", apperr.CodeStateSaveFailed, "保存方案管线状态快照失败", wErr.Error())
					}
				}
			}
			if cpID != "" && s.checkpoints != nil {
				label := step.Step
				if partition != "" {
					label = fmt.Sprintf("%s (%s)", step.Step, partition)
				}
				_, mErr := s.checkpoints.UpsertStep(cpID, stepKey, label, func(st *checkpoint.StepRecord) {
					st.ElapsedMs = elapsedMs
					if hErr != nil {
						st.Status = checkpoint.StepFailed
						st.ErrorMessage = apperr.ToPublic(hErr).UserMessage
					} else {
						st.Status = checkpoint.StepCompleted
						st.CompletedAt = time.Now().Format(time.RFC3339)
						st.ErrorMessage = ""
						if len(artifacts) > 0 {
							st.OutputPath = artifacts[0]
							if fi, sErr := os.Stat(artifacts[0]); sErr == nil {
								if fi.IsDir() {
									if totalBytes, dirHash, dOk := dirInventoryDigest(artifacts[0]); dOk {
										st.BytesWritten = totalBytes
										st.SHA256 = "dir:" + dirHash
									}
								} else {
									st.BytesWritten = fi.Size()
									if sum, hOk := fileSHA256(artifacts[0]); hOk {
										st.SHA256 = sum
									}
								}
							}
						}
					}
				})
				if mErr != nil {
					s.logger.Warn("checkpoint", apperr.CodeStateSaveFailed, "更新方案管线步骤检查点失败", mErr.Error())
				} else if hErr == nil && (len(artifacts) > 0 || step.Step == "debloat" || step.Step == "run_command") {
					// If this completed step legitimately mutated files inside an earlier completed
					// directory artifact (e.g. edit_prop, debloat(remove), or run_command modifying
					// unpack_image's workDir), refresh the parent directory's inventory digest so
					// checkpoint resume does not spuriously demote unpack_image.
					if cpCur, gErr := s.checkpoints.Get(cpID); gErr == nil && cpCur != nil {
						artNorm := ""
						if len(artifacts) > 0 {
							artNorm = pathIdentity(artifacts[0])
						}
						refreshAllDirs := step.Step == "debloat" || step.Step == "run_command"
						updatedParent := false
						for idx := range cpCur.Steps {
							prev := &cpCur.Steps[idx]
							if prev.Key == stepKey || prev.Status != checkpoint.StepCompleted || !strings.HasPrefix(prev.SHA256, "dir:") {
								continue
							}
							dirNorm := pathIdentity(prev.OutputPath)
							if dirNorm != "" && (refreshAllDirs || strings.HasPrefix(artNorm, dirNorm+string(filepath.Separator))) {
								if totalBytes, dirHash, dOk := dirInventoryDigest(prev.OutputPath); dOk {
									prev.BytesWritten = totalBytes
									prev.SHA256 = "dir:" + dirHash
									updatedParent = true
								}
							}
						}
						if updatedParent {
							_ = s.checkpoints.Save(cpCur)
						}
					}
				}
			}
		},
	})

	// Always persist JSON + Markdown execution report (even on step failure) for full auditability.
	reportsRoot := filepath.Join(s.dataRoot, schemeReportsDir)
	_ = os.MkdirAll(reportsRoot, 0755)
	reportDir, mkErr := os.MkdirTemp(reportsRoot, "执行-")
	var reportPath, mdPath string
	if mkErr == nil {
		reportPath = filepath.Join(reportDir, "scheme-run-report.json")
		mdPath = filepath.Join(reportDir, "scheme-run-report.md")
		export := SchemeRunExport{
			RunReport:    runReport,
			ReportDir:    reportDir,
			ReportPath:   reportPath,
			MarkdownPath: mdPath,
		}
		if rawJSON, jErr := json.MarshalIndent(export, "", "  "); jErr == nil {
			if wErr := os.WriteFile(reportPath, rawJSON, 0644); wErr != nil {
				s.logger.Warn("scheme", apperr.CodeStateSaveFailed, "写入方案 JSON 报告失败", wErr.Error())
			}
		}
		if wErr := os.WriteFile(mdPath, []byte(scheme.RenderRunMarkdown(runReport)), 0644); wErr != nil {
			s.logger.Warn("scheme", apperr.CodeStateSaveFailed, "写入方案 Markdown 报告失败", wErr.Error())
		}
	}

	if execErr != nil {
		if cpID != "" && s.checkpoints != nil {
			if latest, gErr := s.checkpoints.Get(cpID); gErr == nil {
				if ctx.Err() != nil {
					latest.Status = checkpoint.StatusInterrupted
					latest.LastError = "方案执行被中断，可重新触发续做"
				} else {
					latest.Status = checkpoint.StatusFailed
					latest.LastError = apperr.ToPublic(execErr).UserMessage
				}
				if sErr := s.checkpoints.Save(latest); sErr != nil {
					s.logger.Warn("checkpoint", apperr.CodeStateSaveFailed, "更新方案失败检查点失败", sErr.Error())
				}
				finished = true
			}
		}
		s.logger.Warn("scheme", apperr.ToPublic(execErr).Code, "方案管线执行失败",
			fmt.Sprintf("scheme=%s succeeded=%d failed=%d report=%s err=%s", doc.Meta.Name, runReport.SucceededCount, runReport.FailedCount, reportPath, execErr.Error()))
		return SchemeRunExport{}, execErr
	}

	if runReport.SucceededCount == 0 && runReport.FailedCount == 0 {
		blockErr := apperr.New(apperr.CodeBlocked, fmt.Sprintf("方案管线未执行任何有效步骤（共 %d 步全部被条件跳过），请检查输入包、目标分区或方案条件。", runReport.SkippedCount), doc.Meta.Name)
		if cpID != "" && s.checkpoints != nil {
			if latest, gErr := s.checkpoints.Get(cpID); gErr == nil {
				latest.Status = checkpoint.StatusFailed
				latest.LastError = apperr.ToPublic(blockErr).UserMessage
				if sErr := s.checkpoints.Save(latest); sErr != nil {
					s.logger.Warn("checkpoint", apperr.CodeStateSaveFailed, "标记方案跳过失败检查点失败", sErr.Error())
				}
			}
		}
		finished = true
		return SchemeRunExport{
			RunReport:    runReport,
			ReportDir:    reportDir,
			ReportPath:   reportPath,
			MarkdownPath: mdPath,
		}, blockErr
	}

	if cpID != "" && s.checkpoints != nil {
		if latest, gErr := s.checkpoints.Get(cpID); gErr == nil {
			latest.Status = checkpoint.StatusCompleted
			latest.Percent = 100
			latest.CompletedAt = time.Now().Format(time.RFC3339)
			latest.LastError = ""
			if sErr := s.checkpoints.Save(latest); sErr != nil {
				s.logger.Warn("checkpoint", apperr.CodeStateSaveFailed, "标记方案完成检查点失败", sErr.Error())
			}
		}
	}
	finished = true

	s.logger.Info("scheme", "方案管线执行完成",
		fmt.Sprintf("scheme=%s succeeded=%d skipped=%d artifacts=%d out=%s report=%s",
			doc.Meta.Name, runReport.SucceededCount, runReport.SkippedCount, len(runReport.Artifacts), runOutDir, reportPath))

	return SchemeRunExport{
		RunReport:    runReport,
		ReportDir:    reportDir,
		ReportPath:   reportPath,
		MarkdownPath: mdPath,
	}, nil
}

func (s *Service) runSchemePipelineWithCheckpoint(req SchemeRunRequest, resumeCPID string, resumeTok uint64) Response[string] {
	submitted := false
	markedInProgress := false
	defer func() {
		if resumeCPID != "" && !submitted {
			if markedInProgress {
				s.rollbackCheckpointToInterrupted(resumeCPID, "方案断点续做任务未能入队，已恢复为可续做状态")
			}
			s.releaseCheckpoint(resumeCPID, resumeTok)
		}
	}()

	s.workspaceMu.RLock()
	defer s.workspaceMu.RUnlock()

	prep, err := s.prepareSchemePipelineLocked(req, resumeCPID)
	if err != nil {
		return errResp[string](s.logger, "scheme", err)
	}

	if resumeCPID != "" && s.checkpoints != nil {
		loaded, gErr := s.checkpoints.Get(resumeCPID)
		if gErr != nil {
			return errResp[string](s.logger, "checkpoint", gErr)
		}
		loaded.Status = checkpoint.StatusInProgress
		loaded.LastError = ""
		if sErr := s.checkpoints.Save(loaded); sErr != nil {
			return errResp[string](s.logger, "checkpoint", sErr)
		}
		markedInProgress = true
	}

	taskTitle := "执行方案管线 · " + prep.doc.Meta.Name
	if resumeCPID != "" {
		taskTitle = "断点续做 · " + prep.doc.Meta.Name
	}

	taskID, err := s.queue.Submit("scheme_run", taskTitle, func(ctx context.Context, rep taskqueue.Reporter) (any, error) {
		return s.executeSchemePipelineInline(ctx, rep, prep, resumeCPID, resumeTok)
	})
	if err != nil {
		return errResp[string](s.logger, "scheme", err)
	}
	submitted = true
	if resumeCPID != "" {
		s.bindCheckpointTask(resumeCPID, resumeTok, taskID)
	}
	return okResp(taskID)
}

func (s *Service) buildSchemeStepHandler(cfg settings.GlobalSettings, doc scheme.Document, runOutDir string) scheme.StepHandler {
	return func(ctx context.Context, step scheme.PipelineStep, sctx *scheme.StepContext) (string, []string, error) {
		switch step.Step {
		case "unpack_package":
			return s.execSchemeUnpackPackage(ctx, sctx, runOutDir)
		case "unpack_image":
			return s.execSchemeUnpackImage(ctx, cfg, sctx, runOutDir)
		case "extract_context":
			return s.execSchemeExtractContext(sctx)
		case "edit_prop":
			return s.execSchemeEditProp(sctx)
		case "debloat":
			return s.execSchemeDebloat(ctx, sctx, runOutDir)
		case "run_command":
			return s.execSchemeRunCommand(ctx, sctx, runOutDir)
		case "repack_image":
			return s.execSchemeRepackImage(ctx, cfg, sctx, runOutDir)
		case "repack_package":
			return s.execSchemeRepackPackage(ctx, cfg, doc, sctx, runOutDir)
		case "verify_by_reunpack":
			return s.execSchemeVerifyByReunpack(ctx, cfg, sctx, runOutDir)
		case "export":
			return s.execSchemeExport(ctx, cfg, sctx, runOutDir)
		case "inject_root":
			return s.execSchemeInjectRoot(ctx, sctx, runOutDir)
		case "repack_super":
			return s.execSchemeRepackSuper(ctx, cfg, doc, sctx, runOutDir)
		case "sign_avb":
			return s.execSchemeSignAVB(ctx, sctx, runOutDir)
		default:
			return "", nil, apperr.New(apperr.CodeUnsupportedFormat, "不支持的方案步骤原语："+step.Step, step.Step)
		}
	}
}
