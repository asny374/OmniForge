package devicelog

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

	"omniforge/internal/core/apperr"
)

// startMockADBServer spins up an in-process TCP server speaking the exact AOSP ADB smart-socket wire protocol.
func startMockADBServer(t *testing.T, logLines []string) (string, func()) {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			go handleMockADBConn(conn, logLines)
		}
	}()
	return ln.Addr().String(), func() { _ = ln.Close() }
}

func readMockCmd(conn net.Conn) (string, error) {
	var lenHex [4]byte
	if _, err := io.ReadFull(conn, lenHex[:]); err != nil {
		return "", err
	}
	n, err := strconv.ParseInt(string(lenHex[:]), 16, 32)
	if err != nil {
		return "", err
	}
	buf := make([]byte, n)
	if _, err := io.ReadFull(conn, buf); err != nil {
		return "", err
	}
	return string(buf), nil
}

func handleMockADBConn(conn net.Conn, logLines []string) {
	defer conn.Close()
	for {
		cmd, err := readMockCmd(conn)
		if err != nil {
			return
		}
		switch {
		case cmd == "host:devices-l":
			body := "TESTSERIAL123 device product:polaris model:MIX_2S device:polaris transport_id:1\n"
			_, _ = io.WriteString(conn, fmt.Sprintf("OKAY%04x%s", len(body), body))
			return
		case strings.HasPrefix(cmd, "host:transport:"):
			_, _ = io.WriteString(conn, "OKAY")
		case cmd == "shell:getprop":
			_, _ = io.WriteString(conn, "OKAY")
			resp := strings.Join([]string{
				"[ro.product.model]: [MIX 2S]",
				"[ro.product.brand]: [Xiaomi]",
				"[ro.product.manufacturer]: [Xiaomi]",
				"[ro.product.marketname]: [Xiaomi MIX 2S]",
				"[ro.product.device]: [polaris]",
				"[ro.product.board]: [sdm845]",
				"[ro.build.version.release]: [14]",
				"[ro.build.version.sdk]: [34]",
				"[ro.build.fingerprint]: [Xiaomi/polaris/polaris:14/UKQ1/1:user/release-keys]",
				"[ro.build.version.security_patch]: [2026-06-05]",
				"[ro.mi.os.version.incremental]: [OS2.0.101.0.UDGCNXM]",
				"[ro.boot.flash.locked]: [0]",
				"[ro.boot.verifiedbootstate]: [orange]",
				"[ro.boot.vbmeta.digest]: [abcdef0123456789]",
				"[ro.build.ab_update]: [true]",
				"[ro.boot.slot_suffix]: [_a]",
				"[ro.boot.dynamic_partitions]: [true]",
				"[ro.boot.super_partition]: [super]",
				"[ro.treble.enabled]: [true]",
				"[ro.vndk.version]: [34]",
				"[ro.crypto.state]: [encrypted]",
				"[ro.crypto.type]: [file]",
				"[ro.product.cpu.abi]: [arm64-v8a]",
				"[ro.product.cpu.abilist]: [arm64-v8a,armeabi-v7a,armeabi]",
				"[ro.board.platform]: [kalama]",
				"[ro.soc.manufacturer]: [QTI]",
				"[ro.soc.model]: [SM8550]",
			}, "\n") + "\n"
			_, _ = io.WriteString(conn, resp)
			return
		case strings.Contains(cmd, "===OMNI_SEC:UNAME_R==="):
			_, _ = io.WriteString(conn, "OKAY")
			probe := strings.Join([]string{
				"===OMNI_SEC:UNAME_R===",
				"6.1.75-android14-11",
				"===OMNI_SEC:UNAME_A===",
				"Linux localhost 6.1.75-android14-11 #1 SMP PREEMPT aarch64",
				"===OMNI_SEC:SELINUX===",
				"Enforcing",
				"===OMNI_SEC:ID===",
				"uid=2000(shell) gid=2000(shell)",
				"===OMNI_SEC:SU===",
				"",
				"===OMNI_SEC:UPTIME===",
				"90061.42 120000.00",
				"===OMNI_SEC:CPUINFO===",
				"processor\t: 0",
				"processor\t: 1",
				"processor\t: 2",
				"processor\t: 3",
				"Hardware\t: Qualcomm Technologies, Inc Kalama",
				"===OMNI_SEC:MEMINFO===",
				"MemTotal:       12288000 kB",
				"MemAvailable:    6144000 kB",
				"SwapTotal:       4096000 kB",
				"===OMNI_SEC:MOUNT===",
				"/dev/block/dm-0 on / type erofs (ro,seclabel,relatime)",
				"/dev/block/dm-1 on /vendor type erofs (ro,seclabel,relatime)",
				"/dev/block/sda22 on /data type f2fs (rw,seclabel,nosuid,nodev)",
				"===OMNI_SEC:DF===",
				"Filesystem      Size  Used Avail Use% Mounted on",
				"/dev/block/dm-0 2.1G  2.0G   80M  96% /",
				"/dev/block/dm-1 1.2G  1.1G   50M  95% /vendor",
				"/dev/block/sda22 220G  84G  136G  38% /data",
				"===OMNI_SEC:WMSIZE===",
				"Physical size: 1440x3200",
				"===OMNI_SEC:WMDENSITY===",
				"Physical density: 560",
				"===OMNI_SEC:BATTERY===",
				"  AC powered: false",
				"  USB powered: true",
				"  status: 2",
				"  health: 2",
				"  level: 82",
				"  voltage: 4180",
				"  temperature: 315",
				"===OMNI_SEC:IP===",
				"12: wlan0: <BROADCAST,MULTICAST,UP>",
				"    inet 192.168.31.88/24 brd 192.168.31.255 scope global wlan0",
				"===OMNI_SEC:PKGS_SYS===",
				"245",
				"===OMNI_SEC:PKGS_USR===",
				"68",
			}, "\n") + "\n"
			_, _ = io.WriteString(conn, probe)
			return
		case strings.HasPrefix(cmd, "shell:dmesg"):
			_, _ = io.WriteString(conn, "OKAY")
			_, _ = io.WriteString(conn, "dmesg: klogctl: Permission denied\n")
			return
		case strings.HasPrefix(cmd, "shell:logcat"):
			_, _ = io.WriteString(conn, "OKAY")
			for _, line := range logLines {
				_, _ = io.WriteString(conn, line+"\n")
			}
			return
		default:
			msg := "unknown command"
			_, _ = io.WriteString(conn, fmt.Sprintf("FAIL%04x%s", len(msg), msg))
			return
		}
	}
}

func TestPureGoADBProtocolMockAndStream(t *testing.T) {
	sampleLogs := []string{
		"12-15 19:00:01.001   412   412 I fs_mgr  : mount_all /vendor/etc/fstab.qcom",
		"12-15 19:00:01.100   412   412 E fs_mgr  : Failed to mount /system_ext: Invalid argument",
		"12-15 19:00:02.050   500   500 W auditd  : type=1400 audit(0.0:12): avc: denied { read } for scontext=u:r:init:s0",
		"12-15 19:00:03.200   610   610 I init    : Service 'zygote' (pid 701) exited with status 1",
		"12-15 19:00:05.300   610   610 I init    : Service 'zygote' (pid 802) exited with status 1",
		"12-15 19:00:06.400   901   922 E AndroidRuntime: FATAL EXCEPTION: main",
	}
	addr, closeSrv := startMockADBServer(t, sampleLogs)
	defer closeSrv()

	client := &Client{Backend: BackendTCP, ServerAddr: addr}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	// 1. ListDevices
	devs, err := client.ListDevices(ctx)
	if err != nil || len(devs) != 1 || devs[0].Serial != "TESTSERIAL123" || devs[0].Model != "MIX_2S" {
		t.Fatalf("ListDevices mismatch: err=%v devs=%+v", err, devs)
	}

	// 2. ReadDeviceInfo (comprehensive overview + honest dmesg root-permission report)
	info, err := client.ReadDeviceInfo(ctx, "TESTSERIAL123")
	if err != nil {
		t.Fatalf("ReadDeviceInfo failed: %v", err)
	}
	if info.Model != "MIX 2S" || info.AndroidVersion != "14" || !strings.Contains(info.BootloaderState, "已解锁") {
		t.Fatalf("unexpected device info: %+v", info)
	}
	if info.SELinuxMode != "Enforcing" || info.CurrentSlot != "_a" || info.CPUCores != 4 || info.BatteryLevel != "82%" || info.BatteryTemp != "31.5 °C" {
		t.Fatalf("extended device overview fields mismatch: %+v", info)
	}
	if len(info.Partitions) != 3 || info.Partitions[0].Filesystem != "erofs" || info.Partitions[2].Filesystem != "f2fs" {
		t.Fatalf("partition mount/df overview mismatch: %+v", info.Partitions)
	}
	if info.AllPropsCount < 20 || info.SystemAppCount != "245" || info.UserAppCount != "68" || !strings.Contains(info.IPAddresses, "192.168.31.88") {
		t.Fatalf("props/apps/ip overview mismatch: count=%d sys=%s usr=%s ip=%s", info.AllPropsCount, info.SystemAppCount, info.UserAppCount, info.IPAddresses)
	}
	if info.DmesgAvailable || !strings.Contains(info.DmesgStatus, "未读到") {
		t.Fatalf("expected honest dmesg unread status, got %+v", info)
	}

	// 3. StreamLogcat + Parse + AnalyzeLines
	// Mock server closes connection after sampleLogs while ctx is still active -> must report CodeLogStreamBroken.
	var parsed []ParsedLine
	err = client.StreamLogcat(ctx, "TESTSERIAL123", "", func(raw string) {
		parsed = append(parsed, ParseLogcatLine(uint64(len(parsed)+1), raw))
	})
	if err == nil || apperr.AsError(err).Code != apperr.CodeLogStreamBroken {
		t.Fatalf("expected CodeLogStreamBroken on unexpected EOF, got %v", err)
	}
	if len(parsed) != len(sampleLogs) {
		t.Fatalf("expected %d streamed lines, got %d", len(sampleLogs), len(parsed))
	}

	ana := AnalyzeLines(parsed)
	if ana.BootCompleted {
		t.Fatalf("expected BootCompleted=false for bootloop sample")
	}
	if ana.CrashCount < 4 || len(ana.BootFailureSegments) == 0 {
		t.Fatalf("expected crash markers and boot failure segments, got %+v", ana)
	}
	if ana.Crashes[0].Kind != "BOOTLOOP" {
		t.Fatalf("expected BOOTLOOP pinned first for repeated zygote exits, got %+v", ana.Crashes[0])
	}
}

func TestDictionarySaveLoadRegexAndTranslatedExport(t *testing.T) {
	root := t.TempDir()
	dictPath := filepath.Join(root, "配置 目录", "log-dictionary.json")

	// Start with builtin + custom regex entry
	entries := append(BuiltinDictionary(), DictEntry{
		Keyword:     `errno=\d+`,
		Translation: "系统调用返回错误码",
		Category:    "custom",
		Match:       MatchRegex,
	})
	saved, err := SaveDictionary(dictPath, entries)
	if err != nil || len(saved) != len(entries) {
		t.Fatalf("SaveDictionary failed: err=%v", err)
	}
	loaded, err := LoadDictionary(dictPath)
	if err != nil || len(loaded) != len(saved) {
		t.Fatalf("LoadDictionary failed: err=%v", err)
	}

	rawLines := []string{
		"12-15 19:00:01.001 100 100 E AndroidRuntime: FATAL EXCEPTION: main",
		"12-15 19:00:01.100 100 100 W auditd: avc: denied { open } errno=13",
		"12-15 19:00:01.200 100 100 I Hello: normal line without keywords",
	}
	outPath := filepath.Join(root, "导出 日志", "sample-translated.log")
	matched, err := ExportTranslatedLines(rawLines, loaded, outPath)
	if err != nil {
		t.Fatalf("ExportTranslatedLines failed: %v", err)
	}
	if matched != 2 {
		t.Fatalf("expected 2 matched lines, got %d", matched)
	}
	body, err := os.ReadFile(outPath)
	if err != nil {
		t.Fatal(err)
	}
	txt := string(body)
	if !strings.Contains(txt, "FATAL EXCEPTION: main  // 译:") || !strings.Contains(txt, "系统调用返回错误码") {
		t.Fatalf("translated log missing expected Chinese annotations:\n%s", txt)
	}
	if !strings.Contains(txt, "normal line without keywords\n") {
		t.Fatalf("unmatched line should remain unmodified:\n%s", txt)
	}
}

func TestThreeLayerTranslatorRealWorldCoverage(t *testing.T) {
	tr, err := NewTranslator(BuiltinDictionary())
	if err != nil {
		t.Fatalf("NewTranslator failed: %v", err)
	}
	if len(BuiltinDictionary()) < 150 {
		t.Fatalf("expected expanded builtin dictionary (>=150 entries), got %d", len(BuiltinDictionary()))
	}

	samples := []string{
		`--------- beginning of main`,
		`12-16 10:00:01.001   412   412 E fs_mgr  : Failed to mount /vendor on /mnt/vendor: Invalid argument`,
		`12-16 10:00:01.100   500   500 W auditd  : type=1400 audit(0.0:12): avc: denied { read } for scontext=u:r:system_server:s0 tcontext=u:object_r:unlabeled:s0 tclass=file`,
		`12-16 10:00:01.200   610   610 I init    : Starting service 'zygote'`,
		`12-16 10:00:01.300   610   610 I init    : Service 'zygote' (pid 701) exited with status 1`,
		`12-16 10:00:01.400   610   610 I init    : Wait for property 'sys.boot_completed' took 12.40s`,
		`12-16 10:00:01.500   901   922 E AndroidRuntime: FATAL EXCEPTION: main`,
		`12-16 10:00:01.501   901   922 E AndroidRuntime: java.lang.NullPointerException: Attempt to invoke virtual method on a null object reference`,
		`12-16 10:00:01.502   901   922 E AndroidRuntime:     at com.example.app.MainActivity.onCreate(MainActivity.java:42)`,
		`12-16 10:00:01.600   950   955 F libc    : Fatal signal 11 (SIGSEGV), code 1 (SEGV_MAPERR) in tid 955 (RenderThread)`,
		`12-16 10:00:01.605   950   955 F DEBUG   : Abort message: 'Check failed: Permission denied'`,
		`12-16 10:00:01.700  1420  2180 I ActivityTaskManager: START u0 {act=android.intent.action.MAIN cmp=com.android.settings/.Settings} from uid 1000`,
		`12-16 10:00:01.750  1420  2180 I ActivityManager: Start proc 3456:com.android.settings/1000 for pre-top-activity {com.android.settings/.Settings}`,
		`12-16 10:00:01.820  1420  1480 I ActivityTaskManager: Displayed com.android.settings/.Settings: +245ms`,
		`12-16 10:00:01.900  1420  2180 I ActivityManager: Process com.example.bg (pid 4120) has died: cch CEM`,
		`12-16 10:00:01.950  1420  2180 I ActivityManager: Killing 4121:com.example.old/u0a201 (adj 905): empty for 1800s`,
		`12-16 10:00:02.000  1420  2180 I ActivityManager: Force stopping com.example.test appid=10200 user=0: from pid 1420`,
		`12-16 10:00:02.100  4210  4210 I Choreographer: Skipped 48 frames!  The application may be doing too much work on its main thread.`,
		`12-16 10:00:02.200  3100  3100 E linker  : dlopen failed: library "libvendor_cam.so" not found`,
		`12-16 10:00:02.300  3100  3100 I art     : Background concurrent copying GC freed 12MB AllocSpace bytes, 42% free, 28MB/48MB, paused 1.2ms`,
		`12-16 10:00:02.400  1420  1420 I PowerManagerService: Going to sleep due to power_button (uid 1000)...`,
		`12-16 10:00:02.500  1420  1420 I PowerManagerService: Waking up from Asleep (uid=1000, reason=WAKE_REASON_POWER_BUTTON)`,
		`12-16 10:00:02.600   390   390 I lmkd    : Kill 'com.example.heavy' (5555), uid 10188, oom_adj 900 to free 184320kB`,
		`12-16 10:00:02.700  1420  1550 W Looper  : Slow dispatch took 312ms main h=android.app.ActivityThread$H`,
		`12-16 10:00:02.800  2222  2222 W HiddenApi: Accessing hidden method Landroid/os/SystemProperties;->get(Ljava/lang/String;)Ljava/lang/String;`,
		`12-16 10:00:02.900  1420  1600 I WifiService: Wifi network disconnected from AP`,
		`12-16 10:00:03.000   710   720 I AudioFlinger: AudioFlinger thread state updated`,
		`12-16 10:00:03.100   730   740 W CameraService: Failed to open camera device 0: Device or resource busy`,
		`12-16 10:00:03.200   650   650 I SurfaceFlinger: setTransactionState count=4`,
		`12-16 10:00:03.300  2500  2510 I PowerKeeper: Thermal throttling mode changed`,
	}

	translated := 0
	for i, line := range samples {
		zh := tr.TranslateLine(line)
		if zh == "" {
			t.Errorf("sample #%d was NOT translated: %s", i+1, line)
		} else {
			translated++
		}
	}
	if translated < len(samples) {
		t.Fatalf("expected 100%% translation on 30 realistic logcat lines, got %d/%d", translated, len(samples))
	}

	// Verify specific structured extractions & zero substring contradiction bugs
	if got := tr.TranslateLine(samples[1]); !strings.Contains(got, "分区挂载失败") || !strings.Contains(got, "无效参数") {
		t.Fatalf("mount translation mismatch: %s", got)
	}
	if got := tr.TranslateLine(samples[2]); !strings.Contains(got, "SELinux 拦截") || !strings.Contains(got, "system_server") || !strings.Contains(got, "unlabeled") {
		t.Fatalf("selinux translation mismatch: %s", got)
	}
	if got := tr.TranslateLine(samples[17]); !strings.Contains(got, "48 帧") {
		t.Fatalf("choreographer translation mismatch: %s", got)
	}
	if got := tr.TranslateLine(samples[18]); !strings.Contains(got, "libvendor_cam.so") {
		t.Fatalf("dlopen translation mismatch: %s", got)
	}
	if got := tr.TranslateLine(samples[25]); !strings.Contains(got, "已断开") || strings.Contains(got, "已建立连接") {
		t.Fatalf("word-boundary check failed for disconnected: %s", got)
	}

	// Verify MergeBuiltinDictionary preserves user custom entry & appends missing builtins
	customOnly := []DictEntry{
		{Keyword: "MY_CUSTOM_TAG", Translation: "自定义厂商事件", Category: "custom", Match: MatchSubstring},
	}
	merged, added := MergeBuiltinDictionary(customOnly)
	if added < 150 || merged[0].Keyword != "MY_CUSTOM_TAG" || len(merged) != added+1 {
		t.Fatalf("MergeBuiltinDictionary mismatch: added=%d len=%d first=%+v", added, len(merged), merged[0])
	}
}

func TestLegacyDictionaryUpgradePreservesCustomTranslations(t *testing.T) {
	root := t.TempDir()
	dictPath := filepath.Join(root, "legacy-dict.json")

	// Build a legacy 32-entry dictionary where the user customized two Chinese translations in place.
	legacy := make([]DictEntry, 0, len(legacyBuiltinTranslations))
	for kw, origTrans := range legacyBuiltinTranslations {
		trans := origTrans
		if kw == "binder" {
			trans = "我自定义的Binder通信中文译文"
		} else if kw == "zygote" {
			trans = "我自定义的Zygote孵化器说明"
		}
		legacy = append(legacy, DictEntry{
			Keyword:     kw,
			Translation: trans,
			Category:    "system",
			Match:       MatchSubstring,
		})
	}
	if _, err := SaveDictionary(dictPath, legacy); err != nil {
		t.Fatalf("SaveDictionary legacy failed: %v", err)
	}

	loaded, err := LoadDictionary(dictPath)
	if err != nil {
		t.Fatalf("LoadDictionary failed: %v", err)
	}
	if len(loaded) < 150 {
		t.Fatalf("expected legacy dictionary upgraded to expanded builtins (>=150), got %d", len(loaded))
	}
	byKw := make(map[string]string, len(loaded))
	for _, e := range loaded {
		byKw[strings.ToLower(e.Keyword)] = e.Translation
	}
	if byKw["binder"] != "我自定义的Binder通信中文译文" {
		t.Fatalf("custom binder translation was lost on upgrade: got %q", byKw["binder"])
	}
	if byKw["zygote"] != "我自定义的Zygote孵化器说明" {
		t.Fatalf("custom zygote translation was lost on upgrade: got %q", byKw["zygote"])
	}

	// Verify translator actually prioritizes the user's edited translation for Binder!
	tr, err := NewTranslator(loaded)
	if err != nil {
		t.Fatal(err)
	}
	zh := tr.TranslateLine("12-16 12:00:00.100 100 100 I Binder: custom ipc event")
	if !strings.Contains(zh, "我自定义的Binder通信中文译文") {
		t.Fatalf("expected translator to prioritize user's custom translation, got %q", zh)
	}
}
