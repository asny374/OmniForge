package payload

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/binary"
	"fmt"
	"hash/crc32"
	"math"
	"path/filepath"
	"sync/atomic"
	"testing"

	"omniforge/internal/core/apperr"
)

func TestPayloadOverflowBoundsCollisionAndReservedNames(t *testing.T) {
	ctx := context.Background()
	root := t.TempDir()
	block := bytes.Repeat([]byte("X"), 4096)

	// 1. Extent StartBlock overflow -> CodeCorruptedInput
	mOverflow := &DeltaArchiveManifest{
		BlockSize: 4096,
		Partitions: []PartitionUpdate{{
			PartitionName:    "boot",
			NewPartitionInfo: &PartitionInfoMeta{Size: 4096},
			Operations: []InstallOperation{{
				Type:       OpZero,
				DstExtents: []Extent{{StartBlock: math.MaxUint64 / 2, NumBlocks: 1}},
			}},
		}},
	}
	pOverflow := filepath.Join(root, "overflow.bin")
	buildCustomPayload(t, mOverflow, nil, pOverflow)
	if _, err := ExtractPartitions(ctx, pOverflow, nil, filepath.Join(root, "out-ovf"), ExtractOptions{}, nil); err == nil || apperr.ToPublic(err).Code != apperr.CodeCorruptedInput {
		t.Fatalf("expected CodeCorruptedInput on extent overflow, got %v", err)
	}

	// 2. Extent beyond declaredSize -> CodeCorruptedInput
	mOutOfPart := &DeltaArchiveManifest{
		BlockSize: 4096,
		Partitions: []PartitionUpdate{{
			PartitionName:    "boot",
			NewPartitionInfo: &PartitionInfoMeta{Size: 4096},
			Operations: []InstallOperation{{
				Type:       OpZero,
				DstExtents: []Extent{{StartBlock: 1, NumBlocks: 1}},
			}},
		}},
	}
	pOutOfPart := filepath.Join(root, "oob_part.bin")
	buildCustomPayload(t, mOutOfPart, nil, pOutOfPart)
	if _, err := ExtractPartitions(ctx, pOutOfPart, nil, filepath.Join(root, "out-oob"), ExtractOptions{}, nil); err == nil || apperr.ToPublic(err).Code != apperr.CodeCorruptedInput {
		t.Fatalf("expected CodeCorruptedInput on extent exceeding declaredSize, got %v", err)
	}

	// 3. DataOffset + DataLength > srcSize -> CodeCorruptedInput
	mDataOOB := &DeltaArchiveManifest{
		BlockSize: 4096,
		Partitions: []PartitionUpdate{{
			PartitionName:    "boot",
			NewPartitionInfo: &PartitionInfoMeta{Size: 4096},
			Operations: []InstallOperation{{
				Type:       OpReplace,
				DataOffset: 0,
				DataLength: 8192,
				DstExtents: []Extent{{StartBlock: 0, NumBlocks: 1}},
			}},
		}},
	}
	pDataOOB := filepath.Join(root, "data_oob.bin")
	buildCustomPayload(t, mDataOOB, block, pDataOOB)
	if _, err := ExtractPartitions(ctx, pDataOOB, nil, filepath.Join(root, "out-doob"), ExtractOptions{}, nil); err == nil || apperr.ToPublic(err).Code != apperr.CodeCorruptedInput {
		t.Fatalf("expected CodeCorruptedInput on DataLength > srcSize, got %v", err)
	}

	// 4. Case-insensitive duplicate partition names -> CodeInvalidPath
	mDup := &DeltaArchiveManifest{
		BlockSize: 4096,
		Partitions: []PartitionUpdate{
			{PartitionName: "boot", NewPartitionInfo: &PartitionInfoMeta{Size: 4096}, Operations: []InstallOperation{{Type: OpZero, DstExtents: []Extent{{StartBlock: 0, NumBlocks: 1}}}}},
			{PartitionName: "BOOT", NewPartitionInfo: &PartitionInfoMeta{Size: 4096}, Operations: []InstallOperation{{Type: OpZero, DstExtents: []Extent{{StartBlock: 0, NumBlocks: 1}}}}},
		},
	}
	pDup := filepath.Join(root, "dup.bin")
	buildCustomPayload(t, mDup, nil, pDup)
	if _, err := ExtractPartitions(ctx, pDup, nil, filepath.Join(root, "out-dup"), ExtractOptions{Workers: 2}, nil); err == nil || apperr.ToPublic(err).Code != apperr.CodeInvalidPath {
		t.Fatalf("expected CodeInvalidPath on case-insensitive duplicate partition names, got %v", err)
	}

	// 5. Windows reserved partition name -> CodeInvalidPath
	mRes := &DeltaArchiveManifest{
		BlockSize: 4096,
		Partitions: []PartitionUpdate{
			{PartitionName: "CON", NewPartitionInfo: &PartitionInfoMeta{Size: 4096}, Operations: []InstallOperation{{Type: OpZero, DstExtents: []Extent{{StartBlock: 0, NumBlocks: 1}}}}},
		},
	}
	pRes := filepath.Join(root, "reserved.bin")
	buildCustomPayload(t, mRes, nil, pRes)
	if _, err := ExtractPartitions(ctx, pRes, nil, filepath.Join(root, "out-res"), ExtractOptions{}, nil); err == nil || apperr.ToPublic(err).Code != apperr.CodeInvalidPath {
		t.Fatalf("expected CodeInvalidPath on Windows reserved partition name, got %v", err)
	}
}

func TestPayloadEmptyHashVerifiedFalseAndConcurrentCallbacks(t *testing.T) {
	ctx := context.Background()
	root := t.TempDir()

	block := bytes.Repeat([]byte("Z"), 4096)
	opHash := sha256.Sum256(block)
	var parts []PartitionUpdate
	for i := 0; i < 6; i++ {
		parts = append(parts, PartitionUpdate{
			PartitionName:    fmt.Sprintf("part_%d", i),
			NewPartitionInfo: &PartitionInfoMeta{Size: 4096}, // empty Hash!
			Operations: []InstallOperation{{
				Type:           OpReplace,
				DataOffset:     0,
				DataLength:     4096,
				DstExtents:     []Extent{{StartBlock: 0, NumBlocks: 1}},
				DataSHA256Hash: opHash[:],
			}},
		})
	}
	pPath := filepath.Join(root, "nohash.bin")
	buildCustomPayload(t, &DeltaArchiveManifest{BlockSize: 4096, Partitions: parts}, block, pPath)

	var doneSeen []string
	var progCount atomic.Int32
	rep, err := ExtractPartitions(ctx, pPath, nil, filepath.Join(root, "out-nohash"), ExtractOptions{
		Workers: 4,
		OnPartitionDone: func(p ExtractedPartition) {
			// Safe unsynchronized slice append relies on ExtractPartitions callbackMu.
			doneSeen = append(doneSeen, p.Name)
		},
	}, func(_ float64, _ string) {
		progCount.Add(1)
	})
	if err != nil {
		t.Fatalf("ExtractPartitions failed: %v", err)
	}
	if len(doneSeen) != 6 {
		t.Fatalf("expected 6 OnPartitionDone callbacks, got %d", len(doneSeen))
	}
	for _, p := range rep.Partitions {
		if p.Verified {
			t.Fatalf("expected Verified=false when declared hash is empty for %s", p.Name)
		}
	}
	if progCount.Load() < 6 {
		t.Fatalf("expected progress callbacks, got %d", progCount.Load())
	}
}

func TestXZRejectsOversizedDictAndResetsDictPos(t *testing.T) {
	// 1. parseXZBlockFilters rejects dictProp == 40 (4 GiB) and dictProp == 29 (96 MiB).
	for _, dictProp := range []byte{29, 30, 40} {
		body := []byte{0x00, 0x21, 0x01, dictProp}
		_, err := parseXZBlockFilters(body)
		if err == nil {
			t.Fatalf("expected parseXZBlockFilters to reject dictProp=%d", dictProp)
		}
		if pub := apperr.ToPublic(err); pub.Code != apperr.CodeUnsupportedFormat {
			t.Fatalf("expected CodeUnsupportedFormat for dictProp=%d, got %+v", dictProp, pub)
		}
	}
	// dictProp == 28 is 64 MiB (exact max supported).
	sz, err := parseXZBlockFilters([]byte{0x00, 0x21, 0x01, 28})
	if err != nil || sz != 64<<20 {
		t.Fatalf("expected 64 MiB accepted for dictProp=28, got sz=%d err=%v", sz, err)
	}

	// 2. lzmaRingDict.reset() resets dictPos to 0 while keeping totalOut accurate.
	var out bytes.Buffer
	d := newRingDict(4096, &out)
	if err := d.writeRaw([]byte("12345")); err != nil {
		t.Fatal(err)
	}
	if d.dictPos != 5 {
		t.Fatalf("expected dictPos=5, got %d", d.dictPos)
	}
	if err := d.flush(); err != nil {
		t.Fatal(err)
	}
	d.reset()
	if d.dictPos != 0 || d.totalOut != 5 {
		t.Fatalf("after reset expected dictPos=0 totalOut=5, got dictPos=%d totalOut=%d", d.dictPos, d.totalOut)
	}
	if err := d.putByte('X'); err != nil {
		t.Fatal(err)
	}
	if d.dictPos != 1 {
		t.Fatalf("expected dictPos=1 after putByte, got %d", d.dictPos)
	}

	// 3. Multi-chunk LZMA2 stream with dictionary reset (0x01 followed by 0x01).
	var xz bytes.Buffer
	hdr := []byte{0xFD, '7', 'z', 'X', 'Z', 0x00, 0x00, 0x01}
	xz.Write(hdr)
	var crcBuf [4]byte
	binary.LittleEndian.PutUint32(crcBuf[:], crc32.ChecksumIEEE(hdr[6:8]))
	xz.Write(crcBuf[:])
	blockHdr := []byte{0x02, 0x00, 0x21, 0x01, 0x00, 0x00, 0x00, 0x00, 0, 0, 0, 0}
	binary.LittleEndian.PutUint32(blockHdr[8:12], crc32.ChecksumIEEE(blockHdr[0:8]))
	xz.Write(blockHdr)
	var l2 bytes.Buffer
	l2.Write([]byte{0x01, 0x00, 0x02, 'A', 'B', 'C'})
	l2.Write([]byte{0x01, 0x00, 0x01, 'D', 'E'})
	l2.WriteByte(0x00)
	xz.Write(l2.Bytes())
	for pad := (4 - (l2.Len() % 4)) % 4; pad > 0; pad-- {
		xz.WriteByte(0x00)
	}
	binary.LittleEndian.PutUint32(crcBuf[:], crc32.ChecksumIEEE([]byte("ABCDE")))
	xz.Write(crcBuf[:])
	unpadded := uint64(len(blockHdr) + l2.Len() + 4)
	var idx bytes.Buffer
	idx.Write([]byte{0x00, 0x01})
	var vbuf [10]byte
	idx.Write(vbuf[:binary.PutUvarint(vbuf[:], unpadded)])
	idx.Write(vbuf[:binary.PutUvarint(vbuf[:], 5)])
	for idx.Len()%4 != 0 {
		idx.WriteByte(0x00)
	}
	binary.LittleEndian.PutUint32(crcBuf[:], crc32.ChecksumIEEE(idx.Bytes()))
	idx.Write(crcBuf[:])
	xz.Write(idx.Bytes())
	var footer [12]byte
	binary.LittleEndian.PutUint32(footer[4:8], uint32(idx.Len()/4-1))
	footer[8], footer[9] = 0x00, 0x01
	binary.LittleEndian.PutUint32(footer[0:4], crc32.ChecksumIEEE(footer[4:10]))
	footer[10], footer[11] = 'Y', 'Z'
	xz.Write(footer[:])

	var dec bytes.Buffer
	n, err := DecodeXZStream(&dec, bytes.NewReader(xz.Bytes()))
	if err != nil || n != 5 || dec.String() != "ABCDE" {
		t.Fatalf("multi-reset XZ decode mismatch: n=%d out=%q err=%v", n, dec.String(), err)
	}
}
