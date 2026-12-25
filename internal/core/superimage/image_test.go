package superimage

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"os"
	"path/filepath"
	"testing"

	"omniforge/internal/core/apperr"
	"omniforge/internal/core/sparse"
)

func writeTestMetadata(image []byte, dst int, partition string) {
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

func fixture() ([]byte, []byte) {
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
	for _, offset := range []int{12288, 20480} {
		writeTestMetadata(image, offset, "system_a")
	}
	for _, offset := range []int{16384, 24576} {
		writeTestMetadata(image, offset, "system_b")
	}
	first := bytes.Repeat([]byte{0x12, 0x34, 0x56, 0x78}, 1024)
	second := make([]byte, 4096)
	for n := range second {
		second[n] = byte(n % 251)
	}
	copy(image[32768:], second)
	copy(image[36864:], first)
	expected := make([]byte, 12288)
	copy(expected, first)
	copy(expected[8192:], second)
	return image, expected
}

func saveFixture(t *testing.T, data []byte) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "测试 super 镜像.img")
	if err := os.WriteFile(path, data, 0644); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestProbeRegionReportsMissingLogicalData(t *testing.T) {
	image, _ := fixture()
	const available = 36 << 10
	prefix := bytes.Repeat([]byte{0x31}, 512)
	data := append(prefix, image...)
	region := io.NewSectionReader(bytes.NewReader(data), int64(len(prefix)), available)
	layout, err := ProbeRegion(context.Background(), region)
	if err != nil {
		t.Fatal(err)
	}
	if layout.LogicalBytes != available || len(layout.Devices) != 1 || layout.Devices[0].SizeBytes != uint64(len(image)) ||
		len(layout.Partitions) != 2 || layout.Partitions[0].Unavailable != "当前文件缺少分区数据" {
		t.Fatalf("partial super region read past its bounds: %+v", layout)
	}
}

func TestRawAndSparseSuperSelectOnePartition(t *testing.T) {
	ctx := context.Background()
	data, expected := fixture()
	// Force the geometry and slot-specific metadata to use their backups.
	data[4096+20] ^= 1
	data[16384+256] ^= 1
	raw := saveFixture(t, data)
	sparsePath := filepath.Join(filepath.Dir(raw), "稀疏 super 镜像.img")
	if err := sparse.SparseFromFile(ctx, raw, sparsePath, 4096, nil); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{raw, sparsePath} {
		t.Run(filepath.Base(path), func(t *testing.T) {
			img, err := Open(ctx, path, 1)
			if err != nil {
				t.Fatal(err)
			}
			defer img.Close()
			layout := img.Layout
			if layout.Sparse != (path == sparsePath) || !layout.Geometry.Backup || !layout.MetadataBackup ||
				layout.Geometry.SlotCount != 2 || layout.Geometry.MetadataMaxBytes != 4096 || layout.LogicalBytes != int64(len(data)) ||
				layout.Slot != 1 || len(layout.Devices) != 1 || layout.Devices[0].Alignment != 4096 || len(layout.Groups) != 2 ||
				len(layout.Partitions) != 2 || layout.Partitions[0].Name != "system_b" ||
				layout.Partitions[0].Group != "dynamic" || layout.Partitions[1].Unavailable == "" {
				t.Fatalf("unexpected layout: %+v", layout)
			}
			out := filepath.Join(t.TempDir(), "目标 分区.img")
			var done int64
			result, err := img.Extract(ctx, "system_b", out, func(wrote, _ int64) { done = wrote })
			if err != nil {
				t.Fatal(err)
			}
			got, err := os.ReadFile(out)
			if err != nil {
				t.Fatal(err)
			}
			checksum := sha256.Sum256(expected)
			if !bytes.Equal(got, expected) || done != int64(len(expected)) || result.SHA256 != hex.EncodeToString(checksum[:]) {
				t.Fatal("logical image does not match fixture extents")
			}
			view, err := img.OpenPartition("system_b")
			if err != nil {
				t.Fatal(err)
			}
			window := make([]byte, 8192)
			// Read across a linear extent, a zero extent, and a disjoint linear extent.
			if n, err := view.ReadAt(window, 2048); err != nil || n != len(window) ||
				!bytes.Equal(window, expected[2048:2048+len(window)]) {
				t.Fatalf("incorrect random access to logical partition: %d, %v", n, err)
			}
			if _, err := img.Extract(ctx, "system_b", path, nil); err == nil {
				t.Fatal("extraction overwrote its input")
			}
			if _, err := img.Partition("system_other"); err == nil {
				t.Fatal("empty slot partition was offered for extraction")
			}
			cancelCtx, cancel := context.WithCancel(ctx)
			canceledOut := filepath.Join(filepath.Dir(out), "cancel.img")
			if _, err := img.Extract(cancelCtx, "system_b", canceledOut, func(_, _ int64) { cancel() }); !errors.Is(err, context.Canceled) {
				t.Fatalf("cancellation returned %v", err)
			}
			if _, err := os.Stat(canceledOut); !os.IsNotExist(err) {
				t.Fatal("incomplete destination survived cancellation")
			}
		})
	}
}

func TestSuperRejectsCorruptMetadataAndInvalidSlot(t *testing.T) {
	data, _ := fixture()
	// Corrupt the checksummed table in both copies of slot 0.
	data[12288+256+3] ^= 1
	data[20480+256+3] ^= 1
	path := saveFixture(t, data)
	for slot, code := range map[uint32]string{0: apperr.CodeCorruptedInput, 2: apperr.CodeInvalidPath} {
		img, err := Open(context.Background(), path, slot)
		if img != nil {
			img.Close()
		}
		if err == nil || apperr.AsError(err).Code != code {
			t.Fatalf("slot %d: %v", slot, err)
		}
	}
}

func TestSuperReadsOriginalMetadataHeaderAndSlotSuffix(t *testing.T) {
	data, _ := fixture()
	const start = 16384
	header := data[start : start+128]
	size := int(le.Uint32(header[44:48]))
	tables := data[start+128 : start+128+size]
	copy(tables, data[start+256:start+256+size])
	clear(tables[:36])
	copy(tables, "system")
	le.PutUint32(tables[36:40], 3)
	le.PutUint16(header[6:8], 0)
	le.PutUint32(header[8:12], 128)
	tableHash := sha256.Sum256(tables)
	copy(header[48:80], tableHash[:])
	clear(header[12:44])
	headerHash := sha256.Sum256(header)
	copy(header[12:44], headerHash[:])
	image, err := Open(context.Background(), saveFixture(t, data), 1)
	if err != nil {
		t.Fatal(err)
	}
	defer image.Close()
	if image.Layout.MetadataBackup || image.Layout.MinorVersion != 0 || image.Layout.Partitions[0].Name != "system_b" {
		t.Fatalf("invalid slot-specific name: %+v", image.Layout)
	}
}
