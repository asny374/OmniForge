package scheme

import (
	"context"
	"strings"
	"testing"

	"omniforge/internal/core/apperr"
)

func TestExecuteConditionsPartitionLoopAndFailureHalt(t *testing.T) {
	doc := Document{
		SchemaVersion: CurrentSchemaVersion,
		Meta:          Meta{Name: "测试管线方案", Author: "tester"},
		AppliesTo:     AppliesTo{PackageFeatures: []string{"*.img"}},
		Pipeline: []PipelineStep{
			{
				Step:   "unpack_image",
				Params: map[string]any{"partition": "cust"},
			},
			{
				Step: "run_command",
				When: &Condition{Var: "model", Equals: "polaris"},
				Params: map[string]any{
					"cmd":  "echo",
					"args": []any{"${model}-${version}"},
				},
			},
			{
				Step: "run_command",
				When: &Condition{Var: "model", Equals: "other_device"},
				Params: map[string]any{
					"cmd": "never-run",
				},
			},
			{
				Step:   "for_each_partition",
				Filter: []string{"cust"},
				Steps: []PipelineStep{
					{Step: "edit_prop", Params: map[string]any{"file": "build.prop"}},
				},
			},
		},
	}

	var ran []string
	report, err := Execute(context.Background(), doc, RunInput{
		SchemeID:    "user-test",
		PackagePath: "C:/ROM/cust.img",
		Model:       "polaris",
		Version:     "V12.5.1.0",
		Partitions:  []string{"cust", "vendor"},
		OutputDir:   "C:/Out",
	}, func(ctx context.Context, step PipelineStep, sctx *StepContext) (string, []string, error) {
		ran = append(ran, step.Step+":"+sctx.Partition)
		return "ok:" + step.Step, []string{"C:/Out/art.img"}, nil
	}, nil)
	if err != nil {
		t.Fatalf("Execute failed: %v", err)
	}
	if !report.Passed || report.SucceededCount != 3 || report.SkippedCount != 2 || report.FailedCount != 0 {
		t.Fatalf("unexpected report summary: %+v", report)
	}
	if strings.Join(ran, ",") != "unpack_image:,run_command:,edit_prop:cust" {
		t.Fatalf("unexpected execution order: %v", ran)
	}
	md := RenderRunMarkdown(report)
	if !strings.Contains(md, "测试管线方案") || !strings.Contains(md, "成功 3") {
		t.Fatalf("unexpected markdown:\n%s", md)
	}

	// Failure in step 2 must halt before step 3 and preserve step 1 in report.
	failRep, failErr := Execute(context.Background(), doc, RunInput{
		PackagePath: "C:/ROM/cust.img",
		Model:       "polaris",
		Version:     "V12.5.1.0",
		Partitions:  []string{"cust"},
		OutputDir:   "C:/Out",
	}, func(ctx context.Context, step PipelineStep, sctx *StepContext) (string, []string, error) {
		if step.Step == "run_command" {
			return "", nil, apperr.New(apperr.CodeToolNonZeroExit, "模拟命令失败", "exit 1")
		}
		return "ok", nil, nil
	}, nil)
	if failErr == nil || apperr.ToPublic(failErr).Code != apperr.CodeToolNonZeroExit {
		t.Fatalf("expected OF-5002 failure, got %v", failErr)
	}
	if failRep.Passed || failRep.SucceededCount != 1 || failRep.FailedCount != 1 {
		t.Fatalf("unexpected halted report: %+v", failRep)
	}
}
