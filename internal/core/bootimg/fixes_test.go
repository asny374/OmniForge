package bootimg

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"omniforge/internal/core/apperr"
)

func TestInjectRootOutputNameValidationAndSameFileGuard(t *testing.T) {
	ctx := context.Background()
	root := t.TempDir()

	boot := &ParsedBoot{
		Info:    BootInfo{HeaderVersion: 4, PageSize: 4096},
		Ramdisk: makeTestRamdisk(t, "gzip"),
	}
	raw, err := boot.Build(128 << 10)
	if err != nil {
		t.Fatal(err)
	}
	inPath := filepath.Join(root, "init_boot.img")
	if err := os.WriteFile(inPath, raw, 0o644); err != nil {
		t.Fatal(err)
	}
	magiskAPK := filepath.Join(root, "Magisk.apk")
	makeTestMagiskAPK(t, magiskAPK)

	badNames := []string{
		"../escape.img",
		"sub/boot.img",
		`sub\boot.img`,
		"C:boot.img",
		"CON",
		"NUL.img",
		"PRN.bin",
		"AUX",
		"COM1",
		"LPT9.img",
		"foo..bar.img",
	}
	for _, name := range badNames {
		_, err := InjectRoot(ctx, RootInjectRequest{
			Provider:       ProviderMagisk,
			InputImagePath: inPath,
			PayloadPath:    magiskAPK,
			OutputDir:      filepath.Join(root, "out"),
			OutputName:     name,
		}, nil)
		if err == nil {
			t.Fatalf("expected error for invalid OutputName %q", name)
		}
		if pub := apperr.ToPublic(err); pub.Code != apperr.CodeInvalidPath {
			t.Fatalf("expected CodeInvalidPath for %q, got %+v", name, pub)
		}
	}

	// Attempting to overwrite InputImagePath in place must be rejected with CodeInvalidPath.
	_, err = InjectRoot(ctx, RootInjectRequest{
		Provider:       ProviderMagisk,
		InputImagePath: inPath,
		PayloadPath:    magiskAPK,
		OutputDir:      root,
		OutputName:     "init_boot.img",
	}, nil)
	if err == nil || apperr.ToPublic(err).Code != apperr.CodeInvalidPath {
		t.Fatalf("expected CodeInvalidPath when OutputPath == InputImagePath, got %v", err)
	}
	after, err := os.ReadFile(inPath)
	if err != nil || !bytes.Equal(after, raw) {
		t.Fatalf("source image was modified")
	}
}

func TestLoadMagiskPayloadRejectsOversizedEntry(t *testing.T) {
	root := t.TempDir()
	zipPath := filepath.Join(root, "oversized_magisk.apk")
	f, err := os.Create(zipPath)
	if err != nil {
		t.Fatal(err)
	}
	zw := zip.NewWriter(f)
	w, err := zw.Create("lib/arm64-v8a/libmagiskinit.so")
	if err != nil {
		t.Fatal(err)
	}
	// Write 33 MiB of zeros (compresses to ~33 KiB in ZIP, exceeds 32 MiB cap).
	chunk := make([]byte, 1<<20)
	for i := 0; i < 33; i++ {
		if _, err := w.Write(chunk); err != nil {
			t.Fatal(err)
		}
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}

	_, _, _, _, _, err = loadMagiskPayload(zipPath)
	if err == nil {
		t.Fatalf("expected error for >32 MiB magiskinit entry")
	}
	if pub := apperr.ToPublic(err); pub.Code != apperr.CodeCorruptedInput {
		t.Fatalf("expected CodeCorruptedInput, got %+v", pub)
	}
}

func TestCPIOInoNlinkRdevHardlinksAndConcatenatedInitramfs(t *testing.T) {
	payload := []byte("TOYBOX-SHARED-BINARY-PAYLOAD")
	entries := []CPIOEntry{
		{Name: "dev", Mode: cpioModeDir | 0o755, Ino: 10, Nlink: 2},
		{Name: "dev/null", Mode: 0o020666, Ino: 11, Nlink: 1, RdevMajor: 1, RdevMinor: 3},
		{Name: "bin/toybox", Mode: cpioModeReg | 0o755, Ino: 77, Nlink: 2, Data: payload},
		{Name: "bin/sh", Mode: cpioModeReg | 0o755, Ino: 77, Nlink: 2, Data: payload},
	}
	raw1 := BuildNewcCPIO(entries)

	// Verify wire format: first hardlink (bin/toybox) has filesize 0, second (bin/sh) has payload.
	if bytes.Count(raw1, payload) != 1 {
		t.Fatalf("expected hardlink payload written once on wire, found %d times", bytes.Count(raw1, payload))
	}

	parsed1, err := ParseNewcCPIO(raw1)
	if err != nil {
		t.Fatalf("ParseNewcCPIO failed: %v", err)
	}
	devNull, ok := findCPIOEntry(parsed1, "dev/null")
	if !ok || devNull.RdevMajor != 1 || devNull.RdevMinor != 3 {
		t.Fatalf("dev/null rdev not preserved: %+v", devNull)
	}
	tb, ok1 := findCPIOEntry(parsed1, "bin/toybox")
	sh, ok2 := findCPIOEntry(parsed1, "bin/sh")
	if !ok1 || !ok2 || !bytes.Equal(tb.Data, payload) || !bytes.Equal(sh.Data, payload) {
		t.Fatalf("hardlink payloads lost: tb=%q sh=%q", string(tb.Data), string(sh.Data))
	}
	if tb.Ino != 77 || sh.Ino != 77 || tb.Nlink != 2 || sh.Nlink != 2 {
		t.Fatalf("hardlink ino/nlink not preserved: tb=%+v sh=%+v", tb, sh)
	}

	// Concatenated multi-archive initramfs (with zero padding between archives and colliding inode numbers).
	raw2 := BuildNewcCPIO([]CPIOEntry{
		{Name: "etc/second.conf", Mode: cpioModeReg | 0o644, Ino: 77, Nlink: 1, Data: []byte("second-archive")},
	})
	combined := append(append(append([]byte(nil), raw1...), make([]byte, 16)...), raw2...)
	parsedCombined, err := ParseNewcCPIO(combined)
	if err != nil {
		t.Fatalf("ParseNewcCPIO concatenated failed: %v", err)
	}
	if len(parsedCombined) != 5 {
		t.Fatalf("expected 5 entries across 2 archives, got %d", len(parsedCombined))
	}
	sec, ok := findCPIOEntry(parsedCombined, "etc/second.conf")
	if !ok || string(sec.Data) != "second-archive" {
		t.Fatalf("second archive entry missing or corrupted: %+v", sec)
	}
	if sec.Ino == 77 {
		t.Fatalf("expected cross-archive colliding inode to be remapped, still 77")
	}
}

func TestDecodeRamdiskEntriesSizeLimits(t *testing.T) {
	origLimit := maxRamdiskDecodeBytes
	maxRamdiskDecodeBytes = 4096
	t.Cleanup(func() { maxRamdiskDecodeBytes = origLimit })

	bigEntries := []CPIOEntry{
		{Name: "init", Mode: cpioModeReg | 0o755, Data: bytes.Repeat([]byte("A"), 16384)},
	}
	for _, format := range []string{"gzip", "lz4_frame"} {
		encoded, err := EncodeRamdiskEntries(bigEntries, format)
		if err != nil {
			t.Fatalf("EncodeRamdiskEntries(%s) failed: %v", format, err)
		}
		_, err = DecodeRamdiskEntries(encoded)
		if err == nil {
			t.Fatalf("expected DecodeRamdiskEntries(%s) to fail when exceeding limit", format)
		}
		if pub := apperr.ToPublic(err); pub.Code != apperr.CodeCorruptedInput {
			t.Fatalf("expected CodeCorruptedInput for %s limit overflow, got %+v", format, pub)
		}
	}
}

func TestBootImgV1V2RecoveryDTBOOffsetCmdlineBoundaryAndPageSize(t *testing.T) {
	// 1. Dynamic recovery_dtbo_offset calculation & cmdline crossing 511/512 boundary without space injection.
	longPrefix := strings.Repeat("a", 500)
	crossingToken := "androidboot.veritymode=enforcing"
	longCmdline := longPrefix + " " + crossingToken + " quiet"

	v2 := &ParsedBoot{
		Info: BootInfo{
			HeaderVersion: 2,
			PageSize:      4096,
			Cmdline:       longCmdline,
		},
		RecoveryDTBOOffset: 0xDEADBEEF, // stale value must be ignored
		Kernel:             bytes.Repeat([]byte{0x11}, 5000),
		Ramdisk:            makeTestRamdisk(t, "cpio_raw"),
		Second:             bytes.Repeat([]byte{0x22}, 100),
		RecoveryDTBO:       []byte("DTBO-PAYLOAD"),
		DTB:                []byte("DTB-PAYLOAD"),
	}
	raw, err := v2.Build(0)
	if err != nil {
		t.Fatalf("v2.Build failed: %v", err)
	}
	parsed, err := ParseBytes(raw, "v2.img")
	if err != nil {
		t.Fatalf("ParseBytes failed: %v", err)
	}
	wantDTBOOff := uint64(4096) +
		uint64(alignPage(uint32(len(v2.Kernel)), 4096)) +
		uint64(alignPage(uint32(len(v2.Ramdisk)), 4096)) +
		uint64(alignPage(uint32(len(v2.Second)), 4096))
	if parsed.RecoveryDTBOOffset != wantDTBOOff {
		t.Fatalf("recovery_dtbo_offset mismatch: got %d, want %d", parsed.RecoveryDTBOOffset, wantDTBOOff)
	}
	if parsed.Info.Cmdline != longCmdline {
		t.Fatalf("cmdline corrupted across 511/512 boundary:\ngot:  %q\nwant: %q", parsed.Info.Cmdline, longCmdline)
	}

	// Empty RecoveryDTBO must write offset 0 even when stale offset was non-zero.
	v2.RecoveryDTBO = nil
	v2.RecoveryDTBOOffset = 0x12345678
	rawNoDTBO, err := v2.Build(0)
	if err != nil {
		t.Fatalf("v2.Build(no dtbo) failed: %v", err)
	}
	parsedNoDTBO, err := ParseBytes(rawNoDTBO, "v2_nodtbo.img")
	if err != nil {
		t.Fatal(err)
	}
	if parsedNoDTBO.RecoveryDTBOOffset != 0 {
		t.Fatalf("expected recovery_dtbo_offset=0 when empty, got %d", parsedNoDTBO.RecoveryDTBOOffset)
	}

	// Invalid page sizes for v0-v2 must fail cleanly without panicking.
	for _, badPage := range []uint32{512, 1024, 3000, 131072} {
		bad := &ParsedBoot{Info: BootInfo{HeaderVersion: 2, PageSize: badPage}}
		if _, err := bad.Build(0); err == nil {
			t.Fatalf("expected Build to reject invalid page size %d", badPage)
		}
	}
}

func TestUnpackAndRepackPathValidationAndV4SignatureStripping(t *testing.T) {
	root := t.TempDir()

	// 1. Valid filename containing ".." (foo..bar) must NOT be skipped during UnpackToDir.
	rdWithDots, err := EncodeRamdiskEntries([]CPIOEntry{
		{Name: "init", Mode: cpioModeReg | 0o755, Data: []byte("init")},
		{Name: "etc", Mode: cpioModeDir | 0o755},
		{Name: "etc/foo..bar", Mode: cpioModeReg | 0o644, Data: []byte("dots-ok")},
	}, "cpio_raw")
	if err != nil {
		t.Fatal(err)
	}
	v4 := &ParsedBoot{
		Info:          BootInfo{HeaderVersion: 4, PageSize: 4096, Cmdline: "console=tty0"},
		Kernel:        []byte("KERNEL-V4"),
		Ramdisk:       rdWithDots,
		BootSignature: []byte("AVB-V4-BOOT-SIG"),
	}
	v4Raw, err := v4.Build(0)
	if err != nil {
		t.Fatal(err)
	}
	v4Path := filepath.Join(root, "boot_v4.img")
	if err := os.WriteFile(v4Path, v4Raw, 0o644); err != nil {
		t.Fatal(err)
	}

	workDir := filepath.Join(root, "work_v4")
	unpacked, err := UnpackToDir(v4Path, workDir)
	if err != nil {
		t.Fatalf("UnpackToDir failed: %v", err)
	}
	if data, err := os.ReadFile(filepath.Join(unpacked.RamdiskDir, "etc", "foo..bar")); err != nil || string(data) != "dots-ok" {
		t.Fatalf("valid filename foo..bar was not extracted: %q err=%v", string(data), err)
	}

	// Unmodified v4 repack preserves BootSignature.
	sameOut := filepath.Join(root, "repack_same.img")
	if _, err := RepackFromDir(RepackDirRequest{WorkDir: workDir, OutputPath: sameOut}); err != nil {
		t.Fatalf("unmodified RepackFromDir failed: %v", err)
	}
	reSame, err := ParseFile(sameOut)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(reSame.BootSignature, []byte("AVB-V4-BOOT-SIG")) {
		t.Fatalf("expected unmodified v4 repack to preserve boot_signature, got %q", string(reSame.BootSignature))
	}

	// Modified v4 repack (cmdline changed) MUST strip stale BootSignature.
	modOut := filepath.Join(root, "repack_mod.img")
	modRes, err := RepackFromDir(RepackDirRequest{
		WorkDir:         workDir,
		OutputPath:      modOut,
		CmdlineOverride: "console=tty0 androidboot.selinux=permissive",
	})
	if err != nil {
		t.Fatalf("modified RepackFromDir failed: %v", err)
	}
	reMod, err := ParseFile(modOut)
	if err != nil {
		t.Fatal(err)
	}
	if len(reMod.BootSignature) != 0 {
		t.Fatalf("expected stale v4 boot_signature stripped on modified repack, got %d bytes", len(reMod.BootSignature))
	}
	if len(modRes.Warnings) == 0 {
		t.Fatalf("expected warning about stripped v4 boot_signature")
	}

	// 2. Crafted ramdisk-manifest.json escaping rdDir must be rejected by collectRamdiskEntriesFromDir.
	evilManifest, _ := json.Marshal([]RamdiskManifestEntry{
		{Name: "a/../../outside.txt", Kind: "file", Mode: cpioModeReg | 0o644},
	})
	if err := os.WriteFile(filepath.Join(workDir, RamdiskManifestName), evilManifest, 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := collectRamdiskEntriesFromDir(workDir); err == nil {
		t.Fatalf("expected collectRamdiskEntriesFromDir to reject escaping manifest path")
	} else if pub := apperr.ToPublic(err); pub.Code != apperr.CodeInvalidPath {
		t.Fatalf("expected CodeInvalidPath, got %+v", pub)
	}

	// 3. Traversal / Windows reserved names inside CPIO must be rejected by UnpackToDir.
	for _, badEntry := range []string{"../evil", "dir/CON", "C:/evil"} {
		badRD, _ := EncodeRamdiskEntries([]CPIOEntry{
			{Name: badEntry, Mode: cpioModeReg | 0o644, Data: []byte("x")},
		}, "cpio_raw")
		badBoot := &ParsedBoot{Info: BootInfo{HeaderVersion: 3, PageSize: 4096}, Ramdisk: badRD}
		badRaw, _ := badBoot.Build(0)
		badPath := filepath.Join(root, "bad.img")
		_ = os.WriteFile(badPath, badRaw, 0o644)
		if _, err := UnpackToDir(badPath, filepath.Join(root, "bad_out_"+strings.ReplaceAll(strings.ReplaceAll(badEntry, "/", "_"), ":", "_"))); err == nil {
			t.Fatalf("expected UnpackToDir to reject malicious CPIO path %q", badEntry)
		}
	}
}
