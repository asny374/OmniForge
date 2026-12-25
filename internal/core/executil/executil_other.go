//go:build !windows

package executil

import "os/exec"

func configurePlatformCmd(_ *exec.Cmd) {}
func runPlatformCmd(cmd *exec.Cmd) error {
	return cmd.Run()
}
func dllInitFailed(int) bool { return false }
