package app

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"omniforge/internal/core/apperr"
	"omniforge/internal/core/executil"
	"omniforge/internal/core/precheck"
	"omniforge/internal/core/taskqueue"
)

func TestSuperPrecheckGatesRepackAndPersistsReport(t *testing.T) {
	ctx := context.Background()
	svc, err := NewService(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer svc.Shutdown(ctx)
	paths := svc.settingsMgr.Get().Paths
	tools, err := svc.tools.EnsurePartitionTools(paths.ToolsWorkDir)
	if err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(t.TempDir(), "中文 P4 镜像")
	if err := os.Mkdir(dir, 0o755); err != nil {
		t.Fatal(err)
	}

	short := filepath.Join(dir, "替换 分区.img")
	large := filepath.Join(dir, "超限 分区.img")
	if err := os.WriteFile(short, make([]byte, 5000), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(large, make([]byte, 12288), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "system.img"), make([]byte, 8192), 0o644); err != nil {
		t.Fatal(err)
	}
	source := filepath.Join(dir, "super.img")
	args := []string{
		"--metadata-size", "65536", "--metadata-slots", "2",
		"--device", "super:16777216:1048576:0", "--group", "main_a:7340032",
		"--partition", "system_a:readonly:8192:main_a",
		"--image", "system_a=system.img", "--output", "super.img", "--sparse", "--virtual-ab",
	}
	if _, err := svc.runner.Run(ctx, executil.Request{BinaryPath: tools.MakeExe, WorkDir: dir, Args: args}); err != nil {
		t.Fatal(apperr.AsError(err).LogSummary())
	}
	preview := partitionTestTask(t, svc, svc.PreviewSuper(source, 0))
	if preview.Status != taskqueue.StatusSucceeded {
		t.Fatalf("preview failed: %+v", preview.PublicError)
	}
	base := partitionTestTask(t, svc, svc.PrecheckSuper(preview.ID, "", ""))
	baseline, ok := base.ResultData.(superPrecheckResult)
	if !ok || base.Status != taskqueue.StatusSucceeded || baseline.Status != precheck.RuleStatusPassed ||
		baseline.TotalLogicalBytes != 8192 || baseline.AlignmentBytes != 1<<20 || baseline.ABHalfLimitBytes != 8<<20 {
		t.Fatalf("unexpected baseline: %+v", base)
	}

	checked := partitionTestTask(t, svc, svc.PrecheckSuper(preview.ID, "system_a", large))
	blocked, ok := checked.ResultData.(superPrecheckResult)
	if !ok || checked.Status != taskqueue.StatusSucceeded || blocked.Status != precheck.RuleStatusBlocked ||
		blocked.BlockingCount != 1 || blocked.ReplacementBytes != 12288 {
		t.Fatalf("unexpected oversized replacement precheck: %+v", checked)
	}
	rejected := partitionTestTask(t, svc, svc.RepackSuper(preview.ID, "system_a", large))
	if rejected.Status != taskqueue.StatusFailed || rejected.PublicError == nil ||
		rejected.PublicError.Code != apperr.CodePrecheckBlocked || rejected.PublicError.RuleID != precheck.RuleP4 {
		t.Fatalf("expected OF-4001/P4: %+v", rejected)
	}
	outputs, err := filepath.Glob(filepath.Join(paths.ProjectsDir, "super-重组*"))
	if err != nil || len(outputs) != 0 {
		t.Fatalf("blocked task produced output: %v, %v", outputs, err)
	}

	repacked := partitionTestTask(t, svc, svc.RepackSuper(preview.ID, "system_a", short))
	result, ok := repacked.ResultData.(superRepack)
	if !ok || repacked.Status != taskqueue.StatusSucceeded {
		t.Fatalf("repack failed: %+v", repacked.PublicError)
	}
	data, err := os.ReadFile(filepath.Join(result.OutputDir, "super-repack-report.json"))
	if err != nil {
		t.Fatal(err)
	}
	var saved superRepack
	if err := json.Unmarshal(data, &saved); err != nil {
		t.Fatal(err)
	}
	if saved.PreviewID != preview.ID || saved.Precheck.Status != precheck.RuleStatusPassed ||
		saved.Precheck.ReplacementBytes != 5000 || saved.Precheck.ReplacementCapacity != 8192 ||
		saved.Precheck.ProjectedLogicalBytes != 8192 || len(saved.PartitionHashes) != 1 {
		t.Fatalf("unexpected report: %+v", saved)
	}
}
