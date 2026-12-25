package payload

import (
	"bytes"
	"crypto/sha256"
	"encoding/binary"
	"fmt"
	"hash"
	"hash/crc32"
	"hash/crc64"
	"io"

	"omniforge/internal/core/apperr"
)

// Pure-Go XZ (0xFD '7' 'z' 'X' 'Z' 0x00) + LZMA2 + LZMA1 streaming decoder
// supporting standard AOSP REPLACE_XZ extents without external dependencies.

var (
	xzHeaderMagic = []byte{0xFD, '7', 'z', 'X', 'Z', 0x00}
	xzFooterMagic = []byte{'Y', 'Z'}
	crc64XZTable  = crc64.MakeTable(crc64.ECMA)
)

// DecodeXZStream decodes one or more concatenated XZ streams from r into dst with bounded memory,
// verifying stream header/footer CRC32, block header CRC32, LZMA2 payload, block check
// (None/CRC32/CRC64/SHA-256), index record count & CRC32, and stream padding.
func DecodeXZStream(dst io.Writer, r io.Reader) (int64, error) {
	var totalWritten int64
	streams := 0
	for {
		var hdr [12]byte
		// Skip optional 4-byte-aligned zero stream padding between/after concatenated streams.
		if streams > 0 {
			var lead [4]byte
			for {
				n, err := io.ReadFull(r, lead[:])
				if err == io.EOF && n == 0 {
					return totalWritten, nil
				}
				if err != nil {
					return totalWritten, apperr.Wrap(apperr.CodeCorruptedInput, "读取后续 XZ 流填充或头部失败。", "", err)
				}
				if lead[0] == 0 && lead[1] == 0 && lead[2] == 0 && lead[3] == 0 {
					continue
				}
				copy(hdr[:4], lead[:])
				if _, err := io.ReadFull(r, hdr[4:]); err != nil {
					return totalWritten, apperr.Wrap(apperr.CodeCorruptedInput, "读取拼接 XZ 流头部失败。", "", err)
				}
				break
			}
		} else {
			if _, err := io.ReadFull(r, hdr[:]); err != nil {
				return 0, apperr.Wrap(apperr.CodeCorruptedInput, "读取 XZ 流头部失败。", "", err)
			}
		}
		if !bytes.Equal(hdr[0:6], xzHeaderMagic) {
			return totalWritten, apperr.New(apperr.CodeCorruptedInput, "数据块不是有效的 XZ 压缩流。", "")
		}
		if hdr[6] != 0 {
			return totalWritten, apperr.New(apperr.CodeUnsupportedFormat, "不支持的 XZ 流标志字节。", "")
		}
		checkType := hdr[7] & 0x0F
		if crc32.ChecksumIEEE(hdr[6:8]) != binary.LittleEndian.Uint32(hdr[8:12]) {
			return totalWritten, apperr.New(apperr.CodeCorruptedInput, "XZ 流头部 CRC32 校验失败。", "")
		}

		var blockCount uint64
		for {
			var firstByte [1]byte
			if _, err := io.ReadFull(r, firstByte[:]); err != nil {
				return totalWritten, apperr.Wrap(apperr.CodeCorruptedInput, "读取 XZ 块头长度失败。", "", err)
			}
			if firstByte[0] == 0x00 {
				if err := verifyXZIndexAndFooter(r, hdr[6:8], blockCount); err != nil {
					return totalWritten, err
				}
				streams++
				break
			}

			blockHdrSize := (int(firstByte[0]) + 1) * 4
			blockHdr := make([]byte, blockHdrSize)
			blockHdr[0] = firstByte[0]
			if _, err := io.ReadFull(r, blockHdr[1:]); err != nil {
				return totalWritten, apperr.Wrap(apperr.CodeCorruptedInput, "读取 XZ 块头失败。", "", err)
			}
			wantHdrCRC := binary.LittleEndian.Uint32(blockHdr[blockHdrSize-4:])
			if crc32.ChecksumIEEE(blockHdr[:blockHdrSize-4]) != wantHdrCRC {
				return totalWritten, apperr.New(apperr.CodeCorruptedInput, "XZ 块头 CRC32 校验失败。", "")
			}

			dictSize, err := parseXZBlockFilters(blockHdr[1 : blockHdrSize-4])
			if err != nil {
				return totalWritten, err
			}

			cr := &countingReader{r: r}
			var checkHash hash.Hash
			var checkLen int
			switch checkType {
			case 0x00:
				checkLen = 0
			case 0x01:
				checkHash = crc32.NewIEEE()
				checkLen = 4
			case 0x04:
				checkHash = crc64.New(crc64XZTable)
				checkLen = 8
			case 0x0A:
				checkHash = sha256.New()
				checkLen = 32
			default:
				return totalWritten, apperr.New(apperr.CodeUnsupportedFormat, fmt.Sprintf("不支持的 XZ 校验类型: 0x%x", checkType), "")
			}

			blockWriter := dst
			if checkHash != nil {
				blockWriter = io.MultiWriter(dst, checkHash)
			}

			n, err := decodeLZMA2(blockWriter, cr, dictSize)
			if err != nil {
				return totalWritten, err
			}
			totalWritten += n
			blockCount++

			// Consume 0–3 bytes of block padding to 4-byte boundary.
			if pad := (4 - (cr.n % 4)) % 4; pad > 0 {
				var padBuf [4]byte
				if _, err := io.ReadFull(r, padBuf[:pad]); err != nil {
					return totalWritten, apperr.Wrap(apperr.CodeCorruptedInput, "读取 XZ 块对齐填充失败。", "", err)
				}
			}

			if checkLen > 0 {
				gotCheck := make([]byte, checkLen)
				if _, err := io.ReadFull(r, gotCheck); err != nil {
					return totalWritten, apperr.Wrap(apperr.CodeCorruptedInput, "读取 XZ 块校验值失败。", "", err)
				}
				var wantCheck []byte
				switch checkType {
				case 0x01:
					wantCheck = make([]byte, 4)
					binary.LittleEndian.PutUint32(wantCheck, checkHash.(hash.Hash32).Sum32())
				case 0x04:
					wantCheck = make([]byte, 8)
					binary.LittleEndian.PutUint64(wantCheck, checkHash.(hash.Hash64).Sum64())
				case 0x0A:
					wantCheck = checkHash.Sum(nil)
				}
				if !bytes.Equal(gotCheck, wantCheck) {
					return totalWritten, apperr.New(apperr.CodeCorruptedInput, "XZ 块数据解压后校验和不匹配。", "")
				}
			}
		}
	}
}

func readXZVarint(r io.Reader, h hash.Hash32, byteCount *uint64) (uint64, error) {
	var val uint64
	var b [1]byte
	for i := 0; i < 9; i++ {
		if _, err := io.ReadFull(r, b[:]); err != nil {
			return 0, apperr.Wrap(apperr.CodeCorruptedInput, "读取 XZ 索引变长整数失败。", "", err)
		}
		_, _ = h.Write(b[:])
		*byteCount++
		val |= uint64(b[0]&0x7F) << (7 * i)
		if b[0]&0x80 == 0 {
			return val, nil
		}
	}
	return 0, apperr.New(apperr.CodeCorruptedInput, "XZ 索引变长整数超出规范长度。", "")
}

func verifyXZIndexAndFooter(r io.Reader, streamFlags []byte, expectedBlocks uint64) error {
	idxCRC := crc32.NewIEEE()
	_, _ = idxCRC.Write([]byte{0x00}) // already consumed index indicator byte
	var idxBytes uint64 = 1

	numRecords, err := readXZVarint(r, idxCRC, &idxBytes)
	if err != nil {
		return err
	}
	if numRecords != expectedBlocks {
		return apperr.New(apperr.CodeCorruptedInput, fmt.Sprintf("XZ 索引块数量不匹配（期望 %d，实际 %d）。", expectedBlocks, numRecords), "")
	}
	for i := uint64(0); i < numRecords; i++ {
		if _, err := readXZVarint(r, idxCRC, &idxBytes); err != nil {
			return err
		}
		if _, err := readXZVarint(r, idxCRC, &idxBytes); err != nil {
			return err
		}
	}
	// Index padding (0..3 zero bytes) to 4-byte boundary.
	if pad := (4 - (idxBytes % 4)) % 4; pad > 0 {
		var padBuf [4]byte
		if _, err := io.ReadFull(r, padBuf[:pad]); err != nil {
			return apperr.Wrap(apperr.CodeCorruptedInput, "读取 XZ 索引对齐填充失败。", "", err)
		}
		for _, pb := range padBuf[:pad] {
			if pb != 0 {
				return apperr.New(apperr.CodeCorruptedInput, "XZ 索引填充字节非零。", "")
			}
		}
		_, _ = idxCRC.Write(padBuf[:pad])
		idxBytes += pad
	}
	var wantIdxCRC [4]byte
	if _, err := io.ReadFull(r, wantIdxCRC[:]); err != nil {
		return apperr.Wrap(apperr.CodeCorruptedInput, "读取 XZ 索引 CRC32 失败。", "", err)
	}
	idxBytes += 4
	if idxCRC.Sum32() != binary.LittleEndian.Uint32(wantIdxCRC[:]) {
		return apperr.New(apperr.CodeCorruptedInput, "XZ 索引 CRC32 校验失败。", "")
	}

	// 12-byte Stream Footer: CRC32(4) + BackwardSize(4) + StreamFlags(2) + 'YZ'(2)
	var footer [12]byte
	if _, err := io.ReadFull(r, footer[:]); err != nil {
		return apperr.Wrap(apperr.CodeCorruptedInput, "读取 XZ 流尾部失败。", "", err)
	}
	if !bytes.Equal(footer[10:12], xzFooterMagic) {
		return apperr.New(apperr.CodeCorruptedInput, "XZ 流尾部标识（YZ）校验失败。", "")
	}
	if crc32.ChecksumIEEE(footer[4:10]) != binary.LittleEndian.Uint32(footer[0:4]) {
		return apperr.New(apperr.CodeCorruptedInput, "XZ 流尾部 CRC32 校验失败。", "")
	}
	if !bytes.Equal(footer[8:10], streamFlags) {
		return apperr.New(apperr.CodeCorruptedInput, "XZ 流尾部标志与头部不一致。", "")
	}
	backwardSize := (uint64(binary.LittleEndian.Uint32(footer[4:8])) + 1) * 4
	if backwardSize != idxBytes {
		return apperr.New(apperr.CodeCorruptedInput, "XZ 流尾部索引回溯长度不匹配。", "")
	}
	return nil
}

type countingReader struct {
	r io.Reader
	n int64
}

func (c *countingReader) Read(p []byte) (int, error) {
	n, err := c.r.Read(p)
	c.n += int64(n)
	return n, err
}

func parseXZBlockFilters(body []byte) (int, error) {
	if len(body) < 1 {
		return 0, apperr.New(apperr.CodeCorruptedInput, "XZ 块头为空。", "")
	}
	flags := body[0]
	pos := 1
	numFilters := int(flags&0x03) + 1
	readMultibyte := func() (uint64, error) {
		v, n := binary.Uvarint(body[pos:])
		if n <= 0 {
			return 0, apperr.New(apperr.CodeCorruptedInput, "XZ 块头变长整数损坏。", "")
		}
		pos += n
		return v, nil
	}
	if flags&0x40 != 0 { // compressed size present
		if _, err := readMultibyte(); err != nil {
			return 0, err
		}
	}
	if flags&0x80 != 0 { // uncompressed size present
		if _, err := readMultibyte(); err != nil {
			return 0, err
		}
	}

	if numFilters != 1 {
		return 0, apperr.New(apperr.CodeUnsupportedFormat, fmt.Sprintf("纯 Go XZ 解码器当前仅支持单 LZMA2 滤镜（该块含 %d 级滤镜，可配置外部 xz.exe 解码）。", numFilters), "")
	}
	filterID, err := readMultibyte()
	if err != nil {
		return 0, err
	}
	if filterID != 0x21 {
		return 0, apperr.New(apperr.CodeUnsupportedFormat, fmt.Sprintf("不支持的 XZ 滤镜 ID: 0x%x（需要 LZMA2 0x21）。", filterID), "")
	}
	propSize, err := readMultibyte()
	if err != nil || propSize != 1 || pos >= len(body) {
		return 0, apperr.New(apperr.CodeCorruptedInput, "XZ LZMA2 滤镜属性长度无效。", "")
	}
	dictProp := body[pos] & 0x3F
	if dictProp > 40 {
		return 0, apperr.New(apperr.CodeCorruptedInput, "XZ LZMA2 字典属性超出规范上限。", "")
	}
	const maxSupportedXZDictSize uint64 = 64 << 20
	if dictProp == 40 {
		return 0, apperr.New(apperr.CodeUnsupportedFormat, "XZ LZMA2 字典大小（4 GiB）超出纯 Go 解码器上限（64 MiB），请配置外部 xz.exe 解码。", "dictProp=40")
	}
	base := uint64(2 | (dictProp & 1))
	shift := uint(dictProp)/2 + 11
	dictSize64 := base << shift
	if dictSize64 < 4096 {
		dictSize64 = 4096
	}
	if dictSize64 > maxSupportedXZDictSize {
		return 0, apperr.New(apperr.CodeUnsupportedFormat, fmt.Sprintf("XZ LZMA2 字典大小（%d 字节）超出纯 Go 解码器上限（64 MiB），请配置外部 xz.exe 解码。", dictSize64), fmt.Sprintf("dictProp=%d dictSize=%d", dictProp, dictSize64))
	}
	return int(dictSize64), nil
}

// ---- Standard LZMA2 + LZMA1 Range Decoder (RFC / XZ Utils specification) ----

const (
	numStates      = 12
	numPosBitsMax  = 4
	numPosStates   = 1 << numPosBitsMax
	numLenToPos    = 4
	matchMinLen    = 2
	alignBits      = 4
	endPosModel    = 14
	probInitVal    = 1024
	numMoveBits    = 5
	kTopValue      = 1 << 24
)

type lzmaRangeDecoder struct {
	buf   []byte
	pos   int
	rg    uint32
	code  uint32
}

func newRangeDecoder(src []byte) (*lzmaRangeDecoder, error) {
	if len(src) < 5 || src[0] != 0 {
		return nil, apperr.New(apperr.CodeCorruptedInput, "LZMA Range Decoder 初始字节无效。", "")
	}
	code := binary.BigEndian.Uint32(src[1:5])
	return &lzmaRangeDecoder{
		buf:  src,
		pos:  5,
		rg:   0xFFFFFFFF,
		code: code,
	}, nil
}

func (rd *lzmaRangeDecoder) normalize() {
	if rd.rg < kTopValue {
		rd.rg <<= 8
		var b byte
		if rd.pos < len(rd.buf) {
			b = rd.buf[rd.pos]
			rd.pos++
		}
		rd.code = (rd.code << 8) | uint32(b)
	}
}

func (rd *lzmaRangeDecoder) decodeBit(prob *uint16) uint32 {
	rd.normalize()
	p := uint32(*prob)
	bound := (rd.rg >> 11) * p
	if rd.code < bound {
		rd.rg = bound
		*prob = uint16(p + ((2048 - p) >> numMoveBits))
		return 0
	}
	rd.rg -= bound
	rd.code -= bound
	*prob = uint16(p - (p >> numMoveBits))
	return 1
}

func (rd *lzmaRangeDecoder) decodeDirectBits(n int) uint32 {
	var res uint32
	for i := 0; i < n; i++ {
		rd.normalize()
		rd.rg >>= 1
		res <<= 1
		if rd.code >= rd.rg {
			rd.code -= rd.rg
			res |= 1
		}
	}
	return res
}

func (rd *lzmaRangeDecoder) decodeBitTree(probs []uint16, numBits int) uint32 {
	m := uint32(1)
	for i := 0; i < numBits; i++ {
		m = (m << 1) | rd.decodeBit(&probs[m])
	}
	return m - (uint32(1) << numBits)
}

func (rd *lzmaRangeDecoder) decodeReverseBitTree(probs []uint16, numBits int) uint32 {
	m := uint32(1)
	var sym uint32
	for i := 0; i < numBits; i++ {
		bit := rd.decodeBit(&probs[m])
		m = (m << 1) | bit
		sym |= bit << i
	}
	return sym
}

type lzmaLenDecoder struct {
	choice  uint16
	choice2 uint16
	low     [numPosStates][8]uint16
	mid     [numPosStates][8]uint16
	high    [256]uint16
}

func (ld *lzmaLenDecoder) reset() {
	ld.choice = probInitVal
	ld.choice2 = probInitVal
	for i := range ld.low {
		for j := range ld.low[i] {
			ld.low[i][j] = probInitVal
			ld.mid[i][j] = probInitVal
		}
	}
	for i := range ld.high {
		ld.high[i] = probInitVal
	}
}

func (ld *lzmaLenDecoder) decode(rd *lzmaRangeDecoder, posState uint32) uint32 {
	if rd.decodeBit(&ld.choice) == 0 {
		return rd.decodeBitTree(ld.low[posState][:], 3)
	}
	if rd.decodeBit(&ld.choice2) == 0 {
		return 8 + rd.decodeBitTree(ld.mid[posState][:], 3)
	}
	return 16 + rd.decodeBitTree(ld.high[:], 8)
}

type lzmaRingDict struct {
	buf       []byte
	pos       int
	full      bool
	dictPos   int64
	totalOut  int64
	dst       io.Writer
	flushFrom int
}

func newRingDict(size int, dst io.Writer) *lzmaRingDict {
	return &lzmaRingDict{buf: make([]byte, size), dst: dst}
}

func (d *lzmaRingDict) reset() {
	d.pos = 0
	d.full = false
	d.dictPos = 0
	d.flushFrom = 0
}

func (d *lzmaRingDict) flush() error {
	if d.pos > d.flushFrom {
		n, err := d.dst.Write(d.buf[d.flushFrom:d.pos])
		d.totalOut += int64(n)
		d.flushFrom = d.pos
		if err != nil {
			return err
		}
	}
	return nil
}

func (d *lzmaRingDict) putByte(b byte) error {
	d.buf[d.pos] = b
	d.pos++
	d.dictPos++
	if d.pos == len(d.buf) {
		if err := d.flush(); err != nil {
			return err
		}
		d.pos = 0
		d.flushFrom = 0
		d.full = true
	}
	return nil
}

func (d *lzmaRingDict) getByte(dist int) byte {
	idx := d.pos - dist - 1
	if idx < 0 {
		idx += len(d.buf)
	}
	return d.buf[idx]
}

func (d *lzmaRingDict) copyMatch(dist, length int) error {
	if dist < 0 || dist >= len(d.buf) || (!d.full && dist >= d.pos) {
		return apperr.New(apperr.CodeCorruptedInput, "LZMA 字典回溯距离越界。", fmt.Sprintf("dist=%d pos=%d", dist, d.pos))
	}
	for i := 0; i < length; i++ {
		if err := d.putByte(d.getByte(dist)); err != nil {
			return err
		}
	}
	return nil
}

func (d *lzmaRingDict) writeRaw(raw []byte) error {
	for len(raw) > 0 {
		space := len(d.buf) - d.pos
		step := len(raw)
		if step > space {
			step = space
		}
		copy(d.buf[d.pos:d.pos+step], raw[:step])
		d.pos += step
		d.dictPos += int64(step)
		raw = raw[step:]
		if d.pos == len(d.buf) {
			if err := d.flush(); err != nil {
				return err
			}
			d.pos = 0
			d.flushFrom = 0
			d.full = true
		}
	}
	return nil
}

type lzma1State struct {
	lc, lp, pb   uint
	propsReady   bool
	state        uint32
	rep0, rep1   uint32
	rep2, rep3   uint32
	isMatch      [numStates][numPosStates]uint16
	isRep        [numStates]uint16
	isRepG0      [numStates]uint16
	isRepG1      [numStates]uint16
	isRepG2      [numStates]uint16
	isRep0Long   [numStates][numPosStates]uint16
	posSlot      [numLenToPos][64]uint16
	posSpecial   [115]uint16
	posAlign     [16]uint16
	lenDec       lzmaLenDecoder
	repLenDec    lzmaLenDecoder
	litProbs     []uint16
}

func (s *lzma1State) setProps(prop byte) error {
	if prop >= 9*5*5 {
		return apperr.New(apperr.CodeCorruptedInput, "LZMA 属性字节超出规范范围。", fmt.Sprintf("prop=%d", prop))
	}
	p := uint(prop)
	s.lc = p % 9
	p /= 9
	s.lp = p % 5
	s.pb = p / 5
	if s.lc+s.lp > 4 {
		return apperr.New(apperr.CodeCorruptedInput, "LZMA2 要求 lc+lp <= 4。", fmt.Sprintf("lc=%d lp=%d", s.lc, s.lp))
	}
	s.litProbs = make([]uint16, 0x300<<(s.lc+s.lp))
	s.propsReady = true
	s.resetState()
	return nil
}

func (s *lzma1State) resetState() {
	s.state = 0
	s.rep0, s.rep1, s.rep2, s.rep3 = 0, 0, 0, 0
	for i := range s.isMatch {
		for j := range s.isMatch[i] {
			s.isMatch[i][j] = probInitVal
			s.isRep0Long[i][j] = probInitVal
		}
		s.isRep[i] = probInitVal
		s.isRepG0[i] = probInitVal
		s.isRepG1[i] = probInitVal
		s.isRepG2[i] = probInitVal
	}
	for i := range s.posSlot {
		for j := range s.posSlot[i] {
			s.posSlot[i][j] = probInitVal
		}
	}
	for i := range s.posSpecial {
		s.posSpecial[i] = probInitVal
	}
	for i := range s.posAlign {
		s.posAlign[i] = probInitVal
	}
	for i := range s.litProbs {
		s.litProbs[i] = probInitVal
	}
	s.lenDec.reset()
	s.repLenDec.reset()
}

func (s *lzma1State) decodeChunk(rd *lzmaRangeDecoder, dict *lzmaRingDict, uncompLen int) error {
	if !s.propsReady {
		return apperr.New(apperr.CodeCorruptedInput, "LZMA2 压缩块缺少前置属性初始化。", "")
	}
	posMask := uint32((1 << s.pb) - 1)
	lpMask := uint32((1 << s.lp) - 1)

	remaining := uncompLen
	for remaining > 0 {
		posState := uint32(dict.dictPos) & posMask
		if rd.decodeBit(&s.isMatch[s.state][posState]) == 0 {
			// Literal byte
			var prevByte byte
			if dict.pos > 0 || dict.full {
				prevByte = dict.getByte(0)
			}
			litState := ((uint32(dict.dictPos) & lpMask) << s.lc) + (uint32(prevByte) >> (8 - s.lc))
			probs := s.litProbs[litState*0x300 : (litState+1)*0x300]
			sym := uint32(1)
			if s.state >= 7 {
				matchByte := uint32(dict.getByte(int(s.rep0)))
				for sym < 0x100 {
					matchBit := (matchByte >> 7) & 1
					matchByte <<= 1
					bit := rd.decodeBit(&probs[0x100+(matchBit<<8)+sym])
					sym = (sym << 1) | bit
					if matchBit != bit {
						break
					}
				}
			}
			for sym < 0x100 {
				sym = (sym << 1) | rd.decodeBit(&probs[sym])
			}
			if err := dict.putByte(byte(sym - 0x100)); err != nil {
				return err
			}
			if s.state < 4 {
				s.state = 0
			} else if s.state < 10 {
				s.state -= 3
			} else {
				s.state -= 6
			}
			remaining--
			continue
		}

		// Match or RepMatch
		var length uint32
		if rd.decodeBit(&s.isRep[s.state]) == 1 {
			if rd.decodeBit(&s.isRepG0[s.state]) == 0 {
				if rd.decodeBit(&s.isRep0Long[s.state][posState]) == 0 {
					// ShortRep (1 byte)
					if s.state < 7 {
						s.state = 9
					} else {
						s.state = 11
					}
					if err := dict.copyMatch(int(s.rep0), 1); err != nil {
						return err
					}
					remaining--
					continue
				}
			} else {
				var dist uint32
				if rd.decodeBit(&s.isRepG1[s.state]) == 0 {
					dist = s.rep1
				} else {
					if rd.decodeBit(&s.isRepG2[s.state]) == 0 {
						dist = s.rep2
					} else {
						dist = s.rep3
						s.rep3 = s.rep2
					}
					s.rep2 = s.rep1
				}
				s.rep1 = s.rep0
				s.rep0 = dist
			}
			length = matchMinLen + s.repLenDec.decode(rd, posState)
			if s.state < 7 {
				s.state = 8
			} else {
				s.state = 11
			}
		} else {
			s.rep3 = s.rep2
			s.rep2 = s.rep1
			s.rep1 = s.rep0
			length = matchMinLen + s.lenDec.decode(rd, posState)
			if s.state < 7 {
				s.state = 7
			} else {
				s.state = 10
			}
			lenToPos := length - matchMinLen
			if lenToPos >= numLenToPos {
				lenToPos = numLenToPos - 1
			}
			posSlot := rd.decodeBitTree(s.posSlot[lenToPos][:], 6)
			if posSlot < 4 {
				s.rep0 = posSlot
			} else {
				numDirect := int((posSlot >> 1) - 1)
				s.rep0 = (2 | (posSlot & 1)) << numDirect
				if posSlot < endPosModel {
					base := int(s.rep0 - posSlot)
					s.rep0 += rd.decodeReverseBitTree(s.posSpecial[base:], numDirect)
				} else {
					s.rep0 += rd.decodeDirectBits(numDirect-alignBits) << alignBits
					s.rep0 += rd.decodeReverseBitTree(s.posAlign[:], alignBits)
				}
			}
		}

		if int(length) > remaining {
			return apperr.New(apperr.CodeCorruptedInput, "LZMA 匹配长度超出声明的块解压大小。", "")
		}
		if err := dict.copyMatch(int(s.rep0), int(length)); err != nil {
			return err
		}
		remaining -= int(length)
	}
	return nil
}

func decodeLZMA2(dst io.Writer, r io.Reader, dictSize int) (int64, error) {
	dict := newRingDict(dictSize, dst)
	var st lzma1State
	var ctrl [1]byte
	var hdr [5]byte

	for {
		if _, err := io.ReadFull(r, ctrl[:]); err != nil {
			return dict.totalOut, apperr.Wrap(apperr.CodeCorruptedInput, "读取 LZMA2 块控制字节失败。", "", err)
		}
		c := ctrl[0]
		if c == 0x00 {
			if err := dict.flush(); err != nil {
				return dict.totalOut, err
			}
			return dict.totalOut, nil
		}
		if c == 0x01 || c == 0x02 {
			// Uncompressed chunk
			if c == 0x01 {
				if err := dict.flush(); err != nil {
					return dict.totalOut, err
				}
				dict.reset()
			}
			if _, err := io.ReadFull(r, hdr[:2]); err != nil {
				return dict.totalOut, apperr.Wrap(apperr.CodeCorruptedInput, "读取 LZMA2 未压缩块长度失败。", "", err)
			}
			uncompLen := int(binary.BigEndian.Uint16(hdr[:2])) + 1
			raw := make([]byte, uncompLen)
			if _, err := io.ReadFull(r, raw); err != nil {
				return dict.totalOut, apperr.Wrap(apperr.CodeCorruptedInput, "读取 LZMA2 未压缩块载荷失败。", "", err)
			}
			if err := dict.writeRaw(raw); err != nil {
				return dict.totalOut, err
			}
			continue
		}
		if c < 0x80 {
			return dict.totalOut, apperr.New(apperr.CodeCorruptedInput, fmt.Sprintf("非法 LZMA2 控制字节: 0x%02x", c), "")
		}

		// LZMA compressed chunk: bits 6..5 determine reset level
		resetLevel := (c >> 5) & 0x03
		if _, err := io.ReadFull(r, hdr[:4]); err != nil {
			return dict.totalOut, apperr.Wrap(apperr.CodeCorruptedInput, "读取 LZMA2 压缩块头失败。", "", err)
		}
		uncompLen := (int(c&0x1F) << 16) + int(binary.BigEndian.Uint16(hdr[0:2])) + 1
		compLen := int(binary.BigEndian.Uint16(hdr[2:4])) + 1

		if resetLevel == 3 {
			if err := dict.flush(); err != nil {
				return dict.totalOut, err
			}
			dict.reset()
		}
		if resetLevel >= 2 {
			var propByte [1]byte
			if _, err := io.ReadFull(r, propByte[:]); err != nil {
				return dict.totalOut, apperr.Wrap(apperr.CodeCorruptedInput, "读取 LZMA2 属性字节失败。", "", err)
			}
			if err := st.setProps(propByte[0]); err != nil {
				return dict.totalOut, err
			}
		} else if resetLevel == 1 {
			st.resetState()
		}

		compData := make([]byte, compLen)
		if _, err := io.ReadFull(r, compData); err != nil {
			return dict.totalOut, apperr.Wrap(apperr.CodeCorruptedInput, "读取 LZMA2 压缩载荷失败。", "", err)
		}
		rd, err := newRangeDecoder(compData)
		if err != nil {
			return dict.totalOut, err
		}
		if err := st.decodeChunk(rd, dict, uncompLen); err != nil {
			return dict.totalOut, err
		}
	}
}
