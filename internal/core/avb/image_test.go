package avb

import (
	"bytes"
	"context"
	"crypto/sha256"
	"crypto/sha512"
	"encoding/binary"
	"os"
	"path/filepath"
	"testing"

	"omniforge/internal/core/sparse"
)

func TestInspectRawAndSparseAVBFooter(t *testing.T) {
	const partitionSize = 4 * 4096
	data := make([]byte, partitionSize)
	const offset = 4096
	copy(data[offset:], "AVB0")
	binary.BigEndian.PutUint32(data[offset+4:], 1)
	binary.BigEndian.PutUint64(data[offset+112:], 7)
	tail := data[len(data)-64:]
	copy(tail, "AVBf")
	binary.BigEndian.PutUint32(tail[4:], 1)
	binary.BigEndian.PutUint64(tail[12:], 2048)
	binary.BigEndian.PutUint64(tail[20:], offset)
	binary.BigEndian.PutUint64(tail[28:], 256)
	dir := t.TempDir()
	raw := filepath.Join(dir, "带尾部.img")
	sparsePath := filepath.Join(dir, "带尾部-稀疏.img")
	if err := os.WriteFile(raw, data, 0644); err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	if err := sparse.SparseFromFile(ctx, raw, sparsePath, 4096, nil); err != nil {
		t.Fatal(err)
	}
	for _, file := range []string{raw, sparsePath} {
		report, err := InspectImage(ctx, file)
		if err != nil || report.Kind != "footer" || report.Footer == nil ||
			report.Footer.VBMetaOffset != offset || report.LogicalBytes != partitionSize ||
			report.Metadata == nil || report.Metadata.RollbackIndex != 7 || report.Sparse != (file == sparsePath) {
			t.Fatalf("not an expected AVB footer: %+v (%v)", report, err)
		}
	}
	if got, err := os.ReadFile(raw); err != nil || !bytes.Equal(data, got) {
		t.Fatalf("source image changed: %v", err)
	}
	binary.BigEndian.PutUint64(tail[20:], ^uint64(0))
	if err := os.WriteFile(raw, data, 0644); err != nil {
		t.Fatal(err)
	}
	if _, err := InspectImage(ctx, raw); err == nil {
		t.Fatal("out-of-range AVB footer accepted")
	}
}

func TestHashAuditChecksSaltAndBoundedImagePrefixes(t *testing.T) {
	image := []byte("partition datatail")
	want := sha256.Sum256([]byte("onepartition"))
	want512 := sha512.Sum512([]byte("twopartition data"))
	specs := []HashDescriptor{
		{Algorithm: "sha256", ImageBytes: 9, Salt: []byte("one"), Digest: want[:]},
		{Algorithm: "sha512", ImageBytes: 14, Salt: []byte("two"), Digest: want512[:]},
		{Algorithm: "sha256", ImageBytes: 9, Salt: []byte("wrong"), Digest: want[:]},
		{Algorithm: "sha256", ImageBytes: 1024, Digest: want[:]},
		{Algorithm: "sha256", ImageBytes: 9},
	}
	reader := bytes.NewReader(image)
	results, err := CheckHashes(context.Background(), reader, int64(len(image)), specs)
	if err != nil {
		t.Fatal(err)
	}
	expected := []string{"match", "match", "mismatch", "mismatch", "unchecked"}
	for i, want := range expected {
		if results[i].Status != want {
			t.Fatalf("descriptor %d: %+v", i, results[i])
		}
	}
	if reader.Len() != len("tail") {
		t.Fatalf("uncovered image tail was consumed: %d bytes left", reader.Len())
	}
}
