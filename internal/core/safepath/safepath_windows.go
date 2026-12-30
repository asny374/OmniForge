//go:build windows

package safepath

import (
	"os"
	"path/filepath"
	"strings"
	"syscall"

	"golang.org/x/sys/windows"
)

func isReparseOrSymlink(fi os.FileInfo) bool {
	if fi == nil {
		return false
	}
	if fi.Mode()&(os.ModeSymlink|os.ModeIrregular) != 0 {
		return true
	}
	if wad, ok := fi.Sys().(*syscall.Win32FileAttributeData); ok && wad != nil {
		if wad.FileAttributes&syscall.FILE_ATTRIBUTE_REPARSE_POINT != 0 {
			return true
		}
	}
	return false
}

// resolveRealPathPlatform resolves symlinks AND Windows NTFS junctions / mount points
// using GetFinalPathNameByHandleW (unlike filepath.EvalSymlinks which ignores junctions on Go/Windows).
func resolveRealPathPlatform(p string) (string, error) {
	u16, err := windows.UTF16PtrFromString(p)
	if err != nil {
		return filepath.EvalSymlinks(p)
	}
	h, err := windows.CreateFile(
		u16,
		0, // query metadata only
		windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE|windows.FILE_SHARE_DELETE,
		nil,
		windows.OPEN_EXISTING,
		windows.FILE_FLAG_BACKUP_SEMANTICS,
		0,
	)
	if err != nil {
		return filepath.EvalSymlinks(p)
	}
	defer windows.CloseHandle(h)

	buf := make([]uint16, 512)
	for {
		n, err := windows.GetFinalPathNameByHandle(h, &buf[0], uint32(len(buf)), 0) // FILE_NAME_NORMALIZED = 0x0
		if err != nil {
			return filepath.EvalSymlinks(p)
		}
		if int(n) < len(buf) {
			resolved := windows.UTF16ToString(buf[:n])
			resolved = strings.TrimPrefix(resolved, `\\?\UNC\`)
			if strings.HasPrefix(windows.UTF16ToString(buf[:n]), `\\?\UNC\`) {
				resolved = `\\` + resolved
			} else {
				resolved = strings.TrimPrefix(resolved, `\\?\`)
			}
			return filepath.Clean(resolved), nil
		}
		buf = make([]uint16, n+1)
	}
}

// fileLinkCount returns the NTFS hardlink count of an existing path without following reparse points.
func fileLinkCount(path string) (uint32, error) {
	u16, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return 0, err
	}
	h, err := windows.CreateFile(
		u16,
		windows.FILE_READ_ATTRIBUTES,
		windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE|windows.FILE_SHARE_DELETE,
		nil,
		windows.OPEN_EXISTING,
		windows.FILE_FLAG_OPEN_REPARSE_POINT|windows.FILE_FLAG_BACKUP_SEMANTICS,
		0,
	)
	if err != nil {
		return 0, err
	}
	defer windows.CloseHandle(h)

	var info windows.ByHandleFileInformation
	if err := windows.GetFileInformationByHandle(h, &info); err != nil {
		return 0, err
	}
	return info.NumberOfLinks, nil
}

// handleLinkCountAndReparse inspects an already-opened *os.File handle to verify link count,
// reparse attribute, and final normalized path atomically before truncating or writing.
func handleLinkCountAndReparse(f *os.File) (links uint32, isReparse bool, finalPath string, err error) {
	var info windows.ByHandleFileInformation
	h := windows.Handle(f.Fd())
	if err := windows.GetFileInformationByHandle(h, &info); err != nil {
		return 0, false, "", err
	}
	buf := make([]uint16, 512)
	for {
		n, gErr := windows.GetFinalPathNameByHandle(h, &buf[0], uint32(len(buf)), 0)
		if gErr != nil {
			return info.NumberOfLinks, (info.FileAttributes & syscall.FILE_ATTRIBUTE_REPARSE_POINT) != 0, "", gErr
		}
		if int(n) < len(buf) {
			raw := windows.UTF16ToString(buf[:n])
			resolved := strings.TrimPrefix(raw, `\\?\UNC\`)
			if strings.HasPrefix(raw, `\\?\UNC\`) {
				resolved = `\\` + resolved
			} else {
				resolved = strings.TrimPrefix(raw, `\\?\`)
			}
			return info.NumberOfLinks, (info.FileAttributes & syscall.FILE_ATTRIBUTE_REPARSE_POINT) != 0, filepath.Clean(resolved), nil
		}
		buf = make([]uint16, n+1)
	}
}
