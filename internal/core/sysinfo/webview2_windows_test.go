//go:build windows

package sysinfo

import "testing"

func TestDetectWebView2RuntimeReturnsValidStruct(t *testing.T) {
	st := DetectWebView2Runtime()
	if st.DownloadURL != WebView2DownloadURL {
		t.Fatalf("unexpected DownloadURL: %q", st.DownloadURL)
	}
	if st.Installed && st.Version == "" {
		t.Fatal("expected non-empty Version when WebView2 is installed")
	}
}
