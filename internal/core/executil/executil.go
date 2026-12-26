// Package executil wraps external binary execution with full support for paths containing
// Chinese characters and spaces (Spec Global Hard Constraint #1), timeout enforcement,
// console window suppression on Windows, OF-5xxx structured error wrapping, and automatic applog auditing.
package executil

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"omniforge/internal/core/apperr"
	"omniforge/internal/core/applog"
)

// Request describes an external process invocation.
type Request struct {
	RetryDLLInit bool          // Opt in only for verified bundled Cygwin tools.
	BinaryPath   string        // Full path or binary name
	Args         []string      // Process arguments (never shell-concatenated; passed directly via CreateProcess argv escaping)
	WorkDir      string        // Optional working directory (supports Chinese & spaces)
	Env          []string      // Optional extra environment KEY=VALUE pairs
	Timeout      time.Duration // Optional timeout (defaults to 10 minutes if <= 0)
	OutputLimit  int           // Optional byte limit per stream; additional output is drained.
}

// Result holds the execution outcome of an external process.
type Result struct {
	PID      int
	Attempts int
	Stdout   string
	Stderr   string
	ExitCode int
	Elapsed  time.Duration
}

type cappedOutput struct {
	buffer *bytes.Buffer
	limit  int
}

func (w *cappedOutput) Write(p []byte) (int, error) {
	switch remaining := w.limit - w.buffer.Len(); {
	case remaining >= len(p):
		_, _ = w.buffer.Write(p)
	case remaining > 0:
		_, _ = w.buffer.Write(p[:remaining])
		w.buffer.WriteString("\n[输出已截断]")
	}
	return len(p), nil
}

// CombinedOutput returns trimmed stdout + stderr suitable for diagnostic summaries.
func (r Result) CombinedOutput() string {
	out := strings.TrimSpace(r.Stdout)
	errOut := strings.TrimSpace(r.Stderr)
	if out != "" && errOut != "" {
		return out + "\n" + errOut
	}
	if errOut != "" {
		return errOut
	}
	return out
}

// Runner executes external binaries and records audit entries in applog.
type Runner struct {
	logger *applog.Logger
}

// NewRunner creates an external command Runner backed by logger.
func NewRunner(logger *applog.Logger) *Runner {
	return &Runner{logger: logger}
}

// Run executes req safely without shell interpolation, preserving Chinese characters and spaces.
func (r *Runner) Run(ctx context.Context, req Request) (Result, error) {
	bin := strings.TrimSpace(req.BinaryPath)
	if bin == "" {
		return Result{}, apperr.New(apperr.CodeToolNotFound, "外部工具路径为空。", "empty Request.BinaryPath")
	}

	// If bin contains path separators, verify file existence directly for clearer OF-5001 diagnosis
	if strings.ContainsAny(bin, `/\`) {
		cleanedBin := filepath.Clean(bin)
		if info, err := os.Stat(cleanedBin); err != nil || info.IsDir() {
			ae := apperr.NewToolError(
				apperr.CodeToolNotFound,
				filepath.Base(cleanedBin),
				nil,
				fmt.Sprintf("未找到所需的外部工具：%s", filepath.Base(cleanedBin)),
				fmt.Sprintf("missing binary at %s", cleanedBin),
				err,
			)
			if r.logger != nil {
				r.logger.LogError("executil", ae)
			}
			return Result{}, ae
		}
		bin = cleanedBin
	}

	timeout := req.Timeout
	if timeout <= 0 {
		timeout = 10 * time.Minute
	}
	runCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	var dir string

	if strings.TrimSpace(req.WorkDir) != "" {
		cleanWD := filepath.Clean(req.WorkDir)
		if info, err := os.Stat(cleanWD); err != nil || !info.IsDir() {
			ae := apperr.Wrap(apperr.CodeInvalidPath, "外部工具工作目录不存在。", fmt.Sprintf("workdir=%s", cleanWD), err)
			if r.logger != nil {
				r.logger.LogError("executil", ae)
			}
			return Result{}, ae
		}
		dir = cleanWD
	}
	var stdoutBuf, stderrBuf bytes.Buffer
	toolDisplay := filepath.Base(bin)
	loggedArgs := redactSensitiveArgs(req.Args)
	if r.logger != nil {
		r.logger.Info(
			"executil",
			fmt.Sprintf("调用底层工具: %s", toolDisplay),
			fmt.Sprintf("bin=%q\ncwd=%q\ntimeout=%s\nargs=%q", bin, dir, timeout, loggedArgs),
		)
	}
	start := time.Now()
	attempts := 0
	var lastPID int
	var runErr error
	for {
		if runCtx.Err() != nil {
			runErr = runCtx.Err()
			break
		}
		cmd := exec.CommandContext(runCtx, bin, req.Args...)
		cmd.WaitDelay = 5 * time.Second
		configurePlatformCmd(cmd)
		cmd.Dir = dir
		if len(req.Env) > 0 {
			cmd.Env = append(os.Environ(), req.Env...)
		}
		cmd.Stdout = &stdoutBuf
		cmd.Stderr = &stderrBuf
		if req.OutputLimit > 0 {
			cmd.Stdout = &cappedOutput{buffer: &stdoutBuf, limit: req.OutputLimit}
			cmd.Stderr = &cappedOutput{buffer: &stderrBuf, limit: req.OutputLimit}
		}
		attempts++
		runErr = runPlatformCmd(cmd)
		if cmd.Process != nil {
			lastPID = cmd.Process.Pid
		}
		// A normal command error (or any evidence of output) must never replay
		// a filesystem operation. Only retry the silent loader failure observed
		// before tool startup. All attempts share a single deadline.
		var failure *exec.ExitError
		if !req.RetryDLLInit || attempts >= 3 || stdoutBuf.Len() != 0 || stderrBuf.Len() != 0 ||
			!errors.As(runErr, &failure) || !dllInitFailed(failure.ExitCode()) || runCtx.Err() != nil {
			break
		}
		delay := time.Duration(attempts) * 150 * time.Millisecond
		if r.logger != nil {
			fCode := failure.ExitCode()
			r.logger.Warn("executil", apperr.CodeToolNonZeroExit, "内嵌工具 DLL 初始化失败（0xC0000142），等待重新启动。",
				fmt.Sprintf("pid=%d path=%q cwd=%q attempt=%d exit_code=%d (0x%08X) delay_ms=%d", lastPID, bin, dir, attempts, fCode, uint32(fCode), delay.Milliseconds()))
		}
		select {
		case <-runCtx.Done():
		case <-time.After(delay):
		}
	}
	elapsed := time.Since(start)

	res := Result{
		PID:      lastPID,
		Attempts: attempts,
		Stdout:   stdoutBuf.String(),
		Stderr:   stderrBuf.String(),
		ExitCode: 0,
		Elapsed:  elapsed,
	}

	if runErr == nil {
		if r.logger != nil {
			if attempts > 1 {
				r.logger.Info("executil", "内嵌工具重新启动后执行成功。", fmt.Sprintf("tool=%q pid=%d attempts=%d elapsed_ms=%d", toolDisplay, res.PID, attempts, elapsed.Milliseconds()))
			}
			r.logger.LogSubprocess(toolDisplay, bin, dir, loggedArgs, res.PID, attempts, 0, elapsed, res.Stdout, res.Stderr)
		}
		return res, nil
	}

	// Check timeout vs parent cancellation first
	if errors.Is(runCtx.Err(), context.DeadlineExceeded) && ctx.Err() == nil {
		res.ExitCode = -1
		if r.logger != nil {
			r.logger.LogSubprocess(toolDisplay, bin, dir, loggedArgs, res.PID, attempts, res.ExitCode, elapsed, res.Stdout, res.Stderr)
		}
		ae := apperr.NewToolError(
			apperr.CodeToolTimeout,
			toolDisplay,
			&res.ExitCode,
			fmt.Sprintf("外部工具 %s 执行超时（超过 %s）。", toolDisplay, timeout),
			formatSubprocessSummary(bin, dir, loggedArgs, res.PID, attempts, &res.ExitCode, elapsed, res.Stdout, res.Stderr),
			runCtx.Err(),
		)
		if r.logger != nil {
			r.logger.LogError("executil", ae)
		}
		return res, ae
	}
	if ctx.Err() != nil {
		res.ExitCode = -1
		return res, ctx.Err()
	}

	var exitErr *exec.ExitError
	if errors.As(runErr, &exitErr) {
		code := exitErr.ExitCode()
		res.ExitCode = code
		message := fmt.Sprintf("外部工具 %s 执行失败（退出码 %d）。", toolDisplay, code)
		if dllInitFailed(code) {
			message = fmt.Sprintf("外部工具 %s 的 DLL 初始化失败（0xC0000142）。请查看工具启动日志。", toolDisplay)
			if r.logger != nil {
				r.logger.Error("executil", apperr.CodeToolNonZeroExit, message, fmt.Sprintf("pid=%d path=%q cwd=%q attempts=%d exit_code=%d (0x%08X) elapsed_ms=%d", res.PID, bin, dir, attempts, code, uint32(code), elapsed.Milliseconds()))
			}
		}
		if r.logger != nil {
			r.logger.LogSubprocess(toolDisplay, bin, dir, loggedArgs, res.PID, attempts, code, elapsed, res.Stdout, res.Stderr)
		}
		ae := apperr.NewToolError(
			apperr.CodeToolNonZeroExit,
			toolDisplay,
			&code,
			message,
			formatSubprocessSummary(bin, dir, loggedArgs, res.PID, attempts, &code, elapsed, res.Stdout, res.Stderr),
			runErr,
		)
		return res, ae
	}

	if r.logger != nil {
		r.logger.LogSubprocess(toolDisplay, bin, dir, loggedArgs, res.PID, attempts, -1, elapsed, res.Stdout, res.Stderr)
	}
	ae := apperr.NewToolError(
		apperr.CodeToolNotFound,
		toolDisplay,
		nil,
		fmt.Sprintf("无法启动外部工具 %s，请检查工具仓完整性。", toolDisplay),
		formatSubprocessSummary(bin, dir, loggedArgs, res.PID, attempts, nil, elapsed, res.Stdout, res.Stderr),
		runErr,
	)
	if r.logger != nil {
		r.logger.LogError("executil", ae)
	}
	return res, ae
}

// redactSensitiveArgs returns a copy of args with known secret CLI parameter values
// (e.g. APatch SuperKey passed via -S / --superkey) masked before logging.
func redactSensitiveArgs(args []string) []string {
	if len(args) == 0 {
		return nil
	}
	out := make([]string, len(args))
	copy(out, args)
	maskNext := false
	for i, a := range out {
		if maskNext {
			out[i] = "<REDACTED>"
			maskNext = false
			continue
		}
		low := strings.ToLower(strings.TrimSpace(a))
		switch {
		case a == "-S" || low == "--superkey" || low == "--password" || low == "--token" || low == "--secret":
			maskNext = true
		case strings.HasPrefix(a, "-S") && len(a) > 2:
			out[i] = "-S<REDACTED>"
		case strings.HasPrefix(low, "--superkey="):
			out[i] = a[:strings.IndexByte(a, '=')+1] + "<REDACTED>"
		case strings.HasPrefix(low, "--password="):
			out[i] = a[:strings.IndexByte(a, '=')+1] + "<REDACTED>"
		case strings.HasPrefix(low, "--token="):
			out[i] = a[:strings.IndexByte(a, '=')+1] + "<REDACTED>"
		case strings.HasPrefix(low, "--secret="):
			out[i] = a[:strings.IndexByte(a, '=')+1] + "<REDACTED>"
		}
	}
	return out
}

func formatSubprocessSummary(bin, workDir string, args []string, pid, attempts int, exitCode *int, elapsed time.Duration, stdout, stderr string) string {
	exitDesc := "n/a"
	if exitCode != nil {
		if *exitCode != 0 {
			exitDesc = fmt.Sprintf("%d (0x%08X)", *exitCode, uint32(*exitCode))
		} else {
			exitDesc = "0"
		}
	}
	var b strings.Builder
	fmt.Fprintf(&b, "pid=%d attempts=%d exit_code=%s elapsed_ms=%d bin=%q cwd=%q argv=%q",
		pid, attempts, exitDesc, elapsed.Milliseconds(), bin, workDir, args)
	if trimmedOut := truncateStreamRunes(stdout, 2048); trimmedOut != "" {
		fmt.Fprintf(&b, " stdout=%q", trimmedOut)
	}
	if trimmedErr := truncateStreamRunes(stderr, 2048); trimmedErr != "" {
		fmt.Fprintf(&b, " stderr=%q", trimmedErr)
	}
	return b.String()
}

func truncateStreamRunes(s string, max int) string {
	r := []rune(strings.TrimSpace(s))
	if len(r) <= max {
		return string(r)
	}
	return string(r[:max]) + "...(truncated)"
}
