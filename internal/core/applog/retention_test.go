package applog

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestManagedSegmentsPreserveUnrelatedFilesAndActiveHandle(t *testing.T) {
	dir := t.TempDir()
	now := time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC)
	l, err := New(Config{LogDir: dir, NowFunc: func() time.Time { return now }, MaxSizeBytes: 256})
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	other := []string{"user.log", "notes.txt", "omniforge-2026-02-30.log", "omniforge-2026-01-01.000.log", "omniforge-2026-01-01.copy.log"}
	for _, name := range other {
		if err := os.WriteFile(filepath.Join(dir, name), []byte("other"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	for i := 0; i < MaxLogSegments+5; i++ {
		l.Info("test", "rotation", strings.Repeat("x", 250))
	}
	if count := len(l.RecentLogFiles()); count != MaxLogSegments {
		t.Fatalf("retained %d segments", count)
	}
	active := filepath.Join(dir, "omniforge-2026-01-01.log")
	if !l.IsActiveFile(active) {
		t.Fatal("active handle not recognized")
	}
	if err := l.ResetLogFiles(); err != nil {
		t.Fatal(err)
	}
	for _, name := range other {
		data, err := os.ReadFile(filepath.Join(dir, name))
		if err != nil || string(data) != "other" {
			t.Fatalf("unexpected reset of %s", name)
		}
	}
	l.Info("test", "Authorization: Bearer sample-value", "token=sample-value&ok=visible password=\"sample-value\"")
	data, err := os.ReadFile(active)
	if err != nil || strings.Contains(string(data), "sample-value") || !strings.Contains(string(data), "ok=visible") {
		t.Fatalf("redaction failed: %q %v", data, err)
	}
}

func TestLogRedaction(t *testing.T) {
	for _, line := range []string{"Authorization: Basic sample-value", "Bearer sample-value", "{\"api_key\":\"sample-value\"}", "access_token=sample-value&x=1", "password='sample-value with spaces'"} {
		if out := RedactCredentials(line); strings.Contains(out, "sample-value") || !strings.Contains(out, "<REDACTED>") {
			t.Errorf("redaction failed: %q", out)
		}
	}
}

func TestChangingLogDirectoryPrunesExistingSegments(t *testing.T) {
	next := t.TempDir()
	for i := 1; i <= MaxLogSegments; i++ {
		path := filepath.Join(next, fmt.Sprintf("omniforge-2025-01-01.%03d.log", i))
		if err := os.WriteFile(path, []byte("old"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	l, err := New(Config{LogDir: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	if err := l.UpdateConfig(next, LevelInfo, 256); err != nil {
		t.Fatal(err)
	}
	if count := len(l.RecentLogFiles()); count != MaxLogSegments {
		t.Fatalf("after switching directories: %d", count)
	}
}
