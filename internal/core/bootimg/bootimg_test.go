package bootimg

import (
	"archive/zip"
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"omniforge/internal/core/apperr"
)

func packOSVersion(major, minor, patch, year, month uint32) uint32 {
	ver := ((major & 0x7F) << 14) | ((minor & 0x7F) << 7) | (patch & 0x7F)
	pl := (((year - 2000) & 0x7F) << 4) | (month & 0x0F)
	return (ver << 11) | pl
}

func makeTestRamdisk(t *testing.T, format string) []byte {
	t.Helper()
	entries := []CPIOEntry{
		{Name: "init", Mode: cpioModeReg | 0o750, Data: []byte("#!/system/bin/sh\nORIG_INIT_BINARY_DATA\n")},
		{Name: "fstab.default", Mode: cpioModeReg | 0o644, Data: []byte("/dev/block/by-name/system /system ext4 ro\n")},
	}
	out, err := EncodeRamdiskEntries(entries, format)
	if err != nil {
		t.Fatalf("EncodeRamdiskEntries(%s) failed: %v", format, err)
	}
	return out
}

func makeTestMagiskAPK(t *testing.T, path string) {
	t.Helper()
	f, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	zw := zip.NewWriter(f)
	files := map[string][]byte{
		"lib/arm64-v8a/libmagiskinit.so": []byte("ELF-FAKE-MAGISKINIT-ARM64-V28"),
		"lib/arm64-v8a/libmagisk64.so":   []byte("ELF-FAKE-MAGISK64-ARM64-V28"),
		"assets/stub.apk":                []byte("PK-STUB-APK-DATA"),
	}
	for name, body := range files {
		w, err := zw.Create(name)
		if err != nil {
			t.Fatal(err)
		}
		_, _ = w.Write(body)
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
}

func makeAnyKernelZIP(t *testing.T, path string, kernelBytes []byte) {
	t.Helper()
	f, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	zw := zip.NewWriter(f)
	w, err := zw.Create("Image")
	if err != nil {
		t.Fatal(err)
	}
	_, _ = w.Write(kernelBytes)
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
}

func TestBootV2AndV4ParseMagiskKernelSUAPatchAndGuards(t *testing.T) {
	ctx := context.Background()
	root := t.TempDir()

	// 1. Build a v2 boot.img (gzip ramdisk + Linux 6.1.75 kernel + AVBf footer, padded to 512 KiB).
	origKernel := append([]byte("ARM64KERNELHDR\x00"), []byte("Linux version 6.1.75-android14-11-g123456 (build@aosp) #1 SMP\x00")...)
	origKernel = append(origKernel, bytes.Repeat([]byte{0xAA}, 8192)...)
	v2Boot := &ParsedBoot{
		Info: BootInfo{
			HeaderVersion: 2,
			PageSize:      4096,
			BoardName:     "polaris",
			Cmdline:       "androidboot.hardware=qcom",
		},
		RawOSVersion: packOSVersion(14, 0, 0, 2026, 6),
		Kernel:       origKernel,
		Ramdisk:      makeTestRamdisk(t, "gzip"),
		DTB:          []byte("FDT-TEST-DTB-PAYLOAD"),
	}
	v2Raw, err := v2Boot.Build(512 << 10)
	if err != nil {
		t.Fatalf("v2Boot.Build failed: %v", err)
	}
	// Stamp synthetic AVBf magic at EOF-64 to verify AVB footer detection & warning.
	copy(v2Raw[len(v2Raw)-AVBFooterSize:], []byte(AVBFooterMagic))

	v2Path := filepath.Join(root, "测试 镜像", "boot.img")
	if err := os.MkdirAll(filepath.Dir(v2Path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(v2Path, v2Raw, 0o644); err != nil {
		t.Fatal(err)
	}

	parsedV2, err := ParseFile(v2Path)
	if err != nil {
		t.Fatalf("ParseFile(v2) failed: %v", err)
	}
	if parsedV2.Info.HeaderVersion != 2 || parsedV2.Info.OSVersion != "14.0.0" || parsedV2.Info.SecurityPatchLevel != "2026-06" {
		t.Fatalf("unexpected v2 header metadata: %+v", parsedV2.Info)
	}
	if !strings.Contains(parsedV2.Info.KernelBanner, "6.1.75-android14") || parsedV2.Info.RamdiskFormat != "gzip" || !parsedV2.Info.HasAVBFooter {
		t.Fatalf("unexpected v2 kernel/ramdisk/avb metadata: %+v", parsedV2.Info)
	}

	// 2. Magisk offline injection on v4 init_boot.img (lz4_frame ramdisk, no kernel).
	v4InitBoot := &ParsedBoot{
		Info: BootInfo{
			HeaderVersion: 4,
			PageSize:      4096,
			Cmdline:       "androidboot.init_boot=1",
		},
		RawOSVersion: packOSVersion(15, 0, 0, 2026, 9),
		Ramdisk:      makeTestRamdisk(t, "lz4_frame"),
	}
	v4InitRaw, err := v4InitBoot.Build(256 << 10)
	if err != nil {
		t.Fatal(err)
	}
	initBootPath := filepath.Join(root, "测试 镜像", "init_boot.img")
	if err := os.WriteFile(initBootPath, v4InitRaw, 0o644); err != nil {
		t.Fatal(err)
	}
	magiskAPK := filepath.Join(root, "离线 工具", "Magisk-v28.0.apk")
	_ = os.MkdirAll(filepath.Dir(magiskAPK), 0o755)
	makeTestMagiskAPK(t, magiskAPK)

	magiskRes, err := InjectRoot(ctx, RootInjectRequest{
		Provider:         ProviderMagisk,
		InputImagePath:   initBootPath,
		PayloadPath:      magiskAPK,
		OutputDir:        filepath.Join(root, "Magisk 输出"),
		KeepVerity:       true,
		KeepForceEncrypt: true,
		PreserveSize:     true,
	}, nil)
	if err != nil {
		t.Fatalf("Magisk InjectRoot failed: %v", err)
	}
	if !magiskRes.Verified || magiskRes.OutputSize != 256<<10 {
		t.Fatalf("unexpected Magisk result: %+v", magiskRes)
	}
	reInitBoot, err := ParseFile(magiskRes.OutputImagePath)
	if err != nil {
		t.Fatalf("re-parse patched init_boot failed: %v", err)
	}
	entries, err := DecodeRamdiskEntries(reInitBoot.Ramdisk)
	if err != nil {
		t.Fatalf("DecodeRamdiskEntries failed: %v", err)
	}
	gotInit, okInit := findCPIOEntry(entries, "init")
	gotBak, okBak := findCPIOEntry(entries, ".backup/init")
	gotCfg, okCfg := findCPIOEntry(entries, ".backup/.magisk")
	gotM64, okM64 := findCPIOEntry(entries, "overlay.d/sbin/magisk64")
	if !okInit || !okBak || !okCfg || !okM64 {
		t.Fatalf("missing Magisk CPIO entries: init=%v bak=%v cfg=%v m64=%v", okInit, okBak, okCfg, okM64)
	}
	if string(gotInit.Data) != "ELF-FAKE-MAGISKINIT-ARM64-V28" {
		t.Fatalf("unexpected /init payload: %q", string(gotInit.Data))
	}
	if !strings.Contains(string(gotBak.Data), "ORIG_INIT_BINARY_DATA") {
		t.Fatalf("original init not preserved in .backup/init")
	}
	if !strings.Contains(string(gotCfg.Data), "KEEPVERITY=true") || !strings.Contains(string(gotM64.Data), "MAGISK64") {
		t.Fatalf("unexpected magisk config or magisk64")
	}

	// 3. Guard: Magisk on ramdisk-less GKI v4 boot.img must fail cleanly advising init_boot.img.
	gkiBoot := &ParsedBoot{
		Info:   BootInfo{HeaderVersion: 4, PageSize: 4096},
		Kernel: origKernel,
	}
	gkiRaw, _ := gkiBoot.Build(256 << 10)
	gkiPath := filepath.Join(root, "gki_boot.img")
	_ = os.WriteFile(gkiPath, gkiRaw, 0o644)
	if _, err := InjectRoot(ctx, RootInjectRequest{
		Provider:       ProviderMagisk,
		InputImagePath: gkiPath,
		PayloadPath:    magiskAPK,
		OutputDir:      filepath.Join(root, "gki-magisk-err"),
	}, nil); err == nil {
		t.Fatalf("expected Magisk on ramdisk-less GKI boot.img to fail")
	}

	// 4. KernelSU GKI replacement via AnyKernel3 ZIP + optional kernelsu.ko LKM on v2 boot.img (with AVB warning).
	ksuKernel := append([]byte("NEWKSUKERNEL\x00"), []byte("Linux version 6.6.30-android15-8-ksu (build@kernelsu) #1\x00")...)
	ksuKernel = append(ksuKernel, bytes.Repeat([]byte{0x55}, 4096)...)
	akZIP := filepath.Join(root, "AnyKernel3-KSU.zip")
	makeAnyKernelZIP(t, akZIP, ksuKernel)
	lkmPath := filepath.Join(root, "kernelsu.ko")
	_ = os.WriteFile(lkmPath, []byte("ELF-KSU-LKM-MODULE"), 0o644)

	ksuRes, err := InjectRoot(ctx, RootInjectRequest{
		Provider:       ProviderKernelSU,
		InputImagePath: v2Path,
		PayloadPath:    akZIP,
		AuxLKMPath:     lkmPath,
		OutputDir:      filepath.Join(root, "KSU 输出"),
		PreserveSize:   true,
	}, nil)
	if err != nil {
		t.Fatalf("KernelSU InjectRoot failed: %v", err)
	}
	if !ksuRes.HadAVBFooter || ksuRes.AVBWarning == "" {
		t.Fatalf("expected AVB warning for patched AVB-signed v2 boot.img: %+v", ksuRes)
	}
	if !strings.Contains(ksuRes.NewKernelBanner, "6.6.30-android15") {
		t.Fatalf("expected updated KSU kernel banner, got %q", ksuRes.NewKernelBanner)
	}
	// Major.minor changed (6.1 -> 6.6), should include KMI mismatch warning.
	foundKMIWarn := false
	for _, w := range ksuRes.Warnings {
		if strings.Contains(w, "6.1") && strings.Contains(w, "6.6") {
			foundKMIWarn = true
		}
	}
	if !foundKMIWarn {
		t.Fatalf("expected KMI version mismatch warning, got %+v", ksuRes.Warnings)
	}
	reKSU, err := ParseFile(ksuRes.OutputImagePath)
	if err != nil {
		t.Fatal(err)
	}
	ksuEntries, err := DecodeRamdiskEntries(reKSU.Ramdisk)
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := findCPIOEntry(ksuEntries, "overlay.d/sbin/kernelsu.ko"); !ok {
		t.Fatalf("expected kernelsu.ko injected into ramdisk overlay.d/sbin/")
	}

	// 5. Guard: KernelSU on kernel-less init_boot.img must fail.
	if _, err := InjectRoot(ctx, RootInjectRequest{
		Provider:       ProviderKernelSU,
		InputImagePath: initBootPath,
		PayloadPath:    akZIP,
		OutputDir:      filepath.Join(root, "ksu-err"),
	}, nil); err == nil {
		t.Fatalf("expected KernelSU on kernel-less init_boot.img to fail")
	}

	// 6. APatch direct pre-patched kernel replacement + P4 overflow guard when PreserveSize=true.
	apKernel := append([]byte("APATCHKERNEL\x00"), []byte("Linux version 6.1.75-android14-apatch #1\x00")...)
	apPath := filepath.Join(root, "Image.apatch")
	_ = os.WriteFile(apPath, apKernel, 0o644)
	apRes, err := InjectRoot(ctx, RootInjectRequest{
		Provider:       ProviderAPatch,
		InputImagePath: gkiPath,
		PayloadPath:    apPath,
		OutputDir:      filepath.Join(root, "APatch 输出"),
		PreserveSize:   true,
	}, nil)
	if err != nil {
		t.Fatalf("APatch InjectRoot failed: %v", err)
	}
	if !apRes.Verified || !strings.Contains(apRes.NewKernelBanner, "apatch") {
		t.Fatalf("unexpected APatch result: %+v", apRes)
	}

	// Overflow test: 300 KiB kernel into 256 KiB gki_boot.img with PreserveSize=true -> OF-4001/P4
	hugeKernel := bytes.Repeat([]byte{0x77}, 300<<10)
	hugePath := filepath.Join(root, "Image.huge")
	_ = os.WriteFile(hugePath, hugeKernel, 0o644)
	if _, err := InjectRoot(ctx, RootInjectRequest{
		Provider:       ProviderAPatch,
		InputImagePath: gkiPath,
		PayloadPath:    hugePath,
		OutputDir:      filepath.Join(root, "APatch 越界"),
		PreserveSize:   true,
	}, nil); err == nil {
		t.Fatalf("expected partition overflow error")
	} else if pub := apperr.ToPublic(err); pub.Code != apperr.CodePrecheckBlocked {
		t.Fatalf("expected OF-4001 on partition overflow, got %+v", pub)
	}
}

func TestLZ4LegacyRamdiskRoundtrip(t *testing.T) {
	entries := []CPIOEntry{
		{Name: "init", Mode: cpioModeReg | 0o755, Data: append([]byte("#!/bin/sh\n"), bytes.Repeat([]byte("OMNIFORGE_INIT_TEST_"), 200)...)},
		{Name: "overlay.d", Mode: cpioModeDir | 0o755},
		{Name: "overlay.d/test.rc", Mode: cpioModeReg | 0o644, Data: []byte("on early-init\n    start omniforge\n")},
	}
	encoded, err := EncodeRamdiskEntries(entries, "lz4_legacy")
	if err != nil {
		t.Fatalf("EncodeRamdiskEntries(lz4_legacy) failed: %v", err)
	}
	if got := DetectCompression(encoded); got != "lz4_legacy" {
		t.Fatalf("expected DetectCompression=lz4_legacy, got %q", got)
	}
	rawCPIO := BuildNewcCPIO(entries)
	if len(encoded) >= len(rawCPIO) {
		t.Fatalf("expected lz4_legacy output (%d) smaller than raw CPIO (%d)", len(encoded), len(rawCPIO))
	}
	decoded, err := DecodeRamdiskEntries(encoded)
	if err != nil {
		t.Fatalf("DecodeRamdiskEntries(lz4_legacy) failed: %v", err)
	}
	if len(decoded) != len(entries) {
		t.Fatalf("decoded count mismatch: got %d, want %d", len(decoded), len(entries))
	}
	for i := range entries {
		if decoded[i].Name != entries[i].Name || !bytes.Equal(decoded[i].Data, entries[i].Data) {
			t.Fatalf("entry %d mismatch: got %+v, want %+v", i, decoded[i].Name, entries[i].Name)
		}
	}
}

func TestBootUnpackEditAndRepackRoundTrip(t *testing.T) {
	root := t.TempDir()
	origKernel := append([]byte("ARM64KERNEL\x00"), []byte("Linux version 6.1.99-android15-test #1 SMP\x00")...)
	origBoot := &ParsedBoot{
		Info: BootInfo{
			HeaderVersion: 3,
			PageSize:      4096,
			Cmdline:       "androidboot.console=ttyMSM0",
		},
		RawOSVersion: packOSVersion(15, 0, 0, 2026, 8),
		Kernel:       origKernel,
		Ramdisk:      makeTestRamdisk(t, "gzip"),
	}
	raw, err := origBoot.Build(512 << 10)
	if err != nil {
		t.Fatalf("origBoot.Build failed: %v", err)
	}
	srcPath := filepath.Join(root, "boot.img")
	if err := os.WriteFile(srcPath, raw, 0o644); err != nil {
		t.Fatal(err)
	}

	workDir := filepath.Join(root, "Boot解包 测试")
	unpacked, err := UnpackToDir(srcPath, workDir)
	if err != nil {
		t.Fatalf("UnpackToDir failed: %v", err)
	}
	if !unpacked.Meta.RamdiskExtracted || unpacked.Meta.RamdiskEntryCount != 2 {
		t.Fatalf("unexpected unpacked meta: %+v", unpacked.Meta)
	}

	// Edit existing ramdisk file and add a new script.
	fstabPath := filepath.Join(unpacked.RamdiskDir, "fstab.default")
	if err := os.WriteFile(fstabPath, []byte("/dev/block/by-name/system /system erofs ro\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(unpacked.RamdiskDir, "init.omni.sh"), []byte("#!/system/bin/sh\necho ok\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	outPath := filepath.Join(root, "out", "boot-repacked.img")
	repacked, err := RepackFromDir(RepackDirRequest{
		WorkDir:         workDir,
		OutputPath:      outPath,
		CmdlineOverride: "androidboot.console=ttyMSM0 androidboot.selinux=permissive",
		RamdiskFormat:   "lz4_legacy",
		PadToOriginal:   true,
	})
	if err != nil {
		t.Fatalf("RepackFromDir failed: %v", err)
	}
	if repacked.ImageBytes != 512<<10 || repacked.RamdiskFormat != "lz4_legacy" || repacked.RamdiskEntries != 3 {
		t.Fatalf("unexpected repack result: %+v", repacked)
	}
	if !strings.Contains(repacked.Cmdline, "selinux=permissive") {
		t.Fatalf("cmdline override not applied: %q", repacked.Cmdline)
	}

	reParsed, err := ParseFile(outPath)
	if err != nil {
		t.Fatalf("re-parse repacked boot failed: %v", err)
	}
	entries, err := DecodeRamdiskEntries(reParsed.Ramdisk)
	if err != nil {
		t.Fatalf("DecodeRamdiskEntries failed: %v", err)
	}
	fstab, okFstab := findCPIOEntry(entries, "fstab.default")
	script, okScript := findCPIOEntry(entries, "init.omni.sh")
	if !okFstab || !strings.Contains(string(fstab.Data), "erofs") {
		t.Fatalf("edited fstab not preserved: ok=%v data=%q", okFstab, string(fstab.Data))
	}
	if !okScript || (script.Mode&0o777) != 0o755 {
		t.Fatalf("added script not preserved with 0755 perms: ok=%v mode=%o", okScript, script.Mode)
	}
}
