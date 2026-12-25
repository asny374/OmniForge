//go:build windows

package app

import (
	"archive/zip"
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"omniforge/internal/core/bootimg"
	"omniforge/internal/core/taskqueue"
)

func buildTestInitBootV4(t *testing.T, outPath string) {
	t.Helper()
	entries := []bootimg.CPIOEntry{
		{Name: "init", Mode: 0o100750, Data: []byte("ORIGINAL_INIT_BOOT_BINARY")},
	}
	rd, err := bootimg.EncodeRamdiskEntries(entries, "gzip")
	if err != nil {
		t.Fatal(err)
	}
	pb := &bootimg.ParsedBoot{
		Info: bootimg.BootInfo{
			HeaderVersion: 4,
			PageSize:      4096,
			Cmdline:       "androidboot.slot_suffix=_a",
		},
		Ramdisk: rd,
	}
	raw, err := pb.Build(128 << 10)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Dir(outPath), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(outPath, raw, 0o644); err != nil {
		t.Fatal(err)
	}
}

func buildTestMagiskBundle(t *testing.T, outPath string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(outPath), 0o755); err != nil {
		t.Fatal(err)
	}
	f, err := os.Create(outPath)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	zw := zip.NewWriter(f)
	for k, v := range map[string][]byte{
		"lib/arm64-v8a/libmagiskinit.so": []byte("MAGISKINIT_E2E_BINARY"),
		"lib/arm64-v8a/libmagisk64.so":   []byte("MAGISK64_E2E_BINARY"),
	} {
		w, err := zw.Create(k)
		if err != nil {
			t.Fatal(err)
		}
		_, _ = w.Write(v)
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
}

func TestBatch71RootInjectionAndSchemeInjectRootEndToEnd(t *testing.T) {
	root := t.TempDir()
	dataRoot := filepath.Join(root, "程序 数据")
	outRoot := filepath.Join(root, "Root 输出 目录")

	svc, err := NewService(dataRoot)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { svc.Shutdown(context.Background()) })

	initBoot := filepath.Join(root, "固件 样本", "init_boot.img")
	magiskAPK := filepath.Join(root, "离线 载荷", "Magisk-v28.apk")
	buildTestInitBootV4(t, initBoot)
	buildTestMagiskBundle(t, magiskAPK)

	// 1. InspectBootImage read-only metadata check
	insp := svc.InspectBootImage(initBoot)
	if !insp.OK {
		t.Fatalf("InspectBootImage failed: %+v", insp.Error)
	}
	if insp.Data.HeaderVersion != 4 || !insp.Data.IsInitBootStyle || insp.Data.RamdiskEntryCount != 1 {
		t.Fatalf("unexpected boot info: %+v", insp.Data)
	}

	// 2. Direct async RunRootInjection (Magisk)
	rootTask := waitImageTestTask(t, svc, svc.RunRootInjection(RootInjectAppRequest{
		Provider:         bootimg.ProviderMagisk,
		InputImagePath:   initBoot,
		PayloadPath:      magiskAPK,
		OutputRoot:       outRoot,
		KeepVerity:       true,
		KeepForceEncrypt: true,
		PreserveSize:     true,
	}))
	if rootTask.Status != taskqueue.StatusSucceeded {
		t.Fatalf("RunRootInjection failed: %+v", rootTask.PublicError)
	}
	rootExp := rootTask.ResultData.(RootInjectExport)
	if !rootExp.Result.Verified || rootExp.Result.RamdiskEntryAfter < 5 {
		t.Fatalf("unexpected RootInjectExport: %+v", rootExp.Result)
	}
	if _, err := os.Stat(filepath.Join(rootExp.ReportDir, "root-inject-report.md")); err != nil {
		t.Fatalf("missing archived markdown report: %v", err)
	}

	// 3. End-to-end Scheme Pipeline `inject_root` + `export` step!
	schemeYAML := fmt.Sprintf(`schema_version: 1
meta:
  name: "离线 Magisk 自动注入方案"
  author: "tester"
  description: "Batch 71 inject_root 管线闭环测试"
applies_to:
  package_features: ["*.img"]
  models: []
  version_range: ""
pipeline:
  - step: unpack_package
    params: { format: auto }
  - step: inject_root
    params:
      type: magisk
      payload: %q
      keep_verity: "true"
      preserve_size: "true"
  - step: export
    params:
      name_template: "{model}_{version}_magisk_init_boot"
`, filepath.ToSlash(magiskAPK))

	schemeTask := waitImageTestTask(t, svc, svc.RunSchemePipeline(SchemeRunRequest{
		RawYAML:     schemeYAML,
		PackagePath: initBoot,
		Model:       "houji",
		Version:     "OS2.0",
		OutputRoot:  outRoot,
	}))
	if schemeTask.Status != taskqueue.StatusSucceeded {
		t.Fatalf("Scheme inject_root pipeline failed: %+v", schemeTask.PublicError)
	}
	schemeExp := schemeTask.ResultData.(SchemeRunExport)
	if !schemeExp.Passed || schemeExp.SucceededCount != 3 {
		t.Fatalf("unexpected scheme execution report: %+v", schemeExp)
	}
	exportedPath := filepath.Join(schemeExp.OutputDir, "export", "houji_OS2.0_magisk_init_boot.img")
	reParsed, err := bootimg.ParseFile(exportedPath)
	if err != nil {
		t.Fatalf("failed to parse scheme-exported patched init_boot: %v", err)
	}
	rdEntries, err := bootimg.DecodeRamdiskEntries(reParsed.Ramdisk)
	if err != nil {
		t.Fatalf("failed decoding scheme-exported ramdisk: %v", err)
	}
	foundInit := false
	for _, e := range rdEntries {
		if e.Name == "init" && strings.Contains(string(e.Data), "MAGISKINIT_E2E_BINARY") {
			foundInit = true
		}
	}
	if !foundInit {
		t.Fatalf("scheme-exported init_boot missing injected magiskinit")
	}

	// 4. Verify WorkspaceStorage tracks `Root注入-*` & FactoryReset cleans outputs and reports.
	storage := svc.ListWorkspaceStorage()
	if !storage.OK || storage.Data.ItemCount < 2 {
		t.Fatalf("expected Root注入-* and 方案执行-* tracked in workspace storage: %+v", storage)
	}
	reset := svc.FactoryReset(factoryResetConfirmation)
	if !reset.OK {
		t.Fatalf("FactoryReset failed: %+v", reset.Error)
	}
	if _, err := os.Stat(rootExp.OutputDir); !os.IsNotExist(err) {
		t.Fatalf("expected Root注入-* dir removed after FactoryReset")
	}
	if _, err := os.Stat(filepath.Join(dataRoot, rootInjectReportsDir)); !os.IsNotExist(err) {
		t.Fatalf("expected root-inject-reports/ removed after FactoryReset")
	}
}
