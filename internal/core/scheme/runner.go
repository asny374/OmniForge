package scheme

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"time"

	"omniforge/internal/core/apperr"
)

const (
	StepStatusSucceeded        = "succeeded"
	StepStatusSkippedCondition = "skipped_condition"
	StepStatusSkippedFilter    = "skipped_filter"
	StepStatusFailed           = "failed"
)

// RunInput provides concrete runtime variables for executing a scheme pipeline.
type RunInput struct {
	SchemeID    string   `json:"schemeId,omitempty"`
	PackagePath string   `json:"packagePath"`
	Model       string   `json:"model,omitempty"`
	Version     string   `json:"version,omitempty"`
	Partitions  []string `json:"partitions,omitempty"`
	OutputDir   string   `json:"outputDir"`
}

// PartitionSlot tracks unpacked/repacked paths for one partition inside a pipeline run.
type PartitionSlot struct {
	Partition     string `json:"partition"`
	SourceImage   string `json:"sourceImage,omitempty"`
	WorkTree      string `json:"workTree,omitempty"`
	ContextDir    string `json:"contextDir,omitempty"`
	StateDir      string `json:"stateDir,omitempty"`
	Filesystem    string `json:"filesystem,omitempty"`
	RepackedImage string `json:"repackedImage,omitempty"`
}

// PipelineState holds mutable cross-step state during one scheme pipeline execution.
// Fully JSON-serializable so interrupted scheme pipelines can resume without re-running completed steps.
type PipelineState struct {
	PackageFormat         string                   `json:"packageFormat,omitempty"`
	PackageImages         map[string]string        `json:"packageImages"`
	PackageMembers        map[string]string        `json:"packageMembers,omitempty"`
	UnpackablePartitions  []string                 `json:"unpackablePartitions,omitempty"`
	PartitionSlots        map[string]PartitionSlot `json:"partitionSlots"`
	LastPartition         string                   `json:"lastPartition,omitempty"`
	LastRepackedImage     string                   `json:"lastRepackedImage,omitempty"`
	RepackedPackagePath   string                   `json:"repackedPackagePath,omitempty"`
	RepackedPackageFormat string                   `json:"repackedPackageFormat,omitempty"`
	ExportedArtifacts     []string                 `json:"exportedArtifacts"`
}

// StepContext passes resolved variables, raw YAML params, and shared pipeline state to a StepHandler.
type StepContext struct {
	StepIndex          int
	StepKey            string
	Partition          string
	LoopPartitionCount int
	Vars               map[string]string
	RawParams          map[string]any
	ResolvedParams     map[string]string
	State              *PipelineState
}

// ResumedStep describes a previously completed step verified intact on disk during checkpoint resume.
type ResumedStep struct {
	Summary   string
	Artifacts []string
}

// ExecuteOptions customizes scheme pipeline execution with optional checkpoint resume hooks.
type ExecuteOptions struct {
	InitialState   *PipelineState
	OnProgress     func(pct float64, msg string)
	ShouldSkipStep func(stepKey string, step PipelineStep, partition string) (ResumedStep, bool)
	OnStepFinished func(stepKey string, step PipelineStep, partition string, state *PipelineState, summary string, artifacts []string, elapsedMs int64, err error)
}

// StepExecution records the actual runtime outcome of one step in a scheme pipeline run.
type StepExecution struct {
	Index          int               `json:"index"`
	Step           string            `json:"step"`
	Partition      string            `json:"partition,omitempty"`
	Status         string            `json:"status"` // succeeded | skipped_condition | skipped_filter | failed
	ResolvedParams map[string]string `json:"resolvedParams,omitempty"`
	Summary        string            `json:"summary"`
	Artifacts      []string          `json:"artifacts,omitempty"`
	ElapsedMs      int64             `json:"elapsedMs"`
	ErrorCode      string            `json:"errorCode,omitempty"`
	ErrorMessage   string            `json:"errorMessage,omitempty"`
}

// RunReport summarizes a completed or halted scheme pipeline execution.
type RunReport struct {
	SchemeID       string          `json:"schemeId,omitempty"`
	SchemeName     string          `json:"schemeName"`
	PackagePath    string          `json:"packagePath"`
	OutputDir      string          `json:"outputDir"`
	Model          string          `json:"model,omitempty"`
	Version        string          `json:"version,omitempty"`
	StartedAt      string          `json:"startedAt"`
	CompletedAt    string          `json:"completedAt"`
	Passed         bool            `json:"passed"`
	TotalSteps     int             `json:"totalSteps"`
	SucceededCount int             `json:"succeededCount"`
	SkippedCount   int             `json:"skippedCount"`
	FailedCount    int             `json:"failedCount"`
	Artifacts      []string        `json:"artifacts"`
	Steps          []StepExecution `json:"steps"`
}

// StepHandler executes one non-control-flow step primitive against real core engines.
type StepHandler func(ctx context.Context, step PipelineStep, sctx *StepContext) (summary string, artifacts []string, err error)

// SubstituteString replaces the 5 fixed scheme placeholders (${package_path}, ${model},
// ${version}, ${partition}, ${output_dir}) inside raw in a single deterministic pass.
func SubstituteString(raw string, vars map[string]string) string {
	replacer := buildVarReplacer(vars)
	if replacer == nil {
		return raw
	}
	return replacer.Replace(raw)
}

// Execute runs a validated scheme Document's pipeline sequentially with real conditional
// branching (`when`), partition loops (`for_each_partition` + `filter`), and variable
// substitution, delegating concrete step operations to handler.
func Execute(
	ctx context.Context,
	doc Document,
	input RunInput,
	handler StepHandler,
	onProgress func(pct float64, msg string),
) (RunReport, error) {
	return ExecuteWithOptions(ctx, doc, input, handler, ExecuteOptions{
		OnProgress: onProgress,
	})
}

// ExecuteWithOptions runs a validated scheme pipeline with optional hydrated state and step-level
// checkpoint resume hooks so completed steps are genuinely skipped instead of re-executed.
func ExecuteWithOptions(
	ctx context.Context,
	doc Document,
	input RunInput,
	handler StepHandler,
	opts ExecuteOptions,
) (RunReport, error) {
	if err := Validate(&doc); err != nil {
		return RunReport{}, err
	}
	if handler == nil {
		return RunReport{}, apperr.New(apperr.CodeInternalError, "方案管线执行器缺少步骤处理回调。", "")
	}
	if strings.TrimSpace(input.OutputDir) == "" {
		return RunReport{}, apperr.New(apperr.CodeInvalidPath, "方案管线输出目录不能为空。", "")
	}

	report := RunReport{
		SchemeID:    input.SchemeID,
		SchemeName:  doc.Meta.Name,
		PackagePath: input.PackagePath,
		OutputDir:   input.OutputDir,
		Model:       input.Model,
		Version:     input.Version,
		StartedAt:   time.Now().Format(time.RFC3339),
		Artifacts:   make([]string, 0),
		Steps:       make([]StepExecution, 0),
	}

	state := &PipelineState{
		PackageImages:     make(map[string]string),
		PackageMembers:    make(map[string]string),
		PartitionSlots:    make(map[string]PartitionSlot),
		ExportedArtifacts: make([]string, 0),
	}
	if opts.InitialState != nil {
		*state = *opts.InitialState
		if state.PackageImages == nil {
			state.PackageImages = make(map[string]string)
		}
		if state.PackageMembers == nil {
			state.PackageMembers = make(map[string]string)
		}
		if state.PartitionSlots == nil {
			state.PartitionSlots = make(map[string]PartitionSlot)
		}
		if state.ExportedArtifacts == nil {
			state.ExportedArtifacts = make([]string, 0)
		}
	}

	baseVars := map[string]string{
		"package_path": input.PackagePath,
		"model":        input.Model,
		"version":      input.Version,
		"partition":    "",
		"output_dir":   input.OutputDir,
	}

	totalPlanned := countPipelineLeafSteps(doc.Pipeline, max(len(input.Partitions), 1))
	if totalPlanned < 1 {
		totalPlanned = 1
	}
	doneSteps := 0
	leafSeq := 0
	artifactSeen := make(map[string]bool)

	var execErr error
	var walk func(steps []PipelineStep, partition string, loopCount int) bool
	walk = func(steps []PipelineStep, partition string, loopCount int) bool {
		for _, step := range steps {
			select {
			case <-ctx.Done():
				execErr = apperr.Wrap(apperr.CodeTaskCancelled, "方案管线执行已取消。", step.Step, ctx.Err())
				return false
			default:
			}

			curVars := map[string]string{
				"package_path": baseVars["package_path"],
				"model":        baseVars["model"],
				"version":      baseVars["version"],
				"partition":    partition,
				"output_dir":   baseVars["output_dir"],
			}

			if step.When != nil && !evalCondition(*step.When, curVars) {
				report.Steps = append(report.Steps, StepExecution{
					Index:     len(report.Steps) + 1,
					Step:      step.Step,
					Partition: partition,
					Status:    StepStatusSkippedCondition,
					Summary:   "条件分支未命中，跳过该步骤",
				})
				report.SkippedCount++
				continue
			}

			if step.Step == "for_each_partition" {
				parts := resolveLoopPartitions(input.Partitions, state)
				if len(parts) == 0 {
					report.Steps = append(report.Steps, StepExecution{
						Index:     len(report.Steps) + 1,
						Step:      step.Step,
						Status:    StepStatusSkippedFilter,
						Summary:   "当前没有可遍历的目标分区，跳过循环",
					})
					report.SkippedCount++
					continue
				}
				matchedParts := make([]string, 0, len(parts))
				for _, part := range parts {
					if len(step.Filter) > 0 && !matchesPartitionFilter(step.Filter, part) {
						continue
					}
					matchedParts = append(matchedParts, part)
				}
				for _, part := range parts {
					if len(step.Filter) > 0 && !matchesPartitionFilter(step.Filter, part) {
						report.Steps = append(report.Steps, StepExecution{
							Index:     len(report.Steps) + 1,
							Step:      step.Step,
							Partition: part,
							Status:    StepStatusSkippedFilter,
							Summary:   fmt.Sprintf("分区 %s 不在 filter 范围内，跳过", part),
						})
						report.SkippedCount++
						continue
					}
					if !walk(step.Steps, part, len(matchedParts)) {
						return false
					}
				}
				continue
			}

			resolved := resolveParams(step.Params, curVars)
			leafSeq++
			stepKey := fmt.Sprintf("step-%02d-%s", leafSeq, step.Step)
			if partition != "" {
				stepKey += ":" + partition
			}
			stepIdx := len(report.Steps) + 1

			if opts.ShouldSkipStep != nil {
				if resumed, skip := opts.ShouldSkipStep(stepKey, step, partition); skip {
					for _, art := range resumed.Artifacts {
						if art != "" && !artifactSeen[art] {
							artifactSeen[art] = true
							report.Artifacts = append(report.Artifacts, art)
						}
					}
					sum := resumed.Summary
					if sum == "" {
						sum = fmt.Sprintf("断点续做：步骤 %s 已完成并跳过", step.Step)
					}
					report.Steps = append(report.Steps, StepExecution{
						Index:          stepIdx,
						Step:           step.Step,
						Partition:      partition,
						Status:         StepStatusSucceeded,
						ResolvedParams: resolved,
						Summary:        sum,
						Artifacts:      resumed.Artifacts,
						ElapsedMs:      0,
					})
					report.SucceededCount++
					doneSteps++
					continue
				}
			}

			if opts.OnProgress != nil {
				pct := 5 + float64(doneSteps*90)/float64(totalPlanned)
				if pct > 95 {
					pct = 95
				}
				label := step.Step
				if partition != "" {
					label = fmt.Sprintf("%s (%s)", step.Step, partition)
				}
				opts.OnProgress(pct, "正在执行方案步骤："+label)
			}

			start := time.Now()
			sctx := &StepContext{
				StepIndex:          stepIdx,
				StepKey:            stepKey,
				Partition:          partition,
				LoopPartitionCount: loopCount,
				Vars:               curVars,
				RawParams:          step.Params,
				ResolvedParams:     resolved,
				State:              state,
			}
			summary, artifacts, err := handler(ctx, step, sctx)
			elapsed := time.Since(start).Milliseconds()
			doneSteps++

			if opts.OnStepFinished != nil {
				opts.OnStepFinished(stepKey, step, partition, state, summary, artifacts, elapsed, err)
			}

			if err != nil {
				pub := apperr.ToPublic(err)
				report.Steps = append(report.Steps, StepExecution{
					Index:          stepIdx,
					Step:           step.Step,
					Partition:      partition,
					Status:         StepStatusFailed,
					ResolvedParams: resolved,
					Summary:        summary,
					ElapsedMs:      elapsed,
					ErrorCode:      pub.Code,
					ErrorMessage:   pub.UserMessage,
				})
				report.FailedCount++
				execErr = err
				return false
			}

			for _, art := range artifacts {
				if art != "" && !artifactSeen[art] {
					artifactSeen[art] = true
					report.Artifacts = append(report.Artifacts, art)
				}
			}
			if summary == "" {
				summary = fmt.Sprintf("步骤 %s 执行完成", step.Step)
			}
			report.Steps = append(report.Steps, StepExecution{
				Index:          stepIdx,
				Step:           step.Step,
				Partition:      partition,
				Status:         StepStatusSucceeded,
				ResolvedParams: resolved,
				Summary:        summary,
				Artifacts:      artifacts,
				ElapsedMs:      elapsed,
			})
			report.SucceededCount++
		}
		return true
	}

	walk(doc.Pipeline, "", 0)
	report.TotalSteps = len(report.Steps)
	report.CompletedAt = time.Now().Format(time.RFC3339)
	report.Passed = execErr == nil && report.FailedCount == 0

	if report.Passed && opts.OnProgress != nil {
		opts.OnProgress(100, fmt.Sprintf("方案管线执行完成：成功 %d 步，跳过 %d 步", report.SucceededCount, report.SkippedCount))
	}
	return report, execErr
}

// RenderRunMarkdown formats a scheme pipeline RunReport into human-readable Markdown.
func RenderRunMarkdown(report RunReport) string {
	var b strings.Builder
	b.WriteString("# OmniForge 方案管线执行报告\n\n")
	fmt.Fprintf(&b, "- **方案名称**：%s (`%s`)\n", report.SchemeName, report.SchemeID)
	fmt.Fprintf(&b, "- **输入路径**：`%s`\n", report.PackagePath)
	fmt.Fprintf(&b, "- **输出目录**：`%s`\n", report.OutputDir)
	fmt.Fprintf(&b, "- **机型 / 版本**：%s / %s\n", emptyFallback(report.Model), emptyFallback(report.Version))
	fmt.Fprintf(&b, "- **执行状态**：%s（成功 %d · 跳过 %d · 失败 %d）\n\n",
		map[bool]string{true: "通过", false: "失败"}[report.Passed],
		report.SucceededCount, report.SkippedCount, report.FailedCount)
	b.WriteString("| # | 步骤 | 分区 | 状态 | 耗时(ms) | 摘要 |\n")
	b.WriteString("| --- | --- | --- | --- | --- | --- |\n")
	for _, s := range report.Steps {
		summary := s.Summary
		if s.ErrorMessage != "" {
			summary = fmt.Sprintf("[%s] %s", s.ErrorCode, s.ErrorMessage)
		}
		fmt.Fprintf(&b, "| %d | `%s` | %s | %s | %d | %s |\n",
			s.Index, s.Step, emptyFallback(s.Partition), s.Status, s.ElapsedMs, strings.ReplaceAll(summary, "|", "\\|"))
	}
	if len(report.Artifacts) > 0 {
		b.WriteString("\n## 产物路径\n\n")
		for _, a := range report.Artifacts {
			fmt.Fprintf(&b, "- `%s`\n", a)
		}
	}
	return b.String()
}

func resolveLoopPartitions(explicit []string, state *PipelineState) []string {
	if len(explicit) > 0 {
		out := make([]string, 0, len(explicit))
		for _, p := range explicit {
			if t := strings.TrimSpace(p); t != "" {
				out = append(out, t)
			}
		}
		if len(out) > 0 {
			return out
		}
	}
	if len(state.UnpackablePartitions) > 0 {
		out := slices.Clone(state.UnpackablePartitions)
		slices.Sort(out)
		return out
	}
	seen := make(map[string]bool)
	out := make([]string, 0)
	for k := range state.PackageImages {
		if !seen[k] {
			seen[k] = true
			out = append(out, k)
		}
	}
	for k := range state.PartitionSlots {
		if !seen[k] {
			seen[k] = true
			out = append(out, k)
		}
	}
	slices.Sort(out)
	return out
}

func countPipelineLeafSteps(steps []PipelineStep, partFactor int) int {
	total := 0
	for _, s := range steps {
		if s.Step == "for_each_partition" {
			total += countPipelineLeafSteps(s.Steps, 1) * partFactor
		} else {
			total++
		}
	}
	return total
}

func emptyFallback(s string) string {
	if strings.TrimSpace(s) == "" {
		return "—"
	}
	return s
}
