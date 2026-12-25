package fastboot

import (
	"archive/tar"
	"bufio"
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"os"
	"slices"
	"strings"

	"omniforge/internal/core/apperr"
	"omniforge/internal/core/avb"
	"omniforge/internal/core/sparse"
	"omniforge/internal/core/sysinfo"
)

const (
	tailWindowBytes         = 512 << 10 // 512 KiB logical tail ring buffer
	maxStandaloneVBMetaRead = 2 << 20   // 2 MiB cap for in-memory standalone AVB0 read
	avbFooterSize           = 64
	avbHeaderSize           = 256
	avbMaxImageSize         = 64 << 10
	avbAlignBytes           = 4096
	maxMidAVBCaptures       = 4
	sparseMidScanMaxBytes   = 512 << 20 // 512 MiB: skip mid-file AVB0 scan on huge sparse images like super.img
	sparseMaxIndexedChunks  = 1 << 20
)

type capturedAVBSlice struct {
	offset int64
	data   []byte
}

type midAVBScanner struct {
	slices          []capturedAVBSlice
	active          bool
	activeOff       int64
	activeTarget    int
	activeValidated bool
	activeBuf       []byte
}

func (s *midAVBScanner) full() bool {
	return !s.active && len(s.slices) >= maxMidAVBCaptures
}

func (s *midAVBScanner) resetActive() {
	s.active = false
	s.activeOff = 0
	s.activeTarget = 0
	s.activeValidated = false
	s.activeBuf = nil
}

func (s *midAVBScanner) validateAndMaybeCommit() {
	if !s.active {
		return
	}
	if len(s.activeBuf) >= 4 && string(s.activeBuf[:4]) != "AVB0" {
		s.resetActive()
		return
	}
	if !s.activeValidated && len(s.activeBuf) >= 28 {
		version := binary.BigEndian.Uint32(s.activeBuf[4:8])
		authSize := binary.BigEndian.Uint64(s.activeBuf[12:20])
		auxSize := binary.BigEndian.Uint64(s.activeBuf[20:28])
		if version != 1 || authSize%64 != 0 || auxSize%64 != 0 ||
			authSize > avbMaxImageSize-avbHeaderSize ||
			auxSize > avbMaxImageSize-avbHeaderSize-authSize {
			s.resetActive()
			return
		}
		s.activeValidated = true
		s.activeTarget = avbHeaderSize + int(authSize) + int(auxSize)
	}
	if s.activeValidated && len(s.activeBuf) >= s.activeTarget {
		captured := make([]byte, s.activeTarget)
		copy(captured, s.activeBuf[:s.activeTarget])
		s.slices = append(s.slices, capturedAVBSlice{
			offset: s.activeOff,
			data:   captured,
		})
		s.resetActive()
	}
}

func (s *midAVBScanner) feed(offset int64, chunk []byte) {
	if len(chunk) == 0 || s.full() {
		return
	}
	cursor := int64(0)
	chunkLen := int64(len(chunk))

	for cursor < chunkLen {
		curOff := offset + cursor
		if s.active {
			expected := s.activeOff + int64(len(s.activeBuf))
			if curOff != expected {
				s.resetActive()
				continue
			}
			limit := s.activeTarget
			if !s.activeValidated && limit > 28 {
				limit = 28
			}
			need := int64(limit - len(s.activeBuf))
			if need <= 0 {
				s.validateAndMaybeCommit()
				continue
			}
			take := min(chunkLen-cursor, need)
			s.activeBuf = append(s.activeBuf, chunk[cursor:cursor+take]...)
			cursor += take
			s.validateAndMaybeCommit()
			continue
		}

		if len(s.slices) >= maxMidAVBCaptures {
			return
		}

		var nextAligned int64
		if curOff == 0 {
			nextAligned = avbAlignBytes
		} else {
			rem := curOff % avbAlignBytes
			if rem == 0 {
				nextAligned = curOff
			} else {
				nextAligned = curOff + (avbAlignBytes - rem)
			}
		}
		if nextAligned >= offset+chunkLen {
			return
		}
		cursor = nextAligned - offset
		avail := chunkLen - cursor
		if avail >= 4 {
			if chunk[cursor] == 'A' && chunk[cursor+1] == 'V' && chunk[cursor+2] == 'B' && chunk[cursor+3] == '0' {
				s.active = true
				s.activeOff = nextAligned
				s.activeTarget = avbHeaderSize
				s.activeValidated = false
				s.activeBuf = make([]byte, 0, avbHeaderSize)
				continue
			}
			cursor += avbAlignBytes
			continue
		}
		const magic = "AVB0"
		if string(chunk[cursor:]) == magic[:avail] {
			s.active = true
			s.activeOff = nextAligned
			s.activeTarget = avbHeaderSize
			s.activeValidated = false
			s.activeBuf = append(make([]byte, 0, avbHeaderSize), chunk[cursor:]...)
		}
		return
	}
}

func (s *midAVBScanner) feedZeros(offset, n int64) {
	if !s.active || n <= 0 {
		return
	}
	expected := s.activeOff + int64(len(s.activeBuf))
	if offset != expected {
		s.resetActive()
		return
	}
	if !s.activeValidated {
		limit := min(int64(28-len(s.activeBuf)), n)
		if limit > 0 {
			s.activeBuf = append(s.activeBuf, make([]byte, limit)...)
			n -= limit
			s.validateAndMaybeCommit()
			if !s.active {
				return
			}
		}
	}
	if s.active && n > 0 {
		need := int64(s.activeTarget - len(s.activeBuf))
		take := min(n, need)
		if take > 0 {
			s.activeBuf = append(s.activeBuf, make([]byte, take)...)
			s.validateAndMaybeCommit()
		}
	}
}

func (s *midAVBScanner) feedFill(offset int64, pat [4]byte, n int64) {
	if !s.active || n <= 0 {
		return
	}
	expected := s.activeOff + int64(len(s.activeBuf))
	if offset != expected {
		s.resetActive()
		return
	}
	phase := 0
	if !s.activeValidated {
		limit := min(int64(28-len(s.activeBuf)), n)
		if limit > 0 {
			tmp := make([]byte, limit)
			fillTailPattern(tmp, pat, phase)
			s.activeBuf = append(s.activeBuf, tmp...)
			phase = int(limit % 4)
			n -= limit
			s.validateAndMaybeCommit()
			if !s.active {
				return
			}
		}
	}
	if s.active && n > 0 {
		need := int64(s.activeTarget - len(s.activeBuf))
		take := min(n, need)
		if take > 0 {
			tmp := make([]byte, take)
			fillTailPattern(tmp, pat, phase)
			s.activeBuf = append(s.activeBuf, tmp...)
			s.validateAndMaybeCommit()
		}
	}
}

type preScannedFooter struct {
	resolved bool
	entry    VBMetaEntry
}

// readChainedMetadata reads only unambiguous image members named by a top-level
// chain descriptor. Members already resolved during Pass 1 via preScanned skip
// the second archive scan completely.
func readChainedMetadata(ctx context.Context, source, digest, scratch string, images []Image, entries []VBMetaEntry, replacements map[string]preparedReplacement, preScanned map[string]preScannedFooter, progress func(int)) ([]VBMetaEntry, error) {
	members := make(map[string]VBMetaEntry, len(images))
	known := make(map[string]VBMetaEntry, len(entries))
	for _, image := range images {
		members[image.Member] = VBMetaEntry{Member: image.Member}
	}
	for _, entry := range entries {
		known[entry.Member] = entry
	}
	candidates := make(map[string]bool)
	for _, entry := range entries {
		if !isRootVBMeta(entry.Member) || entry.Metadata == nil {
			continue
		}
		for _, desc := range entry.Metadata.Descriptors {
			if desc.Kind != "chain" {
				continue
			}
			target, reason := selectChainNode(entry.Member, desc, members)
			_, replaced := replacements[target.Member]
			old, resolved := known[target.Member]
			if reason == "" && !isRootVBMeta(target.Member) && !replaced &&
				(!resolved || old.Kind == "vbmeta" && old.Metadata == nil) {
				if ps, ok := preScanned[target.Member]; ok && ps.resolved {
					known[target.Member] = cloneVBMetaEntry(ps.entry)
					continue
				}
				candidates[target.Member] = true
			}
		}
	}
	if len(candidates) > 0 {
		sum, err := scan(ctx, source, func(percent int) {
			if progress != nil {
				progress(75 + percent/4)
			}
		}, func(hdr *tar.Header, input io.Reader) error {
			member, _ := regularMember(hdr)
			if !candidates[member] {
				return nil
			}
			entry, err := inspectChainedMember(ctx, scratch, member, hdr.Size, input)
			if err != nil {
				return err
			}
			known[member] = entry
			return nil
		})
		if err != nil {
			return nil, err
		}
		if sum != digest {
			return nil, changedArchive(source)
		}
	}
	result := make([]VBMetaEntry, 0, len(known))
	for _, entry := range known {
		result = append(result, entry)
	}
	slices.SortFunc(result, func(a, b VBMetaEntry) int { return strings.Compare(a.Member, b.Member) })
	return result, nil
}

func checkScratchSpace(scratch string, need int64) error {
	if need <= 0 {
		return nil
	}
	dir := scratch
	if dir == "" {
		dir = os.TempDir()
	}
	space, err := sysinfo.QueryDiskSpace(dir)
	if err != nil {
		return nil
	}
	if space.FreeBytes < uint64(need) {
		return apperr.New(apperr.CodeInsufficientSpace, "暂存目录可用磁盘空间不足以缓存该镜像进行 AVB 校验。", fmt.Sprintf("dir=%s need=%d free=%d", dir, need, space.FreeBytes))
	}
	return nil
}

func inspectChainedMember(ctx context.Context, scratch, member string, size int64, input io.Reader) (VBMetaEntry, error) {
	entry := VBMetaEntry{Member: member}
	if err := checkScratchSpace(scratch, size); err != nil {
		return entry, err
	}
	file, err := os.CreateTemp(scratch, ".avb-chain-*.tmp")
	if err != nil {
		return entry, apperr.Wrap(apperr.CodeStateSaveFailed, "无法创建 AVB 链式镜像临时文件。", scratch, err)
	}
	defer os.Remove(file.Name())
	defer file.Close()
	n, err := io.Copy(file, input)
	if err != nil || n != size {
		if ctx.Err() != nil {
			return entry, ctx.Err()
		}
		return entry, apperr.Wrap(apperr.CodeStateSaveFailed, "暂存 AVB 链式镜像失败。", member, err)
	}
	var logical io.ReaderAt = file
	sparseReader, err := sparse.OpenReaderAt(ctx, file, size)
	if err != nil {
		if ctx.Err() != nil {
			return entry, ctx.Err()
		}
		entry.Issue = "无法读取链式镜像的 Sparse 块结构"
		return entry, nil
	}
	if sparseReader != nil {
		logical, size = sparseReader, sparseReader.Size()
	}
	return metadataEntry(member, logical, size), nil
}

func metadataEntry(member string, logical io.ReaderAt, size int64) VBMetaEntry {
	data, err := avb.ReadImageMetadata(logical, size)
	entry := VBMetaEntry{Member: member, Kind: data.Kind, Footer: data.Footer, Metadata: data.Metadata}
	switch {
	case err != nil:
		entry.Issue = err.Error()
	case data.Kind == "none":
		entry.Issue = "链式目标未发现 AVB Footer 或独立 vbmeta"
	}
	return entry
}

type tailRingBuffer struct {
	buf   []byte
	pos   int
	total int64
}

func newTailRingBuffer(capacity int) tailRingBuffer {
	return tailRingBuffer{buf: make([]byte, capacity)}
}

func (r *tailRingBuffer) reset() {
	r.pos = 0
	r.total = 0
}

func (r *tailRingBuffer) advanceSkipped(n int64) {
	if n > 0 {
		r.total += n
	}
}

func (r *tailRingBuffer) write(p []byte) {
	if len(p) == 0 {
		return
	}
	capLen := len(r.buf)
	r.total += int64(len(p))
	if len(p) >= capLen {
		copy(r.buf, p[len(p)-capLen:])
		r.pos = 0
		return
	}
	first := min(len(p), capLen-r.pos)
	copy(r.buf[r.pos:], p[:first])
	if first < len(p) {
		copy(r.buf, p[first:])
	}
	r.pos = (r.pos + len(p)) % capLen
}

func (r *tailRingBuffer) writeZeros(n int64) {
	if n <= 0 {
		return
	}
	capLen := int64(len(r.buf))
	if n >= capLen {
		clear(r.buf)
		r.pos = 0
		r.total += n
		return
	}
	rem := int(n)
	r.total += n
	first := min(rem, len(r.buf)-r.pos)
	clear(r.buf[r.pos : r.pos+first])
	if first < rem {
		clear(r.buf[:rem-first])
	}
	r.pos = (r.pos + rem) % len(r.buf)
}

func (r *tailRingBuffer) writeFill(pat [4]byte, n int64) {
	if n <= 0 {
		return
	}
	capLen := int64(len(r.buf))
	keep := n
	if keep > capLen {
		keep = capLen
	}
	phase := int((n - keep) % 4)
	r.total += n
	if keep == capLen {
		fillTailPattern(r.buf, pat, phase)
		r.pos = 0
		return
	}
	rem := int(keep)
	first := min(rem, len(r.buf)-r.pos)
	fillTailPattern(r.buf[r.pos:r.pos+first], pat, phase)
	if first < rem {
		fillTailPattern(r.buf[:rem-first], pat, (phase+first)%4)
	}
	r.pos = (r.pos + rem) % len(r.buf)
}

func fillTailPattern(dst []byte, pat [4]byte, phase int) {
	if len(dst) == 0 {
		return
	}
	seed := min(len(dst), 4)
	for i := 0; i < seed; i++ {
		dst[i] = pat[(phase+i)%4]
	}
	for filled := seed; filled < len(dst); {
		filled += copy(dst[filled:], dst[:filled])
	}
}

func (r *tailRingBuffer) lastBytes(dst []byte) bool {
	if r.total < int64(len(dst)) || len(dst) > len(r.buf) {
		return false
	}
	capLen := len(r.buf)
	start := (r.pos - len(dst) + capLen) % capLen
	first := min(len(dst), capLen-start)
	copy(dst, r.buf[start:start+first])
	if first < len(dst) {
		copy(dst[first:], r.buf[:len(dst)-first])
	}
	return true
}

func (r *tailRingBuffer) copyRange(dst []byte, rel int64) {
	capLen := len(r.buf)
	var start int
	if r.total < int64(capLen) {
		start = int(rel)
	} else {
		start = (r.pos + int(rel)) % capLen
	}
	first := min(len(dst), capLen-start)
	copy(dst[:first], r.buf[start:start+first])
	if first < len(dst) {
		copy(dst[first:], r.buf[:len(dst)-first])
	}
}

type tailReaderAt struct {
	head        []byte
	midSlices   []capturedAVBSlice
	tail        *tailRingBuffer
	logicalSize int64
}

func (r *tailReaderAt) findMidSlice(off int64) (capturedAVBSlice, bool) {
	for _, s := range r.midSlices {
		if off >= s.offset && off < s.offset+int64(len(s.data)) {
			return s, true
		}
	}
	return capturedAVBSlice{}, false
}

func (r *tailReaderAt) ReadAt(p []byte, off int64) (int, error) {
	if off < 0 {
		return 0, errors.New("negative offset")
	}
	if off >= r.logicalSize {
		return 0, io.EOF
	}
	avail := r.logicalSize - off
	need := int64(len(p))
	hitEOF := false
	if need > avail {
		need = avail
		hitEOF = true
	}
	windowLen := min(r.tail.total, int64(len(r.tail.buf)))
	tailStart := r.logicalSize - windowLen

	done := int64(0)
	for done < need {
		cur := off + done
		if cur >= tailStart {
			rel := cur - tailStart
			chunk := need - done
			r.tail.copyRange(p[done:done+chunk], rel)
			done += chunk
		} else if cur < int64(len(r.head)) {
			chunk := min(need-done, int64(len(r.head))-cur)
			copy(p[done:done+chunk], r.head[cur:cur+chunk])
			done += chunk
		} else if s, ok := r.findMidSlice(cur); ok {
			rel := cur - s.offset
			chunk := min(need-done, int64(len(s.data))-rel)
			copy(p[done:done+chunk], s.data[rel:rel+chunk])
			done += chunk
		} else {
			return int(done), errors.New("offset outside captured head/tail window")
		}
	}
	if hitEOF {
		return int(done), io.EOF
	}
	return int(done), nil
}

// preScanMemberFooter resolves AVB footer / standalone vbmeta metadata in memory
// during Pass 1 using a reusable 512 KiB logical tail ring buffer, avoiding Pass 2
// archive decompression and temporary disk files.
func preScanMemberFooter(
	ctx context.Context,
	member string,
	tarSize int64,
	img Image,
	headPrefix []byte,
	probe *bufio.Reader,
	tailRing *tailRingBuffer,
	scratchBuf []byte,
	out map[string]preScannedFooter,
) error {
	if img.Sparse {
		if img.FormatIssue {
			out[member] = preScannedFooter{
				resolved: true,
				entry:    VBMetaEntry{Member: member, Issue: "无法读取链式镜像的 Sparse 块结构"},
			}
			return nil
		}
		return preScanSparseFooter(ctx, member, tarSize, probe, tailRing, scratchBuf, out)
	}
	return preScanRawFooter(ctx, member, tarSize, headPrefix, probe, tailRing, scratchBuf, out)
}

func preScanRawFooter(
	ctx context.Context,
	member string,
	tarSize int64,
	headPrefix []byte,
	probe *bufio.Reader,
	tailRing *tailRingBuffer,
	scratchBuf []byte,
	out map[string]preScannedFooter,
) error {
	if len(headPrefix) >= 4 && string(headPrefix[:4]) == "AVB0" {
		if tarSize <= maxStandaloneVBMetaRead {
			buf := make([]byte, tarSize)
			if _, err := io.ReadFull(probe, buf); err != nil {
				return err
			}
			out[member] = preScannedFooter{
				resolved: true,
				entry:    metadataEntry(member, bytes.NewReader(buf), tarSize),
			}
		}
		return nil
	}

	var midScanner midAVBScanner
	tailRing.reset()
	tailStartTarget := max(int64(0), tarSize-int64(len(tailRing.buf)))
	var offset int64
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		n, rErr := probe.Read(scratchBuf)
		if n > 0 {
			chunk := scratchBuf[:n]
			midScanner.feed(offset, chunk)
			nextOff := offset + int64(n)
			if nextOff <= tailStartTarget {
				tailRing.advanceSkipped(int64(n))
			} else if offset < tailStartTarget {
				skip := tailStartTarget - offset
				tailRing.advanceSkipped(skip)
				tailRing.write(chunk[skip:])
			} else {
				tailRing.write(chunk)
			}
			offset = nextOff
		}
		if rErr == io.EOF {
			break
		}
		if rErr != nil {
			return rErr
		}
	}
	if offset != tarSize {
		return nil
	}
	resolveTailFooter(member, headPrefix, midScanner.slices, tailRing, tarSize, out)
	return nil
}

func preScanSparseFooter(
	ctx context.Context,
	member string,
	tarSize int64,
	probe *bufio.Reader,
	tailRing *tailRingBuffer,
	scratchBuf []byte,
	out map[string]preScannedFooter,
) error {
	markSparseErr := func() {
		out[member] = preScannedFooter{
			resolved: true,
			entry:    VBMetaEntry{Member: member, Issue: "无法读取链式镜像的 Sparse 块结构"},
		}
	}

	hdr, isSparse, err := sparse.InspectReader(probe)
	if err != nil || !isSparse {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		markSparseErr()
		return nil
	}
	remaining := tarSize - int64(hdr.FileHeaderSize)
	if remaining < 0 || int64(hdr.TotalChunks) > remaining/int64(hdr.ChunkHeaderSize) || hdr.TotalChunks > sparseMaxIndexedChunks {
		markSparseErr()
		return nil
	}

	var midScanner midAVBScanner
	tailRing.reset()
	logicalSize := hdr.UncompressedBytes
	scanMid := logicalSize <= sparseMidScanMaxBytes
	tailStartTarget := max(int64(0), logicalSize-int64(len(tailRing.buf)))
	extraChunkHdr := int64(hdr.ChunkHeaderSize) - 12

	var logicalOff int64
	encodedOff := int64(hdr.FileHeaderSize)
	logicalHead := make([]byte, 0, 64)
	headCap := min(logicalSize, int64(4))
	var chBuf [12]byte
	sparseErr := false

	for i := uint32(0); i < hdr.TotalChunks; i++ {
		if err := ctx.Err(); err != nil {
			return err
		}
		if _, err := io.ReadFull(probe, chBuf[:]); err != nil {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			sparseErr = true
			break
		}
		if extraChunkHdr > 0 {
			if _, err := io.CopyN(io.Discard, probe, extraChunkHdr); err != nil {
				if ctx.Err() != nil {
					return ctx.Err()
				}
				sparseErr = true
				break
			}
		}
		kind := binary.LittleEndian.Uint16(chBuf[0:2])
		chunkSz := binary.LittleEndian.Uint32(chBuf[4:8])
		encoded := int64(binary.LittleEndian.Uint32(chBuf[8:12]))
		length := uint64(chunkSz) * uint64(hdr.BlockSize)
		payloadSize := encoded - int64(hdr.ChunkHeaderSize)
		if payloadSize < 0 || encoded > tarSize-encodedOff || length > uint64(logicalSize-logicalOff) {
			sparseErr = true
			break
		}

		switch kind {
		case sparse.ChunkTypeRaw:
			if uint64(payloadSize) != length {
				sparseErr = true
				break
			}
			rem := int64(length)
			for rem > 0 {
				if err := ctx.Err(); err != nil {
					return err
				}
				if logicalOff >= headCap && logicalOff < tailStartTarget && (!scanMid || midScanner.full()) {
					skip := min(rem, tailStartTarget-logicalOff)
					if err := discardBytes(ctx, probe, scratchBuf, skip); err != nil {
						if ctx.Err() != nil {
							return ctx.Err()
						}
						sparseErr = true
						break
					}
					tailRing.advanceSkipped(skip)
					logicalOff += skip
					rem -= skip
					continue
				}
				step := min(rem, int64(len(scratchBuf)))
				if _, err := io.ReadFull(probe, scratchBuf[:step]); err != nil {
					if ctx.Err() != nil {
						return ctx.Err()
					}
					sparseErr = true
					break
				}
				chunk := scratchBuf[:step]
				captureHeadBytes(&logicalHead, &headCap, logicalSize, logicalOff, chunk)
				if scanMid {
					midScanner.feed(logicalOff, chunk)
				}
				nextOff := logicalOff + step
				if nextOff <= tailStartTarget {
					tailRing.advanceSkipped(step)
				} else if logicalOff < tailStartTarget {
					skip := tailStartTarget - logicalOff
					tailRing.advanceSkipped(skip)
					tailRing.write(chunk[skip:])
				} else {
					tailRing.write(chunk)
				}
				logicalOff = nextOff
				rem -= step
			}

		case sparse.ChunkTypeFill:
			if payloadSize != 4 {
				sparseErr = true
				break
			}
			var pattern [4]byte
			if _, err := io.ReadFull(probe, pattern[:]); err != nil {
				if ctx.Err() != nil {
					return ctx.Err()
				}
				sparseErr = true
				break
			}
			chunkLen := int64(length)
			if logicalOff < headCap {
				var produced int64
				for produced < chunkLen && logicalOff+produced < headCap {
					take := min(chunkLen-produced, min(int64(len(scratchBuf)), headCap-(logicalOff+produced)))
					fillTailPattern(scratchBuf[:take], pattern, int(produced%4))
					captureHeadBytes(&logicalHead, &headCap, logicalSize, logicalOff+produced, scratchBuf[:take])
					produced += take
				}
			}
			if scanMid {
				midScanner.feedFill(logicalOff, pattern, chunkLen)
			}
			tailRing.writeFill(pattern, chunkLen)
			logicalOff += chunkLen

		case sparse.ChunkTypeDontCare:
			if payloadSize != 0 {
				sparseErr = true
				break
			}
			chunkLen := int64(length)
			if logicalOff < headCap {
				take := min(chunkLen, headCap-logicalOff)
				clear(scratchBuf[:take])
				captureHeadBytes(&logicalHead, &headCap, logicalSize, logicalOff, scratchBuf[:take])
			}
			if scanMid {
				midScanner.feedZeros(logicalOff, chunkLen)
			}
			tailRing.writeZeros(chunkLen)
			logicalOff += chunkLen

		case sparse.ChunkTypeCRC32:
			if payloadSize != 4 || length != 0 {
				sparseErr = true
				break
			}
			var crcBuf [4]byte
			if _, err := io.ReadFull(probe, crcBuf[:]); err != nil {
				if ctx.Err() != nil {
					return ctx.Err()
				}
				sparseErr = true
				break
			}

		default:
			sparseErr = true
		}

		if sparseErr {
			break
		}
		encodedOff += encoded
	}

	if sparseErr || logicalOff != logicalSize {
		markSparseErr()
		return nil
	}

	if len(logicalHead) >= 4 && string(logicalHead[:4]) == "AVB0" {
		readerAt := &tailReaderAt{head: logicalHead, tail: tailRing, logicalSize: logicalSize}
		out[member] = preScannedFooter{
			resolved: true,
			entry:    metadataEntry(member, readerAt, logicalSize),
		}
		return nil
	}

	resolveTailFooter(member, logicalHead, midScanner.slices, tailRing, logicalSize, out)
	return nil
}

func discardBytes(ctx context.Context, r io.Reader, buf []byte, n int64) error {
	for n > 0 {
		if err := ctx.Err(); err != nil {
			return err
		}
		step := min(n, int64(len(buf)))
		got, err := r.Read(buf[:step])
		n -= int64(got)
		if err != nil {
			if err == io.EOF && n == 0 {
				return nil
			}
			return err
		}
	}
	return nil
}

func captureHeadBytes(head *[]byte, headCap *int64, logicalSize, offset int64, data []byte) {
	if offset >= *headCap || len(data) == 0 {
		return
	}
	if *headCap == 4 && offset < 4 {
		take := min(int64(len(data)), 4-offset)
		*head = append(*head, data[:take]...)
		if len(*head) == 4 && string(*head) == "AVB0" {
			*headCap = min(logicalSize, avbMaxImageSize)
		}
		data = data[take:]
		offset += take
	}
	if offset < *headCap && len(data) > 0 {
		take := min(int64(len(data)), *headCap-offset)
		*head = append(*head, data[:take]...)
	}
}

func resolveTailFooter(member string, head []byte, midSlices []capturedAVBSlice, tailRing *tailRingBuffer, logicalSize int64, out map[string]preScannedFooter) {
	if logicalSize < avbFooterSize {
		out[member] = preScannedFooter{
			resolved: true,
			entry:    VBMetaEntry{Member: member, Kind: "none", Issue: "链式目标未发现 AVB Footer 或独立 vbmeta"},
		}
		return
	}
	var tail [avbFooterSize]byte
	if !tailRing.lastBytes(tail[:]) {
		return
	}
	if string(tail[:4]) != "AVBf" {
		out[member] = preScannedFooter{
			resolved: true,
			entry:    VBMetaEntry{Member: member, Kind: "none", Issue: "链式目标未发现 AVB Footer 或独立 vbmeta"},
		}
		return
	}
	footerOffset := uint64(logicalSize - avbFooterSize)
	version := binary.BigEndian.Uint32(tail[4:8])
	origBytes := binary.BigEndian.Uint64(tail[12:20])
	vbmetaOff := binary.BigEndian.Uint64(tail[20:28])
	vbmetaLen := binary.BigEndian.Uint64(tail[28:36])
	invalidFooter := version != 1 || vbmetaLen < avbHeaderSize || vbmetaLen > avbMaxImageSize ||
		origBytes > vbmetaOff || vbmetaOff > footerOffset || vbmetaLen > footerOffset-vbmetaOff

	windowLen := min(tailRing.total, int64(len(tailRing.buf)))
	tailStart := logicalSize - windowLen
	inWindow := !invalidFooter && int64(vbmetaOff) >= tailStart
	inHead := !invalidFooter && vbmetaOff+vbmetaLen <= uint64(len(head))
	inMidSlice := false
	if !invalidFooter && !inWindow && !inHead {
		for _, s := range midSlices {
			if s.offset <= int64(vbmetaOff) && s.offset+int64(len(s.data)) >= int64(vbmetaOff)+int64(vbmetaLen) {
				inMidSlice = true
				break
			}
			// Handle avbtool padding footer.VBMetaBytes (e.g. to 4 KiB) above 256+authSize+auxSize:
			// avb.ReadVBMeta only reads 256+authSize+auxSize bytes starting at VBMetaOffset.
			if s.offset == int64(vbmetaOff) && len(s.data) >= avbHeaderSize {
				authSz := binary.BigEndian.Uint64(s.data[12:20])
				auxSz := binary.BigEndian.Uint64(s.data[20:28])
				if authSz <= avbMaxImageSize-avbHeaderSize && auxSz <= avbMaxImageSize-avbHeaderSize-authSz {
					need := uint64(avbHeaderSize) + authSz + auxSz
					if uint64(len(s.data)) >= need && need <= vbmetaLen {
						inMidSlice = true
						break
					}
				}
			}
		}
	}
	if invalidFooter || inWindow || inHead || inMidSlice {
		readerAt := &tailReaderAt{head: head, midSlices: midSlices, tail: tailRing, logicalSize: logicalSize}
		out[member] = preScannedFooter{
			resolved: true,
			entry:    metadataEntry(member, readerAt, logicalSize),
		}
	}
}
