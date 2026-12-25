//go:build windows

package pluginhost

import (
	"os/exec"
	"strings"
	"syscall"
)

func configurePluginCmd(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{
		HideWindow: true,
	}
}

func isPluginExecutableName(name string) bool {
	return strings.HasSuffix(strings.ToLower(name), ".exe")
}
