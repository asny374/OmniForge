//go:build windows

package app

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"omniforge/internal/core/apperr"
	"omniforge/internal/core/bootimg"
	"omniforge/internal/core/checkpoint"
	"omniforge/internal/core/devicelog"
	"omniforge/internal/core/payload"
	"omniforge/internal/core/taskqueue"
)

// Bug 1: Payload resume must reject swapping a different firmware package into InputPath.
func TestBug1PayloadResumeRejectsSwappedFirmwarePackage(t *testing.T) {
	root := t.TempDir()
	dataRoot := filepath.Join(root, "数据 1")
	srcA := filepath.Join(root, "包A")
	srcB := filepath.Join(root, "包B")
	_ = os.MkdirAll(srcA, 0o755)
	_ = os.MkdirAll(srcB, 0o755)

	bootA := bytes.Repeat([]byte("FIRMWARE_A_BOOT!"), 1024)
	vbA := bytes.Repeat([]byte("FIRMWARE_A_VBMT!"), 512)
	bootB := bytes.Repeat([]byte("FIRMWARE_B_BOOT!"), 1024)
	vbB := bytes.Repeat([]byte("FIRMWARE_B_VBMT!"), 512)

	_ = os.WriteFile(filepath.Join(srcA, "boot.img"), bootA, 0o644)
	_ = os.WriteFile(filepath.Join(srcA, "vbmeta.img"), vbA, 0o644)
	_ = os.WriteFile(filepath.Join(srcB, "boot.img"), bootB, 0o644)
	_ = os.WriteFile(filepath.Join(srcB, "vbmeta.img"), vbB, 0o644)

	builtA, err := payload.BuildStructuralPayload(context.Background(), []string{filepath.Join(srcA, "boot.img"), filepath.Join(srcA, "vbmeta.img")}, filepath.Join(root, "outA"), 4096, nil)
	if err != nil {
		t.Fatal(err)
	}
	builtB, err := payload.BuildStructuralPayload(context.Background(), []string{filepath.Join(srcB, "boot.img"), filepath.Join(srcB, "vbmeta.img")}, filepath.Join(root, "outB"), 4096, nil)
	if err != nil {
		t.Fatal(err)
	}
	inspA, err := payload.Inspect(context.Background(), builtA.OutputPath)
	if err != nil {
		t.Fatal(err)
	}

	// Copy Package A to a mutable path that we'll swap to Package B before resuming.
	livePayload := filepath.Join(root, "payload.bin")
	rawA, _ := os.ReadFile(builtA.OutputPath)
	rawB, _ := os.ReadFile(builtB.OutputPath)
	_ = os.WriteFile(livePayload, rawA, 0o644)

	svc, err := NewService(dataRoot)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { svc.Shutdown(context.Background()) })

	// Create partial output with boot.img from Package A.
	outDir := filepath.Join(root, "输出", "Payload提取-123456")
	_ = os.MkdirAll(filepath.Join(outDir, "images"), 0o755)
	bootOut := filepath.Join(outDir, "images", "boot.img")
	_ = os.WriteFile(bootOut, bootA, 0o644)
	sumA := sha256.Sum256(bootA)

	// Case 1a: Checkpoint with manifestSha256 from Package A, then swap file to Package B.
	cpWithManifest := &checkpoint.TaskCheckpoint{
		SchemaVersion: checkpoint.SchemaVersion,
		ID:            "cp-swap-manifest",
		Kind:          checkpoint.KindPayloadExtract,
		Title:         "payload swap test",
		InputPath:     livePayload,
		OutputDir:     outDir,
		Params: map[string]any{
			"manifestSha256": inspA.ManifestSHA256,
			"inputFileSize":  inspA.FileSize,
		},
		Status: checkpoint.StatusInterrupted,
		Steps: []checkpoint.StepRecord{
			{Key: "boot", Label: "boot.img", Status: checkpoint.StepCompleted, OutputPath: bootOut, SHA256: hex.EncodeToString(sumA[:]), BytesWritten: int64(len(bootA))},
			{Key: "vbmeta", Label: "vbmeta.img", Status: checkpoint.StepPending},
		},
	}
	if err := svc.checkpoints.Save(cpWithManifest); err != nil {
		t.Fatal(err)
	}
	// Swap payload.bin to Package B!
	_ = os.WriteFile(livePayload, rawB, 0o644)

	res1 := svc.ResumeTaskCheckpoint("cp-swap-manifest")
	if res1.OK || res1.Error == nil || res1.Error.Code != apperr.CodeCorruptedInput {
		t.Fatalf("expected ResumeTaskCheckpoint to reject swapped payload (manifest mismatch), got %+v", res1)
	}

	// Case 1b: Legacy checkpoint WITHOUT manifestSha256 must STILL reject because boot.img hash mismatches Package B's manifest!
	cpLegacy := &checkpoint.TaskCheckpoint{
		SchemaVersion: checkpoint.SchemaVersion,
		ID:            "cp-swap-legacy",
		Kind:          checkpoint.KindPayloadExtract,
		Title:         "payload legacy swap test",
		InputPath:     livePayload,
		OutputDir:     outDir,
		Status:        checkpoint.StatusInterrupted,
		Steps: []checkpoint.StepRecord{
			{Key: "boot", Label: "boot.img", Status: checkpoint.StepCompleted, OutputPath: bootOut, SHA256: hex.EncodeToString(sumA[:]), BytesWritten: int64(len(bootA))},
			{Key: "vbmeta", Label: "vbmeta.img", Status: checkpoint.StepPending},
		},
	}
	if err := svc.checkpoints.Save(cpLegacy); err != nil {
		t.Fatal(err)
	}
	res2 := svc.ResumeTaskCheckpoint("cp-swap-legacy")
	if res2.OK || res2.Error == nil || res2.Error.Code != apperr.CodeCorruptedInput {
		t.Fatalf("expected legacy checkpoint without manifestSha256 to reject partition hash mismatch against Package B, got %+v", res2)
	}
}

// Bug 2: Multi-partition export must never silently overwrite files even when name_template omits {partition}.
func TestBug2MultiPartitionSchemeExportPreventsOverwrite(t *testing.T) {
	root := t.TempDir()
	dataRoot := filepath.Join(root, "数据 2")
	svc, err := NewService(dataRoot)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { svc.Shutdown(context.Background()) })

	toolsDir := svc.settingsMgr.Get().Paths.ToolsWorkDir
	imgA, err := svc.lab.GenerateSampleErofsImage(context.Background(), filepath.Join(root, "cust.img"), toolsDir)
	if err != nil {
		t.Fatal(err)
	}
	imgB, err := svc.lab.GenerateSampleErofsImage(context.Background(), filepath.Join(root, "odm.img"), toolsDir)
	if err != nil {
		t.Fatal(err)
	}
	tgzPath := buildSyntheticFastbootTGZ(t, filepath.Join(root, "polaris_images_V12.5.1.0_cn.tgz"), map[string][]byte{
		"polaris_images/images/cust.img": mustReadFile(t, imgA),
		"polaris_images/images/odm.img":  mustReadFile(t, imgB),
		"polaris_images/flash_all.bat":   []byte("fastboot flash cust images\\cust.img\r\n"),
	})

	multiYAML := `schema_version: 1
meta:
  name: "多分区模板防覆盖测试"
  author: "test"
  description: "verify multi-partition export with template missing {partition}"
pipeline:
  - step: unpack_package
  - step: for_each_partition
    steps:
      - step: unpack_image
      - step: repack_image
      - step: export
        params:
          name_template: "{model}_{version}_{date}"
`
	resTask := waitImageTestTask(t, svc, svc.RunSchemePipeline(SchemeRunRequest{
		RawYAML:     multiYAML,
		PackagePath: tgzPath,
		Model:       "polaris",
		Version:     "V12.5.1.0",
		OutputRoot:  filepath.Join(root, "out"),
	}))
	if resTask.Status != taskqueue.StatusSucceeded {
		t.Fatalf("multi-partition scheme failed: %+v", resTask.PublicError)
	}
	exp := resTask.ResultData.(SchemeRunExport)
	exportDir := filepath.Join(exp.OutputDir, "export")
	entries, err := os.ReadDir(exportDir)
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, e := range entries {
		if !e.IsDir() {
			names = append(names, e.Name())
		}
	}
	if len(names) != 2 {
		t.Fatalf("expected 2 distinct exported partition files (no silent overwrite!), got %v", names)
	}
	joined := strings.ToLower(strings.Join(names, ","))
	if !strings.Contains(joined, "cust") || !strings.Contains(joined, "odm") {
		t.Fatalf("expected both cust and odm in distinct filenames, got %v", names)
	}
}

// Bug 3: >20,000-line device log export must export all lines from disk AND block overwriting the source file.
func TestBug3DeviceLogOver20kFullExportAndProtectSource(t *testing.T) {
	root := t.TempDir()
	dataRoot := filepath.Join(root, "数据 3")
	svc, err := NewService(dataRoot)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { svc.Shutdown(context.Background()) })

	const totalCount = 25000
	rawLogPath := filepath.Join(root, "大日志 25k.log")
	var sb strings.Builder
	sb.Grow(totalCount * 80)
	for i := 1; i <= totalCount; i++ {
		fmt.Fprintf(&sb, "12-16 10:00:01.001  1420  1420 I ActivityManager: Process com.test.app%d (pid %d) has died\n", i, 1000+i)
	}
	if err := os.WriteFile(rawLogPath, []byte(sb.String()), 0o644); err != nil {
		t.Fatal(err)
	}

	replay := svc.LoadDeviceLogFile(rawLogPath)
	if !replay.OK {
		t.Fatalf("LoadDeviceLogFile failed: %+v", replay.Error)
	}
	// In-memory UI cap is 20,000, while status reports full 25,000 lines read.
	if len(replay.Data.Entries) != maxInMemDeviceLines || replay.Data.Status.TotalLines != totalCount {
		t.Fatalf("unexpected replay counts: entries=%d total=%d", len(replay.Data.Entries), replay.Data.Status.TotalLines)
	}

	// Attempting to overwrite the source raw log file MUST be rejected!
	if overwriteRaw := svc.ExportDeviceLogs(rawLogPath, false); overwriteRaw.OK {
		t.Fatalf("expected ExportDeviceLogs(raw) to refuse overwriting original source file")
	}
	if overwriteTrans := svc.ExportDeviceLogs(rawLogPath, true); overwriteTrans.OK {
		t.Fatalf("expected ExportDeviceLogs(translated) to refuse overwriting original source file")
	}

	// Export raw to a new path -> must contain ALL 25,000 lines (including line #1 and #25000!).
	rawOut := filepath.Join(root, "导出 完整原始.log")
	rawRes := svc.ExportDeviceLogs(rawOut, false)
	if !rawRes.OK || rawRes.Data.TotalLines != totalCount {
		t.Fatalf("raw full export mismatch: %+v", rawRes)
	}
	rawBytes, err := os.ReadFile(rawOut)
	if err != nil {
		t.Fatal(err)
	}
	rawStr := string(rawBytes)
	if !strings.Contains(rawStr, "com.test.app1 ") || !strings.Contains(rawStr, "com.test.app25000 ") {
		t.Fatalf("raw full export truncated early or late lines!")
	}

	// Export translated to a new path -> must contain ALL 25,000 translated lines!
	transOut := filepath.Join(root, "导出 完整译文.log")
	transRes := svc.ExportDeviceLogs(transOut, true)
	if !transRes.OK || transRes.Data.TotalLines != totalCount || transRes.Data.MatchedLines != totalCount {
		t.Fatalf("translated full export mismatch: %+v", transRes)
	}
	transBytes, err := os.ReadFile(transOut)
	if err != nil {
		t.Fatal(err)
	}
	transStr := string(transBytes)
	if !strings.Contains(transStr, "com.test.app1 (pid 1001) has died  // 译:") || !strings.Contains(transStr, "com.test.app25000 (pid 26000) has died  // 译:") {
		t.Fatalf("translated full export missing expected first or last translated line!")
	}
}

// Bug 4: Scheme precheck must NEVER report passed when requested or enabled rules were not executed.
func TestBug4SchemePrecheckBlocksUnexecutedRules(t *testing.T) {
	root := t.TempDir()
	dataRoot := filepath.Join(root, "数据 4")
	svc, err := NewService(dataRoot)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { svc.Shutdown(context.Background()) })

	sparseImg := makePartitionTestImage(t)

	// Explicitly request P1 + P2 + P3 on a standalone ext4 image where P1 cannot run -> MUST BLOCK!
	unexecExplicitYAML := `schema_version: 1
meta:
  name: "未执行规则拦截测试"
  author: "test"
  description: "P1 cannot execute on standalone img without fastboot/AVB context"
pipeline:
  - step: unpack_image
  - step: precheck
    params:
      rules: ["P1", "P2", "P3"]
`
	t1 := waitImageTestTask(t, svc, svc.RunSchemePipeline(SchemeRunRequest{
		RawYAML:     unexecExplicitYAML,
		PackagePath: sparseImg,
		OutputRoot:  filepath.Join(root, "out1"),
	}))
	if t1.Status != taskqueue.StatusFailed || t1.PublicError == nil || t1.PublicError.Code != apperr.CodePrecheckBlocked || !strings.Contains(t1.PublicError.UserMessage, "P1") {
		t.Fatalf("expected CodePrecheckBlocked naming unexecuted rule P1, got status=%s err=%+v", t1.Status, t1.PublicError)
	}

	// Empty rules: [] inherits global enabled rules (P1..P8 all true by default!) -> MUST BLOCK instead of falsely passing!
	unexecEmptyYAML := `schema_version: 1
meta:
  name: "空规则列表未执行拦截测试"
  author: "test"
  description: "empty rules inherits P1..P8"
pipeline:
  - step: unpack_image
  - step: precheck
    params:
      rules: []
`
	t2 := waitImageTestTask(t, svc, svc.RunSchemePipeline(SchemeRunRequest{
		RawYAML:     unexecEmptyYAML,
		PackagePath: sparseImg,
		OutputRoot:  filepath.Join(root, "out2"),
	}))
	if t2.Status != taskqueue.StatusFailed || t2.PublicError == nil || t2.PublicError.Code != apperr.CodePrecheckBlocked {
		t.Fatalf("expected empty rules: [] with unexecuted global rules to block, got status=%s err=%+v", t2.Status, t2.PublicError)
	}

	// Explicitly requesting ONLY executable rules P2 + P3 -> MUST PASS!
	okYAML := `schema_version: 1
meta:
  name: "有效规则通过测试"
  author: "test"
  description: "P2 and P3 genuinely execute"
pipeline:
  - step: unpack_image
  - step: precheck
    params:
      rules: ["P2", "P3"]
`
	t3 := waitImageTestTask(t, svc, svc.RunSchemePipeline(SchemeRunRequest{
		RawYAML:     okYAML,
		PackagePath: sparseImg,
		OutputRoot:  filepath.Join(root, "out3"),
	}))
	if t3.Status != taskqueue.StatusSucceeded {
		t.Fatalf("expected P2+P3 precheck to succeed, got %+v", t3.PublicError)
	}
}

// Bug 5 & Bug 6: Boot custom unpack dir must be discovered & cleaned by FactoryReset,
// AND FactoryReset must wipe in-memory device logs and dictionary translator caches!
func TestBug5AndBug6BootCustomDirAndFactoryResetCacheCleanup(t *testing.T) {
	root := t.TempDir()
	dataRoot := filepath.Join(root, "数据 56")
	customBootOutRoot := filepath.Join(root, "自定义 Boot 外部目录")

	svc, err := NewService(dataRoot)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { svc.Shutdown(context.Background()) })

	// --- Bug 5: Unpack boot.img to custom directory OUTSIDE ProjectsDir ---
	ramdisk, err := bootimg.EncodeRamdiskEntries([]bootimg.CPIOEntry{
		{Name: "init", Mode: 0o100755, Data: []byte("#!/system/bin/sh\n")},
	}, "gzip")
	if err != nil {
		t.Fatal(err)
	}
	pb := &bootimg.ParsedBoot{
		Info:    bootimg.BootInfo{HeaderVersion: 3, PageSize: 4096, Cmdline: "androidboot.test=1"},
		Kernel:  []byte("Linux version 6.1.80-android14 #1\x00"),
		Ramdisk: ramdisk,
	}
	rawBoot, err := pb.Build(256 << 10)
	if err != nil {
		t.Fatal(err)
	}
	bootSrc := filepath.Join(root, "init_boot.img")
	_ = os.WriteFile(bootSrc, rawBoot, 0o644)

	buSnap := waitImageTestTask(t, svc, svc.UnpackBootImage(bootSrc, customBootOutRoot))
	if buSnap.Status != taskqueue.StatusSucceeded {
		t.Fatalf("UnpackBootImage custom dir failed: %+v", buSnap.PublicError)
	}
	buRes := buSnap.ResultData.(bootimg.UnpackDirResult)

	// ListBootWorkDirs MUST discover custom outputRoot Boot unpack dir!
	dirs := svc.ListBootWorkDirs()
	if !dirs.OK || len(dirs.Data) != 1 || pathIdentity(dirs.Data[0].WorkDir) != pathIdentity(buRes.WorkDir) {
		t.Fatalf("ListBootWorkDirs failed to discover custom boot unpack dir: got %+v want %s", dirs, buRes.WorkDir)
	}
	// ListWorkspaceStorage MUST include Boot unpack dir!
	storage := svc.ListWorkspaceStorage()
	foundBootStorage := false
	for _, it := range storage.Data.Items {
		if it.Kind == "boot_unpack" && pathIdentity(it.Path) == pathIdentity(buRes.WorkDir) {
			foundBootStorage = true
		}
	}
	if !foundBootStorage {
		t.Fatalf("ListWorkspaceStorage missed custom boot_unpack dir: %+v", storage.Data.Items)
	}

	// --- Bug 6: Populate device log buffer + custom dictionary translator cache ---
	sampleLog := filepath.Join(root, "old-dev.log")
	_ = os.WriteFile(sampleLog, []byte("12-16 10:00:00.001 100 100 E TestTag: RESET_SECRET_TOKEN_XYZ\n"), 0o644)
	if r := svc.LoadDeviceLogFile(sampleLog); !r.OK {
		t.Fatalf("LoadDeviceLogFile failed: %+v", r.Error)
	}
	if r := svc.SaveLogDictionary([]devicelog.DictEntry{
		{Keyword: "RESET_SECRET_TOKEN_XYZ", Translation: "重置前自定义秘密译文", Category: "custom", Match: devicelog.MatchSubstring},
	}); !r.OK {
		t.Fatalf("SaveLogDictionary failed: %+v", r.Error)
	}
	if prev := svc.PreviewLogTranslation("12-16 10:00:00.001 100 100 E TestTag: RESET_SECRET_TOKEN_XYZ"); !prev.OK || !strings.Contains(prev.Data, "重置前自定义秘密译文") {
		t.Fatalf("expected custom dict active before FactoryReset, got %+v", prev)
	}

	// Execute FactoryReset!
	reset := svc.FactoryReset(factoryResetConfirmation)
	if !reset.OK {
		t.Fatalf("FactoryReset failed: %+v", reset.Error)
	}

	// Verify Bug 5: Custom Boot unpack dir DELETED from disk and absent from ListBootWorkDirs!
	if _, err := os.Stat(buRes.WorkDir); !os.IsNotExist(err) {
		t.Fatalf("FactoryReset leaked custom boot unpack directory %s (err=%v)", buRes.WorkDir, err)
	}
	if afterBoot := svc.ListBootWorkDirs(); !afterBoot.OK || len(afterBoot.Data) != 0 {
		t.Fatalf("expected 0 boot dirs after FactoryReset, got %+v", afterBoot)
	}

	// Verify Bug 6: In-memory device logs AND translator cache completely wiped!
	if st := svc.GetDeviceLogStatus(); !st.OK || st.Data.TotalLines != 0 || st.Data.SourceFile != "" {
		t.Fatalf("FactoryReset did not clear in-memory device log status: %+v", st)
	}
	if ana := svc.AnalyzeCurrentDeviceLogs(); !ana.OK || ana.Data.TotalLines != 0 {
		t.Fatalf("FactoryReset did not clear in-memory device log analysis buffer: %+v", ana)
	}
	if exp := svc.ExportDeviceLogs(filepath.Join(root, "should-fail.log"), false); exp.OK {
		t.Fatalf("expected ExportDeviceLogs to fail after FactoryReset cleared logs")
	}
	if prevAfter := svc.PreviewLogTranslation("12-16 10:00:00.001 100 100 E TestTag: RESET_SECRET_TOKEN_XYZ"); !prevAfter.OK || strings.Contains(prevAfter.Data, "重置前自定义秘密译文") {
		t.Fatalf("FactoryReset did not clear cached custom translator! got %+v", prevAfter)
	}
	if dictAfter := svc.GetLogDictionary(); !dictAfter.OK || len(dictAfter.Data) < 150 {
		t.Fatalf("expected clean default builtin dictionary after FactoryReset, got len=%d err=%+v", len(dictAfter.Data), dictAfter.Error)
	}
}

// Bug 7: Builtin Xiaomi fastboot scheme (`builtin-xiaomi-fastboot`) must complete full-package repack end-to-end!
func TestBug7BuiltinXiaomiFastbootSchemeCompletesFullPackageRepack(t *testing.T) {
	root := t.TempDir()
	dataRoot := filepath.Join(root, "数据 7")
	svc, err := NewService(dataRoot)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { svc.Shutdown(context.Background()) })

	// Create a valid Sparse ext4 image + a non-filesystem boot.img + flash_all scripts inside a Xiaomi .tgz!
	sparseCust := makePartitionTestImage(t)
	tgzPath := buildSyntheticFastbootTGZ(t, filepath.Join(root, "polaris_images_V12.5.1.0.QDGCNXM_cn.tgz"), map[string][]byte{
		"polaris_images/images/cust.img": mustReadFile(t, sparseCust),
		"polaris_images/images/boot.img": bytes.Repeat([]byte("DUMMY_BOOT_RAW_IMAGE"), 256),
		"polaris_images/flash_all.bat":   []byte("fastboot flash cust %~dp0images\\cust.img || exit /B 1\r\n"),
		"polaris_images/flash_all.sh":    []byte("#!/bin/sh\nfastboot flash cust images/cust.img\n"),
	})

	runSnap := waitImageTestTask(t, svc, svc.RunSchemePipeline(SchemeRunRequest{
		SchemeID:    "builtin-xiaomi-fastboot",
		PackagePath: tgzPath,
		Model:       "polaris",
		Version:     "V12.5.1.0.QDGCNXM",
		OutputRoot:  filepath.Join(root, "小米输出"),
	}))
	if runSnap.Status != taskqueue.StatusSucceeded {
		t.Fatalf("builtin-xiaomi-fastboot full package repack failed: %+v", runSnap.PublicError)
	}
	exp := runSnap.ResultData.(SchemeRunExport)
	if !exp.Passed || exp.FailedCount != 0 {
		t.Fatalf("unexpected builtin-xiaomi-fastboot run report: %+v", exp.RunReport)
	}

	// Verify exported fastboot script package directory exists and contains flash_all scripts + cust.img!
	if len(exp.Artifacts) == 0 {
		t.Fatalf("expected exported artifacts in scheme report")
	}
	exportedDir := exp.Artifacts[len(exp.Artifacts)-1]
	for _, rel := range []string{
		filepath.Join("polaris_images", "flash_all.bat"),
		filepath.Join("polaris_images", "flash_all.sh"),
		filepath.Join("polaris_images", "images", "cust.img"),
	} {
		if _, err := os.Stat(filepath.Join(exportedDir, rel)); err != nil {
			t.Fatalf("exported Xiaomi fastboot script package missing %s under %s: %v", rel, exportedDir, err)
		}
	}
}

// Bug 8: Resuming a scheme checkpoint must skip already-completed steps instead of re-executing them,
// AND hydrate PipelineState so downstream steps (e.g. repack_image) succeed seamlessly.
func TestBug8SchemeCheckpointResumeSkipsCompletedSteps(t *testing.T) {
	root := t.TempDir()
	dataRoot := filepath.Join(root, "数据 8")
	svc, err := NewService(dataRoot)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { svc.Shutdown(context.Background()) })

	sparseImg := makePartitionTestImage(t)
	counterFile := filepath.Join(root, "step1-runs.txt")
	gateFile := filepath.Join(root, "allow-step2.flag")

	// Use YAML single-quoted strings so Windows backslashes are literal (no YAML escape sequences).
	schemeYAML := fmt.Sprintf(`schema_version: 1
meta:
  name: "跳过已完成步骤测试"
  author: "test"
  description: "verify scheme resume skips completed unpack_image and run_command steps and hydrates state"
pipeline:
  - step: unpack_image
  - step: run_command
    params:
      cmd: 'powershell.exe'
      args: ['-NoProfile', '-Command', "Add-Content -LiteralPath '%s' -Value 'RUN'"]
  - step: run_command
    params:
      cmd: 'powershell.exe'
      args: ['-NoProfile', '-Command', "if (-not (Test-Path -LiteralPath '%s')) { exit 9 }"]
  - step: repack_image
`, strings.ReplaceAll(counterFile, `\`, `\\`), strings.ReplaceAll(gateFile, `\`, `\\`))

	// Run 1: unpack_image + run_command (counter) succeed; gate run_command fails because gateFile doesn't exist yet.
	run1 := waitImageTestTask(t, svc, svc.RunSchemePipeline(SchemeRunRequest{
		RawYAML:     schemeYAML,
		PackagePath: sparseImg,
		OutputRoot:  filepath.Join(root, "out"),
	}))
	if run1.Status != taskqueue.StatusFailed {
		t.Fatalf("expected run 1 to fail at gate step, got %+v", run1.Status)
	}
	lines1 := countNonEmptyLines(t, counterFile)
	if lines1 != 1 {
		t.Fatalf("expected counter step to have run exactly once before failure, got %d", lines1)
	}

	cps := svc.ListTaskCheckpoints()
	if !cps.OK || len(cps.Data) != 1 || cps.Data[0].Status != checkpoint.StatusFailed {
		t.Fatalf("unexpected checkpoint after run 1: %+v", cps)
	}
	cpID := cps.Data[0].ID

	// Satisfy gate step condition and RESUME!
	_ = os.WriteFile(gateFile, []byte("ok"), 0o644)
	run2 := waitImageTestTask(t, svc, svc.ResumeTaskCheckpoint(cpID))
	if run2.Status != taskqueue.StatusSucceeded {
		t.Fatalf("expected resumed scheme to succeed (hydrating state for repack_image), got %+v", run2.PublicError)
	}

	// Counter step MUST NOT have re-executed (counterFile MUST still have exactly 1 line!).
	lines2 := countNonEmptyLines(t, counterFile)
	if lines2 != 1 {
		t.Fatalf("Bug 8 regression: completed step was re-executed on scheme resume! run count=%d (want 1)", lines2)
	}
	exp2 := run2.ResultData.(SchemeRunExport)
	if len(exp2.Steps) != 4 || !strings.Contains(exp2.Steps[0].Summary, "跳过") || !strings.Contains(exp2.Steps[1].Summary, "跳过") {
		t.Fatalf("expected steps 1 & 2 summaries to record checkpoint skip, got %+v", exp2.Steps)
	}
	afterCP := svc.ListTaskCheckpoints()
	if !afterCP.OK || afterCP.Data[0].Status != checkpoint.StatusCompleted || afterCP.Data[0].ResumedTimes != 1 {
		t.Fatalf("unexpected completed checkpoint after resume: %+v", afterCP)
	}
}

func buildSyntheticFastbootTGZ(t *testing.T, dst string, files map[string][]byte) string {
	t.Helper()
	f, err := os.Create(dst)
	if err != nil {
		t.Fatal(err)
	}
	gz := gzip.NewWriter(f)
	tw := tar.NewWriter(gz)
	for name, body := range files {
		hdr := &tar.Header{
			Name: name,
			Mode: 0o644,
			Size: int64(len(body)),
		}
		if err := tw.WriteHeader(hdr); err != nil {
			t.Fatal(err)
		}
		if _, err := tw.Write(body); err != nil {
			t.Fatal(err)
		}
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
	return dst
}

func mustReadFile(t *testing.T, p string) []byte {
	t.Helper()
	b, err := os.ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func countNonEmptyLines(t *testing.T, p string) int {
	t.Helper()
	b, err := os.ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	n := 0
	for _, line := range strings.Split(string(b), "\n") {
		if strings.TrimSpace(line) != "" {
			n++
		}
	}
	return n
}
