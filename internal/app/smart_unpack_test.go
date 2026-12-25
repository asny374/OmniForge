package app

import (
	"archive/tar"
	"archive/zip"
	"bytes"
	"compress/gzip"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/diskfs/go-diskfs/backend/file"
	"github.com/diskfs/go-diskfs/filesystem/ext4"

	"omniforge/internal/core/applog"
	"omniforge/internal/core/bootimg"
	"omniforge/internal/core/fastboot"
	"omniforge/internal/core/taskqueue"
)

func waitForTaskSnapshot(t *testing.T, svc *Service, resp Response[string]) taskqueue.TaskSnapshot {
	t.Helper()
	if !resp.OK || resp.Data == "" {
		t.Fatalf("expected task submission success, got %+v", resp)
	}
	taskID := resp.Data
	deadline := time.Now().Add(15 * time.Second)
	for time.Now().Before(deadline) {
		snap, ok := svc.queue.Get(taskID)
		if ok && (snap.Status == taskqueue.StatusSucceeded || snap.Status == taskqueue.StatusFailed || snap.Status == taskqueue.StatusCancelled) {
			return snap
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for task %s", taskID)
	return taskqueue.TaskSnapshot{}
}

func makeSyntheticBootV4(t *testing.T) []byte {
	t.Helper()
	rdBytes, err := bootimg.EncodeRamdiskEntries([]bootimg.CPIOEntry{
		{Name: "init", Mode: 0o100755, Data: []byte("#!/bin/sh\necho boot\n")},
		{Name: "default.prop", Mode: 0o100644, Data: []byte("ro.debuggable=1\n")},
	}, "gzip")
	if err != nil {
		t.Fatalf("encode boot ramdisk: %v", err)
	}
	pb := &bootimg.ParsedBoot{
		Info: bootimg.BootInfo{
			HeaderVersion: 4,
			PageSize:      4096,
			Cmdline:       "buildvariant=userdebug",
		},
		Kernel:  bytes.Repeat([]byte("KERNEL"), 128),
		Ramdisk: rdBytes,
	}
	raw, err := pb.Build(0)
	if err != nil {
		t.Fatalf("build boot v4: %v", err)
	}
	return raw
}

func makeSyntheticVendorBootV4(t *testing.T) []byte {
	t.Helper()
	rdBytes, err := bootimg.EncodeRamdiskEntries([]bootimg.CPIOEntry{
		{Name: "first_stage_ramdisk", Mode: 0o040755},
		{Name: "first_stage_ramdisk/fstab.qcom", Mode: 0o100644, Data: []byte("/dev/block/by-name/system / erofs ro wait\n")},
	}, "gzip")
	if err != nil {
		t.Fatalf("encode vendor_boot ramdisk: %v", err)
	}
	pv := &bootimg.ParsedVendorBoot{
		Info: bootimg.VendorBootInfo{
			HeaderVersion: 4,
			PageSize:      4096,
			Name:          "smartboard",
			Cmdline:       "console=ttyMSM0,115200n8",
		},
		Fragments: [][]byte{rdBytes},
		VendorRamdiskTable: []bootimg.VendorRamdiskEntryInfo{
			{
				Index: 0,
				Name:  "platform",
				Type:  bootimg.VendorRamdiskTypePlatform,
			},
		},
		DTB:        []byte{0xd0, 0x0d, 0xfe, 0xed, 0x00, 0x00, 0x00, 0x10},
		Bootconfig: []byte("androidboot.hardware=qcom\n"),
	}
	raw, err := pv.Build(0)
	if err != nil {
		t.Fatalf("build vendor_boot v4: %v", err)
	}
	return raw
}

func makeSyntheticVBMeta() []byte {
	buf := make([]byte, 4096)
	copy(buf[:4], []byte("AVB0"))
	return buf
}

func makeSyntheticFirmwareBlob() []byte {
	return bytes.Repeat([]byte{0x7F, 'E', 'L', 'F', 0x02, 0x01, 0x01, 0x00}, 512)
}

func TestLogFrontendDiagnosticsAndLevelQuick(t *testing.T) {
	svc, err := NewService(filepath.Join(t.TempDir(), "diag data"))
	if err != nil {
		t.Fatalf("NewService failed: %v", err)
	}
	defer svc.Shutdown(context.Background())

	// Empty message should be rejected cleanly
	badResp := svc.LogFrontendDiagnostic("INFO", "ui", "App.vue:10", "   ", "", 0)
	if badResp.OK {
		t.Fatalf("expected empty frontend diagnostic message to fail")
	}

	// Quick switch to DEBUG so debug frontend logs are captured
	lvlResp := svc.SetLogLevelQuick("debug")
	if !lvlResp.OK || lvlResp.Data != string(applog.LevelDebug) {
		t.Fatalf("SetLogLevelQuick failed: %+v", lvlResp)
	}
	if svc.logger.MinLevel() != applog.LevelDebug {
		t.Fatalf("expected logger minLevel DEBUG, got %s", svc.logger.MinLevel())
	}
	if svc.settingsMgr.Get().Logging.Level != string(applog.LevelDebug) {
		t.Fatalf("expected persisted settings level DEBUG, got %s", svc.settingsMgr.Get().Logging.Level)
	}

	// Log frontend diagnostic with empty tag (should default to "frontend")
	okDiag := svc.LogFrontendDiagnostic("DEBUG", "", "Workbench.vue:88", "用户点击了一键智能解包", "selected=4", 42)
	if !okDiag.OK || !okDiag.Data {
		t.Fatalf("LogFrontendDiagnostic failed: %+v", okDiag)
	}

	// Log frontend RPC (both normal and failed)
	if r := svc.LogFrontendRPC("SmartUnpackImages", "count=4", 1250, true, ""); !r.OK {
		t.Fatalf("LogFrontendRPC slow failed: %+v", r)
	}
	if r := svc.LogFrontendRPC("UnpackFastbootSelection", "preview=bad", 15, false, "OF-1002"); !r.OK {
		t.Fatalf("LogFrontendRPC err failed: %+v", r)
	}

	entriesResp := svc.QueryAppLogs(applog.Filter{MinLevel: applog.LevelDebug, Limit: 500})
	if !entriesResp.OK {
		t.Fatalf("QueryAppLogs failed: %+v", entriesResp)
	}
	var sawDiag, sawSlowRPC, sawFailRPC bool
	for _, e := range entriesResp.Data {
		if e.Tag == "frontend" && e.Caller == "Workbench.vue:88" && e.DurationMs == 42 && strings.Contains(e.Message, "一键智能解包") {
			sawDiag = true
		}
		if e.Tag == "rpc" && e.Level == applog.LevelWarn && strings.Contains(e.Message, "SmartUnpackImages") && e.DurationMs == 1250 {
			sawSlowRPC = true
		}
		if e.Tag == "rpc" && e.Level == applog.LevelError && e.ErrorCode == "OF-1002" && strings.Contains(e.Message, "UnpackFastbootSelection") {
			sawFailRPC = true
		}
	}
	if !sawDiag || !sawSlowRPC || !sawFailRPC {
		t.Fatalf("missing expected log entries: diag=%v slowRPC=%v failRPC=%v", sawDiag, sawSlowRPC, sawFailRPC)
	}
}

func TestDiagnosticBundleZip(t *testing.T) {
	svc, err := NewService(filepath.Join(t.TempDir(), "诊断 数据"))
	if err != nil {
		t.Fatalf("NewService failed: %v", err)
	}
	defer svc.Shutdown(context.Background())

	svc.LogFrontendDiagnostic("INFO", "ui", "DiagView.vue:42", "准备导出诊断包", "phase=test", 18)
	svc.LogFrontendRPC("BuildDiagnosticBundleZip", "test=1", 9, true, "")

	zipPath := filepath.Join(t.TempDir(), "导出 诊断", "omniforge-diag-test.zip")
	count, err := svc.BuildDiagnosticBundleZip(zipPath, applog.Filter{MinLevel: applog.LevelDebug})
	if err != nil {
		t.Fatalf("BuildDiagnosticBundleZip failed: %v", err)
	}
	if count == 0 {
		t.Fatalf("expected non-zero bundled ring entries")
	}

	zr, err := zip.OpenReader(zipPath)
	if err != nil {
		t.Fatalf("open diagnostic zip failed: %v", err)
	}
	defer zr.Close()

	var hasRing, hasTasks, hasEnv, hasLogFile bool
	for _, f := range zr.File {
		switch {
		case f.Name == "ring-entries.json":
			hasRing = true
			rc, err := f.Open()
			if err != nil {
				t.Fatal(err)
			}
			var parsed []applog.Entry
			if err := json.NewDecoder(rc).Decode(&parsed); err != nil {
				_ = rc.Close()
				t.Fatalf("decode ring-entries.json: %v", err)
			}
			_ = rc.Close()
			if len(parsed) != count {
				t.Fatalf("ring-entries count mismatch: zip=%d returned=%d", len(parsed), count)
			}
		case f.Name == "tasks-snapshot.json":
			hasTasks = true
		case f.Name == "runtime-env.json":
			hasEnv = true
			rc, err := f.Open()
			if err != nil {
				t.Fatal(err)
			}
			var env map[string]any
			if err := json.NewDecoder(rc).Decode(&env); err != nil {
				_ = rc.Close()
				t.Fatalf("decode runtime-env.json: %v", err)
			}
			_ = rc.Close()
			if env["appVersion"] != AppVersion {
				t.Fatalf("unexpected appVersion in runtime-env.json: %+v", env["appVersion"])
			}
			if _, ok := env["memStats"]; !ok {
				t.Fatalf("missing memStats in runtime-env.json")
			}
		case strings.HasPrefix(f.Name, "logs/") && strings.HasSuffix(f.Name, ".log"):
			hasLogFile = true
		}
	}
	if !hasRing || !hasTasks || !hasEnv || !hasLogFile {
		t.Fatalf("diagnostic zip missing required files: ring=%v tasks=%v env=%v log=%v", hasRing, hasTasks, hasEnv, hasLogFile)
	}
}

func TestSmartUnpackImagesMixedRoles(t *testing.T) {
	svc, err := NewService(filepath.Join(t.TempDir(), "smart data"))
	if err != nil {
		t.Fatalf("NewService failed: %v", err)
	}
	defer svc.Shutdown(context.Background())

	srcDir := filepath.Join(t.TempDir(), "混合 镜像")
	if err := os.MkdirAll(srcDir, 0o755); err != nil {
		t.Fatal(err)
	}
	outDir := filepath.Join(t.TempDir(), "智能 输出")

	bootPath := filepath.Join(srcDir, "boot.img")
	vendorBootPath := filepath.Join(srcDir, "vendor_boot.img")
	vbmetaPath := filepath.Join(srcDir, "vbmeta.img")
	modemPath := filepath.Join(srcDir, "modem.img")

	if err := os.WriteFile(bootPath, makeSyntheticBootV4(t), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(vendorBootPath, makeSyntheticVendorBootV4(t), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(vbmetaPath, makeSyntheticVBMeta(), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(modemPath, makeSyntheticFirmwareBlob(), 0o644); err != nil {
		t.Fatal(err)
	}

	snap := waitForTaskSnapshot(t, svc, svc.SmartUnpackImages([]string{bootPath, vendorBootPath, vbmetaPath, modemPath, bootPath}, true, outDir))
	if snap.Status != taskqueue.StatusSucceeded {
		t.Fatalf("SmartUnpackImages failed: %+v", snap)
	}
	res, ok := snap.ResultData.(SmartUnpackResult)
	if !ok {
		t.Fatalf("expected SmartUnpackResult, got %T", snap.ResultData)
	}
	if res.Total != 4 || res.FailedCount != 0 || res.UnpackedCount != 2 || res.ExtractedCount != 2 {
		t.Fatalf("unexpected smart unpack counts: %+v", res)
	}

	byName := make(map[string]SmartUnpackItem, len(res.Items))
	for _, it := range res.Items {
		byName[it.SourceName] = it
	}
	if it := byName["boot.img"]; it.Role != "boot" || it.Status != "unpacked" || it.WorkDir == "" {
		t.Fatalf("unexpected boot.img routing: %+v", it)
	} else if _, err := os.Stat(filepath.Join(it.WorkDir, bootimg.BootMetaFileName)); err != nil {
		t.Fatalf("boot-meta.json missing in unpacked dir: %v", err)
	}
	if it := byName["vendor_boot.img"]; it.Role != "vendor_boot" || it.Status != "unpacked" || it.WorkDir == "" {
		t.Fatalf("unexpected vendor_boot.img routing: %+v", it)
	} else if _, err := os.Stat(filepath.Join(it.WorkDir, bootimg.VendorBootMetaFileName)); err != nil {
		t.Fatalf("vendor-boot-meta.json missing in unpacked dir: %v", err)
	}
	if it := byName["vbmeta.img"]; it.Role != "vbmeta" || it.Status != "extracted_only" {
		t.Fatalf("unexpected vbmeta.img routing: %+v", it)
	}
	if it := byName["modem.img"]; it.Role != "firmware" || it.Status != "extracted_only" {
		t.Fatalf("unexpected modem.img routing: %+v", it)
	}
}

func writeSyntheticFastbootTgz(t *testing.T, destPath string, images map[string][]byte) {
	t.Helper()
	f, err := os.Create(destPath)
	if err != nil {
		t.Fatal(err)
	}
	gz := gzip.NewWriter(f)
	tw := tar.NewWriter(gz)

	addFile := func(name string, data []byte) {
		hdr := &tar.Header{
			Name:     name,
			Mode:     0o644,
			Size:     int64(len(data)),
			Typeflag: tar.TypeReg,
		}
		if err := tw.WriteHeader(hdr); err != nil {
			t.Fatal(err)
		}
		if _, err := tw.Write(data); err != nil {
			t.Fatal(err)
		}
	}

	addFile("sample_rom/flash_all.bat", []byte("fastboot flash boot images/boot.img\n"))
	for name, data := range images {
		addFile("sample_rom/images/"+name, data)
	}
	if err := tw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := gz.Close(); err != nil {
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
}

func TestSmartUnpackFastbootSelection(t *testing.T) {
	svc, err := NewService(filepath.Join(t.TempDir(), "fb smart data"))
	if err != nil {
		t.Fatalf("NewService failed: %v", err)
	}
	defer svc.Shutdown(context.Background())

	tgzPath := filepath.Join(t.TempDir(), "xiaomi_smart_test.tgz")
	writeSyntheticFastbootTgz(t, tgzPath, map[string][]byte{
		"boot.img":        makeSyntheticBootV4(t),
		"vendor_boot.img": makeSyntheticVendorBootV4(t),
		"vbmeta.img":      makeSyntheticVBMeta(),
		"modem.img":       makeSyntheticFirmwareBlob(),
	})

	previewSnap := waitForTaskSnapshot(t, svc, svc.PreviewFastboot(tgzPath))
	if previewSnap.Status != taskqueue.StatusSucceeded {
		t.Fatalf("PreviewFastboot failed: %+v", previewSnap)
	}
	preview, ok := previewSnap.ResultData.(fastboot.Preview)
	if !ok || len(preview.Images) != 4 {
		t.Fatalf("unexpected preview result: %+v", previewSnap)
	}

	// Pass all 4 members explicitly to verify mixed smart routing end-to-end
	members := make([]string, 0, len(preview.Images))
	for _, img := range preview.Images {
		members = append(members, img.Member)
	}
	outDir := filepath.Join(t.TempDir(), "线刷 智能解包")
	unpackSnap := waitForTaskSnapshot(t, svc, svc.UnpackFastbootSelection(previewSnap.ID, members, true, outDir))
	if unpackSnap.Status != taskqueue.StatusSucceeded {
		t.Fatalf("UnpackFastbootSelection failed: %+v", unpackSnap)
	}
	res, ok := unpackSnap.ResultData.(SmartUnpackResult)
	if !ok {
		t.Fatalf("expected SmartUnpackResult, got %T", unpackSnap.ResultData)
	}
	if res.Origin != "fastboot_archive" || res.Total != 4 || res.UnpackedCount != 2 || res.ExtractedCount != 2 || res.FailedCount != 0 {
		t.Fatalf("unexpected fastboot smart unpack result: %+v", res)
	}
}

func TestSdatZipBatch(t *testing.T) {
	svc, err := NewService(filepath.Join(t.TempDir(), "sdat batch data"))
	if err != nil {
		t.Fatalf("NewService failed: %v", err)
	}
	defer svc.Shutdown(context.Background())

	zipPath := filepath.Join(t.TempDir(), "ota_sdat_batch.zip")
	bootRaw := makeSyntheticBootV4(t)
	vbmetaRaw := makeSyntheticVBMeta()

	// Write a 2-partition sdat OTA ZIP using exact block counts
	f, err := os.Create(zipPath)
	if err != nil {
		t.Fatal(err)
	}
	zw := zip.NewWriter(f)
	writePart := func(part string, raw []byte) {
		const blkSize = 4096
		blocks := (len(raw) + blkSize - 1) / blkSize
		padded := make([]byte, blocks*blkSize)
		copy(padded, raw)
		tl := []byte("4\n" + formatInt(blocks) + "\n0\n0\nnew 2,0," + formatInt(blocks) + "\n")
		w1, err := zw.Create(part + ".transfer.list")
		if err != nil {
			t.Fatal(err)
		}
		_, _ = w1.Write(tl)
		w2, err := zw.Create(part + ".new.dat")
		if err != nil {
			t.Fatal(err)
		}
		_, _ = w2.Write(padded)
	}
	writePart("boot", bootRaw)
	writePart("vbmeta", vbmetaRaw)
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}

	// 1. autoUnpack = false (auto-discover both partitions)
	outNoUnpack := filepath.Join(t.TempDir(), "sdat_only")
	snap1 := waitForTaskSnapshot(t, svc, svc.RunSdatZipBatch(zipPath, nil, "", false, outNoUnpack))
	if snap1.Status != taskqueue.StatusSucceeded {
		t.Fatalf("RunSdatZipBatch(autoUnpack=false) failed: %+v", snap1)
	}
	res1, ok := snap1.ResultData.(SmartUnpackResult)
	if !ok || res1.Total != 2 || res1.ExtractedCount != 2 || res1.FailedCount != 0 {
		t.Fatalf("unexpected RunSdatZipBatch(autoUnpack=false) result: %+v", res1)
	}
	for _, it := range res1.Items {
		if _, err := os.Stat(it.SourcePath); err != nil {
			t.Fatalf("converted sdat img missing: %s (%v)", it.SourcePath, err)
		}
	}

	// 2. autoUnpack = true (should unpack boot.img and keep vbmeta.img as extracted_only)
	outAuto := filepath.Join(t.TempDir(), "sdat_auto")
	snap2 := waitForTaskSnapshot(t, svc, svc.RunSdatZipBatch(zipPath, []string{"boot", "vbmeta"}, "", true, outAuto))
	if snap2.Status != taskqueue.StatusSucceeded {
		t.Fatalf("RunSdatZipBatch(autoUnpack=true) failed: %+v", snap2)
	}
	res2, ok := snap2.ResultData.(SmartUnpackResult)
	if !ok || res2.Total != 2 || res2.UnpackedCount != 1 || res2.ExtractedCount != 1 || res2.FailedCount != 0 {
		t.Fatalf("unexpected RunSdatZipBatch(autoUnpack=true) result: %+v", res2)
	}
}

func formatInt(n int) string {
	b, _ := json.Marshal(n)
	return string(b)
}

func TestWorkspaceStorageMeasureCache(t *testing.T) {
	ResetWorkspaceStorageCache()
	dir := filepath.Join(t.TempDir(), "cache_probe")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	f1 := filepath.Join(dir, "a.bin")
	if err := os.WriteFile(f1, bytes.Repeat([]byte("A"), 1234), 0o644); err != nil {
		t.Fatal(err)
	}

	sz1, cnt1 := measureDirUsage(dir)
	if sz1 != 1234 || cnt1 != 1 {
		t.Fatalf("expected (1234, 1), got (%d, %d)", sz1, cnt1)
	}
	// Cache hit
	sz2, cnt2 := measureDirUsage(dir)
	if sz2 != 1234 || cnt2 != 1 {
		t.Fatalf("expected cached (1234, 1), got (%d, %d)", sz2, cnt2)
	}
	// Adding a child changes childCount/mtime and invalidates cache automatically
	f2 := filepath.Join(dir, "b.bin")
	if err := os.WriteFile(f2, bytes.Repeat([]byte("B"), 500), 0o644); err != nil {
		t.Fatal(err)
	}
	sz3, cnt3 := measureDirUsage(dir)
	if sz3 != 1734 || cnt3 != 2 {
		t.Fatalf("expected refreshed (1734, 2), got (%d, %d)", sz3, cnt3)
	}
	invalidateWorkspaceStorageCache(dir)
	ResetWorkspaceStorageCache()
}

func makeSyntheticExt4Bytes(t *testing.T) []byte {
	t.Helper()
	rawPath := filepath.Join(t.TempDir(), "cust.img")
	f, err := os.Create(rawPath)
	if err != nil {
		t.Fatal(err)
	}
	const size = 16 * 1024 * 1024
	if err := f.Truncate(size); err != nil {
		_ = f.Close()
		t.Fatal(err)
	}
	fsys, err := ext4.Create(file.New(f, false), size, 0, 512, &ext4.Params{VolumeName: "cust"})
	if err != nil {
		_ = f.Close()
		t.Fatal(err)
	}
	pf, err := fsys.OpenFile("build.prop", os.O_CREATE|os.O_RDWR)
	if err != nil {
		_ = f.Close()
		t.Fatal(err)
	}
	if _, err := pf.Write([]byte("ro.cust.test=ok\n")); err != nil {
		_ = pf.Close()
		_ = f.Close()
		t.Fatal(err)
	}
	if err := pf.Close(); err != nil {
		_ = f.Close()
		t.Fatal(err)
	}
	if err := fsys.Close(); err != nil {
		_ = f.Close()
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(rawPath)
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

func TestWorkspaceInternalMigrationAndWebViewPreservedOnReset(t *testing.T) {
	dataRoot := filepath.Join(t.TempDir(), "OmniForge 数据")
	legacyOutDir := filepath.Join(dataRoot, "project-outputs")
	legacyStateDir := filepath.Join(dataRoot, "project-state", "abc123")
	legacyToolsDir := filepath.Join(dataRoot, "tools_runtime")
	legacyWebViewDir := filepath.Join(dataRoot, "webview2")
	for _, d := range []string{legacyOutDir, legacyStateDir, legacyToolsDir, legacyWebViewDir, filepath.Join(dataRoot, "config")} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	sampleRec := filepath.Join(legacyOutDir, "deadbeef.json")
	if err := os.WriteFile(sampleRec, []byte(`"C:\\dummy"`), 0o600); err != nil {
		t.Fatal(err)
	}
	sampleProj := filepath.Join(legacyStateDir, partitionProjectFile)
	if err := os.WriteFile(sampleProj, []byte(`{"schema_version":1,"work_tree":"C:\\dummy\\work\\cust"}`), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(legacyToolsDir, "runtime.cache"), []byte("tool-cache"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(legacyWebViewDir, "old.dat"), []byte("old-wv"), 0o644); err != nil {
		t.Fatal(err)
	}
	// Pre-seed settings.yaml pointing ToolsWorkDir at legacy top-level tools_runtime.
	legacySettingsYAML := "schema_version: 1\npaths:\n  tools_work_dir: " + filepath.ToSlash(legacyToolsDir) + "\n"
	if err := os.WriteFile(filepath.Join(dataRoot, "config", "settings.yaml"), []byte(legacySettingsYAML), 0o644); err != nil {
		t.Fatal(err)
	}

	// Simulate WebView2 data directory under .internal/webview2 with a file that must survive FactoryReset.
	wvDir, err := EnsureInternalDataDir(dataRoot, "webview2")
	if err != nil {
		t.Fatal(err)
	}
	wvLock := filepath.Join(wvDir, "lockfile")
	if err := os.WriteFile(wvLock, []byte("webview-lock"), 0o644); err != nil {
		t.Fatal(err)
	}

	svc, err := NewService(dataRoot)
	if err != nil {
		t.Fatalf("NewService failed: %v", err)
	}
	defer svc.Shutdown(context.Background())

	// Legacy top-level plumbing directories must be gone after startup migration.
	for _, legacy := range []string{legacyOutDir, filepath.Join(dataRoot, "project-state"), legacyToolsDir, legacyWebViewDir} {
		if _, err := os.Stat(legacy); !os.IsNotExist(err) {
			t.Fatalf("legacy dir still exists at top level: %s (err=%v)", legacy, err)
		}
	}
	// Migrated files must now live under .internal/.
	if _, err := os.Stat(filepath.Join(dataRoot, internalDataDir, "project-outputs", "deadbeef.json")); err != nil {
		t.Fatalf("migrated project-outputs record missing: %v", err)
	}
	if _, err := os.Stat(filepath.Join(dataRoot, internalDataDir, "project-state", "abc123", partitionProjectFile)); err != nil {
		t.Fatalf("migrated project-state record missing: %v", err)
	}
	if _, err := os.Stat(filepath.Join(dataRoot, internalDataDir, "tools_runtime", "runtime.cache")); err != nil {
		t.Fatalf("migrated tools_runtime file missing: %v", err)
	}
	if _, err := os.Stat(filepath.Join(dataRoot, workspaceGuideFile)); err != nil {
		t.Fatalf("dataRoot 00-目录说明.txt missing: %v", err)
	}
	if got := svc.settingsMgr.Get().Paths.ToolsWorkDir; pathIdentity(got) != pathIdentity(filepath.Join(dataRoot, internalDataDir, "tools_runtime")) {
		t.Fatalf("expected migrated ToolsWorkDir inside .internal, got %s", got)
	}

	// FactoryReset must clear .internal/project-outputs, .internal/project-state & .internal/tools_runtime while preserving .internal/webview2!
	reset := svc.FactoryReset(factoryResetConfirmation)
	if !reset.OK {
		t.Fatalf("FactoryReset failed: %+v", reset.Error)
	}
	if _, err := os.Stat(filepath.Join(dataRoot, internalDataDir, "project-outputs")); !os.IsNotExist(err) {
		t.Fatalf("FactoryReset did not clear .internal/project-outputs: %v", err)
	}
	if _, err := os.Stat(filepath.Join(dataRoot, internalDataDir, "project-state")); !os.IsNotExist(err) {
		t.Fatalf("FactoryReset did not clear .internal/project-state: %v", err)
	}
	if _, err := os.Stat(filepath.Join(dataRoot, internalDataDir, "tools_runtime")); !os.IsNotExist(err) {
		t.Fatalf("FactoryReset did not clear .internal/tools_runtime: %v", err)
	}
	if _, err := os.Stat(wvLock); err != nil {
		t.Fatalf("FactoryReset unexpectedly touched .internal/webview2: %v", err)
	}
}

func TestSmartUnpackUnifiedROMWorkspaceAndStorage(t *testing.T) {
	ResetWorkspaceStorageCache()
	dataRoot := filepath.Join(t.TempDir(), "统一 工作区")
	svc, err := NewService(dataRoot)
	if err != nil {
		t.Fatalf("NewService failed: %v", err)
	}
	defer svc.Shutdown(context.Background())

	tgzPath := filepath.Join(t.TempDir(), "dada_images_OS3.0.307.0.WOCCNXM_20260401.0000.00_16.0_cn_abcdef1234.tgz")
	writeSyntheticFastbootTgz(t, tgzPath, map[string][]byte{
		"cust.img":        makeSyntheticExt4Bytes(t),
		"boot.img":        makeSyntheticBootV4(t),
		"vendor_boot.img": makeSyntheticVendorBootV4(t),
		"vbmeta.img":      makeSyntheticVBMeta(),
		"modem.img":       makeSyntheticFirmwareBlob(),
	})

	previewSnap := waitForTaskSnapshot(t, svc, svc.PreviewFastboot(tgzPath))
	if previewSnap.Status != taskqueue.StatusSucceeded {
		t.Fatalf("PreviewFastboot failed: %+v", previewSnap)
	}
	preview := previewSnap.ResultData.(fastboot.Preview)
	members := make([]string, 0, len(preview.Images))
	for _, img := range preview.Images {
		members = append(members, img.Member)
	}

	outRoot := svc.settingsMgr.Get().Paths.ProjectsDir
	unpackSnap := waitForTaskSnapshot(t, svc, svc.UnpackFastbootSelection(previewSnap.ID, members, true, outRoot))
	if unpackSnap.Status != taskqueue.StatusSucceeded {
		t.Fatalf("UnpackFastbootSelection failed: %+v", unpackSnap)
	}
	res, ok := unpackSnap.ResultData.(SmartUnpackResult)
	if !ok {
		t.Fatalf("expected SmartUnpackResult, got %T", unpackSnap.ResultData)
	}
	if res.Total != 5 || res.UnpackedCount != 3 || res.ExtractedCount != 2 || res.FailedCount != 0 {
		t.Fatalf("unexpected unified unpack counts: %+v", res)
	}

	// Verify ONLY ONE workspace folder exists under ProjectsDir (zero scattered sibling folders).
	topEntries, err := os.ReadDir(outRoot)
	if err != nil || len(topEntries) != 1 {
		t.Fatalf("expected exactly 1 unified workspace folder in ProjectsDir, got %v (err=%v)", topEntries, err)
	}
	wsName := topEntries[0].Name()
	if !strings.HasPrefix(wsName, "小米线刷包_dada_OS3.0.307.0_") {
		t.Fatalf("expected readable ROM workspace name, got %q", wsName)
	}
	wsDir := filepath.Join(outRoot, wsName)

	// Verify 00-目录说明.txt, 01-原始镜像, 03-已解包分区, 04-内核与引导 all exist inside ONE workspace.
	guideRaw, err := os.ReadFile(filepath.Join(wsDir, workspaceGuideFile))
	if err != nil || !strings.Contains(string(guideRaw), "03-已解包分区") || !strings.Contains(string(guideRaw), "cust.img") {
		t.Fatalf("workspace 00-目录说明.txt missing or incomplete: err=%v content=%q", err, string(guideRaw))
	}
	for _, rel := range []string{
		filepath.Join(wsDirRawImages, "cust.img"),
		filepath.Join(wsDirPartitions, "cust", "work", "cust", "build.prop"),
		filepath.Join(wsDirKernelBoot, "boot", bootimg.BootMetaFileName),
		filepath.Join(wsDirKernelBoot, "vendor_boot", bootimg.VendorBootMetaFileName),
	} {
		if _, err := os.Stat(filepath.Join(wsDir, rel)); err != nil {
			t.Fatalf("expected %s inside unified workspace: %v", rel, err)
		}
	}

	// Verify ListPartitionWorkTrees, ListBootWorkDirs, and ListVendorBootWorkDirs discover nested items with friendly names.
	wtResp := svc.ListPartitionWorkTrees()
	if !wtResp.OK || len(wtResp.Data) != 1 || wtResp.Data[0].ProjectName != wsName+" / cust" {
		t.Fatalf("unexpected ListPartitionWorkTrees: %+v", wtResp)
	}
	bootResp := svc.ListBootWorkDirs()
	if !bootResp.OK || len(bootResp.Data) != 1 || bootResp.Data[0].ProjectName != wsName+" / boot" {
		t.Fatalf("unexpected ListBootWorkDirs: %+v", bootResp)
	}
	vbResp := svc.ListVendorBootWorkDirs()
	if !vbResp.OK || len(vbResp.Data) != 1 || vbResp.Data[0].ProjectName != wsName+" / vendor_boot" {
		t.Fatalf("unexpected ListVendorBootWorkDirs: %+v", vbResp)
	}

	// Verify ListWorkspaceStorage reports exactly 1 clean workspace with zero double-counting.
	storage := svc.ListWorkspaceStorage()
	if !storage.OK || storage.Data.ItemCount != 1 || len(storage.Data.Items) != 1 {
		t.Fatalf("expected 1 unified workspace in ListWorkspaceStorage, got %+v", storage)
	}
	if storage.Data.Items[0].Kind != "fastboot_smart_unpack" || pathIdentity(storage.Data.Items[0].Path) != pathIdentity(wsDir) {
		t.Fatalf("unexpected storage item: %+v", storage.Data.Items[0])
	}
	if storage.Data.TotalBytes != storage.Data.Items[0].SizeBytes {
		t.Fatalf("storage totalBytes mismatch (possible double count): total=%d item=%d", storage.Data.TotalBytes, storage.Data.Items[0].SizeBytes)
	}

	// Verify DeleteWorkspaceItem removes the workspace AND cleans all nested project-outputs and project-state metadata!
	del := svc.DeleteWorkspaceItem(wsDir)
	if !del.OK || del.Data.ItemCount != 0 {
		t.Fatalf("DeleteWorkspaceItem failed: %+v", del)
	}
	if entries, err := os.ReadDir(svc.projectOutputsDir()); err == nil && len(entries) != 0 {
		t.Fatalf("expected all nested project-outputs cleaned up, remaining: %v", entries)
	}
	if entries, err := os.ReadDir(svc.projectStateRoot()); err == nil && len(entries) != 0 {
		t.Fatalf("expected all nested project-state cleaned up, remaining: %v", entries)
	}
}
