package app

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/binary"
	"os"
	"path/filepath"
	"strings"
	"testing"

	erofs "github.com/erofs/go-erofs"
)

func buildMinimalSuperFixture() []byte {
	le := binary.LittleEndian
	image := make([]byte, 48<<10)
	for _, offset := range []int{4096, 8192} {
		geo := image[offset : offset+52]
		le.PutUint32(geo[0:], 0x616c4467)
		le.PutUint32(geo[4:], 52)
		le.PutUint32(geo[40:], 4096)
		le.PutUint32(geo[44:], 2)
		le.PutUint32(geo[48:], 4096)
		checksum := sha256.Sum256(geo)
		copy(geo[8:40], checksum[:])
	}
	writeMeta := func(dst int, partition string) {
		const headerSize = 256
		const tablesSize = 2*52 + 3*24 + 2*48 + 64
		header := image[dst : dst+headerSize]
		tables := image[dst+headerSize : dst+headerSize+tablesSize]
		le.PutUint32(header[0:], 0x414c5030)
		le.PutUint16(header[4:], 10)
		le.PutUint16(header[6:], 2)
		le.PutUint32(header[8:], headerSize)
		le.PutUint32(header[44:], tablesSize)
		le.PutUint32(header[128:], 1)
		for n, d := range [][3]uint32{{0, 2, 52}, {104, 3, 24}, {176, 2, 48}, {272, 1, 64}} {
			for j, v := range d {
				le.PutUint32(header[80+n*12+j*4:], v)
			}
		}
		copy(tables, partition)
		le.PutUint32(tables[36:], 1)
		le.PutUint32(tables[44:], 3)
		le.PutUint32(tables[48:], 1)
		copy(tables[52:], "system_other")
		le.PutUint32(tables[52+40:], 3)

		le.PutUint64(tables[104:], 8)
		le.PutUint64(tables[104+12:], 72)
		le.PutUint64(tables[128:], 8)
		le.PutUint32(tables[128+8:], 1)
		le.PutUint64(tables[152:], 8)
		le.PutUint64(tables[152+12:], 64)

		copy(tables[176:], "default")
		copy(tables[224:], "dynamic")
		le.PutUint64(tables[224+40:], 64<<10)
		le.PutUint64(tables[272:], 64)
		le.PutUint32(tables[272+8:], 4096)
		le.PutUint64(tables[272+16:], uint64(len(image)))
		copy(tables[272+24:], "super")

		tableHash := sha256.Sum256(tables)
		copy(header[48:80], tableHash[:])
		headerHash := sha256.Sum256(header)
		copy(header[12:44], headerHash[:])
	}
	for _, offset := range []int{12288, 20480} {
		writeMeta(offset, "system_a")
	}
	for _, offset := range []int{16384, 24576} {
		writeMeta(offset, "system_b")
	}
	copy(image[32768:], bytes.Repeat([]byte{0x12, 0x34, 0x56, 0x78}, 1024))
	return image
}

// TestV2015_13_3_SmartUnpackSuperNoDuplicateMinusTwoDir verifies that penetrating a super.img
// writes logical partition images directly into the registered logicalDir without creating
// an empty registered directory and spilling files into a stray "-2" directory.
func TestV2015_13_3_SmartUnpackSuperNoDuplicateMinusTwoDir(t *testing.T) {
	tmp := t.TempDir()
	svc, err := NewService(filepath.Join(tmp, "data"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { svc.Shutdown(context.Background()) })

	superPath := filepath.Join(tmp, "super.img")
	if err := os.WriteFile(superPath, buildMinimalSuperFixture(), 0o644); err != nil {
		t.Fatal(err)
	}

	outRoot := filepath.Join(tmp, "out")
	res, err := svc.smartUnpackFileList(context.Background(), nil, "standalone", "super.img", outRoot, []string{superPath}, true, outRoot, 0, 100)
	if err != nil {
		t.Fatalf("smartUnpackFileList failed: %v", err)
	}
	if !res.PenetratedSuper {
		t.Fatalf("expected PenetratedSuper == true")
	}

	entries, err := os.ReadDir(outRoot)
	if err != nil {
		t.Fatal(err)
	}
	var superDirs []string
	for _, e := range entries {
		if e.IsDir() && strings.Contains(e.Name(), "super-") {
			superDirs = append(superDirs, e.Name())
		}
	}
	if len(superDirs) != 1 {
		t.Fatalf("expected exactly 1 super extract directory (no stray -2 duplicate), got %v", superDirs)
	}
	if strings.HasSuffix(superDirs[0], "-2") {
		t.Fatalf("super logical directory unexpectedly suffixed with -2: %s", superDirs[0])
	}
	extractedImg := filepath.Join(outRoot, superDirs[0], "system_a.img")
	if _, err := os.Stat(extractedImg); err != nil {
		t.Fatalf("expected logical partition image inside registered dir %s: %v", extractedImg, err)
	}
}

// TestV2015_13_6_GoErofsSpoolCleanup verifies that Writer.Close() closes and removes the
// Windows spool temp file cleanly so spoolDir can be removed immediately.
func TestV2015_13_6_GoErofsSpoolCleanup(t *testing.T) {
	tmp := t.TempDir()
	spoolDir := filepath.Join(tmp, "spool")
	if err := os.MkdirAll(spoolDir, 0o755); err != nil {
		t.Fatal(err)
	}
	outImg, err := os.Create(filepath.Join(tmp, "out.erofs"))
	if err != nil {
		t.Fatal(err)
	}
	defer outImg.Close()

	w := erofs.Create(outImg, erofs.WithTempDir(spoolDir))
	f, err := w.Create("ok.bin")
	if err != nil {
		t.Fatalf("w.Create failed: %v", err)
	}
	if _, err := f.Write(bytes.Repeat([]byte("A"), 8192)); err != nil {
		t.Fatalf("f.Write failed: %v", err)
	}
	if err := f.Close(); err != nil {
		t.Fatalf("f.Close failed: %v", err)
	}
	if err := w.Close(); err != nil {
		t.Fatalf("w.Close failed: %v", err)
	}
	leftovers, err := os.ReadDir(spoolDir)
	if err != nil {
		t.Fatal(err)
	}
	if len(leftovers) != 0 {
		t.Fatalf("expected 0 leftover spool files in %s after Close(), found %d", spoolDir, len(leftovers))
	}
	if err := os.Remove(spoolDir); err != nil {
		t.Fatalf("failed to remove spoolDir (leaked open handle on Windows?): %v", err)
	}
}
