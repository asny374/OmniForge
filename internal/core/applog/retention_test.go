package applog

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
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
	for _, line := range []string{
		"Authorization: Basic sample-value", "Bearer sample-value", "{\"api_key\":\"sample-value\"}",
		"access_token=sample-value&x=1", "password='sample-value with spaces'",
		`{"password":"escaped \"sample-value"}`, "Cookie: sid=abc; refresh=sample-value",
		"Set-Cookie: sid=sample-value; Secure", "client_secret=sample-value",
		`--password "sample-value with spaces"`, `["--token" "sample-value"]`,
		"password=\"truncated sample-value\r\n",
	} {
		if out := RedactCredentials(line); strings.Contains(out, "sample-value") || !strings.Contains(out, "<REDACTED>") {
			t.Errorf("redaction failed: %q", out)
		}
	}
}

func TestSharedLogDirectoryKeepsWritersSeparate(t *testing.T) {
	dir := t.TempDir()
	const limit = 512
	open := func() *Logger {
		l, err := New(Config{LogDir: dir, MaxSizeBytes: limit})
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = l.Close() })
		return l
	}
	a, b := open(), open()
	b.Info("test", "keep-other-writer", "")
	other := b.file.Name()
	for i := 0; i < MaxLogSegments+5; i++ {
		a.Info("test", "rotate", strings.Repeat("a", 300))
	}
	files := a.RecentLogFiles()
	if len(files) != MaxLogSegments {
		t.Fatalf("retained %d files", len(files))
	}
	for _, path := range files {
		info, err := LogFileInfo(path)
		if err != nil {
			t.Fatal(err)
		}
		if info.Size() > limit {
			t.Fatalf("overgrown segment %s: %d", path, info.Size())
		}
	}
	b.Info("test", "still-attached", "")
	data, err := os.ReadFile(other)
	if err != nil || !strings.Contains(string(data), "keep-other-writer") || !strings.Contains(string(data), "still-attached") {
		t.Fatalf("other writer lost its active segment: %v", err)
	}
}

func TestLogDirectoryRejectsRedirection(t *testing.T) {
	base := t.TempDir()
	dir := filepath.Join(base, "real")
	redirect := filepath.Join(base, "alias")
	if err := os.MkdirAll(filepath.Join(dir, "logs"), 0755); err != nil {
		t.Fatal(err)
	}
	if runtime.GOOS == "windows" {
		if output, err := exec.Command("cmd.exe", "/d", "/c", "mklink", "/J", redirect, dir).CombinedOutput(); err != nil {
			t.Fatalf("junction: %s: %v", output, err)
		}
	} else if err := os.Symlink(dir, redirect); err != nil {
		t.Fatal(err)
	}
	initial := t.TempDir()
	l, err := New(Config{LogDir: initial})
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	for _, path := range []string{redirect, filepath.Join(redirect, "logs")} {
		if l.UpdateConfig(path, LevelInfo, 1024) == nil || l.LogDir() != initial {
			t.Fatalf("accepted redirect %s", path)
		}
		if other, e := New(Config{LogDir: path}); e == nil {
			other.Close()
			t.Fatalf("opened redirect %s", path)
		}
	}
}

func TestLogWriterStartupDuringRotation(t *testing.T) {
	// Keep all 24 records below the retention cap so every marker must
	// appear exactly once, even if one writer opens during a rename.
	dir := t.TempDir()
	var wg sync.WaitGroup
	for n := 0; n < 4; n++ {
		l, err := New(Config{LogDir: dir, MaxSizeBytes: 512})
		if err != nil {
			wg.Wait()
			t.Fatal(err)
		}
		wg.Add(1)
		go func() {
			defer wg.Done()
			defer l.Close()
			for j := 0; j < 6; j++ {
				l.Info("test", fmt.Sprintf("record-%d-%d", n, j), strings.Repeat("x", 300))
			}
		}()
	}
	wg.Wait()
	files, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	var combined strings.Builder
	for _, file := range files {
		path := filepath.Join(dir, file.Name())
		data, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		combined.Write(data)
		// Every writer should have relinquished its lease after Close.
		if err := RemoveInactiveLog(path); err != nil {
			t.Fatal(err)
		}
	}
	all := combined.String()
	for n := 0; n < 4; n++ {
		for j := 0; j < 6; j++ {
			marker := fmt.Sprintf("record-%d-%d", n, j)
			if strings.Count(all, marker) != 1 {
				t.Fatalf("missing or duplicate %s", marker)
			}
		}
	}
	if runtime.GOOS == "windows" {
		// Windows can still report delete-pending entries after all
		// RemoveInactiveLog calls succeeded. Wait only for the empty
		// directory to go away, never retry a lease or record check.
		deadline := time.Now().Add(time.Second)
		for {
			err := os.Remove(dir)
			if err == nil {
				break
			}
			if time.Now().After(deadline) {
				t.Fatal(err)
			}
			time.Sleep(10 * time.Millisecond)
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
