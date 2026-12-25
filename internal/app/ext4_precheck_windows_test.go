package app

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"omniforge/internal/core/apperr"
	"omniforge/internal/core/imgengine"
	"omniforge/internal/core/precheck"
	"omniforge/internal/core/taskqueue"
)

func TestExt4PrecheckGateConfirmAndForceExport(t *testing.T) {
	dataRoot := filepath.Join(t.TempDir(), "程序 数据")
	outputRoot := filepath.Join(t.TempDir(), "预检 工程")
	source := makePartitionTestImage(t)
	ctx := context.Background()

	svc, err := NewService(dataRoot)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { svc.Shutdown(ctx) })

	// 1. Unpack synthetic unlabelled ext4 image.
	unpackTask := partitionTestTask(t, svc, svc.UnpackPartitionTo(source, outputRoot))
	unpacked, ok := unpackTask.ResultData.(imgengine.UnpackResult)
	if unpackTask.Status != taskqueue.StatusSucceeded || !ok {
		t.Fatalf("unpack failed: %+v", unpackTask.PublicError)
	}

	// Original unlabelled nodes are baseline-existing warnings, not blocking.
	initialCheck := svc.PrecheckPartition(unpacked.WorkTreeDir)
	if !initialCheck.OK {
		t.Fatalf("PrecheckPartition failed: %+v", initialCheck.Error)
	}
	if !initialCheck.Data.Passed || initialCheck.Data.BlockingCount != 0 || initialCheck.Data.WarningCount != 2 {
		t.Fatalf("expected 0 blocking and 2 baseline warnings, got %+v", initialCheck.Data)
	}

	// 2. Add a new file in the worktree without updating .ctx.
	addedFile := filepath.Join(unpacked.WorkTreeDir, "新增 配置.prop")
	if err := os.WriteFile(addedFile, []byte("ro.added=yes\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	blockedCheck := svc.PrecheckPartition(unpacked.WorkTreeDir)
	if !blockedCheck.OK {
		t.Fatalf("PrecheckPartition(added) failed: %+v", blockedCheck.Error)
	}
	if blockedCheck.Data.Passed || blockedCheck.Data.BlockingCount != 2 {
		t.Fatalf("expected 2 blocking findings (P2+P3), got %+v", blockedCheck.Data)
	}

	// 3. Normal RepackExt4 must be blocked with OF-4001.
	blockedTask := partitionTestTask(t, svc, svc.RepackExt4(unpacked.WorkTreeDir))
	if blockedTask.Status != taskqueue.StatusFailed || blockedTask.PublicError == nil ||
		blockedTask.PublicError.Code != apperr.CodePrecheckBlocked || blockedTask.PublicError.RuleID != precheck.RuleP2 {
		t.Fatalf("expected OF-4001/P2 block, got status=%s err=%+v", blockedTask.Status, blockedTask.PublicError)
	}

	// 4. Confirm only P3 (fs_config) so P2 remains blocking, then test forced export.
	applyP3 := svc.ApplyPartitionPrecheckFixes(unpacked.WorkTreeDir, false, true, false)
	if !applyP3.OK || applyP3.Data.AppliedP3 != 1 || applyP3.Data.Report.BlockingCount != 1 {
		t.Fatalf("expected P3 applied and 1 P2 blocking remaining, got %+v", applyP3)
	}

	forcedTask := partitionTestTask(t, svc, svc.RepackExt4WithPrecheck(unpacked.WorkTreeDir, true))
	forcedExport, ok := forcedTask.ResultData.(ext4Export)
	if forcedTask.Status != taskqueue.StatusSucceeded || !ok {
		t.Fatalf("forced ext4 repack failed: %+v", forcedTask.PublicError)
	}
	if forcedExport.Precheck == nil || !forcedExport.Precheck.ForcedExport || len(forcedExport.Precheck.SkippedBlocking) != 1 {
		t.Fatalf("expected forced export precheck metadata, got %+v", forcedExport.Precheck)
	}

	// Verify report JSON and audit trail recorded the forced export.
	rawReport, err := os.ReadFile(forcedExport.ReportPath)
	if err != nil {
		t.Fatal(err)
	}
	var decoded ext4Export
	if err := json.Unmarshal(rawReport, &decoded); err != nil {
		t.Fatal(err)
	}
	if decoded.Precheck == nil || !decoded.Precheck.ForcedExport || len(decoded.Precheck.SkippedBlocking) != 1 {
		t.Fatalf("saved report missing forced export details: %+v", decoded.Precheck)
	}
	stateDir := filepath.Dir(unpacked.ContextDir)
	auditRaw, err := os.ReadFile(filepath.Join(stateDir, "logs", "precheck-audit.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(auditRaw), `"action":"apply_inferred_fixes"`) || !strings.Contains(string(auditRaw), `"action":"forced_export"`) {
		t.Fatalf("audit log missing expected entries: %s", string(auditRaw))
	}

	// 5. Confirm inferred P2 labels (including baseline warnings), then normal repack succeeds with all nodes labelled.
	applyP2 := svc.ApplyPartitionPrecheckFixes(unpacked.WorkTreeDir, true, false, true)
	if !applyP2.OK || applyP2.Data.AppliedP2 != 3 || !applyP2.Data.Report.Passed || applyP2.Data.Report.WarningCount != 0 {
		t.Fatalf("expected all P2 labels confirmed, got %+v", applyP2)
	}

	cleanTask := partitionTestTask(t, svc, svc.RepackExt4(unpacked.WorkTreeDir))
	cleanExport, ok := cleanTask.ResultData.(ext4Export)
	if cleanTask.Status != taskqueue.StatusSucceeded || !ok {
		t.Fatalf("clean ext4 repack failed: %+v", cleanTask.PublicError)
	}
	if cleanExport.UnlabelledNodes != 0 || cleanExport.LabelledNodes != 3 {
		t.Fatalf("expected 3 labelled nodes and 0 unlabelled, got labelled=%d unlabelled=%d", cleanExport.LabelledNodes, cleanExport.UnlabelledNodes)
	}
}
