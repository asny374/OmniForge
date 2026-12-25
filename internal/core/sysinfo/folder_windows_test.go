package sysinfo

import (
	"os"
	"path/filepath"
	"testing"

	"omniforge/internal/core/apperr"
)

func TestOpenExistingFolderRejectsMissingDirectoriesAndFiles(t *testing.T) {
	dir := t.TempDir()
	missing := filepath.Join(dir, "已经清理的 中文工程", "分区内容")
	file := filepath.Join(dir, "普通 文件.txt")
	if err := os.WriteFile(file, nil, 0644); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{missing, file, ""} {
		err := OpenExistingFolderInExplorer(path)
		if err == nil || apperr.AsError(err).Code != apperr.CodeInvalidPath {
			t.Errorf("expected an invalid path error for %q, got %v", path, err)
		}
	}
	if _, err := os.Stat(filepath.Dir(missing)); !os.IsNotExist(err) {
		t.Fatalf("opening a missing result unexpectedly recreated it: %v", err)
	}
}
