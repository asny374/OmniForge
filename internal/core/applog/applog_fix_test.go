package applog

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestLoggerClosePreventsReopenAndUpdateConfigRollback(t *testing.T) {
	dir1 := filepath.Join(t.TempDir(), "logs1")
	fixedNow := time.Date(2026, 12, 21, 10, 0, 0, 0, time.UTC)
	l, err := New(Config{
		LogDir:   dir1,
		MinLevel: LevelInfo,
		NowFunc:  func() time.Time { return fixedNow },
	})
	if err != nil {
		t.Fatal(err)
	}

	// UpdateConfig targeting a regular file as logDir must fail AND leave old config intact.
	blockerFile := filepath.Join(t.TempDir(), "not-a-dir")
	if err := os.WriteFile(blockerFile, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := l.UpdateConfig(blockerFile, LevelDebug, 1024); err == nil {
		t.Fatal("expected UpdateConfig to fail when logDir is a regular file")
	}
	if l.LogDir() != dir1 || l.MinLevel() != LevelInfo {
		t.Fatalf("expected UpdateConfig failure to roll back state, got dir=%q level=%s", l.LogDir(), l.MinLevel())
	}
	l.Info("test", "still works after rollback", "")

	// Close must prevent any subsequent Log() from reopening/recreating files on disk.
	if err := l.Close(); err != nil {
		t.Fatal(err)
	}
	activeFile := filepath.Join(dir1, "omniforge-2026-12-21.log")
	if err := os.Remove(activeFile); err != nil {
		t.Fatal(err)
	}
	l.Info("test", "after close", "")
	if _, err := os.Stat(activeFile); !os.IsNotExist(err) {
		t.Fatalf("expected closed logger not to reopen/recreate log file, stat err=%v", err)
	}
}

func TestRotateBySizeNeverTruncatesOnRenameFailure(t *testing.T) {
	dir := t.TempDir()
	fixedNow := time.Date(2026, 12, 21, 10, 0, 0, 0, time.UTC)
	l, err := New(Config{
		LogDir:       dir,
		MinLevel:     LevelInfo,
		MaxSizeBytes: 64,
		NowFunc:      func() time.Time { return fixedNow },
	})
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()

	l.Info("tag", "FIRST_LINE_MUST_SURVIVE_ROTATION_FAILURE", "")
	activePath := filepath.Join(dir, "omniforge-2026-12-21.log")

	// Hold an open handle on Windows so os.Rename(activePath, archivedPath) fails with sharing violation.
	locker, err := os.Open(activePath)
	if err != nil {
		t.Fatal(err)
	}
	defer locker.Close()

	l.Info("tag", "SECOND_LINE_TRIGGERS_ROTATION_OVER_64_BYTES_THRESHOLD", "")

	data, err := os.ReadFile(activePath)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(data), "FIRST_LINE_MUST_SURVIVE_ROTATION_FAILURE") {
		// On platforms where rename succeeds despite open fd (Unix), verify it's in the archive.
		arch, aErr := os.ReadFile(filepath.Join(dir, "omniforge-2026-12-21.001.log"))
		if aErr != nil || !strings.Contains(string(arch), "FIRST_LINE_MUST_SURVIVE_ROTATION_FAILURE") {
			t.Fatalf("first log line was lost/truncated! active=%q", string(data))
		}
	}
}
