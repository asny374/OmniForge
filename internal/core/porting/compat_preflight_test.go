package porting

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestReq02CompatPreflightABMismatchAndDeterminism(t *testing.T) {
	donorDir := filepath.Join(t.TempDir(), "donor")
	baseDir := filepath.Join(t.TempDir(), "base")

	writeFile := func(p, content string) {
		t.Helper()
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	writeFile(filepath.Join(donorDir, "system", "build.prop"), strings.Join([]string{
		"ro.product.model=DonorPhone",
		"ro.product.device=donor_dev",
		"ro.product.brand=Xiaomi",
		"ro.build.version.release=15",
		"ro.build.version.sdk=35",
		"ro.build.version.incremental=OS2.0.10.0",
		"ro.build.version.security_patch=2026-11-01",
		"ro.build.fingerprint=Xiaomi/donor_dev/donor_dev:15/AP3A/OS2.0.10.0:user/release-keys",
		"ro.build.ab_update=true",
		"ro.boot.dynamic_partitions=true",
	}, "\n")+"\n")

	writeFile(filepath.Join(baseDir, "vendor", "build.prop"), strings.Join([]string{
		"ro.product.model=BasePhone",
		"ro.product.device=base_dev",
		"ro.product.brand=Redmi",
		"ro.build.version.release=14",
		"ro.build.version.sdk=34",
		"ro.build.version.incremental=OS1.0.5.0",
		"ro.build.version.security_patch=2026-06-01",
		"ro.build.fingerprint=Redmi/base_dev/base_dev:14/UKQ1/OS1.0.5.0:user/release-keys",
		"ro.build.ab_update=false",
		"ro.boot.dynamic_partitions=true",
	}, "\n")+"\n")
	writeFile(filepath.Join(baseDir, "vendor", "etc", "fstab.qcom"), "/dev/block/by-name/system /system erofs ro wait\n")

	r1, err := RunCompatPreflight(context.Background(), donorDir, baseDir)
	if err != nil {
		t.Fatalf("RunCompatPreflight failed: %v", err)
	}
	r2, err := RunCompatPreflight(context.Background(), donorDir, baseDir)
	if err != nil {
		t.Fatalf("second RunCompatPreflight failed: %v", err)
	}

	if r1.Donor == nil || r1.Base == nil {
		t.Fatalf("expected both donor and base profiles")
	}
	if r1.Donor.SDKVersion != 35 || r1.Base.SDKVersion != 34 {
		t.Fatalf("unexpected SDK versions: donor=%d base=%d", r1.Donor.SDKVersion, r1.Base.SDKVersion)
	}
	if r1.Donor.ABType != "A/B" || r1.Base.ABType != "A-only" {
		t.Fatalf("unexpected AB types: donor=%s base=%s", r1.Donor.ABType, r1.Base.ABType)
	}

	foundABFail := false
	for _, c := range r1.Checks {
		if c.ID == "ab_consistency" {
			if c.Status != "fail" {
				t.Fatalf("expected ab_consistency=fail, got %+v", c)
			}
			if !strings.Contains(c.SourceField, "ro.build.ab_update") {
				t.Fatalf("expected source field provenance, got %q", c.SourceField)
			}
			foundABFail = true
		}
	}
	if !foundABFail {
		t.Fatalf("missing ab_consistency check: %+v", r1.Checks)
	}
	if r1.Summary != r2.Summary || len(r1.Checks) != len(r2.Checks) {
		t.Fatalf("non-deterministic compat preflight summary/checks")
	}
	if !strings.Contains(r1.Markdown, "| 状态 | 检查项 | 依据值 | 来源字段 |") {
		t.Fatalf("missing markdown table in report")
	}
}
