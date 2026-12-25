package sparse

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"io"
	"testing"
)

func TestReaderAtWithTenGiBLogicalSparseImage(t *testing.T) {
	const blockSize = 4096
	const blocks = (10 << 30) / blockSize
	var encoded bytes.Buffer
	write := func(value any) {
		t.Helper()
		if err := binary.Write(&encoded, binary.LittleEndian, value); err != nil {
			t.Fatal(err)
		}
	}
	write(rawFileHeader{
		Magic: Magic, MajorVersion: 1, FileHeaderSize: 28, ChunkHeaderSize: 12,
		BlockSize: blockSize, TotalBlocks: blocks, TotalChunks: 4,
	})
	write(rawChunkHeader{ChunkType: ChunkTypeRaw, ChunkSz: 1, TotalSz: blockSize + 12})
	encoded.Write(bytes.Repeat([]byte{0xf0}, blockSize))
	write(rawChunkHeader{ChunkType: ChunkTypeFill, ChunkSz: 1, TotalSz: 16})
	encoded.Write([]byte{1, 3, 5, 7})
	write(rawChunkHeader{ChunkType: ChunkTypeDontCare, ChunkSz: blocks - 2, TotalSz: 12})
	write(rawChunkHeader{ChunkType: ChunkTypeCRC32, TotalSz: 16})
	write(uint32(0))

	image, err := OpenReaderAt(context.Background(), bytes.NewReader(encoded.Bytes()), int64(encoded.Len()))
	if err != nil || image == nil || image.Size() != 10<<30 {
		t.Fatalf("open sparse: %v", err)
	}
	for _, sample := range []struct {
		offset int64
		want   []byte
	}{
		{blockSize - 2, []byte{0xf0, 0xf0, 1, 3, 5, 7, 1}},
		{2*blockSize - 3, []byte{3, 5, 7, 0, 0, 0}},
		{(10 << 30) - 3, []byte{0, 0, 0}},
	} {
		got := bytes.Repeat([]byte{0xff}, len(sample.want))
		n, err := image.ReadAt(got, sample.offset)
		if err != nil || n != len(got) || !bytes.Equal(got, sample.want) {
			t.Fatalf("read at %d: got %x (%d, %v), want %x", sample.offset, got, n, err, sample.want)
		}
	}
	if n, err := image.ReadAt(make([]byte, 2), image.Size()-1); n != 1 || !errors.Is(err, io.EOF) {
		t.Fatalf("partial read at EOF returned %d, %v", n, err)
	}
	_, err = OpenReaderAt(context.Background(), bytes.NewReader(encoded.Bytes()), int64(encoded.Len()-1))
	if err == nil {
		t.Fatal("truncated sparse image was accepted")
	}
}

func TestShardReaderCombinesPayloadAndTracksGaps(t *testing.T) {
	const block = 4096
	makeShard := func(name string, blockSize, total uint32, heads []rawChunkHeader, body [][]byte) Shard {
		t.Helper()
		var buf bytes.Buffer
		header := rawFileHeader{Magic: Magic, MajorVersion: 1, FileHeaderSize: 28, ChunkHeaderSize: 12,
			BlockSize: blockSize, TotalBlocks: total, TotalChunks: uint32(len(heads))}
		write := func(value any) {
			t.Helper()
			if err := binary.Write(&buf, binary.LittleEndian, value); err != nil {
				t.Fatal(err)
			}
		}
		write(header)
		for i, chunk := range heads {
			write(chunk)
			buf.Write(body[i])
		}
		return Shard{Name: name, Source: bytes.NewReader(buf.Bytes()), Bytes: int64(buf.Len())}
	}
	raw := makeShard("super.img.0", block, 4, []rawChunkHeader{
		{ChunkType: ChunkTypeRaw, ChunkSz: 1, TotalSz: block + 12},
		{ChunkType: ChunkTypeDontCare, ChunkSz: 3, TotalSz: 12},
	}, [][]byte{bytes.Repeat([]byte{0x8f}, block), nil})
	fill := makeShard("super.img.1", block, 4, []rawChunkHeader{
		{ChunkType: ChunkTypeDontCare, ChunkSz: 1, TotalSz: 12},
		{ChunkType: ChunkTypeFill, ChunkSz: 1, TotalSz: 16},
		{ChunkType: ChunkTypeDontCare, ChunkSz: 2, TotalSz: 12},
	}, [][]byte{nil, {1, 2, 3, 4}, nil})
	ctx := context.Background()
	merged, err := OpenShards(ctx, []Shard{fill, raw})
	if err != nil || merged.Size() != 4*block {
		t.Fatalf("merge failed: %v", err)
	}
	got := make([]byte, block+4)
	want := append([]byte{0x8f, 0x8f}, bytes.Repeat([]byte{1, 2, 3, 4}, block/4)...)
	want = append(want, 0, 0)
	if n, err := merged.ReadAt(got, block-2); err != nil || n != len(want) || !bytes.Equal(got, want) {
		t.Fatalf("unexpected cross-shard read: %d, %v", n, err)
	}
	if !merged.Covered(block-2, block+2) || merged.Covered(block-2, block+3) || merged.Covered(3*block, 1) {
		t.Fatal("incorrect explicit coverage")
	}
	if n, err := merged.ReadAt(got[:2], merged.Size()-1); n != 1 || err != io.EOF || got[0] != 0 {
		t.Fatalf("unexpected EOF read: %d, %v", n, err)
	}
	if _, err := OpenShards(ctx, []Shard{raw, raw}); err == nil {
		t.Fatal("overlapping written chunks accepted")
	}
	otherBlock := makeShard("super.img.1", 2*block, 2, []rawChunkHeader{
		{ChunkType: ChunkTypeDontCare, ChunkSz: 1, TotalSz: 12},
		{ChunkType: ChunkTypeFill, ChunkSz: 1, TotalSz: 16},
	}, [][]byte{nil, {1, 2, 3, 4}})
	if _, err := OpenShards(ctx, []Shard{raw, otherBlock}); err == nil {
		t.Fatal("incompatible block sizes accepted")
	}
}
