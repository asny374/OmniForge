//go:build windows

package app

import "golang.org/x/sys/windows"

func hideDirOnPlatform(path string) {
	p, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return
	}
	attrs, err := windows.GetFileAttributes(p)
	if err != nil {
		return
	}
	if attrs&windows.FILE_ATTRIBUTE_HIDDEN == 0 {
		_ = windows.SetFileAttributes(p, attrs|windows.FILE_ATTRIBUTE_HIDDEN)
	}
}
