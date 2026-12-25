package precheck

import (
	"context"
	"encoding/base64"
	"testing"
)

func TestBatch52ApplyConfirmedFixesClearsEmptySELinuxXattr(t *testing.T) {
	work, ctxDir, bundle := setupFixture(t)
	const rel = "etc/载体 配置.prop"
	delete(bundle.FileContexts, rel)
	bundle.SecurityXattrs = map[string]map[string]string{
		rel: {
			"security.selinux": base64.StdEncoding.EncodeToString([]byte{0}),
		},
	}
	if err := bundle.Save(ctxDir); err != nil {
		t.Fatal(err)
	}

	applied, err := ApplyConfirmedFixes(context.Background(), ApplyFixesRequest{
		WorkTreeDir:             work,
		ContextDir:              ctxDir,
		ApplyP2:                 true,
		ApplyP3:                 false,
		IncludeBaselineWarnings: true,
	})
	if err != nil {
		t.Fatalf("ApplyConfirmedFixes failed: %v", err)
	}
	if applied.AppliedP2 != 1 {
		t.Fatalf("expected 1 applied P2 fix, got %d", applied.AppliedP2)
	}
	if !applied.Report.Passed || applied.Report.BlockingCount != 0 || applied.Report.WarningCount != 0 {
		t.Fatalf("expected clean pass after clearing stale empty security.selinux xattr, got %+v", applied.Report)
	}
}
