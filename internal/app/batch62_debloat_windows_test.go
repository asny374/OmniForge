//go:build windows

package app

import (
	"archive/zip"
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"omniforge/internal/core/apperr"
	"omniforge/internal/core/applog"
	"omniforge/internal/core/debloat"
	"omniforge/internal/core/taskqueue"
)

func createMinimalAPK(t *testing.T, apkPath string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(apkPath), 0755); err != nil {
		t.Fatal(err)
	}
	f, err := os.Create(apkPath)
	if err != nil {
		t.Fatal(err)
	}
	zw := zip.NewWriter(f)
	w, err := zw.Create("classes.dex")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := w.Write([]byte("dex-test-bytes-123456")); err != nil {
		t.Fatal(err)
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
}

func TestBatch62DebloatScanChecklistModuleRemoveAndFactoryReset(t *testing.T) {
	root := t.TempDir()
	dataRoot := filepath.Join(root, "程序 数据")
	outputRoot := filepath.Join(root, "自选 输出目录")
	workTree := filepath.Join(root, "product 分区解包", "work", "分区内容")

	createMinimalAPK(t, filepath.Join(workTree, "priv-app", "SystemUI", "SystemUI.apk"))
	createMinimalAPK(t, filepath.Join(workTree, "data-app", "MiBrowser", "MiBrowser.apk"))

	svc, err := NewService(dataRoot)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { svc.Shutdown(context.Background()) })

	// 1. Read-only scan.
	scanTask := waitImageTestTask(t, svc, svc.ScanDebloatApps(workTree))
	if scanTask.Status != taskqueue.StatusSucceeded {
		t.Fatalf("ScanDebloatApps failed: %+v", scanTask.PublicError)
	}
	scan := scanTask.ResultData.(debloat.ScanResult)
	if scan.TotalApps != 2 {
		t.Fatalf("expected 2 apps, got %+v", scan)
	}

	// 2. Export checklist (YAML + JSON).
	exp := svc.ExportDebloatChecklist(workTree, debloat.ModeModule, []string{"data-app/MiBrowser"})
	if !exp.OK || exp.Data.TotalApps != 1 {
		t.Fatalf("ExportDebloatChecklist failed: %+v", exp)
	}
	if _, err := os.Stat(exp.Data.YAMLPath); err != nil {
		t.Fatalf("missing YAML checklist: %v", err)
	}
	if _, err := os.Stat(exp.Data.JSONPath); err != nil {
		t.Fatalf("missing JSON checklist: %v", err)
	}

	// 3. Build Systemless Module ZIP (non-destructive, registered in workspace storage).
	modTask := waitImageTestTask(t, svc, svc.BuildDebloatModule(workTree, []string{"data-app/MiBrowser"}, outputRoot))
	if modTask.Status != taskqueue.StatusSucceeded {
		t.Fatalf("BuildDebloatModule failed: %+v", modTask.PublicError)
	}
	modExport := modTask.ResultData.(DebloatModuleExport)
	if modExport.ZipSHA256 == "" || modExport.VerifiedFiles < 6 {
		t.Fatalf("unexpected module export: %+v", modExport)
	}
	if _, err := os.Stat(filepath.Join(workTree, "data-app", "MiBrowser", "MiBrowser.apk")); err != nil {
		t.Fatalf("BuildDebloatModule modified source worktree: %v", err)
	}
	storage := svc.ListWorkspaceStorage()
	if !storage.OK || storage.Data.ItemCount < 1 {
		t.Fatalf("module output missing from workspace storage: %+v", storage)
	}

	// 4. Remove mode requires explicit confirmation, then removes selected app and logs warning for high-risk.
	unconfirmed := svc.ApplyDebloatRemove(workTree, []string{"data-app/MiBrowser"}, false)
	if unconfirmed.OK || unconfirmed.Error == nil || unconfirmed.Error.Code != apperr.CodePrecheckBlocked {
		t.Fatalf("unconfirmed remove should be blocked: %+v", unconfirmed)
	}

	rmTask := waitImageTestTask(t, svc, svc.ApplyDebloatRemove(workTree, []string{"priv-app/SystemUI", "data-app/MiBrowser"}, true))
	if rmTask.Status != taskqueue.StatusSucceeded {
		t.Fatalf("ApplyDebloatRemove failed: %+v", rmTask.PublicError)
	}
	rmExport := rmTask.ResultData.(DebloatRemoveExport)
	if rmExport.RemovedCount != 2 || rmExport.HighRiskCount != 1 || rmExport.RemainingApps != 0 {
		t.Fatalf("unexpected remove export: %+v", rmExport)
	}
	logs := svc.QueryAppLogs(applog.Filter{Keyword: "高危核心组件", Limit: 10})
	if !logs.OK || len(logs.Data) == 0 || !strings.Contains(logs.Data[0].Message, "高危核心组件") {
		t.Fatalf("expected high-risk debloat warning log: %+v", logs)
	}

	// 5. FactoryReset cleans both module output dir and debloat-reports/.
	reset := svc.FactoryReset(factoryResetConfirmation)
	if !reset.OK {
		t.Fatalf("FactoryReset failed: %+v", reset.Error)
	}
	if _, err := os.Stat(modExport.OutputDir); !os.IsNotExist(err) {
		t.Fatalf("FactoryReset did not remove module dir: %v", err)
	}
	if _, err := os.Stat(filepath.Join(dataRoot, debloatReportsDir)); !os.IsNotExist(err) {
		t.Fatalf("FactoryReset did not remove debloat-reports: %v", err)
	}
}
