package bootimg

import (
	"bytes"
	"encoding/binary"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func buildTestRamdisk(t *testing.T, entries []CPIOEntry, format string) []byte {
	t.Helper()
	b, err := EncodeRamdiskEntries(entries, format)
	if err != nil {
		t.Fatalf("EncodeRamdiskEntries(%s): %v", format, err)
	}
	return b
}

func TestVendorBootV3UnpackRepack(t *testing.T) {
	tmp := t.TempDir()

	rdBytes := buildTestRamdisk(t, []CPIOEntry{
		{Name: "first_stage_ramdisk", Mode: cpioModeDir | 0o755},
		{Name: "first_stage_ramdisk/fstab.default", Mode: cpioModeReg | 0o644, Data: []byte("system /system erofs ro wait,avb=vbmeta_system,logical\n")},
	}, "gzip")

	pv := &ParsedVendorBoot{
		Info: VendorBootInfo{
			HeaderVersion: 3,
			PageSize:      4096,
			KernelAddr:    0x00008000,
			RamdiskAddr:   0x01000000,
			TagsAddr:      0x00000100,
			Name:          "test_v3",
			Cmdline:       "androidboot.hardware=qcom",
			DTBAddr:       0x01F00000,
		},
		VendorRamdisk: rdBytes,
		DTB:           []byte{0xD0, 0x0D, 0xFE, 0xED, 0x00, 0x00, 0x00, 0x20},
	}

	rawImg, err := pv.Build(0)
	if err != nil {
		t.Fatalf("Build v3 vendor_boot: %v", err)
	}
	srcPath := filepath.Join(tmp, "vendor_boot_v3.img")
	if err := os.WriteFile(srcPath, rawImg, 0o644); err != nil {
		t.Fatalf("write v3 img: %v", err)
	}
	if !IsVendorBoot(srcPath) {
		t.Fatal("IsVendorBoot returned false for valid v3 vendor_boot")
	}

	workDir := filepath.Join(tmp, "unpack_v3")
	uRes, err := UnpackVendorBootToDir(srcPath, workDir)
	if err != nil {
		t.Fatalf("UnpackVendorBootToDir v3: %v", err)
	}
	if uRes.Info.HeaderVersion != 3 || uRes.DTBPath == "" || uRes.RamdiskDir == "" {
		t.Fatalf("unexpected v3 unpack result: %+v", uRes)
	}

	// Patch fstab inside unpacked v3 ramdisk.
	patchRes, err := PatchFstabFile(uRes.RamdiskDir, "first_stage_ramdisk/fstab.default", FstabPatchOptions{
		DisableAVB:    true,
		ConvertFsFrom: "erofs",
		ConvertFsTo:   "ext4",
	})
	if err != nil {
		t.Fatalf("PatchFstabFile v3: %v", err)
	}
	if patchRes.ChangedLines != 1 || patchRes.BackupPath == "" {
		t.Fatalf("unexpected patch result: %+v", patchRes)
	}

	outDir := filepath.Join(tmp, "repack_v3")
	rRes, err := RepackVendorBootFromDir(workDir, outDir, VendorBootRepackOptions{
		OutputName:      "vendor_boot_v3_patched.img",
		CmdlineOverride: "androidboot.hardware=qcom androidboot.selinux=permissive",
	})
	if err != nil {
		t.Fatalf("RepackVendorBootFromDir v3: %v", err)
	}
	if rRes.HeaderVersion != 3 || !strings.Contains(rRes.Cmdline, "selinux=permissive") {
		t.Fatalf("unexpected v3 repack result: %+v", rRes)
	}

	rb, err := ParseVendorBootFile(rRes.ImagePath)
	if err != nil {
		t.Fatalf("readback ParseVendorBootFile v3: %v", err)
	}
	if !bytes.Equal(rb.DTB, pv.DTB) {
		t.Fatal("DTB mismatch after v3 repack")
	}
	entries, err := DecodeRamdiskEntries(rb.VendorRamdisk)
	if err != nil {
		t.Fatalf("DecodeRamdiskEntries after v3 repack: %v", err)
	}
	var gotFstab string
	for _, e := range entries {
		if strings.HasSuffix(e.Name, ".bak") {
			t.Fatalf(".bak file should not be packed into ramdisk: %s", e.Name)
		}
		if e.Name == "first_stage_ramdisk/fstab.default" {
			gotFstab = string(e.Data)
		}
	}
	if !strings.Contains(gotFstab, "ext4") || strings.Contains(gotFstab, "avb=") {
		t.Fatalf("patched fstab not reflected in repacked v3 ramdisk: %q", gotFstab)
	}
}

func TestVendorBootV4MultiRamdiskFstabAndBootconfigRoundtrip(t *testing.T) {
	tmp := t.TempDir()

	fstabContent := `# Android qcom fstab
system   /system   erofs   ro,barrier=1   wait,slotselect,avb=vbmeta_system,logical,first_stage_mount
vendor   /vendor   erofs   ro             wait,slotselect,avb,logical,first_stage_mount
/dev/block/by-name/userdata /data f2fs noatime,nosuid,nodev latemount,wait,fileencryption=aes-256-xts:aes-256-cts:v2,metadata_encryption=aes-256-xts,quota
/dev/block/by-name/cache    /cache ext4 ro,errors=panic wait,avb_keys=/avb/q.avbpubkey
`
	frag0 := buildTestRamdisk(t, []CPIOEntry{
		{Name: "first_stage_ramdisk", Mode: cpioModeDir | 0o755},
		{Name: "first_stage_ramdisk/fstab.qcom", Mode: cpioModeReg | 0o644, Data: []byte(fstabContent)},
	}, "lz4_legacy")

	frag1 := buildTestRamdisk(t, []CPIOEntry{
		{Name: "lib", Mode: cpioModeDir | 0o755},
		{Name: "lib/modules", Mode: cpioModeDir | 0o755},
		{Name: "lib/modules/sample.ko", Mode: cpioModeReg | 0o644, Data: []byte("ELF_DLKM_MODULE")},
	}, "gzip")

	pv := &ParsedVendorBoot{
		Info: VendorBootInfo{
			HeaderVersion: 4,
			PageSize:      4096,
			KernelAddr:    0x00008000,
			RamdiskAddr:   0x01000000,
			TagsAddr:      0x00000100,
			Name:          "qcom_v4",
			Cmdline:       "console=ttyMSM0,115200n8",
			DTBAddr:       0x01F00000,
		},
		Fragments: [][]byte{frag0, frag1},
		VendorRamdiskTable: []VendorRamdiskEntryInfo{
			{Name: "platform", Type: VendorRamdiskTypePlatform, BoardID: [16]uint32{1, 2, 3}},
			{Name: "dlkm", Type: VendorRamdiskTypeDLKM, BoardID: [16]uint32{4, 5, 6}},
		},
		DTB:        []byte{0xD0, 0x0D, 0xFE, 0xED, 0xAA, 0xBB, 0xCC, 0xDD},
		Bootconfig: []byte("androidboot.hardware=qcom\nandroidboot.boot_devices=soc/1d84000.ufshc\n"),
	}

	rawImg, err := pv.Build(0)
	if err != nil {
		t.Fatalf("Build v4 vendor_boot: %v", err)
	}
	srcPath := filepath.Join(tmp, "vendor_boot_v4.img")
	if err := os.WriteFile(srcPath, rawImg, 0o644); err != nil {
		t.Fatalf("write v4 img: %v", err)
	}

	workDir := filepath.Join(tmp, "unpack_v4")
	uRes, err := UnpackVendorBootToDir(srcPath, workDir)
	if err != nil {
		t.Fatalf("UnpackVendorBootToDir v4: %v", err)
	}
	if uRes.Info.HeaderVersion != 4 || len(uRes.Fragments) != 2 || uRes.BootconfigPath == "" {
		t.Fatalf("unexpected v4 unpack result: %+v", uRes)
	}

	// Scan for fstab files inside unpacked vendor_ramdisk tree.
	fstabs, err := ScanFstabFiles(uRes.RamdiskDir)
	if err != nil {
		t.Fatalf("ScanFstabFiles: %v", err)
	}
	if len(fstabs) != 1 {
		t.Fatalf("expected 1 fstab file, got %d: %+v", len(fstabs), fstabs)
	}
	if fstabs[0].AVBCount != 3 || fstabs[0].EncryptionCount != 1 || fstabs[0].ErofsCount != 2 || fstabs[0].Ext4Count != 1 {
		t.Fatalf("unexpected fstab scan stats: %+v", fstabs[0])
	}

	// Patch fstab.qcom: disable AVB + disable encryption + erofs -> ext4.
	pRes, err := PatchFstabFile(uRes.RamdiskDir, fstabs[0].RelPath, FstabPatchOptions{
		DisableAVB:        true,
		DisableEncryption: true,
		ConvertFsFrom:     "erofs",
		ConvertFsTo:       "ext4",
	})
	if err != nil {
		t.Fatalf("PatchFstabFile: %v", err)
	}
	if pRes.ChangedLines != 4 {
		t.Fatalf("expected 4 changed lines, got %d (diff=%v)", pRes.ChangedLines, pRes.DiffPreview)
	}
	for _, e := range pRes.UpdatedEntries {
		if e.HasAVB || e.HasEncryption {
			t.Fatalf("AVB or encryption still present after patch: %+v", e)
		}
		if e.FsType == "erofs" {
			t.Fatalf("erofs still present after erofs->ext4 conversion: %+v", e)
		}
	}

	// Also verify ext4 -> erofs strips errors=panic on a standalone fstab test.
	ext4Dir := filepath.Join(tmp, "ext4_test")
	_ = os.MkdirAll(ext4Dir, 0o755)
	_ = os.WriteFile(filepath.Join(ext4Dir, "fstab.test"), []byte("system /system ext4 rw,errors=panic,barrier=1 wait,avb\n"), 0o644)
	eRes, err := PatchFstabFile(ext4Dir, "fstab.test", FstabPatchOptions{ConvertFsFrom: "ext4", ConvertFsTo: "erofs"})
	if err != nil {
		t.Fatalf("ext4->erofs patch failed: %v", err)
	}
	if len(eRes.UpdatedEntries) != 1 || eRes.UpdatedEntries[0].FsType != "erofs" ||
		strings.Contains(eRes.UpdatedEntries[0].MountFlags, "errors=panic") ||
		!strings.Contains(eRes.UpdatedEntries[0].MountFlags, "ro") {
		t.Fatalf("unexpected ext4->erofs result: %+v", eRes.UpdatedEntries)
	}

	// Edit bootconfig.txt before repacking.
	newBC := "androidboot.hardware=qcom\nandroidboot.force_normal_boot=1\n"
	if err := os.WriteFile(uRes.BootconfigPath, []byte(newBC), 0o644); err != nil {
		t.Fatalf("edit bootconfig.txt: %v", err)
	}

	outDir := filepath.Join(tmp, "repack_v4")
	rRes, err := RepackVendorBootFromDir(workDir, outDir, VendorBootRepackOptions{
		OutputName: "vendor_boot_v4_patched.img",
	})
	if err != nil {
		t.Fatalf("RepackVendorBootFromDir v4: %v", err)
	}
	if rRes.HeaderVersion != 4 || rRes.FragmentCount != 2 || rRes.Bootconfig != newBC {
		t.Fatalf("unexpected v4 repack result: %+v", rRes)
	}

	// Readback verify the repacked v4 image.
	rb, err := ParseVendorBootFile(rRes.ImagePath)
	if err != nil {
		t.Fatalf("ParseVendorBootFile readback: %v", err)
	}
	if len(rb.Fragments) != 2 || rb.VendorRamdiskTable[0].Name != "platform" || rb.VendorRamdiskTable[1].Name != "dlkm" {
		t.Fatalf("v4 fragments table mismatch: %+v", rb.VendorRamdiskTable)
	}
	if rb.VendorRamdiskTable[0].BoardID[0] != 1 || rb.VendorRamdiskTable[1].BoardID[2] != 6 {
		t.Fatalf("v4 board_id not preserved: %+v", rb.VendorRamdiskTable)
	}
	if rb.Info.Bootconfig != newBC {
		t.Fatalf("v4 bootconfig mismatch: got=%q want=%q", rb.Info.Bootconfig, newBC)
	}

	f0Entries, err := DecodeRamdiskEntries(rb.Fragments[0])
	if err != nil {
		t.Fatalf("decode fragment 0: %v", err)
	}
	var patchedFstab string
	for _, e := range f0Entries {
		if e.Name == "first_stage_ramdisk/fstab.qcom" {
			patchedFstab = string(e.Data)
		}
	}
	if strings.Contains(patchedFstab, "avb") || strings.Contains(patchedFstab, "fileencryption=") || strings.Contains(patchedFstab, "erofs") {
		t.Fatalf("repacked fragment 0 fstab still contains stripped flags or erofs:\n%s", patchedFstab)
	}

	f1Entries, err := DecodeRamdiskEntries(rb.Fragments[1])
	if err != nil {
		t.Fatalf("decode fragment 1: %v", err)
	}
	foundMod := false
	for _, e := range f1Entries {
		if e.Name == "lib/modules/sample.ko" && string(e.Data) == "ELF_DLKM_MODULE" {
			foundMod = true
		}
	}
	if !foundMod {
		t.Fatal("dlkm fragment content lost after v4 repack")
	}
}

func TestVendorBootPathTraversalAndOverflowRejected(t *testing.T) {
	tmp := t.TempDir()
	secretPath := filepath.Join(tmp, "secret.bin")
	if err := os.WriteFile(secretPath, []byte("TOP_SECRET"), 0o644); err != nil {
		t.Fatal(err)
	}

	workDir := filepath.Join(tmp, "work")
	if err := os.MkdirAll(workDir, 0o755); err != nil {
		t.Fatal(err)
	}
	tampered := VendorBootMeta{
		SchemaVersion: 1,
		Info: VendorBootInfo{
			HeaderVersion: 4,
			PageSize:      4096,
		},
		Fragments: []VendorRamdiskEntryInfo{
			{
				Index:   0,
				Name:    "evil",
				RawFile: "../secret.bin",
			},
		},
	}
	rawMeta, _ := json.Marshal(tampered)
	if err := os.WriteFile(filepath.Join(workDir, VendorBootMetaFileName), rawMeta, 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := RepackVendorBootFromDir(workDir, filepath.Join(tmp, "out"), VendorBootRepackOptions{}); err == nil {
		t.Fatal("expected tampered vendor-boot-meta.json path traversal to be rejected")
	}

	// Crafted header with uint32-overflowing VendorRamdiskSize must fail cleanly without wrapping cur.
	hdr := make([]byte, 8192)
	copy(hdr[0:8], []byte(VendorBootMagic))
	binary.LittleEndian.PutUint32(hdr[8:12], 3)
	binary.LittleEndian.PutUint32(hdr[12:16], 4096)
	binary.LittleEndian.PutUint32(hdr[24:28], 0xFFFFF000) // wraps uint32 if added naively
	binary.LittleEndian.PutUint32(hdr[2096:2100], VendorBootV3HeaderSize)
	binary.LittleEndian.PutUint32(hdr[2100:2104], 16)
	if _, err := ParseVendorBootBytes(hdr, "crafted.img"); err == nil {
		t.Fatal("expected uint32-overflowing vendor_boot header to fail")
	}
}
