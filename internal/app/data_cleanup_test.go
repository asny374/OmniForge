package app

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"omniforge/internal/core/checkpoint"
)

func TestDataCleanupCleansExpiredOnlyAndPreservesProtectedData(t *testing.T) {
	dataRoot := filepath.Join(t.TempDir(), "OmniForge_Data")
	svc, err := NewService(dataRoot)
	if err != nil {
		t.Fatalf("NewService failed: %v", err)
	}
	defer svc.Shutdown(nil)

	oldTime := time.Now().AddDate(0, 0, -20)
	writeFileWithTime := func(p, content string, mt time.Time) {
		t.Helper()
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.Chtimes(p, mt, mt); err != nil {
			t.Fatal(err)
		}
	}

	// Seed protected user assets (MUST NEVER be touched by cleanup)
	projFile := filepath.Join(dataRoot, "projects", "my-rom", "keep.txt")
	schemeFile := filepath.Join(dataRoot, "schemes", "user", "keep.yaml")
	recipeFile := filepath.Join(dataRoot, "recipes", "keep.yaml")
	pluginFile := filepath.Join(dataRoot, "plugins", "custom.exe")
	writeFileWithTime(projFile, "project-data", oldTime)
	writeFileWithTime(schemeFile, "scheme-data", oldTime)
	writeFileWithTime(recipeFile, "recipe-data", oldTime)
	writeFileWithTime(pluginFile, "custom-plugin", oldTime)

	// Seed old + fresh disposable files
	oldLog := filepath.Join(dataRoot, "logs", "omniforge-2025-01-01.log")
	writeFileWithTime(oldLog, "old-log-payload", oldTime)

	oldDevLog := filepath.Join(dataRoot, "device-logs", "old-dev.log")
	freshDevLog := filepath.Join(dataRoot, "device-logs", "fresh-dev.log")
	writeFileWithTime(oldDevLog, "old-dev-log", oldTime)
	writeFileWithTime(freshDevLog, "fresh-dev-log", time.Now())

	// Seed completed old checkpoint (cleanable) vs interrupted old checkpoint (MUST KEEP!)
	cpDone := &checkpoint.TaskCheckpoint{ID: "cp-old-done", Kind: checkpoint.KindPayloadExtract, Status: checkpoint.StatusCompleted}
	cpResume := &checkpoint.TaskCheckpoint{ID: "cp-old-resume", Kind: checkpoint.KindPayloadExtract, Status: checkpoint.StatusInterrupted}
	if err := svc.checkpoints.Save(cpDone); err != nil {
		t.Fatal(err)
	}
	if err := svc.checkpoints.Save(cpResume); err != nil {
		t.Fatal(err)
	}
	_ = os.Chtimes(filepath.Join(dataRoot, checkpointsDir, "cp-old-done.json"), oldTime, oldTime)
	_ = os.Chtimes(filepath.Join(dataRoot, checkpointsDir, "cp-old-resume.json"), oldTime, oldTime)

	// Seed stale update staging package.zip (cleanable) + apply.log (MUST KEEP!)
	staleZip := filepath.Join(dataRoot, internalDataDir, "update_staging", "package.zip")
	applyLog := filepath.Join(dataRoot, internalDataDir, "update_staging", "apply.log")
	writeFileWithTime(staleZip, "stale-update-zip-content", oldTime)
	writeFileWithTime(applyLog, "apply-audit-log", oldTime)

	// Run cleanup keeping 7 days and 1 latest item per simple bucket
	res := svc.RunDataCleanup(7, 1)
	if !res.OK {
		t.Fatalf("RunDataCleanup failed: %+v", res.Error)
	}
	if res.Data.RemovedCount < 4 || res.Data.FreedBytes == 0 {
		t.Fatalf("expected expired files cleaned, got %+v", res.Data)
	}

	// Verify expired disposable items were removed
	for _, gone := range []string{oldLog, oldDevLog, filepath.Join(dataRoot, checkpointsDir, "cp-old-done.json"), staleZip} {
		if _, err := os.Stat(gone); !os.IsNotExist(err) {
			t.Fatalf("expected expired disposable item %s to be deleted", gone)
		}
	}

	// Verify fresh items, resumable checkpoint, apply.log, AND all protected user data survived 100%
	for _, kept := range []string{
		projFile,
		schemeFile,
		recipeFile,
		pluginFile,
		filepath.Join(dataRoot, "config", "settings.yaml"),
		freshDevLog,
		filepath.Join(dataRoot, checkpointsDir, "cp-old-resume.json"),
		applyLog,
	} {
		if _, err := os.Stat(kept); err != nil {
			t.Fatalf("protected/retained file %s must NOT be deleted: %v", kept, err)
		}
	}
}
