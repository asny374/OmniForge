package debloat

import (
	"archive/zip"
	"context"
	"io"
	"path/filepath"
	"strings"
	"testing"

	"omniforge/internal/core/apperr"
)

func TestBuildModuleZIPRejectsShellInjectionAndQuotesSafely(t *testing.T) {
	scan := ScanResult{WorkTree: t.TempDir(), Partition: "system"}

	badPaths := []string{
		"/system/app/$(id)",
		"/system/app/`reboot`",
		"/system/app/foo\"bar",
		"/system/app/foo'bar",
		"/system/app/foo\nrm -rf /",
		"/system/app/foo;id",
		"/system/app/foo\\bar",
		"/system/app/../etc",
	}
	for _, p := range badPaths {
		outZip := filepath.Join(t.TempDir(), "mod.zip")
		_, err := BuildModuleZIP(context.Background(), scan, []AppItem{
			{RelPath: "app/Bad", SystemMountPath: p, SizeBytes: 128},
		}, outZip)
		if err == nil || apperr.AsError(err).Code != apperr.CodeInvalidPath {
			t.Fatalf("expected CodeInvalidPath for dangerous SystemMountPath %q, got %v", p, err)
		}
	}

	// Valid path must produce single-quoted REPLACE block in customize.sh.
	goodZip := filepath.Join(t.TempDir(), "good-mod.zip")
	_, err := BuildModuleZIP(context.Background(), scan, []AppItem{
		{RelPath: "priv-app/BloatApp", SystemMountPath: "/system/priv-app/BloatApp", SizeBytes: 256},
	}, goodZip)
	if err != nil {
		t.Fatalf("BuildModuleZIP valid failed: %v", err)
	}
	zr, err := zip.OpenReader(goodZip)
	if err != nil {
		t.Fatal(err)
	}
	defer zr.Close()
	for _, f := range zr.File {
		if f.Name == "customize.sh" {
			rc, _ := f.Open()
			body, _ := io.ReadAll(rc)
			_ = rc.Close()
			if !strings.Contains(string(body), "REPLACE='\n/system/priv-app/BloatApp\n'") {
				t.Fatalf("expected single-quoted REPLACE in customize.sh, got:\n%s", string(body))
			}
			return
		}
	}
	t.Fatal("customize.sh not found in generated module zip")
}
