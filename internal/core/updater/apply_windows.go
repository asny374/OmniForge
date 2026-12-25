//go:build windows

package updater

import (
	"os/exec"
	"syscall"

	"omniforge/internal/core/apperr"
)

const (
	createNoWindow  = 0x08000000
	detachedProcess = 0x00000008
)

// LaunchInPlaceApply starts the detached PowerShell update script on Windows so it can
// wait for OmniForge.exe to exit, replace OmniForge.exe + plugins/, and relaunch the app.
func LaunchInPlaceApply(plan ApplyPlan) error {
	psExe, err := exec.LookPath("powershell.exe")
	if err != nil {
		psExe = `C:\Windows\System32\WindowsPowerShell\v1.0\powershell.exe`
	}
	cmd := exec.Command(
		psExe,
		"-NoProfile",
		"-NonInteractive",
		"-ExecutionPolicy", "Bypass",
		"-WindowStyle", "Hidden",
		"-File", plan.ScriptPath,
		"-ManifestPath", plan.ManifestPath,
	)
	cmd.Dir = plan.StagingDir
	cmd.SysProcAttr = &syscall.SysProcAttr{
		HideWindow:    true,
		CreationFlags: createNoWindow | detachedProcess,
	}
	if err := cmd.Start(); err != nil {
		return apperr.Wrap(apperr.CodeToolNonZeroExit, "无法启动原地更新程序，请尝试手动替换。", plan.ScriptPath, err)
	}
	return nil
}
