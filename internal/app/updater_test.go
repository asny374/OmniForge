package app

import (
	"archive/zip"
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"
	"time"

	"omniforge/internal/core/taskqueue"
	"omniforge/internal/core/updater"
)

func buildTestReleaseZip(t *testing.T) ([]byte, string) {
	t.Helper()
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	for name, body := range map[string]string{
		"OmniForge.exe":            "NEW-BINARY-V150",
		"plugins/samsung-odin.exe": "NEW-SAMSUNG-V150",
	} {
		w, err := zw.Create(name)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := w.Write([]byte(body)); err != nil {
			t.Fatal(err)
		}
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	raw := buf.Bytes()
	sum := sha256.Sum256(raw)
	return raw, hex.EncodeToString(sum[:])
}

func TestServiceUpdaterCheckDownloadStageAndApply(t *testing.T) {
	zipBytes, zipSHA := buildTestReleaseZip(t)

	var srvURL string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/repos/asny374/OmniForge/releases/latest":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"tag_name":     "v1.5.0",
				"name":         "OmniForge v1.5.0",
				"body":         "Release notes",
				"html_url":     "https://github.com/asny374/OmniForge/releases/tag/v1.5.0",
				"published_at": "2026-12-25T13:30:00Z",
				"assets": []map[string]any{
					{"name": "OmniForge-v1.5.0-win-x64.zip", "size": len(zipBytes), "browser_download_url": srvURL + "/pkg.zip"},
					{"name": "SHA256SUMS.txt", "size": 100, "browser_download_url": srvURL + "/SHA256SUMS.txt"},
				},
			})
		case "/pkg.zip":
			_, _ = w.Write(zipBytes)
		case "/SHA256SUMS.txt":
			_, _ = fmt.Fprintf(w, "%s  OmniForge-v1.5.0-win-x64.zip\n", zipSHA)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	srvURL = srv.URL

	svc, err := NewService(filepath.Join(t.TempDir(), "OmniForge_Data"))
	if err != nil {
		t.Fatalf("NewService failed: %v", err)
	}
	defer svc.Shutdown(nil)

	svc.updateCheckOpts = &updater.CheckOptions{
		CurrentVersion: "1.4.2",
		APIBaseURL:     srv.URL,
		HTTPClient:     srv.Client(),
	}
	svc.updateDownloadOpts = &updater.DownloadOptions{
		CurrentVersion: "1.4.2",
		HTTPClient:     srv.Client(),
		AllowHTTP:      true,
	}

	// 1. CheckForUpdates
	chk := svc.CheckForUpdates()
	if !chk.OK {
		t.Fatalf("CheckForUpdates failed: %+v", chk.Error)
	}
	if !chk.Data.UpdateAvailable || chk.Data.LatestVersion != "1.5.0" {
		t.Fatalf("unexpected CheckForUpdates data: %+v", chk.Data)
	}

	// 2. DownloadUpdate async task
	dl := svc.DownloadUpdate(updater.DownloadRequest{
		Version:          chk.Data.LatestVersion,
		Tag:              chk.Data.LatestTag,
		AssetName:        chk.Data.AssetName,
		AssetDownloadURL: chk.Data.AssetDownloadURL,
		ChecksumsURL:     chk.Data.ChecksumsURL,
		ExpectedSize:     chk.Data.AssetSizeBytes,
	})
	if !dl.OK || dl.Data == "" {
		t.Fatalf("DownloadUpdate failed: %+v", dl.Error)
	}

	deadline := time.Now().Add(10 * time.Second)
	var finalSnap taskqueue.TaskSnapshot
	for time.Now().Before(deadline) {
		for _, snap := range svc.GetTasks().Data {
			if snap.ID == dl.Data {
				finalSnap = snap
			}
		}
		if finalSnap.Status == taskqueue.StatusSucceeded || finalSnap.Status == taskqueue.StatusFailed {
			break
		}
		time.Sleep(25 * time.Millisecond)
	}
	if finalSnap.Status != taskqueue.StatusSucceeded {
		t.Fatalf("expected download task succeeded, got %+v", finalSnap)
	}

	// 3. GetStagedUpdate
	stagedResp := svc.GetStagedUpdate()
	if !stagedResp.OK || stagedResp.Data == nil || stagedResp.Data.ActualSHA256 != zipSHA {
		t.Fatalf("unexpected staged update: %+v", stagedResp)
	}

	// 4. OpenExternalURL rejects http:// and accepts https://
	badURL := svc.OpenExternalURL("http://example.com")
	if badURL.OK {
		t.Fatal("expected http:// URL to be rejected")
	}
	var opened string
	svc.urlOpener = func(u string) error {
		opened = u
		return nil
	}
	goodURL := svc.OpenExternalURL("https://github.com/asny374/OmniForge/releases/tag/v1.5.0")
	if !goodURL.OK || opened != "https://github.com/asny374/OmniForge/releases/tag/v1.5.0" {
		t.Fatalf("unexpected OpenExternalURL result: %+v opened=%q", goodURL, opened)
	}

	// 5. ApplyStagedUpdate invokes launcher & quit hook cleanly
	var launchedPlan updater.ApplyPlan
	quitCh := make(chan struct{}, 1)
	svc.updateLauncher = func(plan updater.ApplyPlan) error {
		launchedPlan = plan
		return nil
	}
	svc.appQuitFn = func() {
		quitCh <- struct{}{}
	}
	applyResp := svc.ApplyStagedUpdate()
	if !applyResp.OK || !applyResp.Data {
		t.Fatalf("ApplyStagedUpdate failed: %+v", applyResp.Error)
	}
	if launchedPlan.ScriptPath == "" || launchedPlan.ManifestPath == "" {
		t.Fatalf("expected populated ApplyPlan, got %+v", launchedPlan)
	}
	select {
	case <-quitCh:
	case <-time.After(2 * time.Second):
		t.Fatal("expected appQuitFn to be invoked after ApplyStagedUpdate")
	}
}
