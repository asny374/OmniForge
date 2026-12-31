package writelock

import (
	"golang.org/x/sys/windows"
	"os"
)

func tryLock(file *os.File) error {
	// Lock a byte beyond EOF so contenders can still read owner information.
	handle := windows.Handle(file.Fd())
	var stat windows.ByHandleFileInformation
	if err := windows.GetFileInformationByHandle(handle, &stat); err != nil {
		return err
	}
	if stat.NumberOfLinks != 1 || stat.FileAttributes&windows.FILE_ATTRIBUTE_REPARSE_POINT != 0 {
		return os.ErrInvalid
	}
	region := windows.Overlapped{OffsetHigh: 1}
	return windows.LockFileEx(handle, windows.LOCKFILE_EXCLUSIVE_LOCK|windows.LOCKFILE_FAIL_IMMEDIATELY, 0, 1, 0, &region)
}
