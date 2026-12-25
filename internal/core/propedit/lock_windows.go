package propedit

import (
	"os"

	"golang.org/x/sys/windows"
)

func lockHistory(file *os.File) (func(), error) {
	handle := windows.Handle(file.Fd())
	var region windows.Overlapped
	if err := windows.LockFileEx(handle, windows.LOCKFILE_EXCLUSIVE_LOCK|windows.LOCKFILE_FAIL_IMMEDIATELY, 0, 1, 0, &region); err != nil {
		return nil, err
	}
	return func() { _ = windows.UnlockFileEx(handle, 0, 1, 0, &region) }, nil
}
