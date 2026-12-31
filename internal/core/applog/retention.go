package applog

import (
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

func (l *Logger) IsActiveFile(path string) bool {
	if l == nil {
		return false
	}
	l.mu.RLock()
	defer l.mu.RUnlock()
	return l.file != nil && strings.EqualFold(filepath.Clean(l.file.Name()), filepath.Clean(path))
}

func (l *Logger) pruneLocked() {
	entries, err := os.ReadDir(l.logDir)
	if err != nil || len(entries) <= MaxLogSegments {
		return
	}
	active := l.activeFilePathLocked(l.currentDate)
	type segment struct {
		path     string
		modified time.Time
	}
	var files []segment
	for _, e := range entries {
		path := filepath.Join(l.logDir, e.Name())
		if path == active || !managedEntry(l.logDir, e) {
			continue
		}
		if info, err := e.Info(); err == nil {
			files = append(files, segment{path, info.ModTime()})
		}
	}
	sort.SliceStable(files, func(i, j int) bool { return files[i].modified.Before(files[j].modified) })
	for len(files) >= MaxLogSegments {
		_ = os.Remove(files[0].path)
		files = files[1:]
	}
}

var secretField = regexp.MustCompile("(?i)(\\b(?:authorization|access[_-]?token|refresh[_-]?token|api[_-]?key|token|password|secret)\\b[\"']?\\s*[:=]\\s*(?:bearer\\s+|basic\\s+)?)(?:\"[^\"\\r\\n]*\"|'[^'\\r\\n]*'|[^\\s&;,}\\]]+)")
var bearerToken = regexp.MustCompile("(?i)(\\bbearer\\s+)[^\\s&;,}\\]\"']+")

// RedactCredentials is also applied when exporting logs from earlier versions.
func RedactCredentials(s string) string {
	s = secretField.ReplaceAllString(s, "${1}<REDACTED>")
	return bearerToken.ReplaceAllString(s, "${1}<REDACTED>")
}
