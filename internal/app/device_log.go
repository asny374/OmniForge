package app

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	wailsruntime "github.com/wailsapp/wails/v2/pkg/runtime"

	"omniforge/internal/core/apperr"
	"omniforge/internal/core/applog"
	"omniforge/internal/core/debloat"
	"omniforge/internal/core/devicelog"
	"omniforge/internal/core/safepath"
	"omniforge/internal/core/sysmodule"
)

const (
	deviceLogsDir        = "device-logs"
	logDictionaryRelPath = "config/log-dictionary.json"
	maxInMemDeviceLines  = 20000
)

// DeviceLogStatus describes the live or replayed state of the ADB Device Log module.
type DeviceLogStatus struct {
	Capturing    bool   `json:"capturing"`
	Serial       string `json:"serial,omitempty"`
	Backend      string `json:"backend,omitempty"`
	SourceFile   string `json:"sourceFile,omitempty"`
	TotalLines   int64  `json:"totalLines"`
	DroppedLines int64  `json:"droppedLines"`
	CrashCount   int    `json:"crashCount"`
	LastError    string `json:"lastError,omitempty"`
}

// DeviceLogReplayResult is returned when opening a saved log file for offline replay & analysis.
type DeviceLogReplayResult struct {
	SourceFile string                `json:"sourceFile"`
	Entries    []applog.Entry        `json:"entries"`
	Analysis   devicelog.LogAnalysis `json:"analysis"`
	Status     DeviceLogStatus       `json:"status"`
}

// DeviceLogExportResult summarizes an exported raw or dictionary-translated device log file.
type DeviceLogExportResult struct {
	OutputPath   string `json:"outputPath"`
	Translated   bool   `json:"translated"`
	TotalLines   int    `json:"totalLines"`
	MatchedLines int    `json:"matchedLines"`
}

// DeviceLogRetranslateResult returns re-translated viewer entries after dictionary updates.
type DeviceLogRetranslateResult struct {
	Entries         []applog.Entry `json:"entries"`
	TotalLines      int            `json:"totalLines"`
	TranslatedLines int            `json:"translatedLines"`
}

// LogDictMergeResult summarizes merging newly shipped builtin glossary entries with user custom entries.
type LogDictMergeResult struct {
	Entries    []devicelog.DictEntry `json:"entries"`
	AddedCount int                   `json:"addedCount"`
}

type deviceLogManager struct {
	opMu         sync.Mutex
	mu           sync.Mutex
	sessionID    uint64
	capturing    bool
	cancel       context.CancelFunc
	done         chan struct{}
	flushFn      func()
	closeRawFn   func()
	serial       string
	backend      string
	sourceFile   string
	lastError    string
	nextID       uint64
	totalLines   atomic.Int64
	droppedLines atomic.Int64
	lines        []devicelog.ParsedLine
	translator   *devicelog.Translator
}

func newDeviceLogManager() *deviceLogManager {
	return &deviceLogManager{}
}

func (m *deviceLogManager) isSession(sid uint64) bool {
	m.mu.Lock()
	ok := m.sessionID == sid
	m.mu.Unlock()
	return ok
}

func (m *deviceLogManager) stopLocked() {
	m.mu.Lock()
	m.sessionID++
	cancel := m.cancel
	done := m.done
	closeRaw := m.closeRawFn
	m.cancel = nil
	m.done = nil
	m.flushFn = nil
	m.closeRawFn = nil
	m.capturing = false
	m.mu.Unlock()
	if cancel != nil {
		cancel()
	}
	if done != nil {
		select {
		case <-done:
		case <-time.After(2 * time.Second):
		}
	}
	// Guarantee the raw log file handle is flushed and closed immediately on stop even if
	// an unresponsive underlying reader has not yet returned. Because sessionID was already
	// incremented above, any late callbacks from the old generation are discarded before I/O.
	if closeRaw != nil {
		closeRaw()
	}
}

func (m *deviceLogManager) stop() {
	m.opMu.Lock()
	defer m.opMu.Unlock()
	m.stopLocked()
}

func (m *deviceLogManager) reset() {
	m.opMu.Lock()
	defer m.opMu.Unlock()
	m.stopLocked()
	m.mu.Lock()
	m.serial = ""
	m.backend = ""
	m.sourceFile = ""
	m.lastError = ""
	m.nextID = 0
	m.lines = nil
	m.translator = nil
	m.flushFn = nil
	m.closeRawFn = nil
	m.capturing = false
	m.cancel = nil
	m.done = nil
	m.totalLines.Store(0)
	m.droppedLines.Store(0)
	m.mu.Unlock()
}

func (m *deviceLogManager) flushLiveWriter() {
	m.mu.Lock()
	fn := m.flushFn
	m.mu.Unlock()
	if fn != nil {
		fn()
	}
}

func (m *deviceLogManager) statusSnapshot() DeviceLogStatus {
	m.mu.Lock()
	defer m.mu.Unlock()
	crashes := 0
	for _, l := range m.lines {
		if l.IsCrash {
			crashes++
		}
	}
	return DeviceLogStatus{
		Capturing:    m.capturing,
		Serial:       m.serial,
		Backend:      m.backend,
		SourceFile:   m.sourceFile,
		TotalLines:   m.totalLines.Load(),
		DroppedLines: m.droppedLines.Load(),
		CrashCount:   crashes,
		LastError:    m.lastError,
	}
}

func (s *Service) newADBClient(backend, adbPath, serverAddr string) *devicelog.Client {
	return &devicelog.Client{
		Backend:    backend,
		ServerAddr: serverAddr,
		ADBPath:    adbPath,
		Runner:     s.runner,
	}
}

func (s *Service) dictionaryPath() string {
	return filepath.Join(s.dataRoot, filepath.FromSlash(logDictionaryRelPath))
}

func (s *Service) activeTranslator() *devicelog.Translator {
	s.devLog.mu.Lock()
	tr := s.devLog.translator
	s.devLog.mu.Unlock()
	if tr != nil {
		return tr
	}
	entries, err := devicelog.LoadDictionary(s.dictionaryPath())
	if err != nil {
		entries = devicelog.BuiltinDictionary()
	}
	compiled, err := devicelog.NewTranslator(entries)
	if err != nil {
		compiled, _ = devicelog.NewTranslator(devicelog.BuiltinDictionary())
	}
	s.devLog.mu.Lock()
	if s.devLog.translator == nil {
		s.devLog.translator = compiled
	} else {
		compiled = s.devLog.translator
	}
	s.devLog.mu.Unlock()
	return compiled
}

func (s *Service) reloadTranslator(entries []devicelog.DictEntry) {
	if compiled, err := devicelog.NewTranslator(entries); err == nil {
		s.devLog.mu.Lock()
		s.devLog.translator = compiled
		s.devLog.mu.Unlock()
	}
}

// ListADBDevices discovers connected USB/wireless ADB devices (strictly read-only).
func (s *Service) ListADBDevices(backend, adbPath, serverAddr string) Response[[]devicelog.DeviceSummary] {
	client := s.newADBClient(backend, adbPath, serverAddr)
	devs, err := client.ListDevices(context.Background())
	if err != nil {
		return errResp[[]devicelog.DeviceSummary](s.logger, "devicelog", err)
	}
	if devs == nil {
		devs = []devicelog.DeviceSummary{}
	}
	s.logger.Info("devicelog", fmt.Sprintf("ADB 设备扫描完成（发现 %d 台）", len(devs)),
		fmt.Sprintf("backend=%s serverAddr=%s adbPath=%q devices=%+v", backend, serverAddr, adbPath, devs))
	return okResp(devs)
}

// PairADBWireless pairs an Android 11+ wireless debugging device (`host:port` + pairing code).
func (s *Service) PairADBWireless(backend, adbPath, serverAddr, addr, code string) Response[string] {
	client := s.newADBClient(backend, adbPath, serverAddr)
	out, err := client.PairWireless(context.Background(), addr, code)
	if err != nil {
		return errResp[string](s.logger, "devicelog", err)
	}
	s.logger.Info("devicelog", fmt.Sprintf("ADB 无线配对请求已响应 (%s)", addr), out)
	return okResp(out)
}

// ConnectADBWireless connects to a wireless ADB endpoint (`host:port`).
func (s *Service) ConnectADBWireless(backend, adbPath, serverAddr, addr string) Response[string] {
	client := s.newADBClient(backend, adbPath, serverAddr)
	out, err := client.ConnectWireless(context.Background(), addr)
	if err != nil {
		return errResp[string](s.logger, "devicelog", err)
	}
	s.logger.Info("devicelog", fmt.Sprintf("ADB 无线连接请求已响应 (%s)", addr), out)
	return okResp(out)
}

// GetADBDeviceInfo reads comprehensive strictly read-only device overview, mounts, battery, and dmesg accessibility.
func (s *Service) GetADBDeviceInfo(backend, adbPath, serverAddr, serial string) Response[devicelog.DeviceInfo] {
	client := s.newADBClient(backend, adbPath, serverAddr)
	t0 := time.Now()
	info, err := client.ReadDeviceInfo(context.Background(), serial)
	if err != nil {
		return errResp[devicelog.DeviceInfo](s.logger, "devicelog", err)
	}
	s.logger.Info("devicelog", fmt.Sprintf("已采集设备概览: %s %s (%s, %d ms)", info.Brand, info.Model, serial, time.Since(t0).Milliseconds()),
		fmt.Sprintf("backend=%s serial=%s android=%s(API %s) soc=%s selinux=%s bl=%s slot=%s mem=%s partitions=%d props=%d dmesg=%t",
			info.BackendUsed, serial, info.AndroidVersion, info.SDKVersion, info.SoCModel, info.SELinuxMode, info.BootloaderState, info.CurrentSlot, info.MemTotal, len(info.Partitions), info.AllPropsCount, info.DmesgAvailable))
	return okResp(*info)
}

// ExportDeviceInfoDialog saves the current Android device overview snapshot as formatted JSON.
func (s *Service) ExportDeviceInfoDialog(info devicelog.DeviceInfo) Response[string] {
	if strings.TrimSpace(info.Serial) == "" && strings.TrimSpace(info.Brand) == "" && strings.TrimSpace(info.Model) == "" && info.AllPropsCount == 0 {
		return errResp[string](s.logger, "devicelog", apperr.New(apperr.CodeInvalidPath, "当前没有已读取的设备全景信息，请先连接 ADB 设备并读取设备概览。", ""))
	}
	ctx := s.wailsCtx()
	if ctx == nil {
		return errResp[string](s.logger, "devicelog", apperr.New(apperr.CodeInternalError, "桌面窗口尚未就绪。", "nil wailsCtx"))
	}
	safeDev := strings.NewReplacer(":", "_", "/", "_", "\\", "_", " ", "_").Replace(info.DeviceCode)
	if safeDev == "" || safeDev == "未读到" {
		safeDev = "android"
	}
	dst, err := wailsruntime.SaveFileDialog(ctx, wailsruntime.SaveDialogOptions{
		Title:           "导出安卓设备全景概览 (JSON)",
		DefaultFilename: fmt.Sprintf("device-overview-%s-%s.json", safeDev, time.Now().Format("20060102-150405")),
		Filters:         []wailsruntime.FileFilter{{DisplayName: "JSON 文件 (*.json)", Pattern: "*.json"}},
	})
	if err != nil {
		return errResp[string](s.logger, "devicelog", apperr.Wrap(apperr.CodeInvalidPath, "打开保存对话框失败。", "", err))
	}
	if strings.TrimSpace(dst) == "" {
		return okResp("")
	}
	raw, err := json.MarshalIndent(info, "", "  ")
	if err != nil {
		return errResp[string](s.logger, "devicelog", apperr.Wrap(apperr.CodeInternalError, "序列化设备概览失败。", "", err))
	}
	cleanDst := filepath.Clean(dst)
	if err := os.WriteFile(cleanDst, raw, 0o644); err != nil {
		return errResp[string](s.logger, "devicelog", apperr.Wrap(apperr.CodeLogPersistFailed, "写入设备概览 JSON 失败。", cleanDst, err))
	}
	s.logger.Info("devicelog", fmt.Sprintf("已导出设备全景概览 (%d 项属性)", info.AllPropsCount), cleanDst)
	return okResp(cleanDst)
}

func validateReadOnlyLogcatFilter(filterSpec string) error {
	trimmed := strings.TrimSpace(filterSpec)
	if trimmed == "" {
		return nil
	}
	if strings.ContainsAny(trimmed, ";|&`$><\r\n\x00'\"()\\") {
		return apperr.New(apperr.CodeInvalidPath, "logcat 过滤表达式包含非法 Shell 控制字符（仅允许只读过滤参数）。", filterSpec)
	}
	tokens := strings.Fields(trimmed)
	expectValue := ""
	for _, tok := range tokens {
		if expectValue != "" {
			if strings.HasPrefix(tok, "-") {
				return apperr.New(apperr.CodeInvalidPath, fmt.Sprintf("logcat 参数 %s 缺少有效的参数值。", expectValue), filterSpec)
			}
			if expectValue == "-b" && !isValidLogcatBufferList(tok) {
				return apperr.New(apperr.CodeInvalidPath, "logcat -b 缓冲区名称无效。", tok)
			}
			if (expectValue == "--pid" || expectValue == "--uid" || expectValue == "-m") && !isPositiveDigits(tok) {
				return apperr.New(apperr.CodeInvalidPath, fmt.Sprintf("logcat 参数 %s 仅接受数字值。", expectValue), tok)
			}
			expectValue = ""
			continue
		}
		if strings.HasPrefix(tok, "-") {
			switch tok {
			case "-s", "-d":
				continue
			case "-b", "-t", "-T", "-m", "-e", "-v", "--pid", "--uid":
				expectValue = tok
				continue
			}
			switch {
			case strings.HasPrefix(tok, "--buffer="):
				if !isValidLogcatBufferList(strings.TrimPrefix(tok, "--buffer=")) {
					return apperr.New(apperr.CodeInvalidPath, "logcat --buffer 缓冲区名称无效。", tok)
				}
			case strings.HasPrefix(tok, "-b") && len(tok) > 2:
				if !isValidLogcatBufferList(tok[2:]) {
					return apperr.New(apperr.CodeInvalidPath, "logcat -b 缓冲区名称无效。", tok)
				}
			case strings.HasPrefix(tok, "--pid="):
				if !isPositiveDigits(strings.TrimPrefix(tok, "--pid=")) {
					return apperr.New(apperr.CodeInvalidPath, "logcat --pid 仅接受数字值。", tok)
				}
			case strings.HasPrefix(tok, "--uid="):
				if !isPositiveDigits(strings.TrimPrefix(tok, "--uid=")) {
					return apperr.New(apperr.CodeInvalidPath, "logcat --uid 仅接受数字值。", tok)
				}
			case strings.HasPrefix(tok, "--max-count="):
				if !isPositiveDigits(strings.TrimPrefix(tok, "--max-count=")) {
					return apperr.New(apperr.CodeInvalidPath, "logcat --max-count 仅接受数字值。", tok)
				}
			case strings.HasPrefix(tok, "--regex="):
				if strings.TrimPrefix(tok, "--regex=") == "" {
					return apperr.New(apperr.CodeInvalidPath, "logcat --regex 不能为空。", tok)
				}
			case strings.HasPrefix(tok, "--format="):
				if strings.TrimPrefix(tok, "--format=") == "" {
					return apperr.New(apperr.CodeInvalidPath, "logcat --format 不能为空。", tok)
				}
			default:
				return apperr.New(apperr.CodeInvalidPath, fmt.Sprintf("禁止使用非只读或不受支持的 logcat 选项 %q（已拦截清理缓冲、修改配置及写文件类参数）。", tok), filterSpec)
			}
			continue
		}
		if !isSafeLogcatTagSpec(tok) {
			return apperr.New(apperr.CodeInvalidPath, fmt.Sprintf("logcat 标签过滤规则 %q 格式无效。", tok), filterSpec)
		}
	}
	if expectValue != "" {
		return apperr.New(apperr.CodeInvalidPath, fmt.Sprintf("logcat 参数 %s 缺少参数值。", expectValue), filterSpec)
	}
	return nil
}

func isValidLogcatBufferList(raw string) bool {
	if raw == "" {
		return false
	}
	for _, part := range strings.Split(raw, ",") {
		switch strings.ToLower(strings.TrimSpace(part)) {
		case "main", "system", "crash", "events", "radio", "kernel", "all", "default", "security":
		default:
			return false
		}
	}
	return true
}

func isPositiveDigits(s string) bool {
	if s == "" {
		return false
	}
	for _, r := range s {
		if r < '0' || r > '9' {
			return false
		}
	}
	return true
}

func isSafeLogcatTagSpec(tok string) bool {
	if tok == "" || strings.Contains(tok, "..") {
		return false
	}
	tag := tok
	if idx := strings.LastIndexByte(tok, ':'); idx >= 0 {
		tag = tok[:idx]
		prio := tok[idx+1:]
		if len(prio) != 1 || !strings.ContainsRune("VDIWEFSvdiwefs*", rune(prio[0])) {
			return false
		}
	}
	if tag == "" {
		return false
	}
	for _, r := range tag {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9':
		case r == '_' || r == '.' || r == '*' || r == '@' || r == '/' || r == '+' || r == '-':
		default:
			return false
		}
	}
	return true
}

// StartDeviceLogCapture starts throttled (120ms batch) live logcat streaming, persisting raw output
// to `OmniForge_Data/device-logs/` and tracking any dropped UI lines explicitly (Spec Section 7 & 9).
func (s *Service) StartDeviceLogCapture(backend, adbPath, serverAddr, serial, filterSpec string) Response[DeviceLogStatus] {
	s.workspaceMu.RLock()
	defer s.workspaceMu.RUnlock()
	serial = strings.TrimSpace(serial)
	if serial == "" {
		return errResp[DeviceLogStatus](s.logger, "devicelog", apperr.New(apperr.CodeInvalidPath, "请先选择要抓取日志的 ADB 设备。", ""))
	}
	if err := validateReadOnlyLogcatFilter(filterSpec); err != nil {
		return errResp[DeviceLogStatus](s.logger, "devicelog", err)
	}

	s.devLog.opMu.Lock()
	defer s.devLog.opMu.Unlock()
	s.devLog.stopLocked()

	logDir := filepath.Join(s.dataRoot, deviceLogsDir)
	if err := safepath.CheckNoLinks(logDir); err != nil {
		return errResp[DeviceLogStatus](s.logger, "devicelog", err)
	}
	if err := os.MkdirAll(logDir, 0o755); err != nil {
		return errResp[DeviceLogStatus](s.logger, "devicelog", apperr.Wrap(apperr.CodeLogPersistFailed, "无法创建设备日志保存目录。", logDir, err))
	}
	safeSerial := strings.NewReplacer(":", "_", "/", "_", "\\", "_", " ", "_", "*", "_", "?", "_", "\"", "_", "<", "_", ">", "_", "|", "_").Replace(serial)
	if safeSerial == "" || safeSerial == "." || safeSerial == ".." {
		safeSerial = "device"
	}
	pattern := fmt.Sprintf("logcat-%s-%s-*.log", safeSerial, time.Now().Format("20060102-150405.000"))
	outFile, err := os.CreateTemp(logDir, pattern)
	if err != nil {
		return errResp[DeviceLogStatus](s.logger, "devicelog", apperr.Wrap(apperr.CodeLogPersistFailed, "无法创建原始设备日志文件。", logDir, err))
	}
	rawPath := outFile.Name()
	if err := applog.ClaimLog(outFile); err != nil {
		_ = outFile.Close()
		_ = os.Remove(rawPath)
		return errResp[DeviceLogStatus](s.logger, "devicelog", apperr.Wrap(apperr.CodeLogPersistFailed, "无法保护正在写入的设备日志。", rawPath, err))
	}

	capCtx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	s.devLog.mu.Lock()
	s.devLog.sessionID++
	sid := s.devLog.sessionID
	s.devLog.capturing = true
	s.devLog.cancel = cancel
	s.devLog.done = done
	s.devLog.serial = serial
	s.devLog.backend = backend
	s.devLog.sourceFile = rawPath
	s.devLog.lastError = ""
	s.devLog.nextID = 0
	s.devLog.lines = nil
	s.devLog.totalLines.Store(0)
	s.devLog.droppedLines.Store(0)
	s.devLog.mu.Unlock()

	client := s.newADBClient(backend, adbPath, serverAddr)
	streamFn := s.devLogStreamFn
	if streamFn == nil {
		streamFn = client.StreamLogcat
	}
	uiQueue := make(chan applog.Entry, 4096)

	var bwMu sync.Mutex
	bw := bufio.NewWriterSize(outFile, 128<<10)
	bwClosed := false
	flushRaw := func() {
		bwMu.Lock()
		if !bwClosed {
			_ = bw.Flush()
		}
		bwMu.Unlock()
	}
	closeRaw := func() {
		bwMu.Lock()
		if !bwClosed {
			_ = bw.Flush()
			bwClosed = true
			_ = outFile.Close()
		}
		bwMu.Unlock()
	}
	s.devLog.mu.Lock()
	if s.devLog.sessionID == sid {
		s.devLog.flushFn = flushRaw
		s.devLog.closeRawFn = closeRaw
	}
	s.devLog.mu.Unlock()

	// 120ms batched UI emitter so burst traffic never blocks DOM rendering (Spec Section 7).
	go func() {
		ticker := time.NewTicker(120 * time.Millisecond)
		defer ticker.Stop()
		batch := make([]applog.Entry, 0, 256)
		flush := func() {
			if len(batch) == 0 {
				return
			}
			if !s.devLog.isSession(sid) {
				batch = batch[:0]
				return
			}
			out := make([]applog.Entry, len(batch))
			copy(out, batch)
			batch = batch[:0]
			s.emitEvent("devicelog:batch", out)
			s.emitEvent("devicelog:status", s.devLog.statusSnapshot())
		}
		for {
			select {
			case <-capCtx.Done():
				return
			case entry, ok := <-uiQueue:
				if !ok {
					flush()
					return
				}
				batch = append(batch, entry)
				if len(batch) >= 300 {
					flush()
				}
			case <-ticker.C:
				flush()
			}
		}
	}()

	// Stream reader goroutine
	go func() {
		defer func() {
			closeRaw()
			close(uiQueue)
			var emitStop bool
			s.devLog.mu.Lock()
			if s.devLog.sessionID == sid {
				s.devLog.capturing = false
				s.devLog.cancel = nil
				s.devLog.done = nil
				s.devLog.flushFn = nil
				s.devLog.closeRawFn = nil
				emitStop = true
			}
			s.devLog.mu.Unlock()
			close(done)
			if emitStop {
				s.emitEvent("devicelog:status", s.devLog.statusSnapshot())
			}
		}()

		err := streamFn(capCtx, serial, filterSpec, func(raw string) {
			// Check generation BEFORE any disk write or memory append so an old session that
			// ignores cancellation can never write stale lines after stopLocked().
			s.devLog.mu.Lock()
			if s.devLog.sessionID != sid {
				s.devLog.mu.Unlock()
				return
			}
			total := s.devLog.totalLines.Add(1)
			s.devLog.nextID++
			id := s.devLog.nextID
			parsed := devicelog.ParseLogcatLine(id, raw)
			s.devLog.lines = append(s.devLog.lines, parsed)
			if len(s.devLog.lines) > maxInMemDeviceLines {
				s.devLog.lines = s.devLog.lines[len(s.devLog.lines)-maxInMemDeviceLines:]
			}
			tr := s.devLog.translator
			s.devLog.mu.Unlock()

			// Persist raw line verbatim to disk only while this generation's file handle is open.
			bwMu.Lock()
			if !bwClosed {
				_, _ = bw.WriteString(raw + "\n")
			}
			bwMu.Unlock()
			if total%200 == 0 {
				flushRaw()
			}

			if tr == nil {
				tr = s.activeTranslator()
			}
			viewerEntry := parsed.ToViewerEntry()
			if tr != nil {
				viewerEntry.Translation = tr.TranslateParsed(parsed)
			}

			select {
			case uiQueue <- viewerEntry:
			default:
				// Explicit dropped-line counter required by Spec Section 9!
				if s.devLog.isSession(sid) {
					s.devLog.droppedLines.Add(1)
				}
			}
		})
		if err != nil && capCtx.Err() == nil {
			pub := apperr.ToPublic(err)
			s.devLog.mu.Lock()
			if s.devLog.sessionID == sid {
				s.devLog.lastError = fmt.Sprintf("[%s] %s", pub.Code, pub.UserMessage)
			}
			s.devLog.mu.Unlock()
			s.logger.LogError("devicelog", err)
		}
	}()

	s.logger.Info("devicelog", fmt.Sprintf("已启动设备 %s 实时 logcat 抓取（后端：%s）", serial, backend),
		fmt.Sprintf("serial=%s backend=%s serverAddr=%s filter=%q rawFile=%s", serial, backend, serverAddr, filterSpec, rawPath))
	return okResp(s.devLog.statusSnapshot())
}

// StopDeviceLogCapture stops any active live logcat capture cleanly and flushes the raw file.
func (s *Service) StopDeviceLogCapture() Response[DeviceLogStatus] {
	s.devLog.opMu.Lock()
	s.devLog.stopLocked()
	st := s.devLog.statusSnapshot()
	s.devLog.opMu.Unlock()
	s.emitEvent("devicelog:status", st)
	return okResp(st)
}

// GetDeviceLogStatus returns current capture status, line counts, and dropped-line counter.
func (s *Service) GetDeviceLogStatus() Response[DeviceLogStatus] {
	return okResp(s.devLog.statusSnapshot())
}

// LoadDeviceLogFile loads a saved raw logcat file for offline replay, crash tagging, and boot-log analysis.
func (s *Service) LoadDeviceLogFile(path string) Response[DeviceLogReplayResult] {
	cleanPath := filepath.Clean(path)
	f, err := os.Open(cleanPath)
	if err != nil {
		return errResp[DeviceLogReplayResult](s.logger, "devicelog", apperr.Wrap(apperr.CodeFileNotFound, "无法打开设备日志文件进行回放。", cleanPath, err))
	}
	defer f.Close()

	s.devLog.opMu.Lock()
	defer s.devLog.opMu.Unlock()
	s.devLog.stopLocked()
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 64<<10), 2<<20)

	var parsedAll []devicelog.ParsedLine
	var entries []applog.Entry
	var id uint64
	for sc.Scan() {
		id++
		pl := devicelog.ParseLogcatLine(id, sc.Text())
		parsedAll = append(parsedAll, pl)
		if len(parsedAll) > maxInMemDeviceLines {
			parsedAll = parsedAll[len(parsedAll)-maxInMemDeviceLines:]
		}
	}
	if err := sc.Err(); err != nil {
		return errResp[DeviceLogReplayResult](s.logger, "devicelog", apperr.Wrap(apperr.CodeCorruptedInput, "读取设备日志文件失败。", cleanPath, err))
	}

	tr := s.activeTranslator()
	entries = make([]applog.Entry, 0, len(parsedAll))
	for _, pl := range parsedAll {
		e := pl.ToViewerEntry()
		if tr != nil {
			e.Translation = tr.TranslateParsed(pl)
		}
		entries = append(entries, e)
	}
	analysis := devicelog.AnalyzeLines(parsedAll)

	s.devLog.mu.Lock()
	s.devLog.sessionID++
	s.devLog.capturing = false
	s.devLog.cancel = nil
	s.devLog.done = nil
	s.devLog.flushFn = nil
	s.devLog.serial = ""
	s.devLog.backend = "replay"
	s.devLog.sourceFile = cleanPath
	s.devLog.lastError = ""
	s.devLog.nextID = id
	s.devLog.lines = parsedAll
	s.devLog.totalLines.Store(int64(id))
	s.devLog.droppedLines.Store(0)
	s.devLog.mu.Unlock()

	return okResp(DeviceLogReplayResult{
		SourceFile: cleanPath,
		Entries:    entries,
		Analysis:   analysis,
		Status:     s.devLog.statusSnapshot(),
	})
}

// LoadDeviceLogFileDialog prompts the user to open an existing logcat file for replay and boot analysis.
func (s *Service) LoadDeviceLogFileDialog() Response[DeviceLogReplayResult] {
	ctx := s.wailsCtx()
	if ctx == nil {
		return errResp[DeviceLogReplayResult](s.logger, "devicelog", apperr.New(apperr.CodeInternalError, "桌面窗口尚未就绪。", "nil wailsCtx"))
	}
	picked, err := wailsruntime.OpenFileDialog(ctx, wailsruntime.OpenDialogOptions{
		Title: "选择要回放与分析的设备日志文件 (.log / .txt)",
		Filters: []wailsruntime.FileFilter{
			{DisplayName: "设备日志文件 (*.log;*.txt)", Pattern: "*.log;*.txt"},
			{DisplayName: "所有文件 (*.*)", Pattern: "*.*"},
		},
	})
	if err != nil {
		return errResp[DeviceLogReplayResult](s.logger, "devicelog", apperr.Wrap(apperr.CodeInvalidPath, "打开日志文件选择器失败。", "", err))
	}
	if strings.TrimSpace(picked) == "" {
		return okResp(DeviceLogReplayResult{})
	}
	return s.LoadDeviceLogFile(picked)
}

// AnalyzeCurrentDeviceLogs runs crash tagging & boot-stage failure analysis over currently captured/loaded logs.
func (s *Service) AnalyzeCurrentDeviceLogs() Response[devicelog.LogAnalysis] {
	s.devLog.mu.Lock()
	snapshot := make([]devicelog.ParsedLine, len(s.devLog.lines))
	copy(snapshot, s.devLog.lines)
	s.devLog.mu.Unlock()
	if len(snapshot) == 0 {
		return errResp[devicelog.LogAnalysis](s.logger, "devicelog", apperr.New(apperr.CodeFileNotFound, "当前没有已捕获或已载入的设备日志，无法执行崩溃与开机分析。", ""))
	}
	return okResp(devicelog.AnalyzeLines(snapshot))
}

// ExtractSELinuxRulesFromDeviceLogs extracts deduplicated SELinux allow rules from captured avc: denied logs.
func (s *Service) ExtractSELinuxRulesFromDeviceLogs() Response[devicelog.SELinuxPolicyExtract] {
	s.devLog.mu.Lock()
	snapshot := make([]devicelog.ParsedLine, len(s.devLog.lines))
	copy(snapshot, s.devLog.lines)
	s.devLog.mu.Unlock()
	if len(snapshot) == 0 {
		return errResp[devicelog.SELinuxPolicyExtract](s.logger, "devicelog", apperr.New(apperr.CodeFileNotFound, "当前没有设备日志，无法提取 SELinux avc: denied 策略。", ""))
	}
	ext := devicelog.ExtractSELinuxPolicy(snapshot)
	if ext.UniqueRules == 0 {
		return errResp[devicelog.SELinuxPolicyExtract](s.logger, "devicelog", apperr.New(apperr.CodeFileNotFound, "当前日志中未发现可解析的 avc: denied 审计记录。", ""))
	}
	return okResp(ext)
}

// ExportSELinuxRulesDialog opens a Save dialog and exports extracted SELinux .te allow rules.
func (s *Service) ExportSELinuxRulesDialog() Response[string] {
	ctx := s.wailsCtx()
	if ctx == nil {
		return errResp[string](s.logger, "devicelog", apperr.New(apperr.CodeInternalError, "桌面窗口上下文尚未就绪。", ""))
	}
	extRes := s.ExtractSELinuxRulesFromDeviceLogs()
	if !extRes.OK {
		return Response[string]{OK: false, Error: extRes.Error}
	}
	dst, err := wailsruntime.SaveFileDialog(ctx, wailsruntime.SaveDialogOptions{
		Title:           "导出 SELinux allow 补丁规则 (.te)",
		DefaultFilename: fmt.Sprintf("omniforge-selinux-avc-%s.te", time.Now().Format("20060102-150405")),
		Filters: []wailsruntime.FileFilter{
			{DisplayName: "SELinux 策略文件 (*.te)", Pattern: "*.te"},
			{DisplayName: "全部文件", Pattern: "*.*"},
		},
	})
	if err != nil {
		return errResp[string](s.logger, "devicelog", apperr.Wrap(apperr.CodeInvalidPath, "打开保存文件对话框失败。", "", err))
	}
	dst = strings.TrimSpace(dst)
	if dst == "" {
		return okResp("")
	}
	if err := os.WriteFile(dst, []byte(extRes.Data.PolicyText), 0o644); err != nil {
		return errResp[string](s.logger, "devicelog", apperr.Wrap(apperr.CodeStateSaveFailed, "保存 SELinux .te 文件失败。", dst, err))
	}
	s.logger.Info("devicelog", fmt.Sprintf("已导出 %d 条 SELinux allow 规则", extRes.Data.UniqueRules), dst)
	return okResp(dst)
}

// ExportDeviceLogs writes either raw device logs or a separate translated log file to dstPath.
// When a backing raw source file exists on disk, it streams the complete file (never truncated to
// the 20,000-line in-memory UI buffer) and strictly refuses overwriting the original source file.
func (s *Service) ExportDeviceLogs(dstPath string, translated bool) Response[DeviceLogExportResult] {
	s.devLog.flushLiveWriter()

	s.devLog.mu.Lock()
	srcFile := s.devLog.sourceFile
	rawLines := make([]string, 0, len(s.devLog.lines))
	for _, l := range s.devLog.lines {
		rawLines = append(rawLines, l.Raw)
	}
	s.devLog.mu.Unlock()

	if len(rawLines) == 0 && srcFile == "" {
		return errResp[DeviceLogExportResult](s.logger, "devicelog", apperr.New(apperr.CodeInvalidPath, "当前没有可导出的设备日志，请先抓取或回放日志文件。", ""))
	}

	cleanDst, err := filepath.Abs(filepath.Clean(dstPath))
	if err != nil {
		return errResp[DeviceLogExportResult](s.logger, "devicelog", apperr.Wrap(apperr.CodeInvalidPath, "日志导出路径无效。", dstPath, err))
	}

	// Strictly prevent overwriting the original raw log file (avoids self-truncation & data loss).
	if srcFile != "" && isSameFilePath(cleanDst, srcFile) {
		return errResp[DeviceLogExportResult](s.logger, "devicelog", apperr.New(
			apperr.CodeInvalidPath,
			"禁止覆盖当前原始设备日志文件，请另存为新的文件名。",
			fmt.Sprintf("src=%s dst=%s", srcFile, cleanDst),
		))
	}

	// Prefer streaming the complete backing raw file on disk so >20,000-line captures/replays export 100% intact.
	// If a backing raw source file exists in session state but cannot be opened, fail explicitly rather than
	// silently truncating to the 20,000-line in-memory UI buffer.
	if srcFile != "" {
		srcF, oErr := os.Open(srcFile)
		if oErr != nil {
			return errResp[DeviceLogExportResult](s.logger, "devicelog", apperr.Wrap(
				apperr.CodeFileNotFound,
				"无法打开原始设备日志文件进行完整导出（为防止静默截断为内存缓冲区的 20,000 行，已中止导出）。",
				srcFile,
				oErr,
			))
		}
		defer srcF.Close()
		if translated {
			dict, dErr := devicelog.LoadDictionary(s.dictionaryPath())
			if dErr != nil {
				return errResp[DeviceLogExportResult](s.logger, "devicelog", dErr)
			}
			total, matched, eErr := devicelog.ExportTranslatedFromReader(srcF, dict, cleanDst)
			if eErr != nil {
				return errResp[DeviceLogExportResult](s.logger, "devicelog", eErr)
			}
			return okResp(DeviceLogExportResult{
				OutputPath:   cleanDst,
				Translated:   true,
				TotalLines:   total,
				MatchedLines: matched,
			})
		}
		total, cErr := exportRawLogStreamAtomic(srcF, cleanDst)
		if cErr != nil {
			return errResp[DeviceLogExportResult](s.logger, "devicelog", cErr)
		}
		return okResp(DeviceLogExportResult{
			OutputPath: cleanDst,
			Translated: false,
			TotalLines: total,
		})
	}

	if len(rawLines) == 0 {
		return errResp[DeviceLogExportResult](s.logger, "devicelog", apperr.New(apperr.CodeFileNotFound, "原始日志文件已不可访问且内存中无日志记录。", srcFile))
	}
	if translated {
		dict, err := devicelog.LoadDictionary(s.dictionaryPath())
		if err != nil {
			return errResp[DeviceLogExportResult](s.logger, "devicelog", err)
		}
		matched, err := devicelog.ExportTranslatedLines(rawLines, dict, cleanDst)
		if err != nil {
			return errResp[DeviceLogExportResult](s.logger, "devicelog", err)
		}
		return okResp(DeviceLogExportResult{
			OutputPath:   cleanDst,
			Translated:   true,
			TotalLines:   len(rawLines),
			MatchedLines: matched,
		})
	}
	total, cErr := exportRawLogStreamAtomic(strings.NewReader(strings.Join(rawLines, "\n")+"\n"), cleanDst)
	if cErr != nil {
		return errResp[DeviceLogExportResult](s.logger, "devicelog", cErr)
	}
	return okResp(DeviceLogExportResult{
		OutputPath: cleanDst,
		Translated: false,
		TotalLines: total,
	})
}

func isSameFilePath(a, b string) bool {
	if strings.TrimSpace(a) == "" || strings.TrimSpace(b) == "" {
		return false
	}
	absA, errA := filepath.Abs(filepath.Clean(a))
	absB, errB := filepath.Abs(filepath.Clean(b))
	if errA == nil && errB == nil {
		if pathIdentity(absA) == pathIdentity(absB) {
			return true
		}
		if evalA, e1 := filepath.EvalSymlinks(absA); e1 == nil {
			if evalB, e2 := filepath.EvalSymlinks(absB); e2 == nil && pathIdentity(evalA) == pathIdentity(evalB) {
				return true
			}
		}
	}
	fiA, sErrA := os.Stat(a)
	fiB, sErrB := os.Stat(b)
	if sErrA == nil && sErrB == nil && os.SameFile(fiA, fiB) {
		return true
	}
	return false
}

func exportRawLogStreamAtomic(r io.Reader, cleanDst string) (int, error) {
	if err := os.MkdirAll(filepath.Dir(cleanDst), 0o755); err != nil {
		return 0, apperr.Wrap(apperr.CodeLogPersistFailed, "无法创建导出目录。", cleanDst, err)
	}
	tmpFile, err := os.CreateTemp(filepath.Dir(cleanDst), ".omniforge-rawlog-*.tmp")
	if err != nil {
		return 0, apperr.Wrap(apperr.CodeLogPersistFailed, "无法创建原始日志导出临时文件。", cleanDst, err)
	}
	tmpPath := tmpFile.Name()
	ok := false
	defer func() {
		if !ok {
			_ = tmpFile.Close()
			_ = os.Remove(tmpPath)
		}
	}()
	br := bufio.NewReaderSize(r, 256<<10)
	bw := bufio.NewWriterSize(tmpFile, 256<<10)
	total := 0
	for {
		line, rErr := br.ReadString('\n')
		if len(line) > 0 {
			total++
			trimmed := strings.TrimRight(line, "\r\n")
			if _, wErr := bw.WriteString(trimmed + "\n"); wErr != nil {
				return total, apperr.Wrap(apperr.CodeLogPersistFailed, "导出原始设备日志失败。", cleanDst, wErr)
			}
		}
		if rErr == io.EOF {
			break
		}
		if rErr != nil {
			return total, apperr.Wrap(apperr.CodeCorruptedInput, "读取原始设备日志失败。", cleanDst, rErr)
		}
	}
	if err := bw.Flush(); err != nil {
		return total, apperr.Wrap(apperr.CodeLogPersistFailed, "刷盘原始设备日志失败。", cleanDst, err)
	}
	if err := tmpFile.Sync(); err != nil {
		return total, apperr.Wrap(apperr.CodeLogPersistFailed, "同步原始设备日志临时文件失败。", cleanDst, err)
	}
	if err := tmpFile.Close(); err != nil {
		return total, apperr.Wrap(apperr.CodeLogPersistFailed, "关闭原始设备日志临时文件失败。", cleanDst, err)
	}
	if err := os.Rename(tmpPath, cleanDst); err != nil {
		return total, apperr.Wrap(apperr.CodeLogPersistFailed, "保存原始设备日志文件失败。", cleanDst, err)
	}
	ok = true
	return total, nil
}

// ExportDeviceLogsDialog opens a native save dialog to export raw or dictionary-translated logs.
func (s *Service) ExportDeviceLogsDialog(translated bool) Response[DeviceLogExportResult] {
	s.devLog.mu.Lock()
	hasLogs := len(s.devLog.lines) > 0 || strings.TrimSpace(s.devLog.sourceFile) != ""
	s.devLog.mu.Unlock()
	if !hasLogs {
		return errResp[DeviceLogExportResult](s.logger, "devicelog", apperr.New(apperr.CodeFileNotFound, "当前没有可导出的设备日志，请先开始抓取或载入日志文件。", ""))
	}
	ctx := s.wailsCtx()
	if ctx == nil {
		return errResp[DeviceLogExportResult](s.logger, "devicelog", apperr.New(apperr.CodeInternalError, "桌面窗口尚未就绪。", "nil wailsCtx"))
	}
	defName := fmt.Sprintf("device-logcat-%s.log", time.Now().Format("20060102-150405"))
	title := "导出原始设备日志"
	if translated {
		defName = fmt.Sprintf("device-logcat-%s-translated.log", time.Now().Format("20060102-150405"))
		title = "导出关键词翻译版设备日志（原始行保留，旁注中文释义）"
	}
	dst, err := wailsruntime.SaveFileDialog(ctx, wailsruntime.SaveDialogOptions{
		Title:           title,
		DefaultFilename: defName,
		Filters:         []wailsruntime.FileFilter{{DisplayName: "日志文件 (*.log)", Pattern: "*.log"}},
	})
	if err != nil {
		return errResp[DeviceLogExportResult](s.logger, "devicelog", apperr.Wrap(apperr.CodeInvalidPath, "打开日志保存对话框失败。", "", err))
	}
	if strings.TrimSpace(dst) == "" {
		return okResp(DeviceLogExportResult{})
	}
	return s.ExportDeviceLogs(dst, translated)
}

func hasActiveDeviceLogFilter(f applog.Filter) bool {
	minLvl := strings.ToUpper(strings.TrimSpace(string(f.MinLevel)))
	if minLvl != "" && minLvl != "ALL" && minLvl != "DEBUG" {
		return true
	}
	return strings.TrimSpace(f.Tag) != "" ||
		strings.TrimSpace(f.Keyword) != "" ||
		strings.TrimSpace(f.TaskID) != "" ||
		f.MinDurationMs > 0 ||
		f.AfterID > 0 ||
		len(f.OnlyIDs) > 0 ||
		f.TranslatedOnly
}

// ExportFilteredDeviceLogs exports device logs honoring the active LogViewer filter, bookmarks, and translation toggle.
func (s *Service) ExportFilteredDeviceLogs(dstPath string, filter applog.Filter) Response[DeviceLogExportResult] {
	if !hasActiveDeviceLogFilter(filter) {
		return s.ExportDeviceLogs(dstPath, filter.IncludeTranslation)
	}

	exportFilter := filter
	exportFilter.Limit = 0
	cf, err := applog.CompileFilter(exportFilter)
	if err != nil {
		return errResp[DeviceLogExportResult](s.logger, "devicelog", err)
	}

	s.devLog.flushLiveWriter()
	s.devLog.mu.Lock()
	srcFile := s.devLog.sourceFile
	memLines := make([]devicelog.ParsedLine, len(s.devLog.lines))
	copy(memLines, s.devLog.lines)
	s.devLog.mu.Unlock()

	if len(memLines) == 0 && srcFile == "" {
		return errResp[DeviceLogExportResult](s.logger, "devicelog", apperr.New(apperr.CodeInvalidPath, "当前没有可导出的设备日志，请先抓取或回放日志文件。", ""))
	}

	cleanDst, err := filepath.Abs(filepath.Clean(dstPath))
	if err != nil {
		return errResp[DeviceLogExportResult](s.logger, "devicelog", apperr.Wrap(apperr.CodeInvalidPath, "日志导出路径无效。", dstPath, err))
	}
	if srcFile != "" && isSameFilePath(cleanDst, srcFile) {
		return errResp[DeviceLogExportResult](s.logger, "devicelog", apperr.New(
			apperr.CodeInvalidPath,
			"禁止覆盖当前原始设备日志文件，请另存为新的文件名。",
			fmt.Sprintf("src=%s dst=%s", srcFile, cleanDst),
		))
	}

	tr := s.activeTranslator()
	includeTrans := filter.IncludeTranslation || filter.TranslatedOnly

	if err := os.MkdirAll(filepath.Dir(cleanDst), 0o755); err != nil {
		return errResp[DeviceLogExportResult](s.logger, "devicelog", apperr.Wrap(apperr.CodeLogPersistFailed, "无法创建导出目录。", cleanDst, err))
	}
	tmpFile, err := os.CreateTemp(filepath.Dir(cleanDst), ".omniforge-devfilter-*.tmp")
	if err != nil {
		return errResp[DeviceLogExportResult](s.logger, "devicelog", apperr.Wrap(apperr.CodeLogPersistFailed, "无法创建设备日志导出临时文件。", cleanDst, err))
	}
	tmpPath := tmpFile.Name()
	committed := false
	defer func() {
		if !committed {
			_ = tmpFile.Close()
			_ = os.Remove(tmpPath)
		}
	}()

	bw := bufio.NewWriterSize(tmpFile, 256<<10)
	exportedCount := 0
	translatedCount := 0

	processParsed := func(pl devicelog.ParsedLine) error {
		ve := pl.ToViewerEntry()
		if tr != nil {
			ve.Translation = tr.TranslateParsed(pl)
		}
		if !cf.Match(ve) {
			return nil
		}
		outLine := pl.Raw
		if includeTrans && strings.TrimSpace(ve.Translation) != "" {
			outLine = pl.Raw + "  // 译: " + ve.Translation
			translatedCount++
		}
		if _, wErr := bw.WriteString(outLine + "\n"); wErr != nil {
			return apperr.Wrap(apperr.CodeLogPersistFailed, "写入筛选后的设备日志失败。", cleanDst, wErr)
		}
		exportedCount++
		return nil
	}

	// When OnlyIDs (bookmarks) is active, use in-memory buffered lines directly where IDs are guaranteed resident;
	// otherwise prefer streaming the backing disk file from line 1 so >20,000-line logs export without truncation.
	if srcFile != "" && len(filter.OnlyIDs) == 0 {
		srcF, oErr := os.Open(srcFile)
		if oErr != nil {
			return errResp[DeviceLogExportResult](s.logger, "devicelog", apperr.Wrap(
				apperr.CodeFileNotFound,
				"无法打开原始设备日志文件进行筛选导出。",
				srcFile,
				oErr,
			))
		}
		br := bufio.NewReaderSize(srcF, 256<<10)
		var lineID uint64
		for {
			line, rErr := br.ReadString('\n')
			if len(line) > 0 {
				lineID++
				trimmed := strings.TrimRight(line, "\r\n")
				if pErr := processParsed(devicelog.ParseLogcatLine(lineID, trimmed)); pErr != nil {
					_ = srcF.Close()
					return errResp[DeviceLogExportResult](s.logger, "devicelog", pErr)
				}
			}
			if rErr == io.EOF {
				break
			}
			if rErr != nil {
				_ = srcF.Close()
				return errResp[DeviceLogExportResult](s.logger, "devicelog", apperr.Wrap(apperr.CodeCorruptedInput, "读取原始设备日志失败。", srcFile, rErr))
			}
		}
		_ = srcF.Close()
	} else {
		for _, pl := range memLines {
			if pErr := processParsed(pl); pErr != nil {
				return errResp[DeviceLogExportResult](s.logger, "devicelog", pErr)
			}
		}
	}

	if err := bw.Flush(); err != nil {
		return errResp[DeviceLogExportResult](s.logger, "devicelog", apperr.Wrap(apperr.CodeLogPersistFailed, "刷盘筛选后的设备日志失败。", cleanDst, err))
	}
	if exportedCount == 0 {
		return errResp[DeviceLogExportResult](s.logger, "devicelog", apperr.New(apperr.CodeFileNotFound, "当前筛选条件未命中任何设备日志行，未生成空文件。", cleanDst))
	}
	if err := tmpFile.Sync(); err != nil {
		return errResp[DeviceLogExportResult](s.logger, "devicelog", apperr.Wrap(apperr.CodeLogPersistFailed, "同步设备日志临时文件失败。", cleanDst, err))
	}
	if err := tmpFile.Close(); err != nil {
		return errResp[DeviceLogExportResult](s.logger, "devicelog", apperr.Wrap(apperr.CodeLogPersistFailed, "关闭设备日志临时文件失败。", cleanDst, err))
	}
	if err := os.Rename(tmpPath, cleanDst); err != nil {
		return errResp[DeviceLogExportResult](s.logger, "devicelog", apperr.Wrap(apperr.CodeLogPersistFailed, "保存筛选后的设备日志文件失败。", cleanDst, err))
	}
	committed = true

	return okResp(DeviceLogExportResult{
		OutputPath:   cleanDst,
		Translated:   includeTrans,
		TotalLines:   exportedCount,
		MatchedLines: translatedCount,
	})
}

// ExportFilteredDeviceLogsDialog opens a native save dialog and exports device logs honoring the viewer's filter & translation state.
func (s *Service) ExportFilteredDeviceLogsDialog(filter applog.Filter) Response[DeviceLogExportResult] {
	if !hasActiveDeviceLogFilter(filter) {
		return s.ExportDeviceLogsDialog(filter.IncludeTranslation)
	}
	s.devLog.mu.Lock()
	hasLogs := len(s.devLog.lines) > 0 || strings.TrimSpace(s.devLog.sourceFile) != ""
	s.devLog.mu.Unlock()
	if !hasLogs {
		return errResp[DeviceLogExportResult](s.logger, "devicelog", apperr.New(apperr.CodeFileNotFound, "当前没有可导出的设备日志，请先开始抓取或载入日志文件。", ""))
	}
	ctx := s.wailsCtx()
	if ctx == nil {
		return errResp[DeviceLogExportResult](s.logger, "devicelog", apperr.New(apperr.CodeInternalError, "桌面窗口尚未就绪。", "nil wailsCtx"))
	}
	includeTrans := filter.IncludeTranslation || filter.TranslatedOnly
	suffix := "filtered"
	title := "导出当前筛选的设备日志"
	if includeTrans {
		suffix = "filtered-translated"
		title = "导出当前筛选的设备日志（含中文释义旁注）"
	}
	defName := fmt.Sprintf("device-logcat-%s-%s.log", time.Now().Format("20060102-150405"), suffix)
	dst, err := wailsruntime.SaveFileDialog(ctx, wailsruntime.SaveDialogOptions{
		Title:           title,
		DefaultFilename: defName,
		Filters:         []wailsruntime.FileFilter{{DisplayName: "日志文件 (*.log)", Pattern: "*.log"}},
	})
	if err != nil {
		return errResp[DeviceLogExportResult](s.logger, "devicelog", apperr.Wrap(apperr.CodeInvalidPath, "打开日志保存对话框失败。", "", err))
	}
	if strings.TrimSpace(dst) == "" {
		return okResp(DeviceLogExportResult{})
	}
	return s.ExportFilteredDeviceLogs(dst, filter)
}

// OpenDeviceLogDirectory opens `OmniForge_Data/device-logs/` in Explorer.
func (s *Service) OpenDeviceLogDirectory() Response[string] {
	dir := filepath.Join(s.dataRoot, deviceLogsDir)
	_ = os.MkdirAll(dir, 0o755)
	return s.OpenDirectory(dir)
}

// GetLogDictionary loads the persistent editable English->Chinese keyword dictionary.
func (s *Service) GetLogDictionary() Response[[]devicelog.DictEntry] {
	entries, err := devicelog.LoadDictionary(s.dictionaryPath())
	if err != nil {
		return errResp[[]devicelog.DictEntry](s.logger, "devicelog", err)
	}
	s.reloadTranslator(entries)
	return okResp(entries)
}

// SaveLogDictionary validates and persists the user's keyword dictionary.
func (s *Service) SaveLogDictionary(entries []devicelog.DictEntry) Response[[]devicelog.DictEntry] {
	saved, err := devicelog.SaveDictionary(s.dictionaryPath(), entries)
	if err != nil {
		return errResp[[]devicelog.DictEntry](s.logger, "devicelog", err)
	}
	s.reloadTranslator(saved)
	return okResp(saved)
}

// ResetLogDictionary restores the built-in curated English->Chinese keyword dictionary.
func (s *Service) ResetLogDictionary() Response[[]devicelog.DictEntry] {
	saved, err := devicelog.SaveDictionary(s.dictionaryPath(), devicelog.BuiltinDictionary())
	if err != nil {
		return errResp[[]devicelog.DictEntry](s.logger, "devicelog", err)
	}
	s.reloadTranslator(saved)
	return okResp(saved)
}

// MergeBuiltinLogDictionary merges newly shipped builtin glossary entries into the user's dictionary
// while preserving all user-defined custom entries intact.
func (s *Service) MergeBuiltinLogDictionary() Response[LogDictMergeResult] {
	current, err := devicelog.LoadDictionary(s.dictionaryPath())
	if err != nil {
		return errResp[LogDictMergeResult](s.logger, "devicelog", err)
	}
	merged, added := devicelog.MergeBuiltinDictionary(current)
	saved, err := devicelog.SaveDictionary(s.dictionaryPath(), merged)
	if err != nil {
		return errResp[LogDictMergeResult](s.logger, "devicelog", err)
	}
	s.reloadTranslator(saved)
	return okResp(LogDictMergeResult{
		Entries:    saved,
		AddedCount: added,
	})
}

// RetranslateCurrentDeviceLogs re-runs the active 3-layer translator over all buffered device logs.
func (s *Service) RetranslateCurrentDeviceLogs() Response[DeviceLogRetranslateResult] {
	tr := s.activeTranslator()
	s.devLog.mu.Lock()
	snapshot := make([]devicelog.ParsedLine, len(s.devLog.lines))
	copy(snapshot, s.devLog.lines)
	s.devLog.mu.Unlock()

	entries := make([]applog.Entry, 0, len(snapshot))
	translated := 0
	for _, pl := range snapshot {
		e := pl.ToViewerEntry()
		if tr != nil {
			e.Translation = tr.TranslateParsed(pl)
			if e.Translation != "" {
				translated++
			}
		}
		entries = append(entries, e)
	}
	return okResp(DeviceLogRetranslateResult{
		Entries:         entries,
		TotalLines:      len(entries),
		TranslatedLines: translated,
	})
}

// PreviewLogTranslation translates a single sample logcat line using the active 3-layer engine.
func (s *Service) PreviewLogTranslation(sampleLine string) Response[string] {
	tr := s.activeTranslator()
	if tr == nil {
		return okResp("")
	}
	return okResp(tr.TranslateLine(sampleLine))
}

// ImportLogDictionaryDialog imports a local JSON keyword dictionary file and saves it.
func (s *Service) ImportLogDictionaryDialog() Response[[]devicelog.DictEntry] {
	ctx := s.wailsCtx()
	if ctx == nil {
		return errResp[[]devicelog.DictEntry](s.logger, "devicelog", apperr.New(apperr.CodeInternalError, "桌面窗口尚未就绪。", "nil wailsCtx"))
	}
	picked, err := wailsruntime.OpenFileDialog(ctx, wailsruntime.OpenDialogOptions{
		Title:   "导入设备日志关键词词典 (JSON)",
		Filters: []wailsruntime.FileFilter{{DisplayName: "词典 JSON (*.json)", Pattern: "*.json"}},
	})
	if err != nil {
		return errResp[[]devicelog.DictEntry](s.logger, "devicelog", apperr.Wrap(apperr.CodeInvalidPath, "打开词典选择器失败。", "", err))
	}
	if strings.TrimSpace(picked) == "" {
		return okResp[[]devicelog.DictEntry](nil)
	}
	loaded, err := devicelog.LoadDictionary(picked)
	if err != nil {
		return errResp[[]devicelog.DictEntry](s.logger, "devicelog", err)
	}
	return s.SaveLogDictionary(loaded)
}

// ExportLogDictionaryDialog exports the current keyword dictionary to a user-chosen local JSON file.
func (s *Service) ExportLogDictionaryDialog() Response[string] {
	ctx := s.wailsCtx()
	if ctx == nil {
		return errResp[string](s.logger, "devicelog", apperr.New(apperr.CodeInternalError, "桌面窗口尚未就绪。", "nil wailsCtx"))
	}
	dst, err := wailsruntime.SaveFileDialog(ctx, wailsruntime.SaveDialogOptions{
		Title:           "导出设备日志关键词词典 (JSON)",
		DefaultFilename: "omniforge-log-dictionary.json",
		Filters:         []wailsruntime.FileFilter{{DisplayName: "词典 JSON (*.json)", Pattern: "*.json"}},
	})
	if err != nil {
		return errResp[string](s.logger, "devicelog", apperr.Wrap(apperr.CodeInvalidPath, "打开词典保存框失败。", "", err))
	}
	if strings.TrimSpace(dst) == "" {
		return okResp("")
	}
	entries, err := devicelog.LoadDictionary(s.dictionaryPath())
	if err != nil {
		return errResp[string](s.logger, "devicelog", err)
	}
	if _, err := devicelog.SaveDictionary(dst, entries); err != nil {
		return errResp[string](s.logger, "devicelog", err)
	}
	return okResp(dst)
}

// AuditADBInstalledPackages performs a strictly read-only audit of installed Android packages
// on a connected ADB device against the offline package encyclopedia (NEVER executes pm uninstall/disable).
func (s *Service) AuditADBInstalledPackages(backend, serverAddr, adbPath, serial string) Response[debloat.DevicePackageAuditReport] {
	pkgs, err := devicelog.ListInstalledPackagesReadOnly(context.Background(), devicelog.ADBOptions{
		Backend:    backend,
		ServerAddr: serverAddr,
		ADBPath:    adbPath,
		Runner:     s.runner,
	}, serial)
	if err != nil {
		return errResp[debloat.DevicePackageAuditReport](s.logger, "devicelog", err)
	}
	installed := make([]debloat.DeviceInstalledPkg, 0, len(pkgs))
	for _, p := range pkgs {
		installed = append(installed, debloat.DeviceInstalledPkg{
			PackageName: p.PackageName,
			APKPath:     p.APKPath,
			IsSystem:    p.IsSystem,
		})
	}
	report := debloat.AuditDevicePackages(installed)
	s.logger.Info("devicelog", fmt.Sprintf("ADB 只读应用百科体检完成（共 %d 个：系统 %d / 三方 %d / 命中百科 %d）",
		report.TotalCount, report.SystemCount, report.UserCount, report.KnownCount),
		fmt.Sprintf("serial=%s recommended=%d advanced=%d expert=%d unsafe=%d",
			serial, report.RecommendedCount, report.AdvancedCount, report.ExpertCount, report.UnsafeCount))
	return okResp(report)
}

// BuildModuleFromADBPackageAudit generates a universal Magisk / KernelSU / APatch systemless module ZIP
// containing only validated REPLACE paths selected from an ADB read-only package audit.
func (s *Service) BuildModuleFromADBPackageAudit(replacePaths []string, moduleName, outputRoot string) Response[string] {
	if len(replacePaths) == 0 {
		return errResp[string](s.logger, "devicelog", apperr.New(apperr.CodeInvalidPath, "请至少勾选一个带 Systemless REPLACE 建议路径的系统应用。", ""))
	}
	name := strings.TrimSpace(moduleName)
	if name == "" {
		name = "OmniForge 设备只读精简模块"
	}
	return s.BuildUniversalModuleZIP(sysmodule.UniversalModuleRequest{
		ReplacePaths: replacePaths,
		ModuleID:     "omniforge_adb_debloat",
		ModuleName:   name,
		Version:      "v1.0",
		VersionCode:  1,
		Author:       "OmniForge",
		OutputDir:    outputRoot,
	})
}
