//go:build windows

package sysinfo

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"unsafe"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"
)

var (
	user32DLL               = windows.NewLazySystemDLL("user32.dll")
	procFindWindowW         = user32DLL.NewProc("FindWindowW")
	procEnumWindows         = user32DLL.NewProc("EnumWindows")
	procGetWindowTextW      = user32DLL.NewProc("GetWindowTextW")
	procGetWindowTextLenW   = user32DLL.NewProc("GetWindowTextLengthW")
	procGetWindowThreadPID  = user32DLL.NewProc("GetWindowThreadProcessId")
	procIsIconic            = user32DLL.NewProc("IsIconic")
	procIsWindowVisible     = user32DLL.NewProc("IsWindowVisible")
	procShowWindow          = user32DLL.NewProc("ShowWindow")
	procSetForegroundWnd    = user32DLL.NewProc("SetForegroundWindow")
	procMessageBoxW         = user32DLL.NewProc("MessageBoxW")
)

const (
	swShow            = 5
	swRestore         = 9
	mbOK              = 0x00000000
	mbIconInformation = 0x00000040
	mbIconWarning     = 0x00000030
	mbSetForeground   = 0x00010000
	mbTopmost         = 0x00040000
)

// InstanceLock guards a single OmniForge instance per dataRoot via a Windows named mutex.
type InstanceLock struct {
	handle windows.Handle
	name   string
}

// AcquireSingleInstance acquires a named mutex scoped to dataRoot.
// If another instance is already running against the same dataRoot, returns (nil, true, nil).
func AcquireSingleInstance(dataRoot string) (*InstanceLock, bool, error) {
	norm := strings.ToLower(ExpandLongPath(filepath.Clean(dataRoot)))
	sum := sha256.Sum256([]byte(norm))
	mutexName := "Local\\OmniForge-SingleInstance-" + hex.EncodeToString(sum[:16])

	namePtr, err := windows.UTF16PtrFromString(mutexName)
	if err != nil {
		return nil, false, err
	}
	h, err := windows.CreateMutex(nil, false, namePtr)
	if errors.Is(err, windows.ERROR_ALREADY_EXISTS) {
		if h != 0 {
			_ = windows.CloseHandle(h)
		}
		return nil, true, nil
	}
	if err != nil {
		return nil, false, err
	}
	return &InstanceLock{handle: h, name: mutexName}, false, nil
}

// Release releases the Windows named mutex handle.
func (l *InstanceLock) Release() {
	if l == nil || l.handle == 0 {
		return
	}
	_ = windows.CloseHandle(l.handle)
	l.handle = 0
}

type enumWindowSearch struct {
	title   string
	pid     uint32
	exePath string
	matched uintptr
}

func queryProcessExePath(pid uint32) string {
	if pid == 0 {
		return ""
	}
	h, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION, false, pid)
	if err != nil {
		return ""
	}
	defer windows.CloseHandle(h)
	buf := make([]uint16, 1024)
	size := uint32(len(buf))
	if err := windows.QueryFullProcessImageName(h, 0, &buf[0], &size); err != nil {
		return ""
	}
	return windows.UTF16ToString(buf[:size])
}

var (
	enumWindowOnce     sync.Once
	enumWindowCB       uintptr
	enumWindowMu       sync.Mutex
	enumWindowSeq      atomic.Uintptr
	enumWindowSearches = map[uintptr]*enumWindowSearch{}
)

func getEnumWindowsCallback() uintptr {
	enumWindowOnce.Do(func() {
		enumWindowCB = syscall.NewCallback(func(hwnd, lParam uintptr) uintptr {
			enumWindowMu.Lock()
			st := enumWindowSearches[lParam]
			enumWindowMu.Unlock()
			if st == nil {
				return 0
			}
			var winPID uint32
			_, _, _ = procGetWindowThreadPID.Call(hwnd, uintptr(unsafe.Pointer(&winPID)))
			if st.pid != 0 && winPID != st.pid {
				return 1 // continue
			}
			if st.exePath != "" {
				procExe := queryProcessExePath(winPID)
				if procExe == "" || !strings.EqualFold(filepath.Clean(procExe), filepath.Clean(st.exePath)) {
					return 1
				}
			}
			textLen, _, _ := procGetWindowTextLenW.Call(hwnd)
			if textLen == 0 || textLen > 512 {
				return 1
			}
			buf := make([]uint16, textLen+1)
			n, _, _ := procGetWindowTextW.Call(hwnd, uintptr(unsafe.Pointer(&buf[0])), uintptr(len(buf)))
			if n > 0 && windows.UTF16ToString(buf[:n]) == st.title {
				st.matched = hwnd
				return 0 // stop
			}
			return 1
		})
	})
	return enumWindowCB
}

func findWindowByTitleAndPID(title string, pid uint32) uintptr {
	return findWindowByTitle(title, pid, "")
}

func findWindowByTitle(title string, pid uint32, exePath string) uintptr {
	if strings.TrimSpace(title) == "" {
		return 0
	}
	st := &enumWindowSearch{title: title, pid: pid, exePath: exePath}
	token := enumWindowSeq.Add(1)
	if token == 0 {
		token = enumWindowSeq.Add(1)
	}
	enumWindowMu.Lock()
	enumWindowSearches[token] = st
	enumWindowMu.Unlock()
	defer func() {
		enumWindowMu.Lock()
		delete(enumWindowSearches, token)
		enumWindowMu.Unlock()
	}()
	_, _, _ = procEnumWindows.Call(getEnumWindowsCallback(), token)
	return st.matched
}

func focusHWND(hwnd uintptr) bool {
	if hwnd == 0 {
		return false
	}
	visible, _, _ := procIsWindowVisible.Call(hwnd)
	if visible == 0 {
		_, _, _ = procShowWindow.Call(hwnd, swShow)
	}
	iconic, _, _ := procIsIconic.Call(hwnd)
	if iconic != 0 {
		_, _, _ = procShowWindow.Call(hwnd, swRestore)
	}
	_, _, _ = procSetForegroundWnd.Call(hwnd)
	return true
}

// FocusExistingWindow restores (including hidden system-tray windows) and brings
// an existing top-level window matching title and current executable to the foreground.
func FocusExistingWindow(title string) bool {
	if strings.TrimSpace(title) == "" {
		return false
	}
	if curExe, err := os.Executable(); err == nil && strings.TrimSpace(curExe) != "" {
		if hwnd := findWindowByTitle(title, 0, ExpandLongPath(curExe)); hwnd != 0 {
			return focusHWND(hwnd)
		}
		return false
	}
	titlePtr, err := windows.UTF16PtrFromString(title)
	if err != nil {
		return false
	}
	hwnd, _, _ := procFindWindowW.Call(0, uintptr(unsafe.Pointer(titlePtr)))
	return focusHWND(hwnd)
}

// FocusProcessWindowByTitle restores and focuses a top-level window matching title owned by pid.
func FocusProcessWindowByTitle(title string, pid uint32) bool {
	return focusHWND(findWindowByTitleAndPID(title, pid))
}

// IsWindowVisibleByTitle reports whether a top-level window with the given title exists and is visible.
func IsWindowVisibleByTitle(title string) bool {
	if strings.TrimSpace(title) == "" {
		return false
	}
	titlePtr, err := windows.UTF16PtrFromString(title)
	if err != nil {
		return false
	}
	hwnd, _, _ := procFindWindowW.Call(0, uintptr(unsafe.Pointer(titlePtr)))
	if hwnd == 0 {
		return false
	}
	visible, _, _ := procIsWindowVisible.Call(hwnd)
	return visible != 0
}

// IsProcessWindowVisibleByTitle reports whether a top-level window matching title owned by pid is visible.
func IsProcessWindowVisibleByTitle(title string, pid uint32) bool {
	hwnd := findWindowByTitleAndPID(title, pid)
	if hwnd == 0 {
		return false
	}
	visible, _, _ := procIsWindowVisible.Call(hwnd)
	return visible != 0
}

// ShowInfoMessageBox displays a native Windows information dialog.
func ShowInfoMessageBox(title, message string) {
	showMessageBox(title, message, mbOK|mbIconInformation|mbSetForeground|mbTopmost)
}

// ShowWarningMessageBox displays a native Windows warning dialog.
func ShowWarningMessageBox(title, message string) {
	showMessageBox(title, message, mbOK|mbIconWarning|mbSetForeground|mbTopmost)
}

func showMessageBox(title, message string, flags uintptr) {
	tPtr, err1 := windows.UTF16PtrFromString(title)
	mPtr, err2 := windows.UTF16PtrFromString(message)
	if err1 != nil || err2 != nil {
		return
	}
	_, _, _ = procMessageBoxW.Call(0, uintptr(unsafe.Pointer(mPtr)), uintptr(unsafe.Pointer(tPtr)), flags)
}

// FindRunningProcessesInDir returns executable paths of running processes whose binary resides
// inside dir (excluding excludePID). Used before in-place updates to detect other OmniForge
// instances or active plugin processes holding locks on OmniForge.exe / plugins/*.exe.
func FindRunningProcessesInDir(dir string, excludePID int) ([]string, error) {
	normDir := strings.ToLower(ExpandLongPath(filepath.Clean(dir)))
	if normDir == "" {
		return nil, nil
	}
	prefix := normDir + string(filepath.Separator)

	snap, err := windows.CreateToolhelp32Snapshot(windows.TH32CS_SNAPPROCESS, 0)
	if err != nil {
		return nil, err
	}
	defer windows.CloseHandle(snap)

	var entry windows.ProcessEntry32
	entry.Size = uint32(unsafe.Sizeof(entry))
	if err := windows.Process32First(snap, &entry); err != nil {
		return nil, nil
	}

	var hits []string
	for {
		pid := int(entry.ProcessID)
		if pid > 0 && pid != excludePID {
			if imgPath, ok := queryProcessImagePath(uint32(pid)); ok {
				normImg := strings.ToLower(ExpandLongPath(filepath.Clean(imgPath)))
				if strings.HasPrefix(normImg, prefix) {
					hits = append(hits, fmt.Sprintf("%s (PID %d)", filepath.Base(imgPath), pid))
				}
			}
		}
		if err := windows.Process32Next(snap, &entry); err != nil {
			break
		}
	}
	return hits, nil
}

func queryProcessImagePath(pid uint32) (string, bool) {
	h, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION, false, pid)
	if err != nil {
		return "", false
	}
	defer windows.CloseHandle(h)

	buf := make([]uint16, 1024)
	size := uint32(len(buf))
	if err := windows.QueryFullProcessImageName(h, 0, &buf[0], &size); err != nil || size == 0 {
		return "", false
	}
	return windows.UTF16ToString(buf[:size]), true
}

// SystemProxyURL resolves HTTP/HTTPS proxy from environment variables first, falling back to
// Windows Internet Settings registry (WinINET / Clash / V2Ray system proxy) when env is unset.
func SystemProxyURL(req *http.Request) (*url.URL, error) {
	if u, err := http.ProxyFromEnvironment(req); err != nil || u != nil {
		return u, err
	}
	if req == nil || req.URL == nil {
		return nil, nil
	}
	k, err := registry.OpenKey(registry.CURRENT_USER, `Software\Microsoft\Windows\CurrentVersion\Internet Settings`, registry.QUERY_VALUE)
	if err != nil {
		return nil, nil
	}
	defer k.Close()

	enabled, _, err := k.GetIntegerValue("ProxyEnable")
	if err != nil || enabled == 0 {
		return nil, nil
	}
	rawServer, _, err := k.GetStringValue("ProxyServer")
	if err != nil || strings.TrimSpace(rawServer) == "" {
		return nil, nil
	}
	override, _, _ := k.GetStringValue("ProxyOverride")
	if isProxyBypassed(req.URL.Hostname(), override) {
		return nil, nil
	}
	return parseWinProxyServer(rawServer, req.URL.Scheme)
}

func isProxyBypassed(host, override string) bool {
	h := strings.ToLower(strings.TrimSpace(host))
	if h == "" || h == "localhost" || h == "127.0.0.1" || h == "::1" {
		return true
	}
	for _, rule := range strings.Split(override, ";") {
		r := strings.ToLower(strings.TrimSpace(rule))
		if r == "" {
			continue
		}
		if r == "<local>" && !strings.Contains(h, ".") {
			return true
		}
		if r == h {
			return true
		}
		if strings.HasPrefix(r, "*.") && strings.HasSuffix(h, r[1:]) {
			return true
		}
	}
	return false
}

func parseWinProxyServer(rawServer, reqScheme string) (*url.URL, error) {
	raw := strings.TrimSpace(rawServer)
	scheme := strings.ToLower(strings.TrimSpace(reqScheme))
	selected := raw

	if strings.Contains(raw, "=") {
		selected = ""
		parts := strings.Split(raw, ";")
		var httpFallback string
		var socksFallback string
		for _, p := range parts {
			kv := strings.SplitN(strings.TrimSpace(p), "=", 2)
			if len(kv) != 2 {
				continue
			}
			k := strings.ToLower(strings.TrimSpace(kv[0]))
			v := strings.TrimSpace(kv[1])
			if v == "" {
				continue
			}
			if k == scheme {
				selected = v
				break
			}
			if k == "http" && httpFallback == "" {
				httpFallback = v
			}
			if (k == "socks" || k == "socks5") && socksFallback == "" {
				if !strings.Contains(v, "://") {
					socksFallback = "socks5://" + v
				} else {
					socksFallback = v
				}
			}
		}
		if selected == "" {
			if httpFallback != "" {
				selected = httpFallback
			} else {
				selected = socksFallback
			}
		}
	}
	if selected == "" {
		return nil, nil
	}
	if !strings.Contains(selected, "://") {
		selected = "http://" + selected
	}
	u, err := url.Parse(selected)
	if err != nil || u.Host == "" {
		return nil, nil
	}
	return u, nil
}

// CurrentExecutablePath returns the normalized absolute path of the running binary.
func CurrentExecutablePath() string {
	p, err := os.Executable()
	if err != nil {
		return ""
	}
	return ExpandLongPath(p)
}
