//go:build windows

package app

import (
	"runtime"
	"testing"
	"unsafe"
)

func TestWindowsTrayStructLayoutAndLifecycle(t *testing.T) {
	if runtime.GOARCH == "amd64" {
		if sz := unsafe.Sizeof(notifyIconDataW{}); sz != 976 {
			t.Fatalf("NOTIFYICONDATAW size mismatch on amd64: got %d, want 976", sz)
		}
		if sz := unsafe.Sizeof(wndClassExW{}); sz != 80 {
			t.Fatalf("WNDCLASSEXW size mismatch on amd64: got %d, want 80", sz)
		}
		if sz := unsafe.Sizeof(winMsg{}); sz != 48 {
			t.Fatalf("MSG size mismatch on amd64: got %d, want 48", sz)
		}
	}

	tray := startSystemTray("OmniForge Tray Unit Test", trayCallbacks{
		StatusLine:     func() string { return "OmniForge · 测试中" },
		IsWindowHidden: func() bool { return false },
	})
	if tray == nil {
		t.Fatal("startSystemTray returned nil on Windows")
	}
	tray.SetTooltip("OmniForge · 运行中 (1): 50%")
	tray.Close()
	// Calling Close/SetTooltip after Close must be safe no-ops.
	tray.SetTooltip("ignored")
	tray.Close()
}
