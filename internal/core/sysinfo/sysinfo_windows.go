//go:build windows

// Package sysinfo provides pure-Go (CGO_ENABLED=0) system inspection utilities:
//   - Reading Windows 11 DWM AccentColor & system light/dark mode preference
//   - Querying exact filesystem free/total space for paths with Chinese characters & spaces
//   - Opening a directory in Windows Explorer safely
package sysinfo

import (
	"fmt"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"

	"omniforge/internal/core/apperr"
)

// SystemThemeInfo reports the host OS accent color and light/dark theme status.
// Per Global Hard Constraint #5, unreadable values explicitly set Available=false instead of faking data.
type SystemThemeInfo struct {
	AccentAvailable bool   `json:"accentAvailable"`
	AccentHex       string `json:"accentHex"`      // Empty if AccentAvailable==false
	AccentSource    string `json:"accentSource"`   // e.g. "HKCU\\...\\DWM\\AccentColor" or "未读到"
	ThemeAvailable  bool   `json:"themeAvailable"` // Whether OS dark/light preference was read
	SystemIsDark    bool   `json:"systemIsDark"`
}

// DiskSpaceInfo reports volume space metrics for a target directory.
type DiskSpaceInfo struct {
	TargetPath     string `json:"targetPath"`
	ResolvedAnchor string `json:"resolvedAnchor"`
	FreeBytes      uint64 `json:"freeBytes"`
	TotalBytes     uint64 `json:"totalBytes"`
}

// ReadSystemTheme reads Windows DWM AccentColor (AABBGGRR) and Personalize AppsUseLightTheme.
func ReadSystemTheme() SystemThemeInfo {
	info := SystemThemeInfo{
		AccentSource: "未读到",
	}

	if k, err := registry.OpenKey(registry.CURRENT_USER, `Software\Microsoft\Windows\DWM`, registry.QUERY_VALUE); err == nil {
		// AccentColor is DWORD in AABBGGRR byte order
		if val, _, err := k.GetIntegerValue("AccentColor"); err == nil {
			r := uint8(val & 0xFF)
			g := uint8((val >> 8) & 0xFF)
			b := uint8((val >> 16) & 0xFF)
			info.AccentAvailable = true
			info.AccentHex = fmt.Sprintf("#%02X%02X%02X", r, g, b)
			info.AccentSource = `Windows 系统强调色 (DWM\AccentColor)`
		} else if val2, _, err2 := k.GetIntegerValue("ColorizationColor"); err2 == nil {
			// ColorizationColor is DWORD in AARRGGBB byte order
			r := uint8((val2 >> 16) & 0xFF)
			g := uint8((val2 >> 8) & 0xFF)
			b := uint8(val2 & 0xFF)
			info.AccentAvailable = true
			info.AccentHex = fmt.Sprintf("#%02X%02X%02X", r, g, b)
			info.AccentSource = `Windows 窗口着色 (DWM\ColorizationColor)`
		}
		_ = k.Close()
	}

	if pk, err := registry.OpenKey(registry.CURRENT_USER, `Software\Microsoft\Windows\CurrentVersion\Themes\Personalize`, registry.QUERY_VALUE); err == nil {
		if lightVal, _, err := pk.GetIntegerValue("AppsUseLightTheme"); err == nil {
			info.ThemeAvailable = true
			info.SystemIsDark = (lightVal == 0)
		}
		_ = pk.Close()
	}

	return info
}

// QueryDiskSpace queries available and total disk bytes for targetPath (or its nearest existing ancestor).
func QueryDiskSpace(targetPath string) (DiskSpaceInfo, error) {
	cleaned := ExpandLongPath(filepath.Clean(targetPath))
	abs, err := filepath.Abs(cleaned)
	if err != nil {
		return DiskSpaceInfo{}, apperr.Wrap(apperr.CodeInvalidPath, "无法解析目标目录路径。", fmt.Sprintf("path=%s", targetPath), err)
	}

	anchor := abs
	for {
		if st, statErr := os.Stat(anchor); statErr == nil && st.IsDir() {
			break
		}
		parent := filepath.Dir(anchor)
		if parent == anchor {
			break
		}
		anchor = parent
	}

	ptr, err := windows.UTF16PtrFromString(anchor)
	if err != nil {
		return DiskSpaceInfo{}, apperr.Wrap(apperr.CodeInvalidPath, "路径包含系统不支持的字符。", fmt.Sprintf("anchor=%s", anchor), err)
	}

	var freeAvail, totalBytes, totalFree uint64
	if err := windows.GetDiskFreeSpaceEx(ptr, &freeAvail, &totalBytes, &totalFree); err != nil {
		return DiskSpaceInfo{}, apperr.Wrap(apperr.CodeInvalidPath, "无法读取磁盘剩余空间信息。", fmt.Sprintf("anchor=%s", anchor), err)
	}

	return DiskSpaceInfo{
		TargetPath:     abs,
		ResolvedAnchor: anchor,
		FreeBytes:      freeAvail,
		TotalBytes:     totalBytes,
	}, nil
}

// OpenFolderInExplorer opens a configured folder, creating it if necessary.
func OpenFolderInExplorer(dirPath string) error {
	return openFolderInExplorer(dirPath, true)
}

// OpenExistingFolderInExplorer opens an existing project or output directory.
func OpenExistingFolderInExplorer(dirPath string) error {
	return openFolderInExplorer(dirPath, false)
}

func openFolderInExplorer(dirPath string, create bool) error {
	if strings.TrimSpace(dirPath) == "" {
		return apperr.New(apperr.CodeInvalidPath, "没有可打开的目录路径。", "")
	}
	abs, err := filepath.Abs(ExpandLongPath(dirPath))
	if err != nil {
		return apperr.Wrap(apperr.CodeInvalidPath, "无法解析目录路径。", fmt.Sprintf("dir=%s", dirPath), err)
	}
	info, err := os.Stat(abs)
	switch {
	case err == nil && !info.IsDir():
		return apperr.New(apperr.CodeInvalidPath, "该路径指向文件，请选择目录。", abs)
	case os.IsNotExist(err) && create:
		if err := os.MkdirAll(abs, 0o755); err != nil {
			return apperr.Wrap(apperr.CodeInvalidPath, "目录不存在且无法创建。", abs, err)
		}
	case os.IsNotExist(err):
		return apperr.Wrap(apperr.CodeInvalidPath, "目录已不存在。若曾移动或清理工程，请重新选择其实际位置。", abs, err)
	case err != nil:
		return apperr.Wrap(apperr.CodeInvalidPath, "无法访问目录。", abs, err)
	}
	target, err := windows.UTF16PtrFromString(abs)
	if err != nil {
		return apperr.Wrap(apperr.CodeInvalidPath, "目录路径含有 Windows 不支持的字符。", abs, err)
	}
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	switch err := windows.CoInitializeEx(0, windows.COINIT_APARTMENTTHREADED|windows.COINIT_DISABLE_OLE1DDE); err {
	case nil, syscall.Errno(windows.S_FALSE):
		defer windows.CoUninitialize()
	case syscall.Errno(windows.RPC_E_CHANGED_MODE):
		// This thread already has COM initialized.
	default:
		return apperr.Wrap(apperr.CodeInternalError, "无法初始化 Windows 资源管理器调用。", abs, err)
	}
	if err := windows.ShellExecute(0, nil, target, nil, nil, windows.SW_SHOWNORMAL); err != nil {
		return apperr.Wrap(apperr.CodeToolNonZeroExit, "资源管理器无法打开指定目录。", abs, err)
	}
	return nil
}

// RevealFileInExplorer opens Windows Explorer with the given existing file highlighted.
func RevealFileInExplorer(filePath string) error {
	if strings.TrimSpace(filePath) == "" {
		return apperr.New(apperr.CodeInvalidPath, "没有可定位的文件路径。", "")
	}
	abs, err := filepath.Abs(ExpandLongPath(filepath.Clean(filePath)))
	if err != nil {
		return apperr.Wrap(apperr.CodeInvalidPath, "无法解析文件路径。", fmt.Sprintf("file=%s", filePath), err)
	}
	info, err := os.Stat(abs)
	if err != nil {
		if os.IsNotExist(err) {
			return apperr.Wrap(apperr.CodeInvalidPath, "目标文件不存在，无法在资源管理器中定位。", abs, err)
		}
		return apperr.Wrap(apperr.CodeInvalidPath, "无法访问目标文件。", abs, err)
	}
	if info.IsDir() {
		return OpenExistingFolderInExplorer(abs)
	}
	if strings.ContainsAny(abs, "\"\r\n\x00") {
		return OpenExistingFolderInExplorer(filepath.Dir(abs))
	}
	cmd := exec.Command("explorer.exe")
	cmd.SysProcAttr = &syscall.SysProcAttr{
		CmdLine: fmt.Sprintf(`explorer.exe /select,"%s"`, abs),
	}
	if err := cmd.Start(); err != nil {
		return apperr.Wrap(apperr.CodeToolNonZeroExit, "资源管理器无法定位目标文件。", abs, err)
	}
	return nil
}

// OpenMailtoURL validates a mailto: URI and launches the user's default mail client safely.
func OpenMailtoURL(rawMailto string) error {
	trimmed := strings.TrimSpace(rawMailto)
	if trimmed == "" || strings.ContainsAny(trimmed, "\r\n\x00") {
		return apperr.New(apperr.CodeInvalidPath, "邮件链接格式无效。", "empty or control char")
	}
	parsed, err := url.Parse(trimmed)
	if err != nil || !strings.EqualFold(parsed.Scheme, "mailto") || strings.TrimSpace(parsed.Opaque) == "" {
		return apperr.New(apperr.CodeInvalidPath, "仅支持有效的 mailto: 邮件链接。", trimmed)
	}
	target, err := windows.UTF16PtrFromString(trimmed)
	if err != nil {
		return apperr.Wrap(apperr.CodeInvalidPath, "邮件链接包含 Windows 不支持的字符。", "", err)
	}
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	switch err := windows.CoInitializeEx(0, windows.COINIT_APARTMENTTHREADED|windows.COINIT_DISABLE_OLE1DDE); err {
	case nil, syscall.Errno(windows.S_FALSE):
		defer windows.CoUninitialize()
	case syscall.Errno(windows.RPC_E_CHANGED_MODE):
		// Already initialized
	default:
		return apperr.Wrap(apperr.CodeInternalError, "无法初始化默认邮件客户端调用。", "", err)
	}
	if err := windows.ShellExecute(0, nil, target, nil, nil, windows.SW_SHOWNORMAL); err != nil {
		return apperr.Wrap(apperr.CodeToolNonZeroExit, "未能打开本机默认邮件客户端，您可改用「Gmail 网页版」或手动发送邮件。", "", err)
	}
	return nil
}
