//go:build !windows

package toolset

import "os/exec"

func hideWindowCmd(cmd *exec.Cmd) {}
