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
	const marker = "TEST_ONLY_CREDENTIAL_846"
	svc.logger.LogWithMeta(applog.EntryMeta{Caller: "view.js?token=" + marker, TaskID: "api_key=" + marker, Source: "secret=" + marker}, applog.LevelInfo, "token="+marker, "", "redaction-control", `{"password":"escaped \"`+marker+`"}`)
	svc.logger.LogToolCall("example", []string{"--password=contains spaces " + marker, "--client-secret", marker}, 0, 0, "")
	svc.logger.Info("example", "Cookie: session="+marker+"; expires=tomorrow", "client_secret="+marker)
	paths := svc.logger.RecentLogFiles()
	if len(paths) == 0 {
		t.Fatal("missing application log")
	}
	rawLog, err := os.ReadFile(paths[0])
	if err != nil || !strings.Contains(string(rawLog), "redaction-control") || strings.Contains(string(rawLog), marker) {
		t.Fatalf("unexpected disk redaction: %v", err)
	}
	usage := svc.InspectDataCleanup()
	if !usage.OK || usage.Data.Buckets[0].SizeBytes != int64(len(rawLog)) {
		t.Fatal("active log size is stale")
	}
	// A pre-upgrade file must receive the same filtering on export.
	oldName := "omniforge-2025-01-10.011.log"
	if err := os.WriteFile(filepath.Join(svc.logger.LogDir(), oldName), []byte("legacy --password "+marker+"\nCookie: session="+marker), 0600); err != nil {
		t.Fatal(err)
	}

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
		if strings.Contains(text, marker) {
			t.Fatalf("credential leaked into %s", f.Name)
		}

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
	if !slices.Contains(actualFiles, "logs/"+oldName) {
		t.Fatal("missing legacy fixture")
	}
	expectedFiles := slices.Clone(prevResp.Data.Files)
	slices.Sort(expectedFiles)
	if !slices.Equal(actualFiles, expectedFiles) {
		t.Fatalf("preview file manifest mismatch: preview=%v actual=%v", expectedFiles, actualFiles)
	}
}
