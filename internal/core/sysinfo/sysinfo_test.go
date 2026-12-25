//go:build windows

package sysinfo

import (
	"path/filepath"
	"strings"
	"testing"
)

func TestReadSystemThemeAndDiskSpaceWithChineseSpacePath(t *testing.T) {
	theme := ReadSystemTheme()
	if theme.AccentAvailable {
		if !strings.HasPrefix(theme.AccentHex, "#") || len(theme.AccentHex) != 7 {
			t.Fatalf("expected #RRGGBB accent hex when AccentAvailable=true, got %q", theme.AccentHex)
		}
	} else {
		if theme.AccentSource != "未读到" {
			t.Fatalf("expected honest '未读到' when AccentAvailable=false, got %q", theme.AccentSource)
		}
	}

	nonExistentSub := filepath.Join(t.TempDir(), "尚未创建 的 中文工程目录", "子目录 A")
	ds, err := QueryDiskSpace(nonExistentSub)
	if err != nil {
		t.Fatalf("QueryDiskSpace failed on non-existent Chinese+space path: %v", err)
	}
	if ds.TotalBytes == 0 || ds.FreeBytes == 0 {
		t.Fatalf("expected positive disk space values on Windows, got %+v", ds)
	}
}
