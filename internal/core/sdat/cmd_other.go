//go:build !windows

package sdat

import "os/exec"

func configureHiddenCmd(cmd *exec.Cmd) {}
