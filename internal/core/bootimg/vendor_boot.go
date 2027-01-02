package bootimg

import (
	"bytes"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io/fs"
	"math"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"omniforge/internal/core/apperr"
	"omniforge/internal/core/safepath"
)

const (
	VendorBootMagic             = "VNDRBOOT"
	VendorBootV3HeaderSize      = 2112
	VendorBootV4HeaderSize      = 2128
	VendorRamdiskTableEntrySize = 108
	VendorBootMetaFileName      = "vendor-boot-meta.json"
	VendorRamdiskDirName        = "vendor_ramdisk"
	VendorRamdiskManifestName   = "vendor-ramdisk-manifest.json"
	VendorBootconfigFileName    = "bootconfig.txt"

	VendorRamdiskTypeNone     uint32 = 0
	VendorRamdiskTypePlatform uint32 = 1
	VendorRamdiskTypeRecovery uint32 = 2
	VendorRamdiskTypeDLKM     uint32 = 3
)

// VendorRamdiskEntryInfo describes one fragment inside a v4 vendor_boot ramdisk table.
type VendorRamdiskEntryInfo struct {
	Index        int        `json:"index"`
	Name         string     `json:"name"`
	Type         uint32     `json:"type"`
	TypeName     string     `json:"typeName"`
	Offset       uint32     `json:"offset"`
	Size         uint32     `json:"size"`
	Format       string     `json:"format"`
	EntryCount   int        `json:"entryCount"`
	BoardID      [16]uint32 `json:"boardId"`
	Extracted    bool       `json:"extracted"`
	ExtractedDir string     `json:"extractedDir,omitempty"`
	RawFile      string     `json:"rawFile,omitempty"`
	ManifestFile string     `json:"manifestFile,omitempty"`
}

// VendorBootInfo holds parsed read-only metadata for an Android vendor_boot.img (v3/v4).
type VendorBootInfo struct {
	Path                        string                   `json:"path"`
	FileSize                    int64                    `json:"fileSize"`
	SHA256                      string                   `json:"sha256"`
	HeaderVersion               uint32                   `json:"headerVersion"`
	HeaderSize                  uint32                   `json:"headerSize"`
	PageSize                    uint32                   `json:"pageSize"`
	KernelAddr                  uint32                   `json:"kernelAddr"`
	RamdiskAddr                 uint32                   `json:"ramdiskAddr"`
	VendorRamdiskSize           uint32                   `json:"vendorRamdiskSize"`
	TagsAddr                    uint32                   `json:"tagsAddr"`
	Name                        string                   `json:"name,omitempty"`
	Cmdline                     string                   `json:"cmdline,omitempty"`
	DTBSize                     uint32                   `json:"dtbSize"`
	DTBAddr                     uint64                   `json:"dtbAddr"`
	VendorRamdiskTableSize      uint32                   `json:"vendorRamdiskTableSize,omitempty"`
	VendorRamdiskTableEntryNum  uint32                   `json:"vendorRamdiskTableEntryNum,omitempty"`
	VendorRamdiskTableEntrySize uint32                   `json:"vendorRamdiskTableEntrySize,omitempty"`
	BootconfigSize              uint32                   `json:"bootconfigSize,omitempty"`
	Bootconfig                  string                   `json:"bootconfig,omitempty"`
	RamdiskFormat               string                   `json:"ramdiskFormat"`
	RamdiskFragments            []VendorRamdiskEntryInfo `json:"ramdiskFragments,omitempty"`
	HasAVBFooter                bool                     `json:"hasAvbFooter"`
}

// ParsedVendorBoot holds the full parsed components of a v3/v4 vendor_boot.img.
type ParsedVendorBoot struct {
	Info               VendorBootInfo
	VendorRamdisk      []byte
	Fragments          [][]byte
	DTB                []byte
	VendorRamdiskTable []VendorRamdiskEntryInfo
	Bootconfig         []byte
}

// VendorBootMeta is persisted to vendor-boot-meta.json for lossless repacking.
type VendorBootMeta struct {
	SchemaVersion    int                      `json:"schemaVersion"`
	Engine           string                   `json:"engine,omitempty"` // "" / "builtin" | "magiskboot"
	Info             VendorBootInfo           `json:"info"`
	HasDTB           bool                     `json:"hasDtb"`
	HasBootconfig    bool                     `json:"hasBootconfig"`
	RamdiskExtracted bool                     `json:"ramdiskExtracted"`
	Fragments        []VendorRamdiskEntryInfo `json:"fragments,omitempty"`
}

// VendorBootUnpackResult summarizes an unpacked vendor_boot.img directory.
type VendorBootUnpackResult struct {
	WorkDir        string                   `json:"workDir"`
	MetaPath       string                   `json:"metaPath"`
	RamdiskDir     string                   `json:"ramdiskDir,omitempty"`
	DTBPath        string                   `json:"dtbPath,omitempty"`
	BootconfigPath string                   `json:"bootconfigPath,omitempty"`
	Info           VendorBootInfo           `json:"info"`
	Fragments      []VendorRamdiskEntryInfo `json:"fragments,omitempty"`
}

// VendorBootRepackOptions controls repacking an unpacked vendor_boot work directory.
type VendorBootRepackOptions struct {
	OutputName            string `json:"outputName,omitempty"`
	Engine                string `json:"engine,omitempty"` // "" (auto from meta) | "builtin" | "magiskboot"
	CmdlineOverride       string `json:"cmdlineOverride,omitempty"`
	ClearCmdline          bool   `json:"clearCmdline,omitempty"`
	BootconfigOverride    string `json:"bootconfigOverride,omitempty"`
	UseBootconfigOverride bool   `json:"useBootconfigOverride,omitempty"`
	RamdiskFormat         string `json:"ramdiskFormat,omitempty"` // "", "keep", "gzip", "lz4_legacy", "lz4_frame", "cpio_raw"
	PadToOriginal         bool   `json:"padToOriginal,omitempty"`
	MaxPartitionBytes     int64  `json:"maxPartitionBytes,omitempty"` // REQ-07: optional override for vendor_boot partition size budget
	BlockOnOverflow       bool   `json:"blockOnOverflow,omitempty"`   // REQ-07: refuse repack when built image exceeds budget
}

// VendorBootBudgetReport details v3/v4 header, ramdisk fragments, and partition budget headroom (REQ-07).
type VendorBootBudgetReport struct {
	WorkDir           string                   `json:"workDir"`
	HeaderVersion     uint32                   `json:"headerVersion"`
	PartitionLimit    int64                    `json:"partitionLimitBytes"`
	LimitSource       string                   `json:"limitSource"` // override | original_image
	OriginalImageSize int64                    `json:"originalImageBytes"`
	RamdiskTotalBytes int64                    `json:"ramdiskTotalBytes"`
	EstimatedBytes    int64                    `json:"estimatedBytes"`
	RemainingBytes    int64                    `json:"remainingBytes"`
	OverflowBytes     int64                    `json:"overflowBytes"`
	OverBudget        bool                     `json:"overBudget"`
	Fragments         []VendorRamdiskEntryInfo `json:"fragments,omitempty"`
}

// VendorBootRepackResult summarizes a verified repacked vendor_boot.img.
type VendorBootRepackResult struct {
	ImagePath          string         `json:"imagePath"`
	ImageBytes         int64          `json:"imageBytes"`
	OriginalImageBytes int64          `json:"originalImageBytes,omitempty"`
	RamdiskTotalBytes  int64          `json:"ramdiskTotalBytes,omitempty"`
	OverflowBytes      int64          `json:"overflowBytes,omitempty"`
	ImageSHA256        string         `json:"imageSha256"`
	HeaderVersion      uint32         `json:"headerVersion"`
	Cmdline            string         `json:"cmdline,omitempty"`
	Bootconfig         string         `json:"bootconfig,omitempty"`
	FragmentCount      int            `json:"fragmentCount"`
	Padded             bool           `json:"padded"`
	Warnings           []string       `json:"warnings,omitempty"`
	ReadbackInfo       VendorBootInfo `json:"readbackInfo"`
}

func vendorRamdiskTypeName(t uint32) string {
	switch t {
	case VendorRamdiskTypeNone:
		return "NONE"
	case VendorRamdiskTypePlatform:
		return "PLATFORM"
	case VendorRamdiskTypeRecovery:
		return "RECOVERY"
	case VendorRamdiskTypeDLKM:
		return "DLKM"
	default:
		return fmt.Sprintf("TYPE_%d", t)
	}
}

// IsVendorBoot returns true if path points to a readable file starting with the VNDRBOOT magic.
func IsVendorBoot(path string) bool {
	f, err := os.Open(filepath.Clean(path))
	if err != nil {
		return false
	}
	defer f.Close()
	var magic [8]byte
	if _, err := f.ReadAt(magic[:], 0); err != nil {
		return false
	}
	return string(magic[:]) == VendorBootMagic
}

// ParseVendorBootFile reads and parses a v3/v4 Android vendor_boot.img strictly read-only.
func ParseVendorBootFile(path string) (*ParsedVendorBoot, error) {
	cleanPath := filepath.Clean(path)
	st, err := os.Stat(cleanPath)
	if err != nil {
		return nil, apperr.Wrap(apperr.CodeFileNotFound, "无法读取 vendor_boot 镜像文件。", cleanPath, err)
	}
	if st.IsDir() {
		return nil, apperr.New(apperr.CodeInvalidPath, "目标路径是目录而非 vendor_boot 镜像文件。", cleanPath)
	}
	if st.Size() < VendorBootV3HeaderSize {
		return nil, apperr.New(apperr.CodeUnsupportedFormat, "文件体积小于 vendor_boot 镜像最小头部长度（2112 字节）。", cleanPath)
	}
	if st.Size() > maxBootImageBytes {
		return nil, apperr.New(apperr.CodeCorruptedInput, "文件体积超过 256 MiB，不像标准 vendor_boot 镜像。", cleanPath)
	}
	raw, err := os.ReadFile(cleanPath)
	if err != nil {
		return nil, apperr.Wrap(apperr.CodeCorruptedInput, "读取 vendor_boot 镜像失败。", cleanPath, err)
	}
	return ParseVendorBootBytes(raw, cleanPath)
}

// ParseVendorBootBytes parses a v3/v4 Android vendor_boot image from a byte slice.
func ParseVendorBootBytes(raw []byte, labelPath string) (*ParsedVendorBoot, error) {
	if len(raw) < VendorBootV3HeaderSize || string(raw[:8]) != VendorBootMagic {
		return nil, apperr.New(apperr.CodeUnsupportedFormat, "未检测到标准 vendor_boot 魔数（VNDRBOOT）。", labelPath)
	}

	headerVersion := binary.LittleEndian.Uint32(raw[8:12])
	if headerVersion != 3 && headerVersion != 4 {
		return nil, apperr.New(apperr.CodeUnsupportedFormat, fmt.Sprintf("不支持的 vendor_boot 头部版本：v%d（仅支持 v3 与 v4）。", headerVersion), labelPath)
	}
	if headerVersion == 4 && len(raw) < VendorBootV4HeaderSize {
		return nil, apperr.New(apperr.CodeCorruptedInput, "vendor_boot v4 头部被截断。", labelPath)
	}

	pageSize := binary.LittleEndian.Uint32(raw[12:16])
	if pageSize < 2048 || pageSize > 65536 || (pageSize&(pageSize-1)) != 0 {
		return nil, apperr.New(apperr.CodeCorruptedInput, fmt.Sprintf("无效的 vendor_boot 页大小：%d。", pageSize), labelPath)
	}

	shaSum := sha256.Sum256(raw)
	hasAVB := len(raw) >= AVBFooterSize && string(raw[len(raw)-AVBFooterSize:len(raw)-AVBFooterSize+4]) == AVBFooterMagic

	info := VendorBootInfo{
		Path:              labelPath,
		FileSize:          int64(len(raw)),
		SHA256:            hex.EncodeToString(shaSum[:]),
		HeaderVersion:     headerVersion,
		PageSize:          pageSize,
		KernelAddr:        binary.LittleEndian.Uint32(raw[16:20]),
		RamdiskAddr:       binary.LittleEndian.Uint32(raw[20:24]),
		VendorRamdiskSize: binary.LittleEndian.Uint32(raw[24:28]),
		Cmdline:           strings.TrimSpace(cString(raw[28:2076])),
		TagsAddr:          binary.LittleEndian.Uint32(raw[2076:2080]),
		Name:              strings.TrimSpace(cString(raw[2080:2096])),
		HeaderSize:        binary.LittleEndian.Uint32(raw[2096:2100]),
		DTBSize:           binary.LittleEndian.Uint32(raw[2100:2104]),
		DTBAddr:           binary.LittleEndian.Uint64(raw[2104:2112]),
		HasAVBFooter:      hasAVB,
	}
	if info.HeaderSize == 0 {
		if headerVersion == 4 {
			info.HeaderSize = VendorBootV4HeaderSize
		} else {
			info.HeaderSize = VendorBootV3HeaderSize
		}
	}
	if headerVersion == 4 {
		info.VendorRamdiskTableSize = binary.LittleEndian.Uint32(raw[2112:2116])
		info.VendorRamdiskTableEntryNum = binary.LittleEndian.Uint32(raw[2116:2120])
		info.VendorRamdiskTableEntrySize = binary.LittleEndian.Uint32(raw[2120:2124])
		info.BootconfigSize = binary.LittleEndian.Uint32(raw[2124:2128])
	}

	alignPage64 := func(size, page uint32) uint64 {
		p := uint64(page)
		if p == 0 {
			return uint64(size)
		}
		return ((uint64(size) + p - 1) / p) * p
	}
	sliceSection := func(off uint64, sz uint32, name string) ([]byte, error) {
		if sz == 0 {
			return nil, nil
		}
		if off > uint64(len(raw)) || uint64(sz) > uint64(len(raw))-off {
			return nil, apperr.New(apperr.CodeCorruptedInput, fmt.Sprintf("vendor_boot %s 段越界（镜像可能已截断）。", name), fmt.Sprintf("off=%d sz=%d total=%d", off, sz, len(raw)))
		}
		cp := make([]byte, sz)
		copy(cp, raw[off:off+uint64(sz)])
		return cp, nil
	}

	pv := &ParsedVendorBoot{Info: info}
	cur := alignPage64(info.HeaderSize, pageSize)

	var err error
	if pv.VendorRamdisk, err = sliceSection(cur, info.VendorRamdiskSize, "vendor_ramdisk"); err != nil {
		return nil, err
	}
	cur += alignPage64(info.VendorRamdiskSize, pageSize)

	if pv.DTB, err = sliceSection(cur, info.DTBSize, "dtb"); err != nil {
		return nil, err
	}
	cur += alignPage64(info.DTBSize, pageSize)

	if headerVersion == 4 {
		if info.VendorRamdiskTableSize > 0 {
			tableBytes, tErr := sliceSection(cur, info.VendorRamdiskTableSize, "vendor_ramdisk_table")
			if tErr != nil {
				return nil, tErr
			}
			entrySize := info.VendorRamdiskTableEntrySize
			if entrySize == 0 {
				entrySize = VendorRamdiskTableEntrySize
			}
			if entrySize < VendorRamdiskTableEntrySize {
				return nil, apperr.New(apperr.CodeCorruptedInput, fmt.Sprintf("vendor_boot v4 ramdisk 表条目长度无效：%d。", entrySize), labelPath)
			}
			if uint64(info.VendorRamdiskTableEntryNum)*uint64(entrySize) > uint64(len(tableBytes)) {
				return nil, apperr.New(apperr.CodeCorruptedInput, "vendor_boot v4 ramdisk 表长度与条目数不匹配。", labelPath)
			}
			if info.VendorRamdiskTableEntryNum > 4096 {
				return nil, apperr.New(apperr.CodeCorruptedInput, fmt.Sprintf("vendor_boot v4 ramdisk 条目数过多：%d（上限 4096）。", info.VendorRamdiskTableEntryNum), labelPath)
			}
			pv.VendorRamdiskTable = make([]VendorRamdiskEntryInfo, 0, info.VendorRamdiskTableEntryNum)
			pv.Fragments = make([][]byte, 0, info.VendorRamdiskTableEntryNum)
			type fragSpan struct{ start, end uint64 }
			seenSpans := make([]fragSpan, 0, info.VendorRamdiskTableEntryNum)
			var totalFragBytes uint64
			for i := uint32(0); i < info.VendorRamdiskTableEntryNum; i++ {
				eOff := i * entrySize
				eb := tableBytes[eOff : eOff+VendorRamdiskTableEntrySize]
				rSize := binary.LittleEndian.Uint32(eb[0:4])
				rOff := binary.LittleEndian.Uint32(eb[4:8])
				rType := binary.LittleEndian.Uint32(eb[8:12])
				rName := strings.TrimSpace(cString(eb[12:44]))
				var boardID [16]uint32
				for b := 0; b < 16; b++ {
					boardID[b] = binary.LittleEndian.Uint32(eb[44+b*4 : 48+b*4])
				}
				spanStart := uint64(rOff)
				spanEnd := spanStart + uint64(rSize)
				if spanEnd > uint64(len(pv.VendorRamdisk)) {
					return nil, apperr.New(apperr.CodeCorruptedInput, fmt.Sprintf("vendor_boot v4 ramdisk 片段 #%d 偏移越界。", i), fmt.Sprintf("off=%d sz=%d total=%d", rOff, rSize, len(pv.VendorRamdisk)))
				}
				if rSize > 0 {
					for _, prev := range seenSpans {
						if spanStart < prev.end && prev.start < spanEnd {
							return nil, apperr.New(apperr.CodeCorruptedInput, fmt.Sprintf("vendor_boot v4 ramdisk 片段 #%d 与其他片段区间重叠。", i), fmt.Sprintf("[%d,%d) vs [%d,%d)", spanStart, spanEnd, prev.start, prev.end))
						}
					}
					seenSpans = append(seenSpans, fragSpan{start: spanStart, end: spanEnd})
				}
				totalFragBytes += uint64(rSize)
				if totalFragBytes > uint64(len(pv.VendorRamdisk))+64*1024*1024 {
					return nil, apperr.New(apperr.CodeCorruptedInput, "vendor_boot v4 ramdisk 片段总大小超过上限。", labelPath)
				}
				frag := make([]byte, rSize)
				copy(frag, pv.VendorRamdisk[rOff:rOff+rSize])
				fragFmt := DetectCompression(frag)
				entryCount := 0
				if entries, dErr := DecodeRamdiskEntries(frag); dErr == nil {
					entryCount = len(entries)
				}
				pv.Fragments = append(pv.Fragments, frag)
				pv.VendorRamdiskTable = append(pv.VendorRamdiskTable, VendorRamdiskEntryInfo{
					Index:      int(i),
					Name:       rName,
					Type:       rType,
					TypeName:   vendorRamdiskTypeName(rType),
					Offset:     rOff,
					Size:       rSize,
					Format:     fragFmt,
					EntryCount: entryCount,
					BoardID:    boardID,
				})
			}
			pv.Info.RamdiskFragments = append([]VendorRamdiskEntryInfo(nil), pv.VendorRamdiskTable...)
		}
		cur += alignPage64(info.VendorRamdiskTableSize, pageSize)

		if info.BootconfigSize > 0 {
			if pv.Bootconfig, err = sliceSection(cur, info.BootconfigSize, "bootconfig"); err != nil {
				return nil, err
			}
			pv.Info.Bootconfig = string(bytes.TrimRight(pv.Bootconfig, "\x00"))
		}
	}

	if len(pv.Fragments) > 0 {
		pv.Info.RamdiskFormat = pv.VendorRamdiskTable[0].Format
	} else {
		pv.Info.RamdiskFormat = DetectCompression(pv.VendorRamdisk)
	}
	return pv, nil
}

// Build serializes ParsedVendorBoot back into a valid v3 or v4 vendor_boot.img binary.
func (pv *ParsedVendorBoot) Build(padToSize int64) ([]byte, error) {
	if pv.Info.HeaderVersion != 3 && pv.Info.HeaderVersion != 4 {
		return nil, apperr.New(apperr.CodeUnsupportedFormat, fmt.Sprintf("不支持重打包 v%d vendor_boot 镜像。", pv.Info.HeaderVersion), "")
	}
	page := pv.Info.PageSize
	if page == 0 {
		page = V3V4PageSize
	}
	if page < 2048 || page > 65536 || (page&(page-1)) != 0 {
		return nil, apperr.New(apperr.CodeCorruptedInput, fmt.Sprintf("无效的 vendor_boot 页大小：%d。", page), "")
	}

	headerSize := uint32(VendorBootV3HeaderSize)
	if pv.Info.HeaderVersion == 4 {
		headerSize = VendorBootV4HeaderSize
	}

	// For v4 multi-ramdisk, concatenate fragments and rebuild table offsets/sizes.
	vendorRamdisk := pv.VendorRamdisk
	var tableBytes []byte
	var tableEntryNum uint32
	var tableEntrySize uint32
	if pv.Info.HeaderVersion == 4 && len(pv.VendorRamdiskTable) > 0 {
		if len(pv.Fragments) != len(pv.VendorRamdiskTable) {
			return nil, apperr.New(apperr.CodeImageRepackFailed, "vendor_boot v4 ramdisk 片段数量与元数据表不一致。", "")
		}
		var combined bytes.Buffer
		tableEntryNum = uint32(len(pv.VendorRamdiskTable))
		tableEntrySize = VendorRamdiskTableEntrySize
		tableBytes = make([]byte, int(tableEntryNum)*VendorRamdiskTableEntrySize)
		for i, meta := range pv.VendorRamdiskTable {
			frag := pv.Fragments[i]
			off := uint32(combined.Len())
			_, _ = combined.Write(frag)
			eb := tableBytes[i*VendorRamdiskTableEntrySize : (i+1)*VendorRamdiskTableEntrySize]
			binary.LittleEndian.PutUint32(eb[0:4], uint32(len(frag)))
			binary.LittleEndian.PutUint32(eb[4:8], off)
			binary.LittleEndian.PutUint32(eb[8:12], meta.Type)
			nameBytes := []byte(meta.Name)
			if len(nameBytes) > 31 {
				nameBytes = nameBytes[:31]
			}
			copy(eb[12:12+len(nameBytes)], nameBytes)
			for b := 0; b < 16; b++ {
				binary.LittleEndian.PutUint32(eb[44+b*4:48+b*4], meta.BoardID[b])
			}
		}
		vendorRamdisk = combined.Bytes()
	}

	if len(vendorRamdisk) > math.MaxUint32 || len(pv.DTB) > math.MaxUint32 || len(tableBytes) > math.MaxUint32 || len(pv.Bootconfig) > math.MaxUint32 {
		return nil, apperr.New(apperr.CodeImageRepackFailed, "vendor_boot 分段体积超出 32 位头部字段上限。", "")
	}
	hdrPadded := alignPage(headerSize, page)
	hdr := make([]byte, hdrPadded)
	copy(hdr[0:8], []byte(VendorBootMagic))
	binary.LittleEndian.PutUint32(hdr[8:12], pv.Info.HeaderVersion)
	binary.LittleEndian.PutUint32(hdr[12:16], page)
	binary.LittleEndian.PutUint32(hdr[16:20], pv.Info.KernelAddr)
	binary.LittleEndian.PutUint32(hdr[20:24], pv.Info.RamdiskAddr)
	binary.LittleEndian.PutUint32(hdr[24:28], uint32(len(vendorRamdisk)))

	cmd := []byte(pv.Info.Cmdline)
	if len(cmd) > 2047 {
		cmd = cmd[:2047]
	}
	copy(hdr[28:28+len(cmd)], cmd)
	binary.LittleEndian.PutUint32(hdr[2076:2080], pv.Info.TagsAddr)

	name := []byte(pv.Info.Name)
	if len(name) > 15 {
		name = name[:15]
	}
	copy(hdr[2080:2080+len(name)], name)
	binary.LittleEndian.PutUint32(hdr[2096:2100], headerSize)
	binary.LittleEndian.PutUint32(hdr[2100:2104], uint32(len(pv.DTB)))
	binary.LittleEndian.PutUint64(hdr[2104:2112], pv.Info.DTBAddr)

	if pv.Info.HeaderVersion == 4 {
		binary.LittleEndian.PutUint32(hdr[2112:2116], uint32(len(tableBytes)))
		binary.LittleEndian.PutUint32(hdr[2116:2120], tableEntryNum)
		if tableEntrySize == 0 {
			tableEntrySize = VendorRamdiskTableEntrySize
		}
		binary.LittleEndian.PutUint32(hdr[2120:2124], tableEntrySize)
		binary.LittleEndian.PutUint32(hdr[2124:2128], uint32(len(pv.Bootconfig)))
	}

	var buf bytes.Buffer
	writePadded := func(data []byte) {
		if len(data) == 0 {
			return
		}
		_, _ = buf.Write(data)
		aligned := alignPage(uint32(len(data)), page)
		if pad := int(aligned) - len(data); pad > 0 {
			_, _ = buf.Write(make([]byte, pad))
		}
	}

	_, _ = buf.Write(hdr)
	writePadded(vendorRamdisk)
	writePadded(pv.DTB)
	if pv.Info.HeaderVersion == 4 {
		writePadded(tableBytes)
		writePadded(pv.Bootconfig)
	}

	out := buf.Bytes()
	if padToSize > 0 {
		if int64(len(out)) > padToSize {
			return nil, apperr.New(
				apperr.CodeBlocked,
				fmt.Sprintf("重打包后的 vendor_boot 体积（%d 字节）超出原镜像容量（%d 字节），已拦截防止越界刷写。", len(out), padToSize),
				fmt.Sprintf("built=%d max=%d", len(out), padToSize),
			)
		}
		if diff := int(padToSize) - len(out); diff > 0 {
			padded := make([]byte, padToSize)
			copy(padded, out)
			out = padded
		}
	}
	return out, nil
}

func sanitizeFragmentDirName(index int, rawName string) string {
	s := strings.TrimSpace(rawName)
	var b strings.Builder
	for _, r := range s {
		if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '-' || r == '_' {
			b.WriteRune(r)
		} else {
			b.WriteByte('_')
		}
	}
	clean := strings.Trim(b.String(), "_")
	if clean == "" {
		return fmt.Sprintf("frag_%02d", index)
	}
	return fmt.Sprintf("frag_%02d_%s", index, clean)
}

func extractCPIOEntriesToDir(entries []CPIOEntry, rootDir, targetDir, manifestPath string) (int, error) {
	cleanRoot := filepath.Clean(rootDir)
	cleanDir := filepath.Clean(targetDir)
	if err := safepath.MkdirAllInRoot(cleanRoot, cleanDir, 0o755); err != nil {
		return 0, err
	}
	manifest := make([]RamdiskManifestEntry, 0, len(entries))
	seenRel := make(map[string]string, len(entries))
	type cpioFirstReg struct {
		path string
		size int
		sha  [32]byte
	}
	firstRegByIno := make(map[uint32]cpioFirstReg)
	var totalWritten int64
	for _, e := range entries {
		rel, sErr := sanitizeRamdiskRelPath(e.Name)
		if sErr != nil {
			return 0, sErr
		}
		if rel == "" {
			continue
		}
		lowRel := strings.ToLower(rel)
		if prev, dup := seenRel[lowRel]; dup {
			return 0, apperr.New(apperr.CodeCorruptedInput, fmt.Sprintf("Ramdisk 存在重复或大小写冲突条目：%s（与 %s 冲突），已拒绝静默覆盖。", rel, prev), rel)
		}
		seenRel[lowRel] = rel

		ftype := e.Mode & cpioModeType
		targetPath := filepath.Join(cleanDir, filepath.FromSlash(rel))
		if err := safepath.EnsureSafeTarget(cleanDir, targetPath); err != nil {
			return 0, err
		}
		switch ftype {
		case cpioModeDir:
			if err := safepath.MkdirAllInRoot(cleanDir, targetPath, 0o755); err != nil {
				return 0, err
			}
			manifest = append(manifest, RamdiskManifestEntry{
				Name: rel, Kind: "dir", Mode: e.Mode, UID: e.UID, GID: e.GID, Ino: e.Ino, Nlink: e.Nlink,
			})
		case cpioModeReg:
			if err := safepath.MkdirAllInRoot(cleanDir, filepath.Dir(targetPath), 0o755); err != nil {
				return 0, err
			}
			if err := safepath.EnsureSafeTarget(cleanDir, targetPath); err != nil {
				return 0, err
			}
			linked := false
			dataSum := sha256.Sum256(e.Data)
			// Only deduplicate via os.Link when the entry actually declares Nlink > 1 AND its
			// byte length + SHA-256 match the first entry for that Ino; otherwise write independently
			// so crafted/colliding same-Ino entries with distinct payloads never silently corrupt each other.
			if e.Ino != 0 && e.Nlink > 1 {
				if first, ok := firstRegByIno[e.Ino]; ok && first.size == len(e.Data) && first.sha == dataSum {
					_ = os.Remove(targetPath)
					if lErr := os.Link(first.path, targetPath); lErr == nil {
						linked = true
					}
				}
			}
			if !linked {
				n := int64(len(e.Data))
				if totalWritten > maxRamdiskDiskExtractBytes-n {
					return 0, apperr.New(apperr.CodeCorruptedInput, fmt.Sprintf("Ramdisk 解包落盘总大小超过安全上限（%d 字节）。", maxRamdiskDiskExtractBytes), rel)
				}
				if err := safepath.WriteFileInRoot(cleanDir, targetPath, e.Data, 0o644); err != nil {
					return 0, err
				}
				totalWritten += n
				if e.Ino != 0 && e.Nlink > 1 {
					if _, exists := firstRegByIno[e.Ino]; !exists {
						firstRegByIno[e.Ino] = cpioFirstReg{path: targetPath, size: len(e.Data), sha: dataSum}
					}
				}
			}
			manifest = append(manifest, RamdiskManifestEntry{
				Name: rel, Kind: "file", Mode: e.Mode, UID: e.UID, GID: e.GID, Ino: e.Ino, Nlink: e.Nlink,
			})
		case cpioModeSymlink:
			manifest = append(manifest, RamdiskManifestEntry{
				Name: rel, Kind: "symlink", Mode: e.Mode, UID: e.UID, GID: e.GID, Ino: e.Ino, Nlink: e.Nlink, LinkTarget: string(e.Data),
			})
		default:
			manifest = append(manifest, RamdiskManifestEntry{
				Name: rel, Kind: "special", Mode: e.Mode, UID: e.UID, GID: e.GID, Ino: e.Ino, Nlink: e.Nlink, RdevMajor: e.RdevMajor, RdevMinor: e.RdevMinor,
			})
		}
	}
	mBytes, err := json.MarshalIndent(manifest, "", "  ")
	if err != nil {
		return 0, err
	}
	if err := safepath.WriteFileInRoot(cleanRoot, manifestPath, mBytes, 0o644); err != nil {
		return 0, err
	}
	return len(manifest), nil
}

func collectCPIOEntriesFromDir(targetDir, manifestPath string) ([]CPIOEntry, error) {
	rdDir := filepath.Clean(targetDir)
	absRdDir, err := filepath.Abs(rdDir)
	if err != nil {
		return nil, apperr.Wrap(apperr.CodeInvalidPath, "无法解析 vendor_ramdisk 目录路径。", rdDir, err)
	}
	realRdDir, _ := filepath.EvalSymlinks(absRdDir)

	manifestRaw, err := os.ReadFile(manifestPath)
	if err != nil {
		return nil, apperr.Wrap(apperr.CodeContextMissing, "缺少 vendor_ramdisk 权限清单文件。", manifestPath, err)
	}
	var manifest []RamdiskManifestEntry
	if err := json.Unmarshal(manifestRaw, &manifest); err != nil {
		return nil, apperr.Wrap(apperr.CodeConfigParseFailed, "vendor_ramdisk 权限清单格式无效。", manifestPath, err)
	}

	resolveInside := func(rawName string) (string, string, error) {
		rel, sErr := sanitizeRamdiskRelPath(rawName)
		if sErr != nil || rel == "" {
			if sErr != nil {
				return "", "", sErr
			}
			return "", "", apperr.New(apperr.CodeInvalidPath, "ramdisk 清单条目路径为空。", rawName)
		}
		target := filepath.Join(absRdDir, filepath.FromSlash(rel))
		relCheck, rErr := filepath.Rel(absRdDir, target)
		if rErr != nil || relCheck == "." || !filepath.IsLocal(relCheck) {
			return "", "", apperr.New(apperr.CodeInvalidPath, "ramdisk 清单条目越出解包目录范围。", rawName)
		}
		if _, lErr := os.Lstat(target); lErr == nil {
			if realTarget, eErr := filepath.EvalSymlinks(target); eErr == nil && realRdDir != "" {
				realRel, rrErr := filepath.Rel(realRdDir, realTarget)
				if rrErr != nil || !filepath.IsLocal(realRel) {
					return "", "", apperr.New(apperr.CodeInvalidPath, "ramdisk 清单条目通过符号链接逃逸出目录，已拦截。", rawName)
				}
			}
		}
		return rel, target, nil
	}

	seen := make(map[string]bool)
	entries := make([]CPIOEntry, 0, len(manifest))

	for _, m := range manifest {
		rel, target, pErr := resolveInside(m.Name)
		if pErr != nil {
			return nil, pErr
		}
		switch m.Kind {
		case "symlink":
			entries = append(entries, CPIOEntry{
				Name: rel, Mode: m.Mode, UID: m.UID, GID: m.GID, Ino: m.Ino, Nlink: m.Nlink, Data: []byte(m.LinkTarget),
			})
			seen[rel] = true
		case "special":
			entries = append(entries, CPIOEntry{
				Name: rel, Mode: m.Mode, UID: m.UID, GID: m.GID, Ino: m.Ino, Nlink: m.Nlink, RdevMajor: m.RdevMajor, RdevMinor: m.RdevMinor,
			})
			seen[rel] = true
		case "dir":
			if st, err := os.Lstat(target); err == nil && st.IsDir() {
				entries = append(entries, CPIOEntry{
					Name: rel, Mode: m.Mode, UID: m.UID, GID: m.GID, Ino: m.Ino, Nlink: m.Nlink,
				})
				seen[rel] = true
			}
		case "file":
			if st, err := os.Lstat(target); err == nil {
				if st.Mode()&os.ModeSymlink != 0 {
					return nil, apperr.New(apperr.CodeInvalidPath, "vendor_ramdisk 文件条目为外部符号链接，已拦截。", m.Name)
				}
				if st.Mode().IsRegular() {
					data, rErr := os.ReadFile(target)
					if rErr != nil {
						return nil, apperr.Wrap(apperr.CodeImageRepackFailed, fmt.Sprintf("读取 vendor_ramdisk 文件条目失败：%s", rel), target, rErr)
					}
					entries = append(entries, CPIOEntry{
						Name: rel, Mode: m.Mode, UID: m.UID, GID: m.GID, Ino: m.Ino, Nlink: m.Nlink, Data: data,
					})
					seen[rel] = true
				}
			}
		}
	}

	var added []CPIOEntry
	if _, err := os.Stat(rdDir); err == nil {
		err = filepath.WalkDir(rdDir, func(p string, d fs.DirEntry, walkErr error) error {
			if walkErr != nil {
				return walkErr
			}
			rel, err := filepath.Rel(rdDir, p)
			if err != nil || rel == "." {
				return err
			}
			rel = filepath.ToSlash(rel)
			if seen[rel] {
				return nil
			}
			if d.Type()&os.ModeSymlink != 0 {
				return apperr.New(apperr.CodeInvalidPath, "vendor_ramdisk 目录包含外部符号链接，已拦截。", rel)
			}
			if d.IsDir() {
				added = append(added, CPIOEntry{Name: rel, Mode: cpioModeDir | 0o755})
			} else if d.Type().IsRegular() {
				// Skip backup files created by fstab patcher so .bak files aren't packed into ramdisk.
				if strings.HasSuffix(strings.ToLower(rel), ".bak") {
					return nil
				}
				data, err := os.ReadFile(p)
				if err != nil {
					return err
				}
				mode := uint32(cpioModeReg | 0o644)
				if strings.HasPrefix(rel, "init") || strings.HasPrefix(rel, "sbin/") || strings.HasSuffix(rel, ".sh") {
					mode = cpioModeReg | 0o755
				}
				added = append(added, CPIOEntry{Name: rel, Mode: mode, Data: data})
			}
			return nil
		})
		if err != nil {
			return nil, err
		}
	}
	sort.Slice(added, func(i, j int) bool { return added[i].Name < added[j].Name })
	entries = append(entries, added...)
	return entries, nil
}

// UnpackVendorBootToDir unpacks a v3/v4 vendor_boot.img into outDir, writing
// vendor-boot-meta.json, dtb, bootconfig.txt (v4), and extracted vendor_ramdisk/ tree(s).
func UnpackVendorBootToDir(srcPath, outDir string) (VendorBootUnpackResult, error) {
	pv, err := ParseVendorBootFile(srcPath)
	if err != nil {
		return VendorBootUnpackResult{}, err
	}
	cleanOut := filepath.Clean(outDir)
	if err := os.MkdirAll(cleanOut, 0o755); err != nil {
		return VendorBootUnpackResult{}, apperr.Wrap(apperr.CodeInvalidPath, "无法创建 vendor_boot 解包目录。", cleanOut, err)
	}

	meta := VendorBootMeta{
		SchemaVersion: 1,
		Info:          pv.Info,
		HasDTB:        len(pv.DTB) > 0,
		HasBootconfig: len(pv.Bootconfig) > 0,
	}

	res := VendorBootUnpackResult{
		WorkDir: cleanOut,
		Info:    pv.Info,
	}

	if len(pv.DTB) > 0 {
		dtbPath := filepath.Join(cleanOut, "dtb")
		if err := safepath.WriteFileInRoot(cleanOut, dtbPath, pv.DTB, 0o644); err != nil {
			return VendorBootUnpackResult{}, apperr.Wrap(apperr.CodeImageUnpackFailed, "写入 dtb 文件失败。", dtbPath, err)
		}
		res.DTBPath = dtbPath
	}

	if pv.Info.HeaderVersion == 4 && len(pv.Bootconfig) > 0 {
		bcPath := filepath.Join(cleanOut, VendorBootconfigFileName)
		bcText := bytes.TrimRight(pv.Bootconfig, "\x00")
		if err := safepath.WriteFileInRoot(cleanOut, bcPath, bcText, 0o644); err != nil {
			return VendorBootUnpackResult{}, apperr.Wrap(apperr.CodeImageUnpackFailed, "写入 bootconfig.txt 失败。", bcPath, err)
		}
		res.BootconfigPath = bcPath
	}

	rdRoot := filepath.Join(cleanOut, VendorRamdiskDirName)
	if pv.Info.HeaderVersion == 4 && len(pv.VendorRamdiskTable) > 0 {
		if err := safepath.MkdirAllInRoot(cleanOut, rdRoot, 0o755); err != nil {
			return VendorBootUnpackResult{}, err
		}
		fragsMeta := make([]VendorRamdiskEntryInfo, len(pv.VendorRamdiskTable))
		for i, entry := range pv.VendorRamdiskTable {
			fragData := pv.Fragments[i]
			dirBase := sanitizeFragmentDirName(i, entry.Name)
			rawRel := filepath.ToSlash(filepath.Join(VendorRamdiskDirName, dirBase+".raw"))
			rawFull := filepath.Join(cleanOut, filepath.FromSlash(rawRel))
			if err := safepath.WriteFileInRoot(cleanOut, rawFull, fragData, 0o644); err != nil {
				return VendorBootUnpackResult{}, apperr.Wrap(apperr.CodeImageUnpackFailed, "写入 vendor_ramdisk 原始片段失败。", rawFull, err)
			}
			entry.RawFile = rawRel
			if entries, dErr := DecodeRamdiskEntries(fragData); dErr == nil && len(entries) > 0 {
				fragDirRel := filepath.ToSlash(filepath.Join(VendorRamdiskDirName, dirBase))
				fragManRel := filepath.ToSlash(filepath.Join(VendorRamdiskDirName, dirBase+".manifest.json"))
				cnt, eErr := extractCPIOEntriesToDir(entries, cleanOut, filepath.Join(cleanOut, filepath.FromSlash(fragDirRel)), filepath.Join(cleanOut, filepath.FromSlash(fragManRel)))
				if eErr != nil {
					return VendorBootUnpackResult{}, eErr
				}
				entry.Extracted = true
				entry.ExtractedDir = fragDirRel
				entry.ManifestFile = fragManRel
				entry.EntryCount = cnt
				meta.RamdiskExtracted = true
			}
			fragsMeta[i] = entry
		}
		meta.Fragments = fragsMeta
		meta.Info.RamdiskFragments = fragsMeta
		res.Fragments = fragsMeta
		res.RamdiskDir = rdRoot
	} else if len(pv.VendorRamdisk) > 0 {
		rawFull := filepath.Join(cleanOut, "vendor_ramdisk.raw")
		if err := safepath.WriteFileInRoot(cleanOut, rawFull, pv.VendorRamdisk, 0o644); err != nil {
			return VendorBootUnpackResult{}, apperr.Wrap(apperr.CodeImageUnpackFailed, "写入 vendor_ramdisk.raw 失败。", rawFull, err)
		}
		if entries, dErr := DecodeRamdiskEntries(pv.VendorRamdisk); dErr == nil && len(entries) > 0 {
			manFull := filepath.Join(cleanOut, VendorRamdiskManifestName)
			if _, eErr := extractCPIOEntriesToDir(entries, cleanOut, rdRoot, manFull); eErr != nil {
				return VendorBootUnpackResult{}, eErr
			}
			meta.RamdiskExtracted = true
			res.RamdiskDir = rdRoot
		}
	}

	metaPath := filepath.Join(cleanOut, VendorBootMetaFileName)
	metaBytes, err := json.MarshalIndent(meta, "", "  ")
	if err != nil {
		return VendorBootUnpackResult{}, err
	}
	if err := safepath.WriteFileInRoot(cleanOut, metaPath, metaBytes, 0o644); err != nil {
		return VendorBootUnpackResult{}, err
	}
	res.MetaPath = metaPath
	res.Info = meta.Info
	return res, nil
}

// assembleVendorBootFromDir loads vendor-boot-meta.json, safely resolves every sub-path inside workDir,
// encodes current on-disk ramdisk(s), DTB, and bootconfig, and builds the exact in-memory image bytes.
func assembleVendorBootFromDir(workDir string, opts VendorBootRepackOptions) (*ParsedVendorBoot, VendorBootMeta, []byte, error) {
	cleanWork := filepath.Clean(workDir)
	metaRaw, err := os.ReadFile(filepath.Join(cleanWork, VendorBootMetaFileName))
	if err != nil {
		return nil, VendorBootMeta{}, nil, apperr.Wrap(apperr.CodeContextMissing, "目录中缺少 vendor-boot-meta.json，请选择有效的 vendor_boot 解包目录。", cleanWork, err)
	}
	var meta VendorBootMeta
	if err := json.Unmarshal(metaRaw, &meta); err != nil || meta.SchemaVersion != 1 {
		return nil, VendorBootMeta{}, nil, apperr.Wrap(apperr.CodeConfigParseFailed, "vendor-boot-meta.json 格式无效。", cleanWork, err)
	}

	absWork, err := filepath.Abs(cleanWork)
	if err != nil {
		return nil, VendorBootMeta{}, nil, apperr.Wrap(apperr.CodeInvalidPath, "无法解析 vendor_boot 工作目录路径。", cleanWork, err)
	}
	realWork, _ := filepath.EvalSymlinks(absWork)
	resolveWorkSubpath := func(rawRel string) (string, error) {
		rel, sErr := sanitizeRamdiskRelPath(rawRel)
		if sErr != nil || rel == "" {
			if sErr != nil {
				return "", sErr
			}
			return "", apperr.New(apperr.CodeInvalidPath, "vendor-boot-meta.json 包含空相对路径。", rawRel)
		}
		target := filepath.Join(absWork, filepath.FromSlash(rel))
		relCheck, rErr := filepath.Rel(absWork, target)
		if rErr != nil || relCheck == "." || !filepath.IsLocal(relCheck) {
			return "", apperr.New(apperr.CodeInvalidPath, "vendor-boot-meta.json 中的路径越出解包目录范围，已拦截。", rawRel)
		}
		if st, lErr := os.Lstat(target); lErr == nil {
			if st.Mode()&os.ModeSymlink != 0 {
				return "", apperr.New(apperr.CodeInvalidPath, "vendor-boot-meta.json 指向符号链接，已拦截。", rawRel)
			}
			if realWork != "" {
				if realTarget, eErr := filepath.EvalSymlinks(target); eErr == nil {
					if rr, rrErr := filepath.Rel(realWork, realTarget); rrErr != nil || !filepath.IsLocal(rr) {
						return "", apperr.New(apperr.CodeInvalidPath, "vendor-boot-meta.json 中的路径通过符号链接逃逸，已拦截。", rawRel)
					}
				}
			}
		}
		return target, nil
	}

	readOpt := func(rel string) ([]byte, error) {
		p, rErr := resolveWorkSubpath(rel)
		if rErr != nil {
			return nil, rErr
		}
		data, readErr := os.ReadFile(p)
		if os.IsNotExist(readErr) {
			return nil, nil
		}
		return data, readErr
	}

	dtb, err := readOpt("dtb")
	if err != nil {
		return nil, VendorBootMeta{}, nil, err
	}

	var bootconfig []byte
	if meta.Info.HeaderVersion == 4 {
		if opts.UseBootconfigOverride || opts.BootconfigOverride != "" {
			bootconfig = []byte(opts.BootconfigOverride)
		} else {
			bcFile, bcErr := readOpt(VendorBootconfigFileName)
			if bcErr != nil {
				return nil, VendorBootMeta{}, nil, bcErr
			}
			bootconfig = bcFile
		}
	}

	cmdline := meta.Info.Cmdline
	if opts.ClearCmdline {
		cmdline = ""
	} else if strings.TrimSpace(opts.CmdlineOverride) != "" {
		cmdline = strings.TrimSpace(opts.CmdlineOverride)
	}

	requestedFmt := strings.ToLower(strings.TrimSpace(opts.RamdiskFormat))
	pickFmt := func(origFmt string) string {
		if requestedFmt != "" && requestedFmt != "keep" {
			return requestedFmt
		}
		if origFmt == "" || origFmt == "unknown" {
			return "gzip"
		}
		return origFmt
	}

	pv := &ParsedVendorBoot{
		Info: VendorBootInfo{
			HeaderVersion: meta.Info.HeaderVersion,
			PageSize:      meta.Info.PageSize,
			KernelAddr:    meta.Info.KernelAddr,
			RamdiskAddr:   meta.Info.RamdiskAddr,
			TagsAddr:      meta.Info.TagsAddr,
			Name:          meta.Info.Name,
			Cmdline:       cmdline,
			DTBAddr:       meta.Info.DTBAddr,
		},
		DTB:        dtb,
		Bootconfig: bootconfig,
	}

	if meta.Info.HeaderVersion == 4 && len(meta.Fragments) > 0 {
		pv.VendorRamdiskTable = make([]VendorRamdiskEntryInfo, len(meta.Fragments))
		pv.Fragments = make([][]byte, len(meta.Fragments))
		for i, frag := range meta.Fragments {
			var fragBytes []byte
			if frag.Extracted && frag.ExtractedDir != "" && frag.ManifestFile != "" {
				fragDir, dErr := resolveWorkSubpath(frag.ExtractedDir)
				if dErr != nil {
					return nil, VendorBootMeta{}, nil, dErr
				}
				fragMan, mErr := resolveWorkSubpath(frag.ManifestFile)
				if mErr != nil {
					return nil, VendorBootMeta{}, nil, mErr
				}
				entries, cErr := collectCPIOEntriesFromDir(fragDir, fragMan)
				if cErr != nil {
					return nil, VendorBootMeta{}, nil, cErr
				}
				fragBytes, err = EncodeRamdiskEntries(entries, pickFmt(frag.Format))
				if err != nil {
					return nil, VendorBootMeta{}, nil, err
				}
			} else if frag.RawFile != "" {
				fragBytes, err = readOpt(frag.RawFile)
				if err != nil {
					return nil, VendorBootMeta{}, nil, err
				}
			}
			frag.Size = uint32(len(fragBytes))
			pv.VendorRamdiskTable[i] = frag
			pv.Fragments[i] = fragBytes
		}
	} else {
		if meta.RamdiskExtracted {
			ramDir, dErr := resolveWorkSubpath(VendorRamdiskDirName)
			if dErr != nil {
				return nil, VendorBootMeta{}, nil, dErr
			}
			ramMan, mErr := resolveWorkSubpath(VendorRamdiskManifestName)
			if mErr != nil {
				return nil, VendorBootMeta{}, nil, mErr
			}
			entries, cErr := collectCPIOEntriesFromDir(ramDir, ramMan)
			if cErr != nil {
				return nil, VendorBootMeta{}, nil, cErr
			}
			pv.VendorRamdisk, err = EncodeRamdiskEntries(entries, pickFmt(meta.Info.RamdiskFormat))
			if err != nil {
				return nil, VendorBootMeta{}, nil, err
			}
		} else {
			pv.VendorRamdisk, err = readOpt("vendor_ramdisk.raw")
			if err != nil {
				return nil, VendorBootMeta{}, nil, err
			}
		}
	}

	budgetLimit := opts.MaxPartitionBytes
	if budgetLimit <= 0 {
		budgetLimit = meta.Info.FileSize
	}
	var padSize int64
	if opts.PadToOriginal && budgetLimit > 0 {
		padSize = budgetLimit
	}
	built, err := pv.Build(padSize)
	if err != nil {
		return nil, VendorBootMeta{}, nil, err
	}
	return pv, meta, built, nil
}

// RepackVendorBootFromDir repacks an unpacked vendor_boot v3/v4 directory into outDir,
// syncing edited cmdline, bootconfig, and ramdisk files (including patched fstab.*),
// verifying the result with ParseVendorBootFile and publishing via atomic os.Rename.
func RepackVendorBootFromDir(workDir, outDir string, opts VendorBootRepackOptions) (VendorBootRepackResult, error) {
	cleanOutDir := filepath.Clean(outDir)
	if err := os.MkdirAll(cleanOutDir, 0o755); err != nil {
		return VendorBootRepackResult{}, apperr.Wrap(apperr.CodeImageRepackFailed, "无法创建 vendor_boot 输出目录。", cleanOutDir, err)
	}

	outName := strings.TrimSpace(opts.OutputName)
	if outName == "" {
		outName = "vendor_boot-repacked.img"
	}
	if err := validateSingleOutputFilename(outName); err != nil {
		return VendorBootRepackResult{}, err
	}
	finalPath := filepath.Join(cleanOutDir, outName)

	// Build unpadded first to accurately check real footprint against budgetLimit even when PadToOriginal is set.
	unpaddedOpts := opts
	unpaddedOpts.PadToOriginal = false
	pv, meta, unpaddedBuilt, err := assembleVendorBootFromDir(workDir, unpaddedOpts)
	if err != nil {
		return VendorBootRepackResult{}, err
	}

	budgetLimit := opts.MaxPartitionBytes
	if budgetLimit <= 0 {
		budgetLimit = meta.Info.FileSize
	}
	if opts.BlockOnOverflow && budgetLimit > 0 && int64(len(unpaddedBuilt)) > budgetLimit {
		overflow := int64(len(unpaddedBuilt)) - budgetLimit
		return VendorBootRepackResult{}, apperr.New(
			apperr.CodeBlocked,
			fmt.Sprintf("vendor_boot 打包体积超出分区上限：当前 %d 字节，上限 %d 字节，超出 %d 字节，已拦截打包。", len(unpaddedBuilt), budgetLimit, overflow),
			fmt.Sprintf("current=%d limit=%d overflow=%d", len(unpaddedBuilt), budgetLimit, overflow),
		)
	}

	built := unpaddedBuilt
	var padSize int64
	if opts.PadToOriginal && budgetLimit > 0 && int64(len(unpaddedBuilt)) <= budgetLimit {
		padSize = budgetLimit
		built, err = pv.Build(padSize)
		if err != nil {
			return VendorBootRepackResult{}, err
		}
	}

	tmpFile, err := os.CreateTemp(cleanOutDir, ".vendor-boot-repack-*.tmp")
	if err != nil {
		return VendorBootRepackResult{}, apperr.Wrap(apperr.CodeImageRepackFailed, "无法创建临时 vendor_boot 输出文件。", cleanOutDir, err)
	}
	tmpPath := tmpFile.Name()
	committed := false
	defer func() {
		_ = tmpFile.Close()
		if !committed {
			_ = os.Remove(tmpPath)
		}
	}()
	if _, err := tmpFile.Write(built); err != nil {
		return VendorBootRepackResult{}, apperr.Wrap(apperr.CodeImageRepackFailed, "写入临时 vendor_boot 镜像失败。", tmpPath, err)
	}
	if err := tmpFile.Sync(); err != nil {
		return VendorBootRepackResult{}, apperr.Wrap(apperr.CodeImageRepackFailed, "同步落盘临时 vendor_boot 镜像失败。", tmpPath, err)
	}
	if err := tmpFile.Close(); err != nil {
		return VendorBootRepackResult{}, err
	}

	// Readback verify from written temp file before atomic publish.
	verified, err := ParseVendorBootFile(tmpPath)
	if err != nil {
		return VendorBootRepackResult{}, apperr.Wrap(apperr.CodeImageRepackFailed, "vendor_boot 回打包镜像回读校验失败。", tmpPath, err)
	}

	if err := os.Rename(tmpPath, finalPath); err != nil {
		return VendorBootRepackResult{}, apperr.Wrap(apperr.CodeImageRepackFailed, "原子落盘 vendor_boot 成品镜像失败。", finalPath, err)
	}
	committed = true

	verified.Info.Path = finalPath
	ramdiskTotal := int64(verified.Info.VendorRamdiskSize)
	origBytes := meta.Info.FileSize
	var overflowBytes int64
	var warnings []string
	if budgetLimit > 0 && int64(len(unpaddedBuilt)) > budgetLimit {
		overflowBytes = int64(len(unpaddedBuilt)) - budgetLimit
		warnings = append(warnings, fmt.Sprintf("重打包 vendor_boot 体积（%d 字节，其中 vendor_ramdisk=%d 字节）超出分区预算上限（%d 字节），超出 %d 字节，请精简 ramdisk 后再刷入。",
			len(unpaddedBuilt), ramdiskTotal, budgetLimit, overflowBytes))
	}
	return VendorBootRepackResult{
		ImagePath:          finalPath,
		ImageBytes:         verified.Info.FileSize,
		OriginalImageBytes: origBytes,
		RamdiskTotalBytes:  ramdiskTotal,
		OverflowBytes:      overflowBytes,
		ImageSHA256:        verified.Info.SHA256,
		HeaderVersion:      verified.Info.HeaderVersion,
		Cmdline:            verified.Info.Cmdline,
		Bootconfig:         verified.Info.Bootconfig,
		FragmentCount:      len(verified.VendorRamdiskTable),
		Padded:             padSize > 0,
		Warnings:           warnings,
		ReadbackInfo:       verified.Info,
	}, nil
}

// InspectVendorBootBudget assembles the current on-disk v3/v4 vendor_boot contents in memory
// (CPIO + compression + live DTB + bootconfig + exact page alignment) and checks against
// partition budget limit (overrideLimitBytes if >0, else original image size) (REQ-07).
func InspectVendorBootBudget(workDir string, overrideLimitBytes int64) (VendorBootBudgetReport, error) {
	cleanWork := filepath.Clean(workDir)
	pv, meta, built, err := assembleVendorBootFromDir(cleanWork, VendorBootRepackOptions{PadToOriginal: false})
	if err != nil {
		return VendorBootBudgetReport{}, err
	}

	limit := overrideLimitBytes
	limitSource := "override"
	if limit <= 0 {
		limit = meta.Info.FileSize
		limitSource = "original_image"
	}

	var ramdiskTotal int64
	var frags []VendorRamdiskEntryInfo
	if meta.Info.HeaderVersion == 4 && len(pv.VendorRamdiskTable) > 0 {
		frags = make([]VendorRamdiskEntryInfo, len(pv.VendorRamdiskTable))
		copy(frags, pv.VendorRamdiskTable)
		for _, f := range frags {
			ramdiskTotal += int64(f.Size)
		}
	} else {
		ramdiskTotal = int64(len(pv.VendorRamdisk))
	}

	estimated := int64(len(built))
	var remaining, overflow int64
	overBudget := false
	if limit > 0 {
		if estimated > limit {
			overflow = estimated - limit
			overBudget = true
		} else {
			remaining = limit - estimated
		}
	}

	return VendorBootBudgetReport{
		WorkDir:           cleanWork,
		HeaderVersion:     meta.Info.HeaderVersion,
		PartitionLimit:    limit,
		LimitSource:       limitSource,
		OriginalImageSize: meta.Info.FileSize,
		RamdiskTotalBytes: ramdiskTotal,
		EstimatedBytes:    estimated,
		RemainingBytes:    remaining,
		OverflowBytes:     overflow,
		OverBudget:        overBudget,
		Fragments:         frags,
	}, nil
}
