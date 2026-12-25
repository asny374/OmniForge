package applog

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestLoggerChineseSpacePathAndRotation(t *testing.T) {
	baseDir := t.TempDir()
	// Spec Global Hard Constraint #1: Chinese + spaces in path
	logDir := filepath.Join(baseDir, "中文 日志 目录", "Sub Folder With Spaces")

	currentNow := time.Date(2026, 12, 7, 12, 0, 0, 0, time.FixedZone("CST", 8*3600))
	logger, err := New(Config{
		LogDir:       logDir,
		MinLevel:     LevelDebug,
		MaxSizeBytes: 350, // Small threshold to trigger size rotation deterministically
		RingCapacity: 100,
		NowFunc:      func() time.Time { return currentNow },
	})
	if err != nil {
		t.Fatalf("New logger failed: %v", err)
	}
	defer logger.Close()

	ch, unsub := logger.Subscribe(16)
	defer unsub()

	for i := 0; i < 8; i++ {
		logger.Info("boot", "系统初始化步骤完成", strings.Repeat("参数校验通过-", 5))
	}

	select {
	case e := <-ch:
		if e.Tag != "boot" {
			t.Fatalf("unexpected tag from live subscriber: %s", e.Tag)
		}
	default:
		t.Fatal("expected live subscriber to receive entry")
	}

	// Advance clock to next day to verify daily rotation
	currentNow = currentNow.Add(24 * time.Hour)
	logger.Warn("precheck", "OF-4001", "检测到新增拦截项", "rule=P1")

	entries, err := os.ReadDir(logDir)
	if err != nil {
		t.Fatalf("ReadDir failed: %v", err)
	}
	var hasRotatedSegment, hasNextDay bool
	for _, ent := range entries {
		name := ent.Name()
		if strings.HasPrefix(name, "omniforge-2026-12-07.001.log") {
			hasRotatedSegment = true
		}
		if name == "omniforge-2026-12-08.log" {
			hasNextDay = true
		}
	}
	if !hasRotatedSegment {
		t.Errorf("expected size-rotated file omniforge-2026-12-07.001.log in %v", entries)
	}
	if !hasNextDay {
		t.Errorf("expected daily-rotated file omniforge-2026-12-08.log in %v", entries)
	}

	// Test Query & Regex filter & Export to Chinese+space path
	filtered, err := logger.Query(Filter{
		MinLevel: LevelWarn,
		Keyword:  "OF-400[0-9]",
		UseRegex: true,
	})
	if err != nil {
		t.Fatalf("Query failed: %v", err)
	}
	if len(filtered) != 1 || filtered[0].ErrorCode != "OF-4001" {
		t.Fatalf("expected 1 filtered entry with OF-4001, got %+v", filtered)
	}

	exportFile := filepath.Join(baseDir, "导出 报告", "运行日志 备份.log")
	count, err := logger.ExportToFile(exportFile, Filter{MinLevel: LevelInfo})
	if err != nil {
		t.Fatalf("ExportToFile failed: %v", err)
	}
	if count != 9 {
		t.Fatalf("expected 9 exported entries, got %d", count)
	}
	raw, err := os.ReadFile(exportFile)
	if err != nil {
		t.Fatalf("ReadFile exported log failed: %v", err)
	}
	if !strings.Contains(string(raw), "OF-4001") {
		t.Fatalf("exported log missing OF-4001: %s", string(raw))
	}
}

func TestCodeLevelMetadataSpanSubprocessAndFilter(t *testing.T) {
	logger, err := New(Config{
		LogDir:       filepath.Join(t.TempDir(), "logs"),
		MinLevel:     LevelDebug,
		MaxSizeBytes: 1024 * 1024,
		RingCapacity: 200,
	})
	if err != nil {
		t.Fatalf("New logger failed: %v", err)
	}
	defer logger.Close()

	ctx := WithTaskID(context.Background(), "task-0042")
	if got := TaskIDFromContext(ctx); got != "task-0042" {
		t.Fatalf("expected TaskIDFromContext task-0042, got %q", got)
	}

	unbind := BindGoroutineTask("task-0042")
	logger.Info("fastboot", "开始扫描归档", "path=test.tgz")
	logger.LogSpan("fastboot", "gzip_scan", time.Now().Add(-650*time.Millisecond), 64*1024*1024, "pass=1")
	logger.LogSubprocess("fsck.erofs.exe", "C:/tools/fsck.erofs.exe", "C:/work", []string{"--extract"}, 1234, 1, 1, 120*time.Millisecond, "ok out", "err detail")
	unbind()
	logger.Info("other", "无任务绑定日志", "")

	byTask, err := logger.Query(Filter{TaskID: "task-0042"})
	if err != nil {
		t.Fatalf("Query by TaskID failed: %v", err)
	}
	if len(byTask) != 3 {
		t.Fatalf("expected 3 entries bound to task-0042, got %d", len(byTask))
	}
	for _, e := range byTask {
		if e.GoroutineID <= 0 {
			t.Fatalf("expected GoroutineID > 0, got %+v", e)
		}
		if !strings.Contains(e.Caller, "applog_test.go:") {
			t.Fatalf("expected Caller to reference applog_test.go, got %q", e.Caller)
		}
	}

	slow, err := logger.Query(Filter{MinDurationMs: 500})
	if err != nil {
		t.Fatalf("Query by MinDurationMs failed: %v", err)
	}
	if len(slow) != 1 || !strings.Contains(slow[0].Message, "[SPAN] gzip_scan") {
		t.Fatalf("expected 1 slow span entry, got %+v", slow)
	}

	line := byTask[2].FormatLine()
	if !strings.Contains(line, "pid=1234") || !strings.Contains(line, "0x00000001") || !strings.Contains(line, "stderr=err detail") {
		t.Fatalf("unexpected subprocess formatted log line: %s", line)
	}
	if files := logger.RecentLogFiles(); len(files) == 0 {
		t.Fatalf("expected at least 1 recent log file")
	}
}

func TestResetLogFiles(t *testing.T) {
	logDir := filepath.Join(t.TempDir(), "reset logs")
	currentNow := time.Date(2026, 12, 22, 10, 0, 0, 0, time.UTC)
	logger, err := New(Config{
		LogDir:       logDir,
		MinLevel:     LevelInfo,
		MaxSizeBytes: 256,
		RingCapacity: 50,
		NowFunc:      func() time.Time { return currentNow },
	})
	if err != nil {
		t.Fatalf("New logger failed: %v", err)
	}
	defer logger.Close()

	for i := 0; i < 6; i++ {
		logger.Info("boot", "历史日志记录", strings.Repeat("payload-", 8))
	}
	currentNow = currentNow.Add(24 * time.Hour)
	logger.Info("boot", "次日日志记录", "before reset")
	// Add a non-.log sentinel file to ensure ResetLogFiles only removes .log files.
	keepNote := filepath.Join(logDir, "readme.txt")
	if err := os.WriteFile(keepNote, []byte("keep"), 0o644); err != nil {
		t.Fatal(err)
	}
	if before := logger.RecentLogFiles(); len(before) < 2 {
		t.Fatalf("expected multiple .log files before reset, got %v", before)
	}

	if err := logger.ResetLogFiles(); err != nil {
		t.Fatalf("ResetLogFiles failed: %v", err)
	}

	entries, err := logger.Query(Filter{MinLevel: LevelDebug})
	if err != nil {
		t.Fatalf("Query after ResetLogFiles failed: %v", err)
	}
	if len(entries) != 0 {
		t.Fatalf("expected empty ring buffer after ResetLogFiles, got %d entries", len(entries))
	}
	files := logger.RecentLogFiles()
	if len(files) != 1 || filepath.Base(files[0]) != "omniforge-2026-12-23.log" {
		t.Fatalf("expected single clean reopened log file, got %v", files)
	}
	rawBeforeWrite, err := os.ReadFile(files[0])
	if err != nil || len(rawBeforeWrite) != 0 {
		t.Fatalf("expected empty clean log file right after reset, got %q (err=%v)", string(rawBeforeWrite), err)
	}
	if _, err := os.Stat(keepNote); err != nil {
		t.Fatalf("expected non-.log file preserved: %v", err)
	}

	logger.Info("factory", "已恢复出厂设置", "")
	rawAfterWrite, err := os.ReadFile(files[0])
	if err != nil {
		t.Fatal(err)
	}
	content := string(rawAfterWrite)
	if !strings.Contains(content, "已恢复出厂设置") || strings.Contains(content, "历史日志记录") || strings.Contains(content, "次日日志记录") {
		t.Fatalf("unexpected post-reset log file contents: %q", content)
	}
}

func TestFormatLineNoDuplicateDuration(t *testing.T) {
	alreadyInMsg := Entry{
		Timestamp:  "2026-12-22T10:00:00.000Z",
		Level:      LevelInfo,
		Tag:        "executil",
		Message:    "外部工具执行完成: fsck.erofs.exe (pid=42, 2874 ms)",
		DurationMs: 2874,
	}
	line := alreadyInMsg.FormatLine()
	if strings.Count(line, "2874 ms") != 1 {
		t.Fatalf("expected duration text once in FormatLine, got: %s", line)
	}

	missingInMsg := Entry{
		Timestamp:  "2026-12-22T10:00:00.000Z",
		Level:      LevelInfo,
		Tag:        "frontend",
		Message:    "用户点击了一键智能解包",
		DurationMs: 42,
	}
	line2 := missingInMsg.FormatLine()
	if !strings.Contains(line2, "(42 ms)") {
		t.Fatalf("expected FormatLine to append (42 ms) when absent from message, got: %s", line2)
	}
}

func TestSanitizeSubprocessOutputAndLogSubprocess(t *testing.T) {
	logger, err := New(Config{
		LogDir:       filepath.Join(t.TempDir(), "ansi logs"),
		MinLevel:     LevelDebug,
		MaxSizeBytes: 1024 * 1024,
		RingCapacity: 50,
	})
	if err != nil {
		t.Fatalf("New logger failed: %v", err)
	}
	defer logger.Close()

	rawStdout := "\x1b]0;erofs-title\x07\x1b[32mStarting...\x1b[0m\r\n" +
		"\r   \r\n" +
		"Progress 10%\rProgress 50%\r\x1b[1;34mProgress 100%\x1b[0m\r\n" +
		"\x1b]2;done\x1b\\Finished OK\r\n"
	rawStderr := "\x1b[33mWarning:\x1b[0m \rretry 1\rretry 2\r"

	logger.LogSubprocess("mkfs.erofs.exe", "C:/tools/mkfs.erofs.exe", "C:/work", []string{"-z", "lz4hc"}, 77, 1, 0, 2874*time.Millisecond, rawStdout, rawStderr)
	logger.LogToolCall("avbtool", []string{"info_image"}, 0, 150*time.Millisecond, "\x1b[36mChecking...\rDone 100%\x1b[0m")

	entries, err := logger.Query(Filter{MinLevel: LevelDebug})
	if err != nil {
		t.Fatalf("Query failed: %v", err)
	}
	if len(entries) != 2 {
		t.Fatalf("expected 2 entries, got %d", len(entries))
	}

	subLine := entries[0].FormatLine()
	if strings.Contains(subLine, "\x1b") || strings.Contains(subLine, "\r") {
		t.Fatalf("ANSI or CR leaked into subprocess log: %q", subLine)
	}
	if strings.Contains(subLine, "Progress 10%") || strings.Contains(subLine, "Progress 50%") {
		t.Fatalf("intermediate CR progress spam not collapsed: %q", subLine)
	}
	if !strings.Contains(subLine, "Starting...") || !strings.Contains(subLine, "Progress 100%") || !strings.Contains(subLine, "Finished OK") {
		t.Fatalf("expected cleaned stdout lines missing: %q", subLine)
	}
	if !strings.Contains(subLine, "retry 2") || strings.Contains(subLine, "retry 1") {
		t.Fatalf("expected collapsed stderr frame missing: %q", subLine)
	}
	if strings.Count(subLine, "2874 ms") != 1 {
		t.Fatalf("duplicate duration in subprocess FormatLine: %q", subLine)
	}

	toolDetail := entries[1].Detail
	if strings.Contains(toolDetail, "\x1b") || strings.Contains(toolDetail, "\r") || strings.Contains(toolDetail, "Checking...") || !strings.Contains(toolDetail, "Done 100%") {
		t.Fatalf("LogToolCall outputSummary not sanitized properly: %q", toolDetail)
	}
}
