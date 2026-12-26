package bootimg

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"omniforge/internal/core/apperr"
)

const (
	BootMetaFileName       = "boot-meta.json"
	RamdiskManifestName    = "ramdisk-manifest.json"
	RamdiskExtractedDir    = "ramdisk"
	cpioModeSymlink uint32 = 0o120000
	cpioModeType    uint32 = 0o170000
)

// UnpackedBootMeta is saved inside an unpacked boot/init_boot directory so repacking
// restores exact header geometry, addresses, OS version, and cmdline losslessly.
type UnpackedBootMeta struct {
	SchemaVersion      int      `json:"schemaVersion"`
	SourcePath         string   `json:"sourcePath"`
	SourceSHA256       string   `json:"sourceSha256"`
	OriginalFileSize   int64    `json:"originalFileSize"`
	HeaderVersion      uint32   `json:"headerVersion"`
	PageSize           uint32   `json:"pageSize"`
	RawOSVersion       uint32   `json:"rawOsVersion"`
	OSVersion          string   `json:"osVersion"`
	SecurityPatchLevel string   `json:"securityPatchLevel"`
	BoardName          string   `json:"boardName,omitempty"`
	Cmdline            string   `json:"cmdline,omitempty"`
	KernelAddr         uint32   `json:"kernelAddr,omitempty"`
	RamdiskAddr        uint32   `json:"ramdiskAddr,omitempty"`
	SecondAddr         uint32   `json:"secondAddr,omitempty"`
	TagsAddr           uint32   `json:"tagsAddr,omitempty"`
	RecoveryDTBOOffset uint64   `json:"recoveryDtboOffset,omitempty"`
	DTBAddr            uint64   `json:"dtbAddr,omitempty"`
	RamdiskFormat      string   `json:"ramdiskFormat"`
	RamdiskExtracted   bool     `json:"ramdiskExtracted"`
	RamdiskEntryCount  int      `json:"ramdiskEntryCount"`
	HasKernel          bool     `json:"hasKernel"`
	HasRamdisk         bool     `json:"hasRamdisk"`
	HasSecond          bool     `json:"hasSecond"`
	HasRecoveryDTBO    bool     `json:"hasRecoveryDtbo"`
	HasDTB             bool     `json:"hasDtb"`
	HasBootSignature   bool     `json:"hasBootSignature"`
	HasAVBFooter       bool     `json:"hasAvbFooter"`
	KernelBanner       string            `json:"kernelBanner"`
	Components         []string          `json:"components"`
	ComponentSHA256    map[string]string `json:"componentSha256,omitempty"`
}

// RamdiskManifestEntry preserves POSIX permissions, UID/GID, symlinks, and non-file nodes
// that Windows NTFS cannot represent natively.
type RamdiskManifestEntry struct {
	Name       string `json:"name"`
	Kind       string `json:"kind"` // "dir" | "file" | "symlink" | "special"
	Mode       uint32 `json:"mode"`
	UID        uint32 `json:"uid"`
	GID        uint32 `json:"gid"`
	Ino        uint32 `json:"ino,omitempty"`
	Nlink      uint32 `json:"nlink,omitempty"`
	RdevMajor  uint32 `json:"rdevMajor,omitempty"`
	RdevMinor  uint32 `json:"rdevMinor,omitempty"`
	LinkTarget string `json:"linkTarget,omitempty"`
}

// UnpackDirResult summarizes an unpacked boot/init_boot directory.
type UnpackDirResult struct {
	WorkDir    string           `json:"workDir"`
	RamdiskDir string           `json:"ramdiskDir,omitempty"`
	Meta       UnpackedBootMeta `json:"meta"`
}

// RepackDirRequest configures repacking an unpacked boot/init_boot directory.
type RepackDirRequest struct {
	WorkDir          string `json:"workDir"`
	OutputPath       string `json:"outputPath"`
	CmdlineOverride  string `json:"cmdlineOverride"`  // Empty keeps meta.Cmdline unless ClearCmdline is true
	ClearCmdline     bool   `json:"clearCmdline"`
	RamdiskFormat    string `json:"ramdiskFormat"`    // "", "keep", "gzip", "lz4_legacy", "lz4_frame", "cpio_raw"
	PadToOriginal    bool   `json:"padToOriginal"`    // Pad output to original partition size (blocks overflow via P4)
}

// RepackDirResult summarizes a repacked boot/init_boot image verified by readback.
type RepackDirResult struct {
	ImagePath      string   `json:"imagePath"`
	ImageBytes     int64    `json:"imageBytes"`
	ImageSHA256    string   `json:"imageSha256"`
	HeaderVersion  uint32   `json:"headerVersion"`
	RamdiskFormat  string   `json:"ramdiskFormat"`
	RamdiskEntries int      `json:"ramdiskEntries"`
	Cmdline        string   `json:"cmdline"`
	Padded         bool     `json:"padded"`
	Warnings       []string `json:"warnings,omitempty"`
	ReadbackInfo   BootInfo `json:"readbackInfo"`
}

func sanitizeRamdiskRelPath(raw string) (string, error) {
	s := strings.TrimSpace(raw)
	if s == "" || s == "." || s == "/" || s == "./" {
		return "", nil
	}
	if strings.ContainsRune(s, 0) || strings.ContainsAny(s, `\:<>|?*"`) {
		return "", apperr.New(apperr.CodeInvalidPath, "Ramdisk 条目包含非法路径字符或盘符前缀。", raw)
	}
	for strings.HasPrefix(s, "./") {
		s = strings.TrimPrefix(s, "./")
	}
	s = strings.Trim(s, "/")
	if s == "" || s == "." {
		return "", nil
	}
	for _, seg := range strings.Split(s, "/") {
		if seg == "" || seg == "." || seg == ".." {
			return "", apperr.New(apperr.CodeInvalidPath, "Ramdisk 条目包含越界路径段。", raw)
		}
		if isWindowsReservedName(seg) {
			return "", apperr.New(apperr.CodeInvalidPath, "Ramdisk 条目包含 Windows 保留设备名。", raw)
		}
	}
	native := filepath.Clean(filepath.FromSlash(s))
	if !filepath.IsLocal(native) || filepath.VolumeName(native) != "" || filepath.IsAbs(native) {
		return "", apperr.New(apperr.CodeInvalidPath, "Ramdisk 条目路径不是合法的局部相对路径。", raw)
	}
	return filepath.ToSlash(native), nil
}

// UnpackToDir unpacks an Android boot.img or init_boot.img (v0–v4) into outputDir,
// preserving header metadata, raw sections, and an editable ramdisk/ tree + manifest.
func UnpackToDir(imagePath, outputDir string) (UnpackDirResult, error) {
	pb, err := ParseFile(imagePath)
	if err != nil {
		return UnpackDirResult{}, err
	}
	cleanOut := filepath.Clean(outputDir)
	if err := os.MkdirAll(cleanOut, 0o755); err != nil {
		return UnpackDirResult{}, apperr.Wrap(apperr.CodeInvalidPath, "无法创建 Boot 解包目录。", cleanOut, err)
	}

	meta := UnpackedBootMeta{
		SchemaVersion:      1,
		SourcePath:         pb.Info.Path,
		SourceSHA256:       pb.Info.SHA256,
		OriginalFileSize:   pb.Info.FileSize,
		HeaderVersion:      pb.Info.HeaderVersion,
		PageSize:           pb.Info.PageSize,
		RawOSVersion:       pb.RawOSVersion,
		OSVersion:          pb.Info.OSVersion,
		SecurityPatchLevel: pb.Info.SecurityPatchLevel,
		BoardName:          pb.Info.BoardName,
		Cmdline:            pb.Info.Cmdline,
		KernelAddr:         pb.KernelAddr,
		RamdiskAddr:        pb.RamdiskAddr,
		SecondAddr:         pb.SecondAddr,
		TagsAddr:           pb.TagsAddr,
		RecoveryDTBOOffset: pb.RecoveryDTBOOffset,
		DTBAddr:            pb.DTBAddr,
		RamdiskFormat:      pb.Info.RamdiskFormat,
		RamdiskEntryCount:  pb.Info.RamdiskEntryCount,
		HasKernel:          len(pb.Kernel) > 0,
		HasRamdisk:         len(pb.Ramdisk) > 0,
		HasSecond:          len(pb.Second) > 0,
		HasRecoveryDTBO:    len(pb.RecoveryDTBO) > 0,
		HasDTB:             len(pb.DTB) > 0,
		HasBootSignature:   len(pb.BootSignature) > 0,
		HasAVBFooter:       pb.Info.HasAVBFooter,
		KernelBanner:       pb.Info.KernelBanner,
		Components:         []string{},
		ComponentSHA256:    map[string]string{},
	}

	writePart := func(name string, data []byte) error {
		if len(data) == 0 {
			return nil
		}
		if err := os.WriteFile(filepath.Join(cleanOut, name), data, 0o644); err != nil {
			return apperr.Wrap(apperr.CodeImageUnpackFailed, "写入 Boot 分段文件失败。", name, err)
		}
		sum := sha256.Sum256(data)
		meta.Components = append(meta.Components, name)
		meta.ComponentSHA256[name] = hex.EncodeToString(sum[:])
		return nil
	}

	if err := writePart("kernel", pb.Kernel); err != nil {
		return UnpackDirResult{}, err
	}
	if err := writePart("ramdisk.raw", pb.Ramdisk); err != nil {
		return UnpackDirResult{}, err
	}
	if err := writePart("second", pb.Second); err != nil {
		return UnpackDirResult{}, err
	}
	if err := writePart("recovery_dtbo", pb.RecoveryDTBO); err != nil {
		return UnpackDirResult{}, err
	}
	if err := writePart("dtb", pb.DTB); err != nil {
		return UnpackDirResult{}, err
	}
	if err := writePart("boot_signature", pb.BootSignature); err != nil {
		return UnpackDirResult{}, err
	}

	ramdiskDir := ""
	if len(pb.Ramdisk) > 0 {
		entries, decErr := DecodeRamdiskEntries(pb.Ramdisk)
		if decErr == nil && len(entries) > 0 {
			rdDir := filepath.Join(cleanOut, RamdiskExtractedDir)
			if err := os.MkdirAll(rdDir, 0o755); err != nil {
				return UnpackDirResult{}, err
			}
			manifest := make([]RamdiskManifestEntry, 0, len(entries))
			cleanRdDir := filepath.Clean(rdDir)
			for _, e := range entries {
				rel, sErr := sanitizeRamdiskRelPath(e.Name)
				if sErr != nil {
					return UnpackDirResult{}, sErr
				}
				if rel == "" {
					continue
				}
				ftype := e.Mode & cpioModeType
				targetPath := filepath.Join(cleanRdDir, filepath.FromSlash(rel))
				if relCheck, rErr := filepath.Rel(cleanRdDir, targetPath); rErr != nil || !filepath.IsLocal(relCheck) {
					return UnpackDirResult{}, apperr.New(apperr.CodeInvalidPath, "Ramdisk 条目目标路径越出解包目录。", e.Name)
				}
				switch ftype {
				case cpioModeDir:
					if err := os.MkdirAll(targetPath, 0o755); err != nil {
						return UnpackDirResult{}, err
					}
					manifest = append(manifest, RamdiskManifestEntry{
						Name: rel, Kind: "dir", Mode: e.Mode, UID: e.UID, GID: e.GID, Ino: e.Ino, Nlink: e.Nlink,
					})
				case cpioModeReg:
					if err := os.MkdirAll(filepath.Dir(targetPath), 0o755); err != nil {
						return UnpackDirResult{}, err
					}
					if err := os.WriteFile(targetPath, e.Data, 0o644); err != nil {
						return UnpackDirResult{}, err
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
				return UnpackDirResult{}, err
			}
			if err := os.WriteFile(filepath.Join(cleanOut, RamdiskManifestName), mBytes, 0o644); err != nil {
				return UnpackDirResult{}, err
			}
			meta.RamdiskExtracted = true
			meta.RamdiskEntryCount = len(manifest)
			ramdiskDir = rdDir
		}
	}

	metaBytes, err := json.MarshalIndent(meta, "", "  ")
	if err != nil {
		return UnpackDirResult{}, err
	}
	if err := os.WriteFile(filepath.Join(cleanOut, BootMetaFileName), metaBytes, 0o644); err != nil {
		return UnpackDirResult{}, err
	}
	return UnpackDirResult{WorkDir: cleanOut, RamdiskDir: ramdiskDir, Meta: meta}, nil
}

// ReadUnpackedMeta loads boot-meta.json from an unpacked boot directory.
func ReadUnpackedMeta(workDir string) (UnpackedBootMeta, error) {
	raw, err := os.ReadFile(filepath.Join(filepath.Clean(workDir), BootMetaFileName))
	if err != nil {
		return UnpackedBootMeta{}, apperr.Wrap(apperr.CodeContextMissing, "目录中缺少 boot-meta.json，请选择有效的 Boot 解包目录。", workDir, err)
	}
	var meta UnpackedBootMeta
	if err := json.Unmarshal(raw, &meta); err != nil || meta.SchemaVersion != 1 {
		return UnpackedBootMeta{}, apperr.Wrap(apperr.CodeConfigParseFailed, "boot-meta.json 格式无效。", workDir, err)
	}
	return meta, nil
}

// RepackFromDir rebuilds a valid Android boot/init_boot image from an unpacked directory,
// syncing edited/added/deleted files in ramdisk/ and verifying the final image via ParseBytes.
func RepackFromDir(req RepackDirRequest) (RepackDirResult, error) {
	workDir := filepath.Clean(req.WorkDir)
	meta, err := ReadUnpackedMeta(workDir)
	if err != nil {
		return RepackDirResult{}, err
	}
	if strings.TrimSpace(req.OutputPath) == "" {
		return RepackDirResult{}, apperr.New(apperr.CodeInvalidPath, "请指定 Boot 回打包输出路径。", "")
	}

	readOpt := func(name string) ([]byte, error) {
		p := filepath.Join(workDir, name)
		data, err := os.ReadFile(p)
		if os.IsNotExist(err) {
			return nil, nil
		}
		return data, err
	}

	kernel, err := readOpt("kernel")
	if err != nil {
		return RepackDirResult{}, err
	}
	second, err := readOpt("second")
	if err != nil {
		return RepackDirResult{}, err
	}
	recDTBO, err := readOpt("recovery_dtbo")
	if err != nil {
		return RepackDirResult{}, err
	}
	dtb, err := readOpt("dtb")
	if err != nil {
		return RepackDirResult{}, err
	}
	bootSig, err := readOpt("boot_signature")
	if err != nil {
		return RepackDirResult{}, err
	}

	targetFmt := strings.ToLower(strings.TrimSpace(req.RamdiskFormat))
	if targetFmt == "" || targetFmt == "keep" {
		targetFmt = meta.RamdiskFormat
	}

	var ramdisk []byte
	ramdiskEntriesCount := 0
	if meta.RamdiskExtracted {
		entries, err := collectRamdiskEntriesFromDir(workDir)
		if err != nil {
			return RepackDirResult{}, err
		}
		ramdiskEntriesCount = len(entries)
		ramdisk, err = EncodeRamdiskEntries(entries, targetFmt)
		if err != nil {
			return RepackDirResult{}, err
		}
	} else {
		ramdisk, err = readOpt("ramdisk.raw")
		if err != nil {
			return RepackDirResult{}, err
		}
		ramdiskEntriesCount = meta.RamdiskEntryCount
	}

	cmdline := meta.Cmdline
	if req.ClearCmdline {
		cmdline = ""
	} else if strings.TrimSpace(req.CmdlineOverride) != "" {
		cmdline = strings.TrimSpace(req.CmdlineOverride)
	}

	var warnings []string
	if meta.HeaderVersion == 4 && len(bootSig) > 0 {
		origRamdiskRaw, _ := readOpt("ramdisk.raw")
		componentChanged := func(name string, data []byte, hadOrig bool) bool {
			if hadOrig != (len(data) > 0) {
				return true
			}
			if len(data) == 0 {
				return false
			}
			if wantHash, ok := meta.ComponentSHA256[name]; ok && wantHash != "" {
				got := sha256.Sum256(data)
				return !strings.EqualFold(hex.EncodeToString(got[:]), wantHash)
			}
			return false
		}
		modified := cmdline != meta.Cmdline ||
			targetFmt != meta.RamdiskFormat ||
			!bytes.Equal(ramdisk, origRamdiskRaw) ||
			componentChanged("kernel", kernel, meta.HasKernel) ||
			componentChanged("second", second, meta.HasSecond) ||
			componentChanged("recovery_dtbo", recDTBO, meta.HasRecoveryDTBO) ||
			componentChanged("dtb", dtb, meta.HasDTB)
		if modified {
			bootSig = nil
			warnings = append(warnings, "已清除原 v4 boot_signature（镜像内容或启动参数已变更，原签名不再有效）。")
		}
	}

	pb := &ParsedBoot{
		Info: BootInfo{
			HeaderVersion: meta.HeaderVersion,
			PageSize:      meta.PageSize,
			BoardName:     meta.BoardName,
			Cmdline:       cmdline,
		},
		RawOSVersion:       meta.RawOSVersion,
		KernelAddr:         meta.KernelAddr,
		RamdiskAddr:        meta.RamdiskAddr,
		SecondAddr:         meta.SecondAddr,
		TagsAddr:           meta.TagsAddr,
		RecoveryDTBOOffset: meta.RecoveryDTBOOffset,
		DTBAddr:            meta.DTBAddr,
		Kernel:             kernel,
		Ramdisk:            ramdisk,
		Second:             second,
		RecoveryDTBO:       recDTBO,
		DTB:                dtb,
		BootSignature:      bootSig,
	}

	var padSize int64
	if req.PadToOriginal && meta.OriginalFileSize > 0 {
		padSize = meta.OriginalFileSize
	}
	built, err := pb.Build(padSize)
	if err != nil {
		return RepackDirResult{}, err
	}

	// Readback verification before publishing.
	verified, err := ParseBytes(built, req.OutputPath)
	if err != nil {
		return RepackDirResult{}, apperr.Wrap(apperr.CodeImageRepackFailed, "Boot 回打包镜像回读校验失败。", req.OutputPath, err)
	}

	cleanOut := filepath.Clean(req.OutputPath)
	if err := os.MkdirAll(filepath.Dir(cleanOut), 0o755); err != nil {
		return RepackDirResult{}, err
	}
	if err := os.WriteFile(cleanOut, built, 0o644); err != nil {
		return RepackDirResult{}, apperr.Wrap(apperr.CodeImageRepackFailed, "写入 Boot 成品镜像失败。", cleanOut, err)
	}
	sum := sha256.Sum256(built)
	return RepackDirResult{
		ImagePath:      cleanOut,
		ImageBytes:     int64(len(built)),
		ImageSHA256:    hex.EncodeToString(sum[:]),
		HeaderVersion:  verified.Info.HeaderVersion,
		RamdiskFormat:  verified.Info.RamdiskFormat,
		RamdiskEntries: ramdiskEntriesCount,
		Cmdline:        verified.Info.Cmdline,
		Padded:         padSize > 0,
		Warnings:       warnings,
		ReadbackInfo:   verified.Info,
	}, nil
}

func collectRamdiskEntriesFromDir(workDir string) ([]CPIOEntry, error) {
	rdDir := filepath.Clean(filepath.Join(workDir, RamdiskExtractedDir))
	absRdDir, err := filepath.Abs(rdDir)
	if err != nil {
		return nil, apperr.Wrap(apperr.CodeInvalidPath, "无法解析 ramdisk 目录路径。", rdDir, err)
	}
	realRdDir, _ := filepath.EvalSymlinks(absRdDir)

	manifestRaw, err := os.ReadFile(filepath.Join(workDir, RamdiskManifestName))
	if err != nil {
		return nil, apperr.Wrap(apperr.CodeContextMissing, "缺少 ramdisk-manifest.json 权限清单。", workDir, err)
	}
	var manifest []RamdiskManifestEntry
	if err := json.Unmarshal(manifestRaw, &manifest); err != nil {
		return nil, apperr.Wrap(apperr.CodeConfigParseFailed, "ramdisk-manifest.json 格式无效。", workDir, err)
	}

	resolveInsideRamdisk := func(rawName string) (string, string, error) {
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

	// 1. Keep manifest entries in original order if still present (or symlink/special).
	for _, m := range manifest {
		rel, target, pErr := resolveInsideRamdisk(m.Name)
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
			st, err := os.Lstat(target)
			if err == nil && st.IsDir() {
				entries = append(entries, CPIOEntry{
					Name: rel, Mode: m.Mode, UID: m.UID, GID: m.GID, Ino: m.Ino, Nlink: m.Nlink,
				})
				seen[rel] = true
			}
		case "file":
			st, lErr := os.Lstat(target)
			if lErr == nil {
				if st.Mode()&os.ModeSymlink != 0 {
					return nil, apperr.New(apperr.CodeInvalidPath, "ramdisk 文件条目为外部符号链接，已拦截。", m.Name)
				}
				if st.Mode().IsRegular() {
					data, err := os.ReadFile(target)
					if err != nil {
						return nil, apperr.Wrap(apperr.CodeFileNotFound, "读取 ramdisk 清单文件失败。", target, err)
					}
					entries = append(entries, CPIOEntry{
						Name: rel, Mode: m.Mode, UID: m.UID, GID: m.GID, Ino: m.Ino, Nlink: m.Nlink, Data: data,
					})
					seen[rel] = true
				}
			}
		}
	}

	// 2. Discover any newly added directories/files placed into ramdisk/ by the user.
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
			if seen[rel] || strings.HasSuffix(strings.ToLower(rel), ".bak") {
				return nil
			}
			if d.IsDir() {
				added = append(added, CPIOEntry{
					Name: rel, Mode: cpioModeDir | 0o755, UID: 0, GID: 0,
				})
			} else if d.Type().IsRegular() {
				data, err := os.ReadFile(p)
				if err != nil {
					return err
				}
				mode := uint32(cpioModeReg | 0o644)
				if strings.HasPrefix(rel, "init") || strings.HasPrefix(rel, "sbin/") || strings.HasPrefix(rel, "system/bin/") || strings.HasSuffix(rel, ".sh") {
					mode = cpioModeReg | 0o755
				}
				added = append(added, CPIOEntry{
					Name: rel, Mode: mode, UID: 0, GID: 0, Data: data,
				})
			}
			return nil
		})
		if err != nil {
			return nil, fmt.Errorf("扫描 ramdisk 目录失败: %w", err)
		}
	}
	sort.Slice(added, func(i, j int) bool { return added[i].Name < added[j].Name })
	entries = append(entries, added...)
	return entries, nil
}
