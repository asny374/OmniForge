package app

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"omniforge/internal/core/checkpoint"
)

func TestActiveCaptureRecognizesFileAliases(t *testing.T) {
	dir := t.TempDir()
	original := filepath.Join(dir, "logcat-active-20250101-010101.123-333.log")
	alias := filepath.Join(dir, "capture-alias.log")
	if err := os.WriteFile(original, []byte("active"), 0o600); err != nil {
		t.Fatal(err)
	}
	// Exercise a second spelling of the same file even without Windows 8.3 names.
	if err := os.Link(original, alias); err != nil {
		t.Fatal(err)
	}
	svc := &Service{devLog: newDeviceLogManager()}
	svc.devLog.capturing = true
	svc.devLog.sourceFile = alias
	if !svc.activeCapture(original) {
		t.Fatal("cleanup did not recognize the active file through an alias")
	}
	svc.devLog.capturing = false
	if svc.activeCapture(original) {
		t.Fatal("stopped capture is still protected as active")
	}
}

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

	oldDevLog := filepath.Join(dataRoot, "device-logs", "logcat-device-20250101-021314.001-1222.log")
	freshDevLog := filepath.Join(dataRoot, "device-logs", "logcat-device-20250102-031415.001-4422.log")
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

	userFiles := []string{
		filepath.Join(dataRoot, "logs", "notes.txt"),
		filepath.Join(dataRoot, "logs", "other.log"),
		filepath.Join(dataRoot, "device-logs", "user.log"),
		filepath.Join(dataRoot, "device-logs", "logcat-personal-20250230-010101.123-100.log"),
		filepath.Join(dataRoot, "device-logs", "logcat-personal-20250228-256199.123-101.log"),
		filepath.Join(dataRoot, "device-logs", "custom", "important.txt"),
	}
	for _, path := range userFiles {
		writeFileWithTime(path, "keep", oldTime)
	}
	activeCapture := filepath.Join(dataRoot, "device-logs", "logcat-active-20250101-010101.123-333.log")
	writeFileWithTime(activeCapture, "active", oldTime.Add(-time.Hour))
	svc.devLog.mu.Lock()
	svc.devLog.capturing = true
	svc.devLog.sourceFile = activeCapture
	svc.devLog.mu.Unlock()

	usage := svc.inspectSimpleDirBucket("device_logs", "test", filepath.Join(dataRoot, "device-logs"), time.Now().AddDate(0, 0, -7), 1, "", false)
	if usage.FileCount != 3 || usage.SizeBytes != int64(len("old-dev-logfresh-dev-logactive")) || usage.CleanableFiles != 1 {
		t.Fatalf("unexpected device log counts: %+v", usage)
	}
	// Run cleanup keeping 7 days and 1 latest item per simple bucket
	res := svc.RunDataCleanup(7, 1)
	if !res.OK {
		t.Fatalf("RunDataCleanup failed: %+v", res.Error)
	}
	if res.Data.RemovedCount < 4 || res.Data.FreedBytes == 0 {
		t.Fatalf("expected expired files cleaned, got %+v", res.Data)
	}

	for _, path := range userFiles {
		if data, err := os.ReadFile(path); err != nil || string(data) != "keep" {
			t.Fatalf("modified unrelated data %s", path)
		}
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
		activeCapture,
		filepath.Join(dataRoot, checkpointsDir, "cp-old-resume.json"),
		applyLog,
	} {
		if _, err := os.Stat(kept); err != nil {
			t.Fatalf("protected/retained file %s must NOT be deleted: %v", kept, err)
		}
	}
}
