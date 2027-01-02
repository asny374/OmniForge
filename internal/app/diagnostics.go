package app

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"sort"
	"strings"
	"time"
	"unicode/utf8"

	wailsruntime "github.com/wailsapp/wails/v2/pkg/runtime"

	"omniforge/internal/core/apperr"
	"omniforge/internal/core/applog"
	"omniforge/internal/core/safepath"
	"omniforge/internal/core/sysinfo"
	"omniforge/internal/core/taskqueue"
)

const (
	diagMaxTagRunes     = 64
	diagMaxCallerRunes  = 256
	diagMaxMessageRunes = 4096
	diagMaxDetailRunes  = 16384
	diagMaxLogFiles     = 5
	diagMaxLogFileBytes = 15 << 20 // 15 MiB cap per bundled .log file
)

type diagnosticMemStats struct {
	AllocBytes      uint64 `json:"allocBytes"`
	TotalAllocBytes uint64 `json:"totalAllocBytes"`
	SysBytes        uint64 `json:"sysBytes"`
	HeapAllocBytes  uint64 `json:"heapAllocBytes"`
	HeapSysBytes    uint64 `json:"heapSysBytes"`
	HeapObjects     uint64 `json:"heapObjects"`
	NumGC           uint32 `json:"numGc"`
}

type diagnosticRuntimeEnv struct {
	GeneratedAt  string                 `json:"generatedAt"`
	AppVersion   string                 `json:"appVersion"`
	GoVersion    string                 `json:"goVersion"`
	GOOS         string                 `json:"goos"`
	GOARCH       string                 `json:"goarch"`
	NumCPU       int                    `json:"numCPU"`
	NumGoroutine int                    `json:"numGoroutine"`
	MemStats     diagnosticMemStats     `json:"memStats"`
	DataRoot     string                 `json:"dataRoot"`
	ProjectsDir  string                 `json:"projectsDir"`
	ActiveLogDir string                 `json:"activeLogDir"`
	LogLevel     string                 `json:"logLevel"`
	ProjectsDisk *sysinfo.DiskSpaceInfo `json:"projectsDisk,omitempty"`
	PluginCount  int                    `json:"pluginCount"`
}

// DiagnosticBundlePreview describes the files that will be packaged into a diagnostic ZIP archive.
type DiagnosticBundlePreview struct {
	Files         []string               `json:"files"`
	EntryCount    int                    `json:"entryCount"`
	TaskCount     int                    `json:"taskCount"`
	RedactionNote string                 `json:"redactionNote"`
	RedactionHits applog.RedactionCounts `json:"redactionHits"`
}

type pathReplacement struct {
	from string
	to   string
	re   *regexp.Regexp
}

type diagnosticRedactor struct {
	rules        []pathReplacement
	dataRoot     string
	projectsDir  string
	activeLogDir string
	homeToken    string
}

func (s *Service) newDiagnosticRedactor() *diagnosticRedactor {
	s.workspaceMu.RLock()
	cfg := s.settingsMgr.Get()
	dataRoot := s.dataRoot
	s.workspaceMu.RUnlock()

	activeLogDir := s.logger.LogDir()
	homeToken := "~"
	if runtime.GOOS == "windows" {
		homeToken = "%USERPROFILE%"
	}

	r := &diagnosticRedactor{
		dataRoot:     filepath.Clean(dataRoot),
		projectsDir:  filepath.Clean(cfg.Paths.ProjectsDir),
		activeLogDir: filepath.Clean(activeLogDir),
		homeToken:    homeToken,
	}

	addVariants := func(rawPath, replacement string) {
		trimmed := strings.TrimSpace(rawPath)
		if trimmed == "" || trimmed == "." || trimmed == string(filepath.Separator) {
			return
		}
		candidates := []string{filepath.Clean(trimmed)}
		if expanded := sysinfo.ExpandLongPath(trimmed); expanded != "" && expanded != candidates[0] {
			candidates = append(candidates, filepath.Clean(expanded))
		}
		seen := make(map[string]bool)
		addOne := func(from, to string) {
			if from == "" || seen[from] {
				return
			}
			seen[from] = true
			var re *regexp.Regexp
			if runtime.GOOS == "windows" {
				re, _ = regexp.Compile("(?i)" + regexp.QuoteMeta(from))
			}
			r.rules = append(r.rules, pathReplacement{from: from, to: to, re: re})
		}
		for _, c := range candidates {
			addOne(c, replacement)
			if strings.Contains(c, `\`) {
				// JSON-escaped and fmt %q forms inside logs.
				addOne(strings.ReplaceAll(c, `\`, `\\`), strings.ReplaceAll(replacement, `\`, `\\`))
				addOne(filepath.ToSlash(c), filepath.ToSlash(replacement))
			}
		}
	}

	// Replace more specific directories first (sorted by length descending below).
	addVariants(r.projectsDir, r.relativeDirDisplay(r.projectsDir, "<ProjectsDir>"))
	addVariants(r.activeLogDir, r.relativeDirDisplay(r.activeLogDir, "<LogDir>"))
	addVariants(r.dataRoot, "<OmniForge_Data>")

	if homeDir, err := os.UserHomeDir(); err == nil && strings.TrimSpace(homeDir) != "" {
		addVariants(homeDir, homeToken)
	}

	sort.Slice(r.rules, func(i, j int) bool {
		return len(r.rules[i].from) > len(r.rules[j].from)
	})
	return r
}

func (r *diagnosticRedactor) relativeDirDisplay(target, externalTag string) string {
	cleanTarget := filepath.Clean(strings.TrimSpace(target))
	if cleanTarget == "" || cleanTarget == "." {
		return externalTag
	}
	if r.dataRoot != "" {
		if pathIdentity(cleanTarget) == pathIdentity(r.dataRoot) {
			return "<OmniForge_Data>"
		}
		if rel, err := filepath.Rel(sysinfo.ExpandLongPath(r.dataRoot), sysinfo.ExpandLongPath(cleanTarget)); err == nil &&
			rel != "" && rel != "." && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
			red, _ := applog.RedactPrivacyData(filepath.ToSlash(filepath.Join("<OmniForge_Data>", rel)))
			return red
		}
	}
	base := filepath.Base(cleanTarget)
	if base == "" || base == "." || base == string(filepath.Separator) {
		return externalTag
	}
	redBase, _ := applog.RedactPrivacyData(base)
	return externalTag + "/" + redBase
}

func (r *diagnosticRedactor) redactText(input string) string {
	if r == nil || input == "" {
		return input
	}
	out := input
	for _, rule := range r.rules {
		if runtime.GOOS == "windows" {
			if rule.re != nil {
				out = rule.re.ReplaceAllLiteralString(out, rule.to)
			} else {
				out = replaceAllFold(out, rule.from, rule.to)
			}
		} else {
			out = strings.ReplaceAll(out, rule.from, rule.to)
		}
	}
	redacted, _ := applog.RedactPrivacyData(out)
	return redacted
}

func replaceAllFold(s, old, replacement string) string {
	if old == "" || s == "" {
		return s
	}
	re, err := regexp.Compile("(?i)" + regexp.QuoteMeta(old))
	if err != nil {
		return s
	}
	return re.ReplaceAllLiteralString(s, replacement)
}

func (s *Service) diagnosticLogFilePaths() []string {
	recentLogs := s.logger.RecentLogFiles()
	if len(recentLogs) > diagMaxLogFiles {
		recentLogs = recentLogs[:diagMaxLogFiles]
	}
	usedLogNames := make(map[string]bool, len(recentLogs))
	selected := make([]string, 0, len(recentLogs))
	for _, logPath := range recentLogs {
		base := filepath.Base(logPath)
		if base == "" || base == "." || base == ".." || usedLogNames[strings.ToLower(base)] {
			continue
		}
		usedLogNames[strings.ToLower(base)] = true
		selected = append(selected, logPath)
	}
	return selected
}

func accumulateEntryRedactionHits(hits *applog.RedactionCounts, entries []applog.Entry) {
	for _, e := range entries {
		for _, field := range []string{e.Tag, e.ErrorCode, e.Source, e.TaskID, e.Translation, e.Caller, e.Message, e.Detail} {
			if field != "" {
				_, c := applog.RedactPrivacyData(field)
				hits.Add(c)
			}
		}
	}
}

func accumulateTaskRedactionHits(hits *applog.RedactionCounts, tasks []taskqueue.TaskSnapshot) {
	for _, t := range tasks {
		for _, field := range []string{t.ID, t.Kind, t.Title, t.StageText} {
			if field != "" {
				_, c := applog.RedactPrivacyData(field)
				hits.Add(c)
			}
		}
		if t.PublicError != nil {
			for _, field := range []string{t.PublicError.Code, t.PublicError.RuleID, t.PublicError.UserMessage} {
				if field != "" {
					_, c := applog.RedactPrivacyData(field)
					hits.Add(c)
				}
			}
		}
	}
}

func accumulateFileRedactionHits(hits *applog.RedactionCounts, filePath string, maxBytes int64) {
	if safepath.CheckNoLinks(filePath) != nil {
		return
	}
	f, err := os.Open(filePath)
	if err != nil {
		return
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil || !st.Mode().IsRegular() {
		return
	}
	var r io.Reader = f
	if maxBytes > 0 && st.Size() > maxBytes {
		if _, sErr := f.Seek(st.Size()-maxBytes, io.SeekStart); sErr == nil {
			r = io.LimitReader(f, maxBytes)
		}
	}
	raw, err := io.ReadAll(r)
	if err != nil || len(raw) == 0 {
		return
	}
	text := string(raw)
	if maxBytes > 0 && st.Size() > maxBytes {
		if nl := strings.IndexByte(text, '\n'); nl >= 0 && nl+1 < len(text) {
			text = text[nl+1:]
		}
	}
	_, c := applog.RedactPrivacyData(text)
	hits.Add(c)
}

// PreviewDiagnosticBundle returns the exact file manifest and redaction notice shown to the user before export.
func (s *Service) PreviewDiagnosticBundle(filter applog.Filter) Response[DiagnosticBundlePreview] {
	entries, err := s.logger.Query(filter)
	if err != nil {
		return errResp[DiagnosticBundlePreview](s.logger, "diagnostics", err)
	}
	var tasks []taskqueue.TaskSnapshot
	if s.queue != nil {
		tasks = s.queue.List()
	}
	files := []string{
		"ring-entries.json",
		"tasks-snapshot.json",
		"runtime-env.json",
	}
	logPaths := s.diagnosticLogFilePaths()
	for _, logPath := range logPaths {
		files = append(files, "logs/"+filepath.Base(logPath))
	}
	homePlaceholder := "~"
	if runtime.GOOS == "windows" {
		homePlaceholder = "%USERPROFILE%"
	}
	var hits applog.RedactionCounts
	accumulateEntryRedactionHits(&hits, entries)
	accumulateTaskRedactionHits(&hits, tasks)
	for _, logPath := range logPaths {
		accumulateFileRedactionHits(&hits, logPath, diagMaxLogFileBytes)
	}
	return okResp(DiagnosticBundlePreview{
		Files:      files,
		EntryCount: len(entries),
		TaskCount:  len(tasks),
		RedactionNote: fmt.Sprintf(
			"导出前自动脱敏主目录（%s）、凭据、设备序列号（ro.serialno）、IMEI/MEID、IP、Wi-Fi SSID 与邮箱。",
			homePlaceholder,
		),
		RedactionHits: hits,
	})
}

func trimAndCapRunes(raw string, maxRunes int) string {
	trimmed := strings.TrimSpace(raw)
	if maxRunes <= 0 || utf8.RuneCountInString(trimmed) <= maxRunes {
		return trimmed
	}
	runes := []rune(trimmed)
	return string(runes[:maxRunes]) + "...(truncated)"
}

// UserActionEvent represents a single UI interaction / navigation action recorded from the frontend.
type UserActionEvent struct {
	Action string `json:"action"`
	Target string `json:"target,omitempty"`
	Detail string `json:"detail,omitempty"`
}

// LogUserAction records a structured user interaction entry into the unified Go applog ring and disk log.
func (s *Service) LogUserAction(action, target, detail string) Response[bool] {
	cleanAction := trimAndCapRunes(action, 512)
	if cleanAction == "" {
		return okResp(false)
	}
	cleanTarget := trimAndCapRunes(target, diagMaxCallerRunes)
	cleanDetail := trimAndCapRunes(detail, 2048)
	s.logger.LogWithMeta(
		applog.EntryMeta{
			Caller: cleanTarget,
			Source: "user",
		},
		applog.LevelInfo,
		"user_action",
		"",
		"[操作] "+cleanAction,
		cleanDetail,
	)
	return okResp(true)
}

// LogUserActionBatch records a batch of frontend user interaction events in chronological order.
func (s *Service) LogUserActionBatch(events []UserActionEvent) Response[int] {
	if len(events) == 0 {
		return okResp(0)
	}
	const maxBatch = 100
	if len(events) > maxBatch {
		events = events[len(events)-maxBatch:]
	}
	recorded := 0
	for _, ev := range events {
		cleanAction := trimAndCapRunes(ev.Action, 512)
		if cleanAction == "" {
			continue
		}
		cleanTarget := trimAndCapRunes(ev.Target, diagMaxCallerRunes)
		cleanDetail := trimAndCapRunes(ev.Detail, 2048)
		s.logger.LogWithMeta(
			applog.EntryMeta{
				Caller: cleanTarget,
				Source: "user",
			},
			applog.LevelInfo,
			"user_action",
			"",
			"[操作] "+cleanAction,
			cleanDetail,
		)
		recorded++
	}
	return okResp(recorded)
}

// LogFrontendDiagnostic records a structured frontend diagnostic log entry into the unified Go applog ring and disk log.
func (s *Service) LogFrontendDiagnostic(level, tag, caller, message, detail string, durationMs int64) Response[bool] {
	cleanMsg := trimAndCapRunes(message, diagMaxMessageRunes)
	if cleanMsg == "" {
		return errResp[bool](s.logger, "frontend", apperr.New(apperr.CodeInvalidPath, "诊断日志消息不能为空。", "empty frontend diagnostic message"))
	}
	cleanTag := trimAndCapRunes(tag, diagMaxTagRunes)
	if cleanTag == "" {
		cleanTag = "frontend"
	}
	cleanCaller := trimAndCapRunes(caller, diagMaxCallerRunes)
	cleanDetail := trimAndCapRunes(detail, diagMaxDetailRunes)
	if durationMs < 0 {
		durationMs = 0
	}
	s.logger.LogWithMeta(
		applog.EntryMeta{
			Caller:     cleanCaller,
			DurationMs: durationMs,
			Source:     "app",
		},
		applog.ParseLevel(level),
		cleanTag,
		"",
		cleanMsg,
		cleanDetail,
	)
	return okResp(true)
}

// LogFrontendRPC records a frontend-to-Go RPC timing and status audit entry.
func (s *Service) LogFrontendRPC(method, argsSummary string, durationMs int64, ok bool, errCode string) Response[bool] {
	cleanMethod := trimAndCapRunes(method, 128)
	if cleanMethod == "" {
		return errResp[bool](s.logger, "rpc", apperr.New(apperr.CodeInvalidPath, "RPC 方法名不能为空。", "empty rpc method"))
	}
	if durationMs < 0 {
		durationMs = 0
	}
	cleanArgs := trimAndCapRunes(argsSummary, 1024)
	cleanErrCode := trimAndCapRunes(errCode, 64)
	s.logger.LogRPC(cleanMethod, cleanArgs, time.Duration(durationMs)*time.Millisecond, ok, cleanErrCode)
	return okResp(true)
}

// SetLogLevelQuick immediately updates the persisted and active runtime log level without a restart.
func (s *Service) SetLogLevelQuick(level string) Response[string] {
	s.workspaceMu.Lock()
	defer s.workspaceMu.Unlock()

	parsed := applog.ParseLevel(level)
	prev := s.settingsMgr.Get()
	next := prev
	next.Logging.Level = string(parsed)
	saved, err := s.settingsMgr.Update(next)
	if err != nil {
		return errResp[string](s.logger, "settings", err)
	}
	if logErr := s.logger.UpdateConfig(
		saved.Logging.LogDir,
		parsed,
		int64(saved.Logging.MaxSizeMB)*1024*1024,
	); logErr != nil {
		_, _ = s.settingsMgr.Update(prev)
		return errResp[string](s.logger, "settings", logErr)
	}
	s.emitEvent("settings:changed", s.buildBootstrapState())
	s.logger.Info("settings", fmt.Sprintf("程序日志级别已快速切换为 %s", parsed), fmt.Sprintf("prev=%s next=%s", prev.Logging.Level, parsed))
	return okResp(string(parsed))
}

// ExportDiagnosticBundleDialog prompts the user with a native Save dialog and exports a code-level diagnostic ZIP bundle.
func (s *Service) ExportDiagnosticBundleDialog(filter applog.Filter) Response[string] {
	ctx := s.wailsCtx()
	if ctx == nil {
		return errResp[string](s.logger, "diagnostics", apperr.New(apperr.CodeInternalError, "桌面窗口上下文尚未就绪。", "nil wails context"))
	}
	defaultName := fmt.Sprintf("omniforge-diag-%s.zip", time.Now().Format("20060102-150405"))
	chosen, err := wailsruntime.SaveFileDialog(ctx, wailsruntime.SaveDialogOptions{
		Title:           "导出代码级诊断包",
		DefaultFilename: defaultName,
		Filters: []wailsruntime.FileFilter{
			{DisplayName: "诊断压缩包 (*.zip)", Pattern: "*.zip"},
		},
	})
	if err != nil {
		return errResp[string](s.logger, "diagnostics", apperr.Wrap(apperr.CodeLogPersistFailed, "打开诊断包保存对话框失败。", "", err))
	}
	if strings.TrimSpace(chosen) == "" {
		return okResp("")
	}
	count, zipErr := s.BuildDiagnosticBundleZip(chosen, filter)
	if zipErr != nil {
		return errResp[string](s.logger, "diagnostics", zipErr)
	}
	s.logger.Info("diagnostics", fmt.Sprintf("已导出代码级诊断包（含 %d 条日志记录）", count), fmt.Sprintf("dest=%s", chosen))
	return okResp(chosen)
}

// BuildDiagnosticBundleZip atomically builds a diagnostic ZIP archive containing filtered ring entries,
// task queue snapshots, runtime environment telemetry, and up to the 5 latest rotated disk log files.
func (s *Service) BuildDiagnosticBundleZip(destPath string, filter applog.Filter) (int, error) {
	cleaned := filepath.Clean(strings.TrimSpace(destPath))
	if cleaned == "" || cleaned == "." {
		return 0, apperr.New(apperr.CodeInvalidPath, "诊断包保存路径不能为空。", "empty destPath")
	}

	entries, err := s.logger.Query(filter)
	if err != nil {
		return 0, err
	}
	if entries == nil {
		entries = []applog.Entry{}
	}

	redactor := s.newDiagnosticRedactor()

	redactedEntries := make([]applog.Entry, len(entries))
	for i, e := range entries {
		e.Tag = redactor.redactText(e.Tag)
		e.ErrorCode = redactor.redactText(e.ErrorCode)
		e.Source = redactor.redactText(e.Source)
		e.TaskID = redactor.redactText(e.TaskID)
		e.Translation = redactor.redactText(e.Translation)
		e.Caller = redactor.redactText(e.Caller)
		e.Message = redactor.redactText(e.Message)
		e.Detail = redactor.redactText(e.Detail)
		redactedEntries[i] = e
	}

	var tasks []taskqueue.TaskSnapshot
	if s.queue != nil {
		tasks = s.queue.List()
	}
	if tasks == nil {
		tasks = []taskqueue.TaskSnapshot{}
	}
	redactedTasks := make([]taskqueue.TaskSnapshot, len(tasks))
	for i, t := range tasks {
		t.ID = redactor.redactText(t.ID)
		t.Kind = redactor.redactText(t.Kind)
		t.Title = redactor.redactText(t.Title)
		t.StageText = redactor.redactText(t.StageText)
		if t.PublicError != nil {
			pe := *t.PublicError
			pe.Code = redactor.redactText(pe.Code)
			pe.RuleID = redactor.redactText(pe.RuleID)
			pe.UserMessage = redactor.redactText(pe.UserMessage)
			t.PublicError = &pe
		}
		// Omit arbitrary ResultData payload paths from exported snapshots to avoid leaking raw file paths.
		t.ResultData = nil
		redactedTasks[i] = t
	}

	envSnap := s.collectDiagnosticRuntimeEnv(redactor)

	parentDir := filepath.Dir(cleaned)
	if err := os.MkdirAll(parentDir, 0o755); err != nil {
		return 0, apperr.Wrap(apperr.CodeLogPersistFailed, "无法创建诊断包保存目录。", parentDir, err)
	}

	tmpFile, err := os.CreateTemp(parentDir, ".omniforge-diag-*.zip.tmp")
	if err != nil {
		return 0, apperr.Wrap(apperr.CodeLogPersistFailed, "无法创建临时诊断压缩包文件。", parentDir, err)
	}
	tmpPath := tmpFile.Name()
	committed := false
	defer func() {
		if !committed {
			_ = tmpFile.Close()
			_ = os.Remove(tmpPath)
		}
	}()

	zw := zip.NewWriter(tmpFile)

	if err := writeJSONZipEntry(zw, "ring-entries.json", redactedEntries); err != nil {
		_ = zw.Close()
		return 0, apperr.Wrap(apperr.CodeLogPersistFailed, "写入环形日志诊断数据失败。", cleaned, err)
	}
	if err := writeJSONZipEntry(zw, "tasks-snapshot.json", redactedTasks); err != nil {
		_ = zw.Close()
		return 0, apperr.Wrap(apperr.CodeLogPersistFailed, "写入任务队列快照失败。", cleaned, err)
	}
	if err := writeJSONZipEntry(zw, "runtime-env.json", envSnap); err != nil {
		_ = zw.Close()
		return 0, apperr.Wrap(apperr.CodeLogPersistFailed, "写入运行时环境信息失败。", cleaned, err)
	}

	for _, logPath := range s.diagnosticLogFilePaths() {
		base := filepath.Base(logPath)
		if err := copyLogFileToZip(zw, "logs/"+base, logPath, diagMaxLogFileBytes, redactor); err != nil {
			// Best-effort per rotated log file so a transient lock never blocks diagnostic export
			continue
		}
	}

	if err := zw.Close(); err != nil {
		return 0, apperr.Wrap(apperr.CodeLogPersistFailed, "封装诊断压缩包失败。", cleaned, err)
	}
	if err := tmpFile.Close(); err != nil {
		return 0, apperr.Wrap(apperr.CodeLogPersistFailed, "关闭临时诊断压缩包失败。", cleaned, err)
	}
	if err := os.Rename(tmpPath, cleaned); err != nil {
		return 0, apperr.Wrap(apperr.CodeLogPersistFailed, "无法将诊断压缩包落盘到目标路径。", cleaned, err)
	}
	committed = true
	return len(entries), nil
}

func (s *Service) collectDiagnosticRuntimeEnv(redactor *diagnosticRedactor) diagnosticRuntimeEnv {
	var ms runtime.MemStats
	runtime.ReadMemStats(&ms)

	s.workspaceMu.RLock()
	cfg := s.settingsMgr.Get()
	pluginHost := s.pluginHost
	s.workspaceMu.RUnlock()

	var diskPtr *sysinfo.DiskSpaceInfo
	if ds, err := sysinfo.QueryDiskSpace(cfg.Paths.ProjectsDir); err == nil {
		ds.TargetPath = redactor.relativeDirDisplay(ds.TargetPath, "<ProjectsDir>")
		ds.ResolvedAnchor = redactor.redactText(ds.ResolvedAnchor)
		diskPtr = &ds
	}

	pluginCount := 0
	if pluginHost != nil {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		if plugins, err := pluginHost.Discover(ctx); err == nil {
			pluginCount = len(plugins)
		}
		cancel()
	}

	return diagnosticRuntimeEnv{
		GeneratedAt:  time.Now().Format(time.RFC3339),
		AppVersion:   AppVersion,
		GoVersion:    runtime.Version(),
		GOOS:         runtime.GOOS,
		GOARCH:       runtime.GOARCH,
		NumCPU:       runtime.NumCPU(),
		NumGoroutine: runtime.NumGoroutine(),
		MemStats: diagnosticMemStats{
			AllocBytes:      ms.Alloc,
			TotalAllocBytes: ms.TotalAlloc,
			SysBytes:        ms.Sys,
			HeapAllocBytes:  ms.HeapAlloc,
			HeapSysBytes:    ms.HeapSys,
			HeapObjects:     ms.HeapObjects,
			NumGC:           ms.NumGC,
		},
		DataRoot:     "<OmniForge_Data>",
		ProjectsDir:  redactor.relativeDirDisplay(cfg.Paths.ProjectsDir, "<ProjectsDir>"),
		ActiveLogDir: redactor.relativeDirDisplay(s.logger.LogDir(), "<LogDir>"),
		LogLevel:     string(s.logger.MinLevel()),
		ProjectsDisk: diskPtr,
		PluginCount:  pluginCount,
	}
}

func writeJSONZipEntry(zw *zip.Writer, name string, payload any) error {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	enc.SetIndent("", "  ")
	if err := enc.Encode(payload); err != nil {
		return err
	}
	hdr := &zip.FileHeader{
		Name:     name,
		Method:   zip.Deflate,
		Modified: time.Now(),
	}
	w, err := zw.CreateHeader(hdr)
	if err != nil {
		return err
	}
	_, err = w.Write(buf.Bytes())
	return err
}

func copyLogFileToZip(zw *zip.Writer, zipName, srcPath string, maxBytes int64, redactor *diagnosticRedactor) error {
	if err := safepath.CheckNoLinks(srcPath); err != nil {
		return err
	}
	f, err := os.Open(srcPath)
	if err != nil {
		return err
	}
	defer f.Close()

	st, err := f.Stat()
	if err != nil || !st.Mode().IsRegular() {
		return fmt.Errorf("not a regular file: %s", srcPath)
	}

	hdr := &zip.FileHeader{
		Name:     zipName,
		Method:   zip.Deflate,
		Modified: st.ModTime(),
	}
	w, err := zw.CreateHeader(hdr)
	if err != nil {
		return err
	}

	var r io.Reader = f
	if maxBytes > 0 {
		r = io.LimitReader(f, maxBytes)
	}
	raw, err := io.ReadAll(r)
	if err != nil {
		return err
	}
	redacted := redactor.redactText(string(raw))
	_, err = io.WriteString(w, redacted)
	return err
}
