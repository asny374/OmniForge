package scheme

import (
	"fmt"
	"path"
	"slices"
	"strings"
)

// DryRunInput supplies sample or real pipeline variables for side-effect-free validation.
type DryRunInput struct {
	PackagePath string   `json:"packagePath"`
	Model       string   `json:"model"`
	Version     string   `json:"version"`
	Partitions  []string `json:"partitions"`
	OutputDir   string   `json:"outputDir"`
}

// DryRunStepTrace records one expanded step in a dry-run simulation.
type DryRunStepTrace struct {
	Index          int               `json:"index"`
	Step           string            `json:"step"`
	Partition      string            `json:"partition,omitempty"`
	Status         string            `json:"status"` // would_run | skipped_condition | skipped_filter
	ResolvedParams map[string]string `json:"resolvedParams,omitempty"`
	Summary        string            `json:"summary"`
}

// DryRunReport is the result of simulating a scheme pipeline without mutating files.
type DryRunReport struct {
	SchemeName string            `json:"schemeName"`
	Valid      bool              `json:"valid"`
	Warnings   []string          `json:"warnings,omitempty"`
	Traces     []DryRunStepTrace `json:"traces"`
}

// DryRun evaluates a scheme's pipeline steps, conditional branches, partition filters,
// and variable substitutions without touching the filesystem or running external tools.
func DryRun(doc Document, input DryRunInput) DryRunReport {
	report := DryRunReport{
		SchemeName: doc.Meta.Name,
		Valid:      true,
		Traces:     []DryRunStepTrace{},
	}
	if err := Validate(&doc); err != nil {
		report.Valid = false
		report.Warnings = append(report.Warnings, err.Error())
		return report
	}
	if len(input.Partitions) == 0 {
		input.Partitions = []string{"cust", "vendor"}
		report.Warnings = append(report.Warnings, "未指定测试分区列表，干跑使用默认示例分区：cust, vendor。")
	}
	vars := map[string]string{
		"package_path": input.PackagePath,
		"model":        input.Model,
		"version":      input.Version,
		"partition":    "",
		"output_dir":   input.OutputDir,
	}
	var walk func(steps []PipelineStep, partition string)
	walk = func(steps []PipelineStep, partition string) {
		for _, step := range steps {
			curVars := map[string]string{
				"package_path": vars["package_path"],
				"model":        vars["model"],
				"version":      vars["version"],
				"partition":    partition,
				"output_dir":   vars["output_dir"],
			}
			if step.When != nil && !evalCondition(*step.When, curVars) {
				report.Traces = append(report.Traces, DryRunStepTrace{
					Index:     len(report.Traces) + 1,
					Step:      step.Step,
					Partition: partition,
					Status:    "skipped_condition",
					Summary:   "条件分支未命中，跳过该步骤",
				})
				continue
			}
			if step.Step == "for_each_partition" {
				for _, part := range input.Partitions {
					if len(step.Filter) > 0 && !matchesPartitionFilter(step.Filter, part) {
						report.Traces = append(report.Traces, DryRunStepTrace{
							Index:     len(report.Traces) + 1,
							Step:      step.Step,
							Partition: part,
							Status:    "skipped_filter",
							Summary:   fmt.Sprintf("分区 %s 不在 filter 范围内，跳过", part),
						})
						continue
					}
					walk(step.Steps, part)
				}
				continue
			}
			resolved := resolveParams(step.Params, curVars)
			summary := fmt.Sprintf("计划执行 %s", step.Step)
			if step.Step == "run_command" {
				summary = fmt.Sprintf("计划执行外部命令：%s（干跑不实际执行）", resolved["cmd"])
			}
			report.Traces = append(report.Traces, DryRunStepTrace{
				Index:          len(report.Traces) + 1,
				Step:           step.Step,
				Partition:      partition,
				Status:         "would_run",
				ResolvedParams: resolved,
				Summary:        summary,
			})
		}
	}
	walk(doc.Pipeline, "")
	return report
}

func evalCondition(cond Condition, vars map[string]string) bool {
	if len(cond.All) > 0 {
		for _, sub := range cond.All {
			if !evalCondition(sub, vars) {
				return false
			}
		}
	}
	if len(cond.Any) > 0 {
		anyOK := false
		for _, sub := range cond.Any {
			if evalCondition(sub, vars) {
				anyOK = true
				break
			}
		}
		if !anyOK {
			return false
		}
	}
	if strings.TrimSpace(cond.Var) != "" {
		val := vars[cond.Var]
		if cond.Equals != "" && !strings.EqualFold(val, cond.Equals) {
			return false
		}
		if cond.NotEquals != "" && strings.EqualFold(val, cond.NotEquals) {
			return false
		}
		if cond.Contains != "" && !strings.Contains(strings.ToLower(val), strings.ToLower(cond.Contains)) {
			return false
		}
		if cond.Matches != "" {
			matched, err := path.Match(strings.ToLower(cond.Matches), strings.ToLower(val))
			if err != nil || !matched {
				return false
			}
		}
	}
	return true
}

func matchesPartitionFilter(filters []string, partition string) bool {
	lowPart := strings.ToLower(partition)
	for _, f := range filters {
		lowF := strings.ToLower(strings.TrimSpace(f))
		if lowF == "" {
			continue
		}
		if lowF == lowPart {
			return true
		}
		if matched, err := path.Match(lowF, lowPart); err == nil && matched {
			return true
		}
	}
	return false
}

func buildVarReplacer(vars map[string]string) *strings.Replacer {
	if len(vars) == 0 {
		return nil
	}
	keys := make([]string, 0, len(vars))
	for k := range vars {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	pairs := make([]string, 0, len(keys)*2)
	for _, k := range keys {
		pairs = append(pairs, "${"+k+"}", vars[k])
	}
	return strings.NewReplacer(pairs...)
}

func resolveParams(params map[string]any, vars map[string]string) map[string]string {
	if len(params) == 0 {
		return nil
	}
	replacer := buildVarReplacer(vars)
	out := make(map[string]string, len(params))
	for k, v := range params {
		s := fmt.Sprint(v)
		if replacer != nil {
			s = replacer.Replace(s)
		}
		out[k] = s
	}
	return out
}
