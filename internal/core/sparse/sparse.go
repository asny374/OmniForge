// Package sparse implements a pure-Go, O(1)-memory streaming Android Sparse Image
// reader, inspector, unpacker (simg2img), and encoder (img2simg).
//
// Global Hard Constraint #1 & #2 compliance:
//   - Full support for file paths containing Chinese characters and spaces.
//   - Strictly streaming with a fixed 1 MiB working buffer; memory never scales with image size.
package sparse

import (
	"bufio"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"hash/crc32"
	"io"
	"os"
	"path/filepath"

	"omniforge/internal/core/apperr"
)

const (
	// Magic is the canonical 32-bit little-endian magic at offset 0 of an Android sparse image.
	Magic uint32 = 0xed26ff3a

	ChunkTypeRaw      uint16 = 0xCAC1
	ChunkTypeFill     uint16 = 0xCAC2
	ChunkTypeDontCare uint16 = 0xCAC3
	ChunkTypeCRC32    uint16 = 0xCAC4

	stdFileHeaderSize     uint16 = 28
	stdChunkHeaderSize    uint16 = 12
	streamBufferSize      int    = 1024 * 1024 // Fixed 1 MiB streaming buffer
	sparseReadBufSize     int    = 4 << 20     // 4 MiB buffered reader for sparse chunk I/O
	progressThrottleBytes int64  = 8 << 20     // Emit progress at most once per 8 MiB
)

// HeaderInfo describes the parsed metadata of an Android sparse image header.
type HeaderInfo struct {
	MajorVersion      uint16 `json:"majorVersion"`
	MinorVersion      uint16 `json:"minorVersion"`
	FileHeaderSize    uint16 `json:"fileHeaderSize"`
	ChunkHeaderSize   uint16 `json:"chunkHeaderSize"`
	BlockSize         uint32 `json:"blockSize"`
	TotalBlocks       uint32 `json:"totalBlocks"`
	TotalChunks       uint32 `json:"totalChunks"`
	ImageChecksum     uint32 `json:"imageChecksum"`
	UncompressedBytes int64  `json:"uncompressedBytes"`
}

type rawFileHeader struct {
	Magic           uint32
	MajorVersion    uint16
	MinorVersion    uint16
	FileHeaderSize  uint16
	ChunkHeaderSize uint16
	BlockSize       uint32
	TotalBlocks     uint32
	TotalChunks     uint32
	ImageChecksum   uint32
}

type rawChunkHeader struct {
	ChunkType uint16
	Reserved1 uint16
	ChunkSz   uint32
	TotalSz   uint32
}

// Inspect checks whether path begins with the Android sparse magic and returns its header metadata.
// If the file is a valid non-sparse file, it returns (nil, false, nil).
func Inspect(path string) (*HeaderInfo, bool, error) {
	cleaned := filepath.Clean(path)
	f, err := os.Open(cleaned)
	if err != nil {
		return nil, false, apperr.Wrap(apperr.CodeFileNotFound, "无法打开镜像文件进行格式检测。", fmt.Sprintf("path=%s", cleaned), err)
	}
	defer f.Close()

	return InspectReader(f)
}

// InspectReader reads the Android Sparse header from the start of a stream.
func InspectReader(r io.Reader) (*HeaderInfo, bool, error) {
	return readHeader(r)
}

func readHeader(r io.Reader) (*HeaderInfo, bool, error) {
	var data [stdFileHeaderSize]byte
	n, err := io.ReadFull(r, data[:])
	if err != nil {
		if n >= 4 && binary.LittleEndian.Uint32(data[:4]) == Magic {
			return nil, true, apperr.Wrap(apperr.CodeCorruptedInput, "Android Sparse 文件头不完整。", "", err)
		}
		if err == io.EOF || err == io.ErrUnexpectedEOF {
			return nil, false, nil
		}
		return nil, false, apperr.Wrap(apperr.CodeCorruptedInput, "读取镜像文件头失败。", "", err)
	}
	var raw rawFileHeader
	if _, err := binary.Decode(data[:], binary.LittleEndian, &raw); err != nil {
		return nil, false, apperr.Wrap(apperr.CodeCorruptedInput, "读取镜像文件头失败。", "", err)
	}
	if raw.Magic != Magic {
		return nil, false, nil
	}
	if raw.MajorVersion != 1 {
		return nil, true, apperr.New(
			apperr.CodeUnsupportedFormat,
			fmt.Sprintf("不支持的 Android Sparse 主版本号 (%d)，仅支持 v1.x。", raw.MajorVersion),
			fmt.Sprintf("sparse major=%d minor=%d", raw.MajorVersion, raw.MinorVersion),
		)
	}
	if raw.FileHeaderSize < stdFileHeaderSize || raw.ChunkHeaderSize < stdChunkHeaderSize {
		return nil, true, apperr.New(
			apperr.CodeCorruptedInput,
			"Sparse 镜像头部尺寸字段损坏。",
			fmt.Sprintf("file_hdr_sz=%d chunk_hdr_sz=%d", raw.FileHeaderSize, raw.ChunkHeaderSize),
		)
	}
	const maxSparseLogicalBytes uint64 = 128 << 30 // 128 GiB hard cap against sparse allocation bombs
	if raw.BlockSize == 0 || raw.BlockSize%4 != 0 || uint64(raw.TotalBlocks)*uint64(raw.BlockSize) > maxSparseLogicalBytes {
		return nil, true, apperr.New(
			apperr.CodeCorruptedInput,
			"Sparse 镜像块大小无效或声明逻辑体积超过安全上限（128 GiB）。",
			fmt.Sprintf("blk_sz=%d total_blks=%d", raw.BlockSize, raw.TotalBlocks),
		)
	}

	if extra := int64(raw.FileHeaderSize - stdFileHeaderSize); extra > 0 {
		if _, err := io.CopyN(io.Discard, r, extra); err != nil {
			return nil, true, apperr.Wrap(apperr.CodeCorruptedInput, "读取 Sparse 扩展文件头失败。", "", err)
		}
	}

	return &HeaderInfo{
		MajorVersion:      raw.MajorVersion,
		MinorVersion:      raw.MinorVersion,
		FileHeaderSize:    raw.FileHeaderSize,
		ChunkHeaderSize:   raw.ChunkHeaderSize,
		BlockSize:         raw.BlockSize,
		TotalBlocks:       raw.TotalBlocks,
		TotalChunks:       raw.TotalChunks,
		ImageChecksum:     raw.ImageChecksum,
		UncompressedBytes: int64(raw.TotalBlocks) * int64(raw.BlockSize),
	}, true, nil
}

// UnsparseToFile converts a single Android sparse image into a raw filesystem image using O(1) memory.
func UnsparseToFile(ctx context.Context, sparsePath, rawOutPath string, progress func(written, total int64)) error {
	return UnsparseMultiToFile(ctx, []string{sparsePath}, rawOutPath, progress)
}

// UnsparseToFileWithSHA256 converts a single Android sparse image into a raw filesystem image
// while computing the exact full-file SHA-256 of the input sparse image in a single pass.
func UnsparseToFileWithSHA256(ctx context.Context, sparsePath, rawOutPath string, progress func(written, total int64)) (string, error) {
	hasher := sha256.New()
	if err := unsparseMultiToFile(ctx, []string{sparsePath}, rawOutPath, hasher, progress); err != nil {
		return "", err
	}
	return hex.EncodeToString(hasher.Sum(nil)), nil
}

// UnsparseMultiToFile converts one or more sparse image shards into a single raw output file.
func UnsparseMultiToFile(ctx context.Context, sparsePaths []string, rawOutPath string, progress func(written, total int64)) error {
	return unsparseMultiToFile(ctx, sparsePaths, rawOutPath, nil, progress)
}

func unsparseMultiToFile(ctx context.Context, sparsePaths []string, rawOutPath string, hashOut io.Writer, progress func(written, total int64)) error {
	if len(sparsePaths) == 0 {
		return apperr.New(apperr.CodeInvalidPath, "未提供需要解稀疏的输入镜像。", "empty sparsePaths")
	}

	cleanOut := filepath.Clean(rawOutPath)
	if err := os.MkdirAll(filepath.Dir(cleanOut), 0o755); err != nil {
		return apperr.Wrap(apperr.CodeImageUnpackFailed, "无法创建输出目录。", cleanOut, err)
	}

	outFile, err := os.OpenFile(cleanOut, os.O_CREATE|os.O_EXCL|os.O_RDWR, 0o644)
	if err != nil {
		return apperr.Wrap(apperr.CodeImageUnpackFailed, "无法创建解稀疏输出镜像文件。", cleanOut, err)
	}
	completed := false
	defer func() {
		_ = outFile.Close()
		if !completed {
			_ = os.Remove(cleanOut)
		}
	}()

	buf := make([]byte, streamBufferSize)
	var maxExpectedSize int64

	for _, sp := range sparsePaths {
		if err := ctx.Err(); err != nil {
			return err
		}
		endOffset, err := applySingleSparseFile(ctx, filepath.Clean(sp), outFile, buf, hashOut, progress)
		if err != nil {
			return err
		}
		if endOffset > maxExpectedSize {
			maxExpectedSize = endOffset
		}
	}

	// Ensure trailing DONT_CARE chunks extend the raw file to its full logical byte size.
	if err := outFile.Truncate(maxExpectedSize); err != nil {
		return apperr.Wrap(apperr.CodeImageUnpackFailed, "调整原始镜像最终大小失败。", fmt.Sprintf("size=%d", maxExpectedSize), err)
	}
	if progress != nil {
		progress(maxExpectedSize, maxExpectedSize)
	}
	if err := outFile.Close(); err != nil {
		return err
	}
	completed = true
	return nil
}

func applySingleSparseFile(
	ctx context.Context,
	inPath string,
	outFile *os.File,
	buf []byte,
	hashOut io.Writer,
	progress func(written, total int64),
) (int64, error) {
	inFile, err := os.Open(inPath)
	if err != nil {
		return 0, apperr.Wrap(apperr.CodeFileNotFound, "无法打开 Sparse 输入镜像。", inPath, err)
	}
	defer inFile.Close()

	var rawIn io.Reader = inFile
	if hashOut != nil {
		rawIn = io.TeeReader(inFile, hashOut)
	}
	br := bufio.NewReaderSize(rawIn, sparseReadBufSize)

	hdr, isSparse, err := readHeader(br)
	if err != nil {
		return 0, err
	}
	if !isSparse {
		return 0, apperr.New(apperr.CodeUnsupportedFormat, "输入文件不是有效的 Android Sparse 镜像。", inPath)
	}

	// Multi-shard super sparse images seek relative to start of output image per DONT_CARE offset,
	// so reset cursor to 0 at the start of each sparse shard per AOSP simg2img behavior.
	if _, err := outFile.Seek(0, io.SeekStart); err != nil {
		return 0, apperr.Wrap(apperr.CodeImageUnpackFailed, "定位输出镜像起始偏移失败。", "", err)
	}

	var currentOffset int64
	var lastReported int64
	totalBytes := hdr.UncompressedBytes
	reportProgress := func(offset int64) {
		if progress == nil {
			return
		}
		if offset-lastReported >= progressThrottleBytes {
			lastReported = offset
			progress(offset, totalBytes)
		}
	}

	extraChunkHdr := int64(hdr.ChunkHeaderSize - stdChunkHeaderSize)
	crcHash := crc32.NewIEEE()
	var zeroBuf []byte

	for chunkIdx := uint32(0); chunkIdx < hdr.TotalChunks; chunkIdx++ {
		if err := ctx.Err(); err != nil {
			return 0, err
		}

		var ch rawChunkHeader
		if err := binary.Read(br, binary.LittleEndian, &ch); err != nil {
			return 0, apperr.Wrap(apperr.CodeCorruptedInput, "Sparse 镜像块头过早结束或已损坏。", fmt.Sprintf("chunk=%d/%d", chunkIdx, hdr.TotalChunks), err)
		}
		if extraChunkHdr > 0 {
			if _, err := io.CopyN(io.Discard, br, extraChunkHdr); err != nil {
				return 0, apperr.Wrap(apperr.CodeCorruptedInput, "读取 Sparse 扩展块头失败。", "", err)
			}
		}

		if uint64(ch.ChunkSz)*uint64(hdr.BlockSize) > uint64(totalBytes-currentOffset) {
			return 0, apperr.New(apperr.CodeCorruptedInput, "Sparse 块超出声明的镜像大小。", inPath)
		}
		outBytes := int64(ch.ChunkSz) * int64(hdr.BlockSize)
		payloadBytes := int64(ch.TotalSz) - int64(hdr.ChunkHeaderSize)
		if payloadBytes < 0 {
			return 0, apperr.New(apperr.CodeCorruptedInput, "Sparse 镜像块总长度小于块头长度。", fmt.Sprintf("chunk=%d total_sz=%d", chunkIdx, ch.TotalSz))
		}

		switch ch.ChunkType {
		case ChunkTypeRaw:
			if payloadBytes != outBytes {
				return 0, apperr.New(apperr.CodeCorruptedInput, "Sparse RAW 块数据长度与块数不匹配。", fmt.Sprintf("chunk=%d payload=%d expected=%d", chunkIdx, payloadBytes, outBytes))
			}
			remaining := outBytes
			for remaining > 0 {
				if err := ctx.Err(); err != nil {
					return 0, err
				}
				step := int64(len(buf))
				if remaining < step {
					step = remaining
				}
				if _, err := io.ReadFull(br, buf[:step]); err != nil {
					return 0, apperr.Wrap(apperr.CodeCorruptedInput, "读取 Sparse RAW 数据块失败。", fmt.Sprintf("chunk=%d", chunkIdx), err)
				}
				_, _ = crcHash.Write(buf[:step])
				if _, err := outFile.Write(buf[:step]); err != nil {
					return 0, apperr.Wrap(apperr.CodeImageUnpackFailed, "写入解稀疏原始数据失败（请检查磁盘剩余空间）。", "", err)
				}
				remaining -= step
				currentOffset += step
				reportProgress(currentOffset)
			}

		case ChunkTypeFill:
			if payloadBytes != 4 {
				return 0, apperr.New(apperr.CodeCorruptedInput, "Sparse FILL 块负载长度异常（应为 4 字节）。", fmt.Sprintf("chunk=%d payload=%d", chunkIdx, payloadBytes))
			}
			var pattern [4]byte
			if _, err := io.ReadFull(br, pattern[:]); err != nil {
				return 0, apperr.Wrap(apperr.CodeCorruptedInput, "读取 Sparse FILL 填充值失败。", "", err)
			}
			fillBufferPattern(buf, pattern)
			remaining := outBytes
			for remaining > 0 {
				if err := ctx.Err(); err != nil {
					return 0, err
				}
				step := int64(len(buf))
				if remaining < step {
					step = remaining
				}
				_, _ = crcHash.Write(buf[:step])
				if _, err := outFile.Write(buf[:step]); err != nil {
					return 0, apperr.Wrap(apperr.CodeImageUnpackFailed, "写入 Sparse FILL 填充块失败。", "", err)
				}
				remaining -= step
				currentOffset += step
				reportProgress(currentOffset)
			}

		case ChunkTypeDontCare:
			if payloadBytes > 0 {
				if _, err := io.CopyN(io.Discard, br, payloadBytes); err != nil {
					return 0, apperr.Wrap(apperr.CodeCorruptedInput, "跳过 DONT_CARE 附加字节失败。", "", err)
				}
			}
			if _, err := outFile.Seek(outBytes, io.SeekCurrent); err != nil {
				return 0, apperr.Wrap(apperr.CodeImageUnpackFailed, "定位 Sparse DONT_CARE 偏移失败。", "", err)
			}
			if outBytes > 0 {
				if zeroBuf == nil {
					zeroBuf = make([]byte, 256<<10)
				}
				remZero := outBytes
				for remZero > 0 {
					if err := ctx.Err(); err != nil {
						return 0, apperr.Wrap(apperr.CodeTaskCancelled, "Sparse CRC 计算已取消。", "", err)
					}
					step := int64(len(zeroBuf))
					if remZero < step {
						step = remZero
					}
					_, _ = crcHash.Write(zeroBuf[:step])
					remZero -= step
				}
			}
			currentOffset += outBytes
			reportProgress(currentOffset)

		case ChunkTypeCRC32:
			if ch.ChunkSz != 0 || payloadBytes != 4 {
				return 0, apperr.New(apperr.CodeCorruptedInput, "Sparse CRC32 块头字段或载荷长度无效。", fmt.Sprintf("chunk=%d blocks=%d payload=%d", chunkIdx, ch.ChunkSz, payloadBytes))
			}
			var crcBuf [4]byte
			if _, err := io.ReadFull(br, crcBuf[:]); err != nil {
				return 0, apperr.Wrap(apperr.CodeCorruptedInput, "读取 Sparse CRC32 校验块失败。", "", err)
			}
			wantCRC := binary.LittleEndian.Uint32(crcBuf[:])
			if gotCRC := crcHash.Sum32(); gotCRC != wantCRC {
				return 0, apperr.New(
					apperr.CodeCorruptedInput,
					"Sparse CRC32 校验块与实际数据校验和不匹配。",
					fmt.Sprintf("chunk=%d want=0x%08x got=0x%08x", chunkIdx, wantCRC, gotCRC),
				)
			}

		default:
			return 0, apperr.New(
				apperr.CodeUnsupportedFormat,
				fmt.Sprintf("遇到未知的 Sparse 块类型 (0x%04X)。", ch.ChunkType),
				fmt.Sprintf("chunk=%d type=0x%04X", chunkIdx, ch.ChunkType),
			)
		}
	}

	if currentOffset != totalBytes {
		return 0, apperr.New(
			apperr.CodeCorruptedInput,
			"Sparse 镜像块累计大小与文件头声明的总块数不一致。",
			fmt.Sprintf("accumulated=%d header_total=%d", currentOffset, totalBytes),
		)
	}
	if hdr.ImageChecksum != 0 {
		if gotCRC := crcHash.Sum32(); gotCRC != hdr.ImageChecksum {
			return 0, apperr.New(
				apperr.CodeCorruptedInput,
				"Sparse 文件头 ImageChecksum 与实际数据校验和不匹配。",
				fmt.Sprintf("want=0x%08x got=0x%08x", hdr.ImageChecksum, gotCRC),
			)
		}
	}
	if hashOut != nil {
		// Drain any trailing bytes after the final sparse chunk so SHA-256 covers the entire input file.
		for {
			if err := ctx.Err(); err != nil {
				return 0, err
			}
			_, rErr := br.Read(buf)
			if rErr == io.EOF {
				break
			}
			if rErr != nil {
				return 0, apperr.Wrap(apperr.CodeCorruptedInput, "读取 Sparse 镜像尾部数据失败。", inPath, rErr)
			}
		}
	}
	return totalBytes, nil
}

// SparseFromFile encodes a raw image into an Android sparse image (img2simg equivalent) using O(1) memory.
// Zero blocks are coalesced into CHUNK_TYPE_DONT_CARE, uniform 4-byte pattern blocks into CHUNK_TYPE_FILL,
// and data blocks into CHUNK_TYPE_RAW.
func SparseFromFile(ctx context.Context, rawPath, sparseOutPath string, blockSize uint32, progress func(processed, total int64)) error {
	return encodeSparse(ctx, rawPath, sparseOutPath, blockSize, false, progress)
}

// SparseWithExplicitZeros writes zero blocks as FILL so signed bytes are never skipped.
func SparseWithExplicitZeros(ctx context.Context, rawPath, sparseOutPath string, progress func(processed, total int64)) error {
	return encodeSparse(ctx, rawPath, sparseOutPath, 4096, true, progress)
}

func encodeSparse(ctx context.Context, rawPath, sparseOutPath string, blockSize uint32, explicitZeros bool, progress func(processed, total int64)) error {
	const maxSparseBlockSize uint32 = 1 << 20
	if blockSize == 0 {
		blockSize = 4096
	}
	if blockSize%4 != 0 || blockSize > maxSparseBlockSize {
		return apperr.New(apperr.CodeInvalidPath, "Sparse 块大小必须为 4 的整数倍且不超过 1 MiB。", fmt.Sprintf("blockSize=%d", blockSize))
	}

	cleanIn := filepath.Clean(rawPath)
	inFile, err := os.Open(cleanIn)
	if err != nil {
		return apperr.Wrap(apperr.CodeFileNotFound, "无法打开待转稀疏的原始镜像文件。", cleanIn, err)
	}
	defer inFile.Close()

	st, err := inFile.Stat()
	if err != nil {
		return apperr.Wrap(apperr.CodeFileNotFound, "无法获取原始镜像大小。", cleanIn, err)
	}
	rawSize := st.Size()
	bs := int64(blockSize)
	totalBlocks64 := (rawSize + bs - 1) / bs
	if totalBlocks64 > 0xFFFFFFFF {
		return apperr.New(apperr.CodeUnsupportedFormat, "原始镜像块数超出 Sparse v1 32 位上限。", fmt.Sprintf("blocks=%d", totalBlocks64))
	}
	totalBlocks := uint32(totalBlocks64)

	cleanOut := filepath.Clean(sparseOutPath)
	if err := os.MkdirAll(filepath.Dir(cleanOut), 0o755); err != nil {
		return apperr.Wrap(apperr.CodeImageRepackFailed, "无法创建 Sparse 输出目录。", cleanOut, err)
	}
	outFile, err := os.OpenFile(cleanOut, os.O_CREATE|os.O_EXCL|os.O_RDWR, 0o644)
	if err != nil {
		return apperr.Wrap(apperr.CodeImageRepackFailed, "无法创建 Sparse 输出镜像文件。", cleanOut, err)
	}
	completed := false
	defer func() {
		_ = outFile.Close()
		if !completed {
			_ = os.Remove(cleanOut)
		}
	}()

	// Write placeholder 28-byte header; rewind at the end once totalChunks is finalized.
	placeholderHdr := rawFileHeader{
		Magic:           Magic,
		MajorVersion:    1,
		MinorVersion:    0,
		FileHeaderSize:  stdFileHeaderSize,
		ChunkHeaderSize: stdChunkHeaderSize,
		BlockSize:       blockSize,
		TotalBlocks:     totalBlocks,
		TotalChunks:     0,
		ImageChecksum:   0,
	}
	if err := binary.Write(outFile, binary.LittleEndian, &placeholderHdr); err != nil {
		return apperr.Wrap(apperr.CodeImageRepackFailed, "写入 Sparse 文件头失败。", "", err)
	}

	type pendingRun struct {
		kind      uint16
		fillBytes [4]byte
		startBlk  uint32
		count     uint32
	}

	var totalChunks uint32
	var cur pendingRun
	blkBuf := make([]byte, blockSize)
	copyBuf := make([]byte, streamBufferSize)

	flushRun := func() error {
		if cur.count == 0 {
			return nil
		}
		totalChunks++
		switch cur.kind {
		case ChunkTypeDontCare:
			ch := rawChunkHeader{
				ChunkType: ChunkTypeDontCare,
				ChunkSz:   cur.count,
				TotalSz:   uint32(stdChunkHeaderSize),
			}
			return binary.Write(outFile, binary.LittleEndian, &ch)

		case ChunkTypeFill:
			ch := rawChunkHeader{
				ChunkType: ChunkTypeFill,
				ChunkSz:   cur.count,
				TotalSz:   uint32(stdChunkHeaderSize) + 4,
			}
			if err := binary.Write(outFile, binary.LittleEndian, &ch); err != nil {
				return err
			}
			_, err := outFile.Write(cur.fillBytes[:])
			return err

		case ChunkTypeRaw:
			rawPayload := int64(cur.count) * bs
			ch := rawChunkHeader{
				ChunkType: ChunkTypeRaw,
				ChunkSz:   cur.count,
				TotalSz:   uint32(int64(stdChunkHeaderSize) + rawPayload),
			}
			if err := binary.Write(outFile, binary.LittleEndian, &ch); err != nil {
				return err
			}
			savedPos, err := inFile.Seek(0, io.SeekCurrent)
			if err != nil {
				return err
			}
			if _, err := inFile.Seek(int64(cur.startBlk)*bs, io.SeekStart); err != nil {
				return err
			}
			rem := rawPayload
			writtenBytes := int64(0)
			for rem > 0 {
				step := int64(len(copyBuf))
				if rem < step {
					step = rem
				}
				n, rErr := io.ReadFull(inFile, copyBuf[:step])
				if rErr != nil && rErr != io.EOF && rErr != io.ErrUnexpectedEOF {
					return rErr
				}
				if int64(n) < step {
					// Short read is only valid on the final logical block for an unaligned raw input tail.
					isFinalRun := uint64(cur.startBlk)+uint64(cur.count) == uint64(totalBlocks)
					actualEnd := int64(cur.startBlk)*bs + writtenBytes + int64(n)
					if !isFinalRun || rem != step || actualEnd != rawSize || step-int64(n) >= bs {
						return apperr.New(
							apperr.CodeCorruptedInput,
							"原始镜像在编码 Sparse 期间提前结束（源文件可能已被截断）。",
							fmt.Sprintf("startBlk=%d count=%d actualEnd=%d rawSize=%d", cur.startBlk, cur.count, actualEnd, rawSize),
						)
					}
					// Tail padding of unaligned raw input on the final logical block.
					for i := int64(n); i < step; i++ {
						copyBuf[i] = 0
					}
				}
				if _, wErr := outFile.Write(copyBuf[:step]); wErr != nil {
					return wErr
				}
				writtenBytes += step
				rem -= step
			}
			_, err = inFile.Seek(savedPos, io.SeekStart)
			return err
		}
		return nil
	}

	maxBlocksPerRawChunk := uint32(max(1, (64<<20)/bs))
	zeroBlk := make([]byte, blockSize)

	for blk := uint32(0); blk < totalBlocks; blk++ {
		if err := ctx.Err(); err != nil {
			return err
		}
		n, rErr := io.ReadFull(inFile, blkBuf)
		if rErr != nil && rErr != io.EOF && rErr != io.ErrUnexpectedEOF {
			return apperr.Wrap(apperr.CodeCorruptedInput, "读取原始镜像数据块失败。", fmt.Sprintf("block=%d", blk), rErr)
		}
		if n < int(blockSize) {
			isFinalBlk := blk+1 == totalBlocks
			expectedTail := int(rawSize - int64(blk)*bs)
			if !isFinalBlk || n != expectedTail {
				return apperr.New(
					apperr.CodeCorruptedInput,
					"原始镜像在编码 Sparse 期间提前结束（源文件可能已被截断）。",
					fmt.Sprintf("block=%d/%d read=%d expected=%d", blk, totalBlocks, n, expectedTail),
				)
			}
			for i := n; i < int(blockSize); i++ {
				blkBuf[i] = 0
			}
		}

		kind, fillPat := classifyBlock(blkBuf, zeroBlk)
		if explicitZeros && kind == ChunkTypeDontCare {
			kind = ChunkTypeFill
		}
		canMerge := cur.count > 0 && cur.kind == kind &&
			(kind != ChunkTypeFill || cur.fillBytes == fillPat) &&
			(kind != ChunkTypeRaw || cur.count < maxBlocksPerRawChunk)

		if canMerge {
			cur.count++
		} else {
			if err := flushRun(); err != nil {
				var ae *apperr.Error
				if errors.As(err, &ae) {
					return err
				}
				return apperr.Wrap(apperr.CodeImageRepackFailed, "写入 Sparse 数据块失败。", "", err)
			}
			cur = pendingRun{
				kind:      kind,
				fillBytes: fillPat,
				startBlk:  blk,
				count:     1,
			}
		}

		if progress != nil && (blk%256 == 0 || blk+1 == totalBlocks) {
			done := int64(blk+1) * bs
			if done > rawSize {
				done = rawSize
			}
			progress(done, rawSize)
		}
	}

	if err := flushRun(); err != nil {
		var ae *apperr.Error
		if errors.As(err, &ae) {
			return err
		}
		return apperr.Wrap(apperr.CodeImageRepackFailed, "写入末尾 Sparse 数据块失败。", "", err)
	}

	// Rewind and patch TotalChunks
	placeholderHdr.TotalChunks = totalChunks
	if _, err := outFile.Seek(0, io.SeekStart); err != nil {
		return apperr.Wrap(apperr.CodeImageRepackFailed, "回写 Sparse 块计数失败。", "", err)
	}
	if err := binary.Write(outFile, binary.LittleEndian, &placeholderHdr); err != nil {
		return apperr.Wrap(apperr.CodeImageRepackFailed, "更新 Sparse 文件头失败。", "", err)
	}
	if err := outFile.Close(); err != nil {
		return err
	}
	completed = true
	return nil
}

func fillBufferPattern(buf []byte, pat [4]byte) {
	for i := 0; i+4 <= len(buf); i += 4 {
		buf[i] = pat[0]
		buf[i+1] = pat[1]
		buf[i+2] = pat[2]
		buf[i+3] = pat[3]
	}
}

func classifyBlock(blk, zeroBlk []byte) (uint16, [4]byte) {
	var pat [4]byte
	if bytes.Equal(blk, zeroBlk) {
		return ChunkTypeDontCare, pat
	}
	copy(pat[:], blk[:4])
	for i := 4; i+4 <= len(blk); i += 4 {
		if blk[i] != pat[0] || blk[i+1] != pat[1] || blk[i+2] != pat[2] || blk[i+3] != pat[3] {
			return ChunkTypeRaw, [4]byte{}
		}
	}
	return ChunkTypeFill, pat
}
