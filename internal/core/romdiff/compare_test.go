package romdiff

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
)

func TestCompareDanglingLinks(t *testing.T) {
	a, b := t.TempDir(), t.TempDir()
	if err := os.Symlink("missing-a", filepath.Join(a, "link")); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}
	if err := os.Symlink("missing-b", filepath.Join(b, "link")); err != nil {
		t.Fatal(err)
	}
	report, err := Compare(context.Background(), "directory", a, b, "", nil)
	if err != nil {
		t.Fatal(err)
	}
	if report.Modified != 1 || len(report.Entries) != 1 || report.Entries[0].Before.Target != "missing-a" || report.Entries[0].After.Target != "missing-b" {
		t.Fatalf("unexpected result %+v", report)
	}
}

func TestCancelWhileReading(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "测试 文件"), make([]byte, 1<<20), 0600); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	_, err := Compare(ctx, "directory", dir, dir, "", func(p float64, _ string) {
		if p > 0 {
			cancel()
		}
	})
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("expected cancellation, got %v", err)
	}
}
