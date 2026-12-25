package core_test

import (
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestCoreZeroGUIDependency enforces Spec Section 0, Section 2, and Section 12:
// "核心库零 GUI 依赖，界面只是可替换的壳" / "核心库不得引用 GUI 代码".
func TestCoreZeroGUIDependency(t *testing.T) {
	coreRoot := "."
	fset := token.NewFileSet()
	fileCount := 0

	err := filepath.WalkDir(coreRoot, func(path string, d os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			return nil
		}
		if !strings.HasSuffix(path, ".go") {
			return nil
		}
		fileCount++
		f, parseErr := parser.ParseFile(fset, path, nil, parser.ImportsOnly)
		if parseErr != nil {
			t.Errorf("failed to parse %s: %v", path, parseErr)
			return nil
		}
		for _, imp := range f.Imports {
			impPath := strings.Trim(imp.Path.Value, `"`)
			lower := strings.ToLower(impPath)
			if strings.Contains(lower, "wails") ||
				strings.Contains(lower, "webview") ||
				strings.HasPrefix(lower, "omniforge/internal/app") ||
				strings.HasPrefix(lower, "omniforge/frontend") {
				t.Errorf("forbidden GUI/app dependency in core file %s: imports %q", path, impPath)
			}
		}
		return nil
	})
	if err != nil {
		t.Fatalf("failed walking core directory: %v", err)
	}
	if fileCount == 0 {
		t.Fatal("expected at least one .go file in internal/core")
	}
}
