package pluginhost

import (
	"bufio"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"omniforge/internal/core/apperr"
	"omniforge/internal/core/applog"
)

const (
	StatusReady            = "ready"
	StatusProtocolMismatch = "protocol_mismatch"
	StatusError            = "error"

	defaultProbeTimeout = 30 * time.Second
	defaultTaskTimeout  = 15 * time.Minute
	maxStderrBytes      = 64 << 10
)

// PluginInfo describes one discovered executable inside plugins/ after a manifest probe.
type PluginInfo struct {
	ID           string           `json:"id"`
	FileName     string           `json:"fileName"`
	BinaryPath   string           `json:"binaryPath"`
	SourceDir    string           `json:"sourceDir"`
	Status       string           `json:"status"` // ready | protocol_mismatch | error
	Manifest     *ManifestMessage `json:"manifest,omitempty"`
	ErrorCode    string           `json:"errorCode,omitempty"`
	ErrorMessage string           `json:"errorMessage,omitempty"`
	ProbedAt     string           `json:"probedAt"`
}

// TaskRunResult summarizes a completed plugin task invocation.
type TaskRunResult struct {
	PluginID   string          `json:"pluginId"`
	PluginName string          `json:"pluginName"`
	TaskID     string          `json:"taskId"`
	TaskType   string          `json:"taskType"`
	InputPath  string          `json:"inputPath"`
	OutputDir  string          `json:"outputDir"`
	Manifest   ManifestMessage `json:"manifest"`
	Result     ResultMessage   `json:"result"`
	ElapsedMs  int64           `json:"elapsedMs"`
}

// Host discovers and runs out-of-process JSON Lines plugins from configured plugins/ directories.
type Host struct {
	pluginDirs   []string
	logger       *applog.Logger
	probeTimeout time.Duration
	taskTimeout  time.Duration
}

// NewHost creates a plugin host scanning pluginDirs (in order, deduplicated).
func NewHost(pluginDirs []string, logger *applog.Logger) *Host {
	cleanDirs := make([]string, 0, len(pluginDirs))
	seen := make(map[string]bool, len(pluginDirs))
	for _, d := range pluginDirs {
		trimmed := strings.TrimSpace(d)
		if trimmed == "" {
			continue
		}
		abs, err := filepath.Abs(filepath.Clean(trimmed))
		if err != nil {
			continue
		}
		key := strings.ToLower(abs)
		if seen[key] {
			continue
		}
		seen[key] = true
		cleanDirs = append(cleanDirs, abs)
	}
	return &Host{
		pluginDirs:   cleanDirs,
		logger:       logger,
		probeTimeout: defaultProbeTimeout,
		taskTimeout:  defaultTaskTimeout,
	}
}

// PluginDirs returns the configured plugin search directories.
func (h *Host) PluginDirs() []string {
	return slices.Clone(h.pluginDirs)
}

// Discover scans configured plugin directories (top-level executables and 1-level plugin subdirs),
// probing each executable's startup manifest message in an isolated subprocess.
func (h *Host) Discover(ctx context.Context) ([]PluginInfo, error) {
	candidates := make([]struct {
		binPath   string
		sourceDir string
	}, 0)
	seenBins := make(map[string]bool)

	addCandidate := func(binPath, sourceDir string) {
		key := strings.ToLower(filepath.Clean(binPath))
		if seenBins[key] {
			return
		}
		seenBins[key] = true
		candidates = append(candidates, struct {
			binPath   string
			sourceDir string
		}{binPath: binPath, sourceDir: sourceDir})
	}

	for _, dir := range h.pluginDirs {
		entries, err := os.ReadDir(dir)
		if err != nil {
			if os.IsNotExist(err) {
				continue
			}
			return nil, apperr.Wrap(apperr.CodeInvalidPath, "无法读取插件目录。", dir, err)
		}
		for _, de := range entries {
			full := filepath.Join(dir, de.Name())
			info, lErr := os.Lstat(full)
			if lErr != nil || info.Mode()&os.ModeSymlink != 0 {
				continue
			}
			if info.Mode().IsRegular() && isPluginExecutableName(de.Name()) {
				addCandidate(full, dir)
				continue
			}
			if info.IsDir() {
				subEntries, subErr := os.ReadDir(full)
				if subErr != nil {
					continue
				}
				for _, sde := range subEntries {
					subFull := filepath.Join(full, sde.Name())
					sInfo, sLErr := os.Lstat(subFull)
					if sLErr != nil || sInfo.Mode()&os.ModeSymlink != 0 || !sInfo.Mode().IsRegular() {
						continue
					}
					if isPluginExecutableName(sde.Name()) {
						addCandidate(subFull, dir)
					}
				}
			}
		}
	}

	out := make([]PluginInfo, 0, len(candidates))
	for _, cand := range candidates {
		select {
		case <-ctx.Done():
			return out, apperr.Wrap(apperr.CodeTaskCancelled, "插件扫描已取消。", "", ctx.Err())
		default:
		}
		out = append(out, h.Probe(ctx, cand.binPath, cand.sourceDir))
	}
	slices.SortFunc(out, func(a, b PluginInfo) int {
		if a.Status != b.Status {
			return strings.Compare(a.Status, b.Status)
		}
		return strings.Compare(a.FileName, b.FileName)
	})
	return out, nil
}

// Probe launches a plugin executable briefly to capture and validate its startup manifest line.
func (h *Host) Probe(ctx context.Context, binPath, sourceDir string) PluginInfo {
	id := pluginIDForPath(binPath)
	info := PluginInfo{
		ID:         id,
		FileName:   filepath.Base(binPath),
		BinaryPath: binPath,
		SourceDir:  sourceDir,
		ProbedAt:   time.Now().Format(time.RFC3339),
	}

	probeCtx, cancel := context.WithTimeout(ctx, h.probeTimeout)
	defer cancel()

	cmd := exec.CommandContext(probeCtx, binPath)
	cmd.Dir = filepath.Dir(binPath)
	cmd.WaitDelay = 5 * time.Second
	cmd.Env = append(os.Environ(),
		fmt.Sprintf("OMNIFORGE_PLUGIN_PROTOCOL=%d", ProtocolVersion),
		"OMNIFORGE_PLUGIN_MODE=manifest",
	)
	configurePluginCmd(cmd)

	stdin, err := cmd.StdinPipe()
	if err != nil {
		return h.failProbe(info, apperr.Wrap(apperr.CodePluginStartFailed, "无法建立插件标准输入管道。", binPath, err))
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return h.failProbe(info, apperr.Wrap(apperr.CodePluginStartFailed, "无法建立插件标准输出管道。", binPath, err))
	}
	stderrBuf := &cappedBuffer{limit: maxStderrBytes}
	cmd.Stderr = stderrBuf

	if err := cmd.Start(); err != nil {
		return h.failProbe(info, apperr.Wrap(apperr.CodePluginStartFailed, "无法启动插件进程。", binPath, err))
	}
	// Close stdin immediately during manifest probe so compliant plugins exit cleanly after emitting manifest.
	_ = stdin.Close()

	line, readErr := readJSONLine(stdout, MaxLineBytes)
	// Always terminate & reap the probe process cleanly.
	_ = killAndWait(cmd, probeCtx)

	if readErr != nil {
		if errors.Is(probeCtx.Err(), context.DeadlineExceeded) {
			return h.failProbe(info, apperr.New(apperr.CodePluginCrashed, "插件启动握手超时，未能在规定时间内上报 manifest。", fmt.Sprintf("bin=%s stderr=%q", binPath, stderrBuf.String())))
		}
		return h.failProbe(info, apperr.Wrap(apperr.CodePluginCrashed, "插件未按 JSON Lines 协议输出启动 manifest。", fmt.Sprintf("bin=%s stderr=%q", binPath, stderrBuf.String()), readErr))
	}

	var manifest ManifestMessage
	if err := json.Unmarshal(line, &manifest); err != nil {
		return h.failProbe(info, apperr.Wrap(apperr.CodePluginProtocolMismatch, "插件启动 manifest 不是有效的 JSON 对象。", fmt.Sprintf("bin=%s line=%q", binPath, truncate(string(line), 256)), err))
	}
	info.Manifest = &manifest
	if err := ValidateManifest(manifest); err != nil {
		pub := apperr.ToPublic(err)
		info.Status = StatusProtocolMismatch
		info.ErrorCode = pub.Code
		info.ErrorMessage = pub.UserMessage
		if h.logger != nil {
			h.logger.Warn("plugin", pub.Code, "插件协议校验未通过", fmt.Sprintf("bin=%s name=%s proto=%d err=%s", binPath, manifest.Name, manifest.ProtocolVersion, err.Error()))
		}
		return info
	}

	info.Status = StatusReady
	if h.logger != nil {
		h.logger.Info("plugin", fmt.Sprintf("插件握手就绪: %s (v%s)", manifest.Name, manifest.Version),
			fmt.Sprintf("id=%s proto=%d tasks=%v bin=%s", info.ID, manifest.ProtocolVersion, manifest.SupportedTasks, binPath))
	}
	return info
}

// RunTask executes one task against a plugin executable using the Spec Section 8 JSON Lines protocol.
func (h *Host) RunTask(
	ctx context.Context,
	binPath string,
	task TaskMessage,
	timeout time.Duration,
	onProgress func(ProgressMessage),
) (TaskRunResult, error) {
	if strings.TrimSpace(binPath) == "" {
		return TaskRunResult{}, apperr.New(apperr.CodePluginStartFailed, "插件可执行文件路径为空。", "")
	}
	absBin, err := filepath.Abs(filepath.Clean(binPath))
	if err != nil {
		return TaskRunResult{}, apperr.Wrap(apperr.CodePluginStartFailed, "无法解析插件路径。", binPath, err)
	}
	st, err := os.Lstat(absBin)
	if err != nil || !st.Mode().IsRegular() {
		return TaskRunResult{}, apperr.Wrap(apperr.CodePluginStartFailed, "指定的插件文件不存在或不是普通可执行文件。", absBin, err)
	}

	taskBytes, err := MarshalTask(task)
	if err != nil {
		return TaskRunResult{}, err
	}
	if task.OutputDir != "" {
		if err := os.MkdirAll(task.OutputDir, 0755); err != nil {
			return TaskRunResult{}, apperr.Wrap(apperr.CodeStateSaveFailed, "无法创建插件任务输出目录。", task.OutputDir, err)
		}
	}

	if timeout <= 0 {
		timeout = h.taskTimeout
	}
	runCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	start := time.Now()
	cmd := exec.CommandContext(runCtx, absBin)
	cmd.Dir = filepath.Dir(absBin)
	cmd.WaitDelay = 5 * time.Second
	cmd.Env = append(os.Environ(),
		fmt.Sprintf("OMNIFORGE_PLUGIN_PROTOCOL=%d", ProtocolVersion),
		"OMNIFORGE_PLUGIN_MODE=task",
	)
	configurePluginCmd(cmd)

	stdin, err := cmd.StdinPipe()
	if err != nil {
		return TaskRunResult{}, apperr.Wrap(apperr.CodePluginStartFailed, "无法建立插件输入管道。", absBin, err)
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return TaskRunResult{}, apperr.Wrap(apperr.CodePluginStartFailed, "无法建立插件输出管道。", absBin, err)
	}
	stderrBuf := &cappedBuffer{limit: maxStderrBytes}
	cmd.Stderr = stderrBuf

	if err := cmd.Start(); err != nil {
		return TaskRunResult{}, apperr.Wrap(apperr.CodePluginStartFailed, "无法启动插件进程。", absBin, err)
	}

	if h.logger != nil {
		h.logger.Info("plugin", "启动插件子进程", fmt.Sprintf("bin=%s task=%s type=%s input=%s out=%s", absBin, task.TaskID, task.TaskType, task.InputPath, task.OutputDir))
	}

	reader := bufio.NewReaderSize(stdout, 64<<10)

	// Step 1: Read startup manifest and enforce protocol_version handshake BEFORE sending any task.
	manifestLine, err := readLineFromReader(reader, MaxLineBytes)
	if err != nil {
		_ = stdin.Close()
		_ = killAndWait(cmd, runCtx)
		if errors.Is(runCtx.Err(), context.DeadlineExceeded) {
			return TaskRunResult{}, apperr.New(apperr.CodePluginCrashed, "插件执行超时并已被宿主终止。", fmt.Sprintf("bin=%s stage=manifest stderr=%q", absBin, stderrBuf.String()))
		}
		if errors.Is(ctx.Err(), context.Canceled) {
			return TaskRunResult{}, apperr.Wrap(apperr.CodeTaskCancelled, "插件任务已取消。", absBin, ctx.Err())
		}
		return TaskRunResult{}, apperr.Wrap(apperr.CodePluginCrashed, "插件启动后异常退出，未上报 manifest。", fmt.Sprintf("bin=%s stderr=%q", absBin, stderrBuf.String()), err)
	}

	var manifest ManifestMessage
	if err := json.Unmarshal(manifestLine, &manifest); err != nil {
		_ = stdin.Close()
		_ = killAndWait(cmd, runCtx)
		return TaskRunResult{}, apperr.Wrap(apperr.CodePluginProtocolMismatch, "插件 manifest JSON 解析失败。", fmt.Sprintf("bin=%s line=%q", absBin, truncate(string(manifestLine), 256)), err)
	}
	if err := ValidateManifest(manifest); err != nil {
		_ = stdin.Close()
		_ = killAndWait(cmd, runCtx)
		return TaskRunResult{}, err
	}

	// Step 2: Send single JSON line task message on stdin and close stdin.
	if _, err := stdin.Write(append(taskBytes, '\n')); err != nil {
		_ = stdin.Close()
		_ = killAndWait(cmd, runCtx)
		return TaskRunResult{}, apperr.Wrap(apperr.CodePluginCrashed, "向插件下发任务消息失败。", fmt.Sprintf("bin=%s stderr=%q", absBin, stderrBuf.String()), err)
	}
	_ = stdin.Close()

	// Step 3: Stream JSON Lines messages (progress / result / error) until terminal message or EOF.
	var finalResult *ResultMessage
	var pluginErrMsg *ErrorMessage
	var pluginErr error

	for {
		line, rErr := readLineFromReader(reader, MaxLineBytes)
		if len(line) > 0 {
			var hdr envelopeHeader
			if uErr := json.Unmarshal(line, &hdr); uErr != nil {
				_ = killAndWait(cmd, runCtx)
				return TaskRunResult{}, apperr.Wrap(apperr.CodePluginProtocolMismatch, "插件输出了非法的 JSON Lines 消息，已中止任务。", fmt.Sprintf("plugin=%s line=%q", manifest.Name, truncate(string(line), 256)), uErr)
			}
			switch hdr.Type {
			case TypeProgress:
				var prog ProgressMessage
				if uErr := json.Unmarshal(line, &prog); uErr == nil {
					if prog.Percent < 0 {
						prog.Percent = 0
					}
					if prog.Percent > 100 {
						prog.Percent = 100
					}
					if onProgress != nil {
						onProgress(prog)
					}
					if h.logger != nil {
						h.logger.Debug("plugin", "插件进度回报", fmt.Sprintf("plugin=%s pct=%.1f msg=%s", manifest.Name, prog.Percent, prog.Message))
					}
				}
			case TypeResult:
				var res ResultMessage
				if uErr := json.Unmarshal(line, &res); uErr != nil {
					_ = killAndWait(cmd, runCtx)
					return TaskRunResult{}, apperr.Wrap(apperr.CodePluginProtocolMismatch, "插件 result 消息格式无效。", manifest.Name, uErr)
				}
				finalResult = &res
			case TypeError:
				var em ErrorMessage
				if uErr := json.Unmarshal(line, &em); uErr != nil {
					_ = killAndWait(cmd, runCtx)
					return TaskRunResult{}, apperr.Wrap(apperr.CodePluginProtocolMismatch, "插件 error 消息格式无效。", manifest.Name, uErr)
				}
				pluginErrMsg = &em
			default:
				_ = killAndWait(cmd, runCtx)
				return TaskRunResult{}, apperr.New(apperr.CodePluginProtocolMismatch, fmt.Sprintf("插件返回了未知协议消息类型：%s", hdr.Type), fmt.Sprintf("plugin=%s", manifest.Name))
			}
			if finalResult != nil || pluginErrMsg != nil {
				break
			}
		}
		if rErr != nil {
			if errors.Is(rErr, io.EOF) {
				break
			}
			_ = killAndWait(cmd, runCtx)
			if errors.Is(runCtx.Err(), context.DeadlineExceeded) {
				return TaskRunResult{}, apperr.New(apperr.CodePluginCrashed, "插件执行超时并已被宿主终止。", fmt.Sprintf("plugin=%s timeout=%s stderr=%q", manifest.Name, timeout, stderrBuf.String()))
			}
			if errors.Is(ctx.Err(), context.Canceled) {
				return TaskRunResult{}, apperr.Wrap(apperr.CodeTaskCancelled, "插件任务已取消。", manifest.Name, ctx.Err())
			}
			return TaskRunResult{}, apperr.Wrap(apperr.CodePluginCrashed, "读取插件输出流失败。", fmt.Sprintf("plugin=%s stderr=%q", manifest.Name, stderrBuf.String()), rErr)
		}
	}

	// Drain remaining stdout BEFORE calling cmd.Wait() to uphold os/exec.Cmd.StdoutPipe contract
	// (calling Wait concurrently with pipe reads is a data race because Wait closes the pipe).
	drainDone := make(chan struct{})
	go func() {
		defer close(drainDone)
		_, _ = io.Copy(io.Discard, reader)
	}()

	var waitErr error
	select {
	case <-drainDone:
		waitErr = cmd.Wait()
	case <-time.After(3 * time.Second):
		// Plugin sent terminal message but kept stdout open; terminate it and bound drain wait
		// so a grandchild process inheriting stdout cannot hang RunTask indefinitely.
		if cmd.Process != nil {
			_ = cmd.Process.Kill()
		}
		select {
		case <-drainDone:
		case <-time.After(2 * time.Second):
		}
		waitErr = cmd.Wait()
	}
	elapsed := time.Since(start)

	if pluginErrMsg != nil {
		code := strings.TrimSpace(pluginErrMsg.Code)
		if !apperr.IsValidCode(code) {
			code = apperr.CodePluginCrashed
		}
		msg := strings.TrimSpace(pluginErrMsg.Message)
		if msg == "" {
			msg = fmt.Sprintf("插件「%s」返回执行错误。", manifest.Name)
		}
		pluginErr = apperr.New(code, msg, fmt.Sprintf("plugin=%s detail=%s stderr=%q", manifest.Name, pluginErrMsg.Detail, stderrBuf.String()))
	}

	if errors.Is(runCtx.Err(), context.DeadlineExceeded) {
		return TaskRunResult{}, apperr.New(apperr.CodePluginCrashed, "插件执行超时并已被宿主终止。", fmt.Sprintf("plugin=%s timeout=%s stderr=%q", manifest.Name, timeout, stderrBuf.String()))
	}
	if errors.Is(ctx.Err(), context.Canceled) {
		return TaskRunResult{}, apperr.Wrap(apperr.CodeTaskCancelled, "插件任务已取消。", manifest.Name, ctx.Err())
	}
	if pluginErr != nil {
		if h.logger != nil {
			h.logger.LogError("plugin", pluginErr)
		}
		return TaskRunResult{}, pluginErr
	}
	if finalResult == nil {
		return TaskRunResult{}, apperr.Wrap(
			apperr.CodePluginCrashed,
			fmt.Sprintf("插件「%s」异常退出且未返回结果，主程序未受影响。", manifest.Name),
			fmt.Sprintf("plugin=%s waitErr=%v stderr=%q", manifest.Name, waitErr, stderrBuf.String()),
			waitErr,
		)
	}
	if waitErr != nil {
		return TaskRunResult{}, apperr.Wrap(
			apperr.CodePluginCrashed,
			fmt.Sprintf("插件「%s」返回结果后以非零状态异常退出。", manifest.Name),
			fmt.Sprintf("plugin=%s waitErr=%v stderr=%q", manifest.Name, waitErr, stderrBuf.String()),
			waitErr,
		)
	}

	if h.logger != nil {
		h.logger.Info("plugin", fmt.Sprintf("插件任务完成: %s (%d ms)", manifest.Name, elapsed.Milliseconds()),
			fmt.Sprintf("plugin=%s version=%s task=%s type=%s artifacts=%v elapsedMs=%d stderr=%q",
				manifest.Name, manifest.Version, task.TaskID, task.TaskType, finalResult.Artifacts, elapsed.Milliseconds(), truncate(stderrBuf.String(), 512)))
	}
	return TaskRunResult{
		PluginID:   pluginIDForPath(absBin),
		PluginName: manifest.Name,
		TaskID:     task.TaskID,
		TaskType:   task.TaskType,
		InputPath:  task.InputPath,
		OutputDir:  task.OutputDir,
		Manifest:   manifest,
		Result:     *finalResult,
		ElapsedMs:  elapsed.Milliseconds(),
	}, nil
}

func (h *Host) failProbe(info PluginInfo, err error) PluginInfo {
	pub := apperr.ToPublic(err)
	if pub.Code == apperr.CodePluginProtocolMismatch {
		info.Status = StatusProtocolMismatch
	} else {
		info.Status = StatusError
	}
	info.ErrorCode = pub.Code
	info.ErrorMessage = pub.UserMessage
	if h.logger != nil {
		h.logger.Warn("plugin", pub.Code, "插件探测失败", fmt.Sprintf("bin=%s err=%s", info.BinaryPath, err.Error()))
	}
	return info
}

func pluginIDForPath(binPath string) string {
	norm := strings.ToLower(filepath.Clean(binPath))
	sum := sha256.Sum256([]byte(norm))
	return "plg-" + hex.EncodeToString(sum[:8])
}

func readJSONLine(r io.Reader, limit int) ([]byte, error) {
	return readLineFromReader(bufio.NewReaderSize(r, 64<<10), limit)
}

func readLineFromReader(br *bufio.Reader, limit int) ([]byte, error) {
	var buf bytes.Buffer
	for {
		chunk, isPrefix, err := br.ReadLine()
		if len(chunk) > 0 {
			if buf.Len()+len(chunk) > limit {
				return nil, fmt.Errorf("plugin JSON line exceeds %d bytes", limit)
			}
			buf.Write(chunk)
		}
		if err != nil {
			if errors.Is(err, io.EOF) && buf.Len() > 0 {
				return bytes.TrimSpace(buf.Bytes()), nil
			}
			return nil, err
		}
		if !isPrefix {
			trimmed := bytes.TrimSpace(buf.Bytes())
			if len(trimmed) == 0 {
				buf.Reset()
				continue
			}
			return trimmed, nil
		}
	}
}

func killAndWait(cmd *exec.Cmd, _ context.Context) error {
	if cmd == nil || cmd.Process == nil {
		return nil
	}
	_ = cmd.Process.Kill()
	return cmd.Wait()
}

type cappedBuffer struct {
	mu    sync.Mutex
	buf   bytes.Buffer
	limit int
}

func (c *cappedBuffer) Write(p []byte) (int, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	rem := c.limit - c.buf.Len()
	if rem > 0 {
		if len(p) <= rem {
			c.buf.Write(p)
		} else {
			c.buf.Write(p[:rem])
		}
	}
	return len(p), nil
}

func (c *cappedBuffer) String() string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return strings.TrimSpace(c.buf.String())
}

func truncate(s string, max int) string {
	if max <= 0 {
		return ""
	}
	if len(s) <= max {
		return s
	}
	cut := max
	for cut > 0 && !utf8.RuneStart(s[cut]) {
		cut--
	}
	return s[:cut] + "..."
}
