//go:build windows

package sysinfo

import (
	"fmt"
	"path/filepath"
	"strings"
	"syscall"

	"golang.org/x/sys/windows"
)

// ExpandLongPath resolves Windows 8.3 short path segments (such as RUNNER~1) to their
// canonical long names using GetLongPathName. When the full path does not exist yet,
// it walks upward to the nearest existing ancestor, expands that ancestor, and rejoins
// the remaining trailing segments.
func ExpandLongPath(path string) string {
	if strings.TrimSpace(path) == "" {
		return path
	}
	cleaned := filepath.Clean(path)
	if long, err := getLongPathName(cleaned); err == nil && long != "" {
		return filepath.Clean(long)
	}

	cur := cleaned
	var tail []string
	for {
		parent := filepath.Dir(cur)
		if parent == cur {
			return cleaned
		}
		tail = append(tail, filepath.Base(cur))
		cur = parent
		if long, err := getLongPathName(cur); err == nil && long != "" {
			parts := make([]string, 0, 1+len(tail))
			parts = append(parts, filepath.Clean(long))
			for i := len(tail) - 1; i >= 0; i-- {
				parts = append(parts, tail[i])
			}
			return filepath.Clean(filepath.Join(parts...))
		}
	}
}

func getLongPathName(p string) (string, error) {
	src, err := windows.UTF16PtrFromString(p)
	if err != nil {
		return "", err
	}
	bufLen := len(p) + 64
	if bufLen < 260 {
		bufLen = 260
	}
	buf := make([]uint16, bufLen)
	n, err := windows.GetLongPathName(src, &buf[0], uint32(len(buf)))
	if err != nil {
		return "", err
	}
	if n == 0 {
		return "", syscall.GetLastError()
	}
	if int(n) >= len(buf) {
		buf = make([]uint16, n+1)
		n, err = windows.GetLongPathName(src, &buf[0], uint32(len(buf)))
		if err != nil {
			return "", err
		}
		if n == 0 || int(n) >= len(buf) {
			return "", fmt.Errorf("GetLongPathName buffer size mismatch for %q", p)
		}
	}
	return windows.UTF16ToString(buf[:n]), nil
}
