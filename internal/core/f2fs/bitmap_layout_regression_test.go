package f2fs

import (
	"bytes"
	"context"
	"encoding/binary"
	"os"
	"path/filepath"
	"testing"
)

// TestF2FSDentryBitmapUsesLittleEndianBitOrder verifies that directory entry
// validity bitmaps (inline and block dentries) are parsed using LSB-first bit
// ordering (Linux test_bit_le / mkfs.f2fs layout), while NAT version bitmaps
// continue using MSB-first ordering (Linux f2fs_test_bit).
func TestF2FSDentryBitmapUsesLittleEndianBitOrder(t *testing.T) {
	const (
		logBlocksPerSeg = 4
		blocksPerSeg    = 1 << logBlocksPerSeg // 16
		totalBlocks     = 160
		cpBlkAddr       = 16
		sitBlkAddr      = 48
		natBlkAddr      = 64
		ssaBlkAddr      = 96
		mainBlkAddr     = 112
	)
	img := make([]byte, totalBlocks*F2FSBlockSize)
	blkAt := func(blk uint32) []byte {
		off := int(blk) * F2FSBlockSize
		return img[off : off+F2FSBlockSize]
	}

	// Superblock
	sb := img[sbPrimaryOffset : sbPrimaryOffset+sbStructSize]
	binary.LittleEndian.PutUint32(sb[0:4], F2FSMagic)
	binary.LittleEndian.PutUint16(sb[4:6], 1)
	binary.LittleEndian.PutUint16(sb[6:8], 16)
	binary.LittleEndian.PutUint32(sb[8:12], 9)
	binary.LittleEndian.PutUint32(sb[12:16], 3)
	binary.LittleEndian.PutUint32(sb[16:20], 12)
	binary.LittleEndian.PutUint32(sb[20:24], logBlocksPerSeg)
	binary.LittleEndian.PutUint32(sb[24:28], 1)
	binary.LittleEndian.PutUint32(sb[28:32], 1)
	binary.LittleEndian.PutUint64(sb[36:44], totalBlocks)
	binary.LittleEndian.PutUint32(sb[48:52], 9)
	binary.LittleEndian.PutUint32(sb[52:56], 2)
	binary.LittleEndian.PutUint32(sb[56:60], 1)
	binary.LittleEndian.PutUint32(sb[60:64], 2)
	binary.LittleEndian.PutUint32(sb[64:68], 1)
	binary.LittleEndian.PutUint32(sb[68:72], 3)
	binary.LittleEndian.PutUint32(sb[72:76], 16)
	binary.LittleEndian.PutUint32(sb[76:80], cpBlkAddr)
	binary.LittleEndian.PutUint32(sb[80:84], sitBlkAddr)
	binary.LittleEndian.PutUint32(sb[84:88], natBlkAddr)
	binary.LittleEndian.PutUint32(sb[88:92], ssaBlkAddr)
	binary.LittleEndian.PutUint32(sb[92:96], mainBlkAddr)
	binary.LittleEndian.PutUint32(sb[96:100], 3)

	// Checkpoint pack 1: NAT bitmap uses MSB-first bit 0 (0x80) -> NAT Set 1 (blk 80).
	cp := blkAt(cpBlkAddr)
	binary.LittleEndian.PutUint64(cp[0:8], 5)
	binary.LittleEndian.PutUint32(cp[136:140], 2)
	binary.LittleEndian.PutUint32(cp[156:160], 4) // sit_ver_bitmap_bytesize
	binary.LittleEndian.PutUint32(cp[160:164], 4) // nat_ver_bitmap_bytesize
	cp[196] = 0x80                                // MSB-first bit 0 set -> NAT Set 1
	binary.LittleEndian.PutUint64(blkAt(cpBlkAddr + 1)[0:8], 5)

	const (
		rootBlk       = mainBlkAddr + 0
		longFileIno   = 4
		longFileBlk   = mainBlkAddr + 1
		subDirIno     = 5
		subDirBlk     = mainBlkAddr + 2
		subDentryBlk  = mainBlkAddr + 3
		nestedFileIno = 6
		nestedFileBlk = mainBlkAddr + 4
	)

	natBlk := blkAt(natBlkAddr + blocksPerSeg)
	putNAT := func(nid, ino, blkAddr uint32) {
		off := nid * natEntrySize
		natBlk[off] = 1
		binary.LittleEndian.PutUint32(natBlk[off+1:off+5], ino)
		binary.LittleEndian.PutUint32(natBlk[off+5:off+9], blkAddr)
	}
	putNAT(3, 3, rootBlk)
	putNAT(longFileIno, longFileIno, longFileBlk)
	putNAT(subDirIno, subDirIno, subDirBlk)
	putNAT(nestedFileIno, nestedFileIno, nestedFileBlk)

	putDirEntryRaw := func(dentries, filenames []byte, slot int, ino uint32, name string, ftype uint8) {
		dOff := slot * sizeOfDirEntry
		binary.LittleEndian.PutUint32(dentries[dOff:dOff+4], 0xAABBCCDD)
		binary.LittleEndian.PutUint32(dentries[dOff+4:dOff+8], ino)
		binary.LittleEndian.PutUint16(dentries[dOff+8:dOff+10], uint16(len(name)))
		dentries[dOff+10] = ftype
		copy(filenames[slot*f2fsSlotLen:], []byte(name))
	}

	// Root inline dentry using exact Linux mkfs.f2fs LSB-first dentry_bitmap:
	//   slot 0: "." (1 slot)
	//   slot 1: ".." (1 slot)
	//   slots 2..4: "long_filename.txt" (17 bytes -> 3 slots)
	//   slot 5: "dir" (1 slot)
	// Occupied slots 0..5 -> bitmap[0] = 0b0011_1111 = 0x3F (LSB-first!).
	root := blkAt(rootBlk)
	binary.LittleEndian.PutUint16(root[0:2], modeDir|0o755)
	root[3] = inodeInlineDentry
	area := root[364:4052]
	nrInline := (len(area) * 8) / ((sizeOfDirEntry+f2fsSlotLen)*8 + 1)
	bmSize := (nrInline + 7) / 8
	resSize := len(area) - ((sizeOfDirEntry+f2fsSlotLen)*nrInline + bmSize)
	rBitmap := area[:bmSize]
	rDentries := area[bmSize+resSize : bmSize+resSize+nrInline*sizeOfDirEntry]
	rFilenames := area[bmSize+resSize+nrInline*sizeOfDirEntry : bmSize+resSize+nrInline*(sizeOfDirEntry+f2fsSlotLen)]
	rBitmap[0] = 0x3F // bits 0..5 LSB-first
	putDirEntryRaw(rDentries, rFilenames, 0, 3, ".", 2)
	putDirEntryRaw(rDentries, rFilenames, 1, 3, "..", 2)
	putDirEntryRaw(rDentries, rFilenames, 2, longFileIno, "long_filename.txt", 1)
	putDirEntryRaw(rDentries, rFilenames, 5, subDirIno, "dir", 2)

	// Inline file: long_filename.txt
	wantRootContent := []byte("real-linux-f2fs-inline-dentry")
	fLong := blkAt(longFileBlk)
	binary.LittleEndian.PutUint16(fLong[0:2], modeReg|0o644)
	fLong[3] = inodeInlineData
	binary.LittleEndian.PutUint64(fLong[16:24], uint64(len(wantRootContent)))
	copy(fLong[364:], wantRootContent)

	// Subdirectory with regular dentry block using exact Linux LSB-first dentry_bitmap:
	//   slot 0: "."
	//   slot 1: ".."
	//   slots 2..3: "dirfile.txt" (11 bytes -> 2 slots)
	// Occupied slots 0..3 -> dBlk[0] = 0b0000_1111 = 0x0F (LSB-first!).
	sub := blkAt(subDirBlk)
	binary.LittleEndian.PutUint16(sub[0:2], modeDir|0o755)
	binary.LittleEndian.PutUint64(sub[16:24], F2FSBlockSize)
	binary.LittleEndian.PutUint32(sub[360:364], subDentryBlk)

	dBlk := blkAt(subDentryBlk)
	dBlk[0] = 0x0F // bits 0..3 LSB-first
	sDentries := dBlk[30 : 30+nrDentryInBlock*sizeOfDirEntry]
	sFilenames := dBlk[30+nrDentryInBlock*sizeOfDirEntry : 4096]
	putDirEntryRaw(sDentries, sFilenames, 0, subDirIno, ".", 2)
	putDirEntryRaw(sDentries, sFilenames, 1, 3, "..", 2)
	putDirEntryRaw(sDentries, sFilenames, 2, nestedFileIno, "dirfile.txt", 1)

	wantNestedContent := []byte("real-linux-f2fs-block-dentry")
	fNested := blkAt(nestedFileBlk)
	binary.LittleEndian.PutUint16(fNested[0:2], modeReg|0o644)
	fNested[3] = inodeInlineData
	binary.LittleEndian.PutUint64(fNested[16:24], uint64(len(wantNestedContent)))
	copy(fNested[364:], wantNestedContent)

	tmp := t.TempDir()
	imgPath := filepath.Join(tmp, "linux_spec.f2fs.img")
	if err := os.WriteFile(imgPath, img, 0o644); err != nil {
		t.Fatalf("write image: %v", err)
	}
	outDir := filepath.Join(tmp, "out")
	res, err := ExtractF2FS(context.Background(), imgPath, outDir, nil)
	if err != nil {
		t.Fatalf("ExtractF2FS failed: %v", err)
	}
	if res.FilesExtracted != 2 || res.DirsExtracted != 1 {
		t.Fatalf("expected 2 files and 1 dir extracted from LSB-first dentry bitmaps, got %+v", res)
	}
	gotRoot, err := os.ReadFile(filepath.Join(outDir, "long_filename.txt"))
	if err != nil || !bytes.Equal(gotRoot, wantRootContent) {
		t.Fatalf("long_filename.txt mismatch: got=%q err=%v", gotRoot, err)
	}
	gotNested, err := os.ReadFile(filepath.Join(outDir, "dir", "dirfile.txt"))
	if err != nil || !bytes.Equal(gotNested, wantNestedContent) {
		t.Fatalf("dir/dirfile.txt mismatch: got=%q err=%v", gotNested, err)
	}
}

// TestF2FSLargeNatBitmapWithCPPayloadStartsAtBlock0Offset196 verifies Linux
// fs/f2fs/f2fs.h __bitmap_ptr semantics when CP_LARGE_NAT_BITMAP_FLAG is set:
// the NAT version bitmap always starts at offset 192 + 4 = 196 inside checkpoint
// block 0 and spans continuously into payload blocks (cpBlkAddr+1 ..) when
// 196 + nat_ver_bitmap_bytesize > 4096.
func TestF2FSLargeNatBitmapWithCPPayloadStartsAtBlock0Offset196(t *testing.T) {
	t.Run("spans_block0_and_payload_block1", func(t *testing.T) {
		img := make([]byte, 16*F2FSBlockSize)
		const cpBlkAddr = 2
		hdr := img[cpBlkAddr*F2FSBlockSize : (cpBlkAddr+1)*F2FSBlockSize]
		payload1 := img[(cpBlkAddr+1)*F2FSBlockSize : (cpBlkAddr+2)*F2FSBlockSize]

		binary.LittleEndian.PutUint64(hdr[0:8], 11)
		binary.LittleEndian.PutUint32(hdr[132:136], cpLargeNatBitmapFlag)
		binary.LittleEndian.PutUint32(hdr[136:140], 3)    // hdr + payload1 + footer
		binary.LittleEndian.PutUint32(hdr[156:160], 64)   // sit_ver_bitmap_bytesize
		binary.LittleEndian.PutUint32(hdr[160:164], 4096) // nat_ver_bitmap_bytesize: 3900B in blk0 + 196B in blk1
		// Footer version at cpBlkAddr + 2
		binary.LittleEndian.PutUint64(img[(cpBlkAddr+2)*F2FSBlockSize:(cpBlkAddr+2)*F2FSBlockSize+8], 11)

		// Per Linux __bitmap_ptr: NAT bitmap starts at hdr[196] (offset 192 + sizeof(__le32)).
		hdr[196] = 0x80      // natBitmap[0]
		hdr[4095] = 0x01     // natBitmap[3899] (last byte of block 0)
		payload1[0] = 0xA5   // natBitmap[3900] (first byte of payload block 1)
		payload1[195] = 0x5A // natBitmap[4095] (last byte of NAT bitmap)
		payload1[196] = 0xEE // first byte of SIT bitmap (must not be included)

		fs := &f2fsFS{
			ra:   bytes.NewReader(img),
			size: int64(len(img)),
			sb: &superBlock{
				blockSize:  F2FSBlockSize,
				blockCount: 16,
				cpBlkAddr:  cpBlkAddr,
				cpPayload:  1,
			},
		}
		cp, err := parseCheckpointAt(fs, cpBlkAddr)
		if err != nil {
			t.Fatalf("parseCheckpointAt failed: %v", err)
		}
		if len(cp.natBitmap) != 4096 {
			t.Fatalf("expected 4096-byte NAT bitmap, got %d bytes", len(cp.natBitmap))
		}
		if cp.natBitmap[0] != 0x80 || cp.natBitmap[3899] != 0x01 || cp.natBitmap[3900] != 0xA5 || cp.natBitmap[4095] != 0x5A {
			t.Fatalf("NAT bitmap misaligned across block0+payload1: [0]=0x%02x [3899]=0x%02x [3900]=0x%02x [4095]=0x%02x",
				cp.natBitmap[0], cp.natBitmap[3899], cp.natBitmap[3900], cp.natBitmap[4095])
		}
	})

	t.Run("fits_inside_block0_with_cp_payload_gt_0", func(t *testing.T) {
		img := make([]byte, 16*F2FSBlockSize)
		const cpBlkAddr = 2
		hdr := img[cpBlkAddr*F2FSBlockSize : (cpBlkAddr+1)*F2FSBlockSize]
		payload1 := img[(cpBlkAddr+1)*F2FSBlockSize : (cpBlkAddr+2)*F2FSBlockSize]

		binary.LittleEndian.PutUint64(hdr[0:8], 12)
		binary.LittleEndian.PutUint32(hdr[132:136], cpLargeNatBitmapFlag)
		binary.LittleEndian.PutUint32(hdr[136:140], 3)
		binary.LittleEndian.PutUint32(hdr[156:160], 4000) // large SIT forces cp_payload=1
		binary.LittleEndian.PutUint32(hdr[160:164], 64)   // NAT bitmap fits wholly in block 0 [196:260]
		binary.LittleEndian.PutUint64(img[(cpBlkAddr+2)*F2FSBlockSize:(cpBlkAddr+2)*F2FSBlockSize+8], 12)

		hdr[196] = 0xC0
		hdr[259] = 0x33
		payload1[0] = 0xFF // belongs to SIT bitmap, NOT NAT bitmap

		fs := &f2fsFS{
			ra:   bytes.NewReader(img),
			size: int64(len(img)),
			sb: &superBlock{
				blockSize:  F2FSBlockSize,
				blockCount: 16,
				cpBlkAddr:  cpBlkAddr,
				cpPayload:  1,
			},
		}
		cp, err := parseCheckpointAt(fs, cpBlkAddr)
		if err != nil {
			t.Fatalf("parseCheckpointAt failed: %v", err)
		}
		if len(cp.natBitmap) != 64 || cp.natBitmap[0] != 0xC0 || cp.natBitmap[63] != 0x33 {
			t.Fatalf("expected 64-byte NAT bitmap from block 0 hdr[196:260], got len=%d [0]=0x%02x [63]=0x%02x",
				len(cp.natBitmap), cp.natBitmap[0], cp.natBitmap[len(cp.natBitmap)-1])
		}
	})

	t.Run("end_to_end_extract_with_large_nat_and_cp_payload", func(t *testing.T) {
		const (
			logBlocksPerSeg = 4
			blocksPerSeg    = 1 << logBlocksPerSeg // 16
			totalBlocks     = 160
			cpBlkAddr       = 16
			sitBlkAddr      = 48
			natBlkAddr      = 64
			ssaBlkAddr      = 96
			mainBlkAddr     = 112
		)
		img := make([]byte, totalBlocks*F2FSBlockSize)
		blkAt := func(blk uint32) []byte {
			off := int(blk) * F2FSBlockSize
			return img[off : off+F2FSBlockSize]
		}

		sb := img[sbPrimaryOffset : sbPrimaryOffset+sbStructSize]
		binary.LittleEndian.PutUint32(sb[0:4], F2FSMagic)
		binary.LittleEndian.PutUint16(sb[4:6], 1)
		binary.LittleEndian.PutUint16(sb[6:8], 16)
		binary.LittleEndian.PutUint32(sb[8:12], 9)
		binary.LittleEndian.PutUint32(sb[12:16], 3)
		binary.LittleEndian.PutUint32(sb[16:20], 12)
		binary.LittleEndian.PutUint32(sb[20:24], logBlocksPerSeg)
		binary.LittleEndian.PutUint32(sb[24:28], 1)
		binary.LittleEndian.PutUint32(sb[28:32], 1)
		binary.LittleEndian.PutUint64(sb[36:44], totalBlocks)
		binary.LittleEndian.PutUint32(sb[48:52], 9)
		binary.LittleEndian.PutUint32(sb[52:56], 2)
		binary.LittleEndian.PutUint32(sb[56:60], 1)
		binary.LittleEndian.PutUint32(sb[60:64], 2)
		binary.LittleEndian.PutUint32(sb[64:68], 1)
		binary.LittleEndian.PutUint32(sb[68:72], 3)
		binary.LittleEndian.PutUint32(sb[72:76], 16)
		binary.LittleEndian.PutUint32(sb[76:80], cpBlkAddr)
		binary.LittleEndian.PutUint32(sb[80:84], sitBlkAddr)
		binary.LittleEndian.PutUint32(sb[84:88], natBlkAddr)
		binary.LittleEndian.PutUint32(sb[88:92], ssaBlkAddr)
		binary.LittleEndian.PutUint32(sb[92:96], mainBlkAddr)
		binary.LittleEndian.PutUint32(sb[96:100], 3)
		binary.LittleEndian.PutUint32(sb[1664:1668], 1) // cp_payload = 1

		// Active checkpoint with CP_LARGE_NAT_BITMAP_FLAG + cp_payload=1.
		// NAT block 0 bit is set in block 0 hdr[196] = 0x80 while payload block 1 is zeroed.
		// Without the fix, lookupNAT reads payload1[0] (0x00) and fails to resolve root inode in NAT Set 1.
		cp := blkAt(cpBlkAddr)
		binary.LittleEndian.PutUint64(cp[0:8], 9)
		binary.LittleEndian.PutUint32(cp[132:136], cpLargeNatBitmapFlag)
		binary.LittleEndian.PutUint32(cp[136:140], 3)    // hdr + payload1 + footer
		binary.LittleEndian.PutUint32(cp[156:160], 64)   // sit_ver_bitmap_bytesize
		binary.LittleEndian.PutUint32(cp[160:164], 4096) // nat_ver_bitmap_bytesize
		cp[196] = 0x80                                   // MSB-first bit 0 -> NAT Set 1
		binary.LittleEndian.PutUint64(blkAt(cpBlkAddr + 2)[0:8], 9)

		const (
			rootBlk = mainBlkAddr + 0
			fileIno = 4
			fileBlk = mainBlkAddr + 1
		)
		natSet1 := blkAt(natBlkAddr + blocksPerSeg)
		putNAT := func(nid, ino, blkAddr uint32) {
			off := nid * natEntrySize
			natSet1[off] = 1
			binary.LittleEndian.PutUint32(natSet1[off+1:off+5], ino)
			binary.LittleEndian.PutUint32(natSet1[off+5:off+9], blkAddr)
		}
		putNAT(3, 3, rootBlk)
		putNAT(fileIno, fileIno, fileBlk)

		root := blkAt(rootBlk)
		binary.LittleEndian.PutUint16(root[0:2], modeDir|0o755)
		root[3] = inodeInlineDentry
		area := root[364:4052]
		nrInline := (len(area) * 8) / ((sizeOfDirEntry+f2fsSlotLen)*8 + 1)
		bmSize := (nrInline + 7) / 8
		resSize := len(area) - ((sizeOfDirEntry+f2fsSlotLen)*nrInline + bmSize)
		rBitmap := area[:bmSize]
		rDentries := area[bmSize+resSize : bmSize+resSize+nrInline*sizeOfDirEntry]
		rFilenames := area[bmSize+resSize+nrInline*sizeOfDirEntry : bmSize+resSize+nrInline*(sizeOfDirEntry+f2fsSlotLen)]
		rBitmap[0] = 0x01 // slot 0 LSB-first
		binary.LittleEndian.PutUint32(rDentries[4:8], fileIno)
		binary.LittleEndian.PutUint16(rDentries[8:10], 6)
		rDentries[10] = 1
		copy(rFilenames[0:6], []byte("ok.txt"))

		want := []byte("large-nat-cp-payload-ok")
		f := blkAt(fileBlk)
		binary.LittleEndian.PutUint16(f[0:2], modeReg|0o644)
		f[3] = inodeInlineData
		binary.LittleEndian.PutUint64(f[16:24], uint64(len(want)))
		copy(f[364:], want)

		tmp := t.TempDir()
		imgPath := filepath.Join(tmp, "large_nat.f2fs.img")
		if err := os.WriteFile(imgPath, img, 0o644); err != nil {
			t.Fatalf("write image: %v", err)
		}
		outDir := filepath.Join(tmp, "out")
		res, err := ExtractF2FS(context.Background(), imgPath, outDir, nil)
		if err != nil {
			t.Fatalf("ExtractF2FS failed: %v", err)
		}
		if res.FilesExtracted != 1 {
			t.Fatalf("expected 1 file extracted, got %+v", res)
		}
		got, err := os.ReadFile(filepath.Join(outDir, "ok.txt"))
		if err != nil || !bytes.Equal(got, want) {
			t.Fatalf("ok.txt mismatch: got=%q err=%v", got, err)
		}
	})
}
