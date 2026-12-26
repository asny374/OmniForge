package updater

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestTwoPhaseRecoveryPreservesBackupsUntilGUIConfirms(t *testing.T) {
	tmp := t.TempDir()
	installDir := filepath.Join(tmp, "app")
	dataRoot := filepath.Join(installDir, "OmniForge_Data")
	stagingDir := filepath.Join(dataRoot, ".internal", "update_staging")
	backupDir := filepath.Join(stagingDir, "backup")
	cfgBackupDir := ConfigBackupPath(dataRoot)
	for _, d := range []string{installDir, stagingDir, backupDir, cfgBackupDir} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	oldExe := filepath.Join(installDir, "OmniForge.exe.old")
	if err := os.WriteFile(oldExe, []byte("old-binary"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := WriteUpdateState(StateFilePath(stagingDir), UpdateState{
		Phase:           PhasePendingConfirm,
		FromVersion:     "1.5.0",
		TargetVersion:   "1.5.2",
		TargetTag:       "v1.5.2",
		InstallDir:      installDir,
		DataRoot:        dataRoot,
		StagingDir:      stagingDir,
		BackupDir:       backupDir,
		ConfigBackupDir: cfgBackupDir,
	}); err != nil {
		t.Fatal(err)
	}

	// Phase 1 (before GUI starts): must NOT confirm or delete .old / backups yet.
	rep1, err := RecoverInterruptedOnStartup(installDir, dataRoot, "1.5.2")
	if err != nil {
		t.Fatalf("RecoverInterruptedOnStartup err: %v", err)
	}
	if rep1.Action != "" {
		t.Fatalf("expected empty action before GUI startup, got %+v", rep1)
	}
	if _, err := os.Stat(oldExe); err != nil {
		t.Fatalf("OmniForge.exe.old must still exist until ConfirmUpdateIfReady runs: %v", err)
	}

	// Phase 2 (after GUI starts): confirms and cleans backups.
	rep2, err := ConfirmUpdateIfReady(installDir, dataRoot, "1.5.2")
	if err != nil {
		t.Fatalf("ConfirmUpdateIfReady err: %v", err)
	}
	if rep2.Action != "confirmed" {
		t.Fatalf("expected confirmed action, got %+v", rep2)
	}
	if _, err := os.Stat(oldExe); !os.IsNotExist(err) {
		t.Fatalf("expected OmniForge.exe.old to be cleaned after confirmation")
	}
}

func TestRecoverInterruptedLogsOriginalPhase(t *testing.T) {
	tmp := t.TempDir()
	installDir := filepath.Join(tmp, "app")
	dataRoot := filepath.Join(installDir, "OmniForge_Data")
	stagingDir := filepath.Join(dataRoot, ".internal", "update_staging")
	if err := os.MkdirAll(stagingDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := WriteUpdateState(StateFilePath(stagingDir), UpdateState{
		Phase:         PhaseReplaced,
		FromVersion:   "1.5.0",
		TargetVersion: "1.5.2",
		InstallDir:    installDir,
		DataRoot:      dataRoot,
		StagingDir:    stagingDir,
	}); err != nil {
		t.Fatal(err)
	}

	rep, _ := RecoverInterruptedOnStartup(installDir, dataRoot, "1.5.2")
	if rep.Action != "recovered_old" {
		t.Fatalf("expected recovered_old, got %+v", rep)
	}
	if !strings.Contains(rep.LogNote, "phase=replaced") {
		t.Fatalf("expected LogNote to preserve original phase=replaced, got %q", rep.LogNote)
	}
}

func TestFetchAtomEntryForTagDoesNotBorrowPreviousRelease(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/atom+xml")
		_, _ = w.Write([]byte(`<?xml version="1.0" encoding="UTF-8"?>
<feed xmlns="http://www.w3.org/2005/Atom">
  <entry>
    <title>OmniForge v1.5.0</title>
    <updated>2026-12-20T00:00:00Z</updated>
    <link href="https://github.com/asny374/OmniForge/releases/tag/v1.5.0"/>
    <content type="html">Old release notes</content>
  </entry>
</feed>`))
	}))
	defer srv.Close()

	_, ok := fetchAtomEntryForTag(context.Background(), srv.Client(), srv.URL, "1.5.0", "v1.5.2")
	if ok {
		t.Fatalf("fetchAtomEntryForTag should return false when target tag is missing from Atom feed")
	}
}

func TestApplyScriptCachesProcessHandleForExitCode(t *testing.T) {
	script := inPlaceApplyPowerShellScript
	if !strings.Contains(script, "$null = $newProc.Handle") {
		t.Fatalf("apply script must cache $newProc.Handle for PowerShell 5.1 ExitCode reliability")
	}
	if !strings.Contains(script, "$newProc.Refresh()") {
		t.Fatalf("apply script must refresh process state before reading ExitCode")
	}
}
