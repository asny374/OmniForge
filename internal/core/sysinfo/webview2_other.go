//go:build !windows

package sysinfo

const WebView2DownloadURL = "https://developer.microsoft.com/microsoft-edge/webview2/"

type WebView2Status struct {
	Installed   bool   `json:"installed"`
	Version     string `json:"version,omitempty"`
	DownloadURL string `json:"downloadUrl"`
}

func DetectWebView2Runtime() WebView2Status {
	return WebView2Status{Installed: true, DownloadURL: WebView2DownloadURL}
}

func PromptWebView2Missing() {}
