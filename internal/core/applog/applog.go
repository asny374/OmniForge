// Package applog implements the OmniForge application runtime logging service (Spec Section 2 & 5).
//
// Responsibilities:
//   - Captures startup, task execution, external tool invocations (command, exit code, elapsed time),
//     errors/stack traces, and plugin IPC diagnostics.
//   - Four severity levels: DEBUG, INFO, WARN, ERROR.
//   - Automatic local disk persistence with BOTH daily rotation and max-file-size rotation.
//   - Runtime-adjustable minimum log level and log directory (supports Chinese characters and spaces).
//   - Ring buffer + non-blocking subscriber channels + filtering/export for the shared LogViewer.
//   - Strictly separated from per-project audit trails (<project>/logs/).
package applog

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"sort"
	"strings"
	"sync"
	"time"

	"omniforge/internal/core/apperr"
)

// Level represents log severity.
type Level string

const (
	LevelDebug Level = "DEBUG"
	LevelInfo  Level = "INFO"
	LevelWarn  Level = "WARN"
	LevelError Level = "ERROR"
)

// ParseLevel parses a string into a Level, defaulting to LevelInfo if unrecognized.
func ParseLevel(s string) Level {
	switch strings.ToUpper(strings.TrimSpace(s)) {
	case "DEBUG", "D", "V":
		return LevelDebug
	case "INFO", "I":
		return LevelInfo
	case "WARN", "WARNING", "W":
		return LevelWarn
	case "ERROR", "ERR", "E", "FATAL", "F":
		return LevelError
	default:
		return LevelInfo
	}
}

func levelRank(l Level) int {
	switch l {
	case LevelDebug:
		return 0
	case LevelInfo:
		return 1
	case LevelWarn:
		return 2
	case LevelError:
		return 3
	default:
		return 1
	}
}

// Entry is the unified log record consumed by disk writers and the shared Section 7 LogViewer.
type Entry struct {
	ID          uint64 `json:"id"`
	Timestamp   string `json:"timestamp"`
	Level       Level  `json:"level"`
	Tag         string `json:"tag"`
	ErrorCode   string `json:"errorCode,omitempty"`
	Message     string `json:"message"`
	Translation string `json:"translation,omitempty"`
	Detail      string `json:"detail,omitempty"`
	Source      string `json:"source"` // "app" | "device" | "audit"
	Caller      string `json:"caller,omitempty"`
	GoroutineID int64  `json:"goroutineId,omitempty"`
	TaskID      string `json:"taskId,omitempty"`
	DurationMs  int64  `json:"durationMs,omitempty"`
}

// EntryMeta provides optional structured metadata overrides when recording a log entry.
type EntryMeta struct {
	Caller     string
	TaskID     string
	DurationMs int64
	Source     string
}

var goroutineTasks sync.Map

type taskIDContextKey struct{}

// CurrentGoroutineID extracts the current numeric Go runtime goroutine ID with zero heap allocations.
func CurrentGoroutineID() int64 {
	var buf [64]byte
	n := runtime.Stack(buf[:], false)
	const prefix = "goroutine "
	if n <= len(prefix) {
		return 0
	}
	for i := 0; i < len(prefix); i++ {
		if buf[i] != prefix[i] {
			return 0
		}
	}
	var id int64
	hasDigit := false
	for i := len(prefix); i < n; i++ {
		c := buf[i]
		if c == ' ' {
			if hasDigit {
				return id
			}
			return 0
		}
		if c < '0' || c > '9' {
			return 0
		}
		hasDigit = true
		id = id*10 + int64(c-'0')
	}
	return 0
}

// BindGoroutineTask maps the current goroutine ID to taskID so all log calls on this goroutine
// are automatically correlated with taskID. Callers should defer the returned unbind function.
func BindGoroutineTask(taskID string) func() {
	trimmed := strings.TrimSpace(taskID)
	if trimmed == "" {
		return func() {}
	}
	gid := CurrentGoroutineID()
	if gid <= 0 {
		return func() {}
	}
	prev, hadPrev := goroutineTasks.Load(gid)
	goroutineTasks.Store(gid, trimmed)
	var once sync.Once
	return func() {
		once.Do(func() {
			if hadPrev {
				goroutineTasks.Store(gid, prev)
			} else {
				goroutineTasks.Delete(gid)
			}
		})
	}
}

func lookupGoroutineTask(gid int64) string {
	if gid <= 0 {
		return ""
	}
	if v, ok := goroutineTasks.Load(gid); ok {
		if s, ok := v.(string); ok {
			return s
		}
	}
	return ""
}

// WithTaskID attaches taskID to ctx for cross-goroutine task correlation.
func WithTaskID(ctx context.Context, taskID string) context.Context {
	if ctx == nil {
		ctx = context.Background()
	}
	trimmed := strings.TrimSpace(taskID)
	if trimmed == "" {
		return ctx
	}
	return context.WithValue(ctx, taskIDContextKey{}, trimmed)
}

// TaskIDFromContext retrieves the taskID attached via WithTaskID, or returns "" if unset.
func TaskIDFromContext(ctx context.Context) string {
	if ctx == nil {
		return ""
	}
	if v, ok := ctx.Value(taskIDContextKey{}).(string); ok {
		return v
	}
	return ""
}

// FormatLine renders an Entry as a clean, human-readable single/multi-line text record.
func (e Entry) FormatLine() string {
	var b strings.Builder
	fmt.Fprintf(&b, "[%s] [%-5s] [%s]", e.Timestamp, e.Level, e.Tag)
	if e.GoroutineID > 0 {
		fmt.Fprintf(&b, " [g#%d]", e.GoroutineID)
	}
	if e.TaskID != "" {
		fmt.Fprintf(&b, " [%s]", e.TaskID)
	}
	if e.Caller != "" {
		fmt.Fprintf(&b, " [%s]", e.Caller)
	}
	if e.ErrorCode != "" {
		fmt.Fprintf(&b, " [%s]", e.ErrorCode)
	}
	fmt.Fprintf(&b, " %s", e.Message)
	if e.DurationMs > 0 && !strings.Contains(e.Message, fmt.Sprintf("%d ms", e.DurationMs)) {
		fmt.Fprintf(&b, " (%d ms)", e.DurationMs)
	}
	if e.Detail != "" {
		singleLineDetail := strings.ReplaceAll(e.Detail, "\r\n", "\n")
		if strings.Contains(singleLineDetail, "\n") {
			fmt.Fprintf(&b, "\n  detail: %s", strings.ReplaceAll(singleLineDetail, "\n", "\n  "))
		} else {
			fmt.Fprintf(&b, " | %s", singleLineDetail)
		}
	}
	return b.String()
}

// Filter defines search and filtering criteria for Query and Export.
type Filter struct {
	MinLevel           Level    `json:"minLevel"`
	Tag                string   `json:"tag"`
	Keyword            string   `json:"keyword"`
	UseRegex           bool     `json:"useRegex"`
	AfterID            uint64   `json:"afterId"`
	Limit              int      `json:"limit"`
	OnlyIDs            []uint64 `json:"onlyIds,omitempty"`
	TaskID             string   `json:"taskId,omitempty"`
	MinDurationMs      int64    `json:"minDurationMs,omitempty"`
	TranslatedOnly     bool     `json:"translatedOnly,omitempty"`
	IncludeTranslation bool     `json:"includeTranslation,omitempty"`
}

// Config configures the Logger instance.
type Config struct {
	LogDir       string
	MinLevel     Level
	MaxSizeBytes int64
	RingCapacity int
	NowFunc      func() time.Time // Optional clock injection for deterministic rotation tests
}

// Logger manages application-wide structured logging, rotation, ring buffering, and subscriptions.
type Logger struct {
	mu           sync.RWMutex
	logDir       string
	minLevel     Level
	maxSizeBytes int64
	nowFunc      func() time.Time

	file        *os.File
	currentDate string
	currentSize int64
	closed      bool

	nextID  uint64
	ring    []Entry
	ringCap int

	subMu       sync.Mutex
	nextSubID   int
	subscribers map[int]chan Entry
}

// New creates and initializes a Logger, ensuring the target directory exists and opening today's log file.
func New(cfg Config) (*Logger, error) {
	if strings.TrimSpace(cfg.LogDir) == "" {
		return nil, apperr.New(apperr.CodeInvalidPath, "程序运行日志目录不能为空。", "empty Config.LogDir")
	}
	if cfg.MaxSizeBytes <= 0 {
		cfg.MaxSizeBytes = 10 * 1024 * 1024 // Default 10 MiB per log segment
	}
	if cfg.RingCapacity <= 0 {
		cfg.RingCapacity = 5000
	}
	if cfg.MinLevel == "" {
		cfg.MinLevel = LevelInfo
	}
	nowFn := cfg.NowFunc
	if nowFn == nil {
		nowFn = time.Now
	}

	l := &Logger{
		logDir:       filepath.Clean(cfg.LogDir),
		minLevel:     ParseLevel(string(cfg.MinLevel)),
		maxSizeBytes: cfg.MaxSizeBytes,
		nowFunc:      nowFn,
		ring:         make([]Entry, 0, minInt(cfg.RingCapacity, 256)),
		ringCap:      cfg.RingCapacity,
		subscribers:  make(map[int]chan Entry),
	}

	if err := l.ensureOpenLocked(l.nowFunc()); err != nil {
		return nil, err
	}
	return l, nil
}

// Close flushes and closes the active log file and all subscriber channels.
func (l *Logger) Close() error {
	l.mu.Lock()
	l.closed = true
	var closeErr error
	if l.file != nil {
		closeErr = l.file.Close()
		l.file = nil
	}
	l.mu.Unlock()

	l.subMu.Lock()
	for id, ch := range l.subscribers {
		close(ch)
		delete(l.subscribers, id)
	}
	l.subMu.Unlock()
	return closeErr
}

// LogDir returns the currently active log storage directory.
func (l *Logger) LogDir() string {
	l.mu.RLock()
	defer l.mu.RUnlock()
	return l.logDir
}

// RecentLogFiles returns managed log segment paths in LogDir() ordered newest first.
func (l *Logger) RecentLogFiles() []string {
	if l == nil {
		return nil
	}
	dir := l.LogDir()
	if strings.TrimSpace(dir) == "" {
		return nil
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil
	}
	type logFileItem struct {
		path    string
		name    string
		modTime time.Time
	}
	items := make([]logFileItem, 0, len(entries))
	for _, ent := range entries {
		if !managedEntry(dir, ent) {
			continue
		}
		var mod time.Time
		if info, iErr := ent.Info(); iErr == nil {
			mod = info.ModTime()
		}
		items = append(items, logFileItem{
			path:    filepath.Join(dir, ent.Name()),
			name:    ent.Name(),
			modTime: mod,
		})
	}
	sort.Slice(items, func(i, j int) bool {
		if !items[i].modTime.Equal(items[j].modTime) {
			return items[i].modTime.After(items[j].modTime)
		}
		return items[i].name > items[j].name
	})
	paths := make([]string, len(items))
	for i, it := range items {
		paths[i] = it.path
	}
	return paths
}

// MinLevel returns the current minimum logging severity.
func (l *Logger) MinLevel() Level {
	l.mu.RLock()
	defer l.mu.RUnlock()
	return l.minLevel
}

// ClearRing empties the in-memory log ring buffer (e.g. during FactoryReset) without touching disk rotation.
func (l *Logger) ClearRing() {
	l.mu.Lock()
	l.ring = l.ring[:0]
	l.mu.Unlock()
}

// ResetLogFiles closes the active log handle, deletes managed segments in LogDir,
// clears the in-memory ring buffer, and reopens a clean log file if the logger is still open.
func (l *Logger) ResetLogFiles() error {
	if l == nil {
		return nil
	}
	l.mu.Lock()
	defer l.mu.Unlock()

	if l.file != nil {
		_ = l.file.Close()
		l.file = nil
	}
	l.currentDate = ""
	l.currentSize = 0
	l.ring = l.ring[:0]

	var firstErr error
	if strings.TrimSpace(l.logDir) != "" {
		entries, err := os.ReadDir(l.logDir)
		if err != nil {
			if !os.IsNotExist(err) {
				firstErr = err
			}
		} else {
			for _, ent := range entries {
				if !managedEntry(l.logDir, ent) {
					continue
				}
				if rmErr := os.Remove(filepath.Join(l.logDir, ent.Name())); rmErr != nil && !os.IsNotExist(rmErr) && firstErr == nil {
					firstErr = rmErr
				}
			}
		}
	}

	if !l.closed {
		if openErr := l.ensureOpenLocked(l.nowFunc()); openErr != nil {
			return openErr
		}
	}
	return firstErr
}

// UpdateConfig dynamically updates MinLevel, MaxSizeBytes, and/or LogDir at runtime without restart.
func (l *Logger) UpdateConfig(logDir string, minLevel Level, maxSizeBytes int64) error {
	l.mu.Lock()
	defer l.mu.Unlock()

	if l.closed {
		return apperr.New(apperr.CodeLogPersistFailed, "程序日志记录器已关闭，无法更新配置。", "logger closed")
	}

	cleaned := filepath.Clean(strings.TrimSpace(logDir))
	if cleaned != "" && cleaned != "." && cleaned != l.logDir {
		if err := os.MkdirAll(cleaned, 0o755); err != nil {
			return apperr.Wrap(apperr.CodeLogPersistFailed, "无法创建新的程序日志保存目录，请检查目录权限。", fmt.Sprintf("dir=%s", cleaned), err)
		}
		dateStr := l.nowFunc().Format("2006-01-02")
		newPath := filepath.Join(cleaned, fmt.Sprintf("omniforge-%s.log", dateStr))
		newFile, err := os.OpenFile(newPath, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o644)
		if err != nil {
			return apperr.Wrap(apperr.CodeLogPersistFailed, "无法在新日志目录打开日志文件，已保留原日志配置。", fmt.Sprintf("path=%s", newPath), err)
		}
		var newSize int64
		if info, statErr := newFile.Stat(); statErr == nil {
			newSize = info.Size()
		}
		if l.file != nil {
			_ = l.file.Close()
		}
		l.file = newFile
		l.logDir = cleaned
		l.currentDate = dateStr
		l.currentSize = newSize
		l.pruneLocked()
	}

	l.minLevel = ParseLevel(string(minLevel))
	if maxSizeBytes > 0 {
		l.maxSizeBytes = maxSizeBytes
	}
	return nil
}

// Subscribe registers a live Entry listener. Calling the returned cancel function unsubscribes.
func (l *Logger) Subscribe(bufferSize int) (<-chan Entry, func()) {
	if bufferSize <= 0 {
		bufferSize = 256
	}
	ch := make(chan Entry, bufferSize)
	l.mu.RLock()
	closed := l.closed
	l.mu.RUnlock()
	if closed {
		close(ch)
		return ch, func() {}
	}
	l.subMu.Lock()
	l.mu.RLock()
	closed = l.closed
	l.mu.RUnlock()
	if closed {
		l.subMu.Unlock()
		close(ch)
		return ch, func() {}
	}
	l.nextSubID++
	id := l.nextSubID
	l.subscribers[id] = ch
	l.subMu.Unlock()

	cancel := func() {
		l.subMu.Lock()
		if existing, ok := l.subscribers[id]; ok {
			delete(l.subscribers, id)
			close(existing)
		}
		l.subMu.Unlock()
	}
	return ch, cancel
}

// Debug writes a DEBUG entry.
func (l *Logger) Debug(tag, msg, detail string) {
	l.Log(LevelDebug, tag, "", msg, detail)
}

// Info writes an INFO entry.
func (l *Logger) Info(tag, msg, detail string) {
	l.Log(LevelInfo, tag, "", msg, detail)
}

// Warn writes a WARN entry.
func (l *Logger) Warn(tag, code, msg, detail string) {
	l.Log(LevelWarn, tag, code, msg, detail)
}

// Error writes an ERROR entry with an explicit error code.
func (l *Logger) Error(tag, code, msg, detail string) {
	l.Log(LevelError, tag, code, msg, detail)
}

// LogError converts any error to *apperr.Error and records its full diagnostic context to the log.
func (l *Logger) LogError(tag string, err error) *apperr.Error {
	if err == nil {
		return nil
	}
	ae := apperr.AsError(err)
	l.Log(LevelError, tag, ae.Code, ae.UserMessage, ae.LogSummary())
	return ae
}

// LogToolCall records external binary invocations per Spec Section 5 & 12 (command, exit code, elapsed ms, output summary).
func (l *Logger) LogToolCall(toolName string, args []string, exitCode int, elapsed time.Duration, outputSummary string) {
	ms := elapsed.Milliseconds()
	exitDesc := fmt.Sprintf("%d", exitCode)
	if exitCode != 0 {
		exitDesc = fmt.Sprintf("%d (0x%08X)", exitCode, uint32(exitCode))
	}
	detail := fmt.Sprintf("cmd=%q args=%q exit_code=%s elapsed_ms=%d", toolName, args, exitDesc, ms)
	cleanedSummary := sanitizeSubprocessOutput(outputSummary)
	if cleanedSummary != "" {
		detail = fmt.Sprintf("%s\noutput=%s", detail, truncateRunes(cleanedSummary, 4096))
	}
	meta := EntryMeta{DurationMs: ms}
	if exitCode == 0 {
		l.LogWithMeta(meta, LevelInfo, "executil", "", fmt.Sprintf("外部工具执行完成: %s (%d ms)", toolName, ms), detail)
	} else {
		l.LogWithMeta(meta, LevelError, "executil", apperr.CodeToolNonZeroExit, fmt.Sprintf("外部工具非零退出: %s (退出码 %s, %d ms)", toolName, exitDesc, ms), detail)
	}
}

// LogSubprocess records a complete forensic audit of an external process execution with separated stdout and stderr.
func (l *Logger) LogSubprocess(toolName, fullBin, workDir string, args []string, pid, attempts, exitCode int, elapsed time.Duration, stdout, stderr string) {
	if l == nil {
		return
	}
	if strings.TrimSpace(fullBin) == "" {
		fullBin = toolName
	}
	if attempts <= 0 {
		attempts = 1
	}
	ms := elapsed.Milliseconds()
	exitDesc := "0"
	if exitCode != 0 {
		exitDesc = fmt.Sprintf("%d (0x%08X)", exitCode, uint32(exitCode))
	}
	var b strings.Builder
	fmt.Fprintf(&b, "pid=%d attempts=%d exit_code=%s elapsed_ms=%d bin=%q cwd=%q argv=%q",
		pid, attempts, exitDesc, ms, fullBin, workDir, args)
	cleanedStdout := sanitizeSubprocessOutput(stdout)
	if cleanedStdout != "" {
		fmt.Fprintf(&b, "\nstdout=%s", truncateRunes(cleanedStdout, 4096))
	}
	cleanedStderr := sanitizeSubprocessOutput(stderr)
	if cleanedStderr != "" {
		fmt.Fprintf(&b, "\nstderr=%s", truncateRunes(cleanedStderr, 4096))
	}
	meta := EntryMeta{DurationMs: ms}
	if exitCode == 0 {
		l.LogWithMeta(meta, LevelInfo, "executil", "", fmt.Sprintf("外部工具执行完成: %s (pid=%d, %d ms)", toolName, pid, ms), b.String())
	} else {
		l.LogWithMeta(meta, LevelError, "executil", apperr.CodeToolNonZeroExit, fmt.Sprintf("外部工具非零退出: %s (pid=%d, 退出码 %s, %d ms)", toolName, pid, exitDesc, ms), b.String())
	}
}

// LogSpan records a timed execution span with optional byte throughput (MB/s) telemetry.
func (l *Logger) LogSpan(tag, spanName string, start time.Time, bytesProcessed int64, extraDetail string) {
	if l == nil {
		return
	}
	elapsed := time.Since(start)
	if elapsed < 0 {
		elapsed = 0
	}
	ms := elapsed.Milliseconds()
	var msg string
	var detail strings.Builder
	fmt.Fprintf(&detail, "span=%q elapsed_ms=%d elapsed_us=%d", spanName, ms, elapsed.Microseconds())
	if bytesProcessed > 0 && elapsed > 0 {
		mbps := (float64(bytesProcessed) / (1024.0 * 1024.0)) / elapsed.Seconds()
		msg = fmt.Sprintf("[SPAN] %s (%d ms, %.1f MB/s)", spanName, ms, mbps)
		fmt.Fprintf(&detail, " bytes=%d throughput_mbps=%.2f", bytesProcessed, mbps)
	} else {
		msg = fmt.Sprintf("[SPAN] %s (%d ms)", spanName, ms)
		if bytesProcessed > 0 {
			fmt.Fprintf(&detail, " bytes=%d", bytesProcessed)
		}
	}
	if trimmedExtra := strings.TrimSpace(extraDetail); trimmedExtra != "" {
		fmt.Fprintf(&detail, " | %s", trimmedExtra)
	}
	l.LogWithMeta(EntryMeta{DurationMs: ms}, LevelInfo, tag, "", msg, detail.String())
}

// LogRPC records a Wails/frontend RPC invocation, elevating slow (>= 800ms) or failed calls.
func (l *Logger) LogRPC(method, argsSummary string, elapsed time.Duration, ok bool, errCode string) {
	if l == nil {
		return
	}
	if elapsed < 0 {
		elapsed = 0
	}
	ms := elapsed.Milliseconds()
	trimmedCode := strings.TrimSpace(errCode)
	var detail strings.Builder
	fmt.Fprintf(&detail, "rpc=%s ok=%t elapsed_ms=%d", method, ok, ms)
	if trimmedArgs := strings.TrimSpace(argsSummary); trimmedArgs != "" {
		fmt.Fprintf(&detail, " args=%s", truncateRunes(trimmedArgs, 1024))
	}
	if trimmedCode != "" {
		fmt.Fprintf(&detail, " error_code=%s", trimmedCode)
	}
	meta := EntryMeta{DurationMs: ms}
	switch {
	case !ok:
		l.LogWithMeta(meta, LevelError, "rpc", trimmedCode, fmt.Sprintf("[RPC][FAIL] %s (%d ms)", method, ms), detail.String())
	case elapsed >= 800*time.Millisecond:
		l.LogWithMeta(meta, LevelWarn, "rpc", "", fmt.Sprintf("[RPC][SLOW] %s (%d ms)", method, ms), detail.String())
	default:
		l.LogWithMeta(meta, LevelInfo, "rpc", "", fmt.Sprintf("[RPC] %s (%d ms)", method, ms), detail.String())
	}
}

// Log records an entry if level >= MinLevel, writes to disk with automatic rotation, appends to ring, and notifies subscribers.
func (l *Logger) Log(level Level, tag, errorCode, message, detail string) {
	l.LogWithMeta(EntryMeta{}, level, tag, errorCode, message, detail)
}

// LogWithMeta records an entry with optional metadata overrides (Caller, TaskID, DurationMs, Source),
// automatically populating GoroutineID, bound TaskID, and Caller when omitted.
func (l *Logger) LogWithMeta(meta EntryMeta, level Level, tag, errorCode, message, detail string) {
	if l == nil {
		return
	}
	l.mu.RLock()
	closed := l.closed
	minLvl := l.minLevel
	l.mu.RUnlock()
	if closed || levelRank(level) < levelRank(minLvl) {
		return
	}

	message, detail = RedactCredentials(message), RedactCredentials(detail)
	gid := CurrentGoroutineID()
	caller := strings.TrimSpace(meta.Caller)
	if caller == "" {
		caller = captureCaller()
	}
	taskID := strings.TrimSpace(meta.TaskID)
	if taskID == "" {
		taskID = lookupGoroutineTask(gid)
	}
	if taskID == "" {
		taskID = extractTaskIDPrefix(message)
	}
	source := strings.TrimSpace(meta.Source)
	if source == "" {
		source = "app"
	}

	l.mu.Lock()
	if l.closed || levelRank(level) < levelRank(l.minLevel) {
		l.mu.Unlock()
		return
	}

	now := l.nowFunc()
	l.nextID++
	if strings.TrimSpace(tag) == "" {
		tag = "general"
	}
	entry := Entry{
		ID:          l.nextID,
		Timestamp:   now.Format("2006-01-02T15:04:05.000-07:00"),
		Level:       level,
		Tag:         tag,
		ErrorCode:   strings.TrimSpace(errorCode),
		Message:     message,
		Detail:      detail,
		Source:      source,
		Caller:      caller,
		GoroutineID: gid,
		TaskID:      taskID,
		DurationMs:  meta.DurationMs,
	}

	line := entry.FormatLine() + "\n"
	lineBytes := []byte(line)
	if !l.closed {
		if err := l.writeWithRotationLocked(now, lineBytes); err != nil {
			// Never panic if disk fails mid-run; keep ring buffer working
			_ = err
		}
	}

	if len(l.ring) >= l.ringCap {
		// Drop oldest 10% at once to avoid O(n) shift on every single log call
		drop := l.ringCap / 10
		if drop < 1 {
			drop = 1
		}
		copy(l.ring, l.ring[drop:])
		l.ring = l.ring[:len(l.ring)-drop]
	}
	l.ring = append(l.ring, entry)
	l.mu.Unlock()

	l.subMu.Lock()
	for _, ch := range l.subscribers {
		select {
		case ch <- entry:
		default:
			// Subscriber slow: drop from live stream rather than blocking core worker;
			// viewer can reconcile from ring buffer via AfterID if needed.
		}
	}
	l.subMu.Unlock()
}

// CompiledFilter holds pre-parsed matcher state for streaming or batch entry filtering.
type CompiledFilter struct {
	raw        Filter
	re         *regexp.Regexp
	allowedIDs map[uint64]struct{}
	minRank    int
	tagFilter  string
	taskFilter string
	kwLower    string
}

// CompileFilter validates and pre-compiles a Filter (including regex syntax) for fast per-entry matching.
func CompileFilter(f Filter) (*CompiledFilter, error) {
	cf := &CompiledFilter{
		raw:        f,
		tagFilter:  strings.ToLower(strings.TrimSpace(f.Tag)),
		taskFilter: strings.TrimSpace(f.TaskID),
		kwLower:    strings.ToLower(strings.TrimSpace(f.Keyword)),
	}
	if f.UseRegex && strings.TrimSpace(f.Keyword) != "" {
		compiled, err := regexp.Compile("(?i)" + f.Keyword)
		if err != nil {
			return nil, apperr.Wrap(apperr.CodeInvalidPath, "日志过滤正则表达式语法无效。", fmt.Sprintf("regex=%q", f.Keyword), err)
		}
		cf.re = compiled
	}
	if len(f.OnlyIDs) > 0 {
		cf.allowedIDs = make(map[uint64]struct{}, len(f.OnlyIDs))
		for _, id := range f.OnlyIDs {
			cf.allowedIDs[id] = struct{}{}
		}
	}
	if f.MinLevel != "" {
		cf.minRank = levelRank(ParseLevel(string(f.MinLevel)))
	}
	return cf, nil
}

// Match reports whether e satisfies the compiled filter criteria.
func (cf *CompiledFilter) Match(e Entry) bool {
	if cf.allowedIDs != nil {
		if _, ok := cf.allowedIDs[e.ID]; !ok {
			return false
		}
	}
	if e.ID <= cf.raw.AfterID {
		return false
	}
	if cf.raw.TranslatedOnly && strings.TrimSpace(e.Translation) == "" {
		return false
	}
	if levelRank(e.Level) < cf.minRank {
		return false
	}
	if cf.tagFilter != "" && !strings.Contains(strings.ToLower(e.Tag), cf.tagFilter) {
		return false
	}
	if cf.taskFilter != "" && !strings.EqualFold(e.TaskID, cf.taskFilter) {
		return false
	}
	if cf.raw.MinDurationMs > 0 && e.DurationMs < cf.raw.MinDurationMs {
		return false
	}
	if cf.kwLower != "" {
		haystack := e.Message + " " + e.Translation + " " + e.Tag + " " + e.ErrorCode + " " + e.Caller + " " + e.TaskID + " " + e.Detail
		if cf.re != nil {
			if !cf.re.MatchString(haystack) {
				return false
			}
		} else if !strings.Contains(strings.ToLower(haystack), cf.kwLower) {
			return false
		}
	}
	return true
}

// FilterEntries filters an arbitrary slice of Entry items (e.g. app logs or audit records) using Filter.
func FilterEntries(entries []Entry, f Filter) ([]Entry, error) {
	cf, err := CompileFilter(f)
	if err != nil {
		return nil, err
	}
	results := make([]Entry, 0, minInt(len(entries), 256))
	for _, e := range entries {
		if cf.Match(e) {
			results = append(results, e)
		}
	}
	if f.Limit > 0 && len(results) > f.Limit {
		results = results[len(results)-f.Limit:]
	}
	return results, nil
}

// Query filters entries currently held in the ring buffer.
func (l *Logger) Query(f Filter) ([]Entry, error) {
	l.mu.RLock()
	snapshot := make([]Entry, len(l.ring))
	copy(snapshot, l.ring)
	l.mu.RUnlock()
	return FilterEntries(snapshot, f)
}

// ExportToFile writes matching entries to destPath (supports Chinese characters and spaces).
func (l *Logger) ExportToFile(destPath string, f Filter) (int, error) {
	cleaned := filepath.Clean(strings.TrimSpace(destPath))
	if cleaned == "" || cleaned == "." {
		return 0, apperr.New(apperr.CodeInvalidPath, "日志导出路径不能为空。", "empty destPath")
	}
	entries, err := l.Query(f)
	if err != nil {
		return 0, err
	}
	if err := os.MkdirAll(filepath.Dir(cleaned), 0o755); err != nil {
		return 0, apperr.Wrap(apperr.CodeLogPersistFailed, "无法创建日志导出目录。", fmt.Sprintf("dir=%s", filepath.Dir(cleaned)), err)
	}
	out, err := os.Create(cleaned)
	if err != nil {
		return 0, apperr.Wrap(apperr.CodeLogPersistFailed, "无法写入导出的日志文件。", fmt.Sprintf("dest=%s", cleaned), err)
	}
	defer out.Close()

	for _, e := range entries {
		if _, wErr := out.WriteString(e.FormatLine() + "\n"); wErr != nil {
			return 0, apperr.Wrap(apperr.CodeLogPersistFailed, "写入导出日志文件时出错。", fmt.Sprintf("dest=%s", cleaned), wErr)
		}
	}
	return len(entries), nil
}

func (l *Logger) activeFilePathLocked(dateStr string) string {
	return filepath.Join(l.logDir, fmt.Sprintf("omniforge-%s.log", dateStr))
}

func (l *Logger) ensureOpenLocked(now time.Time) error {
	if l.closed {
		return apperr.New(apperr.CodeLogPersistFailed, "程序日志记录器已关闭。", "logger closed")
	}
	dateStr := now.Format("2006-01-02")
	if l.file != nil && l.currentDate == dateStr {
		return nil
	}
	if l.file != nil {
		_ = l.file.Close()
		l.file = nil
	}
	if err := os.MkdirAll(l.logDir, 0o755); err != nil {
		return apperr.Wrap(apperr.CodeLogPersistFailed, "无法创建程序日志目录。", fmt.Sprintf("dir=%s", l.logDir), err)
	}
	activePath := l.activeFilePathLocked(dateStr)
	f, err := os.OpenFile(activePath, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o644)
	if err != nil {
		return apperr.Wrap(apperr.CodeLogPersistFailed, "无法打开程序日志文件。", fmt.Sprintf("path=%s", activePath), err)
	}
	info, statErr := f.Stat()
	if statErr == nil {
		l.currentSize = info.Size()
	} else {
		l.currentSize = 0
	}
	l.file = f
	l.currentDate = dateStr
	l.pruneLocked()
	return nil
}

func (l *Logger) writeWithRotationLocked(now time.Time, data []byte) error {
	if err := l.ensureOpenLocked(now); err != nil {
		return err
	}
	if l.currentSize > 0 && l.currentSize+int64(len(data)) > l.maxSizeBytes {
		if err := l.rotateBySizeLocked(); err != nil {
			return err
		}
	}
	n, err := l.file.Write(data)
	l.currentSize += int64(n)
	return err
}

func (l *Logger) rotateBySizeLocked() error {
	if l.closed {
		return apperr.New(apperr.CodeLogPersistFailed, "程序日志记录器已关闭。", "logger closed")
	}
	if l.file != nil {
		_ = l.file.Close()
		l.file = nil
	}
	activePath := l.activeFilePathLocked(l.currentDate)
	var archivedPath string
	for seq := 1; seq < 10000; seq++ {
		candidate := filepath.Join(l.logDir, fmt.Sprintf("omniforge-%s.%03d.log", l.currentDate, seq))
		if _, err := os.Stat(candidate); os.IsNotExist(err) {
			archivedPath = candidate
			break
		}
	}
	archived := false
	if archivedPath != "" {
		if err := os.Rename(activePath, archivedPath); err == nil {
			archived = true
		}
	}
	flags := os.O_CREATE | os.O_APPEND | os.O_WRONLY
	if archived {
		flags = os.O_CREATE | os.O_TRUNC | os.O_WRONLY
	}
	f, err := os.OpenFile(activePath, flags, 0o644)
	if err != nil {
		return apperr.Wrap(apperr.CodeLogPersistFailed, "切分程序日志文件失败。", fmt.Sprintf("path=%s", activePath), err)
	}
	l.file = f
	if archived {
		l.pruneLocked()
	}
	// Reset rotation counter so a failed rename (e.g. external Windows file lock) continues
	// appending safely without truncating logs or retrying rename on every single write.
	l.currentSize = 0
	return nil
}

func captureCaller() string {
	var pcs [16]uintptr
	n := runtime.Callers(2, pcs[:])
	if n == 0 {
		return ""
	}
	frames := runtime.CallersFrames(pcs[:n])
	for {
		frame, more := frames.Next()
		normFile := strings.ReplaceAll(frame.File, "\\", "/")
		fn := frame.Function
		isRuntime := strings.HasPrefix(fn, "runtime.") || strings.HasPrefix(fn, "runtime/")
		isApplogInternal := strings.HasPrefix(fn, "omniforge/internal/core/applog.") && !strings.HasSuffix(normFile, "_test.go")
		if !isRuntime && !isApplogInternal && normFile != "" {
			return fmt.Sprintf("%s:%d %s", shortenFilePath(normFile), frame.Line, shortenFuncName(fn))
		}
		if !more {
			break
		}
	}
	return ""
}

func shortenFilePath(file string) string {
	norm := strings.ReplaceAll(strings.TrimSpace(file), "\\", "/")
	if norm == "" {
		return ""
	}
	for _, marker := range []string{"/internal/core/", "/internal/", "/pkg/"} {
		if idx := strings.Index(norm, marker); idx >= 0 {
			return norm[idx+len(marker):]
		}
	}
	if idx := strings.Index(norm, "/cmd/"); idx >= 0 {
		return "cmd/" + norm[idx+len("/cmd/"):]
	}
	lastSlash := strings.LastIndexByte(norm, '/')
	if lastSlash < 0 {
		return norm
	}
	if lastSlash == 0 {
		return norm[1:]
	}
	prevSlash := strings.LastIndexByte(norm[:lastSlash], '/')
	if prevSlash >= 0 {
		return norm[prevSlash+1:]
	}
	return strings.TrimPrefix(norm, "/")
}

func shortenFuncName(fn string) string {
	trimmed := strings.TrimSpace(fn)
	if trimmed == "" {
		return "unknown"
	}
	afterSlash := trimmed
	if lastSlash := strings.LastIndexByte(trimmed, '/'); lastSlash >= 0 && lastSlash+1 < len(trimmed) {
		afterSlash = trimmed[lastSlash+1:]
	}
	if dot := strings.IndexByte(afterSlash, '.'); dot >= 0 && dot+1 < len(afterSlash) {
		return afterSlash[dot+1:]
	}
	return afterSlash
}

func extractTaskIDPrefix(message string) string {
	trimmed := strings.TrimSpace(message)
	if !strings.HasPrefix(trimmed, "[task-") {
		return ""
	}
	end := strings.IndexByte(trimmed, ']')
	if end <= len("[task-") {
		return ""
	}
	candidate := trimmed[1:end]
	for i := len("task-"); i < len(candidate); i++ {
		c := candidate[i]
		isAlphaNum := (c >= '0' && c <= '9') || (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || c == '-' || c == '_'
		if !isAlphaNum {
			return ""
		}
	}
	return candidate
}

var (
	ansiCSIRegex = regexp.MustCompile(`\x1b\[[0-9;?]*[a-zA-Z]`)
	ansiOSCRegex = regexp.MustCompile(`\x1b\][^\x07\x1b]*(?:\x07|\x1b\\)`)
)

// sanitizeSubprocessOutput strips ANSI CSI/OSC escape sequences, normalizes CRLF to LF,
// and collapses carriage-return progress overwrites to their final non-empty frame.
func sanitizeSubprocessOutput(s string) string {
	if s == "" {
		return ""
	}
	cleaned := ansiOSCRegex.ReplaceAllString(s, "")
	cleaned = ansiCSIRegex.ReplaceAllString(cleaned, "")
	cleaned = strings.ReplaceAll(cleaned, "\r\n", "\n")

	lines := strings.Split(cleaned, "\n")
	out := make([]string, 0, len(lines))
	for _, line := range lines {
		if !strings.ContainsRune(line, '\r') {
			out = append(out, line)
			continue
		}
		frames := strings.Split(line, "\r")
		finalFrame := ""
		for i := len(frames) - 1; i >= 0; i-- {
			if strings.TrimSpace(frames[i]) != "" {
				finalFrame = frames[i]
				break
			}
		}
		if finalFrame != "" {
			out = append(out, finalFrame)
		}
	}
	return strings.TrimSpace(strings.Join(out, "\n"))
}

func truncateRunes(s string, max int) string {
	r := []rune(strings.TrimSpace(s))
	if len(r) <= max {
		return string(r)
	}
	return string(r[:max]) + "...(truncated)"
}

func minInt(a, b int) int {
	if a < b {
		return a
	}
	return b
}
