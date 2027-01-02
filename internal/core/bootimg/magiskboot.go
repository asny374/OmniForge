package bootimg

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"

	"omniforge/internal/core/apperr"
	"omniforge/internal/core/safepath"
	"omniforge/internal/core/toolset"
)

const (
	EngineBuiltin    = "builtin"
	EngineMagiskboot = "magiskboot"

	magiskbootSourceCopyName = "source.img"
	magiskbootHeaderFileName = "header"
)

func runMagiskboot(ctx context.Context, magiskbootPath, workDir string, args ...string) (string, error) {
	if strings.TrimSpace(magiskbootPath) == "" {
		return "", apperr.New(apperr.CodeToolNotFound, "未提供外部 magiskboot 可执行文件路径。", "")
	}
	st, err := os.Stat(magiskbootPath)
	if err != nil || st.IsDir() {
		return "", apperr.New(apperr.CodeToolNotFound, fmt.Sprintf("外部 magiskboot 路径无效或不存在：%s", magiskbootPath), magiskbootPath)
	}
	cmd, err := toolset.BuildExternalToolCommand(ctx, magiskbootPath, args...)
	if err != nil {
		return "", err
	}
	cmd.Dir = workDir
	var out bytes.Buffer
	cmd.Stdout = &out
	cmd.Stderr = &out
	if err := cmd.Run(); err != nil {
		msg := strings.TrimSpace(out.String())
		if len(msg) > 800 {
			msg = msg[:800] + "..."
		}
		return out.String(), apperr.Wrap(
			apperr.CodeImageUnpackFailed,
			fmt.Sprintf("magiskboot %s 执行失败：%s", strings.Join(args, " "), msg),
			workDir,
			err,
		)
	}
	return out.String(), nil
}

func copyFileForMagiskboot(srcPath, dstRoot, dstRel string) (int64, string, error) {
	in, err := os.Open(filepath.Clean(srcPath))
	if err != nil {
		return 0, "", apperr.Wrap(apperr.CodeFileNotFound, "无法打开源镜像文件。", srcPath, err)
	}
	defer in.Close()
	dstPath := filepath.Join(dstRoot, dstRel)
	out, err := safepath.OpenWriteFileInRoot(dstRoot, dstPath, 0o644)
	if err != nil {
		return 0, "", apperr.Wrap(apperr.CodeImageUnpackFailed, "无法写入源镜像副本。", dstPath, err)
	}
	h := sha256.New()
	n, cpErr := io.Copy(io.MultiWriter(out, h), in)
	clErr := out.Close()
	if cpErr != nil {
		return 0, "", apperr.Wrap(apperr.CodeImageUnpackFailed, "复制源镜像副本失败。", dstPath, cpErr)
	}
	if clErr != nil {
		return 0, "", apperr.Wrap(apperr.CodeImageUnpackFailed, "关闭源镜像副本失败。", dstPath, clErr)
	}
	return n, hex.EncodeToString(h.Sum(nil)), nil
}

func parseMagiskbootHeaderKV(workDir string) map[string]string {
	res := make(map[string]string)
	raw, err := os.ReadFile(filepath.Join(workDir, magiskbootHeaderFileName))
	if err != nil {
		return res
	}
	for _, line := range strings.Split(strings.ReplaceAll(string(raw), "\r\n", "\n"), "\n") {
		idx := strings.IndexByte(line, '=')
		if idx <= 0 {
			continue
		}
		k := strings.TrimSpace(line[:idx])
		v := strings.TrimSpace(line[idx+1:])
		res[strings.ToLower(k)] = v
	}
	return res
}

func patchMagiskbootHeaderCmdline(workDir, nextCmdline string) (func(), error) {
	hdrPath := filepath.Join(workDir, magiskbootHeaderFileName)
	orig, err := os.ReadFile(hdrPath)
	if err != nil {
		if os.IsNotExist(err) {
			return func() {}, nil
		}
		return nil, apperr.Wrap(apperr.CodeImageRepackFailed, "读取 magiskboot header 文件失败。", hdrPath, err)
	}
	lines := strings.Split(strings.ReplaceAll(string(orig), "\r\n", "\n"), "\n")
	replaced := false
	for i, line := range lines {
		if strings.HasPrefix(strings.ToLower(strings.TrimSpace(line)), "cmdline=") {
			lines[i] = "cmdline=" + nextCmdline
			replaced = true
			break
		}
	}
	if !replaced {
		lines = append(lines, "cmdline="+nextCmdline)
	}
	updated := strings.Join(lines, "\n")
	if err := safepath.WriteFileInRoot(workDir, hdrPath, []byte(updated), 0o644); err != nil {
		return nil, apperr.Wrap(apperr.CodeImageRepackFailed, "更新 magiskboot header cmdline 失败。", hdrPath, err)
	}
	restore := func() {
		_ = safepath.WriteFileInRoot(workDir, hdrPath, orig, 0o644)
	}
	return restore, nil
}

// UnpackToDirWithMagiskboot unpacks a boot.img or init_boot.img using external `magiskboot unpack -h`,
// extracts any produced `ramdisk.cpio` into the standard editable `ramdisk/` + `ramdisk-manifest.json`
// layout, and writes `boot-meta.json` with Engine="magiskboot".
func UnpackToDirWithMagiskboot(ctx context.Context, magiskbootPath, imagePath, outputDir string) (UnpackDirResult, error) {
	cleanSrc := filepath.Clean(strings.TrimSpace(imagePath))
	cleanOut := filepath.Clean(strings.TrimSpace(outputDir))
	if err := os.MkdirAll(cleanOut, 0o755); err != nil {
		return UnpackDirResult{}, apperr.Wrap(apperr.CodeInvalidPath, "无法创建 Boot 解包目录。", cleanOut, err)
	}
	origSize, origSHA, err := copyFileForMagiskboot(cleanSrc, cleanOut, magiskbootSourceCopyName)
	if err != nil {
		return UnpackDirResult{}, err
	}
	if _, err := runMagiskboot(ctx, magiskbootPath, cleanOut, "unpack", "-h", magiskbootSourceCopyName); err != nil {
		return UnpackDirResult{}, err
	}

	meta := UnpackedBootMeta{
		SchemaVersion:    1,
		Engine:           EngineMagiskboot,
		SourcePath:       cleanSrc,
		SourceSHA256:     origSHA,
		OriginalFileSize: origSize,
		RamdiskFormat:    "magiskboot",
		Components:       []string{},
		ComponentSHA256:  map[string]string{},
	}

	// Best-effort populate detailed header metadata via pure-Go parser; if vendor quirks exist,
	// fall back to magiskboot's dumped `header` file cleanly.
	if pb, pErr := ParseFile(cleanSrc); pErr == nil {
		meta.HeaderVersion = pb.Info.HeaderVersion
		meta.PageSize = pb.Info.PageSize
		meta.RawOSVersion = pb.RawOSVersion
		meta.OSVersion = pb.Info.OSVersion
		meta.SecurityPatchLevel = pb.Info.SecurityPatchLevel
		meta.BoardName = pb.Info.BoardName
		meta.Cmdline = pb.Info.Cmdline
		meta.KernelAddr = pb.KernelAddr
		meta.RamdiskAddr = pb.RamdiskAddr
		meta.SecondAddr = pb.SecondAddr
		meta.TagsAddr = pb.TagsAddr
		meta.RecoveryDTBOOffset = pb.RecoveryDTBOOffset
		meta.DTBAddr = pb.DTBAddr
		meta.RamdiskFormat = pb.Info.RamdiskFormat
		meta.HasAVBFooter = pb.Info.HasAVBFooter
		meta.KernelBanner = pb.Info.KernelBanner
	} else {
		kv := parseMagiskbootHeaderKV(cleanOut)
		if v, ok := kv["header_version"]; ok {
			if n, err := strconv.ParseUint(v, 10, 32); err == nil {
				meta.HeaderVersion = uint32(n)
			}
		}
		if v, ok := kv["pagesize"]; ok {
			if n, err := strconv.ParseUint(v, 10, 32); err == nil {
				meta.PageSize = uint32(n)
			}
		}
		if v, ok := kv["cmdline"]; ok {
			meta.Cmdline = v
		}
		if v, ok := kv["os_version"]; ok {
			meta.OSVersion = v
		}
		if v, ok := kv["os_patch_level"]; ok {
			meta.SecurityPatchLevel = v
		}
		if v, ok := kv["name"]; ok {
			meta.BoardName = v
		}
	}

	// Record unpacked component files created by magiskboot.
	if entries, rErr := os.ReadDir(cleanOut); rErr == nil {
		for _, de := range entries {
			if de.IsDir() {
				continue
			}
			name := de.Name()
			if name == magiskbootSourceCopyName || name == BootMetaFileName || name == RamdiskManifestName {
				continue
			}
			raw, err := os.ReadFile(filepath.Join(cleanOut, name))
			if err != nil {
				continue
			}
			sum := sha256.Sum256(raw)
			meta.Components = append(meta.Components, name)
			meta.ComponentSHA256[name] = hex.EncodeToString(sum[:])
			switch strings.ToLower(name) {
			case "kernel":
				meta.HasKernel = true
			case "ramdisk.cpio":
				meta.HasRamdisk = true
			case "second":
				meta.HasSecond = true
			case "recovery_dtbo":
				meta.HasRecoveryDTBO = true
			case "dtb", "kernel_dtb":
				meta.HasDTB = true
			}
		}
		sort.Strings(meta.Components)
	}

	// Extract ramdisk.cpio into editable ramdisk/ directory + ramdisk-manifest.json so the user
	// can modify files directly inside Windows Explorer or OmniForge and repack losslessly.
	ramdiskDir := ""
	ramdiskCPIO := filepath.Join(cleanOut, "ramdisk.cpio")
	if rawCPIO, err := os.ReadFile(ramdiskCPIO); err == nil && len(rawCPIO) > 0 {
		entries, decErr := DecodeRamdiskEntries(rawCPIO)
		if decErr == nil && len(entries) > 0 {
			rdDir := filepath.Join(cleanOut, RamdiskExtractedDir)
			manPath := filepath.Join(cleanOut, RamdiskManifestName)
			cnt, eErr := extractCPIOEntriesToDir(entries, cleanOut, rdDir, manPath)
			if eErr != nil {
				return UnpackDirResult{}, eErr
			}
			meta.RamdiskExtracted = true
			meta.RamdiskEntryCount = cnt
			ramdiskDir = rdDir
		}
	}

	metaBytes, err := json.MarshalIndent(meta, "", "  ")
	if err != nil {
		return UnpackDirResult{}, err
	}
	if err := safepath.WriteFileInRoot(cleanOut, filepath.Join(cleanOut, BootMetaFileName), metaBytes, 0o644); err != nil {
		return UnpackDirResult{}, err
	}
	return UnpackDirResult{WorkDir: cleanOut, RamdiskDir: ramdiskDir, Meta: meta}, nil
}

// RepackFromDirWithMagiskboot syncs edited files from `ramdisk/` back into `ramdisk.cpio`,
// applies optional cmdline updates to `header`, runs `magiskboot repack`, and verifies the
// output image by re-unpacking it with `magiskboot unpack` into a temporary directory.
func RepackFromDirWithMagiskboot(ctx context.Context, magiskbootPath string, req RepackDirRequest) (RepackDirResult, error) {
	workDir := filepath.Clean(req.WorkDir)
	meta, err := ReadUnpackedMeta(workDir)
	if err != nil {
		return RepackDirResult{}, err
	}
	if strings.TrimSpace(req.OutputPath) == "" {
		return RepackDirResult{}, apperr.New(apperr.CodeInvalidPath, "请指定 Boot 回打包输出路径。", "")
	}
	srcCopy := filepath.Join(workDir, magiskbootSourceCopyName)
	if _, err := os.Stat(srcCopy); err != nil {
		return RepackDirResult{}, apperr.New(
			apperr.CodeContextMissing,
			"当前 Boot 工程缺少 magiskboot 所需的 source.img（请使用 magiskboot 引擎重新解包原镜像）。",
			workDir,
		)
	}

	// Rebuild ramdisk.cpio from editable ramdisk/ tree before repacking.
	ramdiskEntriesCount := meta.RamdiskEntryCount
	if meta.RamdiskExtracted {
		entries, err := collectRamdiskEntriesFromDir(workDir)
		if err != nil {
			return RepackDirResult{}, err
		}
		ramdiskEntriesCount = len(entries)
		rawCPIO := BuildNewcCPIO(entries)
		if err := safepath.WriteFileInRoot(workDir, filepath.Join(workDir, "ramdisk.cpio"), rawCPIO, 0o644); err != nil {
			return RepackDirResult{}, apperr.Wrap(apperr.CodeImageRepackFailed, "写入更新后的 ramdisk.cpio 失败。", workDir, err)
		}
	}

	cmdline := meta.Cmdline
	restoreHeader := func() {}
	if req.ClearCmdline {
		cmdline = ""
		restoreHeader, err = patchMagiskbootHeaderCmdline(workDir, "")
		if err != nil {
			return RepackDirResult{}, err
		}
	} else if strings.TrimSpace(req.CmdlineOverride) != "" && strings.TrimSpace(req.CmdlineOverride) != meta.Cmdline {
		cmdline = strings.TrimSpace(req.CmdlineOverride)
		restoreHeader, err = patchMagiskbootHeaderCmdline(workDir, cmdline)
		if err != nil {
			return RepackDirResult{}, err
		}
	}
	defer restoreHeader()

	cleanOut := filepath.Clean(req.OutputPath)
	if err := os.MkdirAll(filepath.Dir(cleanOut), 0o755); err != nil {
		return RepackDirResult{}, err
	}
	tempOutName := "new-boot.omniforge.img"
	tempOutPath := filepath.Join(workDir, tempOutName)
	_ = os.Remove(tempOutPath)
	defer os.Remove(tempOutPath)

	if _, err := runMagiskboot(ctx, magiskbootPath, workDir, "repack", magiskbootSourceCopyName, tempOutName); err != nil {
		return RepackDirResult{}, apperr.Wrap(apperr.CodeImageRepackFailed, "magiskboot repack 执行失败。", workDir, err)
	}

	built, err := os.ReadFile(tempOutPath)
	if err != nil || len(built) == 0 {
		return RepackDirResult{}, apperr.Wrap(apperr.CodeImageRepackFailed, "magiskboot repack 未产出有效的镜像文件。", tempOutPath, err)
	}

	// Verify output can be cleanly re-unpacked by magiskboot itself.
	verifyDir, vErr := os.MkdirTemp("", "omniforge-mb-verify-*")
	if vErr == nil {
		defer os.RemoveAll(verifyDir)
		verifyImg := filepath.Join(verifyDir, "verify.img")
		if wErr := os.WriteFile(verifyImg, built, 0o644); wErr != nil {
			return RepackDirResult{}, apperr.Wrap(apperr.CodeImageRepackFailed, "写入 magiskboot 回读校验临时文件失败。", verifyImg, wErr)
		}
		if _, err := runMagiskboot(ctx, magiskbootPath, verifyDir, "unpack", "-h", "verify.img"); err != nil {
			return RepackDirResult{}, apperr.Wrap(apperr.CodeImageRepackFailed, "magiskboot 重打包产物二次解包校验失败。", cleanOut, err)
		}
	}

	if err := os.WriteFile(cleanOut, built, 0o644); err != nil {
		return RepackDirResult{}, apperr.Wrap(apperr.CodeImageRepackFailed, "写入 Boot 成品镜像失败。", cleanOut, err)
	}
	sum := sha256.Sum256(built)

	var rbInfo BootInfo
	hdrVer := meta.HeaderVersion
	rdFmt := meta.RamdiskFormat
	if parsed, pErr := ParseBytes(built, cleanOut); pErr == nil {
		rbInfo = parsed.Info
		hdrVer = parsed.Info.HeaderVersion
		rdFmt = parsed.Info.RamdiskFormat
		cmdline = parsed.Info.Cmdline
	} else {
		rbInfo = BootInfo{
			Path:              cleanOut,
			FileSize:          int64(len(built)),
			SHA256:            hex.EncodeToString(sum[:]),
			HeaderVersion:     meta.HeaderVersion,
			PageSize:          meta.PageSize,
			Cmdline:           cmdline,
			RamdiskFormat:     meta.RamdiskFormat,
			RamdiskEntryCount: ramdiskEntriesCount,
		}
	}

	warnings := []string{"已通过外部 magiskboot 重打包并完成二次解包校验。"}
	if req.PadToOriginal {
		warnings = append(warnings, "magiskboot 引擎不支持「补零对齐原大小 (PadToOriginal)」选项，已忽略，输出保持 magiskboot 实际大小。")
	}
	if rf := strings.ToLower(strings.TrimSpace(req.RamdiskFormat)); rf != "" && rf != "keep" {
		warnings = append(warnings, fmt.Sprintf("magiskboot 引擎不支持强制覆盖 ramdisk 压缩格式（requested=%s），已沿用原镜像压缩格式。", rf))
	}

	return RepackDirResult{
		ImagePath:      cleanOut,
		ImageBytes:     int64(len(built)),
		ImageSHA256:    hex.EncodeToString(sum[:]),
		HeaderVersion:  hdrVer,
		RamdiskFormat:  rdFmt,
		RamdiskEntries: ramdiskEntriesCount,
		Cmdline:        cmdline,
		Padded:         false,
		Warnings:       warnings,
		ReadbackInfo:   rbInfo,
	}, nil
}

// UnpackVendorBootWithMagiskboot unpacks a vendor_boot.img using external `magiskboot unpack -h`
// and extracts every produced `*.cpio` ramdisk fragment into editable `vendor_ramdisk/` directories.
func UnpackVendorBootWithMagiskboot(ctx context.Context, magiskbootPath, imagePath, outputDir string) (VendorBootUnpackResult, error) {
	cleanSrc := filepath.Clean(strings.TrimSpace(imagePath))
	cleanOut := filepath.Clean(strings.TrimSpace(outputDir))
	if err := os.MkdirAll(cleanOut, 0o755); err != nil {
		return VendorBootUnpackResult{}, apperr.Wrap(apperr.CodeInvalidPath, "无法创建 vendor_boot 解包目录。", cleanOut, err)
	}
	origSize, origSHA, err := copyFileForMagiskboot(cleanSrc, cleanOut, magiskbootSourceCopyName)
	if err != nil {
		return VendorBootUnpackResult{}, err
	}
	if _, err := runMagiskboot(ctx, magiskbootPath, cleanOut, "unpack", "-h", magiskbootSourceCopyName); err != nil {
		return VendorBootUnpackResult{}, err
	}

	var info VendorBootInfo
	if pv, pErr := ParseVendorBootFile(cleanSrc); pErr == nil {
		info = pv.Info
	} else {
		kv := parseMagiskbootHeaderKV(cleanOut)
		info = VendorBootInfo{
			Path:          cleanSrc,
			FileSize:      origSize,
			SHA256:        origSHA,
			Cmdline:       kv["cmdline"],
			RamdiskFormat: "magiskboot",
		}
		if v, ok := kv["header_version"]; ok {
			if n, err := strconv.ParseUint(v, 10, 32); err == nil {
				info.HeaderVersion = uint32(n)
			}
		}
		if v, ok := kv["pagesize"]; ok {
			if n, err := strconv.ParseUint(v, 10, 32); err == nil {
				info.PageSize = uint32(n)
			}
		}
	}

	// Discover every *.cpio ramdisk emitted by magiskboot (e.g. ramdisk.cpio, vendor_ramdisk00.cpio...).
	dirEntries, err := os.ReadDir(cleanOut)
	if err != nil {
		return VendorBootUnpackResult{}, err
	}
	var cpioFiles []string
	hasDTB := false
	dtbPath := ""
	hasBootconfig := false
	bootconfigPath := ""
	for _, de := range dirEntries {
		if de.IsDir() {
			continue
		}
		low := strings.ToLower(de.Name())
		switch {
		case strings.HasSuffix(low, ".cpio"):
			cpioFiles = append(cpioFiles, de.Name())
		case low == "dtb" || low == "kernel_dtb":
			hasDTB = true
			dtbPath = filepath.Join(cleanOut, de.Name())
		case low == "bootconfig" || low == "vendor_bootconfig":
			hasBootconfig = true
			bootconfigPath = filepath.Join(cleanOut, de.Name())
		}
	}
	sort.Strings(cpioFiles)

	rdBaseDir := filepath.Join(cleanOut, VendorRamdiskDirName)
	var fragments []VendorRamdiskEntryInfo
	ramdiskExtracted := false
	for idx, cpioName := range cpioFiles {
		rawCPIO, rErr := os.ReadFile(filepath.Join(cleanOut, cpioName))
		if rErr != nil {
			continue
		}
		frag := VendorRamdiskEntryInfo{
			Index:    idx,
			Name:     strings.TrimSuffix(cpioName, filepath.Ext(cpioName)),
			TypeName: "MAGISKBOOT",
			Size:     uint32(len(rawCPIO)),
			Format:   "cpio_raw",
			RawFile:  cpioName,
		}
		if entries, decErr := DecodeRamdiskEntries(rawCPIO); decErr == nil && len(entries) > 0 {
			subRel := filepath.ToSlash(filepath.Join(VendorRamdiskDirName, fmt.Sprintf("frag_%02d_%s", idx, sanitizeFragmentToken(frag.Name))))
			if len(cpioFiles) == 1 {
				subRel = VendorRamdiskDirName
			}
			subDir := filepath.Join(cleanOut, filepath.FromSlash(subRel))
			manName := fmt.Sprintf("vendor-ramdisk-manifest-%02d.json", idx)
			if len(cpioFiles) == 1 {
				manName = VendorRamdiskManifestName
			}
			cnt, eErr := extractCPIOEntriesToDir(entries, cleanOut, subDir, filepath.Join(cleanOut, manName))
			if eErr != nil {
				return VendorBootUnpackResult{}, eErr
			}
			frag.EntryCount = cnt
			frag.Extracted = true
			frag.ExtractedDir = subRel
			frag.ManifestFile = manName
			ramdiskExtracted = true
		}
		fragments = append(fragments, frag)
	}

	meta := VendorBootMeta{
		SchemaVersion:    1,
		Engine:           EngineMagiskboot,
		Info:             info,
		HasDTB:           hasDTB,
		HasBootconfig:    hasBootconfig,
		RamdiskExtracted: ramdiskExtracted,
		Fragments:        fragments,
	}
	metaPath := filepath.Join(cleanOut, VendorBootMetaFileName)
	metaBytes, err := json.MarshalIndent(meta, "", "  ")
	if err != nil {
		return VendorBootUnpackResult{}, err
	}
	if err := safepath.WriteFileInRoot(cleanOut, metaPath, metaBytes, 0o644); err != nil {
		return VendorBootUnpackResult{}, err
	}
	outRdDir := ""
	if ramdiskExtracted {
		outRdDir = rdBaseDir
	}
	return VendorBootUnpackResult{
		WorkDir:        cleanOut,
		MetaPath:       metaPath,
		RamdiskDir:     outRdDir,
		DTBPath:        dtbPath,
		BootconfigPath: bootconfigPath,
		Info:           info,
		Fragments:      fragments,
	}, nil
}

// ReadVendorBootMeta loads vendor-boot-meta.json from an unpacked vendor_boot directory.
func ReadVendorBootMeta(workDir string) (VendorBootMeta, error) {
	raw, err := os.ReadFile(filepath.Join(filepath.Clean(workDir), VendorBootMetaFileName))
	if err != nil {
		return VendorBootMeta{}, apperr.Wrap(apperr.CodeContextMissing, "目录中缺少 vendor-boot-meta.json，请选择有效的 vendor_boot 解包目录。", workDir, err)
	}
	var meta VendorBootMeta
	if err := json.Unmarshal(raw, &meta); err != nil || meta.SchemaVersion != 1 {
		return VendorBootMeta{}, apperr.Wrap(apperr.CodeConfigParseFailed, "vendor-boot-meta.json 格式无效。", workDir, err)
	}
	return meta, nil
}

// RepackVendorBootWithMagiskboot syncs edited ramdisk fragments back into their `.cpio` files,
// updates header cmdline if requested, runs `magiskboot repack`, and verifies with `magiskboot unpack`.
func RepackVendorBootWithMagiskboot(ctx context.Context, magiskbootPath, workDir, outDir string, opts VendorBootRepackOptions) (VendorBootRepackResult, error) {
	cleanWork := filepath.Clean(workDir)
	meta, err := ReadVendorBootMeta(cleanWork)
	if err != nil {
		return VendorBootRepackResult{}, err
	}
	srcCopy := filepath.Join(cleanWork, magiskbootSourceCopyName)
	if _, err := os.Stat(srcCopy); err != nil {
		return VendorBootRepackResult{}, apperr.New(
			apperr.CodeContextMissing,
			"当前 vendor_boot 工程缺少 magiskboot 所需的 source.img（请使用 magiskboot 引擎重新解包）。",
			cleanWork,
		)
	}

	for _, frag := range meta.Fragments {
		if !frag.Extracted || frag.RawFile == "" || frag.ExtractedDir == "" || frag.ManifestFile == "" {
			continue
		}
		entries, err := collectCPIOEntriesFromDir(
			filepath.Join(cleanWork, filepath.FromSlash(frag.ExtractedDir)),
			filepath.Join(cleanWork, frag.ManifestFile),
		)
		if err != nil {
			return VendorBootRepackResult{}, err
		}
		rawCPIO := BuildNewcCPIO(entries)
		if err := safepath.WriteFileInRoot(cleanWork, filepath.Join(cleanWork, frag.RawFile), rawCPIO, 0o644); err != nil {
			return VendorBootRepackResult{}, err
		}
	}

	cmdline := meta.Info.Cmdline
	restoreHeader := func() {}
	if opts.ClearCmdline {
		cmdline = ""
		restoreHeader, err = patchMagiskbootHeaderCmdline(cleanWork, "")
		if err != nil {
			return VendorBootRepackResult{}, err
		}
	} else if strings.TrimSpace(opts.CmdlineOverride) != "" && strings.TrimSpace(opts.CmdlineOverride) != meta.Info.Cmdline {
		cmdline = strings.TrimSpace(opts.CmdlineOverride)
		restoreHeader, err = patchMagiskbootHeaderCmdline(cleanWork, cmdline)
		if err != nil {
			return VendorBootRepackResult{}, err
		}
	}
	defer restoreHeader()

	outName := strings.TrimSpace(opts.OutputName)
	if outName == "" {
		outName = "vendor_boot.img"
	}
	if !strings.HasSuffix(strings.ToLower(outName), ".img") {
		outName += ".img"
	}
	if err := os.MkdirAll(outDir, 0o755); err != nil {
		return VendorBootRepackResult{}, err
	}
	tempOutName := "new-vendor-boot.omniforge.img"
	tempOutPath := filepath.Join(cleanWork, tempOutName)
	_ = os.Remove(tempOutPath)
	defer os.Remove(tempOutPath)

	if _, err := runMagiskboot(ctx, magiskbootPath, cleanWork, "repack", magiskbootSourceCopyName, tempOutName); err != nil {
		return VendorBootRepackResult{}, apperr.Wrap(apperr.CodeImageRepackFailed, "magiskboot repack vendor_boot 失败。", cleanWork, err)
	}
	built, err := os.ReadFile(tempOutPath)
	if err != nil || len(built) == 0 {
		return VendorBootRepackResult{}, apperr.Wrap(apperr.CodeImageRepackFailed, "magiskboot 未生成有效的 vendor_boot 镜像。", tempOutPath, err)
	}

	verifyDir, vErr := os.MkdirTemp("", "omniforge-mb-vbverify-*")
	if vErr == nil {
		defer os.RemoveAll(verifyDir)
		verifyImg := filepath.Join(verifyDir, "verify_vb.img")
		if wErr := os.WriteFile(verifyImg, built, 0o644); wErr != nil {
			return VendorBootRepackResult{}, wErr
		}
		if _, err := runMagiskboot(ctx, magiskbootPath, verifyDir, "unpack", "-h", "verify_vb.img"); err != nil {
			return VendorBootRepackResult{}, apperr.Wrap(apperr.CodeImageRepackFailed, "magiskboot vendor_boot 二次解包校验失败。", outDir, err)
		}
	}

	outImgPath := filepath.Join(outDir, outName)
	if err := os.WriteFile(outImgPath, built, 0o644); err != nil {
		return VendorBootRepackResult{}, err
	}
	sum := sha256.Sum256(built)

	var rbInfo VendorBootInfo
	if pv, pErr := ParseVendorBootBytes(built, outImgPath); pErr == nil {
		rbInfo = pv.Info
	} else {
		rbInfo = meta.Info
		rbInfo.Path = outImgPath
		rbInfo.FileSize = int64(len(built))
		rbInfo.SHA256 = hex.EncodeToString(sum[:])
		rbInfo.Cmdline = cmdline
	}
	var warnings []string
	if opts.UseBootconfigOverride || strings.TrimSpace(opts.BootconfigOverride) != "" {
		warnings = append(warnings, "magiskboot 引擎不支持覆盖 bootconfig，已忽略该选项。")
	}
	if opts.PadToOriginal {
		warnings = append(warnings, "magiskboot 引擎不支持「补零对齐原大小 (PadToOriginal)」选项，已忽略，输出保持 magiskboot 实际大小。")
	}
	if rf := strings.ToLower(strings.TrimSpace(opts.RamdiskFormat)); rf != "" && rf != "keep" {
		warnings = append(warnings, fmt.Sprintf("magiskboot 引擎不支持覆盖 ramdisk 压缩格式（requested=%s），已沿用原镜像压缩格式。", rf))
	}
	origBytes := meta.Info.FileSize
	ramdiskTotal := int64(rbInfo.VendorRamdiskSize)
	var overflowBytes int64
	if origBytes > 0 && int64(len(built)) > origBytes {
		overflowBytes = int64(len(built)) - origBytes
		warnings = append(warnings, fmt.Sprintf("重打包 vendor_boot 体积（%d 字节，其中 vendor_ramdisk=%d 字节）超出原镜像大小（%d 字节），超出 %d 字节，请精简 ramdisk 后再刷入。",
			len(built), ramdiskTotal, origBytes, overflowBytes))
	}
	return VendorBootRepackResult{
		ImagePath:          outImgPath,
		ImageBytes:         int64(len(built)),
		OriginalImageBytes: origBytes,
		RamdiskTotalBytes:  ramdiskTotal,
		OverflowBytes:      overflowBytes,
		ImageSHA256:        hex.EncodeToString(sum[:]),
		HeaderVersion:      rbInfo.HeaderVersion,
		Cmdline:            cmdline,
		Bootconfig:         rbInfo.Bootconfig,
		FragmentCount:      len(meta.Fragments),
		Padded:             false,
		Warnings:           warnings,
		ReadbackInfo:       rbInfo,
	}, nil
}

func sanitizeFragmentToken(s string) string {
	var b strings.Builder
	for _, r := range s {
		if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '_' || r == '-' {
			b.WriteRune(r)
		} else {
			b.WriteByte('_')
		}
	}
	out := strings.Trim(b.String(), "_-")
	if out == "" {
		return "ramdisk"
	}
	return out
}
