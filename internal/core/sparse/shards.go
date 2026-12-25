package sparse

import (
	"cmp"
	"context"
	"fmt"
	"io"
	"slices"
	"sort"
)

type Shard struct {
	Name   string
	Source io.ReaderAt
	Bytes  int64
}

type shardChunk struct {
	indexedChunk
	source io.ReaderAt
}

// ShardReader addresses complementary Android Sparse shards in the same
// logical space. Data written by more than one shard is ambiguous and rejected.
// Gaps read as zero. Covered reports which ranges have explicit input bytes.
type ShardReader struct {
	size   int64
	chunks []shardChunk
}

func OpenShards(ctx context.Context, sources []Shard) (*ShardReader, error) {
	if len(sources) < 2 {
		return nil, fmt.Errorf("至少需要两个 Android Sparse 分片")
	}
	result := &ShardReader{}
	var blockSize uint32
	for _, src := range sources {
		index, err := OpenReaderAt(ctx, src.Source, src.Bytes)
		if err != nil {
			return nil, fmt.Errorf("分片 %s 无法读取: %w", src.Name, err)
		}
		if index == nil || index.Size() == 0 {
			return nil, fmt.Errorf("分片 %s 缺少有效的 Android Sparse 地址空间", src.Name)
		}
		if blockSize == 0 {
			blockSize, result.size = index.blockSize, index.Size()
		} else if blockSize != index.blockSize || result.size != index.Size() {
			return nil, fmt.Errorf("分片 %s 的逻辑大小或块大小与同组分片不同", src.Name)
		}
		before := len(result.chunks)
		for _, chunk := range index.chunks {
			if chunk.kind == ChunkTypeDontCare {
				continue
			}
			if len(result.chunks) >= maxIndexedChunks {
				return nil, fmt.Errorf("合并后的数据块超过随机读取索引上限")
			}
			result.chunks = append(result.chunks, shardChunk{indexedChunk: chunk, source: src.Source})
		}
		if len(result.chunks) == before {
			return nil, fmt.Errorf("分片 %s 未提供 RAW 或 FILL 数据块", src.Name)
		}
	}
	slices.SortFunc(result.chunks, func(a, b shardChunk) int {
		return cmp.Compare(a.start, b.start)
	})
	for i := 1; i < len(result.chunks); i++ {
		if result.chunks[i].start < result.chunks[i-1].end {
			return nil, fmt.Errorf("两个数据块在逻辑偏移 %d 处重叠，无法确认版本或覆盖顺序", result.chunks[i].start)
		}
	}
	return result, ctx.Err()
}

func (r *ShardReader) Size() int64 { return r.size }

func (r *ShardReader) firstChunk(offset int64) int {
	return sort.Search(len(r.chunks), func(i int) bool { return r.chunks[i].end > offset })
}

func (r *ShardReader) Covered(offset, length int64) bool {
	if offset < 0 || length < 0 || offset > r.size || length > r.size-offset {
		return false
	}
	end := offset + length
	for i := r.firstChunk(offset); offset < end && i < len(r.chunks); i++ {
		chunk := r.chunks[i]
		if chunk.start > offset {
			return false
		}
		offset = chunk.end
	}
	return offset >= end
}

func (r *ShardReader) ReadAt(p []byte, offset int64) (int, error) {
	if offset < 0 {
		return 0, fmt.Errorf("negative sparse shard offset")
	}
	var read int
	for i := r.firstChunk(offset); read < len(p) && offset < r.size; {
		limit := offset + min(r.size-offset, int64(len(p)-read))
		if i == len(r.chunks) || offset < r.chunks[i].start {
			if i < len(r.chunks) {
				limit = min(limit, r.chunks[i].start)
			}
			clear(p[read : read+int(limit-offset)])
		} else {
			chunk := r.chunks[i]
			limit = min(limit, chunk.end)
			n, err := readIndexedChunk(chunk.source, chunk.indexedChunk, p[read:read+int(limit-offset)], offset)
			if err != nil {
				return read + n, err
			}
			if limit == chunk.end {
				i++
			}
		}
		read += int(limit - offset)
		offset = limit
	}
	if read < len(p) {
		return read, io.EOF
	}
	return read, nil
}
