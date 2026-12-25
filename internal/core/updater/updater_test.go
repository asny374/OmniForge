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

func TestCheckLatest(t *testing.T) {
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
	if !res.UpdateAvailable || res.IsDevBuild || res.LatestVersion != "1.5.0" || res.AssetName != "OmniForge-v1.5.0-win-x64.zip" || res.ChecksumsURL == "" {
		t.Fatalf("unexpected CheckResult: %+v", res)
	}

	// Up-to-date case
	resSame, err := CheckLatest(context.Background(), CheckOptions{
		CurrentVersion: "1.5.0",
		APIBaseURL:     srv.URL,
		HTTPClient:     srv.Client(),
	})
	if err != nil {
		t.Fatalf("CheckLatest same failed: %v", err)
	}
	if resSame.UpdateAvailable {
		t.Fatalf("expected UpdateAvailable=false when already at 1.5.0")
	}

	// Dev build case
	resDev, err := CheckLatest(context.Background(), CheckOptions{
		CurrentVersion: "0.0.0-dev+1121e40",
		APIBaseURL:     srv.URL,
		HTTPClient:     srv.Client(),
	})
	if err != nil {
		t.Fatalf("CheckLatest dev failed: %v", err)
	}
	if resDev.UpdateAvailable || !resDev.IsDevBuild || resDev.LatestVersion != "1.5.0" {
		t.Fatalf("unexpected dev CheckResult: %+v", resDev)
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
		"OmniForge.exe":             "NEW-EXE-CONTENT",
		"plugins/samsung-odin.exe":  "NEW-SAMSUNG",
		"plugins/huawei-updateapp.exe": "NEW-HUAWEI",
	})
	sumBytes := sha256.Sum256(goodZip)
	goodHex := hex.EncodeToString(sumBytes[:])

	badDataZip := makeZipBytes(t, map[string]string{
		"OmniForge.exe":                      "EXE",
		"OmniForge_Data/config/settings.yaml": "pwned",
	})
	badDataSum := sha256.Sum256(badDataZip)
	badDataHex := hex.EncodeToString(badDataSum[:])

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
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	// 1. Happy path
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
	exeBytes, err := os.ReadFile(filepath.Join(staged.ExtractDir, "OmniForge.exe"))
	if err != nil || string(exeBytes) != "NEW-EXE-CONTENT" {
		t.Fatalf("extracted exe mismatch: %q err=%v", string(exeBytes), err)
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

	// 4. Missing ChecksumsURL rejected
	_, err = DownloadAndStage(context.Background(), DownloadRequest{
		Version:          "1.5.0",
		AssetName:        "OmniForge-v1.5.0-win-x64.zip",
		AssetDownloadURL: srv.URL + "/good.zip",
		ChecksumsURL:     "",
	}, DownloadOptions{
		StagingRoot: filepath.Join(t.TempDir(), "s4"),
		HTTPClient:  srv.Client(),
		AllowHTTP:   true,
	}, nil)
	if err == nil || apperr.AsError(err).Code != apperr.CodeBlocked {
		t.Fatalf("expected missing checksums to be blocked, got %v", err)
	}
}
