//go:build windows

package app

import (
	"os"
	"runtime"
	"sync"
	"syscall"
	"time"
	"unicode/utf16"
	"unsafe"

	"golang.org/x/sys/windows"
)

var (
	trayUser32   = windows.NewLazySystemDLL("user32.dll")
	trayShell32  = windows.NewLazySystemDLL("shell32.dll")
	trayKernel32 = windows.NewLazySystemDLL("kernel32.dll")

	procGetModuleHandleW       = trayKernel32.NewProc("GetModuleHandleW")
	procRegisterClassExW       = trayUser32.NewProc("RegisterClassExW")
	procUnregisterClassW       = trayUser32.NewProc("UnregisterClassW")
	procCreateWindowExW        = trayUser32.NewProc("CreateWindowExW")
	procDestroyWindow          = trayUser32.NewProc("DestroyWindow")
	procDefWindowProcW         = trayUser32.NewProc("DefWindowProcW")
	procGetMessageW            = trayUser32.NewProc("GetMessageW")
	procTranslateMessage       = trayUser32.NewProc("TranslateMessage")
	procDispatchMessageW       = trayUser32.NewProc("DispatchMessageW")
	procPostMessageW           = trayUser32.NewProc("PostMessageW")
	procPostQuitMessage        = trayUser32.NewProc("PostQuitMessage")
	procRegisterWindowMessageW = trayUser32.NewProc("RegisterWindowMessageW")
	procLoadIconW              = trayUser32.NewProc("LoadIconW")
	procDestroyIcon            = trayUser32.NewProc("DestroyIcon")
	procCreatePopupMenu        = trayUser32.NewProc("CreatePopupMenu")
	procAppendMenuW            = trayUser32.NewProc("AppendMenuW")
	procSetMenuDefaultItem     = trayUser32.NewProc("SetMenuDefaultItem")
	procTrackPopupMenuEx       = trayUser32.NewProc("TrackPopupMenuEx")
	procDestroyMenu            = trayUser32.NewProc("DestroyMenu")
	procGetCursorPos           = trayUser32.NewProc("GetCursorPos")
	procSetForegroundWindow    = trayUser32.NewProc("SetForegroundWindow")
	procShellNotifyIconW       = trayShell32.NewProc("Shell_NotifyIconW")
	procExtractIconExW         = trayShell32.NewProc("ExtractIconExW")
)

const (
	wmNull          = 0x0000
	wmDestroy       = 0x0002
	wmClose         = 0x0010
	wmContextMenu   = 0x007B
	wmCommand       = 0x0111
	wmLButtonUp     = 0x0202
	wmLButtonDblClk = 0x0203
	wmRButtonUp     = 0x0205
	wmUser          = 0x0400

	wmTrayCallback     = wmUser + 1
	ninBalloonUserClk  = wmUser + 5
	trayIconUID        = 1
	idiApplication     = 32512

	nimAdd    = 0x00000000
	nimModify = 0x00000001
	nimDelete = 0x00000002

	nifMessage = 0x00000001
	nifIcon    = 0x00000002
	nifTip     = 0x00000004
	nifInfo    = 0x00000010

	niifInfo  = 0x00000001
	niifError = 0x00000003

	mfString    = 0x00000000
	mfGrayed    = 0x00000001
	mfDisabled  = 0x00000002
	mfSeparator = 0x00000800

	tpmLeftAlign   = 0x0000
	tpmRightButton = 0x0002
	tpmBottomAlign = 0x0020

	cmdTrayShow         = 1001
	cmdTrayHide         = 1002
	cmdTrayCheckUpdates = 1003
	cmdTrayOpenDataDir  = 1004
	cmdTrayExit         = 1005
)

type winGUID struct {
	Data1 uint32
	Data2 uint16
	Data3 uint16
	Data4 [8]byte
}

type winPoint struct {
	X int32
	Y int32
}

type winMsg struct {
	HWnd    uintptr
	Message uint32
	WParam  uintptr
	LParam  uintptr
	Time    uint32
	Pt      winPoint
}

type wndClassExW struct {
	CbSize        uint32
	Style         uint32
	LpfnWndProc   uintptr
	CbClsExtra    int32
	CbWndExtra    int32
	HInstance     uintptr
	HIcon         uintptr
	HCursor       uintptr
	HbrBackground uintptr
	LpszMenuName  *uint16
	LpszClassName *uint16
	HIconSm       uintptr
}

type notifyIconDataW struct {
	CbSize           uint32
	HWnd             uintptr
	UID              uint32
	UFlags           uint32
	UCallbackMessage uint32
	HIcon            uintptr
	SzTip            [128]uint16
	DwState          uint32
	DwStateMask      uint32
	SzInfo           [256]uint16
	UTimeoutOrVer    uint32
	SzInfoTitle      [64]uint16
	DwInfoFlags      uint32
	GuidItem         winGUID
	HBalloonIcon     uintptr
}

type trayCallbacks struct {
	StatusLine     func() string
	IsWindowHidden func() bool
	OnShowWindow   func()
	OnHideWindow   func()
	OnCheckUpdates func()
	OnOpenDataDir  func()
	OnRequestExit  func()
}

type systemTray struct {
	mu               sync.Mutex
	cb               trayCallbacks
	hwnd             uintptr
	hIcon            uintptr
	ownsIcon         bool
	hInstance        uintptr
	className        *uint16
	taskbarCreatedId uint32
	tooltip          string
	started          bool
	closed           bool
	done             chan struct{}
}

var (
	activeTrayMu sync.RWMutex
	activeTray   *systemTray
)

func startSystemTray(initialTip string, cb trayCallbacks) *systemTray {
	if initialTip == "" {
		initialTip = "OmniForge 安卓改包工作台"
	}
	t := &systemTray{
		cb:      cb,
		tooltip: initialTip,
		done:    make(chan struct{}),
	}
	ready := make(chan bool, 1)
	go t.runLoop(ready)
	if ok := <-ready; !ok {
		return nil
	}
	return t
}

func (t *systemTray) runLoop(ready chan<- bool) {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	defer close(t.done)

	hInst, _, _ := procGetModuleHandleW.Call(0)
	classNamePtr, err := windows.UTF16PtrFromString("OmniForgeSystemTrayWnd")
	if err != nil {
		ready <- false
		return
	}

	taskbarMsgPtr, _ := windows.UTF16PtrFromString("TaskbarCreated")
	var taskbarCreated uint32
	if taskbarMsgPtr != nil {
		id, _, _ := procRegisterWindowMessageW.Call(uintptr(unsafe.Pointer(taskbarMsgPtr)))
		taskbarCreated = uint32(id)
	}

	wndProc := syscall.NewCallback(trayWndProc)
	wc := wndClassExW{
		CbSize:        uint32(unsafe.Sizeof(wndClassExW{})),
		LpfnWndProc:   wndProc,
		HInstance:     hInst,
		LpszClassName: classNamePtr,
	}
	atom, _, _ := procRegisterClassExW.Call(uintptr(unsafe.Pointer(&wc)))
	if atom == 0 {
		// Class may already be registered in same process; proceed to CreateWindowExW.
		_ = atom
	}

	wndTitlePtr, _ := windows.UTF16PtrFromString("OmniForgeTray")
	hwnd, _, _ := procCreateWindowExW.Call(
		0,
		uintptr(unsafe.Pointer(classNamePtr)),
		uintptr(unsafe.Pointer(wndTitlePtr)),
		0,
		0, 0, 0, 0,
		0, 0, hInst, 0,
	)
	if hwnd == 0 {
		ready <- false
		return
	}

	hIcon, ownsIcon := loadTrayIcon()

	t.mu.Lock()
	t.hwnd = hwnd
	t.hIcon = hIcon
	t.ownsIcon = ownsIcon
	t.hInstance = hInst
	t.className = classNamePtr
	t.taskbarCreatedId = taskbarCreated
	t.started = true
	t.mu.Unlock()

	activeTrayMu.Lock()
	activeTray = t
	activeTrayMu.Unlock()

	t.addIconLocked()
	ready <- true

	var msg winMsg
	for {
		ret, _, _ := procGetMessageW.Call(uintptr(unsafe.Pointer(&msg)), 0, 0, 0)
		if int32(ret) <= 0 {
			break
		}
		_, _, _ = procTranslateMessage.Call(uintptr(unsafe.Pointer(&msg)))
		_, _, _ = procDispatchMessageW.Call(uintptr(unsafe.Pointer(&msg)))
	}

	t.mu.Lock()
	t.deleteIconLocked()
	if t.ownsIcon && t.hIcon != 0 {
		_, _, _ = procDestroyIcon.Call(t.hIcon)
		t.hIcon = 0
		t.ownsIcon = false
	}
	t.hwnd = 0
	t.closed = true
	t.mu.Unlock()

	activeTrayMu.Lock()
	if activeTray == t {
		activeTray = nil
	}
	activeTrayMu.Unlock()

	_, _, _ = procUnregisterClassW.Call(uintptr(unsafe.Pointer(classNamePtr)), hInst)
}

func loadTrayIcon() (uintptr, bool) {
	if exePath, err := os.Executable(); err == nil && exePath != "" {
		if exePtr, pErr := windows.UTF16PtrFromString(exePath); pErr == nil {
			var smallIcon uintptr
			count, _, _ := procExtractIconExW.Call(
				uintptr(unsafe.Pointer(exePtr)),
				0,
				0,
				uintptr(unsafe.Pointer(&smallIcon)),
				1,
			)
			if count > 0 && smallIcon != 0 {
				return smallIcon, true
			}
		}
	}
	hIcon, _, _ := procLoadIconW.Call(0, uintptr(idiApplication))
	return hIcon, false
}

func copyUTF16Fixed(dst []uint16, s string) {
	if len(dst) == 0 {
		return
	}
	for i := range dst {
		dst[i] = 0
	}
	enc := utf16.Encode([]rune(s))
	maxLen := len(dst) - 1
	if len(enc) > maxLen {
		enc = enc[:maxLen]
	}
	copy(dst, enc)
}

func (t *systemTray) baseNIDLocked() notifyIconDataW {
	return notifyIconDataW{
		CbSize:           uint32(unsafe.Sizeof(notifyIconDataW{})),
		HWnd:             t.hwnd,
		UID:              trayIconUID,
		UCallbackMessage: wmTrayCallback,
		HIcon:            t.hIcon,
	}
}

func (t *systemTray) addIconLocked() {
	if t.hwnd == 0 {
		return
	}
	nid := t.baseNIDLocked()
	nid.UFlags = nifMessage | nifIcon | nifTip
	copyUTF16Fixed(nid.SzTip[:], t.tooltip)
	_, _, _ = procShellNotifyIconW.Call(nimAdd, uintptr(unsafe.Pointer(&nid)))
}

func (t *systemTray) deleteIconLocked() {
	if t.hwnd == 0 {
		return
	}
	nid := t.baseNIDLocked()
	_, _, _ = procShellNotifyIconW.Call(nimDelete, uintptr(unsafe.Pointer(&nid)))
}

func (t *systemTray) SetTooltip(tip string) {
	if t == nil {
		return
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	if !t.started || t.closed || t.hwnd == 0 || tip == t.tooltip {
		return
	}
	t.tooltip = tip
	nid := t.baseNIDLocked()
	nid.UFlags = nifTip
	copyUTF16Fixed(nid.SzTip[:], tip)
	_, _, _ = procShellNotifyIconW.Call(nimModify, uintptr(unsafe.Pointer(&nid)))
}

func (t *systemTray) ShowBalloon(title, message string, isError bool) {
	if t == nil {
		return
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	if !t.started || t.closed || t.hwnd == 0 {
		return
	}
	nid := t.baseNIDLocked()
	nid.UFlags = nifInfo
	copyUTF16Fixed(nid.SzInfoTitle[:], title)
	copyUTF16Fixed(nid.SzInfo[:], message)
	if isError {
		nid.DwInfoFlags = niifError
	} else {
		nid.DwInfoFlags = niifInfo
	}
	_, _, _ = procShellNotifyIconW.Call(nimModify, uintptr(unsafe.Pointer(&nid)))
}

func (t *systemTray) Close() {
	if t == nil {
		return
	}
	t.mu.Lock()
	hwnd := t.hwnd
	closed := t.closed
	t.mu.Unlock()
	if !closed && hwnd != 0 {
		_, _, _ = procPostMessageW.Call(hwnd, wmClose, 0, 0)
		select {
		case <-t.done:
		case <-time.After(2 * time.Second):
		}
	}
}

func (t *systemTray) showContextMenu(hwnd uintptr) {
	hMenu, _, _ := procCreatePopupMenu.Call()
	if hMenu == 0 {
		return
	}
	defer procDestroyMenu.Call(hMenu)

	appendItem := func(flags uintptr, id uintptr, label string) {
		if label != "" {
			if p, err := windows.UTF16PtrFromString(label); err == nil {
				_, _, _ = procAppendMenuW.Call(hMenu, flags, id, uintptr(unsafe.Pointer(p)))
				runtime.KeepAlive(p)
				return
			}
		}
		_, _, _ = procAppendMenuW.Call(hMenu, flags, id, 0)
	}

	statusText := "OmniForge · 空闲"
	if t.cb.StatusLine != nil {
		if s := t.cb.StatusLine(); s != "" {
			statusText = s
		}
	}
	hidden := false
	if t.cb.IsWindowHidden != nil {
		hidden = t.cb.IsWindowHidden()
	}

	appendItem(mfString|mfGrayed|mfDisabled, 0, statusText)
	appendItem(mfSeparator, 0, "")
	appendItem(mfString, cmdTrayShow, "显示主窗口")
	if !hidden {
		appendItem(mfString, cmdTrayHide, "隐藏到系统托盘")
	}
	appendItem(mfSeparator, 0, "")
	appendItem(mfString, cmdTrayCheckUpdates, "检查更新")
	appendItem(mfString, cmdTrayOpenDataDir, "打开程序数据目录")
	appendItem(mfSeparator, 0, "")
	appendItem(mfString, cmdTrayExit, "完全退出 OmniForge")

	_, _, _ = procSetMenuDefaultItem.Call(hMenu, cmdTrayShow, 0)

	var pt winPoint
	_, _, _ = procGetCursorPos.Call(uintptr(unsafe.Pointer(&pt)))
	_, _, _ = procSetForegroundWindow.Call(hwnd)
	_, _, _ = procTrackPopupMenuEx.Call(
		hMenu,
		tpmLeftAlign|tpmRightButton|tpmBottomAlign,
		uintptr(pt.X),
		uintptr(pt.Y),
		hwnd,
		0,
	)
	_, _, _ = procPostMessageW.Call(hwnd, wmNull, 0, 0)
}

func trayWndProc(hwnd uintptr, msg uint32, wParam, lParam uintptr) uintptr {
	activeTrayMu.RLock()
	t := activeTray
	activeTrayMu.RUnlock()

	if t != nil && t.taskbarCreatedId != 0 && msg == t.taskbarCreatedId {
		t.mu.Lock()
		t.addIconLocked()
		t.mu.Unlock()
		return 0
	}

	switch msg {
	case wmTrayCallback:
		if t == nil {
			return 0
		}
		ev := uint32(lParam & 0xFFFF)
		switch ev {
		case wmLButtonUp, wmLButtonDblClk, ninBalloonUserClk:
			if t.cb.OnShowWindow != nil {
				go t.cb.OnShowWindow()
			}
		case wmRButtonUp, wmContextMenu:
			t.showContextMenu(hwnd)
		}
		return 0

	case wmCommand:
		if t == nil {
			return 0
		}
		cmdID := uint32(wParam & 0xFFFF)
		switch cmdID {
		case cmdTrayShow:
			if t.cb.OnShowWindow != nil {
				go t.cb.OnShowWindow()
			}
		case cmdTrayHide:
			if t.cb.OnHideWindow != nil {
				go t.cb.OnHideWindow()
			}
		case cmdTrayCheckUpdates:
			if t.cb.OnCheckUpdates != nil {
				go t.cb.OnCheckUpdates()
			}
		case cmdTrayOpenDataDir:
			if t.cb.OnOpenDataDir != nil {
				go t.cb.OnOpenDataDir()
			}
		case cmdTrayExit:
			if t.cb.OnRequestExit != nil {
				go t.cb.OnRequestExit()
			}
		}
		return 0

	case wmClose:
		_, _, _ = procDestroyWindow.Call(hwnd)
		return 0

	case wmDestroy:
		_, _, _ = procPostQuitMessage.Call(0)
		return 0
	}

	ret, _, _ := procDefWindowProcW.Call(hwnd, uintptr(msg), wParam, lParam)
	return ret
}
