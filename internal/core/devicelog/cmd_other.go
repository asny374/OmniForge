//go:build !windows

package devicelog

import "os/exec"

func configureHiddenCmd(_ *exec.Cmd) {}
