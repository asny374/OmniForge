package applog

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"

	"omniforge/internal/core/safepath"
)

// MaxLogSegments includes the active file. Pruning is best-effort: a busy
// file must never prevent the next entry from being written.
const MaxLogSegments = 32

var segmentName = regexp.MustCompile("^omniforge-([0-9]{4}-[0-9]{2}-[0-9]{2})(?:\\.(00[1-9]|0[1-9][0-9]|[1-9][0-9]{2,3}))?\\.log$")

// IsLogSegment accepts exactly the daily and numbered names created by Logger.
// A shared/custom log directory may also contain the user's own logs.
func IsLogSegment(name string) bool {
	parts := segmentName.FindStringSubmatch(name)
	if parts == nil {
		return false
	}
	_, err := time.Parse("2006-01-02", parts[1])
	return err == nil
}

func managedEntry(dir string, entry os.DirEntry) bool {
	return entry.Type().IsRegular() && IsLogSegment(entry.Name()) &&
		safepath.EnsureSafeTarget(dir, filepath.Join(dir, entry.Name())) == nil
}

// Windows directory enumeration can return stale file sizes until the last
// writer closes. Query the handle so active captures are included as well.
func LogFileInfo(path string) (os.FileInfo, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	return f.Stat()
}

func (l *Logger) IsActiveFile(path string) bool {
	if l == nil {
		return false
	}
	l.mu.RLock()
	defer l.mu.RUnlock()
	return l.file != nil && strings.EqualFold(filepath.Clean(l.file.Name()), filepath.Clean(path))
}

func (l *Logger) pruneLocked() {
	if safepath.CheckNoLinks(l.logDir) != nil {
		return
	}
	entries, err := os.ReadDir(l.logDir)
	if err != nil || len(entries) <= MaxLogSegments {
		return
	}
	active := l.file.Name()
	type segment struct {
		path     string
		modified time.Time
	}
	var files []segment
	for _, e := range entries {
		path := filepath.Join(l.logDir, e.Name())
		if strings.EqualFold(path, active) || !managedEntry(l.logDir, e) {
			continue
		}
		if info, err := e.Info(); err == nil {
			files = append(files, segment{path, info.ModTime()})
		}
	}
	sort.SliceStable(files, func(i, j int) bool { return files[i].modified.Before(files[j].modified) })
	remaining := len(files) + 1
	for _, file := range files {
		if remaining <= MaxLogSegments {
			break
		}
		if err := RemoveInactiveLog(file.path); err == nil || os.IsNotExist(err) {
			remaining--
		}
	}
}

// RemoveInactiveLog rechecks the path immediately before cleanup. Callers
// must select a managed log or device capture, never an arbitrary user file.
func RemoveInactiveLog(path string) error {
	if err := safepath.CheckNoLinks(path); err != nil {
		return err
	}
	info, err := os.Lstat(path)
	if err != nil {
		return err
	}
	if !info.Mode().IsRegular() {
		return os.ErrInvalid
	}
	return removeIdle(path)
}

func dailyName(date string) string { return "omniforge-" + date + ".log" }
func numberedName(dir, date string, seq int) string {
	return filepath.Join(dir, fmt.Sprintf("omniforge-%s.%03d.log", date, seq))
}

// Each writer leases one file for its lifetime. A second instance must
// never keep the primary open or truncate another writer's new segment.
func openDailyLog(dir, date string) (*os.File, error) {
	path := filepath.Join(dir, dailyName(date))
	if err := safepath.CheckNoLinks(path); err != nil {
		return nil, err
	}
	if err := os.MkdirAll(dir, 0755); err != nil {
		return nil, err
	}
	if info, err := os.Lstat(path); err == nil && !info.Mode().IsRegular() {
		return nil, os.ErrInvalid
	} else if err != nil && !os.IsNotExist(err) {
		return nil, err
	}
	f, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR|os.O_APPEND, 0644)
	if err == nil {
		if err = ClaimLog(f); err == nil {
			return f, nil
		}
		_ = f.Close()
	}
	if !busyLog(err) {
		return nil, err
	}
	return newNumberedLog(dir, date)
}

func newNumberedLog(dir, date string) (*os.File, error) {
	if err := safepath.CheckNoLinks(dir); err != nil {
		return nil, err
	}
	for seq := 1; seq < 10000; seq++ {
		path := numberedName(dir, date, seq)
		f, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_RDWR|os.O_APPEND, 0644)
		if os.IsExist(err) || busyLog(err) {
			continue
		}
		if err != nil {
			return nil, err
		}
		if err = ClaimLog(f); err != nil {
			_ = f.Close()
			return nil, err
		}
		return f, nil
	}
	return nil, fmt.Errorf("no free log segment for %s", date)
}
