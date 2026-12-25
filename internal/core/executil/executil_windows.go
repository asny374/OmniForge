//go:build windows

package executil

import (
	"os/exec"
	"sync"
	"syscall"
	"unsafe"

	"golang.org/x/sys/windows"
)

func configurePlatformCmd(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{
		HideWindow: true,
	}
}

func runPlatformCmd(cmd *exec.Cmd) error {
	job, jobErr := windows.CreateJobObject(nil, nil)
	if jobErr == nil {
		info := windows.JOBOBJECT_EXTENDED_LIMIT_INFORMATION{
			BasicLimitInformation: windows.JOBOBJECT_BASIC_LIMIT_INFORMATION{
				LimitFlags: windows.JOB_OBJECT_LIMIT_KILL_ON_JOB_CLOSE,
			},
		}
		if _, err := windows.SetInformationJobObject(
			job,
			windows.JobObjectExtendedLimitInformation,
			uintptr(unsafe.Pointer(&info)),
			uint32(unsafe.Sizeof(info)),
		); err != nil {
			_ = windows.CloseHandle(job)
			job = 0
		}
	}

	var jobMu sync.Mutex
	closeJob := func() {
		jobMu.Lock()
		h := job
		job = 0
		jobMu.Unlock()
		if h != 0 {
			_ = windows.CloseHandle(h)
		}
	}
	defer closeJob()

	if job != 0 {
		origCancel := cmd.Cancel
		cmd.Cancel = func() error {
			jobMu.Lock()
			h := job
			jobMu.Unlock()
			if h != 0 {
				_ = windows.TerminateJobObject(h, 1)
			}
			if origCancel != nil {
				return origCancel()
			}
			if cmd.Process != nil {
				return cmd.Process.Kill()
			}
			return nil
		}
	}

	if err := cmd.Start(); err != nil {
		return err
	}

	if job != 0 && cmd.Process != nil {
		if proc, err := windows.OpenProcess(windows.PROCESS_SET_QUOTA|windows.PROCESS_TERMINATE, false, uint32(cmd.Process.Pid)); err == nil {
			_ = windows.AssignProcessToJobObject(job, proc)
			_ = windows.CloseHandle(proc)
		}
	}

	return cmd.Wait()
}
