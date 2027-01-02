//go:build !windows && !linux && !darwin && !freebsd && !dragonfly

package sysinfo

import "omniforge/internal/core/apperr"

type SystemThemeInfo struct {
	AccentAvailable bool   `json:"accentAvailable"`
	AccentHex       string `json:"accentHex"`
	AccentSource    string `json:"accentSource"`
	ThemeAvailable  bool   `json:"themeAvailable"`
	SystemIsDark    bool   `json:"systemIsDark"`
}

type DiskSpaceInfo struct {
	TargetPath     string `json:"targetPath"`
	ResolvedAnchor string `json:"resolvedAnchor"`
	FreeBytes      uint64 `json:"freeBytes"`
	TotalBytes     uint64 `json:"totalBytes"`
}

func ReadSystemTheme() SystemThemeInfo {
	return SystemThemeInfo{AccentSource: "未读到"}
}

func QueryDiskSpace(targetPath string) (DiskSpaceInfo, error) {
	return DiskSpaceInfo{}, apperr.New(apperr.CodeUnsupportedFormat, "当前平台暂不支持磁盘空间查询。", targetPath)
}

func OpenFolderInExplorer(_ string) error {
	return apperr.New(apperr.CodeUnsupportedFormat, "当前平台不支持资源管理器调用。", "non-windows platform")
}

func OpenExistingFolderInExplorer(dir string) error {
	return OpenFolderInExplorer(dir)
}

func RevealFileInExplorer(filePath string) error {
	return OpenFolderInExplorer(filePath)
}

func OpenMailtoURL(_ string) error {
	return apperr.New(apperr.CodeUnsupportedFormat, "当前平台不支持默认邮件客户端调用。", "non-windows platform")
}
