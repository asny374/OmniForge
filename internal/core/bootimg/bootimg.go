// Package bootimg implements pure-Go Android boot/init_boot image (v0–v4) inspection,
// unpacking, repacking, CPIO ramdisk manipulation, and offline Root injection
// (Magisk / KernelSU / APatch) without any GUI/Wails dependencies.
//
// Original boot/init_boot images are opened strictly read-only.
package bootimg

import (
	"bytes"
	"compress/gzip"
	"crypto/sha1"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"omniforge/internal/core/apperr"
)

const (
	BootMagic           = "ANDROID!"
	AVBFooterMagic      = "AVBf"
	AVBFooterSize       = 64
	V3V4PageSize        = 4096
	V3HeaderSize        = 1580
	V4HeaderSize        = 1584
	V0V1V2BaseHeaderLen = 1632
	V1HeaderSize        = 1648
	V2HeaderSize        = 1660
)

// BootInfo holds parsed read-only metadata for an Android boot.img or init_boot.img (v0–v4).
type BootInfo struct {
	Path               string `json:"path"`
	FileSize           int64  `json:"fileSize"`
	SHA256             string `json:"sha256"`
	SHA1               string `json:"sha1"`
	HeaderVersion      uint32 `json:"headerVersion"`
	HeaderSize         uint32 `json:"headerSize"`
	PageSize           uint32 `json:"pageSize"`
	KernelSize         uint32 `json:"kernelSize"`
	RamdiskSize        uint32 `json:"ramdiskSize"`
	SecondSize         uint32 `json:"secondSize,omitempty"`
	RecoveryDTBOSize   uint32 `json:"recoveryDtboSize,omitempty"`
	DTBSize            uint32 `json:"dtbSize,omitempty"`
	SignatureSize      uint32 `json:"signatureSize,omitempty"`
	OSVersion          string `json:"osVersion"`
	SecurityPatchLevel string `json:"securityPatchLevel"`
	BoardName          string `json:"boardName,omitempty"`
	Cmdline            string `json:"cmdline,omitempty"`
	KernelBanner       string `json:"kernelBanner"`
	RamdiskFormat      string `json:"ramdiskFormat"`
	RamdiskEntryCount  int    `json:"ramdiskEntryCount"`
	HasAVBFooter       bool   `json:"hasAvbFooter"`
	IsInitBootStyle    bool   `json:"isInitBootStyle"`
	RecommendedHint    string `json:"recommendedHint"`
}

// ParsedBoot holds the full structured components of an Android boot/init_boot image in memory
// (boot/init_boot images are typically 8–128 MiB; enforced max 256 MiB to stay well within budget).
type ParsedBoot struct {
	Info               BootInfo
	RawOSVersion       uint32
	KernelAddr         uint32
	RamdiskAddr        uint32
	SecondAddr         uint32
	TagsAddr           uint32
	RecoveryDTBOOffset uint64
	DTBAddr            uint64
	Kernel             []byte
	Ramdisk            []byte
	Second             []byte
	RecoveryDTBO       []byte
	DTB                []byte
	BootSignature      []byte
}

const maxBootImageBytes = 256 << 20 // 256 MiB safety cap

var linuxBannerRe = regexp.MustCompile(`Linux version ([0-9]+\.[0-9]+\.[0-9]+[^\x00\r\n]{0,96})`)

func cString(b []byte) string {
	if idx := bytes.IndexByte(b, 0); idx >= 0 {
		b = b[:idx]
	}
	return string(b)
}

func alignPage(size, page uint32) uint32 {
	if page <= 1 || size == 0 {
		return size
	}
	rem := size % page
	if rem == 0 {
		return size
	}
	return size + (page - rem)
}

func decodeOSVersion(packed uint32) (osVer, patch string) {
	if packed == 0 {
		return "未读到", "未读到"
	}
	verBits := packed >> 11
	patchBits := packed & 0x7FF
	a := (verBits >> 14) & 0x7F
	b := (verBits >> 7) & 0x7F
	c := verBits & 0x7F
	if a > 0 || b > 0 || c > 0 {
		osVer = fmt.Sprintf("%d.%d.%d", a, b, c)
	} else {
		osVer = "未读到"
	}
	y := (patchBits >> 4) + 2000
	m := patchBits & 0x0F
	if m >= 1 && m <= 12 {
		patch = fmt.Sprintf("%04d-%02d", y, m)
	} else {
		patch = "未读到"
	}
	return osVer, patch
}

// DetectCompression identifies common Android ramdisk / kernel compression formats by magic bytes.
func DetectCompression(data []byte) string {
	if len(data) == 0 {
		return "none"
	}
	if len(data) >= 2 && data[0] == 0x1F && data[1] == 0x8B {
		return "gzip"
	}
	if len(data) >= 4 && bytes.Equal(data[:4], []byte{0x04, 0x22, 0x4D, 0x18}) {
		return "lz4_frame"
	}
	if len(data) >= 4 && bytes.Equal(data[:4], []byte{0x02, 0x21, 0x4C, 0x18}) {
		return "lz4_legacy"
	}
	if len(data) >= 4 && bytes.Equal(data[:4], []byte{0x28, 0xB5, 0x2F, 0xFD}) {
		return "zstd"
	}
	if len(data) >= 6 && bytes.Equal(data[:6], []byte{0xFD, 0x37, 0x7A, 0x58, 0x5A, 0x00}) {
		return "xz"
	}
	if len(data) >= 6 && (bytes.Equal(data[:6], []byte("070701")) || bytes.Equal(data[:6], []byte("070702"))) {
		return "cpio_raw"
	}
	return "unknown"
}

// ExtractKernelBanner extracts a Linux version banner from raw or gzip-compressed kernel bytes.
// Returns "未读到" honestly when no banner is found.
func ExtractKernelBanner(kernel []byte) string {
	if len(kernel) == 0 {
		return "未读到"
	}
	if m := linuxBannerRe.FindSubmatch(kernel); len(m) >= 2 {
		return "Linux version " + strings.TrimSpace(string(m[1]))
	}
	// Check for gzipped kernel (either at offset 0 or embedded within first 1 MiB)
	searchLimit := len(kernel)
	if searchLimit > 1<<20 {
		searchLimit = 1 << 20
	}
	idx := bytes.Index(kernel[:searchLimit], []byte{0x1F, 0x8B, 0x08})
	if idx >= 0 {
		if gr, err := gzip.NewReader(bytes.NewReader(kernel[idx:])); err == nil {
			defer gr.Close()
			buf, _ := io.ReadAll(io.LimitReader(gr, 32<<20))
			if m := linuxBannerRe.FindSubmatch(buf); len(m) >= 2 {
				return "Linux version " + strings.TrimSpace(string(m[1]))
			}
		}
	}
	return "未读到"
}

// ParseFile parses an Android boot.img or init_boot.img (v0–v4) strictly read-only.
func ParseFile(path string) (*ParsedBoot, error) {
	cleanPath := filepath.Clean(path)
	st, err := os.Stat(cleanPath)
	if err != nil {
		return nil, apperr.Wrap(apperr.CodeFileNotFound, "无法读取 boot / init_boot 镜像文件。", cleanPath, err)
	}
	if st.IsDir() {
		return nil, apperr.New(apperr.CodeInvalidPath, "目标路径是目录而非 boot / init_boot 镜像文件。", cleanPath)
	}
	if st.Size() < 1632 {
		return nil, apperr.New(apperr.CodeUnsupportedFormat, "文件体积小于 Android Boot 镜像最小头部长度。", cleanPath)
	}
	if st.Size() > maxBootImageBytes {
		return nil, apperr.New(apperr.CodeCorruptedInput, "文件体积超过 256 MiB，不像标准 boot / init_boot 镜像。", cleanPath)
	}
	raw, err := os.ReadFile(cleanPath)
	if err != nil {
		return nil, apperr.Wrap(apperr.CodeCorruptedInput, "读取 boot / init_boot 镜像失败。", cleanPath, err)
	}
	parsed, err := ParseBytes(raw, cleanPath)
	if err != nil {
		return nil, err
	}
	return parsed, nil
}

// ParseBytes parses an Android boot/init_boot image from a byte slice.
func ParseBytes(raw []byte, labelPath string) (*ParsedBoot, error) {
	if len(raw) < 1632 || string(raw[:8]) != BootMagic {
		return nil, apperr.New(apperr.CodeUnsupportedFormat, "未检测到标准 Android Boot 魔数（ANDROID!），请确认选择的是未加密的 boot.img 或 init_boot.img。", labelPath)
	}
	sha256Sum := sha256.Sum256(raw)
	sha1Sum := sha1.Sum(raw)
	hasAVB := len(raw) >= AVBFooterSize && string(raw[len(raw)-AVBFooterSize:len(raw)-AVBFooterSize+4]) == AVBFooterMagic

	headerVersion := binary.LittleEndian.Uint32(raw[40:44])
	pb := &ParsedBoot{
		Info: BootInfo{
			Path:          labelPath,
			FileSize:      int64(len(raw)),
			SHA256:        hex.EncodeToString(sha256Sum[:]),
			SHA1:          hex.EncodeToString(sha1Sum[:]),
			HeaderVersion: headerVersion,
			HasAVBFooter:  hasAVB,
		},
	}

	sliceSection := func(off, sz uint32, name string) ([]byte, error) {
		if sz == 0 {
			return nil, nil
		}
		if uint64(off)+uint64(sz) > uint64(len(raw)) {
			return nil, apperr.New(apperr.CodeCorruptedInput, fmt.Sprintf("boot 镜像 %s 段越界（镜像可能已截断）。", name), fmt.Sprintf("off=%d sz=%d total=%d", off, sz, len(raw)))
		}
		out := make([]byte, sz)
		copy(out, raw[off:off+sz])
		return out, nil
	}

	switch headerVersion {
	case 0, 1, 2:
		pb.Info.KernelSize = binary.LittleEndian.Uint32(raw[8:12])
		pb.KernelAddr = binary.LittleEndian.Uint32(raw[12:16])
		pb.Info.RamdiskSize = binary.LittleEndian.Uint32(raw[16:20])
		pb.RamdiskAddr = binary.LittleEndian.Uint32(raw[20:24])
		pb.Info.SecondSize = binary.LittleEndian.Uint32(raw[24:28])
		pb.SecondAddr = binary.LittleEndian.Uint32(raw[28:32])
		pb.TagsAddr = binary.LittleEndian.Uint32(raw[32:36])
		pb.Info.PageSize = binary.LittleEndian.Uint32(raw[36:40])
		if pb.Info.PageSize < 2048 || pb.Info.PageSize > 65536 || (pb.Info.PageSize&(pb.Info.PageSize-1)) != 0 {
			return nil, apperr.New(apperr.CodeCorruptedInput, fmt.Sprintf("无效的 boot 页大小：%d", pb.Info.PageSize), labelPath)
		}
		pb.RawOSVersion = binary.LittleEndian.Uint32(raw[44:48])
		pb.Info.OSVersion, pb.Info.SecurityPatchLevel = decodeOSVersion(pb.RawOSVersion)
		pb.Info.BoardName = strings.TrimSpace(cString(raw[48:64]))
		cmd1 := cString(raw[64:576])
		cmd2 := cString(raw[608:1632])
		pb.Info.Cmdline = strings.TrimSpace(cmd1 + cmd2)
		pb.Info.HeaderSize = V0V1V2BaseHeaderLen
		if headerVersion >= 1 && len(raw) >= V1HeaderSize {
			pb.Info.RecoveryDTBOSize = binary.LittleEndian.Uint32(raw[1632:1636])
			pb.RecoveryDTBOOffset = binary.LittleEndian.Uint64(raw[1636:1644])
			pb.Info.HeaderSize = binary.LittleEndian.Uint32(raw[1644:1648])
		}
		if headerVersion >= 2 && len(raw) >= V2HeaderSize {
			pb.Info.DTBSize = binary.LittleEndian.Uint32(raw[1648:1652])
			pb.DTBAddr = binary.LittleEndian.Uint64(raw[1652:1660])
		}

		page := pb.Info.PageSize
		cur := page
		var err error
		if pb.Kernel, err = sliceSection(cur, pb.Info.KernelSize, "kernel"); err != nil {
			return nil, err
		}
		cur += alignPage(pb.Info.KernelSize, page)
		if pb.Ramdisk, err = sliceSection(cur, pb.Info.RamdiskSize, "ramdisk"); err != nil {
			return nil, err
		}
		cur += alignPage(pb.Info.RamdiskSize, page)
		if pb.Second, err = sliceSection(cur, pb.Info.SecondSize, "second"); err != nil {
			return nil, err
		}
		cur += alignPage(pb.Info.SecondSize, page)
		if headerVersion >= 1 && pb.Info.RecoveryDTBOSize > 0 {
			if pb.RecoveryDTBO, err = sliceSection(cur, pb.Info.RecoveryDTBOSize, "recovery_dtbo"); err != nil {
				return nil, err
			}
			cur += alignPage(pb.Info.RecoveryDTBOSize, page)
		}
		if headerVersion >= 2 && pb.Info.DTBSize > 0 {
			if pb.DTB, err = sliceSection(cur, pb.Info.DTBSize, "dtb"); err != nil {
				return nil, err
			}
		}

	case 3, 4:
		pb.Info.PageSize = V3V4PageSize
		pb.Info.KernelSize = binary.LittleEndian.Uint32(raw[8:12])
		pb.Info.RamdiskSize = binary.LittleEndian.Uint32(raw[12:16])
		pb.RawOSVersion = binary.LittleEndian.Uint32(raw[16:20])
		pb.Info.OSVersion, pb.Info.SecurityPatchLevel = decodeOSVersion(pb.RawOSVersion)
		pb.Info.HeaderSize = binary.LittleEndian.Uint32(raw[20:24])
		pb.Info.Cmdline = strings.TrimSpace(cString(raw[44:1580]))
		if headerVersion == 4 {
			pb.Info.SignatureSize = binary.LittleEndian.Uint32(raw[1580:1584])
		}

		cur := uint32(V3V4PageSize)
		var err error
		if pb.Kernel, err = sliceSection(cur, pb.Info.KernelSize, "kernel"); err != nil {
			return nil, err
		}
		cur += alignPage(pb.Info.KernelSize, V3V4PageSize)
		if pb.Ramdisk, err = sliceSection(cur, pb.Info.RamdiskSize, "ramdisk"); err != nil {
			return nil, err
		}
		cur += alignPage(pb.Info.RamdiskSize, V3V4PageSize)
		if headerVersion == 4 && pb.Info.SignatureSize > 0 {
			if pb.BootSignature, err = sliceSection(cur, pb.Info.SignatureSize, "boot_signature"); err != nil {
				return nil, err
			}
		}

	default:
		return nil, apperr.New(apperr.CodeUnsupportedFormat, fmt.Sprintf("不支持的 Android Boot 头部版本：v%d（仅支持 v0–v4）。", headerVersion), labelPath)
	}

	pb.Info.KernelBanner = ExtractKernelBanner(pb.Kernel)
	pb.Info.RamdiskFormat = DetectCompression(pb.Ramdisk)
	if len(pb.Ramdisk) > 0 {
		if entries, err := DecodeRamdiskEntries(pb.Ramdisk); err == nil {
			pb.Info.RamdiskEntryCount = len(entries)
		}
	}
	pb.Info.IsInitBootStyle = (pb.Info.KernelSize == 0 && pb.Info.RamdiskSize > 0)
	pb.Info.RecommendedHint = buildRecommendationHint(pb.Info)
	return pb, nil
}

func buildRecommendationHint(info BootInfo) string {
	if info.IsInitBootStyle {
		return "检测到无内核仅 Ramdisk 结构（典型 Android 13+ init_boot.img），适合 Magisk 注入；KernelSU/APatch 内核修补请改选 boot.img。"
	}
	if info.KernelSize > 0 && info.RamdiskSize == 0 {
		return "检测到纯内核无 Ramdisk 结构（典型 Android 13+ GKI boot.img），适合 KernelSU GKI 内核替换或 APatch 内核修补；Magisk 请改选 init_boot.img。"
	}
	if info.KernelSize > 0 && info.RamdiskSize > 0 {
		return "检测到完整内核 + Ramdisk 结构，支持 Magisk、KernelSU 与 APatch 三种离线注入方式。"
	}
	return "未同时检测到有效内核或 Ramdisk，请核对输入镜像。"
}

// Build serializes ParsedBoot back into a valid Android boot/init_boot v0–v4 binary.
// If padToSize > 0 and built payload is smaller, it zero-pads to padToSize (original partition size).
// If padToSize > 0 and built payload exceeds padToSize, returns OF-4001 to prevent partition overflow.
func (pb *ParsedBoot) Build(padToSize int64) ([]byte, error) {
	var buf bytes.Buffer
	page := pb.Info.PageSize
	if pb.Info.HeaderVersion >= 3 {
		page = V3V4PageSize
	} else {
		if page == 0 {
			page = 4096
		}
		if page < 2048 || page > 65536 || (page&(page-1)) != 0 {
			return nil, apperr.New(apperr.CodeCorruptedInput, fmt.Sprintf("无效的 boot 页大小：%d（v0–v2 需为 2048–65536 的 2 的幂）。", page), "")
		}
	}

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

	hdr := make([]byte, page)
	copy(hdr[0:8], []byte(BootMagic))

	switch pb.Info.HeaderVersion {
	case 0, 1, 2:
		binary.LittleEndian.PutUint32(hdr[8:12], uint32(len(pb.Kernel)))
		binary.LittleEndian.PutUint32(hdr[12:16], pb.KernelAddr)
		binary.LittleEndian.PutUint32(hdr[16:20], uint32(len(pb.Ramdisk)))
		binary.LittleEndian.PutUint32(hdr[20:24], pb.RamdiskAddr)
		binary.LittleEndian.PutUint32(hdr[24:28], uint32(len(pb.Second)))
		binary.LittleEndian.PutUint32(hdr[28:32], pb.SecondAddr)
		binary.LittleEndian.PutUint32(hdr[32:36], pb.TagsAddr)
		binary.LittleEndian.PutUint32(hdr[36:40], page)
		binary.LittleEndian.PutUint32(hdr[40:44], pb.Info.HeaderVersion)
		binary.LittleEndian.PutUint32(hdr[44:48], pb.RawOSVersion)
		copy(hdr[48:64], []byte(pb.Info.BoardName))

		cmd := []byte(pb.Info.Cmdline)
		if len(cmd) > 511 {
			copy(hdr[64:575], cmd[:511])
			extra := cmd[511:]
			if len(extra) > 1023 {
				extra = extra[:1023]
			}
			copy(hdr[608:608+len(extra)], extra)
		} else {
			copy(hdr[64:64+len(cmd)], cmd)
		}

		// Compute AOSP v0–v2 boot image ID (SHA-1 of sections + their 4-byte LE sizes).
		idHash := sha1.New()
		addIDPart := func(part []byte) {
			_, _ = idHash.Write(part)
			var sz [4]byte
			binary.LittleEndian.PutUint32(sz[:], uint32(len(part)))
			_, _ = idHash.Write(sz[:])
		}
		addIDPart(pb.Kernel)
		addIDPart(pb.Ramdisk)
		addIDPart(pb.Second)
		if pb.Info.HeaderVersion >= 1 {
			addIDPart(pb.RecoveryDTBO)
		}
		if pb.Info.HeaderVersion >= 2 {
			addIDPart(pb.DTB)
		}
		copy(hdr[576:596], idHash.Sum(nil))

		if pb.Info.HeaderVersion >= 1 {
			binary.LittleEndian.PutUint32(hdr[1632:1636], uint32(len(pb.RecoveryDTBO)))
			var dtboOff uint64
			if len(pb.RecoveryDTBO) > 0 {
				dtboOff = uint64(page) +
					uint64(alignPage(uint32(len(pb.Kernel)), page)) +
					uint64(alignPage(uint32(len(pb.Ramdisk)), page)) +
					uint64(alignPage(uint32(len(pb.Second)), page))
			}
			binary.LittleEndian.PutUint64(hdr[1636:1644], dtboOff)
			hSize := uint32(V1HeaderSize)
			if pb.Info.HeaderVersion >= 2 {
				hSize = V2HeaderSize
			}
			binary.LittleEndian.PutUint32(hdr[1644:1648], hSize)
		}
		if pb.Info.HeaderVersion >= 2 {
			binary.LittleEndian.PutUint32(hdr[1648:1652], uint32(len(pb.DTB)))
			binary.LittleEndian.PutUint64(hdr[1652:1660], pb.DTBAddr)
		}

		_, _ = buf.Write(hdr)
		writePadded(pb.Kernel)
		writePadded(pb.Ramdisk)
		writePadded(pb.Second)
		if pb.Info.HeaderVersion >= 1 {
			writePadded(pb.RecoveryDTBO)
		}
		if pb.Info.HeaderVersion >= 2 {
			writePadded(pb.DTB)
		}

	case 3, 4:
		binary.LittleEndian.PutUint32(hdr[8:12], uint32(len(pb.Kernel)))
		binary.LittleEndian.PutUint32(hdr[12:16], uint32(len(pb.Ramdisk)))
		binary.LittleEndian.PutUint32(hdr[16:20], pb.RawOSVersion)
		hSize := uint32(V3HeaderSize)
		if pb.Info.HeaderVersion == 4 {
			hSize = V4HeaderSize
		}
		binary.LittleEndian.PutUint32(hdr[20:24], hSize)
		binary.LittleEndian.PutUint32(hdr[40:44], pb.Info.HeaderVersion)
		cmd := []byte(pb.Info.Cmdline)
		if len(cmd) > 1535 {
			cmd = cmd[:1535]
		}
		copy(hdr[44:44+len(cmd)], cmd)
		if pb.Info.HeaderVersion == 4 {
			binary.LittleEndian.PutUint32(hdr[1580:1584], uint32(len(pb.BootSignature)))
		}
		_, _ = buf.Write(hdr)
		writePadded(pb.Kernel)
		writePadded(pb.Ramdisk)
		if pb.Info.HeaderVersion == 4 {
			writePadded(pb.BootSignature)
		}

	default:
		return nil, apperr.New(apperr.CodeUnsupportedFormat, fmt.Sprintf("不支持重打包 v%d Boot 镜像。", pb.Info.HeaderVersion), "")
	}

	out := buf.Bytes()
	if padToSize > 0 {
		if int64(len(out)) > padToSize {
			return nil, apperr.New(
				apperr.CodeBlocked,
				fmt.Sprintf("修补后的镜像有效体积（%d 字节）超出原镜像分区容量（%d 字节），已拦截防止越界刷写。", len(out), padToSize),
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
