// Package f2fs implements a pure-Go, rootless, read-only F2FS filesystem parser and extractor.
// It supports both raw F2FS images and Android Sparse-wrapped F2FS images, handling superblock
// inspection, active checkpoint selection, NAT resolution, inline & block dentries, inline data,
// direct/indirect/double-indirect data blocks, and safe path extraction with cycle guards.
//
// Zero GUI/Wails imports. All input images are opened strictly read-only.
package f2fs

import (
	"context"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"unicode/utf16"

	"omniforge/internal/core/apperr"
	"omniforge/internal/core/safepath"
	"omniforge/internal/core/sparse"
)

const (
	// F2FSMagic is the little-endian F2FS superblock magic number.
	F2FSMagic uint32 = 0xF2F52010
	// F2FSBlockSize is the standard 4096-byte F2FS block size.
	F2FSBlockSize = 4096

	sbPrimaryOffset = 1024
	sbBackupOffset  = 5120
	sbStructSize    = 3072

	natEntrySize      = 9
	natEntriesPerBlk  = F2FSBlockSize / natEntrySize // 455
	nullAddr          = uint32(0)
	newAddr           = uint32(0xFFFFFFFF)
	defAddrsPerInode  = 923
	defInlineXattrCnt = 50
	addrsPerBlock     = 1018
	nidsPerBlock      = 1018
	nrDentryInBlock   = 214
	sizeOfDirEntry    = 11
	f2fsSlotLen       = 8

	inodeInlineXattr  uint8 = 0x01
	inodeInlineData   uint8 = 0x02
	inodeInlineDentry uint8 = 0x04
	inodeExtraAttr    uint8 = 0x20

	featureFlexibleInlineXattr uint32 = 0x0400
	cpLargeNatBitmapFlag       uint32 = 0x00000400
	maxCPPayloadBlocks         uint32 = 1024
	maxInodeDataBlocks         uint64 = 1 << 24
	maxDirDataBlocks           uint64 = 16384
	maxSymlinkBytes            uint64 = 65536

	modeTypeMask uint16 = 0o170000
	modeDir      uint16 = 0o040000
	modeReg      uint16 = 0o100000
	modeSymlink  uint16 = 0o120000
)

// F2FSInfo summarizes read-only metadata parsed from an F2FS superblock and active checkpoint.
type F2FSInfo struct {
	SourcePath   string `json:"sourcePath"`
	VolumeLabel  string `json:"volumeLabel"`
	UUID         string `json:"uuid"`
	BlockSize    uint32 `json:"blockSize"`
	BlockCount   uint64 `json:"blockCount"`
	LogicalBytes uint64 `json:"logicalBytes"`
	RootIno      uint32 `json:"rootIno"`
	SegmentCount uint32 `json:"segmentCount"`
	ValidBlocks  uint64 `json:"validBlocks"`
}

// F2FSExtractResult summarizes a completed rootless F2FS extraction.
type F2FSExtractResult struct {
	SourcePath        string   `json:"sourcePath"`
	OutputDir         string   `json:"outputDir"`
	FilesExtracted    int      `json:"filesExtracted"`
	DirsExtracted     int      `json:"dirsExtracted"`
	SymlinksExtracted int      `json:"symlinksExtracted"`
	SymlinksFailed    int      `json:"symlinksFailed,omitempty"`
	SymlinkFailures   []string `json:"symlinkFailures,omitempty"`
	BytesExtracted    int64    `json:"bytesExtracted"`
	Info              F2FSInfo `json:"info"`
}

type symlinkRecord struct {
	Path   string `json:"path"`
	Target string `json:"target"`
}

type superBlock struct {
	majorVer         uint16
	minorVer         uint16
	logBlockSize     uint32
	logBlocksPerSeg  uint32
	blockSize        uint32
	blocksPerSeg     uint32
	blockCount       uint64
	segmentCount     uint32
	segmentCountCkpt uint32
	segmentCountSIT  uint32
	segmentCountNAT  uint32
	segmentCountSSA  uint32
	segmentCountMain uint32
	segment0BlkAddr  uint32
	cpBlkAddr        uint32
	sitBlkAddr       uint32
	natBlkAddr       uint32
	ssaBlkAddr       uint32
	mainBlkAddr      uint32
	rootIno          uint32
	uuid             string
	volumeLabel      string
	cpPayload        uint32
	feature          uint32
}

type checkpoint struct {
	ver                 uint64
	userBlockCount      uint64
	validBlockCount     uint64
	ckptFlags           uint32
	cpPackTotalBlocks   uint32
	sitVerBitmapSize    uint32
	natVerBitmapSize    uint32
	natBitmap           []byte
}

// f2fsTestBit tests an MSB-first bit in F2FS NAT/SIT version bitmaps (Linux f2fs_test_bit).
func f2fsTestBit(bitmap []byte, nr uint32) bool {
	byteIdx := int(nr >> 3)
	if byteIdx < 0 || byteIdx >= len(bitmap) {
		return false
	}
	mask := byte(1 << (7 - (nr & 7)))
	return (bitmap[byteIdx] & mask) != 0
}

// f2fsTestBitLE tests an LSB-first bit in F2FS dentry validity bitmaps (Linux test_bit_le).
func f2fsTestBitLE(bitmap []byte, nr uint32) bool {
	byteIdx := int(nr >> 3)
	if byteIdx < 0 || byteIdx >= len(bitmap) {
		return false
	}
	mask := byte(1 << (nr & 7))
	return (bitmap[byteIdx] & mask) != 0
}

func decodeUTF16LEVolumeName(raw []byte) string {
	n := len(raw) / 2
	u16 := make([]uint16, 0, n)
	for i := 0; i < n; i++ {
		v := binary.LittleEndian.Uint16(raw[i*2 : i*2+2])
		if v == 0 {
			break
		}
		u16 = append(u16, v)
	}
	return strings.TrimSpace(string(utf16.Decode(u16)))
}

func formatUUID(b []byte) string {
	if len(b) < 16 {
		return ""
	}
	return fmt.Sprintf("%08x-%04x-%04x-%04x-%012x",
		binary.BigEndian.Uint32(b[0:4]),
		binary.BigEndian.Uint16(b[4:6]),
		binary.BigEndian.Uint16(b[6:8]),
		binary.BigEndian.Uint16(b[8:10]),
		b[10:16],
	)
}

func parseSuperBlockAt(r io.ReaderAt, offset int64) (*superBlock, error) {
	buf := make([]byte, sbStructSize)
	n, err := r.ReadAt(buf, offset)
	if err != nil && err != io.EOF {
		return nil, err
	}
	if n < 1148 {
		return nil, fmt.Errorf("superblock truncated at offset %d", offset)
	}
	magic := binary.LittleEndian.Uint32(buf[0:4])
	if magic != F2FSMagic {
		return nil, fmt.Errorf("invalid F2FS magic 0x%08x", magic)
	}

	logBlkSize := binary.LittleEndian.Uint32(buf[16:20])
	if logBlkSize != 12 {
		return nil, fmt.Errorf("unsupported F2FS log_blocksize %d (only 4096B blocks supported)", logBlkSize)
	}
	logBlksPerSeg := binary.LittleEndian.Uint32(buf[20:24])
	if logBlksPerSeg == 0 || logBlksPerSeg > 20 {
		return nil, fmt.Errorf("invalid F2FS log_blocks_per_seg %d", logBlksPerSeg)
	}

	sb := &superBlock{
		majorVer:         binary.LittleEndian.Uint16(buf[4:6]),
		minorVer:         binary.LittleEndian.Uint16(buf[6:8]),
		logBlockSize:     logBlkSize,
		logBlocksPerSeg:  logBlksPerSeg,
		blockSize:        uint32(1) << logBlkSize,
		blocksPerSeg:     uint32(1) << logBlksPerSeg,
		blockCount:       binary.LittleEndian.Uint64(buf[36:44]),
		segmentCount:     binary.LittleEndian.Uint32(buf[48:52]),
		segmentCountCkpt: binary.LittleEndian.Uint32(buf[52:56]),
		segmentCountSIT:  binary.LittleEndian.Uint32(buf[56:60]),
		segmentCountNAT:  binary.LittleEndian.Uint32(buf[60:64]),
		segmentCountSSA:  binary.LittleEndian.Uint32(buf[64:68]),
		segmentCountMain: binary.LittleEndian.Uint32(buf[68:72]),
		segment0BlkAddr:  binary.LittleEndian.Uint32(buf[72:76]),
		cpBlkAddr:        binary.LittleEndian.Uint32(buf[76:80]),
		sitBlkAddr:       binary.LittleEndian.Uint32(buf[80:84]),
		natBlkAddr:       binary.LittleEndian.Uint32(buf[84:88]),
		ssaBlkAddr:       binary.LittleEndian.Uint32(buf[88:92]),
		mainBlkAddr:      binary.LittleEndian.Uint32(buf[92:96]),
		rootIno:          binary.LittleEndian.Uint32(buf[96:100]),
		uuid:             formatUUID(buf[108:124]),
		volumeLabel:      decodeUTF16LEVolumeName(buf[124:1148]),
	}
	if n >= 1668 {
		sb.cpPayload = binary.LittleEndian.Uint32(buf[1664:1668])
	}
	if n >= 2184 {
		sb.feature = binary.LittleEndian.Uint32(buf[2180:2184])
	}
	return sb, nil
}

func parseSuperBlock(r io.ReaderAt) (*superBlock, error) {
	if sb, err := parseSuperBlockAt(r, sbPrimaryOffset); err == nil {
		return sb, nil
	}
	sb, err := parseSuperBlockAt(r, sbBackupOffset)
	if err != nil {
		return nil, apperr.Wrap(apperr.CodeUnsupportedFormat, "未检测到有效的 F2FS 超级块魔数（0xF2F52010）。", "", err)
	}
	return sb, nil
}

// IsF2FSReader checks whether r contains a valid F2FS superblock at offset 1024 or 5120.
func IsF2FSReader(r io.ReaderAt) bool {
	if r == nil {
		return false
	}
	var magic [4]byte
	if _, err := r.ReadAt(magic[:], sbPrimaryOffset); err == nil && binary.LittleEndian.Uint32(magic[:]) == F2FSMagic {
		return true
	}
	if _, err := r.ReadAt(magic[:], sbBackupOffset); err == nil && binary.LittleEndian.Uint32(magic[:]) == F2FSMagic {
		return true
	}
	return false
}

func openF2FSReader(ctx context.Context, path string) (io.ReaderAt, int64, func() error, error) {
	cleanPath := filepath.Clean(path)
	f, err := os.Open(cleanPath)
	if err != nil {
		return nil, 0, nil, apperr.Wrap(apperr.CodeFileNotFound, "无法打开 F2FS 镜像文件。", cleanPath, err)
	}
	st, err := f.Stat()
	if err != nil || st.IsDir() {
		_ = f.Close()
		return nil, 0, nil, apperr.New(apperr.CodeInvalidPath, "目标路径不是有效的 F2FS 镜像文件。", cleanPath)
	}
	if sr, sErr := sparse.OpenReaderAt(ctx, f, st.Size()); sErr != nil {
		_ = f.Close()
		return nil, 0, nil, apperr.Wrap(apperr.CodeCorruptedInput, "解析 Android Sparse 封装的 F2FS 镜像失败。", cleanPath, sErr)
	} else if sr != nil {
		return sr, sr.Size(), f.Close, nil
	}
	return f, st.Size(), f.Close, nil
}

// IsF2FSFile returns true if path points to a raw or Android Sparse-wrapped F2FS image.
func IsF2FSFile(path string) bool {
	ra, _, closeFn, err := openF2FSReader(context.Background(), path)
	if err != nil {
		return false
	}
	defer closeFn()
	return IsF2FSReader(ra)
}

type f2fsFS struct {
	ra       io.ReaderAt
	size     int64
	sb       *superBlock
	cp       *checkpoint
	natCache map[uint32][]byte
}

func (fs *f2fsFS) readBlock(blkAddr uint32) ([]byte, error) {
	if blkAddr == nullAddr || blkAddr == newAddr {
		return nil, fmt.Errorf("invalid block address %d", blkAddr)
	}
	off := int64(blkAddr) * int64(fs.sb.blockSize)
	if off < 0 || off+int64(fs.sb.blockSize) > fs.size {
		return nil, fmt.Errorf("block address %d out of image bounds (size=%d)", blkAddr, fs.size)
	}
	buf := make([]byte, fs.sb.blockSize)
	if _, err := fs.ra.ReadAt(buf, off); err != nil {
		return nil, err
	}
	return buf, nil
}

func parseCheckpointAt(fs *f2fsFS, cpBlkAddr uint32) (*checkpoint, error) {
	hdr, err := fs.readBlock(cpBlkAddr)
	if err != nil {
		return nil, err
	}
	cp := &checkpoint{
		ver:               binary.LittleEndian.Uint64(hdr[0:8]),
		userBlockCount:    binary.LittleEndian.Uint64(hdr[8:16]),
		validBlockCount:   binary.LittleEndian.Uint64(hdr[16:24]),
		ckptFlags:         binary.LittleEndian.Uint32(hdr[132:136]),
		cpPackTotalBlocks: binary.LittleEndian.Uint32(hdr[136:140]),
		sitVerBitmapSize:  binary.LittleEndian.Uint32(hdr[156:160]),
		natVerBitmapSize:  binary.LittleEndian.Uint32(hdr[160:164]),
	}
	if cp.cpPackTotalBlocks == 0 {
		return nil, fmt.Errorf("empty checkpoint pack at block %d", cpBlkAddr)
	}

	// Verify footer version if pack spans >= 2 blocks and footer is readable.
	if cp.cpPackTotalBlocks >= 2 {
		footerBlkAddr := cpBlkAddr + cp.cpPackTotalBlocks - 1
		if footer, fErr := fs.readBlock(footerBlkAddr); fErr == nil {
			footerVer := binary.LittleEndian.Uint64(footer[0:8])
			if footerVer != 0 && footerVer != cp.ver {
				return nil, fmt.Errorf("checkpoint version mismatch header=%d footer=%d", cp.ver, footerVer)
			}
		}
	}

	// Extract NAT version bitmap respecting Linux F2FS cp_payload & CP_LARGE_NAT_BITMAP_FLAG layout.
	if cp.natVerBitmapSize > 0 {
		const bitmapBaseOff = 192
		largeNat := (cp.ckptFlags & cpLargeNatBitmapFlag) != 0
		if fs.sb.cpPayload > maxCPPayloadBlocks {
			return nil, fmt.Errorf("checkpoint payload blocks %d exceeds safety limit %d", fs.sb.cpPayload, maxCPPayloadBlocks)
		}
		var natSlice []byte
		if largeNat {
			// CP_LARGE_NAT_BITMAP_FLAG (Linux __bitmap_ptr): NAT bitmap starts at
			// offset 192 + 4 (after the 4-byte bitmap checksum) in checkpoint block 0
			// and spans continuously into payload blocks (cpBlkAddr+1 .. cpBlkAddr+cpPayload).
			start := uint64(bitmapBaseOff) + 4
			end := start + uint64(cp.natVerBitmapSize)
			maxBytes := (1 + uint64(fs.sb.cpPayload)) * uint64(fs.sb.blockSize)
			if end <= maxBytes {
				needExtraBlocks := uint64(0)
				if end > uint64(len(hdr)) {
					needExtraBlocks = (end - uint64(len(hdr)) + uint64(fs.sb.blockSize) - 1) / uint64(fs.sb.blockSize)
				}
				if needExtraBlocks == 0 {
					natSlice = hdr[start:end]
				} else {
					buf := make([]byte, 0, int(1+needExtraBlocks)*int(fs.sb.blockSize))
					buf = append(buf, hdr...)
					ok := true
					for i := uint64(0); i < needExtraBlocks; i++ {
						b, bErr := fs.readBlock(cpBlkAddr + 1 + uint32(i))
						if bErr != nil {
							ok = false
							break
						}
						buf = append(buf, b...)
					}
					if ok && end <= uint64(len(buf)) {
						natSlice = buf[start:end]
					}
				}
			}
		} else if fs.sb.cpPayload > 0 {
			// Standard cp_payload > 0: SIT bitmap is in payload blocks; NAT bitmap stays in block 0 hdr[192:].
			if uint64(bitmapBaseOff)+uint64(cp.natVerBitmapSize) <= uint64(len(hdr)) {
				natSlice = hdr[bitmapBaseOff : bitmapBaseOff+int(cp.natVerBitmapSize)]
			}
		} else {
			// Standard cp_payload == 0: SIT bitmap then NAT bitmap in hdr[192:].
			start := uint64(bitmapBaseOff) + uint64(cp.sitVerBitmapSize)
			end := start + uint64(cp.natVerBitmapSize)
			if end <= uint64(len(hdr)) {
				natSlice = hdr[start:end]
			}
		}
		if len(natSlice) > 0 {
			cp.natBitmap = append([]byte(nil), natSlice...)
		}
	}
	return cp, nil
}

func openF2FS(ra io.ReaderAt, size int64) (*f2fsFS, error) {
	sb, err := parseSuperBlock(ra)
	if err != nil {
		return nil, err
	}
	fs := &f2fsFS{
		ra:       ra,
		size:     size,
		sb:       sb,
		natCache: make(map[uint32][]byte),
	}

	cp1, err1 := parseCheckpointAt(fs, sb.cpBlkAddr)
	var cp2 *checkpoint
	var err2 error
	if sb.segmentCountCkpt >= 2 {
		cp2BlkAddr := sb.cpBlkAddr + (sb.segmentCountCkpt/2)*sb.blocksPerSeg
		cp2, err2 = parseCheckpointAt(fs, cp2BlkAddr)
	}
	switch {
	case err1 == nil && err2 == nil:
		if cp2.ver > cp1.ver {
			fs.cp = cp2
		} else {
			fs.cp = cp1
		}
	case err1 == nil:
		fs.cp = cp1
	case err2 == nil:
		fs.cp = cp2
	default:
		// Graceful fallback if checkpoint blocks are minimal/zeroed.
		fs.cp = &checkpoint{}
	}
	return fs, nil
}

// InspectF2FS parses the F2FS superblock and active checkpoint of path (raw or sparse).
func InspectF2FS(path string) (F2FSInfo, error) {
	cleanPath := filepath.Clean(path)
	ra, size, closeFn, err := openF2FSReader(context.Background(), cleanPath)
	if err != nil {
		return F2FSInfo{}, err
	}
	defer closeFn()

	fs, err := openF2FS(ra, size)
	if err != nil {
		return F2FSInfo{}, err
	}
	return F2FSInfo{
		SourcePath:   cleanPath,
		VolumeLabel:  fs.sb.volumeLabel,
		UUID:         fs.sb.uuid,
		BlockSize:    fs.sb.blockSize,
		BlockCount:   fs.sb.blockCount,
		LogicalBytes: fs.sb.blockCount * uint64(fs.sb.blockSize),
		RootIno:      fs.sb.rootIno,
		SegmentCount: fs.sb.segmentCount,
		ValidBlocks:  fs.cp.validBlockCount,
	}, nil
}

func (fs *f2fsFS) lookupNAT(nid uint32) (uint32, error) {
	if nid == 0 {
		return 0, fmt.Errorf("zero nid")
	}
	natBlkIdx := nid / natEntriesPerBlk
	entryIdx := nid % natEntriesPerBlk

	blk, ok := fs.natCache[natBlkIdx]
	if !ok {
		segOff := natBlkIdx / fs.sb.blocksPerSeg
		blkOff := natBlkIdx % fs.sb.blocksPerSeg
		var physBlk uint32
		if fs.sb.segmentCountNAT >= 2 {
			physBlk = fs.sb.natBlkAddr + (segOff * 2 * fs.sb.blocksPerSeg) + blkOff
			if f2fsTestBit(fs.cp.natBitmap, natBlkIdx) {
				physBlk += fs.sb.blocksPerSeg
			}
		} else {
			physBlk = fs.sb.natBlkAddr + natBlkIdx
		}
		var err error
		blk, err = fs.readBlock(physBlk)
		if err != nil {
			return 0, err
		}
		fs.natCache[natBlkIdx] = blk
	}

	off := entryIdx * natEntrySize
	blkAddr := binary.LittleEndian.Uint32(blk[off+5 : off+9])
	return blkAddr, nil
}

func (fs *f2fsFS) readNode(nid uint32) ([]byte, error) {
	blkAddr, err := fs.lookupNAT(nid)
	if err != nil {
		return nil, err
	}
	if blkAddr == nullAddr || blkAddr == newAddr {
		return nil, fmt.Errorf("nid %d has unallocated block address 0x%x", nid, blkAddr)
	}
	return fs.readBlock(blkAddr)
}

type parsedInode struct {
	ino              uint32
	mode             uint16
	inlineFlags      uint8
	size             uint64
	extraSlots       int
	inlineXattrSlots int
	raw              []byte
	iNids            [5]uint32
}

func (fs *f2fsFS) readInode(ino uint32) (*parsedInode, error) {
	raw, err := fs.readNode(ino)
	if err != nil {
		return nil, err
	}
	in := &parsedInode{
		ino:         ino,
		mode:        binary.LittleEndian.Uint16(raw[0:2]),
		inlineFlags: raw[3],
		size:        binary.LittleEndian.Uint64(raw[16:24]),
		raw:         raw,
	}
	if in.inlineFlags&inodeExtraAttr != 0 {
		extraBytes := int(binary.LittleEndian.Uint16(raw[360:362]))
		if extraBytes > 0 && extraBytes%4 == 0 && extraBytes < defAddrsPerInode*4 {
			in.extraSlots = extraBytes / 4
		}
	}
	if in.inlineFlags&inodeInlineXattr != 0 {
		if in.inlineFlags&inodeExtraAttr != 0 && (fs.sb.feature&featureFlexibleInlineXattr) != 0 && in.extraSlots >= 1 {
			xSlots := int(binary.LittleEndian.Uint16(raw[362:364]))
			if xSlots > 0 && xSlots < defAddrsPerInode-in.extraSlots {
				in.inlineXattrSlots = xSlots
			} else {
				in.inlineXattrSlots = defInlineXattrCnt
			}
		} else {
			in.inlineXattrSlots = defInlineXattrCnt
		}
	}
	for i := 0; i < 5; i++ {
		in.iNids[i] = binary.LittleEndian.Uint32(raw[4052+i*4 : 4056+i*4])
	}
	return in, nil
}

func (in *parsedInode) inlineArea() []byte {
	start := 360 + (in.extraSlots+1)*4
	end := 360 + (defAddrsPerInode-in.inlineXattrSlots)*4
	if start >= end || end > 4052 {
		return nil
	}
	return in.raw[start:end]
}

// collectDataBlockAddrs returns up to maxBlocks block addresses for an inode (0/0xFFFFFFFF = hole).
func (fs *f2fsFS) collectDataBlockAddrs(in *parsedInode, maxBlocks uint64) ([]uint32, error) {
	out := make([]uint32, 0, min(maxBlocks, 1024))
	appendAddr := func(addr uint32) bool {
		out = append(out, addr)
		return uint64(len(out)) >= maxBlocks
	}

	// 1. Direct addresses in inode i_addr[]
	directSlots := defAddrsPerInode - in.extraSlots - in.inlineXattrSlots
	for i := 0; i < directSlots; i++ {
		off := 360 + (in.extraSlots+i)*4
		if appendAddr(binary.LittleEndian.Uint32(in.raw[off : off+4])) {
			return out, nil
		}
	}

	readDirectNode := func(nid uint32) (bool, error) {
		if nid == 0 {
			for i := 0; i < addrsPerBlock; i++ {
				if appendAddr(0) {
					return true, nil
				}
			}
			return false, nil
		}
		nodeBlk, err := fs.readNode(nid)
		if err != nil {
			return false, err
		}
		for i := 0; i < addrsPerBlock; i++ {
			if appendAddr(binary.LittleEndian.Uint32(nodeBlk[i*4 : i*4+4])) {
				return true, nil
			}
		}
		return false, nil
	}

	readIndirectNode := func(nid uint32) (bool, error) {
		if nid == 0 {
			for i := 0; i < nidsPerBlock; i++ {
				done, err := readDirectNode(0)
				if done || err != nil {
					return done, err
				}
			}
			return false, nil
		}
		indBlk, err := fs.readNode(nid)
		if err != nil {
			return false, err
		}
		for i := 0; i < nidsPerBlock; i++ {
			dnid := binary.LittleEndian.Uint32(indBlk[i*4 : i*4+4])
			done, err := readDirectNode(dnid)
			if done || err != nil {
				return done, err
			}
		}
		return false, nil
	}

	// 2. Direct nodes i_nid[0..1]
	for i := 0; i < 2; i++ {
		done, err := readDirectNode(in.iNids[i])
		if done || err != nil {
			return out, err
		}
	}
	// 3. Indirect nodes i_nid[2..3]
	for i := 2; i < 4; i++ {
		done, err := readIndirectNode(in.iNids[i])
		if done || err != nil {
			return out, err
		}
	}
	// 4. Double-indirect node i_nid[4]
	if in.iNids[4] != 0 {
		dindBlk, err := fs.readNode(in.iNids[4])
		if err != nil {
			return out, err
		}
		for i := 0; i < nidsPerBlock; i++ {
			inid := binary.LittleEndian.Uint32(dindBlk[i*4 : i*4+4])
			done, err := readIndirectNode(inid)
			if done || err != nil {
				return out, err
			}
		}
	}
	return out, nil
}

func (fs *f2fsFS) writeInodeDataTo(ctx context.Context, in *parsedInode, dst io.Writer) (int64, error) {
	if in.size == 0 {
		return 0, nil
	}
	const maxSingleF2FSFileBytes uint64 = 16 << 30 // 16 GiB safety cap per file
	if in.size > maxSingleF2FSFileBytes {
		return 0, fmt.Errorf("inode %d size %d exceeds single-file safety limit (%d bytes)", in.ino, in.size, maxSingleF2FSFileBytes)
	}
	if in.inlineFlags&inodeInlineData != 0 {
		area := in.inlineArea()
		if in.size > uint64(len(area)) {
			return 0, fmt.Errorf("inode %d inline data truncated (declared %d bytes, inline area %d bytes)", in.ino, in.size, len(area))
		}
		n, err := dst.Write(area[:in.size])
		return int64(n), err
	}

	blkSz := uint64(fs.sb.blockSize)
	numBlocks := in.size / blkSz
	if in.size%blkSz != 0 {
		numBlocks++
	}
	maxAllowedBlocks := maxInodeDataBlocks
	if fs.sb.blockCount > 0 && fs.sb.blockCount < maxAllowedBlocks {
		maxAllowedBlocks = fs.sb.blockCount
	}
	// Never trust sb.blockCount above the actual backing image size: prevents a 64 KiB crafted
	// F2FS image from synthesizing gigabytes of sparse zero holes via nid==0 indirect pointers.
	if fs.size > 0 {
		physBlocks := uint64(fs.size) / blkSz
		if physBlocks == 0 {
			physBlocks = 1
		}
		if physBlocks < maxAllowedBlocks {
			maxAllowedBlocks = physBlocks
		}
	}
	if numBlocks > maxAllowedBlocks {
		return 0, fmt.Errorf("inode %d size %d exceeds filesystem bounds (%d blocks)", in.ino, in.size, maxAllowedBlocks)
	}
	addrs, err := fs.collectDataBlockAddrs(in, numBlocks)
	if err != nil {
		return 0, err
	}
	zeroBlk := make([]byte, fs.sb.blockSize)
	var written int64
	remaining := in.size
	for idx, addr := range addrs {
		if idx%256 == 0 {
			if err := ctx.Err(); err != nil {
				return written, err
			}
		}
		if remaining == 0 {
			break
		}
		toCopy := uint64(fs.sb.blockSize)
		if remaining < toCopy {
			toCopy = remaining
		}
		var data []byte
		if addr == nullAddr || addr == newAddr {
			data = zeroBlk[:toCopy]
		} else {
			blk, rErr := fs.readBlock(addr)
			if rErr != nil {
				return written, rErr
			}
			data = blk[:toCopy]
		}
		n, wErr := dst.Write(data)
		written += int64(n)
		if wErr != nil {
			return written, wErr
		}
		remaining -= toCopy
	}
	if remaining > 0 {
		return written, fmt.Errorf("inode %d data truncated: %d bytes missing out of %d", in.ino, remaining, in.size)
	}
	return written, nil
}

type dirChild struct {
	name     string
	ino      uint32
	fileType uint8
}

func parseDentrySlots(bitmap, dentries, filenames []byte, nrSlots int) []dirChild {
	var children []dirChild
	for i := 0; i < nrSlots; {
		if !f2fsTestBitLE(bitmap, uint32(i)) {
			i++
			continue
		}
		dOff := i * sizeOfDirEntry
		if dOff+sizeOfDirEntry > len(dentries) {
			break
		}
		ino := binary.LittleEndian.Uint32(dentries[dOff+4 : dOff+8])
		nameLen := int(binary.LittleEndian.Uint16(dentries[dOff+8 : dOff+10]))
		fileType := dentries[dOff+10]
		slots := (nameLen + f2fsSlotLen - 1) / f2fsSlotLen
		if slots < 1 {
			slots = 1
		}
		fnStart := i * f2fsSlotLen
		fnEnd := fnStart + nameLen
		if ino != 0 && nameLen > 0 && fnEnd <= len(filenames) {
			name := string(filenames[fnStart:fnEnd])
			if name != "." && name != ".." {
				children = append(children, dirChild{name: name, ino: ino, fileType: fileType})
			}
		}
		i += slots
	}
	return children
}

func (fs *f2fsFS) readDirChildren(in *parsedInode) ([]dirChild, error) {
	if in.inlineFlags&inodeInlineDentry != 0 {
		area := in.inlineArea()
		if len(area) < 32 {
			return nil, nil
		}
		avail := len(area)
		nrInline := (avail * 8) / ((sizeOfDirEntry+f2fsSlotLen)*8 + 1)
		bitmapSize := (nrInline + 7) / 8
		reservedSize := avail - ((sizeOfDirEntry+f2fsSlotLen)*nrInline + bitmapSize)
		if reservedSize < 0 {
			return nil, fmt.Errorf("invalid inline dentry geometry (avail=%d)", avail)
		}
		bitmap := area[:bitmapSize]
		dentryStart := bitmapSize + reservedSize
		dentryEnd := dentryStart + nrInline*sizeOfDirEntry
		fnEnd := dentryEnd + nrInline*f2fsSlotLen
		if fnEnd > len(area) {
			return nil, fmt.Errorf("inline dentry bounds overflow")
		}
		return parseDentrySlots(bitmap, area[dentryStart:dentryEnd], area[dentryEnd:fnEnd], nrInline), nil
	}

	if in.size == 0 {
		return nil, nil
	}
	blkSz := uint64(fs.sb.blockSize)
	numBlocks := in.size / blkSz
	if in.size%blkSz != 0 {
		numBlocks++
	}
	if numBlocks > maxDirDataBlocks || (fs.sb.blockCount > 0 && numBlocks > fs.sb.blockCount) {
		return nil, fmt.Errorf("directory inode %d block count %d exceeds bounds", in.ino, numBlocks)
	}
	addrs, err := fs.collectDataBlockAddrs(in, numBlocks)
	if err != nil {
		return nil, err
	}
	var all []dirChild
	for _, addr := range addrs {
		if addr == nullAddr || addr == newAddr {
			continue
		}
		blk, rErr := fs.readBlock(addr)
		if rErr != nil {
			return nil, rErr
		}
		bitmap := blk[0:27]
		dentries := blk[30 : 30+nrDentryInBlock*sizeOfDirEntry]
		filenames := blk[30+nrDentryInBlock*sizeOfDirEntry : 4096]
		all = append(all, parseDentrySlots(bitmap, dentries, filenames, nrDentryInBlock)...)
	}
	return all, nil
}

func isSafeF2FSChildName(name string) bool {
	if name == "" || name == "." || name == ".." {
		return false
	}
	if strings.ContainsRune(name, 0) || strings.ContainsAny(name, `/\:<>|?*"`) {
		return false
	}
	trimmed := strings.TrimRight(name, " .")
	if trimmed == "" || trimmed != name {
		return false
	}
	base := trimmed
	if dot := strings.IndexByte(base, '.'); dot >= 0 {
		base = base[:dot]
	}
	switch strings.ToUpper(base) {
	case "CON", "PRN", "AUX", "NUL",
		"COM1", "COM2", "COM3", "COM4", "COM5", "COM6", "COM7", "COM8", "COM9",
		"LPT1", "LPT2", "LPT3", "LPT4", "LPT5", "LPT6", "LPT7", "LPT8", "LPT9":
		return false
	}
	return filepath.IsLocal(name)
}

// ExtractF2FS extracts all readable files, directories, and symlink records from an F2FS image
// (raw or Android Sparse-wrapped) into outDir with cycle guards and path traversal protection.
func ExtractF2FS(ctx context.Context, srcPath, outDir string, progress func(pct float64, stage string)) (F2FSExtractResult, error) {
	if err := ctx.Err(); err != nil {
		return F2FSExtractResult{}, err
	}
	cleanSrc := filepath.Clean(srcPath)
	cleanOut, err := filepath.Abs(filepath.Clean(outDir))
	if err != nil {
		return F2FSExtractResult{}, apperr.Wrap(apperr.CodeInvalidPath, "无法解析 F2FS 解包输出目录。", outDir, err)
	}

	ra, size, closeFn, err := openF2FSReader(ctx, cleanSrc)
	if err != nil {
		return F2FSExtractResult{}, err
	}
	defer closeFn()

	fs, err := openF2FS(ra, size)
	if err != nil {
		return F2FSExtractResult{}, err
	}
	if err := os.MkdirAll(cleanOut, 0o755); err != nil {
		return F2FSExtractResult{}, apperr.Wrap(apperr.CodeImageUnpackFailed, "无法创建 F2FS 解包输出目录。", cleanOut, err)
	}

	info := F2FSInfo{
		SourcePath:   cleanSrc,
		VolumeLabel:  fs.sb.volumeLabel,
		UUID:         fs.sb.uuid,
		BlockSize:    fs.sb.blockSize,
		BlockCount:   fs.sb.blockCount,
		LogicalBytes: fs.sb.blockCount * uint64(fs.sb.blockSize),
		RootIno:      fs.sb.rootIno,
		SegmentCount: fs.sb.segmentCount,
		ValidBlocks:  fs.cp.validBlockCount,
	}

	res := F2FSExtractResult{
		SourcePath: cleanSrc,
		OutputDir:  cleanOut,
		Info:       info,
	}
	var symlinks []symlinkRecord
	seenInos := make(map[uint32]bool)
	seenRelLower := make(map[string]string)
	extractedRegByIno := make(map[uint32]string)
	const maxTotalF2FSExtractBytes int64 = 64 << 30 // 64 GiB cumulative extraction cap
	// Cap total extracted bytes relative to the backing image (allow modest sparse expansion, never 1000x zero bombs).
	effectiveCap := maxTotalF2FSExtractBytes
	if size > 0 {
		imgBound := size*4 + (16 << 20)
		if imgBound > 0 && imgBound < effectiveCap {
			effectiveCap = imgBound
		}
	}

	if progress != nil {
		progress(5, "正在解析 F2FS 超级块、检查点与 NAT 表")
	}

	var walkDir func(ino uint32, relDir string, depth int) error
	walkDir = func(ino uint32, relDir string, depth int) error {
		if depth > 64 {
			return apperr.New(apperr.CodeCorruptedInput, "F2FS 目录嵌套深度超过安全上限（64 层）。", relDir)
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		if seenInos[ino] {
			return nil
		}
		seenInos[ino] = true

		dirInode, err := fs.readInode(ino)
		if err != nil {
			return apperr.Wrap(apperr.CodeCorruptedInput, fmt.Sprintf("读取 F2FS 目录节点 (ino=%d) 失败。", ino), relDir, err)
		}
		children, err := fs.readDirChildren(dirInode)
		if err != nil {
			return apperr.Wrap(apperr.CodeCorruptedInput, fmt.Sprintf("解析 F2FS 目录项 (ino=%d) 失败。", ino), relDir, err)
		}

		for _, ch := range children {
			if err := ctx.Err(); err != nil {
				return err
			}
			if !isSafeF2FSChildName(ch.name) {
				continue
			}
			childRel := ch.name
			if relDir != "" {
				childRel = relDir + "/" + ch.name
			}
			lowRel := strings.ToLower(childRel)
			if prev, dup := seenRelLower[lowRel]; dup {
				return apperr.New(apperr.CodeCorruptedInput, fmt.Sprintf("F2FS 存在 Windows 大小写或别名冲突的路径：%s（与 %s 冲突），已拒绝静默覆盖。", childRel, prev), childRel)
			}
			seenRelLower[lowRel] = childRel
			targetPath := filepath.Join(cleanOut, filepath.FromSlash(childRel))
			if relCheck, rErr := filepath.Rel(cleanOut, targetPath); rErr != nil || !filepath.IsLocal(relCheck) {
				continue
			}

			childInode, err := fs.readInode(ch.ino)
			if err != nil {
				return apperr.Wrap(apperr.CodeCorruptedInput, fmt.Sprintf("读取 F2FS 子节点 (ino=%d, %s) 失败。", ch.ino, childRel), cleanSrc, err)
			}

			switch childInode.mode & modeTypeMask {
			case modeDir:
				if err := safepath.MkdirAllInRoot(cleanOut, targetPath, 0o755); err != nil {
					return apperr.Wrap(apperr.CodeImageUnpackFailed, "创建 F2FS 解包目录失败。", targetPath, err)
				}
				res.DirsExtracted++
				if err := walkDir(ch.ino, childRel, depth+1); err != nil {
					return err
				}

			case modeReg:
				if err := safepath.MkdirAllInRoot(cleanOut, filepath.Dir(targetPath), 0o755); err != nil {
					return apperr.Wrap(apperr.CodeImageUnpackFailed, "创建父目录失败。", targetPath, err)
				}
				if err := safepath.EnsureSafeTarget(cleanOut, targetPath); err != nil {
					return err
				}
				if firstHost, isHardLink := extractedRegByIno[ch.ino]; isHardLink {
					_ = os.Remove(targetPath)
					if err := os.Link(firstHost, targetPath); err == nil {
						res.FilesExtracted++
						continue
					}
				}
				if res.BytesExtracted+int64(childInode.size) > effectiveCap {
					return apperr.New(apperr.CodeCorruptedInput, fmt.Sprintf("F2FS 累计解包体积超过安全上限（%d 字节）。", effectiveCap), childRel)
				}
				outFile, err := safepath.OpenWriteFileInRoot(cleanOut, targetPath, 0o644)
				if err != nil {
					return apperr.Wrap(apperr.CodeInvalidPath, "创建解包文件失败（目标或其父目录非法）。", targetPath, err)
				}
				n, wErr := fs.writeInodeDataTo(ctx, childInode, outFile)
				cErr := outFile.Close()
				if wErr != nil {
					_ = os.Remove(targetPath)
					return apperr.Wrap(apperr.CodeImageUnpackFailed, fmt.Sprintf("提取 F2FS 文件 %s 失败。", childRel), targetPath, wErr)
				}
				if cErr != nil {
					return cErr
				}
				extractedRegByIno[ch.ino] = targetPath
				res.FilesExtracted++
				res.BytesExtracted += n
				if progress != nil && res.FilesExtracted%32 == 0 {
					progress(50, fmt.Sprintf("已提取 %d 个 F2FS 文件（%d 字节）", res.FilesExtracted, res.BytesExtracted))
				}

			case modeSymlink:
				if childInode.size > maxSymlinkBytes {
					return apperr.New(apperr.CodeCorruptedInput, fmt.Sprintf("F2FS 符号链接 %s 目标长度超出安全上限。", childRel), childRel)
				}
				var sb strings.Builder
				if _, wErr := fs.writeInodeDataTo(ctx, childInode, &sb); wErr != nil {
					if ctx.Err() != nil {
						return ctx.Err()
					}
					res.SymlinksFailed++
					res.SymlinkFailures = append(res.SymlinkFailures, fmt.Sprintf("%s: %v", childRel, wErr))
				} else {
					symlinks = append(symlinks, symlinkRecord{
						Path:   childRel,
						Target: sb.String(),
					})
					res.SymlinksExtracted++
				}
			}
		}
		return nil
	}

	if err := walkDir(fs.sb.rootIno, "", 0); err != nil {
		return F2FSExtractResult{}, err
	}

	if len(symlinks) > 0 {
		symBytes, err := json.MarshalIndent(symlinks, "", "  ")
		if err != nil {
			return F2FSExtractResult{}, apperr.Wrap(apperr.CodeImageUnpackFailed, "序列化 F2FS 符号链接清单失败。", cleanOut, err)
		}
		symPath := filepath.Join(cleanOut, "f2fs-symlinks.json")
		if err := safepath.WriteFileInRoot(cleanOut, symPath, symBytes, 0o644); err != nil {
			return F2FSExtractResult{}, apperr.Wrap(apperr.CodeImageUnpackFailed, "写入 F2FS 符号链接清单失败。", symPath, err)
		}
	}

	if progress != nil {
		msg := fmt.Sprintf("F2FS 解包完成：%d 个文件，%d 个目录，%d 个符号链接", res.FilesExtracted, res.DirsExtracted, res.SymlinksExtracted)
		if res.SymlinksFailed > 0 {
			msg += fmt.Sprintf("（%d 个符号链接提取失败）", res.SymlinksFailed)
		}
		progress(100, msg)
	}
	return res, nil
}
