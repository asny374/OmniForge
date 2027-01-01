//go:build windows

package toolset

import (
	"os/exec"
	"syscall"
)

func hideWindowCmd(cmd *exec.Cmd) {
	if cmd == nil {
		return
	}
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true}
}
