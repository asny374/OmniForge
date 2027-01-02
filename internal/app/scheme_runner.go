package app

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	wailsruntime "github.com/wailsapp/wails/v2/pkg/runtime"

	"omniforge/internal/core/apperr"
	"omniforge/internal/core/avb"
	"omniforge/internal/core/bootimg"
	"omniforge/internal/core/checkpoint"
	"omniforge/internal/core/debloat"
	"omniforge/internal/core/erofslab"
	"omniforge/internal/core/executil"
	"omniforge/internal/core/fastboot"
	"omniforge/internal/core/fsctx"
	"omniforge/internal/core/imgengine"
	"omniforge/internal/core/propedit"
	"omniforge/internal/core/rommeta"
	"omniforge/internal/core/scheme"
	"omniforge/internal/core/settings"
	"omniforge/internal/core/superimage"
	"omniforge/internal/core/taskqueue"
)

const (
	schemeReportsDir      = "scheme-reports"
	maxSchemeRunCmdArgs   = 64
	maxSchemeRunCmdArgLen = 4096
)

// SchemeRunRequest configures a real execution of a YAML scheme pipeline (Spec Section 4).
type SchemeRunRequest struct {
	SchemeID          string   `json:"schemeId,omitempty"`
	RawYAML           string   `json:"rawYaml,omitempty"`
	PackagePath       string   `json:"packagePath"`
	Model             string   `json:"model,omitempty"`
	Version           string   `json:"version,omitempty"`
	Partitions        []string `json:"partitions,omitempty"`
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

func (s *Service) execSchemeUnpackPackage(ctx context.Context, sctx *scheme.StepContext, runOutDir string) (string, []string, error) {
	pkg := strings.TrimSpace(sctx.Vars["package_path"])
	if pkg == "" {
		return "", nil, apperr.New(apperr.CodeInvalidPath, "unpack_package 需要指定输入文件（package_path）。", "")
	}
	lower := strings.ToLower(pkg)
	if strings.HasSuffix(lower, ".img") || strings.HasSuffix(lower, ".raw") || strings.HasSuffix(lower, ".bin") {
		part := inferPartitionNameFromPath(pkg)
		if err := validatePartitionName(part); err != nil {
			return "", nil, err
		}
		sctx.State.PackageFormat = "single_img"
		sctx.State.PackageImages[part] = pkg
		sctx.State.LastPartition = part
		return fmt.Sprintf("登记单分区镜像 %s（只读引用）", part), []string{pkg}, nil
	}
	if strings.HasSuffix(lower, ".tgz") || strings.HasSuffix(lower, ".tar.gz") || strings.HasSuffix(lower, ".zip") {
		preview, err := fastboot.InspectWithScratch(ctx, pkg, s.dataRoot, nil)
		if err != nil {
			return "", nil, err
		}
		extractDir := filepath.Join(runOutDir, "package-images")
		if err := os.MkdirAll(extractDir, 0755); err != nil {
			return "", nil, err
		}
		if sctx.State.PackageImages == nil {
			sctx.State.PackageImages = make(map[string]string)
		}
		if sctx.State.PackageMembers == nil {
			sctx.State.PackageMembers = make(map[string]string)
		}
		sctx.State.PackageFormat = "xiaomi_tgz"
		extracted := make([]string, 0, len(preview.Images))
		unpackable := make([]string, 0, len(preview.Images))
		unpackableSeen := make(map[string]bool)
		seenDestLower := make(map[string]string)
		err = fastboot.ExtractSelection(ctx, preview, preview.Images, nil, func(img fastboot.Image, body io.Reader) error {
			part := inferPartitionNameFromPath(img.Name)
			if err := validatePartitionName(part); err != nil {
				return err
			}
			baseImgName, err := validateLocalFileName(filepath.Base(img.Name))
			if err != nil {
				return err
			}
			lowName := strings.ToLower(baseImgName)
			if prev, dup := seenDestLower[lowName]; dup {
				return apperr.New(apperr.CodeCorruptedInput, fmt.Sprintf("线刷包内存在同名/大小写冲突镜像：%s 与 %s。", prev, img.Member), img.Member)
			}
			seenDestLower[lowName] = img.Member
			dest := filepath.Join(extractDir, baseImgName)
			f, fErr := os.Create(dest)
			if fErr != nil {
				return fErr
			}
			_, cErr := io.Copy(f, body)
			clErr := f.Close()
			if cErr != nil {
				_ = os.Remove(dest)
				return cErr
			}
			if clErr != nil {
				_ = os.Remove(dest)
				return clErr
			}
			sctx.State.PackageImages[part] = dest
			sctx.State.PackageMembers[part] = img.Member
			extracted = append(extracted, dest)
			if !strings.EqualFold(img.Name, "super.img") {
				if sum, iErr := imgengine.InspectImage(dest); iErr == nil {
					fsType := strings.ToLower(strings.TrimSpace(sum.Filesystem))
					if (fsType == "ext4" || fsType == "erofs") && !unpackableSeen[part] {
						unpackableSeen[part] = true
						unpackable = append(unpackable, part)
					}
				}
			}
			return nil
		})
		if err != nil {
			return "", nil, err
		}
		slices.Sort(unpackable)
		sctx.State.UnpackablePartitions = unpackable
		return fmt.Sprintf("已从线刷包单次流式提取 %d 个镜像（可解包文件系统分区 %d 个：%s）", len(extracted), len(unpackable), strings.Join(unpackable, ", ")), extracted, nil
	}
	return "", nil, apperr.New(apperr.CodeUnsupportedFormat, "unpack_package 仅支持 .img/.raw/.bin 或小米 .tgz/.zip 线刷包。", pkg)
}

func (s *Service) execSchemeUnpackImage(ctx context.Context, cfg settings.GlobalSettings, sctx *scheme.StepContext, runOutDir string) (string, []string, error) {
	part := strings.TrimSpace(sctx.Partition)
	if part == "" {
		part = strings.TrimSpace(sctx.ResolvedParams["partition"])
	}
	imgPath := ""
	if part != "" {
		if p, ok := sctx.State.PackageImages[part]; ok {
			imgPath = p
		}
	}
	if imgPath == "" {
		imgPath = strings.TrimSpace(sctx.Vars["package_path"])
	}
	if imgPath == "" {
		return "", nil, apperr.New(apperr.CodeInvalidPath, "unpack_image 缺少可解包的分区镜像路径。", part)
	}
	if part == "" {
		part = inferPartitionNameFromPath(imgPath)
	}
	if err := validatePartitionName(part); err != nil {
		return "", nil, err
	}

	workRoot := filepath.Join(runOutDir, "work")
	slotDir := filepath.Join(workRoot, part)
	workTree := filepath.Join(slotDir, "分区内容")
	ctxDir := filepath.Join(slotDir, "分区内容.ctx")
	stateDir := filepath.Join(slotDir, "state")
	if err := os.MkdirAll(stateDir, 0755); err != nil {
		return "", nil, err
	}
	// If unpack_image is re-executed after checkpoint demotion, clean any pre-existing workTree/ctxDir
	// strictly inside runOutDir/work so imgengine.UnpackImage's exclusive os.Mkdir succeeds cleanly.
	for _, staleDir := range []string{workTree, ctxDir} {
		if isStrictSubPath(workRoot, staleDir) {
			if _, stErr := os.Lstat(staleDir); stErr == nil {
				if rmErr := os.RemoveAll(staleDir); rmErr != nil {
					return "", nil, apperr.Wrap(apperr.CodeInvalidPath, "续做重解包前清理旧工作目录失败。", staleDir, rmErr)
				}
			}
		}
	}

	res, err := s.images.UnpackImage(ctx, imgengine.UnpackRequest{
		ImagePath:     imgPath,
		PartitionName: part,
		WorkTreeDir:   workTree,
		ContextDir:    ctxDir,
		ToolsWorkDir:  cfg.Paths.ToolsWorkDir,
		TempDir:       filepath.Join(runOutDir, ".tmp"),
	}, nil)
	if err != nil {
		return "", nil, err
	}

	resolvedPart := strings.TrimSpace(res.PartitionName)
	if resolvedPart == "" || validatePartitionName(resolvedPart) != nil {
		resolvedPart = part
	}
	slot := scheme.PartitionSlot{
		Partition:   resolvedPart,
		SourceImage: imgPath,
		WorkTree:    res.WorkTreeDir,
		ContextDir:  res.ContextDir,
		StateDir:    stateDir,
		Filesystem:  res.Filesystem,
	}
	sctx.State.PartitionSlots[resolvedPart] = slot
	if part != "" && part != resolvedPart {
		sctx.State.PartitionSlots[part] = slot
	}
	sctx.State.LastPartition = resolvedPart
	return fmt.Sprintf("已解包 %s（%s，%d 个普通文件）", resolvedPart, res.Filesystem, res.FileCount), []string{res.WorkTreeDir}, nil
}

func (s *Service) execSchemeExtractContext(sctx *scheme.StepContext) (string, []string, error) {
	slot, err := resolveActiveSlot(sctx)
	if err != nil {
		return "", nil, err
	}
	bundle, err := fsctx.Load(slot.ContextDir)
	if err != nil {
		return "", nil, err
	}
	return fmt.Sprintf("已锁定 %s 上下文（%s · fs_config %d 项 · SELinux %d 项）",
		bundle.Meta.PartitionName, bundle.Meta.FilesystemType, len(bundle.FsConfig), len(bundle.FileContexts)), []string{slot.ContextDir}, nil
}

func (s *Service) execSchemeEditProp(sctx *scheme.StepContext) (string, []string, error) {
	slot, err := resolveActiveSlot(sctx)
	if err != nil {
		return "", nil, err
	}
	fileRel := strings.TrimSpace(sctx.ResolvedParams["file"])
	if fileRel == "" {
		return "", nil, apperr.New(apperr.CodeConfigParseFailed, "edit_prop 步骤缺少 params.file 参数。", "")
	}
	cleanRel := filepath.FromSlash(strings.TrimLeft(fileRel, "/"))
	if !filepath.IsLocal(cleanRel) {
		return "", nil, apperr.New(apperr.CodeInvalidPath, "edit_prop 目标文件必须位于当前分区工作树内。", fileRel)
	}
	absProp := filepath.Join(slot.WorkTree, cleanRel)

	rawSet, ok := sctx.RawParams["set"]
	if !ok || rawSet == nil {
		return "", nil, apperr.New(apperr.CodeConfigParseFailed, "edit_prop 步骤缺少 params.set 键值对映射。", fileRel)
	}
	kvMap, err := toStringMap(rawSet, sctx.Vars)
	if err != nil {
		return "", nil, err
	}
	if len(kvMap) == 0 {
		return "edit_prop 映射为空，跳过写入", nil, nil
	}

	pf, err := propedit.Open(slot.WorkTree, slot.ContextDir, slot.StateDir, absProp)
	if err != nil {
		return "", nil, err
	}
	defer pf.Close()

	keys := make([]string, 0, len(kvMap))
	for k := range kvMap {
		keys = append(keys, k)
	}
	slices.Sort(keys)

	applied := 0
	for _, k := range keys {
		val := kvMap[k]
		snap, err := pf.Snapshot()
		if err != nil {
			return "", nil, err
		}
		var matches []propedit.Property
		for _, p := range snap.Properties {
			if p.Key == k {
				matches = append(matches, p)
			}
		}
		if len(matches) == 0 {
			nextSnap, err := pf.Apply(snap.SHA256, propedit.Edit{Line: 0, Key: k, Value: val})
			if err != nil {
				return "", nil, err
			}
			if nextSnap.SHA256 != snap.SHA256 {
				applied++
			}
			continue
		}
		curSHA := snap.SHA256
		for _, m := range matches {
			if m.Value == val {
				continue
			}
			nextSnap, err := pf.Apply(curSHA, propedit.Edit{Line: m.Line, Key: k, Value: val})
			if err != nil {
				return "", nil, err
			}
			if nextSnap.SHA256 != curSHA {
				applied++
				curSHA = nextSnap.SHA256
			}
		}
	}
	return fmt.Sprintf("已在 %s 应用 %d 处属性修改（保留 BOM/换行与修订历史）", fileRel, applied), []string{absProp}, nil
}

func (s *Service) execSchemeDebloat(ctx context.Context, sctx *scheme.StepContext, runOutDir string) (string, []string, error) {
	slot, err := resolveActiveSlot(sctx)
	if err != nil {
		return "", nil, err
	}
	mode := strings.TrimSpace(sctx.ResolvedParams["mode"])
	if mode == "" {
		mode = debloat.ModeModule
	}
	mode, err = debloat.ValidateMode(mode)
	if err != nil {
		return "", nil, err
	}

	rawTargets := toStringSlice(sctx.RawParams["list"], sctx.Vars)
	if len(rawTargets) == 0 {
		return "debloat 清单为空，跳过精简", nil, nil
	}

	scan, err := debloat.ScanWorkTree(ctx, slot.WorkTree, slot.Partition)
	if err != nil {
		return "", nil, err
	}
	wantSet := make(map[string]bool, len(rawTargets))
	for _, t := range rawTargets {
		wantSet[strings.ToLower(strings.TrimSpace(t))] = true
	}
	matchedRel := make([]string, 0)
	for _, app := range scan.Apps {
		if wantSet[strings.ToLower(app.RelPath)] || wantSet[strings.ToLower(app.DirName)] || (app.PackageName != "" && wantSet[strings.ToLower(app.PackageName)]) {
			matchedRel = append(matchedRel, app.RelPath)
		}
	}
	if len(matchedRel) == 0 {
		return "未在当前分区命中清单中的预装应用，跳过", nil, nil
	}

	if mode == debloat.ModeModule {
		if err := validatePartitionName(slot.Partition); err != nil {
			return "", nil, err
		}
		_, selected, err := debloat.SelectApps(ctx, slot.WorkTree, slot.Partition, matchedRel)
		if err != nil {
			return "", nil, err
		}
		zipPath := filepath.Join(runOutDir, fmt.Sprintf("debloat-%s-module.zip", slot.Partition))
		modRes, err := debloat.BuildModuleZIP(ctx, scan, selected, zipPath)
		if err != nil {
			return "", nil, err
		}
		return fmt.Sprintf("已生成无损精简模块 ZIP（%d 项，%d 字节）", len(modRes.Apps), modRes.ZipBytes), []string{modRes.ZipPath}, nil
	}

	remRes, err := debloat.RemoveFromWorkTree(ctx, slot.WorkTree, slot.Partition, matchedRel)
	if err != nil {
		return "", nil, err
	}
	return fmt.Sprintf("已从工作树移出 %d 个预装应用目录（释放 %d 字节）", remRes.RemovedCount, remRes.FreedBytes), nil, nil
}

func (s *Service) execSchemeRunCommand(ctx context.Context, sctx *scheme.StepContext, runOutDir string) (string, []string, error) {
	cmdPath := strings.TrimSpace(sctx.ResolvedParams["cmd"])
	if cmdPath == "" {
		return "", nil, apperr.New(apperr.CodeConfigParseFailed, "run_command 步骤缺少 params.cmd。", "")
	}
	args := toStringSlice(sctx.RawParams["args"], sctx.Vars)
	if len(args) > maxSchemeRunCmdArgs {
		return "", nil, apperr.New(apperr.CodeConfigParseFailed, fmt.Sprintf("run_command 参数数量（%d）超过安全上限（%d）。", len(args), maxSchemeRunCmdArgs), cmdPath)
	}
	for i, a := range args {
		if len(a) > maxSchemeRunCmdArgLen {
			return "", nil, apperr.New(apperr.CodeConfigParseFailed, fmt.Sprintf("run_command 第 %d 个参数长度超过安全上限（%d 字节）。", i+1, maxSchemeRunCmdArgLen), cmdPath)
		}
	}
	workDir := strings.TrimSpace(sctx.ResolvedParams["workdir"])
	if workDir == "" {
		if slot, err := resolveActiveSlot(sctx); err == nil && slot.WorkTree != "" {
			workDir = slot.WorkTree
		} else {
			workDir = runOutDir
		}
	}
	res, err := s.runner.Run(ctx, executil.Request{
		BinaryPath: cmdPath,
		Args:       args,
		WorkDir:    workDir,
		Timeout:    5 * time.Minute,
	})
	if err != nil {
		return "", nil, err
	}
	return fmt.Sprintf("命令 %s 执行成功（退出码 %d，耗时 %d ms）", filepath.Base(cmdPath), res.ExitCode, res.Elapsed.Milliseconds()), nil, nil
}

func (s *Service) execSchemeRepackImage(ctx context.Context, cfg settings.GlobalSettings, sctx *scheme.StepContext, runOutDir string) (string, []string, error) {
	slot, err := resolveActiveSlot(sctx)
	if err != nil {
		return "", nil, err
	}
	if err := validatePartitionName(slot.Partition); err != nil {
		return "", nil, err
	}
	repackDir := filepath.Join(runOutDir, "repacked")
	if err := os.MkdirAll(repackDir, 0755); err != nil {
		return "", nil, err
	}
	outImg := filepath.Join(repackDir, slot.Partition+".img")

	updateSlot := func(repackedPath string) {
		slot.RepackedImage = repackedPath
		sctx.State.PartitionSlots[slot.Partition] = slot
		for k, existing := range sctx.State.PartitionSlots {
			if existing.WorkTree != "" && pathIdentity(existing.WorkTree) == pathIdentity(slot.WorkTree) {
				existing.RepackedImage = repackedPath
				sctx.State.PartitionSlots[k] = existing
			}
		}
		sctx.State.LastRepackedImage = repackedPath
		sctx.State.LastPartition = slot.Partition
	}

	switch strings.ToLower(slot.Filesystem) {
	case "ext4":
		res, err := s.images.RepackExt4(ctx, imgengine.Ext4RepackRequest{
			WorkTreeDir: slot.WorkTree,
			ContextDir:  slot.ContextDir,
			OutputPath:  outImg,
			ToolsDir:    cfg.Paths.ToolsWorkDir,
		}, nil)
		if err != nil {
			return "", nil, err
		}
		updateSlot(res.ImagePath)
		return fmt.Sprintf("ext4 回打包并通过回读校验（%d 字节，校验 %d 文件）", res.ImageBytes, res.FilesVerified), []string{res.ImagePath}, nil

	case "erofs":
		res, err := s.lab.RepackProject(ctx, erofslab.ProjectRequest{
			WorkTreeDir:     slot.WorkTree,
			ContextDir:      slot.ContextDir,
			OutputImagePath: outImg,
			ToolsWorkDir:    cfg.Paths.ToolsWorkDir,
		}, nil)
		if err != nil {
			return "", nil, err
		}
		updateSlot(res.Outcome.ImagePath)
		return fmt.Sprintf("EROFS 回打包并通过解回校验（%d 字节，%s）", res.Outcome.ImageBytes, res.Outcome.Compressor), []string{res.Outcome.ImagePath}, nil

	default:
		return "", nil, apperr.New(apperr.CodeUnsupportedFormat, "不支持回打包该文件系统类型："+slot.Filesystem, slot.Partition)
	}
}

func (s *Service) execSchemeRepackPackage(ctx context.Context, cfg settings.GlobalSettings, doc scheme.Document, sctx *scheme.StepContext, runOutDir string) (string, []string, error) {
	pkgPath := strings.TrimSpace(sctx.Vars["package_path"])
	if pkgPath == "" {
		return "", nil, apperr.New(apperr.CodeInvalidPath, "repack_package 缺少原始线刷包路径（package_path）。", "")
	}
	repackedSlots := collectUniquePartitionSlots(sctx.State, true)
	if len(repackedSlots) == 0 {
		return "", nil, apperr.New(apperr.CodeFileNotFound, "repack_package 未找到任何已回打包的替换分区镜像（请先执行 repack_image）。", pkgPath)
	}

	preview, err := fastboot.InspectWithScratch(ctx, pkgPath, s.dataRoot, nil)
	if err != nil {
		return "", nil, err
	}
	mappings, err := resolveFastbootMembersFromSlots(preview, sctx.State, repackedSlots)
	if err != nil {
		return "", nil, err
	}
	if sctx.State.PackageMembers == nil {
		sctx.State.PackageMembers = make(map[string]string, len(mappings))
	}
	replacements := make([]fastboot.Replacement, 0, len(mappings))
	for _, m := range mappings {
		sctx.State.PackageMembers[m.Slot.Partition] = m.Member
		replacements = append(replacements, fastboot.Replacement{
			Member: m.Member,
			Source: m.Slot.RepackedImage,
		})
	}

	outFormat := strings.ToLower(strings.TrimSpace(sctx.ResolvedParams["format"]))
	if outFormat == "" && doc.Overrides != nil && doc.Overrides.OutputFormat != nil && strings.TrimSpace(*doc.Overrides.OutputFormat) != "" {
		outFormat = strings.ToLower(strings.TrimSpace(*doc.Overrides.OutputFormat))
	}
	if outFormat == "" {
		outFormat = strings.ToLower(strings.TrimSpace(cfg.RepackDefaults.OutputFormat))
	}
	if outFormat == "" || outFormat == "script" {
		outFormat = "fastboot_script"
	} else if outFormat == "tgz" {
		outFormat = "fastboot_tgz"
	}

	compression := cfg.RepackDefaults.CompressionLevel
	if doc.Overrides != nil && doc.Overrides.CompressionLevel != nil {
		compression = *doc.Overrides.CompressionLevel
	}

	var anchor *avb.TrustAnchor
	if anchorPath := strings.TrimSpace(sctx.ResolvedParams["trust_anchor"]); anchorPath != "" {
		loaded, aErr := avb.ReadTrustAnchor(anchorPath)
		if aErr != nil {
			return "", nil, aErr
		}
		anchor = &loaded
	}

	pkgBaseDir := filepath.Join(runOutDir, "repacked-package")
	if err := os.MkdirAll(pkgBaseDir, 0755); err != nil {
		return "", nil, err
	}
	info := rommeta.Inspect(filepath.Base(pkgPath))
	if preview.ROMInfo != nil {
		info = *preview.ROMInfo
	}
	model := strings.TrimSpace(sctx.Vars["model"])
	if model == "" {
		model = info.ModelCode
	}
	version := strings.TrimSpace(sctx.Vars["version"])
	if version == "" {
		version = info.Version
	}

	switch outFormat {
	case "fastboot_script":
		stem := rommeta.RenderOutputName(cfg.Paths.OutputNameTemplate, rommeta.OutputNameVars{
			Model:        model,
			Version:      version,
			Region:       info.RegionCode,
			Format:       "script",
			FallbackStem: filepath.Base(pkgPath),
		}, time.Now())
		pkgDir, aErr := allocateUniqueDir(pkgBaseDir, stem)
		if aErr != nil {
			return "", nil, apperr.Wrap(apperr.CodeStateSaveFailed, "无法原子分配唯一 fastboot 导出目录。", pkgBaseDir, aErr)
		}
		stageTmp, stErr := os.MkdirTemp(pkgBaseDir, ".fb-stage-*")
		if stErr != nil {
			_ = os.RemoveAll(pkgDir)
			return "", nil, stErr
		}
		_ = os.Remove(stageTmp)
		res, rErr := fastboot.ExportScriptPackage(ctx, preview, replacements, stageTmp, anchor, nil)
		if rErr != nil {
			_ = os.RemoveAll(stageTmp)
			_ = os.RemoveAll(pkgDir)
			return "", nil, rErr
		}
		if mvErr := moveDirEntriesInto(stageTmp, pkgDir); mvErr != nil {
			_ = os.RemoveAll(stageTmp)
			_ = os.RemoveAll(pkgDir)
			return "", nil, mvErr
		}
		_ = os.RemoveAll(stageTmp)
		sctx.State.RepackedPackagePath = pkgDir
		sctx.State.RepackedPackageFormat = "fastboot_script"
		return fmt.Sprintf("整包 fastboot 脚本包回打包通过回读校验（替换 %d 分区 · 保留 %d 脚本 · 核验 %d 成员）",
			len(res.Changes), res.PreservedScripts, res.VerifiedMembers), []string{pkgDir}, nil

	case "fastboot_tgz":
		stem := rommeta.RenderOutputName(cfg.Paths.OutputNameTemplate, rommeta.OutputNameVars{
			Model:        model,
			Version:      version,
			Region:       info.RegionCode,
			Format:       "tgz",
			FallbackStem: filepath.Base(pkgPath),
		}, time.Now())
		outTgz, aErr := reserveUniqueFilePath(pkgBaseDir, stem, ".tgz")
		if aErr != nil {
			return "", nil, apperr.Wrap(apperr.CodeStateSaveFailed, "无法原子分配唯一 fastboot tgz 输出路径。", pkgBaseDir, aErr)
		}
		stageFile, sErr := os.CreateTemp(pkgBaseDir, ".fb-tgz-*.tmp")
		if sErr != nil {
			_ = os.Remove(outTgz)
			return "", nil, sErr
		}
		stageTgz := stageFile.Name()
		_ = stageFile.Close()
		_ = os.Remove(stageTgz)
		res, rErr := fastboot.Repack(ctx, preview, replacements, stageTgz, compression, anchor, nil)
		if rErr != nil {
			_ = os.Remove(stageTgz)
			_ = os.Remove(outTgz)
			return "", nil, rErr
		}
		if err := os.Rename(stageTgz, outTgz); err != nil {
			_ = os.Remove(stageTgz)
			_ = os.Remove(outTgz)
			return "", nil, err
		}
		sctx.State.RepackedPackagePath = outTgz
		sctx.State.RepackedPackageFormat = "fastboot_tgz"
		return fmt.Sprintf("整包小米线刷包 (.tgz) 回打包通过回读校验（%d 字节 · 替换 %d 分区 · 保留 %d 脚本）",
			res.SizeBytes, len(res.Changes), res.PreservedScripts), []string{outTgz}, nil

	default:
		return "", nil, apperr.New(apperr.CodeUnsupportedFormat, "repack_package 不支持的输出格式："+outFormat+"（支持 fastboot_script / fastboot_tgz）", outFormat)
	}
}

func (s *Service) execSchemeVerifyByReunpack(ctx context.Context, cfg settings.GlobalSettings, sctx *scheme.StepContext, runOutDir string) (string, []string, error) {
	// If a full fastboot package was built by repack_package, verify the package & its replaced partition images!
	if sctx.State.RepackedPackagePath != "" && strings.TrimSpace(sctx.Partition) == "" {
		pkgPath := sctx.State.RepackedPackagePath
		switch sctx.State.RepackedPackageFormat {
		case "fastboot_tgz":
			inspected, err := fastboot.Inspect(ctx, pkgPath, nil)
			if err != nil {
				return "", nil, apperr.Wrap(apperr.CodeVerifyUnpackFailed, "整包 .tgz 独立回读校验失败。", pkgPath, err)
			}
			tmpVerify, err := os.MkdirTemp(runOutDir, ".verify-reunpack-")
			if err != nil {
				return "", nil, err
			}
			defer os.RemoveAll(tmpVerify)
			repackedSlots := collectUniquePartitionSlots(sctx.State, true)
			if len(repackedSlots) == 0 {
				return "", nil, apperr.New(apperr.CodeVerifyUnpackFailed, "整包 .tgz 解回校验失败：未找到已回打包的替换分区记录。", pkgPath)
			}
			mappings, mErr := resolveFastbootMembersFromSlots(inspected, sctx.State, repackedSlots)
			if mErr != nil {
				return "", nil, apperr.Wrap(apperr.CodeVerifyUnpackFailed, "整包 .tgz 内未匹配到待核验的替换分区镜像。", pkgPath, mErr)
			}
			wantMembers := make(map[string]string, len(mappings))
			for _, m := range mappings {
				if err := validatePartitionName(m.Slot.Partition); err != nil {
					return "", nil, err
				}
				wantMembers[m.Member] = m.Slot.Partition
			}
			verifiedParts := 0
			var toExtract []fastboot.Image
			for _, img := range inspected.Images {
				if _, ok := wantMembers[img.Member]; ok {
					toExtract = append(toExtract, img)
				}
			}
			if len(toExtract) == 0 {
				return "", nil, apperr.New(apperr.CodeVerifyUnpackFailed, "整包 .tgz 解回校验失败：归档中未找到任何已替换的分区镜像成员。", pkgPath)
			}
			if err := fastboot.ExtractSelection(ctx, inspected, toExtract, nil, func(img fastboot.Image, body io.Reader) error {
				part := wantMembers[img.Member]
				if err := validatePartitionName(part); err != nil {
					return err
				}
				baseName, err := validateLocalFileName(filepath.Base(img.Name))
				if err != nil {
					return err
				}
				imgOut := filepath.Join(tmpVerify, baseName)
				f, fErr := os.Create(imgOut)
				if fErr != nil {
					return fErr
				}
				_, cErr := io.Copy(f, body)
				clErr := f.Close()
				if cErr != nil {
					return cErr
				}
				if clErr != nil {
					return clErr
				}
				if _, uErr := s.images.UnpackImage(ctx, imgengine.UnpackRequest{
					ImagePath:     imgOut,
					PartitionName: part,
					WorkTreeDir:   filepath.Join(tmpVerify, "tree-"+part),
					ContextDir:    filepath.Join(tmpVerify, "ctx-"+part),
					ToolsWorkDir:  cfg.Paths.ToolsWorkDir,
					TempDir:       filepath.Join(tmpVerify, "tmp-"+part),
				}, nil); uErr != nil {
					return apperr.Wrap(apperr.CodeVerifyUnpackFailed, fmt.Sprintf("整包内替换分区 %s 解回校验失败。", part), imgOut, uErr)
				}
				verifiedParts++
				return nil
			}); err != nil {
				return "", nil, err
			}
			if verifiedParts == 0 || verifiedParts < len(wantMembers) {
				return "", nil, apperr.New(apperr.CodeVerifyUnpackFailed, fmt.Sprintf("整包 .tgz 解回校验未覆盖全部替换分区（预期 %d 个，实际核验 %d 个）。", len(wantMembers), verifiedParts), pkgPath)
			}
			return fmt.Sprintf("整包 .tgz 解回校验通过（共 %d 镜像，已解回核验 %d 个替换分区，SHA-256 %s…）",
				len(inspected.Images), verifiedParts, inspected.SHA256[:12]), nil, nil

		case "fastboot_script":
			tmpVerify, err := os.MkdirTemp(runOutDir, ".verify-reunpack-")
			if err != nil {
				return "", nil, err
			}
			defer os.RemoveAll(tmpVerify)
			repackedSlots := collectUniquePartitionSlots(sctx.State, true)
			if len(repackedSlots) == 0 {
				return "", nil, apperr.New(apperr.CodeVerifyUnpackFailed, "整包 fastboot 脚本包解回校验失败：未找到已回打包的替换分区记录。", pkgPath)
			}
			verifiedParts := 0
			for _, slot := range repackedSlots {
				if err := validatePartitionName(slot.Partition); err != nil {
					return "", nil, err
				}
				candidate := resolveScriptPackageMemberPath(pkgPath, sctx.State, slot)
				if candidate == "" {
					return "", nil, apperr.New(apperr.CodeVerifyUnpackFailed, fmt.Sprintf("脚本包内缺少替换分区镜像 %s。", slot.Partition), pkgPath)
				}
				if _, sErr := os.Stat(candidate); sErr != nil {
					return "", nil, apperr.Wrap(apperr.CodeVerifyUnpackFailed, fmt.Sprintf("脚本包内缺少替换分区镜像 %s。", slot.Partition), candidate, sErr)
				}
				if _, uErr := s.images.UnpackImage(ctx, imgengine.UnpackRequest{
					ImagePath:     candidate,
					PartitionName: slot.Partition,
					WorkTreeDir:   filepath.Join(tmpVerify, "tree-"+slot.Partition),
					ContextDir:    filepath.Join(tmpVerify, "ctx-"+slot.Partition),
					ToolsWorkDir:  cfg.Paths.ToolsWorkDir,
					TempDir:       filepath.Join(tmpVerify, "tmp-"+slot.Partition),
				}, nil); uErr != nil {
					return "", nil, apperr.Wrap(apperr.CodeVerifyUnpackFailed, fmt.Sprintf("脚本包内替换分区 %s 解回校验失败。", slot.Partition), candidate, uErr)
				}
				verifiedParts++
			}
			if verifiedParts == 0 {
				return "", nil, apperr.New(apperr.CodeVerifyUnpackFailed, "整包 fastboot 脚本包解回校验失败：未核验到任何替换分区镜像。", pkgPath)
			}
			return fmt.Sprintf("整包 fastboot 脚本包解回校验通过（已独立解回核验 %d 个替换分区）", verifiedParts), nil, nil
		}
	}

	// Single or multi-partition image unpack verification.
	var targets []scheme.PartitionSlot
	if strings.TrimSpace(sctx.Partition) != "" || strings.TrimSpace(sctx.ResolvedParams["partition"]) != "" {
		if slot, err := resolveActiveSlot(sctx); err == nil && slot.RepackedImage != "" {
			targets = []scheme.PartitionSlot{slot}
		}
	} else {
		targets = collectUniquePartitionSlots(sctx.State, true)
	}
	if len(targets) == 0 && sctx.State.LastRepackedImage != "" {
		targets = []scheme.PartitionSlot{{Partition: sctx.State.LastPartition, RepackedImage: sctx.State.LastRepackedImage}}
	}
	if len(targets) == 0 {
		return "", nil, apperr.New(apperr.CodeFileNotFound, "verify_by_reunpack 未找到待校验的回打包镜像。", "")
	}

	tmpVerify, err := os.MkdirTemp(runOutDir, ".verify-reunpack-")
	if err != nil {
		return "", nil, err
	}
	defer os.RemoveAll(tmpVerify)

	totalFiles := 0
	var lastFS, lastSHA string
	for _, slot := range targets {
		if err := validatePartitionName(slot.Partition); err != nil {
			return "", nil, err
		}
		res, uErr := s.images.UnpackImage(ctx, imgengine.UnpackRequest{
			ImagePath:     slot.RepackedImage,
			PartitionName: slot.Partition,
			WorkTreeDir:   filepath.Join(tmpVerify, "tree-"+slot.Partition),
			ContextDir:    filepath.Join(tmpVerify, "ctx-"+slot.Partition),
			ToolsWorkDir:  cfg.Paths.ToolsWorkDir,
			TempDir:       filepath.Join(tmpVerify, "tmp-"+slot.Partition),
		}, nil)
		if uErr != nil {
			return "", nil, apperr.Wrap(apperr.CodeVerifyUnpackFailed, "成品解回校验失败。", slot.RepackedImage, uErr)
		}
		totalFiles += res.FileCount
		lastFS = res.Filesystem
		lastSHA = res.SourceSHA256
	}
	if len(targets) == 1 {
		return fmt.Sprintf("成品解回校验通过（%s · %d 个普通文件 · SHA-256 %s…）", lastFS, totalFiles, lastSHA[:12]), nil, nil
	}
	return fmt.Sprintf("多分区成品解回校验全部通过（%d 个分区 · 共 %d 个普通文件）", len(targets), totalFiles), nil, nil
}

func (s *Service) execSchemeExport(ctx context.Context, cfg settings.GlobalSettings, sctx *scheme.StepContext, runOutDir string) (string, []string, error) {
	if err := ctx.Err(); err != nil {
		return "", nil, err
	}
	destDir := strings.TrimSpace(sctx.ResolvedParams["dest"])
	if destDir == "" {
		destDir = filepath.Join(runOutDir, "export")
	}
	if err := os.MkdirAll(destDir, 0755); err != nil {
		return "", nil, apperr.Wrap(apperr.CodeStateSaveFailed, "无法创建导出目录。", destDir, err)
	}

	tpl := strings.TrimSpace(sctx.ResolvedParams["name_template"])
	if tpl == "" {
		tpl = cfg.Paths.OutputNameTemplate
	}
	now := time.Now()
	pkgInfo := rommeta.Inspect(filepath.Base(strings.TrimSpace(sctx.Vars["package_path"])))

	// Case 1: Export a full repacked fastboot package (script dir or .tgz) built by repack_package.
	if sctx.State.RepackedPackagePath != "" && strings.TrimSpace(sctx.Partition) == "" {
		srcPkg := sctx.State.RepackedPackagePath
		fmtTag := "script"
		ext := ""
		if sctx.State.RepackedPackageFormat == "fastboot_tgz" {
			fmtTag = "tgz"
			ext = ".tgz"
		}
		stem := rommeta.RenderOutputName(tpl, rommeta.OutputNameVars{
			Model:        sctx.Vars["model"],
			Version:      sctx.Vars["version"],
			Region:       pkgInfo.RegionCode,
			Format:       fmtTag,
			FallbackStem: filepath.Base(srcPkg),
		}, now)
		if ext == ".tgz" {
			destPath, sha, n, err := copyFileToUniqueWithSHA256(ctx, srcPkg, destDir, stem, ext)
			if err != nil {
				return "", nil, apperr.Wrap(apperr.CodeStateSaveFailed, "导出整包线刷包失败。", destDir, err)
			}
			sctx.State.ExportedArtifacts = append(sctx.State.ExportedArtifacts, destPath)
			return fmt.Sprintf("已按命名模板导出整包 %s（%d 字节，SHA-256 %s…）", filepath.Base(destPath), n, sha[:12]), []string{destPath}, nil
		}
		destPath, err := allocateUniqueDir(destDir, stem)
		if err != nil {
			return "", nil, apperr.Wrap(apperr.CodeStateSaveFailed, "无法创建唯一导出目录。", destDir, err)
		}
		filesCopied, err := copyDirRecursive(ctx, srcPkg, destPath)
		if err != nil {
			_ = os.RemoveAll(destPath)
			return "", nil, apperr.Wrap(apperr.CodeStateSaveFailed, "导出整包 fastboot 脚本包目录失败。", destPath, err)
		}
		sctx.State.ExportedArtifacts = append(sctx.State.ExportedArtifacts, destPath)
		return fmt.Sprintf("已按命名模板导出整包脚本目录 %s（%d 个文件）", filepath.Base(destPath), filesCopied), []string{destPath}, nil
	}

	// Case 2: Export single or multiple repacked partition images with collision-proof naming.
	var targets []scheme.PartitionSlot
	explicitPart := strings.TrimSpace(sctx.Partition)
	if explicitPart == "" {
		explicitPart = strings.TrimSpace(sctx.ResolvedParams["partition"])
	}
	if explicitPart != "" {
		if slot, err := resolveActiveSlot(sctx); err == nil && slot.RepackedImage != "" {
			targets = []scheme.PartitionSlot{slot}
		}
	} else {
		targets = collectUniquePartitionSlots(sctx.State, true)
	}
	if len(targets) == 0 && sctx.State.LastRepackedImage != "" {
		targets = []scheme.PartitionSlot{{Partition: sctx.State.LastPartition, RepackedImage: sctx.State.LastRepackedImage}}
	}
	if len(targets) == 0 {
		return "", nil, apperr.New(apperr.CodeFileNotFound, "export 步骤未找到已生成的成品镜像。", "")
	}

	multiPart := len(targets) > 1 || sctx.LoopPartitionCount > 1 || len(collectUniquePartitionSlots(sctx.State, true)) > 1
	exported := make([]string, 0, len(targets))
	var lastSummary string
	for _, slot := range targets {
		srcImg := slot.RepackedImage
		part := slot.Partition
		ext := filepath.Ext(srcImg)
		if ext == "" {
			ext = ".img"
		}
		stem := rommeta.RenderPartitionOutputName(tpl, rommeta.OutputNameVars{
			Model:        sctx.Vars["model"],
			Version:      sctx.Vars["version"],
			Region:       pkgInfo.RegionCode,
			Format:       strings.TrimPrefix(strings.ToLower(ext), "."),
			Partition:    part,
			FallbackStem: strings.TrimSuffix(filepath.Base(srcImg), ext),
		}, now, multiPart)
		destFile, sha, n, err := copyFileToUniqueWithSHA256(ctx, srcImg, destDir, stem, ext)
		if err != nil {
			return "", nil, apperr.Wrap(apperr.CodeStateSaveFailed, "导出成品文件失败。", destDir, err)
		}
		sctx.State.ExportedArtifacts = append(sctx.State.ExportedArtifacts, destFile)
		exported = append(exported, destFile)
		lastSummary = fmt.Sprintf("已按命名模板导出 %s（%d 字节，SHA-256 %s…）", filepath.Base(destFile), n, sha[:12])
	}
	if len(exported) == 1 {
		return lastSummary, exported, nil
	}
	names := make([]string, 0, len(exported))
	for _, p := range exported {
		names = append(names, filepath.Base(p))
	}
	return fmt.Sprintf("已按防覆盖命名规则导出 %d 个分区镜像：%s", len(exported), strings.Join(names, ", ")), exported, nil
}

func resolveActiveSlot(sctx *scheme.StepContext) (scheme.PartitionSlot, error) {
	key := strings.TrimSpace(sctx.Partition)
	if key == "" {
		key = strings.TrimSpace(sctx.ResolvedParams["partition"])
	}
	if key == "" {
		key = sctx.State.LastPartition
	}
	if key != "" {
		if slot, ok := sctx.State.PartitionSlots[key]; ok && slot.WorkTree != "" {
			return slot, nil
		}
	}
	return scheme.PartitionSlot{}, apperr.New(apperr.CodeContextMissing, "当前步骤缺少已解包的分区上下文（请先执行 unpack_image）。", key)
}

func (s *Service) execSchemeInjectRoot(ctx context.Context, sctx *scheme.StepContext, runOutDir string) (string, []string, error) {
	provider := strings.ToLower(strings.TrimSpace(sctx.ResolvedParams["type"]))
	if provider == "" {
		provider = strings.ToLower(strings.TrimSpace(sctx.ResolvedParams["provider"]))
	}
	if provider == "" {
		return "", nil, apperr.New(apperr.CodeInvalidPath, "inject_root 步骤缺少 type 参数（magisk / kernelsu / apatch）。", "")
	}
	payload := strings.TrimSpace(sctx.ResolvedParams["payload"])
	if payload == "" {
		return "", nil, apperr.New(apperr.CodeInvalidPath, "inject_root 步骤缺少离线载荷 payload 路径（Magisk APK/ZIP、KernelSU Image/ZIP 或 APatch 内核/kpimg）。", provider)
	}

	part := strings.TrimSpace(sctx.Partition)
	if part == "" {
		part = strings.TrimSpace(sctx.ResolvedParams["partition"])
	}
	imgPath := ""
	if part != "" {
		if p, ok := sctx.State.PackageImages[part]; ok {
			imgPath = p
		}
	}
	if imgPath == "" {
		// Prefer init_boot for Magisk if present in package images, otherwise boot, otherwise package_path.
		if provider == bootimg.ProviderMagisk {
			if p, ok := sctx.State.PackageImages["init_boot"]; ok {
				part, imgPath = "init_boot", p
			}
		}
		if imgPath == "" {
			if p, ok := sctx.State.PackageImages["boot"]; ok {
				part, imgPath = "boot", p
			}
		}
		if imgPath == "" {
			imgPath = strings.TrimSpace(sctx.Vars["package_path"])
			if part == "" {
				part = inferPartitionNameFromPath(imgPath)
			}
		}
	}
	if imgPath == "" {
		return "", nil, apperr.New(apperr.CodeInvalidPath, "inject_root 未找到可修补的 boot / init_boot 镜像路径。", provider)
	}
	if err := validatePartitionName(part); err != nil {
		return "", nil, err
	}

	parseBoolParam := func(key string, def bool) bool {
		v := strings.ToLower(strings.TrimSpace(sctx.ResolvedParams[key]))
		if v == "" {
			return def
		}
		return v == "true" || v == "1" || v == "yes"
	}

	outDir := filepath.Join(runOutDir, "root-injected", part)
	runner := executil.NewRunner(s.logger)
	res, err := bootimg.InjectRoot(ctx, bootimg.RootInjectRequest{
		Provider:         provider,
		InputImagePath:   imgPath,
		PayloadPath:      payload,
		AuxLKMPath:       strings.TrimSpace(sctx.ResolvedParams["aux_lkm"]),
		KPToolsPath:      strings.TrimSpace(sctx.ResolvedParams["kptools"]),
		SuperKey:         strings.TrimSpace(sctx.ResolvedParams["super_key"]),
		OutputDir:        outDir,
		KeepVerity:       parseBoolParam("keep_verity", true),
		KeepForceEncrypt: parseBoolParam("keep_force_encrypt", true),
		PatchVBMetaFlag:  parseBoolParam("patch_vbmeta_flag", false),
		RecoveryMode:     parseBoolParam("recovery_mode", false),
		PreserveSize:     parseBoolParam("preserve_size", true),
	}, runner)
	if err != nil {
		return "", nil, err
	}
	slot := sctx.State.PartitionSlots[part]
	slot.Partition = part
	slot.RepackedImage = res.OutputImagePath
	sctx.State.PartitionSlots[part] = slot
	sctx.State.LastRepackedImage = res.OutputImagePath
	sctx.State.LastPartition = part
	return fmt.Sprintf("已完成 %s 离线注入（%s -> %s，回读校验通过）", provider, part, filepath.Base(res.OutputImagePath)), []string{res.OutputImagePath, res.ReportJSONPath, res.ReportMDPath}, nil
}

func (s *Service) execSchemeRepackSuper(ctx context.Context, cfg settings.GlobalSettings, doc scheme.Document, sctx *scheme.StepContext, runOutDir string) (string, []string, error) {
	sourceSuper := strings.TrimSpace(sctx.ResolvedParams["source"])
	if sourceSuper == "" {
		sourceSuper = strings.TrimSpace(sctx.ResolvedParams["super_image"])
	}
	if sourceSuper == "" && sctx.State != nil && sctx.State.PackageImages != nil {
		sourceSuper = strings.TrimSpace(sctx.State.PackageImages["super"])
	}
	if sourceSuper == "" {
		if pkg := strings.TrimSpace(sctx.Vars["package_path"]); pkg != "" {
			if probe, err := superimage.Open(ctx, pkg, 0); err == nil {
				_ = probe.Close()
				sourceSuper = pkg
			}
		}
	}
	if sourceSuper == "" {
		return "", nil, apperr.New(apperr.CodeFileNotFound, "repack_super 未找到源 super.img（请先通过 unpack_package 提取或在 params.source 指定 super 路径）。", "")
	}

	var slotNum uint32
	if rawSlot := strings.TrimSpace(sctx.ResolvedParams["slot"]); rawSlot != "" {
		v, err := strconv.ParseUint(rawSlot, 10, 32)
		if err != nil {
			return "", nil, apperr.New(apperr.CodeConfigParseFailed, fmt.Sprintf("repack_super 槽位参数 slot=%q 无效。", rawSlot), rawSlot)
		}
		slotNum = uint32(v)
	}
	sparseMode := strings.TrimSpace(sctx.ResolvedParams["sparse_mode"])
	if sparseMode == "" {
		sparseMode = "keep"
	}
	allowResize := false
	if rawResize := strings.ToLower(strings.TrimSpace(sctx.ResolvedParams["allow_resize"])); rawResize == "true" || rawResize == "1" || rawResize == "yes" {
		allowResize = true
	}

	superImg, err := superimage.Open(ctx, sourceSuper, slotNum)
	if err != nil {
		return "", nil, err
	}
	defer superImg.Close()

	// Build partition name lookup inside the opened super slot.
	partByLower := make(map[string]string, len(superImg.Layout.Partitions))
	for _, p := range superImg.Layout.Partitions {
		partByLower[strings.ToLower(p.Name)] = p.Name
	}
	matchSuperPartition := func(name string) (string, bool) {
		low := strings.ToLower(strings.TrimSpace(name))
		if low == "" || low == "super" {
			return "", false
		}
		if exact, ok := partByLower[low]; ok {
			return exact, true
		}
		suffix := "_a"
		if slotNum == 1 {
			suffix = "_b"
		}
		if matched, ok := partByLower[low+suffix]; ok {
			return matched, true
		}
		for _, alt := range []string{"_a", "_b"} {
			if matched, ok := partByLower[low+alt]; ok {
				return matched, true
			}
		}
		return "", false
	}

	replByPart := make(map[string]superimage.Replacement)
	if explicitPart := strings.TrimSpace(sctx.ResolvedParams["partition"]); explicitPart != "" {
		if explicitRepl := strings.TrimSpace(sctx.ResolvedParams["replacement"]); explicitRepl != "" {
			if matched, ok := matchSuperPartition(explicitPart); ok {
				replByPart[strings.ToLower(matched)] = superimage.Replacement{Partition: matched, Path: explicitRepl}
			} else {
				replByPart[strings.ToLower(explicitPart)] = superimage.Replacement{Partition: explicitPart, Path: explicitRepl}
			}
		}
	}
	for _, slot := range collectUniquePartitionSlots(sctx.State, true) {
		if matched, ok := matchSuperPartition(slot.Partition); ok {
			key := strings.ToLower(matched)
			if _, exists := replByPart[key]; !exists {
				replByPart[key] = superimage.Replacement{Partition: matched, Path: slot.RepackedImage}
			}
		}
	}
	replacements := make([]superimage.Replacement, 0, len(replByPart))
	for _, r := range replByPart {
		replacements = append(replacements, r)
	}
	slices.SortFunc(replacements, func(a, b superimage.Replacement) int {
		return strings.Compare(a.Partition, b.Partition)
	})

	tools, err := s.tools.EnsurePartitionTools(cfg.Paths.ToolsWorkDir)
	if err != nil {
		return "", nil, err
	}

	superDir := filepath.Join(runOutDir, "super")
	if err := os.MkdirAll(superDir, 0o755); err != nil {
		return "", nil, apperr.Wrap(apperr.CodeStateSaveFailed, "无法创建 super 重组输出目录。", superDir, err)
	}
	outSuper := filepath.Join(superDir, "super.img")
	_ = os.Remove(outSuper)

	built, err := superImg.RepackWithOptions(ctx, tools, s.runner, outSuper, superimage.RepackOptions{
		Replacements:     replacements,
		OutputSparseMode: sparseMode,
		AllowResize:      allowResize,
	}, nil)
	if err != nil {
		return "", nil, err
	}

	if sctx.State.PackageImages == nil {
		sctx.State.PackageImages = make(map[string]string)
	}
	if sctx.State.PartitionSlots == nil {
		sctx.State.PartitionSlots = make(map[string]scheme.PartitionSlot)
	}
	sctx.State.PackageImages["super"] = built.ImagePath
	sctx.State.PartitionSlots["super"] = scheme.PartitionSlot{
		Partition:     "super",
		SourceImage:   sourceSuper,
		RepackedImage: built.ImagePath,
	}
	sctx.State.LastPartition = "super"
	sctx.State.LastRepackedImage = built.ImagePath

	return fmt.Sprintf("super.img 重组并通过回读校验（替换 %d 分区 · %d 字节 · sparse=%t）",
		len(replacements), built.SizeBytes, built.Sparse), []string{built.ImagePath}, nil
}

func (s *Service) resolveSchemeAVBKey(rawKey, expectedSHA string) (string, string, error) {
	trimmed := strings.TrimSpace(rawKey)
	if trimmed == "" {
		return "", "", apperr.New(apperr.CodeKeyInvalid, "sign_avb 缺少签名密钥参数 params.key（支持本地密钥库 SHA-256 指纹或 PEM 私钥文件路径）。", "")
	}

	// 1. Exact 64-hex SHA-256 lookup in stored AVB keyring.
	lowHex := strings.ToLower(strings.TrimSuffix(trimmed, ".ofkey"))
	if avbFingerprint.MatchString(lowHex) {
		stored := s.storedKey(lowHex)
		if fi, err := os.Stat(stored.Path); err == nil && fi.Mode().IsRegular() {
			if expectedSHA != "" && !strings.EqualFold(expectedSHA, stored.SHA256) {
				return "", "", apperr.New(apperr.CodeKeyInvalid, "指定的 AVB 密钥指纹与 params.key_sha256 不一致。", lowHex)
			}
			return stored.Path, stored.SHA256, nil
		}
	}

	// 2. Prefix/name match in stored AVB keyring (e.g. 8+ hex prefix).
	if len(lowHex) >= 8 {
		if listResp := s.ListAVBKeys(); listResp.OK {
			var matches []storedAVBKey
			for _, k := range listResp.Data {
				if strings.HasPrefix(k.SHA256, lowHex) || strings.EqualFold(filepath.Base(k.Path), trimmed) {
					matches = append(matches, k)
				}
			}
			if len(matches) == 1 {
				if expectedSHA != "" && !strings.EqualFold(expectedSHA, matches[0].SHA256) {
					return "", "", apperr.New(apperr.CodeKeyInvalid, "匹配到的密钥库指纹与 params.key_sha256 不一致。", matches[0].SHA256)
				}
				return matches[0].Path, matches[0].SHA256, nil
			}
		}
	}

	// 3. Treat as PEM / .ofkey file path and inspect via avb.InspectSigningKey.
	cleanPath := filepath.Clean(trimmed)
	info, err := avb.InspectSigningKey(cleanPath)
	if err != nil {
		return "", "", err
	}
	if expectedSHA != "" && !strings.EqualFold(expectedSHA, info.SHA256) {
		return "", "", apperr.New(apperr.CodeKeyInvalid, "PEM 私钥的公钥指纹与 params.key_sha256 不一致。", info.SHA256)
	}
	return cleanPath, info.SHA256, nil
}

func (s *Service) execSchemeSignAVB(ctx context.Context, sctx *scheme.StepContext, runOutDir string) (string, []string, error) {
	rawKey := strings.TrimSpace(sctx.ResolvedParams["key"])
	if rawKey == "" {
		rawKey = strings.TrimSpace(sctx.ResolvedParams["key_path"])
	}
	expectedSHA := strings.TrimSpace(sctx.ResolvedParams["key_sha256"])
	keyPath, keySHA, err := s.resolveSchemeAVBKey(rawKey, expectedSHA)
	if err != nil {
		return "", nil, err
	}

	mode := strings.ToLower(strings.TrimSpace(sctx.ResolvedParams["mode"]))
	if mode == "" {
		if strings.TrimSpace(sctx.ResolvedParams["flags"]) != "" {
			mode = "flags"
		} else if len(collectUniquePartitionSlots(sctx.State, true)) > 0 {
			mode = "footer"
		} else {
			mode = "vbmeta"
		}
	}

	outDir := filepath.Join(runOutDir, "avb-signed")
	if err := os.MkdirAll(outDir, 0o755); err != nil {
		return "", nil, apperr.Wrap(apperr.CodeStateSaveFailed, "无法创建 AVB 签名输出目录。", outDir, err)
	}

	parseFlags := func(required bool) (uint32, bool, error) {
		raw := strings.TrimSpace(sctx.ResolvedParams["flags"])
		if raw == "" {
			if required {
				return 0, false, apperr.New(apperr.CodeAVBDescriptorFailed, "sign_avb mode=flags 必须提供 params.flags（0–3）。", "")
			}
			return 0, false, nil
		}
		v, pErr := strconv.ParseUint(raw, 10, 32)
		if pErr != nil || uint32(v) > avb.FlagDisableAll {
			return 0, false, apperr.New(apperr.CodeAVBDescriptorFailed, "AVB flags 仅支持 0、1、2 或 3。", raw)
		}
		return uint32(v), true, nil
	}

	switch mode {
	case "footer":
		var targets []scheme.PartitionSlot
		explicitPart := strings.TrimSpace(sctx.Partition)
		if explicitPart == "" {
			explicitPart = strings.TrimSpace(sctx.ResolvedParams["partition"])
		}
		if explicitPart != "" {
			if slot, ok := sctx.State.PartitionSlots[explicitPart]; ok && strings.TrimSpace(slot.RepackedImage) != "" {
				targets = []scheme.PartitionSlot{slot}
			}
		} else {
			targets = collectUniquePartitionSlots(sctx.State, true)
		}
		if len(targets) == 0 {
			return "", nil, apperr.New(apperr.CodeFileNotFound, "sign_avb (mode=footer) 未找到已回打包的分区镜像。", explicitPart)
		}

		artifacts := make([]string, 0, len(targets))
		for _, slot := range targets {
			templatePath := strings.TrimSpace(sctx.ResolvedParams["template"])
			if templatePath == "" {
				templatePath = strings.TrimSpace(slot.SourceImage)
			}
			if templatePath == "" && sctx.State != nil && sctx.State.PackageImages != nil {
				templatePath = strings.TrimSpace(sctx.State.PackageImages[slot.Partition])
			}
			if templatePath == "" {
				return "", nil, apperr.New(apperr.CodeFileNotFound, fmt.Sprintf("sign_avb 缺少分区 %s 的原始 AVB Footer 模板镜像。", slot.Partition), slot.Partition)
			}
			outImg, aErr := reserveUniqueFilePath(outDir, slot.Partition+"-signed", ".img")
			if aErr != nil {
				return "", nil, apperr.Wrap(apperr.CodeStateSaveFailed, "无法原子分配签名输出路径。", outDir, aErr)
			}
			stageImg, stErr := makeUnclaimedStagePath(outDir, ".avb-stage-*.img")
			if stErr != nil {
				_ = os.Remove(outImg)
				return "", nil, stErr
			}
			wantSparse := strings.EqualFold(strings.TrimSpace(sctx.ResolvedParams["sparse"]), "true")
			if !wantSparse {
				if insp, iErr := avb.InspectImage(ctx, templatePath); iErr == nil && insp.Sparse {
					wantSparse = true
				}
			}
			var signErr error
			if wantSparse {
				_, signErr = avb.SignSparseFooter(ctx, templatePath, slot.RepackedImage, keyPath, keySHA, stageImg, nil)
			} else {
				_, signErr = avb.SignHashFooter(ctx, templatePath, slot.RepackedImage, keyPath, keySHA, stageImg, nil)
			}
			if signErr != nil {
				_ = os.Remove(stageImg)
				_ = os.Remove(outImg)
				return "", nil, signErr
			}
			if mvErr := os.Rename(stageImg, outImg); mvErr != nil {
				_ = os.Remove(stageImg)
				_ = os.Remove(outImg)
				return "", nil, mvErr
			}
			// Update slot RepackedImage so downstream repack_package / export uses the signed image.
			oldRepacked := slot.RepackedImage
			slot.RepackedImage = outImg
			sctx.State.PartitionSlots[slot.Partition] = slot
			for k, existing := range sctx.State.PartitionSlots {
				if existing.RepackedImage != "" && pathIdentity(existing.RepackedImage) == pathIdentity(oldRepacked) {
					existing.RepackedImage = outImg
					sctx.State.PartitionSlots[k] = existing
				}
			}
			sctx.State.LastRepackedImage = outImg
			sctx.State.LastPartition = slot.Partition
			artifacts = append(artifacts, outImg)
		}
		return fmt.Sprintf("已完成 %d 个分区的 AVB Footer 离线签名（公钥 %s…）", len(artifacts), keySHA[:12]), artifacts, nil

	case "vbmeta", "flags":
		flagsVal, hasFlags, fErr := parseFlags(mode == "flags")
		if fErr != nil {
			return "", nil, fErr
		}
		vbSource := strings.TrimSpace(sctx.ResolvedParams["source"])
		if vbSource == "" {
			vbSource = strings.TrimSpace(sctx.ResolvedParams["vbmeta"])
		}
		if vbSource == "" && sctx.State != nil && sctx.State.PackageImages != nil {
			vbSource = strings.TrimSpace(sctx.State.PackageImages["vbmeta"])
		}
		if vbSource == "" {
			if pkg := strings.TrimSpace(sctx.Vars["package_path"]); pkg != "" {
				if insp, iErr := avb.InspectImage(ctx, pkg); iErr == nil && insp.Kind == "vbmeta" {
					vbSource = pkg
				}
			}
		}
		if vbSource == "" {
			return "", nil, apperr.New(apperr.CodeFileNotFound, "sign_avb 未找到源 vbmeta.img（请在 params.source 指定或先通过 unpack_package 提取）。", "")
		}

		partName := inferPartitionNameFromPath(vbSource)
		if partName == "" {
			partName = "vbmeta"
		}
		outImg, aErr := reserveUniqueFilePath(outDir, partName, ".img")
		if aErr != nil {
			return "", nil, apperr.Wrap(apperr.CodeStateSaveFailed, "无法原子分配 vbmeta 签名输出路径。", outDir, aErr)
		}
		stageImg, stErr := makeUnclaimedStagePath(outDir, ".avb-stage-*.img")
		if stErr != nil {
			_ = os.Remove(outImg)
			return "", nil, stErr
		}

		var (
			signRes avb.SignResult
			signErr error
		)
		targetPart := strings.TrimSpace(sctx.ResolvedParams["partition"])
		if hasFlags {
			signRes, signErr = avb.SignStandaloneWithFlags(ctx, vbSource, keyPath, keySHA, flagsVal, stageImg, nil)
		} else if targetPart != "" {
			var replImg string
			if slot, ok := sctx.State.PartitionSlots[targetPart]; ok && strings.TrimSpace(slot.RepackedImage) != "" {
				replImg = slot.RepackedImage
			} else if p := strings.TrimSpace(sctx.ResolvedParams["replacement"]); p != "" {
				replImg = p
			}
			if replImg == "" {
				_ = os.Remove(stageImg)
				_ = os.Remove(outImg)
				return "", nil, apperr.New(apperr.CodeFileNotFound, fmt.Sprintf("sign_avb 未找到分区 %s 的替换镜像以更新 vbmeta 摘要。", targetPart), targetPart)
			}
			signRes, signErr = avb.SignWithPartitionHash(ctx, vbSource, targetPart, replImg, keyPath, keySHA, stageImg, nil)
		} else {
			signRes, signErr = avb.SignStandalone(ctx, vbSource, keyPath, keySHA, stageImg, nil)
		}
		if signErr != nil {
			_ = os.Remove(stageImg)
			_ = os.Remove(outImg)
			return "", nil, signErr
		}
		if mvErr := os.Rename(stageImg, outImg); mvErr != nil {
			_ = os.Remove(stageImg)
			_ = os.Remove(outImg)
			return "", nil, mvErr
		}

		if sctx.State.PackageImages == nil {
			sctx.State.PackageImages = make(map[string]string)
		}
		if sctx.State.PartitionSlots == nil {
			sctx.State.PartitionSlots = make(map[string]scheme.PartitionSlot)
		}
		sctx.State.PackageImages[partName] = outImg
		sctx.State.PartitionSlots[partName] = scheme.PartitionSlot{
			Partition:     partName,
			SourceImage:   vbSource,
			RepackedImage: outImg,
		}
		sctx.State.LastPartition = partName
		sctx.State.LastRepackedImage = outImg

		return fmt.Sprintf("已完成 vbmeta 离线签名（mode=%s · flags=%d · 公钥 %s…）",
			mode, signRes.After.Flags, keySHA[:12]), []string{outImg}, nil

	default:
		return "", nil, apperr.New(apperr.CodeUnsupportedFormat, fmt.Sprintf("sign_avb 不支持的签名模式 %q（仅支持 footer / vbmeta / flags）。", mode), mode)
	}
}

func inferPartitionNameFromPath(p string) string {
	base := strings.TrimSuffix(filepath.Base(p), filepath.Ext(p))
	base = strings.TrimSpace(base)
	if base == "" {
		return "partition"
	}
	return base
}

func toStringMap(raw any, vars map[string]string) (map[string]string, error) {
	out := make(map[string]string)
	switch typed := raw.(type) {
	case map[string]any:
		for k, v := range typed {
			out[strings.TrimSpace(k)] = scheme.SubstituteString(fmt.Sprint(v), vars)
		}
	case map[any]any:
		for k, v := range typed {
			out[strings.TrimSpace(fmt.Sprint(k))] = scheme.SubstituteString(fmt.Sprint(v), vars)
		}
	case map[string]string:
		for k, v := range typed {
			out[strings.TrimSpace(k)] = scheme.SubstituteString(v, vars)
		}
	default:
		return nil, apperr.New(apperr.CodeConfigParseFailed, "edit_prop.set 必须是键值映射格式。", fmt.Sprintf("%T", raw))
	}
	return out, nil
}

func toStringSlice(raw any, vars map[string]string) []string {
	if raw == nil {
		return nil
	}
	var out []string
	switch typed := raw.(type) {
	case []any:
		for _, v := range typed {
			out = append(out, scheme.SubstituteString(fmt.Sprint(v), vars))
		}
	case []string:
		for _, v := range typed {
			out = append(out, scheme.SubstituteString(v, vars))
		}
	case string:
		if s := strings.TrimSpace(typed); s != "" {
			out = append(out, scheme.SubstituteString(s, vars))
		}
	}
	return out
}

func copyFileWithSHA256(ctx context.Context, src, dst string) (string, int64, error) {
	if err := ctx.Err(); err != nil {
		return "", 0, err
	}
	in, err := os.Open(src)
	if err != nil {
		return "", 0, err
	}
	defer in.Close()
	out, err := os.Create(dst)
	if err != nil {
		return "", 0, err
	}
	return streamCopyWithSHA256(ctx, in, out, dst)
}

func copyFileToUniqueWithSHA256(ctx context.Context, src, dir, stem, ext string) (string, string, int64, error) {
	if err := ctx.Err(); err != nil {
		return "", "", 0, err
	}
	in, err := os.Open(src)
	if err != nil {
		return "", "", 0, err
	}
	defer in.Close()
	out, dst, err := createUniqueFile(dir, stem, ext)
	if err != nil {
		return "", "", 0, err
	}
	sha, n, err := streamCopyWithSHA256(ctx, in, out, dst)
	if err != nil {
		return "", "", 0, err
	}
	return dst, sha, n, nil
}

func streamCopyWithSHA256(ctx context.Context, in io.Reader, out *os.File, dst string) (string, int64, error) {
	h := sha256.New()
	buf := make([]byte, 256<<10)
	var total int64
	var cErr error
	for {
		if err := ctx.Err(); err != nil {
			cErr = err
			break
		}
		nr, rErr := in.Read(buf)
		if nr > 0 {
			nw, wErr := out.Write(buf[:nr])
			total += int64(nw)
			_, _ = h.Write(buf[:nw])
			if wErr != nil {
				cErr = wErr
				break
			}
			if nw != nr {
				cErr = io.ErrShortWrite
				break
			}
		}
		if rErr != nil {
			if rErr != io.EOF {
				cErr = rErr
			}
			break
		}
	}
	closeErr := out.Close()
	if cErr != nil || closeErr != nil {
		_ = os.Remove(dst)
		if cErr != nil {
			return "", 0, cErr
		}
		return "", 0, closeErr
	}
	return hex.EncodeToString(h.Sum(nil)), total, nil
}

func createUniqueFile(dir, stem, ext string) (*os.File, string, error) {
	candidate := filepath.Join(dir, stem+ext)
	if f, err := os.OpenFile(candidate, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o644); err == nil {
		return f, candidate, nil
	} else if !errors.Is(err, os.ErrExist) {
		return nil, "", err
	}
	for n := 2; n < 10000; n++ {
		next := filepath.Join(dir, fmt.Sprintf("%s_%d%s", stem, n, ext))
		if f, err := os.OpenFile(next, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o644); err == nil {
			return f, next, nil
		} else if !errors.Is(err, os.ErrExist) {
			return nil, "", err
		}
	}
	fallback := filepath.Join(dir, fmt.Sprintf("%s_%d%s", stem, time.Now().UnixNano(), ext))
	f, err := os.OpenFile(fallback, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o644)
	if err != nil {
		return nil, "", err
	}
	return f, fallback, nil
}

func allocateUniqueDir(dir, stem string) (string, error) {
	candidate := filepath.Join(dir, stem)
	if err := os.Mkdir(candidate, 0o755); err == nil {
		return candidate, nil
	} else if !errors.Is(err, os.ErrExist) {
		return "", err
	}
	for n := 2; n < 10000; n++ {
		next := filepath.Join(dir, fmt.Sprintf("%s_%d", stem, n))
		if err := os.Mkdir(next, 0o755); err == nil {
			return next, nil
		} else if !errors.Is(err, os.ErrExist) {
			return "", err
		}
	}
	fallback := filepath.Join(dir, fmt.Sprintf("%s_%d", stem, time.Now().UnixNano()))
	if err := os.Mkdir(fallback, 0o755); err != nil {
		return "", err
	}
	return fallback, nil
}

func initialSchemeCheckpointSteps(pipeline []scheme.PipelineStep, partitions []string) []checkpoint.StepRecord {
	// If the pipeline uses for_each_partition without an explicit partition list, leaf step indices
	// depend on the partitions discovered dynamically by unpack_package; UpsertStep populates them cleanly.
	for _, st := range pipeline {
		if st.Step == "for_each_partition" && len(partitions) == 0 {
			return []checkpoint.StepRecord{}
		}
		if st.When != nil {
			return []checkpoint.StepRecord{}
		}
	}
	var out []checkpoint.StepRecord
	leafSeq := 0
	var walk func(steps []scheme.PipelineStep, part string)
	walk = func(steps []scheme.PipelineStep, part string) {
		for _, st := range steps {
			if st.Step == "for_each_partition" {
				for _, p := range partitions {
					if t := strings.TrimSpace(p); t != "" {
						walk(st.Steps, t)
					}
				}
				continue
			}
			leafSeq++
			key := fmt.Sprintf("step-%02d-%s", leafSeq, st.Step)
			label := st.Step
			if part != "" {
				key += ":" + part
				label = fmt.Sprintf("%s (%s)", st.Step, part)
			}
			out = append(out, checkpoint.StepRecord{
				Key:    key,
				Label:  label,
				Status: checkpoint.StepPending,
			})
		}
	}
	walk(pipeline, "")
	return out
}

func resolveVerifiedSchemeSteps(steps []checkpoint.StepRecord, hasState bool) map[string]checkpoint.StepRecord {
	verifiedCompleted := make(map[string]checkpoint.StepRecord)

	// Identify the final completed step that wrote each OutputPath so earlier edits to the same file
	// (e.g. two edit_prop steps modifying build.prop) validate against the final owner's disk hash
	// instead of falsely failing against an overwritten intermediate hash.
	lastOwnerByPath := make(map[string]int)
	for i := range steps {
		st := &steps[i]
		if st.Status == checkpoint.StepCompleted && strings.TrimSpace(st.OutputPath) != "" {
			lastOwnerByPath[pathIdentity(st.OutputPath)] = i
		}
	}

	ownerIntactCache := make(map[int]bool)
	checkOwnerIntact := func(idx int) bool {
		if ok, cached := ownerIntactCache[idx]; cached {
			return ok
		}
		st := &steps[idx]
		ok := schemeArtifactIntact(st.OutputPath, st.BytesWritten, st.SHA256)
		ownerIntactCache[idx] = ok
		return ok
	}

	demote := func(st *checkpoint.StepRecord) {
		st.Status = checkpoint.StepPending
		st.OutputPath = ""
		st.SHA256 = ""
		st.BytesWritten = 0
		st.ErrorMessage = ""
	}

	earlierInvalidated := false
	for i := range steps {
		st := &steps[i]
		if st.Status == checkpoint.StepSkipped {
			continue
		}
		if st.Status != checkpoint.StepCompleted {
			earlierInvalidated = true
			continue
		}
		if earlierInvalidated {
			demote(st)
			continue
		}
		if !hasState && stepProducesPipelineState(st.Key) {
			demote(st)
			earlierInvalidated = true
			continue
		}
		if strings.TrimSpace(st.OutputPath) != "" {
			ownerIdx := lastOwnerByPath[pathIdentity(st.OutputPath)]
			if !checkOwnerIntact(ownerIdx) {
				demote(st)
				earlierInvalidated = true
				continue
			}
		}
		verifiedCompleted[st.Key] = *st
	}
	return verifiedCompleted
}

func stepProducesPipelineState(stepKey string) bool {
	return strings.Contains(stepKey, "-unpack_package") ||
		strings.Contains(stepKey, "-unpack_image") ||
		strings.Contains(stepKey, "-repack_image") ||
		strings.Contains(stepKey, "-repack_super") ||
		strings.Contains(stepKey, "-sign_avb") ||
		strings.Contains(stepKey, "-repack_package") ||
		strings.Contains(stepKey, "-inject_root")
}

func dirInventoryDigest(dir string) (int64, string, bool) {
	cleanDir := filepath.Clean(dir)
	type fileRec struct {
		rel  string
		size int64
		hash string
	}
	var recs []fileRec
	var totalBytes int64
	err := filepath.WalkDir(cleanDir, func(p string, d fs.DirEntry, wErr error) error {
		if wErr != nil {
			return wErr
		}
		if d.IsDir() {
			return nil
		}
		rel, rErr := filepath.Rel(cleanDir, p)
		if rErr != nil {
			return rErr
		}
		rel = filepath.ToSlash(rel)
		if d.Type()&os.ModeSymlink != 0 {
			target, _ := os.Readlink(p)
			recs = append(recs, fileRec{rel: rel, size: -1, hash: "sym:" + target})
			return nil
		}
		info, iErr := d.Info()
		if iErr != nil {
			return iErr
		}
		sz := info.Size()
		totalBytes += sz
		var edgeHash string
		if f, oErr := os.Open(p); oErr == nil {
			h := sha256.New()
			if sz <= 64<<10 {
				_, _ = io.Copy(h, io.LimitReader(f, 64<<10))
			} else {
				var buf [4096]byte
				if n, _ := f.ReadAt(buf[:], 0); n > 0 {
					_, _ = h.Write(buf[:n])
				}
				if n, _ := f.ReadAt(buf[:], sz-int64(len(buf))); n > 0 {
					_, _ = h.Write(buf[:n])
				}
			}
			_ = f.Close()
			edgeHash = hex.EncodeToString(h.Sum(nil)[:8])
		}
		recs = append(recs, fileRec{rel: rel, size: sz, hash: edgeHash})
		return nil
	})
	if err != nil || len(recs) == 0 {
		return 0, "", false
	}
	slices.SortFunc(recs, func(a, b fileRec) int {
		return strings.Compare(a.rel, b.rel)
	})
	h := sha256.New()
	fmt.Fprintf(h, "count=%d\n", len(recs))
	for _, r := range recs {
		fmt.Fprintf(h, "%s|%d|%s\n", r.rel, r.size, r.hash)
	}
	return totalBytes, hex.EncodeToString(h.Sum(nil)), true
}

func schemeArtifactIntact(path string, expectedSize int64, expectedSHA string) bool {
	fi, err := os.Stat(filepath.Clean(path))
	if err != nil {
		return false
	}
	if fi.IsDir() {
		// Directory artifacts must have a verified completion inventory digest recorded on completion;
		// merely checking non-empty would falsely skip truncated/partial worktrees.
		if !strings.HasPrefix(expectedSHA, "dir:") {
			return false
		}
		actualBytes, actualHash, ok := dirInventoryDigest(path)
		if !ok {
			return false
		}
		if expectedSize > 0 && actualBytes != expectedSize {
			return false
		}
		return strings.EqualFold("dir:"+actualHash, expectedSHA)
	}
	if expectedSize > 0 && fi.Size() != expectedSize {
		return false
	}
	if expectedSHA != "" {
		sum, ok := fileSHA256(path)
		if !ok || !strings.EqualFold(sum, expectedSHA) {
			return false
		}
	}
	return true
}

func fileSHA256(path string) (string, bool) {
	f, err := os.Open(filepath.Clean(path))
	if err != nil {
		return "", false
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return "", false
	}
	return hex.EncodeToString(h.Sum(nil)), true
}

func collectUniquePartitionSlots(state *scheme.PipelineState, repackedOnly bool) []scheme.PartitionSlot {
	if state == nil || len(state.PartitionSlots) == 0 {
		return nil
	}
	keys := make([]string, 0, len(state.PartitionSlots))
	for k := range state.PartitionSlots {
		keys = append(keys, k)
	}
	slices.Sort(keys)

	seen := make(map[string]bool, len(keys))
	out := make([]scheme.PartitionSlot, 0, len(keys))
	for _, k := range keys {
		slot := state.PartitionSlots[k]
		if repackedOnly {
			if strings.TrimSpace(slot.RepackedImage) == "" {
				continue
			}
			id := pathIdentity(slot.RepackedImage)
			if seen[id] {
				continue
			}
			seen[id] = true
			out = append(out, slot)
			continue
		}
		if strings.TrimSpace(slot.WorkTree) == "" {
			continue
		}
		id := pathIdentity(slot.WorkTree)
		if seen[id] {
			continue
		}
		seen[id] = true
		out = append(out, slot)
	}
	return out
}

type slotMemberMapping struct {
	Slot   scheme.PartitionSlot
	Member string
}

func resolveFastbootMembersFromSlots(preview fastboot.Preview, state *scheme.PipelineState, slots []scheme.PartitionSlot) ([]slotMemberMapping, error) {
	imgByMember := make(map[string]fastboot.Image, len(preview.Images))
	imgByPart := make(map[string]fastboot.Image, len(preview.Images))
	for _, img := range preview.Images {
		imgByMember[img.Member] = img
		imgByPart[strings.ToLower(inferPartitionNameFromPath(img.Name))] = img
	}
	seenMember := make(map[string]bool, len(slots))
	out := make([]slotMemberMapping, 0, len(slots))
	for _, slot := range slots {
		if strings.TrimSpace(slot.RepackedImage) == "" {
			continue
		}
		member := ""
		if state != nil && state.PackageMembers != nil {
			if m, ok := state.PackageMembers[slot.Partition]; ok {
				if _, exists := imgByMember[m]; exists {
					member = m
				}
			}
		}
		if member == "" {
			if img, ok := imgByPart[strings.ToLower(slot.Partition)]; ok {
				member = img.Member
			}
		}
		if member == "" && slot.SourceImage != "" {
			base := strings.ToLower(inferPartitionNameFromPath(slot.SourceImage))
			if img, ok := imgByPart[base]; ok {
				member = img.Member
			}
		}
		if member == "" {
			return nil, apperr.New(apperr.CodeInvalidPath, fmt.Sprintf("原线刷包中未找到与回打包分区 %q 对应的归档成员。", slot.Partition), slot.Partition)
		}
		if seenMember[member] {
			continue
		}
		seenMember[member] = true
		out = append(out, slotMemberMapping{
			Slot:   slot,
			Member: member,
		})
	}
	if len(out) == 0 {
		return nil, apperr.New(apperr.CodeInvalidPath, "没有可写入线刷包的替换分区镜像。", "")
	}
	return out, nil
}

func buildFastbootReplacementsFromSlots(preview fastboot.Preview, state *scheme.PipelineState, slots []scheme.PartitionSlot) ([]fastboot.Replacement, error) {
	mappings, err := resolveFastbootMembersFromSlots(preview, state, slots)
	if err != nil {
		return nil, err
	}
	repls := make([]fastboot.Replacement, 0, len(mappings))
	for _, m := range mappings {
		repls = append(repls, fastboot.Replacement{
			Member: m.Member,
			Source: m.Slot.RepackedImage,
		})
	}
	return repls, nil
}

func resolveScriptPackageMemberPath(pkgPath string, state *scheme.PipelineState, slot scheme.PartitionSlot) string {
	// Level 1: exact recorded PackageMembers relative path inside script package.
	if state != nil && state.PackageMembers != nil {
		if member := strings.TrimSpace(state.PackageMembers[slot.Partition]); member != "" {
			rel := filepath.FromSlash(strings.TrimLeft(member, "/"))
			if filepath.IsLocal(rel) {
				cand := filepath.Join(pkgPath, rel)
				if fi, err := os.Stat(cand); err == nil && !fi.IsDir() {
					return cand
				}
			}
		}
	}
	// Level 2: direct images/<partition>.img
	direct := filepath.Join(pkgPath, "images", slot.Partition+".img")
	if fi, err := os.Stat(direct); err == nil && !fi.IsDir() {
		return direct
	}
	// Level 3: fallback walk matching <partition>.img or <sourceImage base>.img inside script package.
	wantNames := map[string]bool{
		strings.ToLower(slot.Partition + ".img"): true,
	}
	if slot.SourceImage != "" {
		wantNames[strings.ToLower(inferPartitionNameFromPath(slot.SourceImage)+".img")] = true
	}
	var found string
	_ = filepath.WalkDir(pkgPath, func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() || found != "" {
			return nil
		}
		if wantNames[strings.ToLower(d.Name())] {
			found = p
		}
		return nil
	})
	return found
}

// reserveUniqueFilePath atomically claims a unique file path using O_CREATE|O_EXCL so concurrent
// repack/sign/export tasks can never race and overwrite each other's output.
func reserveUniqueFilePath(dir, stem, ext string) (string, error) {
	f, path, err := createUniqueFile(dir, stem, ext)
	if err != nil {
		return "", err
	}
	if err := f.Close(); err != nil {
		_ = os.Remove(path)
		return "", err
	}
	return path, nil
}

func makeUnclaimedStagePath(dir, pattern string) (string, error) {
	f, err := os.CreateTemp(dir, pattern)
	if err != nil {
		return "", err
	}
	p := f.Name()
	_ = f.Close()
	_ = os.Remove(p)
	return p, nil
}

func moveDirEntriesInto(srcDir, dstDir string) error {
	entries, err := os.ReadDir(srcDir)
	if err != nil {
		return err
	}
	for _, ent := range entries {
		if err := os.Rename(filepath.Join(srcDir, ent.Name()), filepath.Join(dstDir, ent.Name())); err != nil {
			return err
		}
	}
	return nil
}

func copyDirRecursive(ctx context.Context, srcDir, dstDir string) (int, error) {
	if err := ctx.Err(); err != nil {
		return 0, err
	}
	if err := os.MkdirAll(dstDir, 0755); err != nil {
		return 0, err
	}
	count := 0
	err := filepath.WalkDir(srcDir, func(path string, d fs.DirEntry, wErr error) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		if wErr != nil {
			return wErr
		}
		rel, err := filepath.Rel(srcDir, path)
		if err != nil {
			return err
		}
		if rel == "." {
			return nil
		}
		target := filepath.Join(dstDir, rel)
		if d.IsDir() {
			return os.MkdirAll(target, 0755)
		}
		if d.Type()&os.ModeSymlink != 0 {
			linkTarget, lErr := os.Readlink(path)
			if lErr != nil {
				return lErr
			}
			return os.Symlink(linkTarget, target)
		}
		if _, _, err := copyFileWithSHA256(ctx, path, target); err != nil {
			return err
		}
		count++
		return nil
	})
	if err != nil {
		_ = os.RemoveAll(dstDir)
		return 0, err
	}
	return count, nil
}

func emptyOrList(items []string) string {
	if len(items) == 0 {
		return "无"
	}
	return strings.Join(items, "/")
}
