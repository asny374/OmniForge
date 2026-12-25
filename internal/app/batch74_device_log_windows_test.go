//go:build windows

package app

import (
	"context"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"omniforge/internal/core/devicelog"
)

func TestBatch74DeviceLogReplayAnalysisDictionaryAndFactoryReset(t *testing.T) {
	root := t.TempDir()
	dataRoot := filepath.Join(root, "程序 数据")

	svc, err := NewService(dataRoot)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { svc.Shutdown(context.Background()) })

	// 1. Dictionary load/save/reset
	dictRes := svc.GetLogDictionary()
	if !dictRes.OK || len(dictRes.Data) < 20 {
		t.Fatalf("expected builtin dictionary >= 20 entries, got %+v", dictRes)
	}
	customDict := append([]devicelog.DictEntry{
		{Keyword: "CUSTOM_OMNI_ERR", Translation: "自定义测试错误说明", Category: "custom", Match: devicelog.MatchSubstring},
	}, dictRes.Data...)
	saveRes := svc.SaveLogDictionary(customDict)
	if !saveRes.OK || len(saveRes.Data) != len(customDict) {
		t.Fatalf("SaveLogDictionary failed: %+v", saveRes)
	}

	// 2. Load a saved raw logcat file for offline replay & boot/crash analysis under Chinese+space path
	sampleLog := filepath.Join(root, "设备 日志 样本", "boot_capture.log")
	if err := os.MkdirAll(filepath.Dir(sampleLog), 0o755); err != nil {
		t.Fatal(err)
	}
	logContent := strings.Join([]string{
		"12-15 19:10:00.010   300   300 I fs_mgr  : mount_all /vendor/etc/fstab.default",
		"12-15 19:10:00.250   300   300 E avb_slot_verify: ERROR_VERIFICATION on system_a",
		"12-15 19:10:01.000   512   512 E AndroidRuntime: FATAL EXCEPTION: main CUSTOM_OMNI_ERR",
		"12-15 19:10:02.000   600   600 I SystemServer: sys.boot_completed=1",
	}, "\n") + "\n"
	if err := os.WriteFile(sampleLog, []byte(logContent), 0o644); err != nil {
		t.Fatal(err)
	}

	replay := svc.LoadDeviceLogFile(sampleLog)
	if !replay.OK {
		t.Fatalf("LoadDeviceLogFile failed: %+v", replay.Error)
	}
	if len(replay.Data.Entries) != 4 || replay.Data.Analysis.CrashCount < 2 || !replay.Data.Analysis.BootCompleted {
		t.Fatalf("unexpected replay/analysis result: %+v", replay.Data.Analysis)
	}
	if len(replay.Data.Analysis.BootFailureSegments) == 0 {
		t.Fatalf("expected boot failure segment bracketed for AVB verification error")
	}

	// 3. Export translated log (keeping original sampleLog untouched)
	translatedPath := filepath.Join(root, "导出 翻译 日志", "boot-translated.log")
	exp := svc.ExportDeviceLogs(translatedPath, true)
	if !exp.OK || !exp.Data.Translated || exp.Data.MatchedLines < 3 {
		t.Fatalf("ExportDeviceLogs(translated) failed: %+v", exp)
	}
	rawTranslated, err := os.ReadFile(translatedPath)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(rawTranslated), "自定义测试错误说明") || !strings.Contains(string(rawTranslated), "AVB 签名/哈希校验失败") {
		t.Fatalf("translated output missing expected annotations:\n%s", string(rawTranslated))
	}

	// 4. Verify device-logs/ cleaned by FactoryReset
	devDir := filepath.Join(dataRoot, deviceLogsDir)
	_ = os.MkdirAll(devDir, 0o755)
	_ = os.WriteFile(filepath.Join(devDir, "captured.log"), []byte("line\n"), 0o644)
	reset := svc.FactoryReset(factoryResetConfirmation)
	if !reset.OK {
		t.Fatalf("FactoryReset failed: %+v", reset.Error)
	}
	if _, err := os.Stat(devDir); !os.IsNotExist(err) {
		t.Fatalf("expected device-logs/ removed after FactoryReset")
	}
}

func startSlowMockADBLogcatServer(t *testing.T) string {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ln.Close() })

	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			go func(c net.Conn) {
				defer c.Close()
				for {
					var lenHex [4]byte
					if _, err := io.ReadFull(c, lenHex[:]); err != nil {
						return
					}
					n, err := strconv.ParseInt(string(lenHex[:]), 16, 32)
					if err != nil || n <= 0 || n > 4096 {
						return
					}
					cmdBuf := make([]byte, n)
					if _, err := io.ReadFull(c, cmdBuf); err != nil {
						return
					}
					cmd := string(cmdBuf)
					_, _ = c.Write([]byte("OKAY"))
					if strings.HasPrefix(cmd, "shell:logcat") {
						for i := 0; i < 200; i++ {
							line := fmt.Sprintf("12-15 20:30:%02d.%03d   100   100 I TestTag : burst-line-%d\n", i%60, i%1000, i)
							if _, err := c.Write([]byte(line)); err != nil {
								return
							}
							time.Sleep(10 * time.Millisecond)
						}
						return
					}
				}
			}(conn)
		}
	}()
	return ln.Addr().String()
}

func TestBatch77DeviceLogRapidRestartSessionIsolation(t *testing.T) {
	addr := startSlowMockADBLogcatServer(t)
	root := t.TempDir()
	svc, err := NewService(filepath.Join(root, "设备日志 并发数据"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { svc.Shutdown(context.Background()) })

	// Rapidly start/restart capture across different serials to verify old goroutine defer never clobbers new session.
	for i := 1; i <= 4; i++ {
		serial := fmt.Sprintf("MOCK-DEV-%d", i)
		res := svc.StartDeviceLogCapture("smart_socket", "", addr, serial, "")
		if !res.OK || !res.Data.Capturing || res.Data.Serial != serial {
			t.Fatalf("iteration %d StartDeviceLogCapture failed: %+v", i, res)
		}
		time.Sleep(25 * time.Millisecond)
	}

	// Give any previous goroutine time to unwind, then verify latest session is still actively capturing!
	time.Sleep(80 * time.Millisecond)
	st := svc.GetDeviceLogStatus()
	if !st.OK || !st.Data.Capturing || st.Data.Serial != "MOCK-DEV-4" {
		t.Fatalf("latest capture session was clobbered by prior goroutine: %+v", st.Data)
	}

	stopped := svc.StopDeviceLogCapture()
	if !stopped.OK || stopped.Data.Capturing {
		t.Fatalf("StopDeviceLogCapture failed to stop session cleanly: %+v", stopped)
	}
}

func TestBatch79FactoryResetWhileDeviceLogCapturing(t *testing.T) {
	addr := startSlowMockADBLogcatServer(t)
	root := t.TempDir()
	dataRoot := filepath.Join(root, "出厂清理 活流数据")
	svc, err := NewService(dataRoot)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { svc.Shutdown(context.Background()) })

	started := svc.StartDeviceLogCapture("smart_socket", "", addr, "MOCK-LIVE-RESET", "")
	if !started.OK || !started.Data.Capturing {
		t.Fatalf("StartDeviceLogCapture failed: %+v", started)
	}
	time.Sleep(60 * time.Millisecond)

	// Calling FactoryReset while live capture holds an open Windows log file handle MUST cleanly stop capture and succeed!
	reset := svc.FactoryReset(factoryResetConfirmation)
	if !reset.OK {
		t.Fatalf("FactoryReset while capturing failed: %+v", reset.Error)
	}
	st := svc.GetDeviceLogStatus()
	if st.Data.Capturing {
		t.Fatalf("expected live capture stopped by FactoryReset, got %+v", st.Data)
	}
	if _, err := os.Stat(filepath.Join(dataRoot, deviceLogsDir)); !os.IsNotExist(err) {
		t.Fatalf("expected device-logs/ cleanly removed by FactoryReset, stat err=%v", err)
	}
}
