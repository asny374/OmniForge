//go:build windows

package toolset

import (
	"context"
	"fmt"
	"os/exec"
	"strings"
	"syscall"

	"omniforge/internal/core/apperr"
)

func hideWindowCmd(cmd *exec.Cmd) {
	if cmd == nil {
		return
	}
	if cmd.SysProcAttr == nil {
		cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true}
	} else {
		cmd.SysProcAttr.HideWindow = true
	}
}

// buildBatchCmd constructs a cmd.exe /d /s /c invocation for .bat/.cmd scripts using
// SysProcAttr.CmdLine so Windows metacharacters (&, |, <, >, ^, (, ), spaces, Unicode)
// remain safely quoted and cannot be interpreted as command separators.
func buildBatchCmd(ctx context.Context, cleanPath string, args []string) (*exec.Cmd, error) {
	if err := validateBatchToken("批处理路径", cleanPath); err != nil {
		return nil, err
	}
	var sb strings.Builder
	sb.WriteString(`cmd.exe /d /s /c ""`)
	sb.WriteString(cleanPath)
	sb.WriteByte('"')
	for i, arg := range args {
		if err := validateBatchToken(fmt.Sprintf("参数 #%d", i+1), arg); err != nil {
			return nil, err
		}
		sb.WriteString(` "`)
		sb.WriteString(arg)
		sb.WriteByte('"')
	}
	sb.WriteByte('"')

	cmd := exec.CommandContext(ctx, "cmd.exe")
	cmd.SysProcAttr = &syscall.SysProcAttr{
		HideWindow: true,
		CmdLine:    sb.String(),
	}
	return cmd, nil
}

func validateBatchToken(label, val string) error {
	if strings.ContainsAny(val, "\r\n\x00") {
		return apperr.New(apperr.CodeInvalidPath, fmt.Sprintf("批处理%s包含非法控制字符，已拦截执行。", label), label)
	}
	if strings.ContainsAny(val, "\"%") {
		return apperr.New(apperr.CodeInvalidPath, fmt.Sprintf("批处理%s包含不安全的 cmd 元字符（\" 或 %%），请改用原生 .exe/.jar 工具或避免在路径/参数中使用该字符。", label), label)
	}
	return nil
}
