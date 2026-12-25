package executil

import "golang.org/x/sys/windows"

func dllInitFailed(code int) bool {
	return windows.NTStatus(uint32(code)) == windows.STATUS_DLL_INIT_FAILED
}
