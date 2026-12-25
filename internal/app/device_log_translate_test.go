package app

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"omniforge/internal/core/devicelog"
)

func TestDeviceLogRealtimeTranslationAndDictionarySync(t *testing.T) {
	dataRoot := filepath.Join(t.TempDir(), "设备 日志 翻译 测试")
	svc, err := NewService(dataRoot)
	if err != nil {
		t.Fatalf("NewService failed: %v", err)
	}
	defer svc.Shutdown(context.Background())

	// 1. Preview single line immediately via 3-layer engine
	prev := svc.PreviewLogTranslation(`12-16 10:12:04.112  4210  4210 I Choreographer: Skipped 48 frames!  The application may be doing too much work on its main thread.`)
	if !prev.OK || !strings.Contains(prev.Data, "48 帧") {
		t.Fatalf("PreviewLogTranslation mismatch: %+v", prev)
	}

	// 2. Load a saved raw log file and verify every entry arrives with live Chinese translation populated
	logFile := filepath.Join(t.TempDir(), "回放 日志.log")
	rawContent := strings.Join([]string{
		`12-16 10:00:01.001   412   412 E fs_mgr  : Failed to mount /vendor on /mnt/vendor: Invalid argument`,
		`12-16 10:00:02.002  1420  2180 I ActivityManager: Process com.example.demo (pid 3210) has died: cch`,
		`12-16 10:00:03.003  5555  5555 I CustomVendor: VENDOR_FOO_CODE=42`,
	}, "\n") + "\n"
	if err := os.WriteFile(logFile, []byte(rawContent), 0o644); err != nil {
		t.Fatal(err)
	}

	replay := svc.LoadDeviceLogFile(logFile)
	if !replay.OK || len(replay.Data.Entries) != 3 {
		t.Fatalf("LoadDeviceLogFile failed: %+v", replay)
	}
	if !strings.Contains(replay.Data.Entries[0].Translation, "分区挂载失败") {
		t.Fatalf("expected mount translation on replay entry 0, got %+v", replay.Data.Entries[0])
	}
	if !strings.Contains(replay.Data.Entries[1].Translation, "进程已终止") {
		t.Fatalf("expected process died translation on replay entry 1, got %+v", replay.Data.Entries[1])
	}
	if replay.Data.Entries[2].Translation != "" {
		t.Fatalf("expected unknown custom vendor line untranslated before custom dict rule, got %q", replay.Data.Entries[2].Translation)
	}

	// 3. Save custom dictionary rule and retranslate currently loaded device logs
	customDict := []devicelog.DictEntry{
		{Keyword: "VENDOR_FOO_CODE", Translation: "厂商自定义状态码触发", Category: "custom", Match: devicelog.MatchSubstring},
	}
	saved := svc.SaveLogDictionary(customDict)
	if !saved.OK || len(saved.Data) != 1 {
		t.Fatalf("SaveLogDictionary failed: %+v", saved)
	}
	retrans := svc.RetranslateCurrentDeviceLogs()
	if !retrans.OK || retrans.Data.TotalLines != 3 || retrans.Data.TranslatedLines != 3 {
		t.Fatalf("RetranslateCurrentDeviceLogs mismatch: %+v", retrans)
	}
	if !strings.Contains(retrans.Data.Entries[2].Translation, "厂商自定义状态码触发") {
		t.Fatalf("expected custom dict translation after retranslate, got %+v", retrans.Data.Entries[2])
	}

	// 4. Merge latest builtin dictionary while keeping the user's custom rule
	merged := svc.MergeBuiltinLogDictionary()
	if !merged.OK || merged.Data.AddedCount < 150 || len(merged.Data.Entries) < 151 {
		t.Fatalf("MergeBuiltinLogDictionary mismatch: %+v", merged)
	}
	if merged.Data.Entries[0].Keyword != "VENDOR_FOO_CODE" {
		t.Fatalf("expected user custom entry preserved first, got %+v", merged.Data.Entries[0])
	}
}
