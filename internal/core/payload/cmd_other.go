//go:build !windows

package payload

import "os/exec"

func configureHiddenCmd(cmd *exec.Cmd) {}
