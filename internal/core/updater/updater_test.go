package updater

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"omniforge/internal/core/apperr"
)

func TestCompareVersionsAndDevDetection(t *testing.T) {
	cases := []struct {
		a, b string
		want int
	}{
		{"1.4.2", "1.5.0", -1},
		{"v1.4.2", "v1.4.2", 0},
		{"1.4.2+abc123", "1.4.2+def456", 0},
		{"1.5.0-rc.1", "1.5.0", -1},
		{"1.5.0-rc.2", "1.5.0-rc.10", -1},
		{"1.5.0", "1.4.9", 1},
		{"2.0.0", "1.9.9", 1},
	}
	for _, tc := range cases {
		got, err := CompareVersions(tc.a, tc.b)
		if err != nil {
			t.Fatalf("CompareVersions(%q, %q) unexpected err: %v", tc.a, tc.b, err)
		}
		if got != tc.want {
			t.Fatalf("CompareVersions(%q, %q) = %d, want %d", tc.a, tc.b, got, tc.want)
		}
	}

	if !IsDevVersion("0.0.0-dev") || !IsDevVersion("0.0.0-dev+1121e40") || !IsDevVersion("") {
		t.Fatal("expected dev versions to be detected")
	}
	if IsDevVersion("1.4.2") || IsDevVersion("v1.5.0") {
		t.Fatal("release version must not be marked as dev")
	}
}

func TestValidateExternalURL(t *testing.T) {
	u, err := ValidateExternalURL("https://github.com/asny374/OmniForge/releases/tag/v1.5.0")
	if err != nil || !strings.HasPrefix(u, "https://") {
		t.Fatalf("expected valid https url, got %q err=%v", u, err)
	}
	for _, bad := range []string{"", "http://example.com", "file:///C:/Windows/win.ini", "javascript:alert(1)", "https://example.com/\r\nfoo"} {
		if _, err := ValidateExternalURL(bad); err == nil {
			t.Fatalf("expected %q to be rejected", bad)
		}
	}
}

func TestParseSHA256Sums(t *testing.T) {
	digest := strings.Repeat("a", 64)
	content := "# checksums\n" + digest + "  OmniForge-v1.5.0-win-x64.zip\n" + strings.Repeat("b", 64) + " *other.zip\n"
	got, ok := ParseSHA256Sums(content, "OmniForge-v1.5.0-win-x64.zip")
	if !ok || got != digest {
		t.Fatalf("ParseSHA256Sums got (%q, %v), want (%q, true)", got, ok, digest)
	}
	got2, ok2 := ParseSHA256Sums(content, "other.zip")
	if !ok2 || got2 != strings.Repeat("b", 64) {
		t.Fatalf("ParseSHA256Sums binary-mode line got (%q, %v)", got2, ok2)
	}
	if _, ok := ParseSHA256Sums(content, "missing.zip"); ok {
		t.Fatal("expected missing.zip not found")
	}
}

func TestCheckLatestSkipsDevBuildWithoutNetwork(t *testing.T) {
	hits := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits++
		http.Error(w, "should not be called", http.StatusInternalServerError)
	}))
	defer srv.Close()

	res, err := CheckLatest(context.Background(), CheckOptions{
		CurrentVersion: "0.0.0-dev+abcdef1",
		WebBaseURL:     srv.URL,
		APIBaseURL:     srv.URL,
		HTTPClient:     srv.Client(),
	})
	if err != nil {
		t.Fatalf("dev CheckLatest unexpected err: %v", err)
	}
	if !res.IsDevBuild || !res.Skipped || res.UpdateAvailable || hits != 0 {
		t.Fatalf("expected dev build skipped with 0 network calls, got %+v hits=%d", res, hits)
	}
}

func TestCheckLatestViaWebRedirectAndAtom(t *testing.T) {
	var apiHits int
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/asny374/OmniForge/releases/latest":
			w.Header().Set("Location", "/asny374/OmniForge/releases/tag/v1.5.1")
			w.WriteHeader(http.StatusFound)
		case "/asny374/OmniForge/releases.atom":
			w.Header().Set("Content-Type", "application/atom+xml")
			_, _ = w.Write([]byte(`<?xml version="1.0" encoding="UTF-8"?>
<feed xmlns="http://www.w3.org/2005/Atom">
  <entry>
    <title>OmniForge v1.5.1</title>
    <updated>2026-12-25T14:00:00Z</updated>
    <link href="https://github.com/asny374/OmniForge/releases/tag/v1.5.1"/>
    <content type="html">&lt;ul&gt;&lt;li&gt;Robustness fixes&lt;/li&gt;&lt;/ul&gt;</content>
  </entry>
</feed>`))
		case "/asny374/OmniForge/releases/download/v1.5.1/OmniForge-v1.5.1-win-x64.zip":
			w.Header().Set("Content-Length", "22000000")
			w.WriteHeader(http.StatusOK)
		case "/asny374/OmniForge/releases/download/v1.5.1/SHA256SUMS.txt":
			w.Header().Set("Content-Length", "96")
			w.WriteHeader(http.StatusOK)
		default:
			if strings.HasPrefix(r.URL.Path, "/repos/") {
				apiHits++
			}
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	res, err := CheckLatest(context.Background(), CheckOptions{
		CurrentVersion: "1.5.0",
		WebBaseURL:     srv.URL,
		APIBaseURL:     srv.URL,
		HTTPClient:     srv.Client(),
	})
	if err != nil {
		t.Fatalf("CheckLatest web redirect failed: %v", err)
	}
	if apiHits != 0 {
		t.Fatalf("expected 0 GitHub API calls when web redirect succeeds, got %d", apiHits)
	}
	if res.CheckSource != "web_redirect" || !res.UpdateAvailable || res.LatestTag != "v1.5.1" || res.AssetSizeBytes != 22000000 {
		t.Fatalf("unexpected web CheckResult: %+v", res)
	}
	if !strings.Contains(res.ReleaseNotes, "Robustness fixes") {
		t.Fatalf("expected atom release notes parsed, got %q", res.ReleaseNotes)
	}
}

func TestCheckLatestFallbackAPI(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/repos/asny374/OmniForge/releases/latest" {
			http.NotFound(w, r)
			return
		}
		_ = json.NewEncoder(w).Encode(githubReleaseResponse{
			TagName:     "v1.5.0",
			Name:        "OmniForge v1.5.0",
			Body:        "- Added update checker",
			HTMLURL:     "https://github.com/asny374/OmniForge/releases/tag/v1.5.0",
			PublishedAt: "2026-12-25T13:30:00Z",
			Assets: []githubReleaseAsset{
				{Name: "SHA256SUMS.txt", Size: 128, BrowserDownloadURL: "https://example.com/SHA256SUMS.txt"},
				{Name: "OmniForge-v1.5.0-win-x64.zip", Size: 12345678, BrowserDownloadURL: "https://example.com/OmniForge-v1.5.0-win-x64.zip"},
			},
		})
	}))
	defer srv.Close()

	res, err := CheckLatest(context.Background(), CheckOptions{
		CurrentVersion: "1.4.2",
		APIBaseURL:     srv.URL,
		HTTPClient:     srv.Client(),
	})
	if err != nil {
		t.Fatalf("CheckLatest failed: %v", err)
	}
	if !res.UpdateAvailable || res.IsDevBuild || res.LatestVersion != "1.5.0" || res.CheckSource != "github_api" {
		t.Fatalf("unexpected CheckResult: %+v", res)
	}

	resSame, err := CheckLatest(context.Background(), CheckOptions{
		CurrentVersion: "1.5.0",
		APIBaseURL:     srv.URL,
		HTTPClient:     srv.Client(),
	})
	if err != nil || resSame.UpdateAvailable {
		t.Fatalf("expected UpdateAvailable=false when already at 1.5.0, got %+v err=%v", resSame, err)
	}
}

func makeZipBytes(t *testing.T, files map[string]string) []byte {
	t.Helper()
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	for name, body := range files {
		w, err := zw.Create(name)
		if err != nil {
			t.Fatalf("zip create %s: %v", name, err)
		}
		if _, err := w.Write([]byte(body)); err != nil {
			t.Fatalf("zip write %s: %v", name, err)
		}
	}
	if err := zw.Close(); err != nil {
		t.Fatalf("zip close: %v", err)
	}
	return buf.Bytes()
}

func TestDownloadAndStageVerifiedAndRejections(t *testing.T) {
	goodZip := makeZipBytes(t, map[string]string{
		"OmniForge.exe":                "NEW-EXE-CONTENT",
		"plugins/samsung-odin.exe":     "NEW-SAMSUNG",
		"plugins/huawei-updateapp.exe": "NEW-HUAWEI",
	})
	sumBytes := sha256.Sum256(goodZip)
	goodHex := hex.EncodeToString(sumBytes[:])

	badDataZip := makeZipBytes(t, map[string]string{
		"OmniForge.exe":                       "EXE",
		"OmniForge_Data/config/settings.yaml": "pwned",
	})
	badDataSum := sha256.Sum256(badDataZip)
	badDataHex := hex.EncodeToString(badDataSum[:])

	traversalZip := makeZipBytes(t, map[string]string{
		"OmniForge.exe": "EXE",
		"../evil.exe":   "EVIL",
	})
	travSum := sha256.Sum256(traversalZip)
	travHex := hex.EncodeToString(travSum[:])

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/good.zip":
			_, _ = w.Write(goodZip)
		case "/good.sums":
			_, _ = fmt.Fprintf(w, "%s  OmniForge-v1.5.0-win-x64.zip\n", goodHex)
		case "/wrong.sums":
			_, _ = fmt.Fprintf(w, "%s  OmniForge-v1.5.0-win-x64.zip\n", strings.Repeat("0", 64))
		case "/baddata.zip":
			_, _ = w.Write(badDataZip)
		case "/baddata.sums":
			_, _ = fmt.Fprintf(w, "%s  OmniForge-v1.5.0-win-x64.zip\n", badDataHex)
		case "/trav.zip":
			_, _ = w.Write(traversalZip)
		case "/trav.sums":
			_, _ = fmt.Fprintf(w, "%s  OmniForge-v1.5.0-win-x64.zip\n", travHex)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	// 1. Happy path + verifies update_state.json written with phase=verified
	stagingRoot := filepath.Join(t.TempDir(), "更新 暂存 目录")
	staged, err := DownloadAndStage(context.Background(), DownloadRequest{
		Version:          "1.5.0",
		Tag:              "v1.5.0",
		AssetName:        "OmniForge-v1.5.0-win-x64.zip",
		AssetDownloadURL: srv.URL + "/good.zip",
		ChecksumsURL:     srv.URL + "/good.sums",
		ExpectedSize:     int64(len(goodZip)),
	}, DownloadOptions{
		StagingRoot:    stagingRoot,
		CurrentVersion: "1.4.2",
		HTTPClient:     srv.Client(),
		AllowHTTP:      true,
	}, nil)
	if err != nil {
		t.Fatalf("DownloadAndStage failed: %v", err)
	}
	if staged.ActualSHA256 != goodHex || staged.FileCount != 3 || len(staged.PluginFiles) != 2 {
		t.Fatalf("unexpected StagedUpdate: %+v", staged)
	}
	st, err := ReadUpdateState(StateFilePath(stagingRoot))
	if err != nil || st == nil || st.Phase != PhaseVerified {
		t.Fatalf("expected update_state.json phase=verified, got %+v err=%v", st, err)
	}

	// 2. SHA-256 mismatch rejected
	_, err = DownloadAndStage(context.Background(), DownloadRequest{
		Version:          "1.5.0",
		AssetName:        "OmniForge-v1.5.0-win-x64.zip",
		AssetDownloadURL: srv.URL + "/good.zip",
		ChecksumsURL:     srv.URL + "/wrong.sums",
	}, DownloadOptions{
		StagingRoot: filepath.Join(t.TempDir(), "s2"),
		HTTPClient:  srv.Client(),
		AllowHTTP:   true,
	}, nil)
	if err == nil || apperr.AsError(err).Code != apperr.CodeCorruptedInput {
		t.Fatalf("expected SHA-256 mismatch CodeCorruptedInput, got %v", err)
	}

	// 3. Archive attempting to touch OmniForge_Data is strictly rejected
	_, err = DownloadAndStage(context.Background(), DownloadRequest{
		Version:          "1.5.0",
		AssetName:        "OmniForge-v1.5.0-win-x64.zip",
		AssetDownloadURL: srv.URL + "/baddata.zip",
		ChecksumsURL:     srv.URL + "/baddata.sums",
	}, DownloadOptions{
		StagingRoot: filepath.Join(t.TempDir(), "s3"),
		HTTPClient:  srv.Client(),
		AllowHTTP:   true,
	}, nil)
	if err == nil || apperr.AsError(err).Code != apperr.CodeCorruptedInput {
		t.Fatalf("expected OmniForge_Data entry to be rejected, got %v", err)
	}

	// 4. Zip path traversal rejected
	_, err = DownloadAndStage(context.Background(), DownloadRequest{
		Version:          "1.5.0",
		AssetName:        "OmniForge-v1.5.0-win-x64.zip",
		AssetDownloadURL: srv.URL + "/trav.zip",
		ChecksumsURL:     srv.URL + "/trav.sums",
	}, DownloadOptions{
		StagingRoot: filepath.Join(t.TempDir(), "s4"),
		HTTPClient:  srv.Client(),
		AllowHTTP:   true,
	}, nil)
	if err == nil || apperr.AsError(err).Code != apperr.CodeCorruptedInput {
		t.Fatalf("expected path traversal entry to be rejected, got %v", err)
	}

	// 5. Insufficient disk space blocked BEFORE downloading
	err = PrecheckInstallTarget(t.TempDir(), t.TempDir(), 1<<60)
	if err == nil || apperr.AsError(err).Code != apperr.CodeInsufficientSpace {
		t.Fatalf("expected CodeInsufficientSpace for huge package size, got %v", err)
	}
}

func TestStartupReconcileInterruptedAndConfirmed(t *testing.T) {
	// Case A: Mid-swap interruption (phase=backed_up, mixed new exe + old plugins) -> restores complete old state + config backup
	instDir := filepath.Join(t.TempDir(), "app")
	dataRoot := filepath.Join(instDir, "OmniForge_Data")
	stagingDir := filepath.Join(dataRoot, ".internal", "update_staging")
	backupDir := filepath.Join(stagingDir, "backup")
	cfgBackup := ConfigBackupPath(dataRoot)

	mustWrite := func(p, body string) {
		t.Helper()
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	mustWrite(filepath.Join(instDir, "OmniForge.exe"), "HALF-NEW-EXE")
	mustWrite(filepath.Join(instDir, "OmniForge.exe.old"), "OLD-EXE")
	mustWrite(filepath.Join(instDir, "plugins", "p.exe"), "MIXED-PLUGIN")
	mustWrite(filepath.Join(instDir, "plugins.old", "p.exe"), "OLD-PLUGIN")
	mustWrite(filepath.Join(dataRoot, "config", "settings.yaml"), "corrupted-new-settings")
	mustWrite(filepath.Join(cfgBackup, "config", "settings.yaml"), "old-good-settings")
	mustWrite(filepath.Join(cfgBackup, "schemes", "user.yaml"), "old-user-scheme")
	mustWrite(filepath.Join(backupDir, "OmniForge.exe"), "OLD-EXE")

	if err := WriteUpdateState(StateFilePath(stagingDir), UpdateState{
		Phase:           PhaseBackedUp,
		FromVersion:     "1.5.0",
		TargetVersion:   "1.5.1",
		TargetTag:       "v1.5.1",
		InstallDir:      instDir,
		DataRoot:        dataRoot,
		StagingDir:      stagingDir,
		BackupDir:       backupDir,
		ConfigBackupDir: cfgBackup,
	}); err != nil {
		t.Fatal(err)
	}

	rep, err := ReconcileOnStartup(instDir, dataRoot, "1.5.0")
	if err != nil {
		t.Fatalf("ReconcileOnStartup failed: %v", err)
	}
	if rep.Action != "recovered_old" || rep.Notice == "" {
		t.Fatalf("expected recovered_old report, got %+v", rep)
	}
	if b, _ := os.ReadFile(filepath.Join(instDir, "OmniForge.exe")); string(b) != "OLD-EXE" {
		t.Fatalf("expected OLD-EXE restored, got %q", string(b))
	}
	if b, _ := os.ReadFile(filepath.Join(instDir, "plugins", "p.exe")); string(b) != "OLD-PLUGIN" {
		t.Fatalf("expected OLD-PLUGIN restored, got %q", string(b))
	}
	if b, _ := os.ReadFile(filepath.Join(dataRoot, "config", "settings.yaml")); string(b) != "old-good-settings" {
		t.Fatalf("expected old settings restored, got %q", string(b))
	}
	if b, _ := os.ReadFile(filepath.Join(dataRoot, "schemes", "user.yaml")); string(b) != "old-user-scheme" {
		t.Fatalf("expected old scheme restored, got %q", string(b))
	}

	// Case B: New version boots cleanly (pending_confirm + matching version) -> confirms & cleans .old/backups
	mustWrite(filepath.Join(instDir, "OmniForge.exe.old"), "OLD-EXE")
	mustWrite(filepath.Join(instDir, "plugins.old", "p.exe"), "OLD-PLUGIN")
	if err := WriteUpdateState(StateFilePath(stagingDir), UpdateState{
		Phase:           PhasePendingConfirm,
		FromVersion:     "1.5.0",
		TargetVersion:   "1.5.1",
		TargetTag:       "v1.5.1",
		InstallDir:      instDir,
		DataRoot:        dataRoot,
		StagingDir:      stagingDir,
		BackupDir:       backupDir,
		ConfigBackupDir: cfgBackup,
	}); err != nil {
		t.Fatal(err)
	}

	rep2, err := ReconcileOnStartup(instDir, dataRoot, "1.5.1")
	if err != nil || rep2.Action != "confirmed" {
		t.Fatalf("expected confirmed report, got %+v err=%v", rep2, err)
	}
	if _, err := os.Stat(filepath.Join(instDir, "OmniForge.exe.old")); !os.IsNotExist(err) {
		t.Fatal("expected OmniForge.exe.old cleaned after confirmation")
	}
	if _, err := os.Stat(filepath.Join(instDir, "plugins.old")); !os.IsNotExist(err) {
		t.Fatal("expected plugins.old cleaned after confirmation")
	}
	if _, err := os.Stat(cfgBackup); !os.IsNotExist(err) {
		t.Fatal("expected update-backup cleaned after confirmation")
	}
}
