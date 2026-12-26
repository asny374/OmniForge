//go:build !windows

package sysinfo

import (
	"net/http"
	"net/url"
	"os"
)

// InstanceLock is a no-op stub on non-Windows platforms.
type InstanceLock struct{}

// AcquireSingleInstance acquires an instance lock (non-Windows stub).
func AcquireSingleInstance(_ string) (*InstanceLock, bool, error) {
	return &InstanceLock{}, false, nil
}

// Release releases the lock.
func (l *InstanceLock) Release() {}

// FocusExistingWindow is a no-op on non-Windows platforms.
func FocusExistingWindow(_ string) bool { return false }

// IsWindowVisibleByTitle is a no-op stub on non-Windows platforms.
func IsWindowVisibleByTitle(_ string) bool { return false }

// ShowInfoMessageBox is a no-op on non-Windows platforms.
func ShowInfoMessageBox(_, _ string) {}

// ShowWarningMessageBox is a no-op on non-Windows platforms.
func ShowWarningMessageBox(_, _ string) {}

// FindRunningProcessesInDir returns no processes on non-Windows platforms.
func FindRunningProcessesInDir(_ string, _ int) ([]string, error) { return nil, nil }

// SystemProxyURL delegates to http.ProxyFromEnvironment on non-Windows platforms.
func SystemProxyURL(req *http.Request) (*url.URL, error) {
	return http.ProxyFromEnvironment(req)
}

// CurrentExecutablePath returns the current executable path.
func CurrentExecutablePath() string {
	p, _ := os.Executable()
	return p
}
