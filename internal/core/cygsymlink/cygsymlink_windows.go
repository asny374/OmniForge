//go:build windows

package cygsymlink

import "golang.org/x/sys/windows"

func markSystemAttribute(path string) error {
	ptr, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return err
	}
	attrs, err := windows.GetFileAttributes(ptr)
	if err != nil {
		attrs = windows.FILE_ATTRIBUTE_NORMAL
	}
	attrs &^= windows.FILE_ATTRIBUTE_NORMAL
	attrs |= windows.FILE_ATTRIBUTE_SYSTEM
	return windows.SetFileAttributes(ptr, attrs)
}

func clearSpecialAttributes(path string) error {
	ptr, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return err
	}
	return windows.SetFileAttributes(ptr, windows.FILE_ATTRIBUTE_NORMAL)
}

func hasSystemAttribute(path string) bool {
	ptr, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return false
	}
	attrs, err := windows.GetFileAttributes(ptr)
	if err != nil {
		return false
	}
	return (attrs & windows.FILE_ATTRIBUTE_SYSTEM) != 0
}
