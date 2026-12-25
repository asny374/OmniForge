//go:build windows

package sysinfo

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"golang.org/x/sys/windows"
)

func getShortPathNameForTest(p string) (string, error) {
	src, err := windows.UTF16PtrFromString(p)
	if err != nil {
		return "", err
	}
	buf := make([]uint16, max(len(p)+64, 260))
	n, err := windows.GetShortPathName(src, &buf[0], uint32(len(buf)))
	if err != nil || n == 0 {
		return "", err
	}
	if int(n) >= len(buf) {
		buf = make([]uint16, n+1)
		n, err = windows.GetShortPathName(src, &buf[0], uint32(len(buf)))
		if err != nil || n == 0 {
			return "", err
		}
	}
	return windows.UTF16ToString(buf[:n]), nil
}

func TestExpandLongPathExistingAndNonExistentTail(t *testing.T) {
	if ExpandLongPath("") != "" {
		t.Fatalf("expected empty string to remain empty")
	}
	if got := ExpandLongPath("relative\\nested\\..\\dir"); got != filepath.Clean("relative\\dir") {
		t.Fatalf("relative path altered unexpectedly: %q", got)
	}

	root := t.TempDir()
	longDir := filepath.Join(root, "Long Folder Name With Spaces")
	if err := os.MkdirAll(longDir, 0o755); err != nil {
		t.Fatal(err)
	}

	expectedLong := ExpandLongPath(longDir)
	shortDir, err := getShortPathNameForTest(longDir)
	if err != nil {
		t.Fatalf("GetShortPathName failed: %v", err)
	}

	if got := ExpandLongPath(shortDir); !strings.EqualFold(got, expectedLong) {
		t.Fatalf("ExpandLongPath(%q) = %q, want %q", shortDir, got, expectedLong)
	}

	// Verify non-existent trailing segments are preserved after expanding the existing ancestor.
	nonExistentFromShort := filepath.Join(shortDir, "future_sub", "leaf_dir")
	wantNonExistent := filepath.Join(expectedLong, "future_sub", "leaf_dir")
	if got := ExpandLongPath(nonExistentFromShort); !strings.EqualFold(got, wantNonExistent) {
		t.Fatalf("ExpandLongPath(%q) = %q, want %q", nonExistentFromShort, got, wantNonExistent)
	}
}
