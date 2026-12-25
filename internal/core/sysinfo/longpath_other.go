//go:build !windows

package sysinfo

import (
	"path/filepath"
	"strings"
)

// ExpandLongPath cleans path on non-Windows platforms where 8.3 short names do not exist.
func ExpandLongPath(path string) string {
	if strings.TrimSpace(path) == "" {
		return path
	}
	return filepath.Clean(path)
}
