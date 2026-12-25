package sparse

import (
	"context"
	"encoding/binary"
	"fmt"
	"io"
	"sort"
)

type indexedChunk struct {
	start, end int64
	payload    int64
	pattern    [4]byte
	kind       uint16
}

// ReaderAt exposes the raw address space of a single Android Sparse file.
// Don't-care ranges read as zero. The index stores positions, never image data.
type ReaderAt struct {
	source    io.ReaderAt
	size      int64
	blockSize uint32
	chunks    []indexedChunk
}

const maxIndexedChunks = 1 << 20

// OpenReaderAt returns nil without an error for a non-Sparse file.
// It checks chunk structure and bounds. Whole-image CRC fields are not evaluated.
func OpenReaderAt(ctx context.Context, src io.ReaderAt, size int64) (*ReaderAt, error) {
	header, isSparse, err := readHeader(io.NewSectionReader(src, 0, size))
	if err != nil || !isSparse {
		return nil, err
	}
	remaining := size - int64(header.FileHeaderSize)
	if int64(header.TotalChunks) > remaining/int64(header.ChunkHeaderSize) {
		return nil, fmt.Errorf("sparse chunk count exceeds file size")
	}
	if header.TotalChunks > maxIndexedChunks {
		return nil, fmt.Errorf("sparse image has %d chunks, above the random-access limit of %d", header.TotalChunks, maxIndexedChunks)
	}
	image := &ReaderAt{source: src, size: header.UncompressedBytes, blockSize: header.BlockSize, chunks: make([]indexedChunk, 0, header.TotalChunks)}
	offset := int64(header.FileHeaderSize)
	var logical int64
	var chunkHeader [stdChunkHeaderSize]byte
	for i := uint32(0); i < header.TotalChunks; i++ {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if _, err := src.ReadAt(chunkHeader[:], offset); err != nil {
			return nil, fmt.Errorf("read sparse chunk %d: %w", i, err)
		}
		kind := binary.LittleEndian.Uint16(chunkHeader[:2])
		length := uint64(binary.LittleEndian.Uint32(chunkHeader[4:8])) * uint64(header.BlockSize)
		encoded := int64(binary.LittleEndian.Uint32(chunkHeader[8:12]))
		payloadSize := encoded - int64(header.ChunkHeaderSize)
		if payloadSize < 0 || encoded > size-offset || length > uint64(image.size-logical) {
			return nil, fmt.Errorf("sparse chunk %d exceeds image bounds", i)
		}
		chunk := indexedChunk{start: logical, end: logical + int64(length), payload: offset + int64(header.ChunkHeaderSize), kind: kind}
		switch kind {
		case ChunkTypeRaw:
			if uint64(payloadSize) != length {
				return nil, fmt.Errorf("invalid sparse RAW length in chunk %d", i)
			}
		case ChunkTypeFill:
			if payloadSize != 4 {
				return nil, fmt.Errorf("invalid sparse FILL length in chunk %d", i)
			}
			if _, err := src.ReadAt(chunk.pattern[:], chunk.payload); err != nil {
				return nil, err
			}
		case ChunkTypeDontCare:
			if payloadSize != 0 {
				return nil, fmt.Errorf("invalid sparse DONT_CARE length in chunk %d", i)
			}
		case ChunkTypeCRC32:
			if payloadSize != 4 || length != 0 {
				return nil, fmt.Errorf("invalid sparse CRC32 chunk %d", i)
			}
		default:
			return nil, fmt.Errorf("unknown sparse chunk type %#x in chunk %d", kind, i)
		}
		if length != 0 {
			image.chunks = append(image.chunks, chunk)
		}
		logical = chunk.end
		offset += encoded
	}
	if logical != image.size {
		return nil, fmt.Errorf("sparse chunk sizes do not cover the declared image")
	}
	return image, nil
}

func (r *ReaderAt) Size() int64 { return r.size }

func (r *ReaderAt) ReadAt(p []byte, offset int64) (int, error) {
	if offset < 0 {
		return 0, fmt.Errorf("negative sparse offset")
	}
	done := 0
	index := sort.Search(len(r.chunks), func(i int) bool { return r.chunks[i].end > offset })
	for index < len(r.chunks) && done < len(p) {
		chunk := r.chunks[index]
		next := min(int64(len(p)-done), chunk.end-offset)
		block := p[done : done+int(next)]
		if n, err := readIndexedChunk(r.source, chunk, block, offset); err != nil {
			return done + n, err
		}
		done += int(next)
		offset += next
		index++
	}
	if done < len(p) {
		return done, io.EOF
	}
	return done, nil
}

func readIndexedChunk(src io.ReaderAt, chunk indexedChunk, block []byte, offset int64) (int, error) {
	switch chunk.kind {
	case ChunkTypeRaw:
		n, err := src.ReadAt(block, chunk.payload+offset-chunk.start)
		if n != len(block) {
			if err == nil {
				err = io.ErrUnexpectedEOF
			}
			return n, err
		}
	case ChunkTypeFill:
		phase := int((offset - chunk.start) % 4)
		seed := min(len(block), 4)
		for i := range seed {
			block[i] = chunk.pattern[(phase+i)%4]
		}
		for filled := seed; filled < len(block); {
			filled += copy(block[filled:], block[:filled])
		}
	default:
		clear(block)
	}
	return len(block), nil
}
