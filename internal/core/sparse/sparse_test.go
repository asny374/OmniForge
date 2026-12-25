package sparse

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/binary"
	"os"
	"path/filepath"
	"testing"
)

func TestInspectReaderRejectsTruncatedSparseHeader(t *testing.T) {
	var prefix [4]byte
	binary.LittleEndian.PutUint32(prefix[:], Magic)
	if _, sparse, err := InspectReader(bytes.NewReader(prefix[:])); !sparse || err == nil {
		t.Fatalf("truncated Sparse header treated as Raw: sparse=%v err=%v", sparse, err)
	}
}

func TestSparseEncodeDecodeRoundtripWithChineseSpacePath(t *testing.T) {
	workDir := filepath.Join(t.TempDir(), "稀疏镜像 测试目录", "Sub With Spaces")
	if err := os.MkdirAll(workDir, 0o755); err != nil {
		t.Fatal(err)
	}

	const blockSize = 4096
	// Construct a synthetic 12-block raw image mixing:
	//   blocks 0..1: random/structured RAW data
	//   blocks 2..4: all zeros (DONT_CARE)
	//   blocks 5..6: uniform 0xDEADBEEF pattern (FILL)
	//   blocks 7..8: RAW data
	//   blocks 9..11: trailing zeros (trailing DONT_CARE truncation check!)
	rawOrig := make([]byte, 12*blockSize)
	for i := 0; i < 2*blockSize; i++ {
		rawOrig[i] = byte((i * 31) & 0xFF)
	}
	for i := 5 * blockSize; i < 7*blockSize; i += 4 {
		binary.LittleEndian.PutUint32(rawOrig[i:i+4], 0xDEADBEEF)
	}
	for i := 7 * blockSize; i < 9*blockSize; i++ {
		rawOrig[i] = byte((i + 17) & 0xFF)
	}

	rawPath := filepath.Join(workDir, "原始 分区.img")
	sparsePath := filepath.Join(workDir, "稀疏 分区.simg")
	restoredPath := filepath.Join(workDir, "解回 分区.img")

	if err := os.WriteFile(rawPath, rawOrig, 0o644); err != nil {
		t.Fatal(err)
	}

	// Verify non-sparse returns isSparse == false cleanly
	_, isSp, err := Inspect(rawPath)
	if err != nil || isSp {
		t.Fatalf("expected raw image isSparse=false, got isSp=%v err=%v", isSp, err)
	}

	// Encode raw -> sparse
	if err := SparseFromFile(context.Background(), rawPath, sparsePath, blockSize, nil); err != nil {
		t.Fatalf("SparseFromFile failed: %v", err)
	}

	hdr, isSp, err := Inspect(sparsePath)
	if err != nil || !isSp {
		t.Fatalf("Inspect sparse failed: isSp=%v err=%v", isSp, err)
	}
	if hdr.TotalBlocks != 12 || hdr.UncompressedBytes != int64(len(rawOrig)) {
		t.Fatalf("unexpected header: %+v", hdr)
	}
	if hdr.TotalChunks != 5 {
		t.Fatalf("expected 5 coalesced chunks (RAW, DONT_CARE, FILL, RAW, DONT_CARE), got %d", hdr.TotalChunks)
	}

	// Sparse image must be significantly smaller than raw 48 KiB
	spInfo, err := os.Stat(sparsePath)
	if err != nil {
		t.Fatal(err)
	}
	if spInfo.Size() >= int64(len(rawOrig)) {
		t.Fatalf("expected sparse size < %d, got %d", len(rawOrig), spInfo.Size())
	}

	// Decode sparse -> raw
	var lastProgress int64
	if err := UnsparseToFile(context.Background(), sparsePath, restoredPath, func(written, _ int64) {
		lastProgress = written
	}); err != nil {
		t.Fatalf("UnsparseToFile failed: %v", err)
	}
	if lastProgress != int64(len(rawOrig)) {
		t.Fatalf("expected final progress %d, got %d", len(rawOrig), lastProgress)
	}

	restoredBytes, err := os.ReadFile(restoredPath)
	if err != nil {
		t.Fatal(err)
	}
	if sha256.Sum256(restoredBytes) != sha256.Sum256(rawOrig) || !bytes.Equal(restoredBytes, rawOrig) {
		t.Fatalf("restored raw image SHA-256 mismatch! len=%d vs %d", len(restoredBytes), len(rawOrig))
	}
	if err := UnsparseToFile(context.Background(), sparsePath, rawPath, nil); err == nil {
		t.Fatal("decoder accepted an existing source as its output")
	}
	if err := SparseFromFile(context.Background(), rawPath, rawPath, blockSize, nil); err == nil {
		t.Fatal("encoder accepted the source as its output")
	}
	rawAfter, err := os.ReadFile(rawPath)
	if err != nil || !bytes.Equal(rawAfter, rawOrig) {
		t.Fatal("original image was modified")
	}
}
