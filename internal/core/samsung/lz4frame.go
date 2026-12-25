// Package samsung implements pure-Go Samsung Odin (.tar.md5 / .tar) and LZ4 Frame
// (-B6 1 MiB block size, --content-size) inspection, unpacking, and repacking
// per Spec Section 9 and Section 11 #8.
//
// This package is pure Go with zero GUI/Wails imports and zero external binary dependencies.
package samsung

import (
	"bufio"
	"encoding/binary"
	"fmt"
	"io"
	"math/bits"

	"omniforge/internal/core/apperr"
)

const (
	lz4FrameMagic    uint32 = 0x184D2204
	lz4SkippableMin  uint32 = 0x184D2A50
	lz4SkippableMax  uint32 = 0x184D2A5F
	lz4BlockSizeB6          = 1 << 20 // 1 MiB (-B6, Samsung Odin convention)
	lz4MaxBlockLimit        = 4 << 20 // 4 MiB (-B7 max standard LZ4 frame block)
)

// LZ4HeaderInfo describes the parsed header of a standard LZ4 Frame stream.
type LZ4HeaderInfo struct {
	Valid            bool   `json:"valid"`
	BlockIndep       bool   `json:"blockIndependent"`
	BlockChecksum    bool   `json:"blockChecksum"`
	HasContentSize   bool   `json:"hasContentSize"`
	ContentSize      uint64 `json:"contentSize,omitempty"`
	ContentChecksum  bool   `json:"contentChecksum"`
	BlockMaxID       int    `json:"blockMaxId"`    // 4=64KB, 5=256KB, 6=1MB (-B6), 7=4MB
	BlockMaxBytes    int    `json:"blockMaxBytes"` // decoded max block bytes
	HeaderByteLength int    `json:"headerByteLength"`
}

// InspectLZ4Header parses a standard LZ4 Frame header from r without decompressing payload blocks.
func InspectLZ4Header(r io.Reader) (LZ4HeaderInfo, error) {
	var magicBuf [4]byte
	if _, err := io.ReadFull(r, magicBuf[:]); err != nil {
		return LZ4HeaderInfo{}, err
	}
	magic := binary.LittleEndian.Uint32(magicBuf[:])
	if magic != lz4FrameMagic {
		return LZ4HeaderInfo{}, apperr.New(apperr.CodeUnsupportedFormat, "不是有效的标准 LZ4 Frame 文件头。", fmt.Sprintf("magic=0x%08x", magic))
	}

	var desc [2]byte
	if _, err := io.ReadFull(r, desc[:]); err != nil {
		return LZ4HeaderInfo{}, apperr.Wrap(apperr.CodeCorruptedInput, "LZ4 Frame 头部不完整。", "", err)
	}
	flg, bd := desc[0], desc[1]
	version := (flg >> 6) & 0x03
	if version != 1 {
		return LZ4HeaderInfo{}, apperr.New(apperr.CodeUnsupportedFormat, "不支持的 LZ4 Frame 版本号。", fmt.Sprintf("version=%d", version))
	}
	if (flg & 0x02) != 0 {
		return LZ4HeaderInfo{}, apperr.New(apperr.CodeCorruptedInput, "LZ4 Frame FLG 保留位非零。", fmt.Sprintf("flg=0x%02x", flg))
	}

	blockMaxID := int((bd >> 4) & 0x07)
	blockMaxBytes, ok := lz4BlockSizeForID(blockMaxID)
	if !ok {
		return LZ4HeaderInfo{}, apperr.New(apperr.CodeUnsupportedFormat, "不支持的 LZ4 Block Max Size 标识。", fmt.Sprintf("bd=0x%02x", bd))
	}

	info := LZ4HeaderInfo{
		Valid:           true,
		BlockIndep:      (flg & 0x20) != 0,
		BlockChecksum:   (flg & 0x10) != 0,
		HasContentSize:  (flg & 0x08) != 0,
		ContentChecksum: (flg & 0x04) != 0,
		BlockMaxID:      blockMaxID,
		BlockMaxBytes:   blockMaxBytes,
	}

	headerBytes := make([]byte, 0, 14)
	headerBytes = append(headerBytes, flg, bd)

	if info.HasContentSize {
		var cs [8]byte
		if _, err := io.ReadFull(r, cs[:]); err != nil {
			return LZ4HeaderInfo{}, apperr.Wrap(apperr.CodeCorruptedInput, "LZ4 Frame 缺少 Content Size 字段。", "", err)
		}
		info.ContentSize = binary.LittleEndian.Uint64(cs[:])
		headerBytes = append(headerBytes, cs[:]...)
	}
	if (flg & 0x01) != 0 { // DictID
		var dict [4]byte
		if _, err := io.ReadFull(r, dict[:]); err != nil {
			return LZ4HeaderInfo{}, apperr.Wrap(apperr.CodeCorruptedInput, "LZ4 Frame 缺少 DictID 字段。", "", err)
		}
		headerBytes = append(headerBytes, dict[:]...)
	}

	var hc [1]byte
	if _, err := io.ReadFull(r, hc[:]); err != nil {
		return LZ4HeaderInfo{}, apperr.Wrap(apperr.CodeCorruptedInput, "LZ4 Frame 缺少头部校验字节。", "", err)
	}
	wantHC := byte((xxh32Bytes(headerBytes, 0) >> 8) & 0xFF)
	if hc[0] != wantHC {
		return LZ4HeaderInfo{}, apperr.New(apperr.CodeCorruptedInput, "LZ4 Frame 头部 XXH32 校验和不匹配。", fmt.Sprintf("got=0x%02x want=0x%02x", hc[0], wantHC))
	}
	info.HeaderByteLength = 4 + len(headerBytes) + 1
	return info, nil
}

// CompressLZ4FrameB6 streams uncompressed data from src and writes a standard LZ4 Frame
// matching `lz4 -B6 --content-size` (Spec Section 11 #8):
//   - Independent 1 MiB blocks (BD = 0x60)
//   - Explicit 8-byte content size + XXH32 content checksum (FLG = 0x6C)
func CompressLZ4FrameB6(dst io.Writer, src io.Reader, contentSize uint64) (int64, error) {
	bw := bufio.NewWriterSize(dst, 256<<10)
	var written int64

	// Write Magic + FLG (0x6C: ver=01, B.Indep=1, B.Checksum=0, C.Size=1, C.Checksum=1) + BD (0x60: -B6 1 MiB) + ContentSize + HC
	var hdr [15]byte
	binary.LittleEndian.PutUint32(hdr[0:4], lz4FrameMagic)
	hdr[4] = 0x6C // version=01 | B.Indep | C.Size | C.Checksum
	hdr[5] = 0x60 // Block Max Size = 6 (1 MiB / -B6)
	binary.LittleEndian.PutUint64(hdr[6:14], contentSize)
	hdr[14] = byte((xxh32Bytes(hdr[4:14], 0) >> 8) & 0xFF)
	n, err := bw.Write(hdr[:])
	written += int64(n)
	if err != nil {
		return written, err
	}

	rawBuf := make([]byte, lz4BlockSizeB6)
	compBuf := make([]byte, lz4BlockSizeB6+lz4BlockSizeB6/255+64)
	var xxh xxh32State
	xxh.Reset(0)
	var totalRead uint64

	for {
		nr, rErr := io.ReadFull(src, rawBuf)
		if nr > 0 {
			block := rawBuf[:nr]
			totalRead += uint64(nr)
			xxh.Write(block)

			var blkHdr [4]byte
			compLen := compressLZ4Block(compBuf, block)
			if compLen > 0 && compLen < nr {
				binary.LittleEndian.PutUint32(blkHdr[:], uint32(compLen))
				wn, wErr := bw.Write(blkHdr[:])
				written += int64(wn)
				if wErr != nil {
					return written, wErr
				}
				wn, wErr = bw.Write(compBuf[:compLen])
				written += int64(wn)
				if wErr != nil {
					return written, wErr
				}
			} else {
				// Store uncompressed block (highest bit set per LZ4 Frame spec).
				binary.LittleEndian.PutUint32(blkHdr[:], 0x80000000|uint32(nr))
				wn, wErr := bw.Write(blkHdr[:])
				written += int64(wn)
				if wErr != nil {
					return written, wErr
				}
				wn, wErr = bw.Write(block)
				written += int64(wn)
				if wErr != nil {
					return written, wErr
				}
			}
		}
		if rErr == io.EOF || rErr == io.ErrUnexpectedEOF {
			break
		}
		if rErr != nil {
			return written, rErr
		}
	}

	if totalRead != contentSize {
		return written, apperr.New(apperr.CodeCorruptedInput, "压缩过程中输入文件大小发生变化，与声明的 content-size 不一致。",
			fmt.Sprintf("read=%d declared=%d", totalRead, contentSize))
	}

	// EndMark (0x00000000) + 4-byte LE XXH32 Content Checksum
	var trailer [8]byte
	binary.LittleEndian.PutUint32(trailer[0:4], 0)
	binary.LittleEndian.PutUint32(trailer[4:8], xxh.Sum32())
	n, err = bw.Write(trailer[:])
	written += int64(n)
	if err != nil {
		return written, err
	}
	if err := bw.Flush(); err != nil {
		return written, err
	}
	return written, nil
}

// DecompressLZ4Frame streams one or more concatenated standard LZ4 frames (and skippable frames)
// from src to dst, verifying header checksums, optional block checksums, content size, and content checksum.
func DecompressLZ4Frame(dst io.Writer, src io.Reader) (int64, LZ4HeaderInfo, error) {
	br := bufio.NewReaderSize(src, 256<<10)
	bw := bufio.NewWriterSize(dst, 256<<10)
	var totalOut int64
	var firstHeader LZ4HeaderInfo
	framesDecoded := 0

	for {
		var magicBuf [4]byte
		_, err := io.ReadFull(br, magicBuf[:])
		if err == io.EOF {
			if framesDecoded == 0 {
				return 0, LZ4HeaderInfo{}, apperr.New(apperr.CodeCorruptedInput, "LZ4 输入为空。", "")
			}
			break
		}
		if err != nil {
			return totalOut, firstHeader, apperr.Wrap(apperr.CodeCorruptedInput, "读取 LZ4 帧魔数失败。", "", err)
		}
		magic := binary.LittleEndian.Uint32(magicBuf[:])
		if magic >= lz4SkippableMin && magic <= lz4SkippableMax {
			var skipLenBuf [4]byte
			if _, err := io.ReadFull(br, skipLenBuf[:]); err != nil {
				return totalOut, firstHeader, apperr.Wrap(apperr.CodeCorruptedInput, "LZ4 Skippable 帧长度不完整。", "", err)
			}
			skipLen := int64(binary.LittleEndian.Uint32(skipLenBuf[:]))
			if _, err := io.CopyN(io.Discard, br, skipLen); err != nil {
				return totalOut, firstHeader, apperr.Wrap(apperr.CodeCorruptedInput, "跳过 LZ4 Skippable 帧失败。", "", err)
			}
			continue
		}

		// Re-feed magic + rest of header to InspectLZ4Header via MultiReader.
		hdrReader := io.MultiReader(bytesReader(magicBuf[:]), br)
		hdr, err := InspectLZ4Header(hdrReader)
		if err != nil {
			return totalOut, firstHeader, err
		}
		if !hdr.BlockIndep {
			return totalOut, firstHeader, apperr.New(apperr.CodeUnsupportedFormat, "暂不支持依赖块模式（linked blocks）的 LZ4 帧。", "")
		}
		if framesDecoded == 0 {
			firstHeader = hdr
		}
		framesDecoded++

		blockBuf := make([]byte, hdr.BlockMaxBytes)
		outBuf := make([]byte, hdr.BlockMaxBytes)
		var xxh xxh32State
		xxh.Reset(0)
		var frameOut uint64

		for {
			var blkHdr [4]byte
			if _, err := io.ReadFull(br, blkHdr[:]); err != nil {
				return totalOut, firstHeader, apperr.Wrap(apperr.CodeCorruptedInput, "LZ4 数据块头不完整。", "", err)
			}
			rawSize := binary.LittleEndian.Uint32(blkHdr[:])
			if rawSize == 0 {
				break // EndMark
			}
			uncompressed := (rawSize & 0x80000000) != 0
			blkSize := int(rawSize & 0x7FFFFFFF)
			if blkSize > hdr.BlockMaxBytes {
				return totalOut, firstHeader, apperr.New(apperr.CodeCorruptedInput, "LZ4 数据块长度超过帧声明上限。",
					fmt.Sprintf("block=%d max=%d", blkSize, hdr.BlockMaxBytes))
			}
			data := blockBuf[:blkSize]
			if _, err := io.ReadFull(br, data); err != nil {
				return totalOut, firstHeader, apperr.Wrap(apperr.CodeCorruptedInput, "LZ4 数据块内容截断。", "", err)
			}
			if hdr.BlockChecksum {
				var bc [4]byte
				if _, err := io.ReadFull(br, bc[:]); err != nil {
					return totalOut, firstHeader, apperr.Wrap(apperr.CodeCorruptedInput, "LZ4 块校验和不完整。", "", err)
				}
				if got, want := xxh32Bytes(data, 0), binary.LittleEndian.Uint32(bc[:]); got != want {
					return totalOut, firstHeader, apperr.New(apperr.CodeCorruptedInput, "LZ4 块 XXH32 校验和不匹配。",
						fmt.Sprintf("got=0x%08x want=0x%08x", got, want))
				}
			}

			var decoded []byte
			if uncompressed {
				decoded = data
			} else {
				dn, dErr := decompressLZ4Block(outBuf, data)
				if dErr != nil {
					return totalOut, firstHeader, apperr.Wrap(apperr.CodeCorruptedInput, "LZ4 块解压失败。", "", dErr)
				}
				decoded = outBuf[:dn]
			}
			if hdr.ContentChecksum {
				xxh.Write(decoded)
			}
			if _, err := bw.Write(decoded); err != nil {
				return totalOut, firstHeader, err
			}
			frameOut += uint64(len(decoded))
			totalOut += int64(len(decoded))
		}

		if hdr.ContentChecksum {
			var cc [4]byte
			if _, err := io.ReadFull(br, cc[:]); err != nil {
				return totalOut, firstHeader, apperr.Wrap(apperr.CodeCorruptedInput, "LZ4 内容校验和不完整。", "", err)
			}
			if got, want := xxh.Sum32(), binary.LittleEndian.Uint32(cc[:]); got != want {
				return totalOut, firstHeader, apperr.New(apperr.CodeCorruptedInput, "LZ4 内容 XXH32 校验和不匹配。",
					fmt.Sprintf("got=0x%08x want=0x%08x", got, want))
			}
		}
		if hdr.HasContentSize && frameOut != hdr.ContentSize {
			return totalOut, firstHeader, apperr.New(apperr.CodeCorruptedInput, "LZ4 解压后体积与帧头声明的 content-size 不一致。",
				fmt.Sprintf("got=%d want=%d", frameOut, hdr.ContentSize))
		}
	}

	if err := bw.Flush(); err != nil {
		return totalOut, firstHeader, err
	}
	return totalOut, firstHeader, nil
}

func lz4BlockSizeForID(id int) (int, bool) {
	switch id {
	case 4:
		return 64 << 10, true
	case 5:
		return 256 << 10, true
	case 6:
		return 1 << 20, true
	case 7:
		return 4 << 20, true
	default:
		return 0, false
	}
}

type sliceReader []byte

func bytesReader(b []byte) io.Reader {
	r := sliceReader(b)
	return &r
}

func (r *sliceReader) Read(p []byte) (int, error) {
	if len(*r) == 0 {
		return 0, io.EOF
	}
	n := copy(p, *r)
	*r = (*r)[n:]
	return n, nil
}

// compressLZ4Block implements standard LZ4 block compression. Returns 0 if output
// does not shrink below len(src) so caller stores an uncompressed block cleanly.
func compressLZ4Block(dst, src []byte) int {
	n := len(src)
	if n < 13 || len(dst) < n {
		return 0
	}
	const (
		hashLog     = 14
		hashSize    = 1 << hashLog
		minMatch    = 4
		lastLitSafe = 5
		mfLimit     = 12
		maxDistance = 65535
	)
	var table [hashSize]int
	for i := range table {
		table[i] = -1
	}

	hash4 := func(pos int) uint32 {
		v := binary.LittleEndian.Uint32(src[pos : pos+4])
		return (v * 2654435761) >> (32 - hashLog)
	}

	s := 0
	anchor := 0
	d := 0
	matchLimit := n - lastLitSafe
	searchLimit := n - mfLimit

	for s <= searchLimit {
		h := hash4(s)
		ref := table[h]
		table[h] = s
		if ref < 0 || s-ref > maxDistance ||
			src[ref] != src[s] || src[ref+1] != src[s+1] || src[ref+2] != src[s+2] || src[ref+3] != src[s+3] {
			s++
			continue
		}

		// Extend match forward.
		mLen := minMatch
		for s+mLen < matchLimit && src[ref+mLen] == src[s+mLen] {
			mLen++
		}

		litLen := s - anchor
		tokPos := d
		d++
		if d >= n {
			return 0
		}

		// Encode literal length.
		var tok byte
		if litLen >= 15 {
			tok = 0xF0
			rem := litLen - 15
			for rem >= 255 {
				if d >= n {
					return 0
				}
				dst[d] = 255
				d++
				rem -= 255
			}
			if d >= n {
				return 0
			}
			dst[d] = byte(rem)
			d++
		} else {
			tok = byte(litLen << 4)
		}

		// Copy literals.
		if d+litLen+2 >= n {
			return 0
		}
		copy(dst[d:], src[anchor:s])
		d += litLen

		// Write 2-byte little-endian match offset.
		offset := uint16(s - ref)
		dst[d] = byte(offset)
		dst[d+1] = byte(offset >> 8)
		d += 2

		// Encode match length (mLen - 4).
		mlCode := mLen - minMatch
		if mlCode >= 15 {
			tok |= 0x0F
			rem := mlCode - 15
			for rem >= 255 {
				if d >= n {
					return 0
				}
				dst[d] = 255
				d++
				rem -= 255
			}
			if d >= n {
				return 0
			}
			dst[d] = byte(rem)
			d++
		} else {
			tok |= byte(mlCode)
		}
		dst[tokPos] = tok

		s += mLen
		anchor = s
	}

	// Emit trailing literals.
	lastLit := n - anchor
	if d+1+lastLit/255+1+lastLit >= n {
		return 0
	}
	if lastLit >= 15 {
		dst[d] = 0xF0
		d++
		rem := lastLit - 15
		for rem >= 255 {
			dst[d] = 255
			d++
			rem -= 255
		}
		dst[d] = byte(rem)
		d++
	} else {
		dst[d] = byte(lastLit << 4)
		d++
	}
	copy(dst[d:], src[anchor:n])
	d += lastLit
	return d
}

// decompressLZ4Block decodes one standard LZ4 compressed block into dst.
func decompressLZ4Block(dst, src []byte) (int, error) {
	s, d := 0, 0
	slen, dlen := len(src), len(dst)

	for s < slen {
		tok := src[s]
		s++

		litLen := int(tok >> 4)
		if litLen == 15 {
			for {
				if s >= slen {
					return d, fmt.Errorf("truncated lz4 literal length")
				}
				ext := int(src[s])
				s++
				litLen += ext
				if ext != 255 {
					break
				}
			}
		}
		if s+litLen > slen || d+litLen > dlen {
			return d, fmt.Errorf("lz4 literal out of bounds")
		}
		copy(dst[d:d+litLen], src[s:s+litLen])
		s += litLen
		d += litLen

		if s == slen {
			break // End of block after final literals
		}
		if s+2 > slen {
			return d, fmt.Errorf("truncated lz4 match offset")
		}
		offset := int(binary.LittleEndian.Uint16(src[s : s+2]))
		s += 2
		if offset == 0 || offset > d {
			return d, fmt.Errorf("invalid lz4 match offset %d at out pos %d", offset, d)
		}

		matchLen := int(tok&0x0F) + 4
		if tok&0x0F == 15 {
			for {
				if s >= slen {
					return d, fmt.Errorf("truncated lz4 match length")
				}
				ext := int(src[s])
				s++
				matchLen += ext
				if ext != 255 {
					break
				}
			}
		}
		if d+matchLen > dlen {
			return d, fmt.Errorf("lz4 match exceeds block limit")
		}
		// Copy byte-by-byte when offset < matchLen to support overlapping RLE matches properly.
		srcPos := d - offset
		if offset >= matchLen {
			copy(dst[d:d+matchLen], dst[srcPos:srcPos+matchLen])
			d += matchLen
		} else {
			for i := 0; i < matchLen; i++ {
				dst[d] = dst[srcPos+i]
				d++
			}
		}
	}
	return d, nil
}

// Pure-Go standard XXH32 streaming implementation (used by LZ4 Frame header & content checksums).
const (
	xxhPrime1 uint32 = 2654435761
	xxhPrime2 uint32 = 2246822519
	xxhPrime3 uint32 = 3266489917
	xxhPrime4 uint32 = 668265263
	xxhPrime5 uint32 = 374761393
)

type xxh32State struct {
	seed   uint32
	v1     uint32
	v2     uint32
	v3     uint32
	v4     uint32
	total  uint64
	mem    [16]byte
	memLen int
}

func (x *xxh32State) Reset(seed uint32) {
	x.seed = seed
	x.v1 = seed + xxhPrime1 + xxhPrime2
	x.v2 = seed + xxhPrime2
	x.v3 = seed
	x.v4 = seed - xxhPrime1
	x.total = 0
	x.memLen = 0
}

func (x *xxh32State) Write(p []byte) {
	x.total += uint64(len(p))
	if x.memLen+len(p) < 16 {
		copy(x.mem[x.memLen:], p)
		x.memLen += len(p)
		return
	}
	if x.memLen > 0 {
		need := 16 - x.memLen
		copy(x.mem[x.memLen:], p[:need])
		x.roundBlock(x.mem[:])
		p = p[need:]
		x.memLen = 0
	}
	for len(p) >= 16 {
		x.roundBlock(p[:16])
		p = p[16:]
	}
	if len(p) > 0 {
		copy(x.mem[:], p)
		x.memLen = len(p)
	}
}

func (x *xxh32State) roundBlock(b []byte) {
	x.v1 = xxh32Round(x.v1, binary.LittleEndian.Uint32(b[0:4]))
	x.v2 = xxh32Round(x.v2, binary.LittleEndian.Uint32(b[4:8]))
	x.v3 = xxh32Round(x.v3, binary.LittleEndian.Uint32(b[8:12]))
	x.v4 = xxh32Round(x.v4, binary.LittleEndian.Uint32(b[12:16]))
}

func (x *xxh32State) Sum32() uint32 {
	var h uint32
	if x.total >= 16 {
		h = bits.RotateLeft32(x.v1, 1) + bits.RotateLeft32(x.v2, 7) + bits.RotateLeft32(x.v3, 12) + bits.RotateLeft32(x.v4, 18)
	} else {
		h = x.seed + xxhPrime5
	}
	h += uint32(x.total)

	p := x.mem[:x.memLen]
	for len(p) >= 4 {
		h += binary.LittleEndian.Uint32(p[:4]) * xxhPrime3
		h = bits.RotateLeft32(h, 17) * xxhPrime4
		p = p[4:]
	}
	for len(p) > 0 {
		h += uint32(p[0]) * xxhPrime5
		h = bits.RotateLeft32(h, 11) * xxhPrime1
		p = p[1:]
	}
	h ^= h >> 15
	h *= xxhPrime2
	h ^= h >> 13
	h *= xxhPrime3
	h ^= h >> 16
	return h
}

func xxh32Round(acc, input uint32) uint32 {
	acc += input * xxhPrime2
	acc = bits.RotateLeft32(acc, 13)
	acc *= xxhPrime1
	return acc
}

func xxh32Bytes(data []byte, seed uint32) uint32 {
	var st xxh32State
	st.Reset(seed)
	st.Write(data)
	return st.Sum32()
}
