package sparse

import (
	"context"
	"encoding/binary"
	"fmt"
	"hash/crc32"
	"io"
	"math"
)

type backedRun struct {
	start, length int64
	kind          uint16
	fill          [4]byte
}

// MeasureResparse computes the vendor data CRC and the Android 10 libsparse
// download count for a single standard v1.0 Sparse stream. The data CRC
// includes RAW and expanded FILL payloads. Holes and CRC chunks are omitted.
func MeasureResparse(ctx context.Context, input io.Reader, maxDownload int64) (uint32, int, error) {
	hdr, ok, err := readHeader(input)
	if err != nil {
		return 0, 0, err
	}
	if !ok || hdr.MinorVersion != 0 || hdr.FileHeaderSize != stdFileHeaderSize || hdr.ChunkHeaderSize != stdChunkHeaderSize ||
		hdr.TotalChunks > maxIndexedChunks || hdr.BlockSize&(hdr.BlockSize-1) != 0 {
		return 0, 0, fmt.Errorf("unsupported Sparse profile for resparse measurement")
	}
	block := int64(hdr.BlockSize)
	digest := crc32.NewIEEE()
	buffer := make([]byte, 64<<10)
	runs := make([]backedRun, 0, min(hdr.TotalChunks, 4096))
	var offset int64
	for n := uint32(0); n < hdr.TotalChunks; n++ {
		if err := ctx.Err(); err != nil {
			return 0, 0, err
		}
		var ch [stdChunkHeaderSize]byte
		if _, err := io.ReadFull(input, ch[:]); err != nil {
			return 0, 0, err
		}
		kind := binary.LittleEndian.Uint16(ch[:2])
		length := uint64(binary.LittleEndian.Uint32(ch[4:8])) * uint64(block)
		payload := int64(binary.LittleEndian.Uint32(ch[8:12])) - int64(stdChunkHeaderSize)
		if length > uint64(hdr.UncompressedBytes-offset) || payload < 0 {
			return 0, 0, fmt.Errorf("Sparse chunk %d exceeds image bounds", n)
		}
		run := backedRun{start: offset, length: int64(length), kind: kind}
		offset += run.length
		switch kind {
		case ChunkTypeRaw:
			if payload != run.length || length == 0 || length > math.MaxInt32 {
				return 0, 0, fmt.Errorf("unsupported Sparse RAW chunk %d", n)
			}
			for left := run.length; left > 0; {
				if err := ctx.Err(); err != nil {
					return 0, 0, err
				}
				data := buffer[:min(left, int64(len(buffer)))]
				if _, err := io.ReadFull(input, data); err != nil {
					return 0, 0, err
				}
				_, _ = digest.Write(data)
				left -= int64(len(data))
			}
		case ChunkTypeFill:
			if payload != 4 || length == 0 || length > math.MaxInt32 {
				return 0, 0, fmt.Errorf("unsupported Sparse FILL chunk %d", n)
			}
			if _, err := io.ReadFull(input, run.fill[:]); err != nil {
				return 0, 0, err
			}
			copy(buffer, run.fill[:])
			for written := len(run.fill); written < len(buffer); {
				written += copy(buffer[written:], buffer[:written])
			}
			for left := run.length; left > 0; {
				if err := ctx.Err(); err != nil {
					return 0, 0, err
				}
				data := buffer[:min(left, int64(len(buffer)))]
				_, _ = digest.Write(data)
				left -= int64(len(data))
			}
			if last := len(runs) - 1; last >= 0 && runs[last].kind == ChunkTypeFill &&
				runs[last].fill == run.fill && runs[last].start+runs[last].length == run.start {
				if runs[last].length+run.length > math.MaxInt32 {
					return 0, 0, fmt.Errorf("merged Sparse FILL chunk exceeds Android 10 range")
				}
				runs[last].length += run.length
				continue
			}
		case ChunkTypeDontCare:
			if payload != 0 {
				return 0, 0, fmt.Errorf("invalid Sparse DONT_CARE chunk %d", n)
			}
			continue
		case ChunkTypeCRC32:
			if payload != 4 || length != 0 {
				return 0, 0, fmt.Errorf("invalid Sparse CRC32 chunk %d", n)
			}
			if _, err := io.ReadFull(input, buffer[:4]); err != nil {
				return 0, 0, err
			}
			continue
		default:
			return 0, 0, fmt.Errorf("unknown Sparse chunk type %#x", kind)
		}
		runs = append(runs, run)
	}
	if offset != hdr.UncompressedBytes {
		return 0, 0, fmt.Errorf("Sparse chunks do not cover image")
	}
	if n, err := io.ReadFull(input, buffer[:1]); n != 0 || err != io.EOF {
		return 0, 0, fmt.Errorf("unexpected data after final Sparse chunk")
	}
	count, err := resparseCount(ctx, runs, block, maxDownload)
	return digest.Sum32(), count, err
}

// Match libsparse's header budget and its choice to split a block only if
// the remaining payload budget exceeds an eighth of the fragment capacity,
// or if the block must be split to fill an otherwise empty fragment.
func resparseCount(ctx context.Context, runs []backedRun, block, maxDownload int64) (int, error) {
	const chunkHeader = int64(stdChunkHeaderSize)
	capacity := maxDownload - int64(stdFileHeaderSize) - 2*chunkHeader - 4
	if capacity < block+2*chunkHeader {
		return 0, fmt.Errorf("resparse limit cannot hold a block")
	}
	count := 1
	var used, end int64
	for _, run := range runs {
		for run.length > 0 {
			if err := ctx.Err(); err != nil {
				return 0, err
			}
			payload := run.length
			if run.kind == ChunkTypeFill {
				payload = 4
			}
			overhead := chunkHeader
			if run.start > end {
				overhead += chunkHeader
			}
			cost := overhead + payload
			if used+cost <= capacity {
				used += cost
				end = run.start + run.length
				break
			}
			available := capacity - used - overhead
			if run.kind == ChunkTypeFill {
				if used == 0 {
					return 0, fmt.Errorf("ambiguous Sparse boundary at byte %d", run.start)
				}
			} else if used == 0 || available > capacity/8 {
				split := available / block * block
				if split <= 0 || split >= run.length {
					return 0, fmt.Errorf("ambiguous Sparse boundary at byte %d", run.start)
				}
				run.start += split
				run.length -= split
			}
			count++
			used, end = 0, 0
		}
	}
	return count, nil
}
