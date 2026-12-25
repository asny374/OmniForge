package app

import (
	"archive/zip"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"time"
	"unicode/utf8"

	wailsruntime "github.com/wailsapp/wails/v2/pkg/runtime"

	"omniforge/internal/core/apperr"
	"omniforge/internal/core/applog"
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

func trimAndCapRunes(raw string, maxRunes int) string {
	trimmed := strings.TrimSpace(raw)
	if maxRunes <= 0 || utf8.RuneCountInString(trimmed) <= maxRunes {
		return trimmed
	}
	runes := []rune(trimmed)
	return string(runes[:maxRunes]) + "...(truncated)"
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

	var tasks []taskqueue.TaskSnapshot
	if s.queue != nil {
		tasks = s.queue.List()
	}
	if tasks == nil {
		tasks = []taskqueue.TaskSnapshot{}
	}

	envSnap := s.collectDiagnosticRuntimeEnv()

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

	if err := writeJSONZipEntry(zw, "ring-entries.json", entries); err != nil {
		_ = zw.Close()
		return 0, apperr.Wrap(apperr.CodeLogPersistFailed, "写入环形日志诊断数据失败。", cleaned, err)
	}
	if err := writeJSONZipEntry(zw, "tasks-snapshot.json", tasks); err != nil {
		_ = zw.Close()
		return 0, apperr.Wrap(apperr.CodeLogPersistFailed, "写入任务队列快照失败。", cleaned, err)
	}
	if err := writeJSONZipEntry(zw, "runtime-env.json", envSnap); err != nil {
		_ = zw.Close()
		return 0, apperr.Wrap(apperr.CodeLogPersistFailed, "写入运行时环境信息失败。", cleaned, err)
	}

	recentLogs := s.logger.RecentLogFiles()
	if len(recentLogs) > diagMaxLogFiles {
		recentLogs = recentLogs[:diagMaxLogFiles]
	}
	usedLogNames := make(map[string]bool, len(recentLogs))
	for _, logPath := range recentLogs {
		base := filepath.Base(logPath)
		if base == "" || base == "." || base == ".." || usedLogNames[strings.ToLower(base)] {
			continue
		}
		usedLogNames[strings.ToLower(base)] = true
		if err := copyLogFileToZip(zw, "logs/"+base, logPath, diagMaxLogFileBytes); err != nil {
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

func (s *Service) collectDiagnosticRuntimeEnv() diagnosticRuntimeEnv {
	var ms runtime.MemStats
	runtime.ReadMemStats(&ms)

	s.workspaceMu.RLock()
	cfg := s.settingsMgr.Get()
	dataRoot := s.dataRoot
	pluginHost := s.pluginHost
	s.workspaceMu.RUnlock()

	var diskPtr *sysinfo.DiskSpaceInfo
	if ds, err := sysinfo.QueryDiskSpace(cfg.Paths.ProjectsDir); err == nil {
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
		DataRoot:     dataRoot,
		ProjectsDir:  cfg.Paths.ProjectsDir,
		ActiveLogDir: s.logger.LogDir(),
		LogLevel:     string(s.logger.MinLevel()),
		ProjectsDisk: diskPtr,
		PluginCount:  pluginCount,
	}
}

func writeJSONZipEntry(zw *zip.Writer, name string, payload any) error {
	raw, err := json.MarshalIndent(payload, "", "  ")
	if err != nil {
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
	_, err = w.Write(raw)
	return err
}

func copyLogFileToZip(zw *zip.Writer, zipName, srcPath string, maxBytes int64) error {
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
	_, err = io.Copy(w, r)
	return err
}
