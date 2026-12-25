package apperr

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"strings"
	"syscall"
	"testing"
)

func TestIsValidCode(t *testing.T) {
	valid := []string{"OF-1001", "OF-2001", "OF-3099", "OF-4001", "OF-5002", "OF-6001", "OF-7001", "OF-9001"}
	for _, c := range valid {
		if !IsValidCode(c) {
			t.Errorf("expected %q to be valid", c)
		}
	}

	invalid := []string{"", "OF-0001", "OF-8001", "OF-100", "OF-10001", "ERR-1001", "of-1001"}
	for _, c := range invalid {
		if IsValidCode(c) {
			t.Errorf("expected %q to be invalid", c)
		}
	}
}

func TestPublicErrorStripsTechDetailAndStack(t *testing.T) {
	cause := errors.New("panic: slice bounds out of range at C:/secret/internal.go:42")
	err := NewInternal("处理请求时出现内部异常，请查看程序日志。", "buffer read offset=4096", cause)

	pub := err.Public()
	if pub.Code != CodeInternalError {
		t.Fatalf("expected code %s, got %s", CodeInternalError, pub.Code)
	}
	if strings.Contains(pub.UserMessage, "slice bounds") || strings.Contains(pub.UserMessage, "goroutine") {
		t.Fatalf("public user message leaked internal details: %q", pub.UserMessage)
	}

	logText := err.LogSummary()
	if !strings.Contains(logText, "slice bounds") {
		t.Fatalf("expected LogSummary to retain cause, got: %s", logText)
	}
	if !strings.Contains(logText, "stack:") {
		t.Fatalf("expected LogSummary to include stack trace for OF-9xxx, got: %s", logText)
	}
}

func TestInvalidCodeNormalizesToInternal(t *testing.T) {
	err := New("BAD-999", "文件读取失败", "path=D:/测试 空格/system.img")
	if err.Code != CodeInternalError {
		t.Fatalf("expected invalid code to normalize to %s, got %s", CodeInternalError, err.Code)
	}
	if !strings.Contains(err.TechDetail, "BAD-999") {
		t.Fatalf("expected TechDetail to note invalid code, got %s", err.TechDetail)
	}
}

func TestToolErrorAndPrecheckError(t *testing.T) {
	exit := 127
	te := NewToolError(CodeToolNonZeroExit, "mkfs.erofs.exe", &exit, "EROFS 镜像打包失败（外部工具返回错误）", "cannot stat symlink", nil)
	if te.Code != CodeToolNonZeroExit {
		t.Fatalf("unexpected code: %s", te.Code)
	}
	if !strings.Contains(te.LogSummary(), "tool=mkfs.erofs.exe") || !strings.Contains(te.LogSummary(), "exit_code=127") {
		t.Fatalf("missing tool metadata in LogSummary: %s", te.LogSummary())
	}

	pe := NewPrecheckError("P1", "修改过的分区位于 vbmeta 验证链内但未配置重签策略", "partition=system")
	if pe.Public().RuleID != "P1" {
		t.Fatalf("expected RuleID P1, got %q", pe.Public().RuleID)
	}
}

func TestCodeLevelCallerStackAndCauseChain(t *testing.T) {
	inner := &os.PathError{Op: "open", Path: "D:/中文 路径/vbmeta.img", Err: syscall.ENOENT}
	wrapped := fmt.Errorf("read header: %w", inner)
	ae := Wrap(CodeUnsupportedFormat, "无法识别该分区镜像的文件系统格式。", "magic=41564230", wrapped)

	if !strings.Contains(ae.Caller, "apperr_test.go:") || !strings.Contains(ae.Caller, "TestCodeLevelCallerStackAndCauseChain") {
		t.Fatalf("expected Caller to point to test function, got %q", ae.Caller)
	}
	if !strings.Contains(ae.Stack, "apperr_test.go:") {
		t.Fatalf("expected compact Stack to include test frame, got %q", ae.Stack)
	}
	if !strings.Contains(ae.CauseChain, "*fs.PathError") && !strings.Contains(ae.CauseChain, "*os.PathError") {
		t.Fatalf("expected CauseChain to expose Go error type, got %q", ae.CauseChain)
	}
	if !strings.Contains(ae.CauseChain, "0x") {
		t.Fatalf("expected CauseChain to include hex errno, got %q", ae.CauseChain)
	}
	summary := ae.LogSummary()
	if !strings.Contains(summary, "caller=") || !strings.Contains(summary, "cause_chain=") || !strings.Contains(summary, "stack:") {
		t.Fatalf("expected LogSummary to include caller/cause_chain/stack, got: %s", summary)
	}

	raw, err := json.Marshal(ae.Public())
	if err != nil {
		t.Fatal(err)
	}
	pubStr := string(raw)
	if strings.Contains(pubStr, "vbmeta.img") || strings.Contains(pubStr, "apperr_test.go") || strings.Contains(pubStr, "stack") {
		t.Fatalf("PublicError leaked technical details: %s", pubStr)
	}
}
