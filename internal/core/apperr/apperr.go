// Package apperr implements the unified OmniForge error code system specified in Section 13.
//
// Every error across UI notifications, application logs, plugin protocol, and precheck reports
// shares the format OF-<Category><Sequence>:
//   - OF-1xxx: Input & Format (unrecognized package format, corrupted file, invalid config)
//   - OF-2xxx: Image Processing (unpack/repack failure, missing partition context)
//   - OF-3xxx: Signature & AVB (key mismatch, descriptor rebuild failure)
//   - OF-4xxx: Precheck (blocking precheck items with rule IDs P1-P8)
//   - OF-5xxx: External Tool (non-zero exit code, timeout, output parse failure)
//   - OF-6xxx: Plugin (plugin crash, JSON Lines protocol mismatch/error)
//   - OF-7xxx: Device & Log (ADB disconnected, logcat stream interrupted)
//   - OF-9xxx: Internal Error (unexpected panic/error with stack trace, logged only)
//
// Each Error consists of three parts:
//  1. Code: unified OF-xxxx identifier
//  2. UserMessage: human-readable explanation safe to show directly in the GUI
//  3. TechDetail: technical context, underlying cause, external tool output summary, or stack trace (written ONLY to application logs, never exposed raw to users)
package apperr

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"regexp"
	"runtime"
	"strings"
	"syscall"
)

// Category represents the major category digit in OF-xxxx.
type Category int

const (
	CategoryInput        Category = 1 // OF-1xxx 输入与格式
	CategoryImage        Category = 2 // OF-2xxx 镜像处理
	CategoryAVB          Category = 3 // OF-3xxx 签名与 AVB
	CategoryPrecheck     Category = 4 // OF-4xxx 预检
	CategoryExternalTool Category = 5 // OF-5xxx 外部工具
	CategoryPlugin       Category = 6 // OF-6xxx 插件
	CategoryDeviceLog    Category = 7 // OF-7xxx 设备与日志
	CategoryInternal     Category = 9 // OF-9xxx 内部错误
)

// Canonical error codes used across foundational modules and subsequent pipelines.
const (
	// OF-1xxx: Input & Format
	CodeInvalidPath        = "OF-1001"
	CodeFileNotFound       = "OF-1002"
	CodeUnsupportedFormat  = "OF-1003"
	CodeCorruptedInput     = "OF-1004"
	CodeConfigParseFailed  = "OF-1005"
	CodeSchemaIncompatible = "OF-1006"
	CodeInsufficientSpace  = "OF-1007"

	// OF-2xxx: Image Processing
	CodeImageUnpackFailed  = "OF-2001"
	CodeImageRepackFailed  = "OF-2002"
	CodeContextMissing     = "OF-2003"
	CodeVerifyUnpackFailed = "OF-2004"

	// OF-3xxx: Signature & AVB
	CodeKeyInvalid          = "OF-3001"
	CodeAVBDescriptorFailed = "OF-3002"
	CodeAVBSignFailed       = "OF-3003"

	// OF-4xxx: Precheck
	CodePrecheckBlocked = "OF-4001"
	CodePrecheckRuleErr = "OF-4002"

	// OF-5xxx: External Tool
	CodeToolNotFound     = "OF-5001"
	CodeToolNonZeroExit  = "OF-5002"
	CodeToolTimeout      = "OF-5003"
	CodeToolOutputBroken = "OF-5004"

	// OF-6xxx: Plugin
	CodePluginStartFailed      = "OF-6001"
	CodePluginProtocolMismatch = "OF-6002"
	CodePluginCrashed          = "OF-6003"

	// OF-7xxx: Device & Log
	CodeADBNotConnected  = "OF-7001"
	CodeLogStreamBroken  = "OF-7002"
	CodeLogPersistFailed = "OF-7003"

	// OF-9xxx: Internal Error
	CodeInternalError   = "OF-9001"
	CodeTaskPanicked    = "OF-9002"
	CodeTaskCancelled   = "OF-9003"
	CodeStateSaveFailed = "OF-9004"
)

var validCodePattern = regexp.MustCompile(`^OF-[12345679]\d{3}$`)

// IsValidCode checks whether code strictly conforms to the Section 13 OF-<Category><Sequence> specification.
func IsValidCode(code string) bool {
	return validCodePattern.MatchString(code)
}

// PublicError is the sanitized representation returned to the GUI layer.
// Per Section 13, raw stack traces and internal technical details are NEVER included here.
type PublicError struct {
	Code        string `json:"code"`
	UserMessage string `json:"userMessage"`
	RuleID      string `json:"ruleId,omitempty"` // Populated for OF-4xxx precheck errors (e.g. "P1".."P8")
}

// Error is the structured OmniForge error carrying user-facing explanation and log-only technical context.
type Error struct {
	Code        string
	UserMessage string
	TechDetail  string
	RuleID      string // Optional P1..P8 rule identifier for OF-4xxx
	ToolName    string // Optional external tool binary name for OF-5xxx
	ExitCode    *int   // Optional process exit code for OF-5xxx
	Caller      string // Shortened source path + line + short func name (log-only)
	CauseChain  string // Concrete Go error type chain unwrapped from Cause (log-only)
	Stack       string // Compact call stack or panic stack trace (log-only)
	Cause       error
}

// New constructs a structured OmniForge Error. If code is invalid, it normalizes to OF-9001
// while recording the invalid code in TechDetail so bugs never silently pass.
func New(code, userMessage, techDetail string) *Error {
	normalized := strings.TrimSpace(code)
	if !IsValidCode(normalized) {
		if techDetail != "" {
			techDetail = fmt.Sprintf("[invalid error code %q normalized to %s] %s", code, CodeInternalError, techDetail)
		} else {
			techDetail = fmt.Sprintf("[invalid error code %q normalized to %s]", code, CodeInternalError)
		}
		normalized = CodeInternalError
	}
	if strings.TrimSpace(userMessage) == "" {
		userMessage = "操作未能完成，请查看程序运行日志了解详情。"
	}
	maxFrames := 14
	if normalized == CodeTaskCancelled {
		maxFrames = 0
	}
	caller, stack := captureCallSite(maxFrames)
	return &Error{
		Code:        normalized,
		UserMessage: userMessage,
		TechDetail:  techDetail,
		Caller:      caller,
		Stack:       stack,
	}
}

// Wrap wraps an underlying error into an OmniForge Error, appending cause details into TechDetail.
func Wrap(code, userMessage, techDetail string, cause error) *Error {
	e := New(code, userMessage, techDetail)
	e.Cause = cause
	if cause != nil {
		e.CauseChain = formatCauseChain(cause)
		if e.TechDetail != "" {
			e.TechDetail = fmt.Sprintf("%s | cause: %v", e.TechDetail, cause)
		} else {
			e.TechDetail = fmt.Sprintf("cause: %v", cause)
		}
	}
	return e
}

// NewInternal creates an OF-9xxx internal error and automatically captures the current goroutine stack trace
// for the application log while keeping UserMessage clean and free of stack traces.
func NewInternal(userMessage, techDetail string, cause error) *Error {
	if strings.TrimSpace(userMessage) == "" {
		userMessage = "发生未预期的内部错误，详情已写入程序运行日志。"
	}
	return Wrap(CodeInternalError, userMessage, techDetail, cause)
}

// NewToolError constructs an OF-5xxx error with explicit tool name, exit code, and output summary.
func NewToolError(code, toolName string, exitCode *int, userMessage, outputSummary string, cause error) *Error {
	if !strings.HasPrefix(code, "OF-5") {
		code = CodeToolNonZeroExit
	}
	exitDesc := "n/a"
	if exitCode != nil {
		if *exitCode != 0 {
			exitDesc = fmt.Sprintf("%d (0x%08X)", *exitCode, uint32(*exitCode))
		} else {
			exitDesc = "0"
		}
	}
	detail := fmt.Sprintf("tool=%s exit_code=%s", toolName, exitDesc)
	if strings.TrimSpace(outputSummary) != "" {
		detail = fmt.Sprintf("%s output=%q", detail, truncateDetail(outputSummary, 6144))
	}
	e := Wrap(code, userMessage, detail, cause)
	e.ToolName = toolName
	e.ExitCode = exitCode
	return e
}

// NewPrecheckError constructs an OF-4xxx error bound to a precheck rule (P1-P8).
func NewPrecheckError(ruleID, userMessage, techDetail string) *Error {
	e := New(CodePrecheckBlocked, userMessage, fmt.Sprintf("rule=%s %s", ruleID, techDetail))
	e.RuleID = ruleID
	return e
}

// Error implements the standard Go error interface (safe summary string).
func (e *Error) Error() string {
	if e == nil {
		return ""
	}
	if e.RuleID != "" {
		return fmt.Sprintf("[%s/%s] %s", e.Code, e.RuleID, e.UserMessage)
	}
	return fmt.Sprintf("[%s] %s", e.Code, e.UserMessage)
}

// Unwrap supports errors.Is and errors.As chains.
func (e *Error) Unwrap() error {
	if e == nil {
		return nil
	}
	return e.Cause
}

// Public returns the GUI-safe PublicError containing ONLY Code, UserMessage, and optional RuleID.
func (e *Error) Public() PublicError {
	if e == nil {
		return PublicError{}
	}
	return PublicError{
		Code:        e.Code,
		UserMessage: e.UserMessage,
		RuleID:      e.RuleID,
	}
}

// LogSummary returns the full diagnostic string intended exclusively for application logs.
func (e *Error) LogSummary() string {
	if e == nil {
		return ""
	}
	var b strings.Builder
	fmt.Fprintf(&b, "code=%s user_msg=%q", e.Code, e.UserMessage)
	if e.Caller != "" {
		fmt.Fprintf(&b, " caller=%q", e.Caller)
	}
	if e.RuleID != "" {
		fmt.Fprintf(&b, " rule=%s", e.RuleID)
	}
	if e.ToolName != "" {
		fmt.Fprintf(&b, " tool=%s", e.ToolName)
	}
	if e.ExitCode != nil {
		if *e.ExitCode != 0 {
			fmt.Fprintf(&b, " exit_code=%d (0x%08X)", *e.ExitCode, uint32(*e.ExitCode))
		} else {
			fmt.Fprintf(&b, " exit_code=0")
		}
	}
	causeChain := e.CauseChain
	if causeChain == "" && e.Cause != nil {
		causeChain = formatCauseChain(e.Cause)
	}
	if causeChain != "" {
		fmt.Fprintf(&b, " cause_chain=%q", causeChain)
	}
	if e.TechDetail != "" {
		fmt.Fprintf(&b, " detail=%q", e.TechDetail)
	}
	if e.Stack != "" {
		fmt.Fprintf(&b, "\nstack:\n%s", e.Stack)
	}
	return b.String()
}

// AsError extracts or converts any error into an *Error. Unknown plain errors become OF-9001 with stack trace.
func AsError(err error) *Error {
	if err == nil {
		return nil
	}
	var target *Error
	if errors.As(err, &target) {
		return target
	}
	return NewInternal("发生未预期的内部错误，详情已写入程序运行日志。", "unwrapped standard error", err)
}

// ToPublic converts any Go error into a GUI-safe PublicError.
func ToPublic(err error) *PublicError {
	if err == nil {
		return nil
	}
	p := AsError(err).Public()
	return &p
}

func captureCallSite(maxFrames int) (caller string, stack string) {
	var pcs [32]uintptr
	n := runtime.Callers(2, pcs[:])
	if n == 0 {
		return "", ""
	}
	frames := runtime.CallersFrames(pcs[:n])
	var stackBuilder strings.Builder
	frameIdx := 0
	for {
		frame, more := frames.Next()
		normFile := strings.ReplaceAll(frame.File, "\\", "/")
		fn := frame.Function
		isRuntime := strings.HasPrefix(fn, "runtime.") || strings.HasPrefix(fn, "runtime/")
		isApperrInternal := strings.HasPrefix(fn, "omniforge/internal/core/apperr.") && !strings.HasSuffix(normFile, "_test.go")
		if !isRuntime && !isApperrInternal && normFile != "" {
			loc := fmt.Sprintf("%s:%d %s", shortenFilePath(normFile), frame.Line, shortenFuncName(fn))
			if caller == "" {
				caller = loc
			}
			if maxFrames > 0 && frameIdx < maxFrames {
				frameIdx++
				if stackBuilder.Len() > 0 {
					stackBuilder.WriteByte('\n')
				}
				fmt.Fprintf(&stackBuilder, "  #%02d %s", frameIdx, loc)
			}
		}
		if !more || (caller != "" && (maxFrames <= 0 || frameIdx >= maxFrames)) {
			break
		}
	}
	return caller, stackBuilder.String()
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

func formatCauseChain(cause error) string {
	if cause == nil {
		return ""
	}
	var parts []string
	appendCauseNodes(cause, &parts, 12)
	return strings.Join(parts, " -> ")
}

func appendCauseNodes(cur error, parts *[]string, limit int) {
	if cur == nil || len(*parts) >= limit {
		return
	}
	*parts = append(*parts, describeErrorNode(cur))
	if len(*parts) >= limit {
		return
	}
	if multi, ok := cur.(interface{ Unwrap() []error }); ok {
		for _, child := range multi.Unwrap() {
			appendCauseNodes(child, parts, limit)
			if len(*parts) >= limit {
				return
			}
		}
		return
	}
	if next := errors.Unwrap(cur); next != nil {
		appendCauseNodes(next, parts, limit)
	}
}

func describeErrorNode(err error) string {
	switch v := err.(type) {
	case syscall.Errno:
		return fmt.Sprintf("%T(errno=%d / 0x%08X: %s)", err, uintptr(v), uintptr(v), v.Error())
	case *os.PathError:
		return fmt.Sprintf("%T(op=%q path=%q err=%v)", err, v.Op, v.Path, v.Err)
	case *os.LinkError:
		return fmt.Sprintf("%T(op=%q old=%q new=%q err=%v)", err, v.Op, v.Old, v.New, v.Err)
	case *os.SyscallError:
		return fmt.Sprintf("%T(syscall=%q err=%v)", err, v.Syscall, v.Err)
	case *exec.ExitError:
		code := v.ExitCode()
		pid := 0
		if v.ProcessState != nil {
			pid = v.Pid()
		}
		return fmt.Sprintf("%T(exit_code=%d / 0x%08X pid=%d)", err, code, uint32(code), pid)
	case *Error:
		return fmt.Sprintf("%T(code=%s caller=%q msg=%q)", err, v.Code, v.Caller, v.UserMessage)
	default:
		return fmt.Sprintf("%T(%s)", err, truncateDetail(err.Error(), 256))
	}
}

func truncateDetail(s string, maxChars int) string {
	runes := []rune(strings.TrimSpace(s))
	if len(runes) <= maxChars {
		return string(runes)
	}
	return string(runes[:maxChars]) + "...(truncated)"
}
