//go:build !windows

package propedit

import (
	"os"
	"sync"
	"syscall"
)

func lockHistory(file *os.File) (func(), error) {
	fd := int(file.Fd())
	if err := syscall.Flock(fd, syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		return nil, err
	}
	var once sync.Once
	return func() {
		once.Do(func() {
			_ = syscall.Flock(fd, syscall.LOCK_UN)
		})
	}, nil
}
