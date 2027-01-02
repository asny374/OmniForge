package app

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"omniforge/internal/core/checkpoint"
	"omniforge/internal/core/porting"
	"omniforge/internal/core/taskqueue"
)

// 2.3: When persistBoard Save fails, RunPortingBoard must fail (never report succeeded) and never leave Running=true on disk.
func TestBatch2_3_PersistBoardSaveFailureReportsErrorAndNoStaleRunning(t *testing.T) {
	svc, err := NewService(t.TempDir())
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}
	defer svc.Shutdown(context.Background())

	wt := t.TempDir()
	b := svc.CreatePortingBoard("b23-savefail", "blank").Data
	b.Cards = []porting.Card{{
		ID:      "sel1",
		Type:    porting.CardModifySELinux,
		Column:  porting.ColModify,
		Title:   "SELinux",
		Enabled: true,
		Config:  map[string]any{"targetRoot": wt, "permissive": true},
	}}
	if sRes := svc.SavePortingBoard(b); !sRes.OK {
		t.Fatalf("SavePortingBoard: %+v", sRes.Error)
	}

	// Make the board JSON file read-only so portingStore.Save's rename/overwrite fails on Windows!
	boardFile := filepath.Join(svc.dataRoot, "porting-boards", b.ID+".json")
	if err := os.Chmod(boardFile, 0o444); err != nil {
		t.Fatalf("chmod read-only: %v", err)
	}
	t.Cleanup(func() { _ = os.Chmod(boardFile, 0o644) })
	// Also make a read-only handle open on boardFile so Windows rename cannot replace it.
	lockF, err := os.Open(boardFile)
	if err != nil {
		t.Fatalf("open boardFile: %v", err)
	}
	defer lockF.Close()

	runRes := svc.RunPortingBoard(b.ID, "")
	if !runRes.OK {
		t.Fatalf("RunPortingBoard submit failed: %+v", runRes.Error)
	}
	snap := waitTaskTerminal(t, svc, runRes.Data, 10*time.Second)
	if snap.Status != taskqueue.StatusFailed {
		t.Fatalf("expected task to FAIL when persistBoard Save fails, got status=%s", snap.Status)
	}

	// Reload board from disk: Running MUST NOT be left true.
	loaded, gErr := svc.portingStore.Get(b.ID)
	if gErr != nil {
		t.Fatalf("reload board: %v", gErr)
	}
	if loaded.RunState != nil && loaded.RunState.Running {
		t.Fatal("disk board was left with Running=true after persistBoard Save failure")
	}
}

// 2.4: Debloat remove card must abort deletion and fail when RecordBeforeWrite snapshot fails.
func TestBatch2_4_DebloatRemoveAbortsWhenSnapshotRecordFails(t *testing.T) {
	svc, err := NewService(t.TempDir())
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}
	defer svc.Shutdown(context.Background())

	wt := t.TempDir()
	appDir := filepath.Join(wt, "app", "TargetApp")
	_ = os.MkdirAll(appDir, 0o755)
	apkPath := filepath.Join(appDir, "TargetApp.apk")
	_ = os.WriteFile(apkPath, []byte("precious-apk"), 0o644)

	b := svc.CreatePortingBoard("b24-snapfail", "blank").Data
	b.Cards = []porting.Card{{
		ID:      "deb1",
		Type:    porting.CardModifyDebloat,
		Column:  porting.ColModify,
		Title:   "Debloat",
		Enabled: true,
		Config: map[string]any{
			"workTree": wt,
			"mode":     "remove",
			"targets":  []any{"app/TargetApp"},
		},
	}}
	if sRes := svc.SavePortingBoard(b); !sRes.OK {
		t.Fatalf("SavePortingBoard: %+v", sRes.Error)
	}

	// Block snapshot creation by placing a regular file where the board's snapshot directory would be created!
	boardSnapBlocker := filepath.Join(svc.dataRoot, internalDataDir, "porting-snapshots", b.ID)
	_ = os.RemoveAll(boardSnapBlocker)
	if err := os.WriteFile(boardSnapBlocker, []byte("blocker"), 0o644); err != nil {
		t.Fatalf("create blocker file: %v", err)
	}

	runRes := svc.RunPortingBoard(b.ID, "")
	if !runRes.OK {
		t.Fatalf("RunPortingBoard submit failed: %+v", runRes.Error)
	}
	snap := waitTaskTerminal(t, svc, runRes.Data, 10*time.Second)
	if snap.Status != taskqueue.StatusFailed {
		t.Fatalf("expected Debloat remove card to FAIL when RecordBeforeWrite fails, got status=%s", snap.Status)
	}
	// The target APK MUST NOT have been deleted!
	if got, err := os.ReadFile(apkPath); err != nil || string(got) != "precious-apk" {
		t.Fatalf("TargetApp.apk was deleted despite snapshot failure! err=%v got=%q", err, string(got))
	}
}

// 2.5: Newly created running checkpoints must be registered active and protected against deletion until finished.
func TestBatch2_5_ActiveRunningCheckpointCannotBeDeleted(t *testing.T) {
	svc, err := NewService(t.TempDir())
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}
	defer svc.Shutdown(context.Background())

	// Use a scheme that waits for a release file so we have a deterministic active checkpoint window.
	gateFile := filepath.Join(t.TempDir(), "release.gate")
	yamlText := fmt.Sprintf(`schema_version: 1
meta:
  name: b25-hold
  author: test
  description: wait for gate
applies_to:
  package_features: []
  models: []
  version_range: ""
overrides:
  layer_name: b25-hold
pipeline:
  - step: run_command
    params:
      cmd: "powershell.exe"
      args:
        - "-NoProfile"
        - "-Command"
        - "while (-not (Test-Path '%s')) { Start-Sleep -Milliseconds 50 }"
`, filepath.ToSlash(gateFile))
	sRes := svc.SaveUserSchemeYAML("", yamlText)
	if !sRes.OK {
		t.Fatalf("SaveUserSchemeYAML: %+v", sRes.Error)
	}

	runRes := svc.RunSchemePipeline(SchemeRunRequest{
		SchemeID:              sRes.Data.ID,
		OutputRoot:            t.TempDir(),
		ConfirmRunCommand:     true,
		ApprovedCommandHashes: inspectApprovedCmdHashes(t, svc, sRes.Data.ID, ""),
	})
	if !runRes.OK {
		t.Fatalf("RunSchemePipeline: %+v", runRes.Error)
	}

	// Poll until the newly created checkpoint appears in ListTaskCheckpoints.
	var activeCPID string
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		list := svc.ListTaskCheckpoints()
		if list.OK && len(list.Data) > 0 {
			activeCPID = list.Data[0].ID
			break
		}
		time.Sleep(30 * time.Millisecond)
	}
	if activeCPID == "" {
		_ = os.WriteFile(gateFile, []byte("go"), 0o644)
		t.Fatal("timed out waiting for running scheme checkpoint to be created")
	}

	// Attempt to delete while running -> MUST be rejected!
	delRunning := svc.DeleteTaskCheckpoint(activeCPID)
	if delRunning.OK {
		_ = os.WriteFile(gateFile, []byte("go"), 0o644)
		t.Fatal("expected DeleteTaskCheckpoint to reject active running checkpoint")
	}

	// Release the scheme task and wait for completion.
	_ = os.WriteFile(gateFile, []byte("go"), 0o644)
	snap := waitTaskTerminal(t, svc, runRes.Data, 45*time.Second)
	if snap.Status != taskqueue.StatusSucceeded {
		t.Fatalf("scheme run failed: %+v", snap.PublicError)
	}

	// Now deletion MUST succeed!
	delDone := svc.DeleteTaskCheckpoint(activeCPID)
	if !delDone.OK || !delDone.Data {
		t.Fatalf("expected DeleteTaskCheckpoint to succeed after run completion: %+v", delDone.Error)
	}
}

// 2.6: Resume must re-run a directory step when files inside the directory are missing/truncated, not skip merely because non-empty.
func TestBatch2_6_ResumeDetectsIncompleteDirectoryArtifact(t *testing.T) {
	dir := t.TempDir()
	f1 := filepath.Join(dir, "build.prop")
	f2 := filepath.Join(dir, "sub", "app.apk")
	_ = os.MkdirAll(filepath.Dir(f2), 0o755)
	_ = os.WriteFile(f1, []byte("ro.build.id=OK\n"), 0o644)
	_ = os.WriteFile(f2, []byte("apk-contents-123456"), 0o644)

	totalBytes, digest, ok := dirInventoryDigest(dir)
	if !ok || totalBytes == 0 || digest == "" {
		t.Fatalf("dirInventoryDigest failed: bytes=%d digest=%q ok=%v", totalBytes, digest, ok)
	}
	sha := "dir:" + digest

	// Intact directory passes.
	if !schemeArtifactIntact(dir, totalBytes, sha) {
		t.Fatal("expected intact directory artifact to pass schemeArtifactIntact")
	}
	// Directory without recorded inventory digest MUST NOT be blindly skipped!
	if schemeArtifactIntact(dir, 0, "") {
		t.Fatal("directory without completion inventory digest must not pass schemeArtifactIntact")
	}

	// Delete one file (directory is still non-empty!) -> MUST be detected as incomplete and demoted!
	_ = os.Remove(f2)
	if schemeArtifactIntact(dir, totalBytes, sha) {
		t.Fatal("truncated/partial directory (missing file) falsely passed schemeArtifactIntact")
	}

	steps := []checkpoint.StepRecord{
		{Key: "step-01-unpack_image", Status: checkpoint.StepCompleted, OutputPath: dir, BytesWritten: totalBytes, SHA256: sha},
		{Key: "step-02-edit_prop", Status: checkpoint.StepCompleted, OutputPath: f1},
	}
	verified := resolveVerifiedSchemeSteps(steps, true)
	if _, skipped := verified["step-01-unpack_image"]; skipped {
		t.Fatal("incomplete directory step should NOT be skipped on resume")
	}
	if _, skipped := verified["step-02-edit_prop"]; skipped {
		t.Fatal("downstream step after invalidated directory step should also be demoted")
	}
}

// 2.10: Atomic reserveUniqueFilePath and allocateUniqueDir must never collide under concurrent calls.
func TestBatch2_10_AtomicUniqueAllocationNoTOCTOU(t *testing.T) {
	outDir := t.TempDir()
	const n = 24

	var wg sync.WaitGroup
	fileCh := make(chan string, n)
	dirCh := make(chan string, n)
	errCh := make(chan error, n*2)

	for i := 0; i < n; i++ {
		wg.Add(2)
		go func() {
			defer wg.Done()
			p, err := reserveUniqueFilePath(outDir, "boot-signed", ".img")
			if err != nil {
				errCh <- err
				return
			}
			fileCh <- p
		}()
		go func() {
			defer wg.Done()
			d, err := allocateUniqueDir(outDir, "fastboot-pkg")
			if err != nil {
				errCh <- err
				return
			}
			dirCh <- d
		}()
	}
	wg.Wait()
	close(fileCh)
	close(dirCh)
	close(errCh)

	for err := range errCh {
		t.Fatalf("atomic allocation failed: %v", err)
	}
	seenFiles := map[string]bool{}
	for p := range fileCh {
		k := pathIdentity(p)
		if seenFiles[k] {
			t.Fatalf("duplicate file path allocated: %s", p)
		}
		seenFiles[k] = true
	}
	if len(seenFiles) != n {
		t.Fatalf("got %d unique files, want %d", len(seenFiles), n)
	}

	seenDirs := map[string]bool{}
	for d := range dirCh {
		k := pathIdentity(d)
		if seenDirs[k] {
			t.Fatalf("duplicate dir path allocated: %s", d)
		}
		seenDirs[k] = true
	}
	if len(seenDirs) != n {
		t.Fatalf("got %d unique dirs, want %d", len(seenDirs), n)
	}
}
