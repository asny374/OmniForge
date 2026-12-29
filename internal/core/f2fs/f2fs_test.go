package f2fs

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"unicode/utf16"
)

func setF2FSBit(bitmap []byte, nr uint32) {
	bitmap[nr>>3] |= byte(1 << (7 - (nr & 7)))
}

func setF2FSBitLE(bitmap []byte, nr uint32) {
	bitmap[nr>>3] |= byte(1 << (nr & 7))
}

func writeDentryEntry(bitmap, dentries, filenames []byte, slot int, ino uint32, name string, ftype uint8) int {
	slots := (len(name) + f2fsSlotLen - 1) / f2fsSlotLen
	if slots < 1 {
		slots = 1
	}
	for i := 0; i < slots; i++ {
		setF2FSBitLE(bitmap, uint32(slot+i))
	}
	dOff := slot * sizeOfDirEntry
	binary.LittleEndian.PutUint32(dentries[dOff:dOff+4], 0x12345678) // hash_code
	binary.LittleEndian.PutUint32(dentries[dOff+4:dOff+8], ino)
	binary.LittleEndian.PutUint16(dentries[dOff+8:dOff+10], uint16(len(name)))
	dentries[dOff+10] = ftype
	copy(filenames[slot*f2fsSlotLen:], []byte(name))
	return slot + slots
}

func buildSyntheticF2FSImage(t *testing.T, inlinePayload, directPayload, nestedPayload []byte, linkTarget string) []byte {
	t.Helper()

	// Compact segment geometry: 16 blocks/segment (log_blocks_per_seg = 4), 10 segments = 160 blocks (640 KiB).
	const (
		logBlocksPerSeg = 4
		blocksPerSeg    = 1 << logBlocksPerSeg // 16
		totalBlocks     = 160
		cpBlkAddr       = 16 // seg 1 (pack 1) & seg 2 (pack 2 at blk 32)
		sitBlkAddr      = 48 // seg 3
		natBlkAddr      = 64 // seg 4 (set 0) & seg 5 (set 1 at blk 80)
		ssaBlkAddr      = 96 // seg 6
		mainBlkAddr     = 112
	)
	img := make([]byte, totalBlocks*F2FSBlockSize)
	blkAt := func(blk uint32) []byte {
		off := int(blk) * F2FSBlockSize
		return img[off : off+F2FSBlockSize]
	}

	// 1. Superblock at offset 1024.
	sb := img[sbPrimaryOffset : sbPrimaryOffset+sbStructSize]
	binary.LittleEndian.PutUint32(sb[0:4], F2FSMagic)
	binary.LittleEndian.PutUint16(sb[4:6], 1)
	binary.LittleEndian.PutUint16(sb[6:8], 16)
	binary.LittleEndian.PutUint32(sb[8:12], 9)                // log_sectorsize
	binary.LittleEndian.PutUint32(sb[12:16], 3)               // log_sectors_per_block
	binary.LittleEndian.PutUint32(sb[16:20], 12)              // log_blocksize (4096)
	binary.LittleEndian.PutUint32(sb[20:24], logBlocksPerSeg) // log_blocks_per_seg (16)
	binary.LittleEndian.PutUint32(sb[24:28], 1)
	binary.LittleEndian.PutUint32(sb[28:32], 1)
	binary.LittleEndian.PutUint64(sb[36:44], totalBlocks)
	binary.LittleEndian.PutUint32(sb[48:52], 9)  // segment_count
	binary.LittleEndian.PutUint32(sb[52:56], 2)  // segment_count_ckpt
	binary.LittleEndian.PutUint32(sb[56:60], 1)  // segment_count_sit
	binary.LittleEndian.PutUint32(sb[60:64], 2)  // segment_count_nat
	binary.LittleEndian.PutUint32(sb[64:68], 1)  // segment_count_ssa
	binary.LittleEndian.PutUint32(sb[68:72], 3)  // segment_count_main
	binary.LittleEndian.PutUint32(sb[72:76], 16) // segment0_blkaddr
	binary.LittleEndian.PutUint32(sb[76:80], cpBlkAddr)
	binary.LittleEndian.PutUint32(sb[80:84], sitBlkAddr)
	binary.LittleEndian.PutUint32(sb[84:88], natBlkAddr)
	binary.LittleEndian.PutUint32(sb[88:92], ssaBlkAddr)
	binary.LittleEndian.PutUint32(sb[92:96], mainBlkAddr)
	binary.LittleEndian.PutUint32(sb[96:100], 3) // root_ino = 3
	uuidBytes := []byte{0x11, 0x22, 0x33, 0x44, 0x55, 0x66, 0x77, 0x88, 0x99, 0xaa, 0xbb, 0xcc, 0xdd, 0xee, 0xff, 0x01}
	copy(sb[108:124], uuidBytes)
	volU16 := utf16.Encode([]rune("OmniF2FS"))
	for i, u := range volU16 {
		binary.LittleEndian.PutUint16(sb[124+i*2:126+i*2], u)
	}

	// 2. Checkpoint Pack 1 (ver=1, older) and Pack 2 (ver=2, active, NAT bit 0 set -> uses NAT Set 1 at blk 80).
	cp1 := blkAt(cpBlkAddr)
	binary.LittleEndian.PutUint64(cp1[0:8], 1)
	binary.LittleEndian.PutUint64(cp1[16:24], 5)
	binary.LittleEndian.PutUint32(cp1[136:140], 2)
	binary.LittleEndian.PutUint64(blkAt(cpBlkAddr+1)[0:8], 1)

	cp2Blk := uint32(cpBlkAddr + blocksPerSeg)
	cp2 := blkAt(cp2Blk)
	binary.LittleEndian.PutUint64(cp2[0:8], 2)
	binary.LittleEndian.PutUint64(cp2[16:24], 12) // valid_block_count
	binary.LittleEndian.PutUint32(cp2[136:140], 2)
	binary.LittleEndian.PutUint32(cp2[156:160], 4) // sit_ver_bitmap_bytesize
	binary.LittleEndian.PutUint32(cp2[160:164], 4) // nat_ver_bitmap_bytesize
	// Set bit 0 in NAT bitmap (at offset 192 + 4 = 196) so active NAT block 0 is in Set 1 (natBlkAddr + blocksPerSeg = 80).
	setF2FSBit(cp2[196:200], 0)
	binary.LittleEndian.PutUint64(blkAt(cp2Blk+1)[0:8], 2)

	// 3. Populate NAT Set 1 block (blk 80).
	natBlk := blkAt(natBlkAddr + blocksPerSeg)
	putNAT := func(nid, ino, blkAddr uint32) {
		off := nid * natEntrySize
		natBlk[off] = 1
		binary.LittleEndian.PutUint32(natBlk[off+1:off+5], ino)
		binary.LittleEndian.PutUint32(natBlk[off+5:off+9], blkAddr)
	}

	const (
		rootInoBlk      = mainBlkAddr + 0
		inlineFileIno   = 4
		inlineFileBlk   = mainBlkAddr + 1
		directFileIno   = 5
		directFileBlk   = mainBlkAddr + 2
		directDataBlk0  = mainBlkAddr + 3
		directDataBlk1  = mainBlkAddr + 4
		subDirIno       = 6
		subDirInoBlk    = mainBlkAddr + 5
		subDirDentryBlk = mainBlkAddr + 6
		nestedFileIno   = 7
		nestedFileBlk   = mainBlkAddr + 7
		nestedDataBlk   = mainBlkAddr + 8
		symlinkIno      = 8
		symlinkBlk      = mainBlkAddr + 9
	)
	putNAT(3, 3, rootInoBlk)
	putNAT(inlineFileIno, inlineFileIno, inlineFileBlk)
	putNAT(directFileIno, directFileIno, directFileBlk)
	putNAT(subDirIno, subDirIno, subDirInoBlk)
	putNAT(nestedFileIno, nestedFileIno, nestedFileBlk)
	putNAT(symlinkIno, symlinkIno, symlinkBlk)

	// 4. Root inode (ino=3) with inline dentry containing hello.txt, big.bin, sub.
	root := blkAt(rootInoBlk)
	binary.LittleEndian.PutUint16(root[0:2], modeDir|0o755)
	root[3] = inodeInlineDentry
	area := root[364:4052] // avail = 3688 -> nrInline = 192, bitmap = 24, reserved = 16
	avail := len(area)
	nrInline := (avail * 8) / ((sizeOfDirEntry+f2fsSlotLen)*8 + 1)
	bmSize := (nrInline + 7) / 8
	resSize := avail - ((sizeOfDirEntry+f2fsSlotLen)*nrInline + bmSize)
	rBitmap := area[:bmSize]
	rDentries := area[bmSize+resSize : bmSize+resSize+nrInline*sizeOfDirEntry]
	rFilenames := area[bmSize+resSize+nrInline*sizeOfDirEntry : bmSize+resSize+nrInline*(sizeOfDirEntry+f2fsSlotLen)]
	slot := 0
	slot = writeDentryEntry(rBitmap, rDentries, rFilenames, slot, inlineFileIno, "hello.txt", 1)
	slot = writeDentryEntry(rBitmap, rDentries, rFilenames, slot, directFileIno, "big.bin", 1)
	_ = writeDentryEntry(rBitmap, rDentries, rFilenames, slot, subDirIno, "sub", 2)

	// 5. Inline regular file (ino=4).
	fInline := blkAt(inlineFileBlk)
	binary.LittleEndian.PutUint16(fInline[0:2], modeReg|0o644)
	fInline[3] = inodeInlineData
	binary.LittleEndian.PutUint64(fInline[16:24], uint64(len(inlinePayload)))
	copy(fInline[364:], inlinePayload)

	// 6. Direct-block regular file (ino=5, spanning 2 blocks).
	fDirect := blkAt(directFileBlk)
	binary.LittleEndian.PutUint16(fDirect[0:2], modeReg|0o644)
	binary.LittleEndian.PutUint64(fDirect[16:24], uint64(len(directPayload)))
	binary.LittleEndian.PutUint32(fDirect[360:364], directDataBlk0)
	binary.LittleEndian.PutUint32(fDirect[364:368], directDataBlk1)
	copy(blkAt(directDataBlk0), directPayload[:F2FSBlockSize])
	copy(blkAt(directDataBlk1), directPayload[F2FSBlockSize:])

	// 7. Subdirectory (ino=6) using regular dentry block containing nested.txt & link_hello.
	subIno := blkAt(subDirInoBlk)
	binary.LittleEndian.PutUint16(subIno[0:2], modeDir|0o755)
	binary.LittleEndian.PutUint64(subIno[16:24], F2FSBlockSize)
	binary.LittleEndian.PutUint32(subIno[360:364], subDirDentryBlk)

	dBlk := blkAt(subDirDentryBlk)
	sBitmap := dBlk[0:27]
	sDentries := dBlk[30 : 30+nrDentryInBlock*sizeOfDirEntry]
	sFilenames := dBlk[30+nrDentryInBlock*sizeOfDirEntry : 4096]
	slot = 0
	slot = writeDentryEntry(sBitmap, sDentries, sFilenames, slot, nestedFileIno, "nested.txt", 1)
	_ = writeDentryEntry(sBitmap, sDentries, sFilenames, slot, symlinkIno, "link_hello", 7)

	// 8. Nested regular file (ino=7).
	fNested := blkAt(nestedFileBlk)
	binary.LittleEndian.PutUint16(fNested[0:2], modeReg|0o644)
	binary.LittleEndian.PutUint64(fNested[16:24], uint64(len(nestedPayload)))
	binary.LittleEndian.PutUint32(fNested[360:364], nestedDataBlk)
	copy(blkAt(nestedDataBlk), nestedPayload)

	// 9. Symlink (ino=8, inline data).
	fSym := blkAt(symlinkBlk)
	binary.LittleEndian.PutUint16(fSym[0:2], modeSymlink|0o777)
	fSym[3] = inodeInlineData
	binary.LittleEndian.PutUint64(fSym[16:24], uint64(len(linkTarget)))
	copy(fSym[364:], []byte(linkTarget))

	return img
}

func TestF2FSInspectAndExtract(t *testing.T) {
	tmp := t.TempDir()

	inlinePayload := []byte("Hello OmniForge F2FS inline data!")
	directPayload := make([]byte, F2FSBlockSize+517)
	for i := range directPayload {
		directPayload[i] = byte((i*13 + 7) & 0xFF)
	}
	nestedPayload := []byte("nested-subdir-file-content")
	linkTarget := "../hello.txt"

	imgBytes := buildSyntheticF2FSImage(t, inlinePayload, directPayload, nestedPayload, linkTarget)
	imgPath := filepath.Join(tmp, "userdata.img")
	if err := os.WriteFile(imgPath, imgBytes, 0o644); err != nil {
		t.Fatalf("write synthetic f2fs image: %v", err)
	}

	if !IsF2FSFile(imgPath) {
		t.Fatal("IsF2FSFile returned false for valid synthetic F2FS image")
	}

	info, err := InspectF2FS(imgPath)
	if err != nil {
		t.Fatalf("InspectF2FS failed: %v", err)
	}
	if info.VolumeLabel != "OmniF2FS" || info.BlockSize != 4096 || info.RootIno != 3 || info.ValidBlocks != 12 {
		t.Fatalf("unexpected F2FSInfo: %+v", info)
	}
	if info.UUID != "11223344-5566-7788-99aa-bbccddeeff01" {
		t.Fatalf("unexpected UUID: %q", info.UUID)
	}

	outDir := filepath.Join(tmp, "extracted")
	res, err := ExtractF2FS(context.Background(), imgPath, outDir, nil)
	if err != nil {
		t.Fatalf("ExtractF2FS failed: %v", err)
	}
	if res.FilesExtracted != 3 || res.DirsExtracted != 1 || res.SymlinksExtracted != 1 {
		t.Fatalf("unexpected F2FSExtractResult counts: %+v", res)
	}

	gotInline, err := os.ReadFile(filepath.Join(outDir, "hello.txt"))
	if err != nil || !bytes.Equal(gotInline, inlinePayload) {
		t.Fatalf("hello.txt mismatch: got=%q err=%v", gotInline, err)
	}
	gotDirect, err := os.ReadFile(filepath.Join(outDir, "big.bin"))
	if err != nil || !bytes.Equal(gotDirect, directPayload) {
		t.Fatalf("big.bin mismatch: len=%d want=%d err=%v", len(gotDirect), len(directPayload), err)
	}
	gotNested, err := os.ReadFile(filepath.Join(outDir, "sub", "nested.txt"))
	if err != nil || !bytes.Equal(gotNested, nestedPayload) {
		t.Fatalf("sub/nested.txt mismatch: got=%q err=%v", gotNested, err)
	}

	symRaw, err := os.ReadFile(filepath.Join(outDir, "f2fs-symlinks.json"))
	if err != nil {
		t.Fatalf("read f2fs-symlinks.json: %v", err)
	}
	var syms []symlinkRecord
	if err := json.Unmarshal(symRaw, &syms); err != nil {
		t.Fatalf("unmarshal symlinks: %v", err)
	}
	if len(syms) != 1 || syms[0].Path != "sub/link_hello" || syms[0].Target != linkTarget {
		t.Fatalf("unexpected symlinks record: %+v", syms)
	}

	// Non-F2FS file should be rejected cleanly.
	nonF2FS := filepath.Join(tmp, "not_f2fs.img")
	_ = os.WriteFile(nonF2FS, make([]byte, 8192), 0o644)
	if IsF2FSFile(nonF2FS) {
		t.Fatal("IsF2FSFile returned true for zeroed non-F2FS file")
	}
	if _, err := InspectF2FS(nonF2FS); err == nil {
		t.Fatal("expected InspectF2FS error on non-F2FS file")
	}
}

func TestF2FSCheckpointPayloadAndBoundsGuards(t *testing.T) {
	// Verify cp_payload > 0 reads NAT bitmap from block 0 hdr[192:] (non-large-NAT),
	// and rejects huge cp_payload values cleanly without OOM panic.
	img := make([]byte, 16*F2FSBlockSize)
	sb := img[sbPrimaryOffset : sbPrimaryOffset+sbStructSize]
	binary.LittleEndian.PutUint32(sb[0:4], F2FSMagic)
	binary.LittleEndian.PutUint32(sb[12:16], 12) // 4096 block size
	binary.LittleEndian.PutUint32(sb[16:20], 9)  // 512 blocks/seg
	binary.LittleEndian.PutUint64(sb[24:32], 16) // blockCount
	binary.LittleEndian.PutUint32(sb[32:36], 2)  // segmentCount
	binary.LittleEndian.PutUint32(sb[36:40], 1)  // segmentCountCkpt
	binary.LittleEndian.PutUint32(sb[56:60], 2)  // cpBlkAddr
	binary.LittleEndian.PutUint32(sb[76:80], 3)  // rootIno
	binary.LittleEndian.PutUint32(sb[1204:1208], 1) // cpPayload = 1

	cpBlk := img[2*F2FSBlockSize : 3*F2FSBlockSize]
	binary.LittleEndian.PutUint64(cpBlk[0:8], 7)    // ver
	binary.LittleEndian.PutUint32(cpBlk[136:140], 2) // cpPackTotalBlocks
	binary.LittleEndian.PutUint32(cpBlk[156:160], 4096) // sitVerBitmapSize (in payload block)
	binary.LittleEndian.PutUint32(cpBlk[160:164], 4)    // natVerBitmapSize (in hdr[192:])
	cpBlk[192] = 0xA5
	cpBlk[193] = 0x5A

	fs := &f2fsFS{
		ra:   bytes.NewReader(img),
		size: int64(len(img)),
		sb: &superBlock{
			blockSize:  F2FSBlockSize,
			blockCount: 16,
			cpBlkAddr:  2,
			cpPayload:  1,
		},
	}
	cp, err := parseCheckpointAt(fs, 2)
	if err != nil {
		t.Fatalf("parseCheckpointAt(cp_payload=1) failed: %v", err)
	}
	if len(cp.natBitmap) != 4 || cp.natBitmap[0] != 0xA5 || cp.natBitmap[1] != 0x5A {
		t.Fatalf("expected NAT bitmap from block 0 hdr[192:], got %x", cp.natBitmap)
	}

	// Oversized cp_payload must fail safely instead of OOM panicking.
	fs.sb.cpPayload = maxCPPayloadBlocks + 100
	if _, err := parseCheckpointAt(fs, 2); err == nil {
		t.Fatal("expected oversized cpPayload to be rejected")
	}
}
