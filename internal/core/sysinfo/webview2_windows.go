//go:build windows

package sysinfo

import (
	"fmt"
	"strings"
	"unsafe"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"
)

const (
	// Official Microsoft Edge WebView2 Evergreen Runtime download page.
	WebView2DownloadURL = "https://developer.microsoft.com/microsoft-edge/webview2/"
	webview2ClientGUID  = "{F3017226-FE2A-4295-8BDF-00C3A9A7E4C5}"

	mbYesNo = 0x00000004
	idYes   = 6
)

// WebView2Status describes whether the Microsoft Edge WebView2 Runtime is installed.
type WebView2Status struct {
	Installed   bool   `json:"installed"`
	Version     string `json:"version,omitempty"`
	DownloadURL string `json:"downloadUrl"`
}

// DetectWebView2Runtime inspects the official Microsoft EdgeUpdate registry keys to verify
// WebView2 Runtime availability before starting the Wails desktop shell.
func DetectWebView2Runtime() WebView2Status {
	status := WebView2Status{
		DownloadURL: WebView2DownloadURL,
	}
	locations := []struct {
		root registry.Key
		path string
	}{
		{registry.LOCAL_MACHINE, `SOFTWARE\WOW6432Node\Microsoft\EdgeUpdate\Clients\` + webview2ClientGUID},
		{registry.LOCAL_MACHINE, `SOFTWARE\Microsoft\EdgeUpdate\Clients\` + webview2ClientGUID},
		{registry.CURRENT_USER, `Software\Microsoft\EdgeUpdate\Clients\` + webview2ClientGUID},
	}

	for _, loc := range locations {
		k, err := registry.OpenKey(loc.root, loc.path, registry.QUERY_VALUE)
		if err != nil {
			continue
		}
		pv, _, vErr := k.GetStringValue("pv")
		_ = k.Close()
		pv = strings.TrimSpace(pv)
		if vErr == nil && pv != "" && pv != "0.0.0.0" {
			status.Installed = true
			status.Version = pv
			return status
		}
	}
	return status
}

// PromptWebView2Missing displays a clear native Windows dialog explaining that WebView2 Runtime
// is missing, shows the official Microsoft download URL, and optionally opens it in the browser.
func PromptWebView2Missing() {
	msg := fmt.Sprintf(
		"未检测到 Microsoft Edge WebView2 运行时，OmniForge 无法加载桌面界面。\n\n"+
			"请下载并安装微软官方「Evergreen 独立安装程序」后重新启动本程序：\n%s\n\n"+
			"是否立即在浏览器中打开微软官方下载页面？",
		WebView2DownloadURL,
	)
	tPtr, err1 := windows.UTF16PtrFromString("OmniForge — 缺少 WebView2 运行时")
	mPtr, err2 := windows.UTF16PtrFromString(msg)
	if err1 != nil || err2 != nil {
		return
	}
	ret, _, _ := procMessageBoxW.Call(0, uintptr(unsafe.Pointer(mPtr)), uintptr(unsafe.Pointer(tPtr)), mbYesNo|mbIconWarning|mbSetForeground|mbTopmost)
	if ret == idYes {
		openURLNative(WebView2DownloadURL)
	}
}

func openURLNative(rawURL string) {
	verb, err1 := windows.UTF16PtrFromString("open")
	target, err2 := windows.UTF16PtrFromString(rawURL)
	if err1 != nil || err2 != nil {
		return
	}
	_ = windows.ShellExecute(0, verb, target, nil, nil, windows.SW_SHOWNORMAL)
}
