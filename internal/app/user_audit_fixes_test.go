package app

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"omniforge/internal/core/applog"
)

func TestInspectDroppedPath_ProjectRootCtxAndPluginHints(t *testing.T) {
	svc, err := NewService(t.TempDir())
	if err != nil {
		t.Fatalf("NewService failed: %v", err)
	}
	defer svc.Shutdown(context.Background())

	sandbox := t.TempDir()
	projRoot := filepath.Join(sandbox, "分区解包_product_20261225-100000")
	workTree := filepath.Join(projRoot, "work", "product")
	ctxDir := filepath.Join(projRoot, "work", "product.ctx")
	if err := os.MkdirAll(workTree, 0o755); err != nil {
		t.Fatalf("mkdir workTree: %v", err)
	}
	if err := os.MkdirAll(ctxDir, 0o755); err != nil {
		t.Fatalf("mkdir ctxDir: %v", err)
	}
	if err := os.WriteFile(filepath.Join(workTree, "build.prop"), []byte("ro.product.name=demo\n"), 0o644); err != nil {
		t.Fatalf("write build.prop: %v", err)
	}
	if err := os.WriteFile(filepath.Join(ctxDir, "context.yaml"), []byte("schema_version: 1\npartition: product\nfilesystem: ext4\n"), 0o644); err != nil {
		t.Fatalf("write context.yaml: %v", err)
	}

	// Dropping parent 分区解包_* root must resolve directly to inner work/<partition>
	resRoot := svc.InspectDroppedPath(projRoot)
	if !resRoot.OK {
		t.Fatalf("InspectDroppedPath(projRoot) failed: %+v", resRoot.Error)
	}
	if resRoot.Data.DetectedKind != "worktree_dir" {
		t.Fatalf("expected worktree_dir for projRoot, got %s", resRoot.Data.DetectedKind)
	}
	if pathIdentity(resRoot.Data.Path) != pathIdentity(workTree) {
		t.Fatalf("expected resolved workTree %s, got %s", workTree, resRoot.Data.Path)
	}

	// Dropping sibling *.ctx directory must also resolve to work/<partition>
	resCtx := svc.InspectDroppedPath(ctxDir)
	if !resCtx.OK {
		t.Fatalf("InspectDroppedPath(ctxDir) failed: %+v", resCtx.Error)
	}
	if resCtx.Data.DetectedKind != "worktree_dir" || pathIdentity(resCtx.Data.Path) != pathIdentity(workTree) {
		t.Fatalf("expected worktree_dir -> %s for ctxDir, got kind=%s path=%s", workTree, resCtx.Data.DetectedKind, resCtx.Data.Path)
	}

	// Vendor plugin format hints
	cases := []struct {
		name string
		hint string
	}{
		{"AP_S9280ZCU1AXBA.tar.md5", "samsung-odin"},
		{"UPDATE.APP", "huawei-updateapp"},
		{"RMX3888_14.A.20.ofp", "oppo-ofp"},
	}
	for _, tc := range cases {
		fp := filepath.Join(sandbox, tc.name)
		if err := os.WriteFile(fp, []byte("vendor-firmware-stub"), 0o644); err != nil {
			t.Fatalf("write %s: %v", tc.name, err)
		}
		got := svc.InspectDroppedPath(fp)
		if !got.OK {
			t.Fatalf("InspectDroppedPath(%s) failed: %+v", tc.name, got.Error)
		}
		if got.Data.DetectedKind != "vendor_plugin" || got.Data.PluginHint != tc.hint {
			t.Fatalf("%s: expected vendor_plugin with hint %q, got kind=%q hint=%q", tc.name, tc.hint, got.Data.DetectedKind, got.Data.PluginHint)
		}
	}
}

func TestInspectCompanionTransferList_SilentAndPaired(t *testing.T) {
	svc, err := NewService(t.TempDir())
	if err != nil {
		t.Fatalf("NewService failed: %v", err)
	}
	defer svc.Shutdown(context.Background())

	dir := t.TempDir()
	datBr := filepath.Join(dir, "system.new.dat.br")
	if err := os.WriteFile(datBr, []byte("br-stub"), 0o644); err != nil {
		t.Fatalf("write dat.br: %v", err)
	}

	// Without companion .transfer.list -> OK with nil Data (no error toast)
	absent := svc.InspectCompanionTransferList(datBr)
	if !absent.OK || absent.Data != nil {
		t.Fatalf("expected OK with nil data when companion list is absent, got %+v", absent)
	}

	// With companion .transfer.list -> parsed automatically
	listPath := filepath.Join(dir, "system.transfer.list")
	listContent := "4\n16\n0\n0\nnew 2,0,16\n"
	if err := os.WriteFile(listPath, []byte(listContent), 0o644); err != nil {
		t.Fatalf("write transfer.list: %v", err)
	}
	paired := svc.InspectCompanionTransferList(datBr)
	if !paired.OK || paired.Data == nil {
		t.Fatalf("expected paired TransferListInfo, got %+v", paired)
	}
	if paired.Data.Version != 4 || paired.Data.TotalBlocks != 16 || pathIdentity(paired.Data.TransferListPath) != pathIdentity(listPath) {
		t.Fatalf("unexpected TransferListInfo: %+v", paired.Data)
	}
}

func TestExportFilteredDeviceLogsAndAudit(t *testing.T) {
	dataRoot := t.TempDir()
	svc, err := NewService(dataRoot)
	if err != nil {
		t.Fatalf("NewService failed: %v", err)
	}
	defer svc.Shutdown(context.Background())

	logDir := t.TempDir()
	rawLog := filepath.Join(logDir, "sample-logcat.log")
	rawLines := strings.Join([]string{
		"12-25 10:00:01.000  1000  1001 I ActivityManager: Start proc 2000:com.demo/u0a100",
		"12-25 10:00:02.000  1000  1002 W PackageManager: Unknown permission com.foo.BAR",
		"12-25 10:00:03.000  2000  2000 E AndroidRuntime: FATAL EXCEPTION: main",
	}, "\n") + "\n"
	if err := os.WriteFile(rawLog, []byte(rawLines), 0o644); err != nil {
		t.Fatalf("write sample logcat: %v", err)
	}

	loaded := svc.LoadDeviceLogFile(rawLog)
	if !loaded.OK || len(loaded.Data.Entries) != 3 {
		t.Fatalf("LoadDeviceLogFile failed: %+v", loaded)
	}

	// 1. Refuses overwriting the active backing raw file
	overwriteRes := svc.ExportFilteredDeviceLogs(rawLog, applog.Filter{MinLevel: applog.LevelError})
	if overwriteRes.OK {
		t.Fatalf("expected ExportFilteredDeviceLogs to reject overwriting source file")
	}

	// 2. Filter ERROR + IncludeTranslation appends inline Chinese translation
	errDst := filepath.Join(logDir, "exported-errors.log")
	errRes := svc.ExportFilteredDeviceLogs(errDst, applog.Filter{
		MinLevel:           applog.LevelError,
		IncludeTranslation: true,
	})
	if !errRes.OK {
		t.Fatalf("ExportFilteredDeviceLogs(ERROR) failed: %+v", errRes.Error)
	}
	if errRes.Data.TotalLines != 1 || errRes.Data.MatchedLines != 1 {
		t.Fatalf("expected 1 exported & 1 translated line, got %+v", errRes.Data)
	}
	errBytes, err := os.ReadFile(errDst)
	if err != nil {
		t.Fatalf("read exported-errors.log: %v", err)
	}
	errText := string(errBytes)
	if !strings.Contains(errText, "FATAL EXCEPTION") || !strings.Contains(errText, "// 译:") || strings.Contains(errText, "ActivityManager") {
		t.Fatalf("unexpected filtered error export content: %q", errText)
	}

	// 3. Bookmarks filter (OnlyIDs) exports exact bookmarked line
	bmDst := filepath.Join(logDir, "exported-bookmarks.log")
	bmRes := svc.ExportFilteredDeviceLogs(bmDst, applog.Filter{
		MinLevel: applog.LevelDebug,
		OnlyIDs:  []uint64{2},
	})
	if !bmRes.OK || bmRes.Data.TotalLines != 1 {
		t.Fatalf("ExportFilteredDeviceLogs(OnlyIDs=[2]) failed: %+v", bmRes)
	}
	bmBytes, err := os.ReadFile(bmDst)
	if err != nil {
		t.Fatalf("read exported-bookmarks.log: %v", err)
	}
	if !strings.Contains(string(bmBytes), "PackageManager") || strings.Contains(string(bmBytes), "FATAL EXCEPTION") {
		t.Fatalf("unexpected bookmark export content: %q", string(bmBytes))
	}

	// 4. Filtered Project Audit export honors Tag/Keyword filters
	repDir := filepath.Join(dataRoot, "fastboot-reports", "rep-1")
	if err := os.MkdirAll(repDir, 0o755); err != nil {
		t.Fatalf("mkdir fastboot-reports: %v", err)
	}
	if err := os.WriteFile(filepath.Join(repDir, "report.json"), []byte(`{"outputPath":"C:/out/demo.tgz"}`), 0o644); err != nil {
		t.Fatalf("write report.json: %v", err)
	}
	auditMatchDst := filepath.Join(logDir, "audit-fastboot.log")
	auditMatch := svc.ExportProjectAuditToFile(auditMatchDst, applog.Filter{
		MinLevel: applog.LevelDebug,
		Tag:      "fastboot",
		Keyword:  "demo.tgz",
	})
	if !auditMatch.OK {
		t.Fatalf("ExportProjectAuditToFile(match) failed: %+v", auditMatch.Error)
	}
	auditBytes, _ := os.ReadFile(auditMatchDst)
	if !strings.Contains(string(auditBytes), "demo.tgz") {
		t.Fatalf("expected demo.tgz in filtered audit export, got %q", string(auditBytes))
	}

	auditEmptyDst := filepath.Join(logDir, "audit-empty.log")
	auditEmpty := svc.ExportProjectAuditToFile(auditEmptyDst, applog.Filter{
		MinLevel: applog.LevelDebug,
		Tag:      "nonexistent_module",
	})
	if auditEmpty.OK {
		t.Fatalf("expected ExportProjectAuditToFile with 0 matched records to reject instead of writing empty file, got %+v", auditEmpty)
	}
	if _, statErr := os.Stat(auditEmptyDst); !os.IsNotExist(statErr) {
		t.Fatalf("expected no empty audit file to be written when 0 records match, statErr=%v", statErr)
	}
}
