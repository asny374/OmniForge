package app

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"

	"omniforge/internal/core/propedit"
)

func TestExportPropHistoryDoesNotOverwriteOrIncludeFullText(t *testing.T) {
	path := filepath.Join(t.TempDir(), "属性 修改记录.json")
	snapshot := propedit.Snapshot{
		Path:       "build.prop",
		Properties: []propedit.Property{{Key: "ro.other", Value: "untouched value"}},
		History:    []propedit.Revision{{ID: 1, Edit: &propedit.Edit{Key: "ro.updated", Value: "new"}}},
	}
	if err := writePropExport(path, snapshot); err != nil {
		t.Fatal(err)
	}
	before, err := os.ReadFile(path)
	if err != nil || !bytes.Contains(before, []byte("ro.updated")) || bytes.Contains(before, []byte("untouched value")) {
		t.Fatalf("unexpected export: %s, %v", before, err)
	}
	if err := writePropExport(path, propedit.Snapshot{Path: "other.prop"}); err == nil {
		t.Fatal("export overwrote an existing file")
	}
	after, err := os.ReadFile(path)
	if err != nil || !bytes.Equal(before, after) {
		t.Fatal("original export changed")
	}
}
