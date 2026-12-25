package sparse

import (
	"bytes"
	"context"
	"encoding/binary"
	"hash/crc32"
	"testing"
)

func TestMeasureResparseChecksDataAndDownloadCount(t *testing.T) {
	var file bytes.Buffer
	write := func(value any) {
		t.Helper()
		if err := binary.Write(&file, binary.LittleEndian, value); err != nil {
			t.Fatal(err)
		}
	}
	write(rawFileHeader{Magic: Magic, MajorVersion: 1, FileHeaderSize: 28, ChunkHeaderSize: 12,
		BlockSize: 4, TotalBlocks: 34, TotalChunks: 6})
	first, second := bytes.Repeat([]byte{1}, 40), bytes.Repeat([]byte{2}, 80)
	fill := []byte{3, 4, 5, 6}
	write(rawChunkHeader{ChunkType: ChunkTypeRaw, ChunkSz: 10, TotalSz: 52})
	file.Write(first)
	write(rawChunkHeader{ChunkType: ChunkTypeDontCare, ChunkSz: 2, TotalSz: 12})
	write(rawChunkHeader{ChunkType: ChunkTypeRaw, ChunkSz: 20, TotalSz: 92})
	file.Write(second)
	for range 2 {
		write(rawChunkHeader{ChunkType: ChunkTypeFill, ChunkSz: 1, TotalSz: 16})
		file.Write(fill)
	}
	write(rawChunkHeader{ChunkType: ChunkTypeCRC32, TotalSz: 16})
	write(uint32(0x12345678))

	expected := crc32.ChecksumIEEE(bytes.Join([][]byte{first, second, fill, fill}, nil))
	sum, fragments, err := MeasureResparse(context.Background(), bytes.NewReader(file.Bytes()), 128)
	if err != nil || sum != expected || fragments != 3 {
		t.Fatalf("got CRC %#x and %d fragments (%v), want %#x and 3", sum, fragments, err, expected)
	}
	broken := [][]byte{file.Bytes()[:file.Len()-1], append(bytes.Clone(file.Bytes()), 0)}
	for _, input := range broken {
		if _, _, err := MeasureResparse(context.Background(), bytes.NewReader(input), 128); err == nil {
			t.Fatal("accepted malformed Sparse data")
		}
	}
}

func TestResparseCountChangesAtDownloadBoundary(t *testing.T) {
	const limit, block = 512 << 20, 4096
	for _, tc := range []struct {
		length int64
		want   int
	}{{limit - block, 1}, {limit, 2}} {
		count, err := resparseCount(context.Background(), []backedRun{{length: tc.length, kind: ChunkTypeRaw}}, block, limit)
		if err != nil || count != tc.want {
			t.Fatalf("RAW length %d produced %d fragments (%v), want %d", tc.length, count, err, tc.want)
		}
	}
}
