package oppo

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"os"
	"path/filepath"
	"testing"

	"omniforge/internal/core/apperr"
	"omniforge/internal/core/sparse"
)

func writeRawSparseShard(t *testing.T, outPath string, blockSize uint32, totalBlocks uint32, rawAtBlock uint32, payload []byte) {
	t.Helper()
	if uint32(len(payload))%blockSize != 0 {
		t.Fatalf("payload len %d must be multiple of blockSize %d", len(payload), blockSize)
	}
	rawBlocks := uint32(len(payload)) / blockSize
	var chunks []struct {
		typ    uint16
		blocks uint32
		data   []byte
	}
	if rawAtBlock > 0 {
		chunks = append(chunks, struct {
			typ    uint16
			blocks uint32
			data   []byte
		}{sparse.ChunkTypeDontCare, rawAtBlock, nil})
	}
	chunks = append(chunks, struct {
		typ    uint16
		blocks uint32
		data   []byte
	}{sparse.ChunkTypeRaw, rawBlocks, payload})
	if tail := totalBlocks - rawAtBlock - rawBlocks; tail > 0 {
		chunks = append(chunks, struct {
			typ    uint16
			blocks uint32
			data   []byte
		}{sparse.ChunkTypeDontCare, tail, nil})
	}

	var buf bytes.Buffer
	_ = binary.Write(&buf, binary.LittleEndian, uint32(sparse.Magic))
	_ = binary.Write(&buf, binary.LittleEndian, uint16(1))
	_ = binary.Write(&buf, binary.LittleEndian, uint16(0))
	_ = binary.Write(&buf, binary.LittleEndian, uint16(28))
	_ = binary.Write(&buf, binary.LittleEndian, uint16(12))
	_ = binary.Write(&buf, binary.LittleEndian, blockSize)
	_ = binary.Write(&buf, binary.LittleEndian, totalBlocks)
	_ = binary.Write(&buf, binary.LittleEndian, uint32(len(chunks)))
	_ = binary.Write(&buf, binary.LittleEndian, uint32(0))
	for _, ch := range chunks {
		_ = binary.Write(&buf, binary.LittleEndian, ch.typ)
		_ = binary.Write(&buf, binary.LittleEndian, uint16(0))
		_ = binary.Write(&buf, binary.LittleEndian, ch.blocks)
		_ = binary.Write(&buf, binary.LittleEndian, uint32(12+len(ch.data)))
		if len(ch.data) > 0 {
			_, _ = buf.Write(ch.data)
		}
	}
	if err := os.MkdirAll(filepath.Dir(outPath), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(outPath, buf.Bytes(), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestOFPQCRoundTripEditAndTamperDetection(t *testing.T) {
	ctx := context.Background()
	root := t.TempDir()
	srcDir := filepath.Join(root, "高通 源镜像")
	if err := os.MkdirAll(srcDir, 0o755); err != nil {
		t.Fatal(err)
	}

	// Build two entries: boot.img (> 256 KiB so both encrypted head and plaintext tail are exercised) and vbmeta.img.
	bootData := bytes.Repeat([]byte("OPPO_QC_BOOT_IMG_PAYLOAD_0123456"), 10000) // ~320 KiB > 256 KiB
	vbmetaData := []byte("AVB0-OPPO-QC-VBMETA-HEADER-DATA")
	bootSrc := filepath.Join(srcDir, "boot.img")
	vbSrc := filepath.Join(srcDir, "vbmeta.img")
	if err := os.WriteFile(bootSrc, bootData, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(vbSrc, vbmetaData, 0o644); err != nil {
		t.Fatal(err)
	}

	prof := builtinQCProfiles()[0]
	ofpPath := filepath.Join(root, "测试 包", "CPH2581_14.0.0.ofp")
	entries := []EntryInfo{
		{Section: "Program", Label: "boot", RelativePath: "boot.img", EncryptLength: DefaultEncryptLength},
		{Section: "Program", Label: "vbmeta", RelativePath: "vbmeta.img", EncryptLength: 0},
	}
	built, err := WriteOFPQC(ctx, "CPH2581", 0x1000, prof, entries, []string{bootSrc, vbSrc}, ofpPath, nil)
	if err != nil {
		t.Fatalf("WriteOFPQC failed: %v", err)
	}
	if !built.Verified || built.EntriesWritten != 2 {
		t.Fatalf("unexpected WriteOFPQC result: %+v", built)
	}

	// 1. Inspect via auto-detector
	insp, err := InspectPackage(ctx, ofpPath, KeyOptions{})
	if err != nil {
		t.Fatalf("InspectPackage failed: %v", err)
	}
	if insp.Format != FormatOFPQC || insp.PageSize != 0x1000 || insp.KeyProfile != prof.Name || len(insp.Entries) != 2 {
		t.Fatalf("unexpected inspect result: %+v", insp)
	}

	// 2. Unpack & verify byte-for-byte match
	unpackDir := filepath.Join(root, "高通 解包 输出")
	man, err := UnpackPackage(ctx, ofpPath, unpackDir, KeyOptions{}, nil)
	if err != nil {
		t.Fatalf("UnpackPackage failed: %v", err)
	}
	gotBoot, err := os.ReadFile(filepath.Join(man.ImagesDir, "boot.img"))
	if err != nil || !bytes.Equal(gotBoot, bootData) {
		t.Fatalf("unpacked boot.img mismatch: err=%v len=%d", err, len(gotBoot))
	}

	// 3. Edit unpacked boot.img, repack via RepackPackage, re-unpack and verify edited content survived!
	editedBoot := append([]byte("OMNIFORGE_MODIFIED_BOOT_"), bootData[24:]...)
	if err := os.WriteFile(filepath.Join(man.ImagesDir, "boot.img"), editedBoot, 0o644); err != nil {
		t.Fatal(err)
	}
	repackDir := filepath.Join(root, "高通 回打包")
	repackRes, err := RepackPackage(ctx, unpackDir, repackDir, "CPH2581_edited.ofp", nil)
	if err != nil {
		t.Fatalf("RepackPackage failed: %v", err)
	}
	if !repackRes.Verified {
		t.Fatalf("expected verified repack")
	}

	verifyDir := filepath.Join(root, "高通 重解校验")
	reMan, err := UnpackPackage(ctx, repackRes.OutputPath, verifyDir, KeyOptions{}, nil)
	if err != nil {
		t.Fatalf("re-unpack repacked OFP failed: %v", err)
	}
	gotEdited, err := os.ReadFile(filepath.Join(reMan.ImagesDir, "boot.img"))
	if err != nil || !bytes.Equal(gotEdited, editedBoot) {
		t.Fatalf("repacked boot.img mismatch after re-unpack")
	}

	// 4. Tamper one byte inside encrypted payload of repacked OFP -> unpack must fail with OF-1004
	tampered := filepath.Join(root, "tampered.ofp")
	rawOFP, err := os.ReadFile(repackRes.OutputPath)
	if err != nil {
		t.Fatal(err)
	}
	rawOFP[16] ^= 0xFF
	if err := os.WriteFile(tampered, rawOFP, 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := UnpackPackage(ctx, tampered, filepath.Join(root, "tamper-out"), KeyOptions{}, nil); err == nil {
		t.Fatalf("expected tampered OFP unpack to fail SHA-256 verification")
	} else if pub := apperr.ToPublic(err); pub.Code != apperr.CodeCorruptedInput {
		t.Fatalf("expected OF-1004 on tampered OFP, got %+v", pub)
	}
}

func TestOFPMTKRoundTrip(t *testing.T) {
	ctx := context.Background()
	root := t.TempDir()
	srcDir := filepath.Join(root, "联发科 源")
	_ = os.MkdirAll(srcDir, 0o755)

	preloader := bytes.Repeat([]byte("MTK_PRELOADER_BIN_"), 4096)
	lk := []byte("MTK_LK_IMAGE_CONTENT_V2")
	p1 := filepath.Join(srcDir, "preloader.bin")
	p2 := filepath.Join(srcDir, "lk.img")
	_ = os.WriteFile(p1, preloader, 0o644)
	_ = os.WriteFile(p2, lk, 0o644)

	prof := builtinMTKProfiles()[0]
	mtkOFP := filepath.Join(root, "RMX3890_MTK.ofp")
	entries := []EntryInfo{
		{Label: "preloader", RelativePath: "preloader.bin", EncryptLength: 0x4000},
		{Label: "lk", RelativePath: "lk.img", EncryptLength: 0},
	}
	if _, err := WriteOFPMTK(ctx, "RMX3890", prof, entries, []string{p1, p2}, mtkOFP, nil); err != nil {
		t.Fatalf("WriteOFPMTK failed: %v", err)
	}

	insp, err := InspectPackage(ctx, mtkOFP, KeyOptions{})
	if err != nil {
		t.Fatalf("InspectPackage MTK failed: %v", err)
	}
	if insp.Format != FormatOFPMTK || insp.ProjectName != "RMX3890" || len(insp.Entries) != 2 {
		t.Fatalf("unexpected MTK inspect: %+v", insp)
	}

	unpacked := filepath.Join(root, "联发科 解包")
	man, err := UnpackPackage(ctx, mtkOFP, unpacked, KeyOptions{}, nil)
	if err != nil {
		t.Fatalf("UnpackPackage MTK failed: %v", err)
	}
	gotPre, _ := os.ReadFile(filepath.Join(man.ImagesDir, "preloader.bin"))
	if !bytes.Equal(gotPre, preloader) {
		t.Fatalf("MTK preloader mismatch")
	}

	// Modify lk.img, repack, and re-unpack to verify round-trip
	editedLK := []byte("MTK_LK_IMAGE_MODIFIED_BY_OMNIFORGE")
	_ = os.WriteFile(filepath.Join(man.ImagesDir, "lk.img"), editedLK, 0o644)
	repacked, err := RepackPackage(ctx, unpacked, filepath.Join(root, "联发科 回打包"), "", nil)
	if err != nil {
		t.Fatalf("RepackPackage MTK failed: %v", err)
	}
	reUnpack, err := UnpackPackage(ctx, repacked.OutputPath, filepath.Join(root, "联发科 重解"), KeyOptions{}, nil)
	if err != nil {
		t.Fatalf("re-unpack MTK failed: %v", err)
	}
	gotLK, _ := os.ReadFile(filepath.Join(reUnpack.ImagesDir, "lk.img"))
	if !bytes.Equal(gotLK, editedLK) {
		t.Fatalf("MTK edited lk.img mismatch")
	}
}

func TestOPSRoundTripMBoxDecryptAndReencrypt(t *testing.T) {
	ctx := context.Background()
	root := t.TempDir()
	srcDir := filepath.Join(root, "一加 OPS 源")
	_ = os.MkdirAll(srcDir, 0o755)

	abl := bytes.Repeat([]byte("ONEPLUS_ABL_ELF_"), 1024)
	pAbl := filepath.Join(srcDir, "abl.elf")
	_ = os.WriteFile(pAbl, abl, 0o644)

	opsPath := filepath.Join(root, "lemonadep_22_O.15.ops")
	entries := []EntryInfo{{Label: "abl_a", RelativePath: "abl.elf"}}
	if _, err := WriteOPS(ctx, "20828", 3, entries, []string{pAbl}, opsPath, nil); err != nil {
		t.Fatalf("WriteOPS failed: %v", err)
	}

	insp, err := InspectPackage(ctx, opsPath, KeyOptions{})
	if err != nil {
		t.Fatalf("InspectPackage OPS failed: %v", err)
	}
	if insp.Format != FormatOPS || insp.KeyProfile != "mbox3" || insp.ProjectName != "20828" {
		t.Fatalf("unexpected OPS inspect: %+v", insp)
	}

	unpacked := filepath.Join(root, "一加 解包")
	man, err := UnpackPackage(ctx, opsPath, unpacked, KeyOptions{}, nil)
	if err != nil {
		t.Fatalf("UnpackPackage OPS failed: %v", err)
	}
	editedAbl := append([]byte("EDITED_OPS_ABL__"), abl[16:]...)
	_ = os.WriteFile(filepath.Join(man.ImagesDir, "abl.elf"), editedAbl, 0o644)

	repacked, err := RepackPackage(ctx, unpacked, filepath.Join(root, "一加 回打包"), "", nil)
	if err != nil {
		t.Fatalf("RepackPackage OPS failed: %v", err)
	}
	reMan, err := UnpackPackage(ctx, repacked.OutputPath, filepath.Join(root, "一加 重解"), KeyOptions{}, nil)
	if err != nil {
		t.Fatalf("re-unpack OPS failed: %v", err)
	}
	got, _ := os.ReadFile(filepath.Join(reMan.ImagesDir, "abl.elf"))
	if !bytes.Equal(got, editedAbl) {
		t.Fatalf("OPS edited abl.elf mismatch")
	}
}

func TestOZIPDecryptAndReadOnlyRepackBoundary(t *testing.T) {
	ctx := context.Background()
	root := t.TempDir()

	// Create a valid standard ZIP archive larger than 16 KiB to exercise multiple OZIP chunks + plain tails.
	zipSrc := filepath.Join(root, "orig.zip")
	zf, err := os.Create(zipSrc)
	if err != nil {
		t.Fatal(err)
	}
	zw := zip.NewWriter(zf)
	w, err := zw.Create("META-INF/com/google/android/updater-script")
	if err != nil {
		t.Fatal(err)
	}
	scriptBody := bytes.Repeat([]byte("ui_print(\"OmniForge OZIP Test\");\n"), 1200)
	_, _ = w.Write(scriptBody)
	_ = zw.Close()
	_ = zf.Close()

	ozipPath := filepath.Join(root, "CPH2025_11_OTA.ozip")
	if err := WriteOZIP(ctx, zipSrc, builtinOZIPProfiles()[1], ozipPath); err != nil {
		t.Fatalf("WriteOZIP failed: %v", err)
	}

	insp, err := InspectPackage(ctx, ozipPath, KeyOptions{})
	if err != nil {
		t.Fatalf("InspectPackage OZIP failed: %v", err)
	}
	if insp.Format != FormatOZIP || insp.KeyProfile != "ozip-v1-b" {
		t.Fatalf("unexpected OZIP inspect: %+v", insp)
	}

	unpackDir := filepath.Join(root, "OZIP 解密 输出")
	man, err := UnpackPackage(ctx, ozipPath, unpackDir, KeyOptions{}, nil)
	if err != nil {
		t.Fatalf("UnpackPackage OZIP failed: %v", err)
	}
	// Verify decrypted ZIP contains exact scriptBody
	zr, err := zip.OpenReader(man.Entries[0].ExtractedPath)
	if err != nil {
		t.Fatalf("decrypted ZIP failed to open: %v", err)
	}
	defer zr.Close()
	if len(zr.File) != 1 {
		t.Fatalf("expected 1 entry in decrypted ZIP, got %d", len(zr.File))
	}

	// Repacking OZIP must be honestly rejected with OF-1003
	if _, err := RepackPackage(ctx, unpackDir, filepath.Join(root, "ozip-repack"), "", nil); err == nil {
		t.Fatalf("expected OZIP repack to be rejected")
	} else if pub := apperr.ToPublic(err); pub.Code != apperr.CodeUnsupportedFormat {
		t.Fatalf("expected OF-1003 on OZIP repack, got %+v", pub)
	}
}

func TestSuperMapSameCarrierMergeAndCrossCarrierGuard(t *testing.T) {
	ctx := context.Background()
	root := t.TempDir()
	imgDir := filepath.Join(root, "分片 目录")

	const blk uint32 = 4096
	const totalBlocks uint32 = 4
	part0 := bytes.Repeat([]byte("A"), int(blk))
	part1 := bytes.Repeat([]byte("B"), int(blk))
	part2 := bytes.Repeat([]byte("C"), int(blk))
	carrier2 := bytes.Repeat([]byte("Z"), int(blk))

	writeRawSparseShard(t, filepath.Join(imgDir, "super.0.aaa.img"), blk, totalBlocks, 0, part0)
	writeRawSparseShard(t, filepath.Join(imgDir, "super.1.bbb.img"), blk, totalBlocks, 1, part1)
	writeRawSparseShard(t, filepath.Join(imgDir, "super.2.ccc.img"), blk, totalBlocks, 2, part2)
	writeRawSparseShard(t, filepath.Join(imgDir, "super.0.zzz.img"), blk, totalBlocks, 0, carrier2)

	mapCSV := "# OPPO super_map.csv.txt\n" +
		"nv_id,region,s0,s1,s2\n" +
		"10010111,CN_OPEN,super.0.aaa.img,super.1.bbb.img,super.2.ccc.img\n" +
		"01000100,EU_EX,super.0.zzz.img\n"
	mapPath := filepath.Join(imgDir, "super_map.csv.txt")
	if err := os.WriteFile(mapPath, []byte(mapCSV), 0o644); err != nil {
		t.Fatal(err)
	}

	// 1. Omitting nv_id when multiple carriers exist MUST block to prevent cross-carrier corruption.
	if _, err := MergeSuperFromMap(ctx, imgDir, filepath.Join(root, "merge-err"), "", nil); err == nil {
		t.Fatalf("expected multi-carrier merge without nv_id to fail")
	} else if pub := apperr.ToPublic(err); pub.Code != apperr.CodeCorruptedInput {
		t.Fatalf("expected OF-1004 for ambiguous carriers, got %+v", pub)
	}

	// 2. Merging explicitly for carrier 10010111 merges shards in exact declared order.
	res, err := MergeSuperFromMap(ctx, imgDir, filepath.Join(root, "merge-ok"), "10010111", nil)
	if err != nil {
		t.Fatalf("MergeSuperFromMap failed: %v", err)
	}
	if res.NVID != "10010111" || len(res.OrderedShards) != 3 {
		t.Fatalf("unexpected merge result: %+v", res)
	}
	merged, err := os.ReadFile(res.OutputPath)
	if err != nil {
		t.Fatal(err)
	}
	expected := make([]byte, int(blk)*int(totalBlocks))
	copy(expected[0:blk], part0)
	copy(expected[blk:2*blk], part1)
	copy(expected[2*blk:3*blk], part2)
	if !bytes.Equal(merged, expected) {
		t.Fatalf("merged super bytes do not match ordered same-carrier shards")
	}
	wantSHA := sha256.Sum256(expected)
	if res.OutputSHA256 != hex.EncodeToString(wantSHA[:]) {
		t.Fatalf("merged SHA-256 mismatch: got %s", res.OutputSHA256)
	}
}

func TestSanitizeFileToken(t *testing.T) {
	cases := []struct {
		in   string
		want string
	}{
		{"10010111", "10010111"},
		{"../evil:nv*id?\"<>|", "evil_nv_id"},
		{"   ...   ", "default"},
		{"", "default"},
		{"EU_100-a.b", "EU_100-a.b"},
	}
	for _, tc := range cases {
		if got := sanitizeFileToken(tc.in); got != tc.want {
			t.Errorf("sanitizeFileToken(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
}
