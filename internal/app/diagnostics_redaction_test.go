package app

import (
	"archive/zip"
	"context"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"

	"omniforge/internal/core/applog"
)

func TestDiagnosticBundlePreviewAndRedaction(t *testing.T) {
	homeDir, err := os.UserHomeDir()
	if err != nil || strings.TrimSpace(homeDir) == "" {
		t.Skip("user home directory unavailable")
	}
	homePlaceholder := "~"
	if runtime.GOOS == "windows" {
		homePlaceholder = "%USERPROFILE%"
	}

	dataRoot := filepath.Join(t.TempDir(), "diag-redact-data")
	svc, err := NewService(dataRoot)
	if err != nil {
		t.Fatalf("NewService failed: %v", err)
	}
	defer svc.Shutdown(context.Background())

	secretHomePath := filepath.Join(homeDir, "Documents", "private-rom.tgz")
	secretProjectPath := filepath.Join(svc.settingsMgr.Get().Paths.ProjectsDir, "sample-project")
	svc.LogFrontendDiagnostic(
		"INFO",
		"diag-test",
		"TestView.ts:1",
		"opening "+secretHomePath,
		"proj="+secretProjectPath+" home="+secretHomePath,
		12,
	)

	filter := applog.Filter{MinLevel: applog.LevelDebug}
	prevResp := svc.PreviewDiagnosticBundle(filter)
	if !prevResp.OK {
		t.Fatalf("PreviewDiagnosticBundle failed: %+v", prevResp.Error)
	}
	if prevResp.Data.EntryCount == 0 || len(prevResp.Data.Files) < 4 {
		t.Fatalf("unexpected diagnostic preview: %+v", prevResp.Data)
	}

	zipPath := filepath.Join(t.TempDir(), "redacted-diag.zip")
	if _, err := svc.BuildDiagnosticBundleZip(zipPath, filter); err != nil {
		t.Fatalf("BuildDiagnosticBundleZip failed: %v", err)
	}

	zr, err := zip.OpenReader(zipPath)
	if err != nil {
		t.Fatalf("open zip: %v", err)
	}
	defer zr.Close()

	actualFiles := make([]string, 0, len(zr.File))
	for _, f := range zr.File {
		actualFiles = append(actualFiles, f.Name)
		rc, err := f.Open()
		if err != nil {
			t.Fatal(err)
		}
		raw, err := io.ReadAll(rc)
		_ = rc.Close()
		if err != nil {
			t.Fatal(err)
		}
		text := string(raw)

		// User home directory must never leak verbatim in any exported file.
		if strings.Contains(strings.ToLower(text), strings.ToLower(filepath.Clean(homeDir))) {
			t.Fatalf("file %s leaked user home directory %q", f.Name, homeDir)
		}

		switch f.Name {
		case "runtime-env.json":
			var env map[string]any
			if err := json.Unmarshal(raw, &env); err != nil {
				t.Fatalf("decode runtime-env.json: %v", err)
			}
			if env["dataRoot"] != "<OmniForge_Data>" {
				t.Fatalf("expected relative dataRoot, got %v", env["dataRoot"])
			}
			if env["projectsDir"] != "<OmniForge_Data>/projects" {
				t.Fatalf("expected relative projectsDir, got %v", env["projectsDir"])
			}
			if env["activeLogDir"] != "<OmniForge_Data>/logs" {
				t.Fatalf("expected relative activeLogDir, got %v", env["activeLogDir"])
			}
		case "ring-entries.json":
			if !strings.Contains(text, homePlaceholder) {
				t.Fatalf("expected ring-entries.json to contain %s placeholder", homePlaceholder)
			}
			if !strings.Contains(text, "<OmniForge_Data>/projects") {
				t.Fatalf("expected ring-entries.json to redact projectsDir to relative form")
			}
		}
	}

	slices.Sort(actualFiles)
	expectedFiles := slices.Clone(prevResp.Data.Files)
	slices.Sort(expectedFiles)
	if !slices.Equal(actualFiles, expectedFiles) {
		t.Fatalf("preview file manifest mismatch: preview=%v actual=%v", expectedFiles, actualFiles)
	}
}
