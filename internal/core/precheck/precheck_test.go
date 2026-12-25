package precheck

import (
	"context"
	"encoding/base64"
	"os"
	"path/filepath"
	"testing"

	"omniforge/internal/core/apperr"
	"omniforge/internal/core/cygsymlink"
	"omniforge/internal/core/fsctx"
)

func setupFixture(t *testing.T) (string, string, *fsctx.ContextBundle) {
	t.Helper()
	root := filepath.Join(t.TempDir(), "预检 测试 路径")
	work := filepath.Join(root, "work", "分区内容")
	ctxDir := filepath.Join(root, "state", "分区内容.ctx")
	if err := os.MkdirAll(filepath.Join(work, "etc"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(work, "bin"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(work, "etc", "载体 配置.prop"), []byte("ro.test=1\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := cygsymlink.Write(filepath.Join(work, "链接 文件"), "etc/载体 配置.prop"); err != nil {
		t.Fatal(err)
	}

	bundle := &fsctx.ContextBundle{
		Meta: fsctx.Metadata{
			PartitionName:     "opcust",
			FilesystemType:    "ext4",
			BlockSize:         4096,
			LogicalImageBytes: 16 << 20,
			FilesystemBytes:   8 << 20,
		},
		FsConfig: map[string]fsctx.FsConfigEntry{
			"":               {RelPath: "", UID: 0, GID: 0, Mode: 0o755},
			"etc":            {RelPath: "etc", UID: 0, GID: 0, Mode: 0o755},
			"bin":            {RelPath: "bin", UID: 0, GID: 2000, Mode: 0o755},
			"etc/载体 配置.prop": {RelPath: "etc/载体 配置.prop", UID: 0, GID: 0, Mode: 0o644},
			"链接 文件":          {RelPath: "链接 文件", UID: 0, GID: 0, Mode: 0o777},
		},
		FileContexts: map[string]string{
			"":               "u:object_r:system_file:s0",
			"etc":            "u:object_r:vendor_configs_file:s0",
			"bin":            "u:object_r:vendor_file:s0",
			"etc/载体 配置.prop": "u:object_r:vendor_configs_file:s0",
			"链接 文件":          "u:object_r:system_file:s0",
		},
		Symlinks: map[string]string{
			"链接 文件": "etc/载体 配置.prop",
		},
	}
	if err := bundle.Save(ctxDir); err != nil {
		t.Fatal(err)
	}
	return work, ctxDir, bundle
}

func TestInspectPartition_CleanPasses(t *testing.T) {
	work, ctxDir, _ := setupFixture(t)
	report, err := InspectPartition(context.Background(), PartitionRequest{
		WorkTreeDir: work,
		ContextDir:  ctxDir,
		EnableP2:    true,
		EnableP3:    true,
	})
	if err != nil {
		t.Fatalf("InspectPartition failed: %v", err)
	}
	if !report.Passed || report.BlockingCount != 0 || report.WarningCount != 0 || report.UncomparableCount != 0 {
		t.Fatalf("expected clean pass, got %+v", report)
	}
	if report.NodesScanned != 5 {
		t.Fatalf("expected 5 scanned nodes, got %d", report.NodesScanned)
	}
	if report.BlockingError() != nil {
		t.Fatalf("expected nil BlockingError, got %v", report.BlockingError())
	}
}

func TestInspectPartition_BaselineWarningVsNewBlockingAndApplyFixes(t *testing.T) {
	work, ctxDir, bundle := setupFixture(t)

	// Simulate baseline-existing missing SELinux label on original node "etc/载体 配置.prop".
	delete(bundle.FileContexts, "etc/载体 配置.prop")
	if err := bundle.Save(ctxDir); err != nil {
		t.Fatal(err)
	}

	// Add new nodes to worktree without updating .ctx.
	if err := os.WriteFile(filepath.Join(work, "etc", "新增 文件.prop"), []byte("ro.new=1\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(work, "bin", "helper"), []byte("#!/bin/sh\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := cygsymlink.Write(filepath.Join(work, "新链接"), "bin/helper"); err != nil {
		t.Fatal(err)
	}

	report, err := InspectPartition(context.Background(), PartitionRequest{
		WorkTreeDir: work,
		ContextDir:  ctxDir,
		EnableP2:    true,
		EnableP3:    true,
	})
	if err != nil {
		t.Fatalf("InspectPartition failed: %v", err)
	}
	if report.Passed {
		t.Fatalf("expected blocked report")
	}
	// 3 new nodes -> 3 P2 blocking + 3 P3 blocking = 6 blocking; 1 baseline P2 warning.
	if report.BlockingCount != 6 || report.WarningCount != 1 {
		t.Fatalf("unexpected counts: blocking=%d warning=%d", report.BlockingCount, report.WarningCount)
	}

	// Verify baseline-existing finding is warning with inferred parent label.
	var sawBaseline, sawNewBinP3, sawNewLinkP3 bool
	for _, rule := range report.Rules {
		for _, f := range rule.Findings {
			if f.RuleID == RuleP2 && f.RelPath == "etc/载体 配置.prop" {
				sawBaseline = true
				if f.Category != CategoryBaselineExisting || f.Severity != SeverityWarning || f.InferredLabel != "u:object_r:vendor_configs_file:s0" {
					t.Fatalf("unexpected baseline P2 finding: %+v", f)
				}
			}
			if f.RuleID == RuleP3 && f.RelPath == "bin/helper" {
				sawNewBinP3 = true
				if f.Category != CategoryNewIssue || f.Severity != SeverityBlocking || f.InferredFsConfig == nil || f.InferredFsConfig.Mode != 0o755 {
					t.Fatalf("unexpected bin P3 finding: %+v", f)
				}
			}
			if f.RuleID == RuleP3 && f.RelPath == "新链接" {
				sawNewLinkP3 = true
				if f.InferredFsConfig == nil || f.InferredFsConfig.Mode != 0o777 {
					t.Fatalf("unexpected symlink P3 finding: %+v", f)
				}
			}
		}
	}
	if !sawBaseline || !sawNewBinP3 || !sawNewLinkP3 {
		t.Fatalf("missing expected findings: baseline=%v binP3=%v linkP3=%v", sawBaseline, sawNewBinP3, sawNewLinkP3)
	}

	// Verify BlockingError emits OF-4001 with rule ID.
	bErr := report.BlockingError()
	ae := apperr.AsError(bErr)
	if ae.Code != apperr.CodePrecheckBlocked || ae.RuleID != RuleP2 {
		t.Fatalf("unexpected blocking error: %+v", ae)
	}

	// Apply confirmed fixes for blocking items only (preserve baseline warning).
	applied, err := ApplyConfirmedFixes(context.Background(), ApplyFixesRequest{
		WorkTreeDir:             work,
		ContextDir:              ctxDir,
		ApplyP2:                 true,
		ApplyP3:                 true,
		IncludeBaselineWarnings: false,
	})
	if err != nil {
		t.Fatalf("ApplyConfirmedFixes failed: %v", err)
	}
	if applied.AppliedP2 != 3 || applied.AppliedP3 != 3 {
		t.Fatalf("expected 3+3 applied fixes, got p2=%d p3=%d", applied.AppliedP2, applied.AppliedP3)
	}
	if !applied.Report.Passed || applied.Report.BlockingCount != 0 || applied.Report.WarningCount != 1 {
		t.Fatalf("expected pass with 1 baseline warning, got %+v", applied.Report)
	}

	// Now also include baseline warnings.
	appliedAll, err := ApplyConfirmedFixes(context.Background(), ApplyFixesRequest{
		WorkTreeDir:             work,
		ContextDir:              ctxDir,
		ApplyP2:                 true,
		ApplyP3:                 false,
		IncludeBaselineWarnings: true,
	})
	if err != nil {
		t.Fatalf("ApplyConfirmedFixes(baseline) failed: %v", err)
	}
	if appliedAll.AppliedP2 != 1 || appliedAll.Report.WarningCount != 0 {
		t.Fatalf("expected baseline warning resolved, got %+v", appliedAll)
	}
}

func TestInspectPartition_UncomparableBaselines(t *testing.T) {
	work, ctxDir, bundle := setupFixture(t)
	bundle.FileContexts = map[string]string{}
	bundle.FsConfig = map[string]fsctx.FsConfigEntry{}
	if err := bundle.Save(ctxDir); err != nil {
		t.Fatal(err)
	}

	report, err := InspectPartition(context.Background(), PartitionRequest{
		WorkTreeDir: work,
		ContextDir:  ctxDir,
		EnableP2:    true,
		EnableP3:    true,
	})
	if err != nil {
		t.Fatalf("InspectPartition failed: %v", err)
	}
	if report.HasFsBaseline || report.HasLabelBaseline {
		t.Fatalf("expected no baselines")
	}
	if report.UncomparableCount != 10 || report.BlockingCount != 10 {
		t.Fatalf("expected 10 uncomparable blocking findings, got uncomp=%d blocking=%d", report.UncomparableCount, report.BlockingCount)
	}
}

func TestInspectPartition_MismatchAndInvalidRulesAndDisabled(t *testing.T) {
	work, ctxDir, bundle := setupFixture(t)
	bundle.FileContexts["etc"] = "invalid_label_no_colons"
	bundle.SecurityXattrs = map[string]map[string]string{
		"etc/载体 配置.prop": {
			"security.selinux":    base64.StdEncoding.EncodeToString([]byte("u:object_r:wrong_label:s0\x00")),
			"security.capability": base64.StdEncoding.EncodeToString(fsctx.EncodeVfsCapV2(0xc0)),
		},
	}
	if err := bundle.Save(ctxDir); err != nil {
		t.Fatal(err)
	}

	report, err := InspectPartition(context.Background(), PartitionRequest{
		WorkTreeDir: work,
		ContextDir:  ctxDir,
		EnableP2:    true,
		EnableP3:    true,
	})
	if err != nil {
		t.Fatalf("InspectPartition failed: %v", err)
	}
	if report.Passed || report.BlockingCount != 3 {
		t.Fatalf("expected 3 blocking findings (invalid label, selinux mismatch, cap mismatch), got %+v", report)
	}

	// Disabling P2 leaves only P3 blocking and marks P2 disabled.
	p3Only, err := InspectPartition(context.Background(), PartitionRequest{
		WorkTreeDir: work,
		ContextDir:  ctxDir,
		EnableP2:    false,
		EnableP3:    true,
	})
	if err != nil {
		t.Fatalf("InspectPartition(p3Only) failed: %v", err)
	}
	if p3Only.Rules[0].Status != RuleStatusDisabled || p3Only.BlockingCount != 1 {
		t.Fatalf("expected P2 disabled and 1 P3 blocking, got %+v", p3Only)
	}
	if ae := apperr.AsError(p3Only.BlockingError()); ae.RuleID != RuleP3 {
		t.Fatalf("expected P3 blocking error, got %+v", ae)
	}
}
