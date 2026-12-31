//go:build !windows

package applog

import (
	"errors"
	"os"
	"path/filepath"
	"syscall"
)

func busyLog(err error) bool { return errors.Is(err, syscall.EWOULDBLOCK) }

// ClaimLog holds an advisory lease until close. A file with multiple
// hard links must not be opened for append as a managed log.
func ClaimLog(f *os.File) error {
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		return err
	}
	st, err := f.Stat()
	if err != nil {
		return err
	}
	// The former owner may have archived this inode between open and lock.
	current, err := os.Lstat(f.Name())
	if os.IsNotExist(err) || (err == nil && !os.SameFile(st, current)) {
		return syscall.EWOULDBLOCK
	}
	if err != nil {
		return err
	}
	if !st.Mode().IsRegular() || st.Sys().(*syscall.Stat_t).Nlink != 1 {
		return os.ErrInvalid
	}
	return nil
}

func removeIdle(path string) error {
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer f.Close()
	if err := ClaimLog(f); err != nil {
		return err
	}
	return os.Remove(path)
}

func archiveDaily(f *os.File, date string) bool {
	dir := filepath.Dir(f.Name())
	defer f.Close()
	for seq := 1; seq < 10000; seq++ {
		// Link never overwrites an existing archive. Keep the lease while
		// replacing the daily name so another instance uses its own segment.
		dest := numberedName(dir, date, seq)
		err := os.Link(f.Name(), dest)
		if os.IsExist(err) {
			continue
		}
		if err != nil {
			return false
		}
		if os.Remove(f.Name()) == nil {
			return true
		}
		_ = os.Remove(dest)
		return false
	}
	return false
}
