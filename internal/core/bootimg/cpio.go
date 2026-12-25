package bootimg

import (
	"bytes"
	"compress/gzip"
	"encoding/binary"
	"fmt"
	"io"
	"strconv"
	"strings"

	"omniforge/internal/core/apperr"
	"omniforge/internal/core/samsung"
)

// CPIOEntry represents one file, directory, or symlink inside a newc (070701) CPIO ramdisk.
type CPIOEntry struct {
	Name      string
	Mode      uint32
	UID       uint32
	GID       uint32
	Ino       uint32
	Nlink     uint32
	RdevMajor uint32
	RdevMinor uint32
	Data      []byte
}

const (
	cpioHeaderLen = 110
	cpioModeDir   = 0o040000
	cpioModeReg   = 0o100000
)

var maxRamdiskDecodeBytes = 128 << 20

func align4(n int) int {
	return (n + 3) &^ 3
}

// ParseNewcCPIO parses an uncompressed SVR4 newc (`070701` / `070702`) CPIO stream,
// supporting hardlink payload sharing and concatenated multi-archive initramfs streams.
func ParseNewcCPIO(raw []byte) ([]CPIOEntry, error) {
	var entries []CPIOEntry
	usedInos := make(map[uint32]bool)
	var maxIno uint32
	archiveNum := 0
	archiveStart := 0

	finalizeArchive := func() {
		if archiveStart >= len(entries) {
			return
		}
		seg := entries[archiveStart:]
		// Resolve SVR4 newc hardlink groups: only the last entry of an inode group carries file data.
		groups := make(map[uint32][]int)
		for i := range seg {
			e := &seg[i]
			if e.Ino != 0 && (e.Mode&0o170000) == cpioModeReg {
				groups[e.Ino] = append(groups[e.Ino], i)
			}
		}
		for _, idxs := range groups {
			if len(idxs) < 2 {
				continue
			}
			var payload []byte
			for k := len(idxs) - 1; k >= 0; k-- {
				if len(seg[idxs[k]].Data) > 0 {
					payload = seg[idxs[k]].Data
					break
				}
			}
			if len(payload) > 0 {
				for _, idx := range idxs {
					if len(seg[idx].Data) == 0 {
						cp := make([]byte, len(payload))
						copy(cp, payload)
						seg[idx].Data = cp
					}
				}
			}
		}
		// Prevent cross-archive inode collisions in concatenated initramfs streams.
		if archiveNum > 0 {
			remap := make(map[uint32]uint32)
			for i := range seg {
				ino := seg[i].Ino
				if ino == 0 {
					continue
				}
				if mapped, ok := remap[ino]; ok {
					seg[i].Ino = mapped
					continue
				}
				if usedInos[ino] {
					maxIno++
					for usedInos[maxIno] {
						maxIno++
					}
					remap[ino] = maxIno
					seg[i].Ino = maxIno
				}
			}
		}
		for i := range seg {
			if ino := seg[i].Ino; ino != 0 {
				usedInos[ino] = true
				if ino > maxIno {
					maxIno = ino
				}
			}
		}
		archiveNum++
		archiveStart = len(entries)
	}

	off := 0
	for off+cpioHeaderLen <= len(raw) {
		magic := string(raw[off : off+6])
		if magic != "070701" && magic != "070702" {
			return nil, apperr.New(apperr.CodeCorruptedInput, "Ramdisk CPIO 头部魔数无效（非标准 newc 070701）。", fmt.Sprintf("off=%d magic=%q", off, magic))
		}
		parseHex := func(start int) (uint32, error) {
			v, err := strconv.ParseUint(string(raw[off+start:off+start+8]), 16, 32)
			return uint32(v), err
		}
		ino, err0 := parseHex(6)
		mode, err1 := parseHex(14)
		uid, err2 := parseHex(22)
		gid, err3 := parseHex(30)
		nlink, errNlink := parseHex(38)
		fileSize, err4 := parseHex(54)
		rdevMajor, errRMaj := parseHex(78)
		rdevMinor, errRMin := parseHex(86)
		nameSize, err5 := parseHex(94)
		if err0 != nil || err1 != nil || err2 != nil || err3 != nil || errNlink != nil || err4 != nil || errRMaj != nil || errRMin != nil || err5 != nil {
			return nil, apperr.New(apperr.CodeCorruptedInput, "Ramdisk CPIO 十六进制字段解析失败。", fmt.Sprintf("off=%d", off))
		}
		nameStart := off + cpioHeaderLen
		nameEnd := nameStart + int(nameSize)
		if nameEnd > len(raw) || nameSize == 0 {
			return nil, apperr.New(apperr.CodeCorruptedInput, "Ramdisk CPIO 文件名区越界。", fmt.Sprintf("off=%d nameSize=%d", off, nameSize))
		}
		name := strings.TrimRight(string(raw[nameStart:nameEnd]), "\x00")
		dataStart := align4(nameEnd)
		dataEnd := dataStart + int(fileSize)
		if dataEnd > len(raw) {
			return nil, apperr.New(apperr.CodeCorruptedInput, "Ramdisk CPIO 数据区越界。", fmt.Sprintf("name=%s size=%d", name, fileSize))
		}
		if name == "TRAILER!!!" {
			finalizeArchive()
			off = align4(dataEnd)
			for off < len(raw) && raw[off] == 0 {
				off++
			}
			if off+6 <= len(raw) && (string(raw[off:off+6]) == "070701" || string(raw[off:off+6]) == "070702") {
				continue
			}
			break
		}
		payload := make([]byte, fileSize)
		copy(payload, raw[dataStart:dataEnd])
		entries = append(entries, CPIOEntry{
			Name:      strings.TrimPrefix(name, "./"),
			Mode:      mode,
			UID:       uid,
			GID:       gid,
			Ino:       ino,
			Nlink:     nlink,
			RdevMajor: rdevMajor,
			RdevMinor: rdevMinor,
			Data:      payload,
		})
		off = align4(dataEnd)
	}
	finalizeArchive()
	return entries, nil
}

// BuildNewcCPIO encodes entries into a standard 4-byte aligned SVR4 newc (`070701`) CPIO archive.
func BuildNewcCPIO(entries []CPIOEntry) []byte {
	var buf bytes.Buffer

	// Identify regular-file hardlink groups (shared non-zero Ino, Nlink > 1, identical payload).
	// In SVR4 newc format, only the last entry of a hardlink group carries the payload.
	candidateGroups := make(map[uint32][]int)
	for i, e := range entries {
		if e.Ino != 0 && e.Nlink > 1 && (e.Mode&0o170000) == cpioModeReg {
			candidateGroups[e.Ino] = append(candidateGroups[e.Ino], i)
		}
	}
	inHardlinkGroup := make(map[int]uint32)  // entry index -> group count (nlink)
	hardlinkLastIdx := make(map[uint32]int)  // ino -> last entry index in group
	hardlinkInoUsed := make(map[uint32]bool) // reserved inos for hardlink groups
	for ino, idxs := range candidateGroups {
		if len(idxs) < 2 {
			continue
		}
		refData := entries[idxs[len(idxs)-1]].Data
		same := true
		for _, idx := range idxs[:len(idxs)-1] {
			if len(entries[idx].Data) > 0 && !bytes.Equal(entries[idx].Data, refData) {
				same = false
				break
			}
		}
		if !same {
			continue
		}
		hardlinkLastIdx[ino] = idxs[len(idxs)-1]
		hardlinkInoUsed[ino] = true
		for _, idx := range idxs {
			inHardlinkGroup[idx] = uint32(len(idxs))
		}
	}

	// Reserve all explicit non-colliding inodes so auto-allocated inodes never collide.
	usedIno := make(map[uint32]bool, len(entries))
	for ino := range hardlinkInoUsed {
		usedIno[ino] = true
	}
	assignedIno := make([]uint32, len(entries))
	for i, e := range entries {
		if _, isHL := inHardlinkGroup[i]; isHL {
			assignedIno[i] = e.Ino
			continue
		}
		if e.Ino != 0 && !usedIno[e.Ino] {
			assignedIno[i] = e.Ino
			usedIno[e.Ino] = true
		}
	}
	var nextIno uint32 = 1
	for i := range entries {
		if assignedIno[i] != 0 {
			continue
		}
		for usedIno[nextIno] {
			nextIno++
		}
		assignedIno[i] = nextIno
		usedIno[nextIno] = true
		nextIno++
	}

	writeEntry := func(ino uint32, nlink uint32, e CPIOEntry, data []byte) {
		nameBytes := append([]byte(e.Name), 0)
		hdr := fmt.Sprintf(
			"070701%08X%08X%08X%08X%08X%08X%08X%08X%08X%08X%08X%08X%08X",
			ino,
			e.Mode,
			e.UID,
			e.GID,
			nlink,
			uint32(0),         // mtime (deterministic)
			uint32(len(data)), // filesize
			uint32(0),         // devmajor
			uint32(0),         // devminor
			e.RdevMajor,
			e.RdevMinor,
			uint32(len(nameBytes)),
			uint32(0), // check
		)
		_, _ = buf.WriteString(hdr)
		_, _ = buf.Write(nameBytes)
		for buf.Len()%4 != 0 {
			_ = buf.WriteByte(0)
		}
		if len(data) > 0 {
			_, _ = buf.Write(data)
			for buf.Len()%4 != 0 {
				_ = buf.WriteByte(0)
			}
		}
	}

	for i, e := range entries {
		ino := assignedIno[i]
		data := e.Data
		var nlink uint32
		if hlCount, isHL := inHardlinkGroup[i]; isHL {
			nlink = hlCount
			if hardlinkLastIdx[ino] != i {
				data = nil
			}
		} else if (e.Mode & 0o170000) == cpioModeDir {
			nlink = e.Nlink
			if nlink < 2 {
				nlink = 2
			}
		} else if (e.Mode & 0o170000) == cpioModeReg {
			nlink = 1
		} else {
			nlink = e.Nlink
			if nlink == 0 {
				nlink = 1
			}
		}
		writeEntry(ino, nlink, e, data)
	}
	writeEntry(0, 1, CPIOEntry{Name: "TRAILER!!!", Mode: 0}, nil)
	// Pad final CPIO to 512-byte boundary (standard Linux initramfs convention).
	for buf.Len()%512 != 0 {
		_ = buf.WriteByte(0)
	}
	return buf.Bytes()
}

type limitedBufferWriter struct {
	buf bytes.Buffer
	max int
}

func (w *limitedBufferWriter) Write(p []byte) (int, error) {
	if w.buf.Len()+len(p) > w.max {
		return 0, apperr.New(apperr.CodeCorruptedInput, "LZ4 Frame Ramdisk 解压结果超出安全上限（128 MiB）。", "")
	}
	return w.buf.Write(p)
}

// DecodeRamdiskEntries decompresses (gzip / lz4_frame / raw) and parses CPIO entries.
func DecodeRamdiskEntries(ramdisk []byte) ([]CPIOEntry, error) {
	if len(ramdisk) == 0 {
		return nil, nil
	}
	format := DetectCompression(ramdisk)
	var cpioBytes []byte
	switch format {
	case "cpio_raw":
		cpioBytes = ramdisk
	case "gzip":
		gr, err := gzip.NewReader(bytes.NewReader(ramdisk))
		if err != nil {
			return nil, apperr.Wrap(apperr.CodeCorruptedInput, "解压 gzip Ramdisk 失败。", "", err)
		}
		defer gr.Close()
		var errRead error
		cpioBytes, errRead = io.ReadAll(io.LimitReader(gr, int64(maxRamdiskDecodeBytes)+1))
		if errRead != nil {
			return nil, apperr.Wrap(apperr.CodeCorruptedInput, "读取 gzip Ramdisk 内容失败。", "", errRead)
		}
		if len(cpioBytes) > maxRamdiskDecodeBytes {
			return nil, apperr.New(apperr.CodeCorruptedInput, "gzip Ramdisk 解压结果超出安全上限（128 MiB）。", "")
		}
	case "lz4_frame":
		out := limitedBufferWriter{max: maxRamdiskDecodeBytes}
		if _, _, err := samsung.DecompressLZ4Frame(&out, bytes.NewReader(ramdisk)); err != nil {
			return nil, apperr.Wrap(apperr.CodeCorruptedInput, "解压 LZ4 Frame Ramdisk 失败。", "", err)
		}
		cpioBytes = out.buf.Bytes()
	case "lz4_legacy":
		var err error
		cpioBytes, err = decompressLZ4Legacy(ramdisk)
		if err != nil {
			return nil, err
		}
	default:
		return nil, apperr.New(apperr.CodeUnsupportedFormat, fmt.Sprintf("暂不支持直接拆解 %s 压缩格式的 Ramdisk（当前支持 raw CPIO / gzip / lz4_frame / lz4_legacy）。", format), format)
	}
	return ParseNewcCPIO(cpioBytes)
}

// EncodeRamdiskEntries serializes CPIO entries and recompresses them matching targetFormat.
func EncodeRamdiskEntries(entries []CPIOEntry, targetFormat string) ([]byte, error) {
	rawCPIO := BuildNewcCPIO(entries)
	switch targetFormat {
	case "cpio_raw", "none", "":
		return rawCPIO, nil
	case "gzip":
		var out bytes.Buffer
		gw, err := gzip.NewWriterLevel(&out, gzip.BestCompression)
		if err != nil {
			return nil, err
		}
		if _, err := gw.Write(rawCPIO); err != nil {
			_ = gw.Close()
			return nil, err
		}
		if err := gw.Close(); err != nil {
			return nil, err
		}
		return out.Bytes(), nil
	case "lz4_frame":
		var out bytes.Buffer
		if _, err := samsung.CompressLZ4FrameB6(&out, bytes.NewReader(rawCPIO), uint64(len(rawCPIO))); err != nil {
			return nil, err
		}
		return out.Bytes(), nil
	case "lz4_legacy":
		return compressLZ4Legacy(rawCPIO), nil
	default:
		return nil, apperr.New(apperr.CodeUnsupportedFormat, fmt.Sprintf("不支持以 %s 格式回压 Ramdisk。", targetFormat), targetFormat)
	}
}

const (
	lz4LegacyMagic     uint32 = 0x184C2102
	lz4LegacyBlockSize        = 8 << 20 // 8 MiB standard legacy block limit
	maxLZ4LegacyOutput        = 128 << 20
)

func decompressLZ4Legacy(src []byte) ([]byte, error) {
	if len(src) < 4 || binary.LittleEndian.Uint32(src[:4]) != lz4LegacyMagic {
		return nil, apperr.New(apperr.CodeCorruptedInput, "无效的 LZ4 Legacy 头部魔数。", "")
	}
	var out []byte
	pos := 4
	for pos+4 <= len(src) {
		val := binary.LittleEndian.Uint32(src[pos : pos+4])
		pos += 4
		if val == 0 {
			break
		}
		if val == lz4LegacyMagic {
			// Concatenated LZ4 legacy frame
			continue
		}
		blkSize := int(val)
		if blkSize < 0 || pos+blkSize > len(src) {
			return nil, apperr.New(apperr.CodeCorruptedInput, "LZ4 Legacy 压缩块长度越界。", fmt.Sprintf("pos=%d blkSize=%d len=%d", pos, blkSize, len(src)))
		}
		decoded, err := decodeLZ4RawBlock(src[pos : pos+blkSize])
		if err != nil {
			return nil, err
		}
		if len(out)+len(decoded) > maxLZ4LegacyOutput {
			return nil, apperr.New(apperr.CodeCorruptedInput, "LZ4 Legacy 解压结果超出安全上限（128 MiB）。", "")
		}
		out = append(out, decoded...)
		pos += blkSize
	}
	return out, nil
}

func decodeLZ4RawBlock(block []byte) ([]byte, error) {
	out := make([]byte, 0, len(block)*2)
	pos := 0
	for pos < len(block) {
		token := int(block[pos])
		pos++
		litLen := token >> 4
		if litLen == 15 {
			for {
				if pos >= len(block) {
					return nil, apperr.New(apperr.CodeCorruptedInput, "LZ4 Legacy 块字面量长度截断。", "")
				}
				b := int(block[pos])
				pos++
				litLen += b
				if b != 255 {
					break
				}
			}
		}
		if pos+litLen > len(block) {
			return nil, apperr.New(apperr.CodeCorruptedInput, "LZ4 Legacy 块字面量数据越界。", "")
		}
		out = append(out, block[pos:pos+litLen]...)
		pos += litLen
		if pos >= len(block) {
			break
		}
		if pos+2 > len(block) {
			return nil, apperr.New(apperr.CodeCorruptedInput, "LZ4 Legacy 块匹配偏移截断。", "")
		}
		offset := int(binary.LittleEndian.Uint16(block[pos : pos+2]))
		pos += 2
		if offset == 0 || offset > len(out) {
			return nil, apperr.New(apperr.CodeCorruptedInput, "LZ4 Legacy 块匹配偏移非法。", fmt.Sprintf("offset=%d outLen=%d", offset, len(out)))
		}
		matchLen := (token & 0x0F) + 4
		if (token & 0x0F) == 15 {
			for {
				if pos >= len(block) {
					return nil, apperr.New(apperr.CodeCorruptedInput, "LZ4 Legacy 块匹配长度截断。", "")
				}
				b := int(block[pos])
				pos++
				matchLen += b
				if b != 255 {
					break
				}
			}
		}
		if len(out)+matchLen > lz4LegacyBlockSize+64<<10 {
			return nil, apperr.New(apperr.CodeCorruptedInput, "LZ4 Legacy 单块解压大小超出上限。", "")
		}
		start := len(out) - offset
		for i := 0; i < matchLen; i++ {
			out = append(out, out[start+i])
		}
	}
	return out, nil
}

func compressLZ4Legacy(raw []byte) []byte {
	var out bytes.Buffer
	var hdr [4]byte
	binary.LittleEndian.PutUint32(hdr[:], lz4LegacyMagic)
	out.Write(hdr[:])
	for off := 0; off < len(raw); off += lz4LegacyBlockSize {
		end := off + lz4LegacyBlockSize
		if end > len(raw) {
			end = len(raw)
		}
		blk := encodeLZ4RawBlock(raw[off:end])
		binary.LittleEndian.PutUint32(hdr[:], uint32(len(blk)))
		out.Write(hdr[:])
		out.Write(blk)
	}
	return out.Bytes()
}

func encodeLZ4RawBlock(src []byte) []byte {
	const (
		hashBits  = 14
		hashSize  = 1 << hashBits
		minMatch  = 4
		lastLits  = 5
		mfLimit   = 12
		maxOffset = 65535
	)
	out := make([]byte, 0, len(src)+len(src)/255+16)
	writeLenExt := func(n int) {
		for n >= 255 {
			out = append(out, 255)
			n -= 255
		}
		out = append(out, byte(n))
	}
	if len(src) < mfLimit {
		litLen := len(src)
		if litLen >= 15 {
			out = append(out, 0xF0)
			writeLenExt(litLen - 15)
		} else {
			out = append(out, byte(litLen<<4))
		}
		out = append(out, src...)
		return out
	}

	var table [hashSize]int
	for i := range table {
		table[i] = -1
	}
	hash4 := func(p int) uint32 {
		v := binary.LittleEndian.Uint32(src[p : p+4])
		return (v * 2654435761) >> (32 - hashBits)
	}

	anchor := 0
	ip := 0
	limit := len(src) - mfLimit
	matchLimit := len(src) - lastLits

	for ip <= limit {
		h := hash4(ip)
		ref := table[h]
		table[h] = ip
		if ref >= 0 && ip-ref <= maxOffset && ip-ref > 0 &&
			src[ref] == src[ip] && src[ref+1] == src[ip+1] && src[ref+2] == src[ip+2] && src[ref+3] == src[ip+3] {
			// Emit literals + match
			litLen := ip - anchor
			matchLen := minMatch
			for ip+matchLen < matchLimit && src[ref+matchLen] == src[ip+matchLen] {
				matchLen++
			}
			tokLit := litLen
			if tokLit > 15 {
				tokLit = 15
			}
			mCode := matchLen - minMatch
			tokMatch := mCode
			if tokMatch > 15 {
				tokMatch = 15
			}
			out = append(out, byte((tokLit<<4)|tokMatch))
			if litLen >= 15 {
				writeLenExt(litLen - 15)
			}
			out = append(out, src[anchor:ip]...)
			off := uint16(ip - ref)
			out = append(out, byte(off), byte(off>>8))
			if mCode >= 15 {
				writeLenExt(mCode - 15)
			}
			ip += matchLen
			anchor = ip
		} else {
			ip++
		}
	}

	// Trailing literals
	litLen := len(src) - anchor
	if litLen >= 15 {
		out = append(out, 0xF0)
		writeLenExt(litLen - 15)
	} else {
		out = append(out, byte(litLen<<4))
	}
	out = append(out, src[anchor:]...)
	return out
}

func upsertCPIOEntry(entries []CPIOEntry, entry CPIOEntry) []CPIOEntry {
	for i := range entries {
		if entries[i].Name == entry.Name {
			entries[i] = entry
			return entries
		}
	}
	return append(entries, entry)
}

func findCPIOEntry(entries []CPIOEntry, name string) (CPIOEntry, bool) {
	for _, e := range entries {
		if e.Name == name {
			return e, true
		}
	}
	return CPIOEntry{}, false
}

func ensureCPIODir(entries []CPIOEntry, dir string, mode uint32) []CPIOEntry {
	dir = strings.Trim(strings.ReplaceAll(dir, "\\", "/"), "/")
	if dir == "" {
		return entries
	}
	parts := strings.Split(dir, "/")
	cur := ""
	for _, p := range parts {
		if cur == "" {
			cur = p
		} else {
			cur += "/" + p
		}
		if _, exists := findCPIOEntry(entries, cur); !exists {
			entries = append(entries, CPIOEntry{
				Name: cur,
				Mode: cpioModeDir | (mode & 0o7777),
			})
		}
	}
	return entries
}
