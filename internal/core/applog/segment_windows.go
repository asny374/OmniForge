package applog

import (
	"errors"
	"os"
	"path/filepath"

	"golang.org/x/sys/windows"
)

// A peer can be between Close and MoveFile before we even get a handle
// on which to attempt the writer lease.
func busyLog(err error) bool {
	return errors.Is(err, windows.ERROR_SHARING_VIOLATION) || errors.Is(err, windows.ERROR_LOCK_VIOLATION)
}

// ClaimLog reserves one byte outside the log's data range. Readers can
// still inspect the active file while another writer uses a separate segment.
func ClaimLog(f *os.File) error {
	h := windows.Handle(f.Fd())
	var info windows.ByHandleFileInformation
	if err := windows.GetFileInformationByHandle(h, &info); err != nil {
		return err
	}
	if info.NumberOfLinks != 1 || info.FileAttributes&windows.FILE_ATTRIBUTE_REPARSE_POINT != 0 {
		return os.ErrInvalid
	}
	region := windows.Overlapped{OffsetHigh: 0x7fffffff}
	return windows.LockFileEx(h, windows.LOCKFILE_EXCLUSIVE_LOCK|windows.LOCKFILE_FAIL_IMMEDIATELY, 0, 1, 0, &region)
}

// Go file handles on Windows deny delete sharing for their lifetime.
func removeIdle(path string) error { return os.Remove(path) }

func archiveDaily(f *os.File, date string) bool {
	_ = f.Close()
	from, err := windows.UTF16PtrFromString(f.Name())
	if err != nil {
		return false
	}
	dir := filepath.Dir(f.Name())
	for seq := 1; seq < 10000; seq++ {
		to, err := windows.UTF16PtrFromString(numberedName(dir, date, seq))
		if err != nil {
			return false
		}
		// MoveFile never replaces an existing archive.
		err = windows.MoveFile(from, to)
		if err == windows.ERROR_ALREADY_EXISTS || err == windows.ERROR_FILE_EXISTS {
			continue
		}
		return err == nil
	}
	return false
}
