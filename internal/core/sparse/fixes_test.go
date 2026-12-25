package sparse

import (
	"bytes"
	"context"
	"encoding/binary"
	"hash/crc32"
	"os"
	"path/filepath"
	"testing"

	"omniforge/internal/core/apperr"
)

func buildSparseWithChecksums(blockSize uint32, rawBlock, fillPat []byte, chunkCRC, hdrCRC uint32) []byte {
	var buf bytes.Buffer
	hdr := rawFileHeader{
		Magic:           Magic,
		MajorVersion:    1,
		MinorVersion:    0,
		FileHeaderSize:  stdFileHeaderSize,
		ChunkHeaderSize: stdChunkHeaderSize,
		BlockSize:       blockSize,
		TotalBlocks:     3,
		TotalChunks:     4,
		ImageChecksum:   hdrCRC,
	}
	_ = binary.Write(&buf, binary.LittleEndian, &hdr)
	// Chunk 0: RAW (1 block)
	_ = binary.Write(&buf, binary.LittleEndian, rawChunkHeader{ChunkType: ChunkTypeRaw, ChunkSz: 1, TotalSz: uint32(stdChunkHeaderSize) + blockSize})
	buf.Write(rawBlock)
	// Chunk 1: DONT_CARE (1 block -> zeros)
	_ = binary.Write(&buf, binary.LittleEndian, rawChunkHeader{ChunkType: ChunkTypeDontCare, ChunkSz: 1, TotalSz: uint32(stdChunkHeaderSize)})
	// Chunk 2: FILL (1 block)
	_ = binary.Write(&buf, binary.LittleEndian, rawChunkHeader{ChunkType: ChunkTypeFill, ChunkSz: 1, TotalSz: uint32(stdChunkHeaderSize) + 4})
	buf.Write(fillPat)
	// Chunk 3: CRC32
	_ = binary.Write(&buf, binary.LittleEndian, rawChunkHeader{ChunkType: ChunkTypeCRC32, ChunkSz: 0, TotalSz: uint32(stdChunkHeaderSize) + 4})
	_ = binary.Write(&buf, binary.LittleEndian, chunkCRC)
	return buf.Bytes()
}

func TestSparseCRC32ChunkAndImageChecksumVerification(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	const bs = 4096

	rawBlk := bytes.Repeat([]byte{0x12, 0x34, 0x56, 0x78}, bs/4)
	zeroBlk := make([]byte, bs)
	fillPat := []byte{0xDE, 0xAD, 0xBE, 0xEF}
	fillBlk := bytes.Repeat(fillPat, bs/4)

	fullLogical := append(append(append([]byte(nil), rawBlk...), zeroBlk...), fillBlk...)
	wantCRC := crc32.ChecksumIEEE(fullLogical)

	// 1. Valid ChunkTypeCRC32 and hdr.ImageChecksum succeed.
	validPath := filepath.Join(dir, "valid.simg")
	if err := os.WriteFile(validPath, buildSparseWithChecksums(bs, rawBlk, fillPat, wantCRC, wantCRC), 0o644); err != nil {
		t.Fatal(err)
	}
	outOK := filepath.Join(dir, "out_ok.raw")
	if err := UnsparseToFile(ctx, validPath, outOK, nil); err != nil {
		t.Fatalf("expected valid CRC32 sparse decode to succeed, got %v", err)
	}
	got, err := os.ReadFile(outOK)
	if err != nil || !bytes.Equal(got, fullLogical) {
		t.Fatalf("decoded output mismatch")
	}

	// 2. Mismatched ChunkTypeCRC32 must fail with CodeCorruptedInput.
	badChunkPath := filepath.Join(dir, "bad_chunk_crc.simg")
	if err := os.WriteFile(badChunkPath, buildSparseWithChecksums(bs, rawBlk, fillPat, wantCRC^1, 0), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := UnsparseToFile(ctx, badChunkPath, filepath.Join(dir, "out_bad1.raw"), nil); err == nil || apperr.ToPublic(err).Code != apperr.CodeCorruptedInput {
		t.Fatalf("expected CodeCorruptedInput on ChunkTypeCRC32 mismatch, got %v", err)
	}

	// 3. Mismatched hdr.ImageChecksum must fail with CodeCorruptedInput.
	badHdrPath := filepath.Join(dir, "bad_hdr_crc.simg")
	if err := os.WriteFile(badHdrPath, buildSparseWithChecksums(bs, rawBlk, fillPat, wantCRC, wantCRC^0xFF), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := UnsparseToFile(ctx, badHdrPath, filepath.Join(dir, "out_bad2.raw"), nil); err == nil || apperr.ToPublic(err).Code != apperr.CodeCorruptedInput {
		t.Fatalf("expected CodeCorruptedInput on ImageChecksum mismatch, got %v", err)
	}
}

func TestSparseEncodeUnalignedFinalBlock(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	raw := make([]byte, 4096+123)
	for i := range raw {
		raw[i] = byte((i*7 + 3) & 0xFF)
	}
	rawPath := filepath.Join(dir, "unaligned.raw")
	spPath := filepath.Join(dir, "unaligned.simg")
	outPath := filepath.Join(dir, "restored.raw")
	if err := os.WriteFile(rawPath, raw, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := SparseFromFile(ctx, rawPath, spPath, 4096, nil); err != nil {
		t.Fatalf("SparseFromFile unaligned tail failed: %v", err)
	}
	if err := UnsparseToFile(ctx, spPath, outPath, nil); err != nil {
		t.Fatalf("UnsparseToFile failed: %v", err)
	}
	got, err := os.ReadFile(outPath)
	if err != nil {
		t.Fatal(err)
	}
	want := append(append([]byte(nil), raw...), make([]byte, 4096-123)...)
	if !bytes.Equal(got, want) {
		t.Fatalf("unaligned roundtrip mismatch: len=%d want=%d", len(got), len(want))
	}
}
