package fastboot

import (
	"bufio"
	"bytes"
	"context"
	"crypto/rand"
	"crypto/rsa"
	"encoding/binary"
	"os"
	"path/filepath"
	"testing"

	"omniforge/internal/core/sparse"
)

func makeMidFileFooterImage(totalSize int, payload, metadata []byte, footerVBMetaBytes uint64) []byte {
	img := make([]byte, totalSize)
	copy(img, payload)
	copy(img[4096:], metadata)
	footer := img[len(img)-avbFooterSize:]
	copy(footer, "AVBf")
	binary.BigEndian.PutUint32(footer[4:], 1)
	binary.BigEndian.PutUint64(footer[12:], uint64(len(payload)))
	binary.BigEndian.PutUint64(footer[20:], 4096)
	if footerVBMetaBytes == 0 {
		footerVBMetaBytes = uint64(len(metadata))
	}
	binary.BigEndian.PutUint64(footer[28:], footerVBMetaBytes)
	return img
}

func TestPreScanMidFileAVB0ResolvedInPass1(t *testing.T) {
	ctx := context.Background()
	childKey, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	payload := []byte("synthetic kernel + ramdisk payload")
	vbmetaBytes, _ := signedBaselineVBMeta(t, childKey, payload, true)

	// 2 MiB padded raw image: AVB0 sits at offset 4096, far outside the 512 KiB tail window [1.5 MiB, 2 MiB).
	const totalSize = 2 << 20
	// Also test avbtool-style 4 KiB-padded VBMetaBytes in the AVBf footer.
	paddedVBMetaLen := uint64((len(vbmetaBytes) + 4095) &^ 4095)
	rawImg := makeMidFileFooterImage(totalSize, payload, vbmetaBytes, paddedVBMetaLen)

	t.Run("RawWithOddReadChunks", func(t *testing.T) {
		ring := newTailRingBuffer(tailWindowBytes)
		out := make(map[string]preScannedFooter)
		// Deliberately use an odd chunk size (1003 bytes) so offset 4096 / "AVB0" splits across read boundaries!
		scratch := make([]byte, 1003)
		probe := bufio.NewReaderSize(bytes.NewReader(rawImg), 512)

		if err := preScanRawFooter(ctx, "rom/images/boot.img", int64(len(rawImg)), rawImg[:64], probe, &ring, scratch, out); err != nil {
			t.Fatalf("preScanRawFooter failed: %v", err)
		}
		ps, ok := out["rom/images/boot.img"]
		if !ok || !ps.resolved {
			t.Fatalf("expected mid-file AVB0 raw image to resolve in Pass 1, got %+v (ok=%v)", ps, ok)
		}
		if ps.entry.Kind != "footer" || ps.entry.Footer == nil || ps.entry.Metadata == nil {
			t.Fatalf("unexpected resolved entry: %+v", ps.entry)
		}
		if ps.entry.Footer.VBMetaOffset != 4096 || ps.entry.Footer.VBMetaBytes != paddedVBMetaLen {
			t.Fatalf("unexpected footer offsets: %+v", ps.entry.Footer)
		}
		if ps.entry.Metadata.SignatureStatus != "valid" {
			t.Fatalf("expected valid AVB signature, got %+v", ps.entry.Metadata)
		}
	})

	t.Run("SparseMidFile", func(t *testing.T) {
		dir := t.TempDir()
		rawPath := filepath.Join(dir, "boot.raw")
		sparsePath := filepath.Join(dir, "boot.img")
		if err := os.WriteFile(rawPath, rawImg, 0o644); err != nil {
			t.Fatal(err)
		}
		if err := sparse.SparseFromFile(ctx, rawPath, sparsePath, 4096, nil); err != nil {
			t.Fatalf("SparseFromFile failed: %v", err)
		}
		sparseBytes, err := os.ReadFile(sparsePath)
		if err != nil {
			t.Fatal(err)
		}

		ring := newTailRingBuffer(tailWindowBytes)
		out := make(map[string]preScannedFooter)
		scratch := make([]byte, 1024)
		probe := bufio.NewReaderSize(bytes.NewReader(sparseBytes), 1024)

		if err := preScanSparseFooter(ctx, "rom/images/boot.img", int64(len(sparseBytes)), probe, &ring, scratch, out); err != nil {
			t.Fatalf("preScanSparseFooter failed: %v", err)
		}
		ps, ok := out["rom/images/boot.img"]
		if !ok || !ps.resolved {
			t.Fatalf("expected mid-file AVB0 sparse image to resolve in Pass 1, got %+v (ok=%v)", ps, ok)
		}
		if ps.entry.Kind != "footer" || ps.entry.Footer == nil || ps.entry.Metadata == nil || ps.entry.Metadata.SignatureStatus != "valid" {
			t.Fatalf("unexpected sparse resolved entry: %+v", ps.entry)
		}
	})
}
