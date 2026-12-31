// Package writelock serializes writers across OmniForge instances.
// The OS owns the lock. A leftover file after a crash never means "busy".
package writelock

import (
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sync"
	"time"

	"omniforge/internal/core/apperr"
	"omniforge/internal/core/safepath"
)

type owner struct {
	PID     int
	Host    string
	Started string
	Project string
}

// Acquire keeps a stable inode even on unlock. Removing a lock file would let
// another process lock a different inode while a waiter still holds the old one.
func Acquire(path, project string) (func(), error) {
	if err := safepath.EnsureSafeTarget(filepath.Dir(path), path); err != nil {
		return nil, err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		return nil, err
	}
	file, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0600)
	if err != nil {
		return nil, err
	}
	held := false
	defer func() {
		if !held {
			file.Close()
		}
	}()
	if err = tryLock(file); err != nil {
		var current owner
		if json.NewDecoder(io.LimitReader(file, 8192)).Decode(&current) == nil && current.PID > 0 {
			return nil, apperr.New(apperr.CodeBlocked, fmt.Sprintf("另一个实例正在写入（%s，PID %d，%s）。请等待其完成后重试。", current.Host, current.PID, current.Started), project)
		}
		return nil, apperr.Wrap(apperr.CodeBlocked, "无法取得写入锁，请检查其他实例和目录权限后重试。", project, err)
	}
	host, _ := os.Hostname()
	if err := file.Truncate(0); err != nil {
		return nil, err
	}
	if err := json.NewEncoder(file).Encode(owner{os.Getpid(), host, time.Now().Format(time.RFC3339), project}); err != nil {
		return nil, err
	}
	held = true
	return sync.OnceFunc(func() { _ = file.Truncate(0); _ = file.Close() }), nil
}
