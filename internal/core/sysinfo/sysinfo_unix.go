//go:build linux || darwin || freebsd || dragonfly

package sysinfo

import (
	"fmt"
	"os"
	"path/filepath"

	"golang.org/x/sys/unix"

	"omniforge/internal/core/apperr"
)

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
	cleaned := filepath.Clean(targetPath)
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

	var st unix.Statfs_t
	if err := unix.Statfs(anchor, &st); err != nil {
		return DiskSpaceInfo{}, apperr.Wrap(apperr.CodeInvalidPath, "无法读取磁盘剩余空间信息。", fmt.Sprintf("anchor=%s", anchor), err)
	}

	blockSize := uint64(st.Bsize)
	return DiskSpaceInfo{
		TargetPath:     abs,
		ResolvedAnchor: anchor,
		FreeBytes:      uint64(st.Bavail) * blockSize,
		TotalBytes:     uint64(st.Blocks) * blockSize,
	}, nil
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
