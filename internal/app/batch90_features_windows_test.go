//go:build windows

package app

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	"encoding/binary"
	"encoding/hex"
	"encoding/pem"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
	"unicode/utf16"

	"omniforge/internal/core/apperr"
	"omniforge/internal/core/avb"
	"omniforge/internal/core/bootimg"
	"omniforge/internal/core/devicelog"
	"omniforge/internal/core/f2fs"
	"omniforge/internal/core/fsctx"
	"omniforge/internal/core/payload"
	"omniforge/internal/core/sdat"
	"omniforge/internal/core/sysmodule"
	"omniforge/internal/core/taskqueue"
)

func buildTestVendorBootV4(t *testing.T, fstabContent string) []byte {
	t.Helper()
	cpioRaw := bootimg.BuildNewcCPIO([]bootimg.CPIOEntry{
		{Name: "first_stage_ramdisk", Mode: 0o040755},
		{Name: "first_stage_ramdisk/fstab.qcom", Mode: 0o100644, Data: []byte(fstabContent)},
	})
	rdBytes, err := bootimg.EncodeRamdiskEntries([]bootimg.CPIOEntry{
		{Name: "first_stage_ramdisk", Mode: 0o040755},
		{Name: "first_stage_ramdisk/fstab.qcom", Mode: 0o100644, Data: []byte(fstabContent)},
	}, "gzip")
	if err != nil {
		t.Fatalf("encode ramdisk: %v (raw=%d)", err, len(cpioRaw))
	}
	pv := &bootimg.ParsedVendorBoot{
		Info: bootimg.VendorBootInfo{
			HeaderVersion: 4,
			PageSize:      4096,
			Name:          "testboard",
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
		Bootconfig: []byte("androidboot.hardware=qcom\nandroidboot.force_normal_boot=1\n"),
	}
	raw, err := pv.Build(0)
	if err != nil {
		t.Fatalf("build vendor_boot v4: %v", err)
	}
	return raw
}

func buildTestBootV4(t *testing.T) []byte {
	t.Helper()
	rdBytes, err := bootimg.EncodeRamdiskEntries([]bootimg.CPIOEntry{
		{Name: "init", Mode: 0o100755, Data: []byte("#!/bin/sh\n")},
	}, "gzip")
	if err != nil {
		t.Fatalf("encode boot ramdisk: %v", err)
	}
	pb := &bootimg.ParsedBoot{
		Info: bootimg.BootInfo{
			HeaderVersion: 4,
			PageSize:      4096,
			Cmdline:       "buildvariant=user",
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

func buildTestF2FSImage(t *testing.T, inlineText string) []byte {
	t.Helper()
	const (
		blkSize         = 4096
		logBlocksPerSeg = 4
		blocksPerSeg    = 1 << logBlocksPerSeg
		totalBlocks     = 144
		cpBlkAddr       = 16
		sitBlkAddr      = 48
		natBlkAddr      = 64
		ssaBlkAddr      = 96
		mainBlkAddr     = 112
		sizeOfDirEntry  = 11
		f2fsSlotLen     = 8
	)
	img := make([]byte, totalBlocks*blkSize)
	blkAt := func(blk uint32) []byte {
		off := int(blk) * blkSize
		return img[off : off+blkSize]
	}
	setBit := func(bm []byte, nr uint32) {
		bm[nr>>3] |= byte(1 << (nr & 7))
	}

	sb := img[1024 : 1024+3072]
	binary.LittleEndian.PutUint32(sb[0:4], f2fs.F2FSMagic)
	binary.LittleEndian.PutUint16(sb[4:6], 1)
	binary.LittleEndian.PutUint16(sb[6:8], 16)
	binary.LittleEndian.PutUint32(sb[8:12], 9)
	binary.LittleEndian.PutUint32(sb[12:16], 3)
	binary.LittleEndian.PutUint32(sb[16:20], 12)
	binary.LittleEndian.PutUint32(sb[20:24], logBlocksPerSeg)
	binary.LittleEndian.PutUint32(sb[24:28], 1)
	binary.LittleEndian.PutUint32(sb[28:32], 1)
	binary.LittleEndian.PutUint64(sb[36:44], totalBlocks)
	binary.LittleEndian.PutUint32(sb[48:52], 8)
	binary.LittleEndian.PutUint32(sb[52:56], 2)
	binary.LittleEndian.PutUint32(sb[56:60], 1)
	binary.LittleEndian.PutUint32(sb[60:64], 2)
	binary.LittleEndian.PutUint32(sb[64:68], 1)
	binary.LittleEndian.PutUint32(sb[68:72], 2)
	binary.LittleEndian.PutUint32(sb[72:76], 16)
	binary.LittleEndian.PutUint32(sb[76:80], cpBlkAddr)
	binary.LittleEndian.PutUint32(sb[80:84], sitBlkAddr)
	binary.LittleEndian.PutUint32(sb[84:88], natBlkAddr)
	binary.LittleEndian.PutUint32(sb[88:92], ssaBlkAddr)
	binary.LittleEndian.PutUint32(sb[92:96], mainBlkAddr)
	binary.LittleEndian.PutUint32(sb[96:100], 3)
	copy(sb[108:124], []byte{1, 2, 3, 4, 5, 6, 7, 8, 9, 10, 11, 12, 13, 14, 15, 16})
	for i, u := range utf16.Encode([]rune("Batch90F2FS")) {
		binary.LittleEndian.PutUint16(sb[124+i*2:126+i*2], u)
	}

	cp1 := blkAt(cpBlkAddr)
	binary.LittleEndian.PutUint64(cp1[0:8], 5)
	binary.LittleEndian.PutUint64(cp1[16:24], 4)
	binary.LittleEndian.PutUint32(cp1[136:140], 2)
	binary.LittleEndian.PutUint64(blkAt(cpBlkAddr+1)[0:8], 5)

	natBlk := blkAt(natBlkAddr)
	putNAT := func(nid, ino, blkAddr uint32) {
		off := nid * 9
		natBlk[off] = 1
		binary.LittleEndian.PutUint32(natBlk[off+1:off+5], ino)
		binary.LittleEndian.PutUint32(natBlk[off+5:off+9], blkAddr)
	}
	putNAT(3, 3, mainBlkAddr)
	putNAT(4, 4, mainBlkAddr+1)

	root := blkAt(mainBlkAddr)
	binary.LittleEndian.PutUint16(root[0:2], 0o040755)
	root[3] = 0x04 // inline dentry
	area := root[364:4052]
	avail := len(area)
	nrInline := (avail * 8) / ((sizeOfDirEntry+f2fsSlotLen)*8 + 1)
	bmSize := (nrInline + 7) / 8
	resSize := avail - ((sizeOfDirEntry+f2fsSlotLen)*nrInline + bmSize)
	rBitmap := area[:bmSize]
	rDentries := area[bmSize+resSize : bmSize+resSize+nrInline*sizeOfDirEntry]
	rFilenames := area[bmSize+resSize+nrInline*sizeOfDirEntry : bmSize+resSize+nrInline*(sizeOfDirEntry+f2fsSlotLen)]
	binary.LittleEndian.PutUint32(rDentries[0:4], 0x11223344)
	binary.LittleEndian.PutUint32(rDentries[4:8], 4)
	name := "readme.txt"
	slots := (len(name) + f2fsSlotLen - 1) / f2fsSlotLen
	for i := 0; i < slots; i++ {
		setBit(rBitmap, uint32(i))
	}
	binary.LittleEndian.PutUint16(rDentries[8:10], uint16(len(name)))
	rDentries[10] = 1
	copy(rFilenames[0:], []byte(name))

	fIno := blkAt(mainBlkAddr + 1)
	binary.LittleEndian.PutUint16(fIno[0:2], 0o100644)
	fIno[3] = 0x02 // inline data
	binary.LittleEndian.PutUint64(fIno[16:24], uint64(len(inlineText)))
	copy(fIno[364:], []byte(inlineText))
	return img
}

func TestBatch90InspectDroppedPath(t *testing.T) {
	root := t.TempDir()
	svc, err := NewService(filepath.Join(root, "数据 drop"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { svc.Shutdown(context.Background()) })

	// 1. boot.img
	bootPath := filepath.Join(root, "boot.img")
	if err := os.WriteFile(bootPath, buildTestBootV4(t), 0o644); err != nil {
		t.Fatal(err)
	}
	res := svc.InspectDroppedPath(bootPath)
	if !res.OK || res.Data.DetectedKind != "boot_img" || len(res.Data.Actions) < 2 {
		t.Fatalf("expected boot_img, got %+v", res)
	}

	// 2. vendor_boot.img
	vbPath := filepath.Join(root, "vendor_boot.img")
	if err := os.WriteFile(vbPath, buildTestVendorBootV4(t, "/dev/block/by-name/system /system erofs ro avb\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	res = svc.InspectDroppedPath(vbPath)
	if !res.OK || res.Data.DetectedKind != "vendor_boot_img" {
		t.Fatalf("expected vendor_boot_img, got %+v", res)
	}

	// 3. sdat transfer.list
	sdatPath := filepath.Join(root, "system.transfer.list")
	if err := os.WriteFile(sdatPath, []byte("4\n1\n0\n0\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	res = svc.InspectDroppedPath(sdatPath)
	if !res.OK || res.Data.DetectedKind != "sdat_transfer" {
		t.Fatalf("expected sdat_transfer, got %+v", res)
	}

	// 4. f2fs.img
	f2fsPath := filepath.Join(root, "userdata.img")
	if err := os.WriteFile(f2fsPath, buildTestF2FSImage(t, "hello"), 0o644); err != nil {
		t.Fatal(err)
	}
	res = svc.InspectDroppedPath(f2fsPath)
	if !res.OK || res.Data.DetectedKind != "f2fs_img" {
		t.Fatalf("expected f2fs_img, got %+v", res)
	}

	// 5. payload.bin
	paySrc := filepath.Join(root, "mini.img")
	_ = os.WriteFile(paySrc, bytes.Repeat([]byte("ABCD"), 2048), 0o644)
	payOut := filepath.Join(root, "pay_out")
	builtPay, err := payload.BuildStructuralPayload(context.Background(), []string{paySrc}, payOut, 4096, nil)
	if err != nil {
		t.Fatal(err)
	}
	res = svc.InspectDroppedPath(builtPay.OutputPath)
	if !res.OK || res.Data.DetectedKind != "payload_bin" {
		t.Fatalf("expected payload_bin, got %+v", res)
	}

	// 6. vbmeta.img
	vbmetaPath := filepath.Join(root, "vbmeta.img")
	vbRaw := make([]byte, 256)
	copy(vbRaw, "AVB0")
	binary.BigEndian.PutUint32(vbRaw[4:], 1)
	_ = os.WriteFile(vbmetaPath, vbRaw, 0o644)
	res = svc.InspectDroppedPath(vbmetaPath)
	if !res.OK || res.Data.DetectedKind != "vbmeta_img" {
		t.Fatalf("expected vbmeta_img, got %+v", res)
	}

	// 7. worktree_dir
	wtDir := filepath.Join(root, "worktree")
	_ = os.MkdirAll(wtDir, 0o755)
	_ = os.WriteFile(filepath.Join(wtDir, "context.yaml"), []byte("schema_version: 1\n"), 0o644)
	res = svc.InspectDroppedPath(wtDir)
	if !res.OK || res.Data.DetectedKind != "worktree_dir" || len(res.Data.Actions) < 4 {
		t.Fatalf("expected worktree_dir, got %+v", res)
	}

	// 8. xiaomi_tgz
	tgzPath := filepath.Join(root, "polaris_images_V12.tgz")
	_ = os.WriteFile(tgzPath, []byte("fake"), 0o644)
	res = svc.InspectDroppedPath(tgzPath)
	if !res.OK || res.Data.DetectedKind != "xiaomi_tgz" {
		t.Fatalf("expected xiaomi_tgz, got %+v", res)
	}
}

func TestBatch90UniversalSysmoduleDiffAndBuild(t *testing.T) {
	root := t.TempDir()
	dataRoot := filepath.Join(root, "程序 数据")
	outRoot := filepath.Join(root, "输出 模块")
	svc, err := NewService(dataRoot)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { svc.Shutdown(context.Background()) })

	proj, err := svc.newPartitionProject(outRoot)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(proj.WorkTree, "etc"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(proj.WorkTree, "etc", "baseline.conf"), []byte("base=1\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	bundle := &fsctx.ContextBundle{
		Meta: fsctx.Metadata{
			SchemaVersion:  1,
			PartitionName:  "product",
			FilesystemType: "erofs",
			BlockSize:      4096,
			BaselineNodes:  []string{"etc/baseline.conf"},
		},
		FsConfig: map[string]fsctx.FsConfigEntry{
			"":                  {RelPath: "", UID: 0, GID: 0, Mode: 0o755},
			"etc":               {RelPath: "etc", UID: 0, GID: 0, Mode: 0o755},
			"etc/baseline.conf": {RelPath: "etc/baseline.conf", UID: 0, GID: 0, Mode: 0o644},
		},
		FileContexts: map[string]string{
			"":                  "u:object_r:system_file:s0",
			"etc":               "u:object_r:system_file:s0",
			"etc/baseline.conf": "u:object_r:system_file:s0",
		},
		Symlinks: map[string]string{},
	}
	if err := bundle.Save(proj.ContextDir); err != nil {
		t.Fatal(err)
	}
	if err := proj.register(); err != nil {
		t.Fatal(err)
	}

	// Add a new overlay file to worktree.
	if err := os.WriteFile(filepath.Join(proj.WorkTree, "etc", "custom_overlay.conf"), []byte("custom=true\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	diffResp := svc.DiffWorkTreeForModule(proj.WorkTree)
	if !diffResp.OK || diffResp.Data.AddedCount != 1 || diffResp.Data.Partition != "product" {
		t.Fatalf("DiffWorkTreeForModule unexpected: %+v", diffResp)
	}
	if len(diffResp.Data.Entries) != 1 || diffResp.Data.Entries[0].ModuleDestPath != "system/product/etc/custom_overlay.conf" {
		t.Fatalf("unexpected diff entry: %+v", diffResp.Data.Entries)
	}

	buildTask := waitImageTestTask(t, svc, svc.BuildUniversalModuleZIP(sysmodule.UniversalModuleRequest{
		WorkTree:         proj.WorkTree,
		SelectedRelPaths: []string{"etc/custom_overlay.conf"},
		PropOverrides:    []sysmodule.PropOverride{{Key: "ro.omniforge.test", Value: "1"}},
		ReplacePaths:     []string{"/system/product/app/BloatSample"},
		ModuleID:         "omniforge_wave2_test",
		ModuleName:       "Wave2 Test Module",
		OutputDir:        outRoot,
	}))
	if buildTask.Status != taskqueue.StatusSucceeded {
		t.Fatalf("BuildUniversalModuleZIP failed: %+v", buildTask.PublicError)
	}
	modRes := buildTask.ResultData.(sysmodule.UniversalModuleResult)
	if modRes.OverlayFiles != 1 || modRes.PropCount != 1 || modRes.ReplaceCount != 1 || modRes.VerifiedEntries < 5 {
		t.Fatalf("unexpected module result: %+v", modRes)
	}
	if _, err := os.Stat(modRes.ZipPath); err != nil {
		t.Fatalf("module zip missing: %v", err)
	}

	// Verify WorkspaceStorage tracks 通用模块-* and FactoryReset cleans it.
	storage := svc.ListWorkspaceStorage()
	if !storage.OK {
		t.Fatalf("ListWorkspaceStorage failed: %+v", storage.Error)
	}
	foundSysmod := false
	for _, it := range storage.Data.Items {
		if it.Kind == "sysmodule_zip" {
			foundSysmod = true
		}
	}
	if !foundSysmod {
		t.Fatalf("expected sysmodule_zip in workspace storage: %+v", storage.Data.Items)
	}
	if reset := svc.FactoryReset(factoryResetConfirmation); !reset.OK {
		t.Fatalf("FactoryReset failed: %+v", reset.Error)
	}
	if _, err := os.Stat(modRes.OutputDir); !os.IsNotExist(err) {
		t.Fatalf("expected 通用模块-* removed by FactoryReset")
	}
}

func TestBatch90VendorBootAndFstabWorkflow(t *testing.T) {
	root := t.TempDir()
	dataRoot := filepath.Join(root, "数据 vb")
	outRoot := filepath.Join(root, "输出 vb")
	svc, err := NewService(dataRoot)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { svc.Shutdown(context.Background()) })

	fstabOrig := strings.Join([]string{
		"# sample fstab",
		"/dev/block/by-name/system /system erofs ro wait,slotselect,avb=vbmeta_system",
		"/dev/block/by-name/userdata /data f2fs noatime,nosuid wait,fileencryption=aes-256-xts",
	}, "\n") + "\n"
	vbPath := filepath.Join(root, "vendor_boot.img")
	if err := os.WriteFile(vbPath, buildTestVendorBootV4(t, fstabOrig), 0o644); err != nil {
		t.Fatal(err)
	}

	// 1. InspectVendorBoot
	insp := svc.InspectVendorBoot(vbPath)
	if !insp.OK || insp.Data.HeaderVersion != 4 || len(insp.Data.RamdiskFragments) != 1 {
		t.Fatalf("InspectVendorBoot failed: %+v", insp)
	}

	// 2. UnpackVendorBoot
	unpackTask := waitImageTestTask(t, svc, svc.UnpackVendorBoot(vbPath, outRoot))
	if unpackTask.Status != taskqueue.StatusSucceeded {
		t.Fatalf("UnpackVendorBoot failed: %+v", unpackTask.PublicError)
	}
	unpackRes := unpackTask.ResultData.(bootimg.VendorBootUnpackResult)

	// 3. ListVendorBootWorkDirs
	listResp := svc.ListVendorBootWorkDirs()
	if !listResp.OK || len(listResp.Data) != 1 || listResp.Data[0].FstabCount != 1 {
		t.Fatalf("ListVendorBootWorkDirs unexpected: %+v", listResp)
	}

	// 4. ScanFstabInDir & PatchFstabInDir
	scanResp := svc.ScanFstabInDir(unpackRes.WorkDir)
	if !scanResp.OK || len(scanResp.Data) != 1 || scanResp.Data[0].AVBCount != 1 || scanResp.Data[0].EncryptionCount != 1 || scanResp.Data[0].ErofsCount != 1 {
		t.Fatalf("ScanFstabInDir unexpected: %+v", scanResp)
	}
	patchResp := svc.PatchFstabInDir(unpackRes.WorkDir, scanResp.Data[0].RelPath, bootimg.FstabPatchOptions{
		DisableAVB:        true,
		DisableEncryption: true,
		ConvertFsFrom:     "erofs",
		ConvertFsTo:       "ext4",
	})
	if !patchResp.OK || patchResp.Data.ChangedLines != 2 || patchResp.Data.BackupPath == "" {
		t.Fatalf("PatchFstabInDir failed: %+v", patchResp)
	}
	// Verify updated fstab has 0 AVB, 0 Encryption, 1 ext4
	scanAfter := svc.ScanFstabInDir(unpackRes.WorkDir)
	if !scanAfter.OK || scanAfter.Data[0].AVBCount != 0 || scanAfter.Data[0].EncryptionCount != 0 || scanAfter.Data[0].Ext4Count != 1 {
		t.Fatalf("ScanFstabInDir after patch unexpected: %+v", scanAfter)
	}

	// 5. RepackVendorBoot
	repackTask := waitImageTestTask(t, svc, svc.RepackVendorBoot(unpackRes.WorkDir, bootimg.VendorBootRepackOptions{
		OutputName:            "vendor_boot_patched.img",
		CmdlineOverride:       "console=ttyMSM0,115200n8 androidboot.selinux=permissive",
		BootconfigOverride:    "androidboot.hardware=qcom\nandroidboot.custom=1\n",
		UseBootconfigOverride: true,
	}, outRoot))
	if repackTask.Status != taskqueue.StatusSucceeded {
		t.Fatalf("RepackVendorBoot failed: %+v", repackTask.PublicError)
	}
	repackRes := repackTask.ResultData.(bootimg.VendorBootRepackResult)
	if !strings.Contains(repackRes.Cmdline, "selinux=permissive") || !strings.Contains(repackRes.Bootconfig, "androidboot.custom=1") {
		t.Fatalf("RepackVendorBoot readback mismatch: %+v", repackRes)
	}

	// 6. Verify FactoryReset cleans both VendorBoot解包-* and VendorBoot回打包-*
	if reset := svc.FactoryReset(factoryResetConfirmation); !reset.OK {
		t.Fatalf("FactoryReset failed: %+v", reset.Error)
	}
	if _, err := os.Stat(unpackRes.WorkDir); !os.IsNotExist(err) {
		t.Fatalf("expected VendorBoot解包-* removed")
	}
	if _, err := os.Stat(filepath.Dir(repackRes.ImagePath)); !os.IsNotExist(err) {
		t.Fatalf("expected VendorBoot回打包-* removed")
	}
}

func TestBatch90SdatImgRoundTrip(t *testing.T) {
	root := t.TempDir()
	dataRoot := filepath.Join(root, "数据 sdat")
	outRoot := filepath.Join(root, "输出 sdat")
	svc, err := NewService(dataRoot)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { svc.Shutdown(context.Background()) })

	// Create 8-block raw image with mixed non-zero and zero blocks.
	rawImg := make([]byte, 8*4096)
	copy(rawImg[0:4096], bytes.Repeat([]byte("A1"), 2048))
	copy(rawImg[3*4096:4*4096], bytes.Repeat([]byte("B2"), 2048))
	copy(rawImg[6*4096:7*4096], bytes.Repeat([]byte("C3"), 2048))
	origHash := sha256.Sum256(rawImg)

	srcImgPath := filepath.Join(root, "vendor.img")
	if err := os.WriteFile(srcImgPath, rawImg, 0o644); err != nil {
		t.Fatal(err)
	}

	// 1. RunImgToSdat
	encTask := waitImageTestTask(t, svc, svc.RunImgToSdat(sdat.ImgToSdatRequest{
		InputImagePath: srcImgPath,
		Partition:      "vendor",
	}, outRoot))
	if encTask.Status != taskqueue.StatusSucceeded {
		t.Fatalf("RunImgToSdat failed: %+v", encTask.PublicError)
	}
	encRes := encTask.ResultData.(sdat.ImgToSdatResult)
	if encRes.TotalBlocks != 8 || encRes.NonZeroBlocks != 3 {
		t.Fatalf("unexpected ImgToSdatResult: %+v", encRes)
	}

	// 2. InspectSdatTransferList
	insp := svc.InspectSdatTransferList(encRes.TransferListPath)
	if !insp.OK || insp.Data.Version != 4 || insp.Data.TotalBlocks != 8 || insp.Data.NewBlockCount != 3 {
		t.Fatalf("InspectSdatTransferList unexpected: %+v", insp)
	}

	// 3. RunSdatToImg
	decTask := waitImageTestTask(t, svc, svc.RunSdatToImg(sdat.SdatToImgRequest{
		TransferListPath: encRes.TransferListPath,
		DataPath:         encRes.NewDatPath,
		Partition:        "vendor",
	}, outRoot))
	if decTask.Status != taskqueue.StatusSucceeded {
		t.Fatalf("RunSdatToImg failed: %+v", decTask.PublicError)
	}
	decRes := decTask.ResultData.(sdat.SdatToImgResult)
	if decRes.SHA256 != hex.EncodeToString(origHash[:]) {
		t.Fatalf("sdat roundtrip SHA-256 mismatch: want=%x got=%s", origHash, decRes.SHA256)
	}

	// 4. InspectZipSdatPartitions
	zipPath := filepath.Join(root, "ota_sdat.zip")
	zf, err := os.Create(zipPath)
	if err != nil {
		t.Fatal(err)
	}
	zw := zip.NewWriter(zf)
	listBytes, _ := os.ReadFile(encRes.TransferListPath)
	datBytes, _ := os.ReadFile(encRes.NewDatPath)
	w1, _ := zw.Create("vendor.transfer.list")
	_, _ = w1.Write(listBytes)
	w2, _ := zw.Create("vendor.new.dat")
	_, _ = w2.Write(datBytes)
	_ = zw.Close()
	_ = zf.Close()

	zipParts := svc.InspectZipSdatPartitions(zipPath)
	if !zipParts.OK || len(zipParts.Data) != 1 || zipParts.Data[0] != "vendor" {
		t.Fatalf("InspectZipSdatPartitions unexpected: %+v", zipParts)
	}
	dropZip := svc.InspectDroppedPath(zipPath)
	if !dropZip.OK || dropZip.Data.DetectedKind != "ota_zip_sdat" {
		t.Fatalf("expected ota_zip_sdat drop detection, got %+v", dropZip)
	}
}

func TestBatch90F2FSInspectAndExtract(t *testing.T) {
	root := t.TempDir()
	dataRoot := filepath.Join(root, "数据 f2fs")
	outRoot := filepath.Join(root, "输出 f2fs")
	svc, err := NewService(dataRoot)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { svc.Shutdown(context.Background()) })

	imgPath := filepath.Join(root, "sample_f2fs.img")
	if err := os.WriteFile(imgPath, buildTestF2FSImage(t, "Hello F2FS Wave2!"), 0o644); err != nil {
		t.Fatal(err)
	}

	insp := svc.InspectF2FSImage(imgPath)
	if !insp.OK || insp.Data.VolumeLabel != "Batch90F2FS" || insp.Data.BlockSize != 4096 {
		t.Fatalf("InspectF2FSImage failed: %+v", insp)
	}

	extTask := waitImageTestTask(t, svc, svc.ExtractF2FSImage(imgPath, outRoot))
	if extTask.Status != taskqueue.StatusSucceeded {
		t.Fatalf("ExtractF2FSImage failed: %+v", extTask.PublicError)
	}
	extRes := extTask.ResultData.(f2fs.F2FSExtractResult)
	if extRes.FilesExtracted != 1 {
		t.Fatalf("unexpected F2FS extract result: %+v", extRes)
	}
	got, err := os.ReadFile(filepath.Join(extRes.OutputDir, "readme.txt"))
	if err != nil || string(got) != "Hello F2FS Wave2!" {
		t.Fatalf("extracted F2FS content mismatch: %q (%v)", string(got), err)
	}

	// Cross-FS validation guard check
	badConv := svc.ConvertPartitionFilesystem(root, "ntfs", Ext4RepackOptions{}, ErofsRepackOptions{})
	if badConv.OK || badConv.Error == nil || badConv.Error.Code != apperr.CodeUnsupportedFormat {
		t.Fatalf("expected CodeUnsupportedFormat for ntfs cross-FS, got %+v", badConv)
	}
}

func TestBatch90RemotePayloadHTTP(t *testing.T) {
	root := t.TempDir()
	dataRoot := filepath.Join(root, "数据 remote")
	outRoot := filepath.Join(root, "输出 remote")
	svc, err := NewService(dataRoot)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { svc.Shutdown(context.Background()) })

	partA := bytes.Repeat([]byte("BOOT_PART_DATA_"), 1024)
	partB := bytes.Repeat([]byte("DTBO_PART_DATA_"), 1024)
	pAPath := filepath.Join(root, "boot.img")
	pBPath := filepath.Join(root, "dtbo.img")
	_ = os.WriteFile(pAPath, partA, 0o644)
	_ = os.WriteFile(pBPath, partB, 0o644)
	wantBootSHA := sha256.Sum256(partA)

	payOut := filepath.Join(root, "pay")
	built, err := payload.BuildStructuralPayload(context.Background(), []string{pAPath, pBPath}, payOut, 4096, nil)
	if err != nil {
		t.Fatal(err)
	}
	rawPayload, err := os.ReadFile(built.OutputPath)
	if err != nil {
		t.Fatal(err)
	}

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.ServeContent(w, r, "payload.bin", time.Unix(1700000000, 0), bytes.NewReader(rawPayload))
	}))
	t.Cleanup(srv.Close)

	insp := svc.InspectRemotePayloadURL(srv.URL + "/payload.bin")
	if !insp.OK || insp.Data.ContainerKind != "remote_payload_bin" || len(insp.Data.Partitions) != 2 {
		t.Fatalf("InspectRemotePayloadURL failed: %+v", insp)
	}

	extTask := waitImageTestTask(t, svc, svc.ExtractRemotePayloadPartitions(payload.RemoteExtractRequest{
		URL:        srv.URL + "/payload.bin",
		Partitions: []string{"boot"},
	}, outRoot))
	if extTask.Status != taskqueue.StatusSucceeded {
		t.Fatalf("ExtractRemotePayloadPartitions failed: %+v", extTask.PublicError)
	}
	extRes := extTask.ResultData.(payload.ExtractResult)
	if len(extRes.Partitions) != 1 || extRes.Partitions[0].ActualSHA256 != hex.EncodeToString(wantBootSHA[:]) || extRes.HTTPBytesTransferred <= 0 {
		t.Fatalf("unexpected remote extract result: %+v", extRes)
	}
}

func startMockADBPackagesServer(t *testing.T, sysOut, usrOut string) string {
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
					reqBuf := make([]byte, n)
					if _, err := io.ReadFull(c, reqBuf); err != nil {
						return
					}
					cmd := string(reqBuf)
					switch {
					case strings.HasPrefix(cmd, "host:transport:"):
						_, _ = c.Write([]byte("OKAY"))
					case cmd == "shell:pm list packages -f -s":
						_, _ = c.Write([]byte("OKAY"))
						_, _ = c.Write([]byte(sysOut))
						return
					case cmd == "shell:pm list packages -f -3":
						_, _ = c.Write([]byte("OKAY"))
						_, _ = c.Write([]byte(usrOut))
						return
					default:
						_, _ = c.Write([]byte("FAIL000bunsupported"))
						return
					}
				}
			}(conn)
		}
	}()
	return ln.Addr().String()
}

func TestBatch90ADBAuditAndSystemlessModule(t *testing.T) {
	sysOut := strings.Join([]string{
		"package:/product/priv-app/MSA/MSA.apk=com.miui.systemAdSolution",
		"package:/system/priv-app/SecurityCenter/SecurityCenter.apk=com.miui.securitycenter",
	}, "\n") + "\n"
	usrOut := "package:/data/app/~~abc123==/com.example.user-xyz==/base.apk=com.example.user\n"
	addr := startMockADBPackagesServer(t, sysOut, usrOut)

	root := t.TempDir()
	svc, err := NewService(filepath.Join(root, "数据 adb"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { svc.Shutdown(context.Background()) })

	audit := svc.AuditADBInstalledPackages(devicelog.BackendTCP, addr, "", "FAKE_SERIAL_90")
	if !audit.OK {
		t.Fatalf("AuditADBInstalledPackages failed: %+v", audit.Error)
	}
	if audit.Data.TotalCount != 3 || audit.Data.SystemCount != 2 || audit.Data.UserCount != 1 || audit.Data.RecommendedCount < 1 || audit.Data.UnsafeCount < 1 {
		t.Fatalf("unexpected ADB package audit counts: %+v", audit.Data)
	}
	var msaReplace string
	for _, it := range audit.Data.Items {
		if it.PackageName == "com.miui.systemAdSolution" {
			msaReplace = it.SuggestedReplacePath
		}
	}
	if msaReplace != "/system/product/priv-app/MSA" {
		t.Fatalf("expected suggested REPLACE path /system/product/priv-app/MSA, got %q", msaReplace)
	}

	modTask := waitImageTestTask(t, svc, svc.BuildModuleFromADBPackageAudit([]string{msaReplace}, "ADB 广告精简", filepath.Join(root, "mod_out")))
	if modTask.Status != taskqueue.StatusSucceeded {
		t.Fatalf("BuildModuleFromADBPackageAudit failed: %+v", modTask.PublicError)
	}
	modRes := modTask.ResultData.(sysmodule.UniversalModuleResult)
	if modRes.ReplaceCount != 1 {
		t.Fatalf("expected 1 replace path in ADB module, got %+v", modRes)
	}
}

func TestBatch90SchemeRepackSuperAndSignAVB(t *testing.T) {
	root := t.TempDir()
	svc, err := NewService(filepath.Join(root, "数据 scheme"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { svc.Shutdown(context.Background()) })

	// 1. Prepare RSA key & standalone vbmeta.img fixture.
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	keyPath := filepath.Join(root, "scheme_key.pem")
	privPEM := pem.EncodeToMemory(&pem.Block{Type: "RSA PRIVATE KEY", Bytes: x509.MarshalPKCS1PrivateKey(key)})
	if err := os.WriteFile(keyPath, privPEM, 0o600); err != nil {
		t.Fatal(err)
	}
	keyInfo, err := avb.InspectSigningKey(keyPath)
	if err != nil {
		t.Fatal(err)
	}
	if saved := svc.SaveAVBKey(keyPath, keyInfo.SHA256); !saved.OK {
		t.Fatalf("SaveAVBKey failed: %+v", saved.Error)
	}

	vbPath := filepath.Join(root, "vbmeta.img")
	vbRaw := make([]byte, 256)
	copy(vbRaw, "AVB0")
	binary.BigEndian.PutUint32(vbRaw[4:], 1)
	if err := os.WriteFile(vbPath, vbRaw, 0o644); err != nil {
		t.Fatal(err)
	}

	// 2. Run scheme pipeline with sign_avb (mode=flags, flags=3, using stored keyring SHA-256!)
	rawYAML := fmt.Sprintf(`schema_version: 1
meta:
  name: "Wave2 AVB Flags Scheme"
  author: "OmniForge Test"
pipeline:
  - step: sign_avb
    params:
      mode: flags
      flags: "3"
      key: "%s"
      source: "%s"
`, keyInfo.SHA256, filepath.ToSlash(vbPath))

	runTask := waitImageTestTask(t, svc, svc.RunSchemePipeline(SchemeRunRequest{
		RawYAML:     rawYAML,
		PackagePath: vbPath,
		OutputRoot:  filepath.Join(root, "scheme_out"),
	}))
	if runTask.Status != taskqueue.StatusSucceeded {
		t.Fatalf("sign_avb scheme pipeline failed: %+v", runTask.PublicError)
	}
	exp := runTask.ResultData.(SchemeRunExport)
	if !exp.Passed || len(exp.Artifacts) == 0 {
		t.Fatalf("unexpected sign_avb scheme report: %+v", exp)
	}
	signedInsp, err := avb.InspectImage(context.Background(), exp.Artifacts[0])
	if err != nil || signedInsp.Metadata == nil || signedInsp.Metadata.Flags != 3 || signedInsp.Metadata.SignatureStatus != "valid" || signedInsp.Metadata.PublicKeySHA256 != keyInfo.SHA256 {
		t.Fatalf("signed vbmeta verification failed: insp=%+v err=%v", signedInsp, err)
	}

	// 3. Verify repack_super is dispatched to real handler (returns CodeFileNotFound when super.img is absent, NOT CodeUnsupportedFormat!)
	superYAML := `schema_version: 1
meta:
  name: "Wave2 Super Dispatch Check"
  author: "OmniForge Test"
pipeline:
  - step: repack_super
    params:
      sparse_mode: keep
`
	superTask := waitImageTestTask(t, svc, svc.RunSchemePipeline(SchemeRunRequest{
		RawYAML:     superYAML,
		PackagePath: vbPath,
		OutputRoot:  filepath.Join(root, "scheme_super_out"),
	}))
	if superTask.Status != taskqueue.StatusFailed || superTask.PublicError == nil {
		t.Fatalf("expected repack_super without super.img to fail cleanly, got %+v", superTask)
	}
	if superTask.PublicError.Code == apperr.CodeUnsupportedFormat {
		t.Fatalf("repack_super hit old unsupported stub instead of real handler: %+v", superTask.PublicError)
	}
	if superTask.PublicError.Code != apperr.CodeFileNotFound {
		t.Fatalf("expected CodeFileNotFound for missing super.img, got %+v", superTask.PublicError)
	}
}
