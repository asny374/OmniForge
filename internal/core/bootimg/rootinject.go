package bootimg

import (
	"archive/zip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"omniforge/internal/core/apperr"
	"omniforge/internal/core/executil"
)

// Root provider constants (matching Spec Section 3 & Section 4 `inject_root` `type`).
const (
	ProviderMagisk   = "magisk"
	ProviderKernelSU = "kernelsu"
	ProviderAPatch   = "apatch"
)

// RootInjectRequest describes an offline Root injection run on a boot.img or init_boot.img.
type RootInjectRequest struct {
	Provider         string `json:"provider"`                   // magisk | kernelsu | apatch
	InputImagePath   string `json:"inputImagePath"`             // read-only boot.img / init_boot.img
	PayloadPath      string `json:"payloadPath"`                // Magisk APK/ZIP, KSU GKI Image/AnyKernel3 ZIP, or APatch patched kernel / kpimg
	AuxLKMPath       string `json:"auxLkmPath,omitempty"`       // Optional kernelsu.ko LKM for KernelSU ramdisk overlay
	KPToolsPath      string `json:"kpToolsPath,omitempty"`      // Optional kptools executable for APatch offline kernel patching
	SuperKey         string `json:"superKey,omitempty"`         // Optional APatch SuperKey (required when using kptools + kpimg)
	OutputDir        string `json:"outputDir"`                  // Managed output directory
	OutputName       string `json:"outputName,omitempty"`       // Optional custom filename
	KeepVerity       bool   `json:"keepVerity"`                 // Magisk KEEPVERITY
	KeepForceEncrypt bool   `json:"keepForceEncrypt"`           // Magisk KEEPFORCEENCRYPT
	PatchVBMetaFlag  bool   `json:"patchVbmetaFlag"`            // Magisk PATCHVBMETAFLAG
	RecoveryMode     bool   `json:"recoveryMode"`               // Magisk RECOVERYMODE
	PreserveSize     bool   `json:"preserveSize"`               // Pad patched image to original file size & enforce overflow guard
}

// RootInjectResult summarizes a verified offline Root injection.
type RootInjectResult struct {
	Provider           string   `json:"provider"`
	ModeDescription    string   `json:"modeDescription"`
	InputImagePath     string   `json:"inputImagePath"`
	InputSHA256        string   `json:"inputSha256"`
	OutputImagePath    string   `json:"outputImagePath"`
	OutputSize         int64    `json:"outputSize"`
	OutputSHA256       string   `json:"outputSha256"`
	HeaderVersion      uint32   `json:"headerVersion"`
	OldKernelBanner    string   `json:"oldKernelBanner"`
	NewKernelBanner    string   `json:"newKernelBanner"`
	RamdiskFormat      string   `json:"ramdiskFormat"`
	RamdiskEntryBefore int      `json:"ramdiskEntryBefore"`
	RamdiskEntryAfter  int      `json:"ramdiskEntryAfter"`
	InjectedArtifacts  []string `json:"injectedArtifacts"`
	HadAVBFooter       bool     `json:"hadAvbFooter"`
	AVBWarning         string   `json:"avbWarning,omitempty"`
	Warnings           []string `json:"warnings,omitempty"`
	Verified           bool     `json:"verified"`
	ReportJSONPath     string   `json:"reportJsonPath,omitempty"`
	ReportMDPath       string   `json:"reportMdPath,omitempty"`
	CompletedAt        string   `json:"completedAt"`
}

func isWindowsReservedName(name string) bool {
	trimmed := strings.TrimRight(name, " .")
	base := trimmed
	if dot := strings.IndexByte(base, '.'); dot >= 0 {
		base = base[:dot]
	}
	switch strings.ToUpper(base) {
	case "CON", "PRN", "AUX", "NUL",
		"COM1", "COM2", "COM3", "COM4", "COM5", "COM6", "COM7", "COM8", "COM9",
		"LPT1", "LPT2", "LPT3", "LPT4", "LPT5", "LPT6", "LPT7", "LPT8", "LPT9":
		return true
	default:
		return false
	}
}

func validateSingleOutputFilename(name string) error {
	if name == "" || name == "." || name == ".." {
		return apperr.New(apperr.CodeInvalidPath, "输出文件名不能为空或为特殊目录名。", name)
	}
	if strings.ContainsAny(name, `/\:<>|?*"`) || strings.Contains(name, "..") {
		return apperr.New(apperr.CodeInvalidPath, "输出文件名必须为单个本地文件名，不得包含路径分隔符、冒号或越界片段。", name)
	}
	for _, r := range name {
		if r < 0x20 || r == 0x7f {
			return apperr.New(apperr.CodeInvalidPath, "输出文件名包含非法控制字符。", name)
		}
	}
	if strings.TrimRight(name, " .") != name || filepath.Base(name) != name || !filepath.IsLocal(name) {
		return apperr.New(apperr.CodeInvalidPath, "输出文件名不是合法的本地单级文件名。", name)
	}
	if isWindowsReservedName(name) {
		return apperr.New(apperr.CodeInvalidPath, "输出文件名使用了 Windows 保留设备名，已拦截。", name)
	}
	return nil
}

func resolveSafeOutputPath(cleanOutDir, outName, inputPath string) (string, error) {
	if err := validateSingleOutputFilename(outName); err != nil {
		return "", err
	}
	absOutDir, err := filepath.Abs(cleanOutDir)
	if err != nil {
		return "", apperr.Wrap(apperr.CodeInvalidPath, "无法解析输出目录绝对路径。", cleanOutDir, err)
	}
	outPath := filepath.Join(absOutDir, outName)
	absOutPath, err := filepath.Abs(outPath)
	if err != nil {
		return "", apperr.Wrap(apperr.CodeInvalidPath, "无法解析输出镜像绝对路径。", outPath, err)
	}
	rel, err := filepath.Rel(absOutDir, absOutPath)
	if err != nil || rel == "." || rel == ".." || !filepath.IsLocal(rel) || filepath.Base(rel) != rel {
		return "", apperr.New(apperr.CodeInvalidPath, "输出文件路径越出目标输出目录范围。", outName)
	}
	absInput, err := filepath.Abs(filepath.Clean(inputPath))
	if err != nil {
		return "", apperr.Wrap(apperr.CodeInvalidPath, "无法解析源镜像绝对路径。", inputPath, err)
	}
	if strings.EqualFold(absOutPath, absInput) {
		return "", apperr.New(apperr.CodeInvalidPath, "输出镜像路径不得覆盖原始输入镜像文件。", outPath)
	}
	if realIn, rErr1 := filepath.EvalSymlinks(absInput); rErr1 == nil {
		if realOutDir, rErr2 := filepath.EvalSymlinks(absOutDir); rErr2 == nil {
			if strings.EqualFold(filepath.Join(realOutDir, outName), realIn) {
				return "", apperr.New(apperr.CodeInvalidPath, "输出镜像路径不得覆盖原始输入镜像文件。", outPath)
			}
		}
	}
	if outSt, sErr1 := os.Stat(absOutPath); sErr1 == nil {
		if inSt, sErr2 := os.Stat(absInput); sErr2 == nil && os.SameFile(outSt, inSt) {
			return "", apperr.New(apperr.CodeInvalidPath, "输出镜像指向原始输入镜像文件，已拦截防止覆盖源镜像。", outPath)
		}
	}
	return filepath.Join(cleanOutDir, outName), nil
}

// InjectRoot performs offline Root injection (Magisk / KernelSU / APatch) onto a copy of
// InputImagePath, never modifying the source image, and executes full readback verification.
func InjectRoot(ctx context.Context, req RootInjectRequest, runner *executil.Runner) (*RootInjectResult, error) {
	provider := strings.ToLower(strings.TrimSpace(req.Provider))
	if provider != ProviderMagisk && provider != ProviderKernelSU && provider != ProviderAPatch {
		return nil, apperr.New(apperr.CodeInvalidPath, fmt.Sprintf("不支持的 Root 注入方案：%q（仅支持 magisk / kernelsu / apatch）。", req.Provider), req.Provider)
	}
	if strings.TrimSpace(req.InputImagePath) == "" {
		return nil, apperr.New(apperr.CodeInvalidPath, "请先选择待修补的 boot.img 或 init_boot.img。", "")
	}
	if strings.TrimSpace(req.PayloadPath) == "" {
		return nil, apperr.New(apperr.CodeInvalidPath, "请提供对应的离线 Root 载荷文件（本工具不联网下载，不伪造 Root 二进制）。", provider)
	}
	if strings.TrimSpace(req.OutputDir) == "" {
		return nil, apperr.New(apperr.CodeInvalidPath, "未指定 Root 注入输出目录。", "")
	}

	cleanOutDir := filepath.Clean(req.OutputDir)
	outName := strings.TrimSpace(req.OutputName)
	if outName == "" {
		stem := strings.TrimSuffix(filepath.Base(req.InputImagePath), filepath.Ext(req.InputImagePath))
		if stem == "" {
			stem = "boot"
		}
		outName = fmt.Sprintf("%s_%s_patched.img", stem, provider)
	}
	outPath, err := resolveSafeOutputPath(cleanOutDir, outName, req.InputImagePath)
	if err != nil {
		return nil, err
	}

	parsed, err := ParseFile(req.InputImagePath)
	if err != nil {
		return nil, err
	}
	origSize := parsed.Info.FileSize
	oldBanner := parsed.Info.KernelBanner
	beforeEntries := parsed.Info.RamdiskEntryCount

	var (
		modeDesc  string
		injected  []string
		warnings  []string
		ramdiskOK bool
	)

	switch provider {
	case ProviderMagisk:
		modeDesc, injected, warnings, err = applyMagiskInjection(parsed, req)
		ramdiskOK = true
	case ProviderKernelSU:
		modeDesc, injected, warnings, err = applyKernelSUInjection(parsed, req)
	case ProviderAPatch:
		modeDesc, injected, warnings, err = applyAPatchInjection(ctx, parsed, req, runner)
	}
	if err != nil {
		return nil, err
	}

	// Rebuild boot image (preserving original partition size padding when requested).
	padTo := int64(0)
	if req.PreserveSize {
		padTo = origSize
	}
	// Strip stale v4 boot signature since payload changed (signing belongs to AVB module).
	if len(parsed.BootSignature) > 0 {
		parsed.BootSignature = nil
		warnings = append(warnings, "已清除原 v4 boot_signature（镜像内容已变更，原签名不再有效）。")
	}
	outBytes, err := parsed.Build(padTo)
	if err != nil {
		return nil, err
	}

	if err := os.MkdirAll(cleanOutDir, 0o755); err != nil {
		return nil, apperr.Wrap(apperr.CodeImageRepackFailed, "无法创建 Root 注入输出目录。", cleanOutDir, err)
	}
	outPath, err = resolveSafeOutputPath(cleanOutDir, outName, req.InputImagePath)
	if err != nil {
		return nil, err
	}
	tmpPath := outPath + ".tmp"
	if err := os.WriteFile(tmpPath, outBytes, 0o644); err != nil {
		return nil, apperr.Wrap(apperr.CodeImageRepackFailed, "写入修补后的镜像失败。", tmpPath, err)
	}

	// Readback verification before atomic publish.
	reParsed, err := ParseFile(tmpPath)
	if err != nil {
		_ = os.Remove(tmpPath)
		return nil, apperr.Wrap(apperr.CodeImageRepackFailed, "修补后的镜像回读校验失败，已撤销输出。", tmpPath, err)
	}
	if ramdiskOK && reParsed.Info.RamdiskEntryCount == 0 {
		_ = os.Remove(tmpPath)
		return nil, apperr.New(apperr.CodeImageRepackFailed, "回读校验发现修补后 Ramdisk CPIO 条目为空。", tmpPath)
	}
	if err := os.Rename(tmpPath, outPath); err != nil {
		_ = os.Remove(tmpPath)
		return nil, apperr.Wrap(apperr.CodeImageRepackFailed, "发布修补后镜像失败。", outPath, err)
	}

	outSHA := sha256.Sum256(outBytes)
	avbWarn := ""
	if parsed.Info.HasAVBFooter {
		avbWarn = "原镜像尾部包含 AVB 签名（AVBf）；修补后原签名已移除并失效，刷入前请用 AVB 模块重签或刷入 --disable-verification 的 vbmeta。"
		warnings = append(warnings, avbWarn)
	}

	res := &RootInjectResult{
		Provider:           provider,
		ModeDescription:    modeDesc,
		InputImagePath:     filepath.Clean(req.InputImagePath),
		InputSHA256:        parsed.Info.SHA256,
		OutputImagePath:    outPath,
		OutputSize:         int64(len(outBytes)),
		OutputSHA256:       hex.EncodeToString(outSHA[:]),
		HeaderVersion:      reParsed.Info.HeaderVersion,
		OldKernelBanner:    oldBanner,
		NewKernelBanner:    reParsed.Info.KernelBanner,
		RamdiskFormat:      reParsed.Info.RamdiskFormat,
		RamdiskEntryBefore: beforeEntries,
		RamdiskEntryAfter:  reParsed.Info.RamdiskEntryCount,
		InjectedArtifacts:  injected,
		HadAVBFooter:       parsed.Info.HasAVBFooter,
		AVBWarning:         avbWarn,
		Warnings:           warnings,
		Verified:           true,
		CompletedAt:        time.Now().Format(time.RFC3339),
	}

	reportJSON := filepath.Join(cleanOutDir, "root-inject-report.json")
	reportMD := filepath.Join(cleanOutDir, "root-inject-report.md")
	res.ReportJSONPath = reportJSON
	res.ReportMDPath = reportMD
	if raw, jErr := json.MarshalIndent(res, "", "  "); jErr == nil {
		_ = os.WriteFile(reportJSON, raw, 0o644)
	}
	_ = os.WriteFile(reportMD, []byte(RenderRootInjectMarkdown(res)), 0o644)
	return res, nil
}

// applyMagiskInjection reads authentic Magisk binaries from an offline Magisk APK/ZIP or directory,
// backs up original init to .backup/init, writes .backup/.magisk config, and injects magiskinit + payloads into Ramdisk CPIO.
func applyMagiskInjection(pb *ParsedBoot, req RootInjectRequest) (string, []string, []string, error) {
	if len(pb.Ramdisk) == 0 {
		return "", nil, nil, apperr.New(
			apperr.CodeImageRepackFailed,
			"当前镜像不含 Ramdisk（常见于 Android 13+ GKI boot.img）；Magisk 需修补 init_boot.img 而非无 Ramdisk 的 boot.img。",
			fmt.Sprintf("header_v=%d ramdisk=0", pb.Info.HeaderVersion),
		)
	}
	entries, err := DecodeRamdiskEntries(pb.Ramdisk)
	if err != nil {
		return "", nil, nil, err
	}

	magiskInit, magisk64, magisk32, stubAPK, abiUsed, err := loadMagiskPayload(req.PayloadPath)
	if err != nil {
		return "", nil, nil, err
	}

	var injected []string
	var warnings []string

	// 1. Ensure .backup directory & preserve original init as .backup/init (idempotent on already-patched ramdisk).
	entries = ensureCPIODir(entries, ".backup", 0o000)
	if _, alreadyBacked := findCPIOEntry(entries, ".backup/init"); !alreadyBacked {
		if origInit, hasInit := findCPIOEntry(entries, "init"); hasInit {
			entries = upsertCPIOEntry(entries, CPIOEntry{
				Name: ".backup/init",
				Mode: origInit.Mode,
				Data: origInit.Data,
			})
			injected = append(injected, ".backup/init (原 init 已备份)")
		} else {
			warnings = append(warnings, "原 Ramdisk 中未发现顶层 init 文件，已直接写入 magiskinit 作为 init。")
		}
	}

	// 2. Write .backup/.magisk configuration file matching Magisk boot_patch.sh conventions.
	cfgText := fmt.Sprintf(
		"KEEPVERITY=%t\nKEEPFORCEENCRYPT=%t\nPATCHVBMETAFLAG=%t\nRECOVERYMODE=%t\nSHA1=%s\n",
		req.KeepVerity,
		req.KeepForceEncrypt,
		req.PatchVBMetaFlag,
		req.RecoveryMode,
		pb.Info.SHA1,
	)
	entries = upsertCPIOEntry(entries, CPIOEntry{
		Name: ".backup/.magisk",
		Mode: cpioModeReg | 0o000,
		Data: []byte(cfgText),
	})
	injected = append(injected, ".backup/.magisk")

	// 3. Replace /init with magiskinit.
	entries = upsertCPIOEntry(entries, CPIOEntry{
		Name: "init",
		Mode: cpioModeReg | 0o750,
		Data: magiskInit,
	})
	injected = append(injected, fmt.Sprintf("init (magiskinit · %s · %d B)", abiUsed, len(magiskInit)))

	// 4. Place magisk64 / magisk32 / stub.apk into overlay.d/sbin/
	entries = ensureCPIODir(entries, "overlay.d", 0o750)
	entries = ensureCPIODir(entries, "overlay.d/sbin", 0o750)
	if len(magisk64) > 0 {
		entries = upsertCPIOEntry(entries, CPIOEntry{
			Name: "overlay.d/sbin/magisk64",
			Mode: cpioModeReg | 0o644,
			Data: magisk64,
		})
		injected = append(injected, fmt.Sprintf("overlay.d/sbin/magisk64 (%d B)", len(magisk64)))
	}
	if len(magisk32) > 0 {
		entries = upsertCPIOEntry(entries, CPIOEntry{
			Name: "overlay.d/sbin/magisk32",
			Mode: cpioModeReg | 0o644,
			Data: magisk32,
		})
		injected = append(injected, fmt.Sprintf("overlay.d/sbin/magisk32 (%d B)", len(magisk32)))
	}
	if len(stubAPK) > 0 {
		entries = upsertCPIOEntry(entries, CPIOEntry{
			Name: "overlay.d/sbin/stub.apk",
			Mode: cpioModeReg | 0o644,
			Data: stubAPK,
		})
		injected = append(injected, fmt.Sprintf("overlay.d/sbin/stub.apk (%d B)", len(stubAPK)))
	}

	repackedRamdisk, err := EncodeRamdiskEntries(entries, pb.Info.RamdiskFormat)
	if err != nil {
		return "", nil, nil, err
	}
	pb.Ramdisk = repackedRamdisk
	pb.Info.RamdiskSize = uint32(len(repackedRamdisk))
	return fmt.Sprintf("Magisk Ramdisk 离线注入（ABI: %s，压缩格式: %s）", abiUsed, pb.Info.RamdiskFormat), injected, warnings, nil
}

func loadMagiskPayload(payloadPath string) (magiskInit, magisk64, magisk32, stubAPK []byte, abi string, err error) {
	cleanPath := filepath.Clean(payloadPath)
	st, err := os.Stat(cleanPath)
	if err != nil {
		return nil, nil, nil, nil, "", apperr.Wrap(apperr.CodeFileNotFound, "无法打开 Magisk 离线包文件或目录。", cleanPath, err)
	}
	if st.IsDir() {
		// Directory mode: expects magiskinit + optional magisk64 / magisk32 / stub.apk
		initPath := filepath.Join(cleanPath, "magiskinit")
		b, rErr := os.ReadFile(initPath)
		if rErr != nil {
			return nil, nil, nil, nil, "", apperr.Wrap(apperr.CodeFileNotFound, "所选 Magisk 目录缺少 magiskinit 二进制文件。", initPath, rErr)
		}
		m64, _ := os.ReadFile(filepath.Join(cleanPath, "magisk64"))
		m32, _ := os.ReadFile(filepath.Join(cleanPath, "magisk32"))
		stub, _ := os.ReadFile(filepath.Join(cleanPath, "stub.apk"))
		return b, m64, m32, stub, "dir", nil
	}

	zr, err := zip.OpenReader(cleanPath)
	if err != nil {
		return nil, nil, nil, nil, "", apperr.Wrap(apperr.CodeCorruptedInput, "Magisk 载荷必须是合法的官方 Magisk APK / ZIP 包或包含 magiskinit 的目录。", cleanPath, err)
	}
	defer zr.Close()

	const maxMagiskEntryBytes = 32 << 20
	readZipEntry := func(candidates ...string) ([]byte, string, error) {
		for _, want := range candidates {
			for _, f := range zr.File {
				if strings.EqualFold(filepath.ToSlash(f.Name), want) {
					rc, oErr := f.Open()
					if oErr != nil {
						return nil, "", apperr.Wrap(apperr.CodeCorruptedInput, fmt.Sprintf("无法打开 Magisk 包内条目 %s。", f.Name), cleanPath, oErr)
					}
					data, rErr := io.ReadAll(io.LimitReader(rc, maxMagiskEntryBytes+1))
					_ = rc.Close()
					if rErr != nil {
						return nil, "", apperr.Wrap(apperr.CodeCorruptedInput, fmt.Sprintf("读取 Magisk 包内条目 %s 失败。", f.Name), cleanPath, rErr)
					}
					if len(data) > maxMagiskEntryBytes {
						return nil, "", apperr.New(apperr.CodeCorruptedInput, fmt.Sprintf("Magisk 包内条目 %s 超出 32 MiB 安全上限。", f.Name), cleanPath)
					}
					if len(data) > 0 {
						return data, want, nil
					}
				}
			}
		}
		return nil, "", nil
	}

	// Prefer arm64-v8a, fallback to armeabi-v7a / x86_64.
	for _, tryABI := range []string{"arm64-v8a", "armeabi-v7a", "x86_64"} {
		initBytes, _, rErr := readZipEntry(
			"lib/"+tryABI+"/libmagiskinit.so",
			tryABI+"/magiskinit",
			"magiskinit",
		)
		if rErr != nil {
			return nil, nil, nil, nil, "", rErr
		}
		if len(initBytes) > 0 {
			magiskInit = initBytes
			abi = tryABI
			if magisk64, _, rErr = readZipEntry("lib/"+tryABI+"/libmagisk64.so", "lib/arm64-v8a/libmagisk64.so", "magisk64"); rErr != nil {
				return nil, nil, nil, nil, "", rErr
			}
			if magisk32, _, rErr = readZipEntry("lib/armeabi-v7a/libmagisk32.so", "lib/"+tryABI+"/libmagisk32.so", "magisk32"); rErr != nil {
				return nil, nil, nil, nil, "", rErr
			}
			if stubAPK, _, rErr = readZipEntry("assets/stub.apk", "stub.apk"); rErr != nil {
				return nil, nil, nil, nil, "", rErr
			}
			break
		}
	}
	if len(magiskInit) == 0 {
		return nil, nil, nil, nil, "", apperr.New(apperr.CodeCorruptedInput, "所选 APK / ZIP 包内未找到 lib/<abi>/libmagiskinit.so 或 magiskinit，请确认这是完整的 Magisk 安装包。", cleanPath)
	}
	return magiskInit, magisk64, magisk32, stubAPK, abi, nil
}

// applyKernelSUInjection performs offline KernelSU GKI kernel replacement (raw Image/Image.gz/AnyKernel3 ZIP)
// and optional LKM (kernelsu.ko) overlay injection into ramdisk.
func applyKernelSUInjection(pb *ParsedBoot, req RootInjectRequest) (string, []string, []string, error) {
	if len(pb.Kernel) == 0 {
		return "", nil, nil, apperr.New(
			apperr.CodeImageRepackFailed,
			"当前镜像不含内核段（kernel_size=0，典型为 init_boot.img）；KernelSU GKI 内核替换需对 boot.img 操作。",
			fmt.Sprintf("header_v=%d kernel=0", pb.Info.HeaderVersion),
		)
	}
	newKernel, sourceLabel, err := loadKernelPayload(req.PayloadPath)
	if err != nil {
		return "", nil, nil, err
	}
	var injected []string
	var warnings []string

	oldBanner := pb.Info.KernelBanner
	newBanner := ExtractKernelBanner(newKernel)
	if oldBanner != "未读到" && newBanner != "未读到" {
		oldMM := extractMajorMinor(oldBanner)
		newMM := extractMajorMinor(newBanner)
		if oldMM != "" && newMM != "" && oldMM != newMM {
			warnings = append(warnings, fmt.Sprintf("新旧内核主次版本不同（原 %s → 新 %s），GKI 跨主版本可能导致不开机，请确认与设备内核 KMI 一致。", oldMM, newMM))
		}
	}

	pb.Kernel = newKernel
	pb.Info.KernelSize = uint32(len(newKernel))
	injected = append(injected, fmt.Sprintf("kernel (%s · %d B)", sourceLabel, len(newKernel)))

	// Optional LKM (kernelsu.ko) injection into ramdisk when AuxLKMPath is provided and ramdisk exists.
	if lkmPath := strings.TrimSpace(req.AuxLKMPath); lkmPath != "" {
		lkmBytes, rErr := os.ReadFile(filepath.Clean(lkmPath))
		if rErr != nil {
			return "", nil, nil, apperr.Wrap(apperr.CodeFileNotFound, "无法读取指定的 KernelSU LKM（.ko）文件。", lkmPath, rErr)
		}
		if len(pb.Ramdisk) == 0 {
			warnings = append(warnings, "当前镜像不含 Ramdisk，跳过 kernelsu.ko 注入（Android 13+ LKM 需注入 init_boot.img）。")
		} else {
			entries, dErr := DecodeRamdiskEntries(pb.Ramdisk)
			if dErr != nil {
				return "", nil, nil, dErr
			}
			entries = ensureCPIODir(entries, "overlay.d/sbin", 0o750)
			entries = upsertCPIOEntry(entries, CPIOEntry{
				Name: "overlay.d/sbin/" + filepath.Base(lkmPath),
				Mode: cpioModeReg | 0o644,
				Data: lkmBytes,
			})
			repacked, eErr := EncodeRamdiskEntries(entries, pb.Info.RamdiskFormat)
			if eErr != nil {
				return "", nil, nil, eErr
			}
			pb.Ramdisk = repacked
			pb.Info.RamdiskSize = uint32(len(repacked))
			injected = append(injected, fmt.Sprintf("overlay.d/sbin/%s (%d B)", filepath.Base(lkmPath), len(lkmBytes)))
		}
	}

	return "KernelSU 离线 GKI 内核替换", injected, warnings, nil
}

// applyAPatchInjection supports two authentic offline APatch modes:
//  1. kptools + kpimg + SuperKey: extracts original kernel, runs official `kptools -p -i <in> -S <superkey> -k <kpimg> -o <out>`, repacks boot.img.
//  2. Direct pre-patched APatch kernel image (Image / AnyKernel3 ZIP) replacement into boot.img.
func applyAPatchInjection(ctx context.Context, pb *ParsedBoot, req RootInjectRequest, runner *executil.Runner) (string, []string, []string, error) {
	if len(pb.Kernel) == 0 {
		return "", nil, nil, apperr.New(
			apperr.CodeImageRepackFailed,
			"当前镜像不含内核段（kernel_size=0）；APatch 需修补包含内核的 boot.img。",
			fmt.Sprintf("header_v=%d kernel=0", pb.Info.HeaderVersion),
		)
	}
	var injected []string
	var warnings []string

	kpTools := strings.TrimSpace(req.KPToolsPath)
	if kpTools != "" {
		if strings.TrimSpace(req.SuperKey) == "" {
			return "", nil, nil, apperr.New(apperr.CodeInvalidPath, "使用 APatch kptools 离线修补内核时必须填写 SuperKey。", "empty superKey")
		}
		if _, err := os.Stat(filepath.Clean(kpTools)); err != nil {
			return "", nil, nil, apperr.Wrap(apperr.CodeFileNotFound, "找不到指定的 kptools 可执行文件。", kpTools, err)
		}
		if _, err := os.Stat(filepath.Clean(req.PayloadPath)); err != nil {
			return "", nil, nil, apperr.Wrap(apperr.CodeFileNotFound, "找不到指定的 APatch kpimg 文件。", req.PayloadPath, err)
		}
		tmpDir, err := os.MkdirTemp("", "omniforge-apatch-*")
		if err != nil {
			return "", nil, nil, err
		}
		defer os.RemoveAll(tmpDir)

		origKern := filepath.Join(tmpDir, "kernel.orig")
		patchedKern := filepath.Join(tmpDir, "kernel.apatch")
		if err := os.WriteFile(origKern, pb.Kernel, 0o644); err != nil {
			return "", nil, nil, err
		}
		if runner == nil {
			runner = executil.NewRunner(nil)
		}
		res, runErr := runner.Run(ctx, executil.Request{
			BinaryPath: filepath.Clean(kpTools),
			Args:       []string{"-p", "-i", origKern, "-S", req.SuperKey, "-k", filepath.Clean(req.PayloadPath), "-o", patchedKern},
			WorkDir:    tmpDir,
			Timeout:    60 * time.Second,
		})
		if runErr != nil {
			return "", nil, nil, runErr
		}
		_ = res
		newKern, rErr := os.ReadFile(patchedKern)
		if rErr != nil || len(newKern) == 0 {
			return "", nil, nil, apperr.New(apperr.CodeImageRepackFailed, "kptools 未产出有效的修补后内核文件。", patchedKern)
		}
		pb.Kernel = newKern
		pb.Info.KernelSize = uint32(len(newKern))
		injected = append(injected, fmt.Sprintf("kernel (kptools + %s · %d B)", filepath.Base(req.PayloadPath), len(newKern)))
		return "APatch 离线内核修补（kptools + kpimg）", injected, warnings, nil
	}

	// Direct pre-patched APatch kernel replacement mode.
	newKernel, sourceLabel, err := loadKernelPayload(req.PayloadPath)
	if err != nil {
		return "", nil, nil, err
	}
	pb.Kernel = newKernel
	pb.Info.KernelSize = uint32(len(newKernel))
	injected = append(injected, fmt.Sprintf("kernel (APatch 预修补内核 %s · %d B)", sourceLabel, len(newKernel)))
	return "APatch 预修补内核离线替换", injected, warnings, nil
}

func loadKernelPayload(payloadPath string) ([]byte, string, error) {
	cleanPath := filepath.Clean(payloadPath)
	st, err := os.Stat(cleanPath)
	if err != nil {
		return nil, "", apperr.Wrap(apperr.CodeFileNotFound, "无法读取内核载荷文件。", cleanPath, err)
	}
	if st.IsDir() {
		return nil, "", apperr.New(apperr.CodeInvalidPath, "内核载荷应为 Image / Image.gz / Image.lz4 或 AnyKernel3 ZIP 文件，不能是目录。", cleanPath)
	}
	if st.Size() == 0 || st.Size() > 160<<20 {
		return nil, "", apperr.New(apperr.CodeCorruptedInput, "内核载荷文件大小异常（为空或超过 160 MiB）。", cleanPath)
	}

	// Check if ZIP (AnyKernel3 package containing Image / Image.gz / Image.lz4).
	if zr, zErr := zip.OpenReader(cleanPath); zErr == nil {
		defer zr.Close()
		for _, want := range []string{"Image", "Image.gz", "Image.lz4", "Image.gz-dtb", "zImage"} {
			for _, f := range zr.File {
				if strings.EqualFold(filepath.Base(f.Name), want) {
					rc, oErr := f.Open()
					if oErr != nil {
						continue
					}
					const maxKernelBytes = 160 << 20
					data, rErr := io.ReadAll(io.LimitReader(rc, maxKernelBytes+1))
					_ = rc.Close()
					if rErr == nil && len(data) > maxKernelBytes {
						return nil, "", apperr.New(apperr.CodeCorruptedInput, "AnyKernel3 压缩包内内核体积超过 160 MiB 安全上限，已拒绝截断注入。", f.Name)
					}
					if rErr == nil && len(data) > 0 {
						return data, fmt.Sprintf("%s!%s", filepath.Base(cleanPath), f.Name), nil
					}
				}
			}
		}
		return nil, "", apperr.New(apperr.CodeCorruptedInput, "所选 ZIP 中未找到 Image / Image.gz / Image.lz4 / zImage 内核文件。", cleanPath)
	}

	data, err := os.ReadFile(cleanPath)
	if err != nil {
		return nil, "", apperr.Wrap(apperr.CodeCorruptedInput, "读取内核镜像文件失败。", cleanPath, err)
	}
	return data, filepath.Base(cleanPath), nil
}

func extractMajorMinor(banner string) string {
	idx := strings.Index(banner, "Linux version ")
	if idx < 0 {
		return ""
	}
	rest := banner[idx+len("Linux version "):]
	parts := strings.Split(rest, ".")
	if len(parts) < 2 {
		return ""
	}
	return parts[0] + "." + parts[1]
}

// RenderRootInjectMarkdown generates a human-readable Markdown report for a Root injection run.
func RenderRootInjectMarkdown(res *RootInjectResult) string {
	var b strings.Builder
	b.WriteString("# OmniForge 离线 Root 注入报告\n\n")
	b.WriteString(fmt.Sprintf("- **注入方案**：`%s`（%s）\n", res.Provider, res.ModeDescription))
	b.WriteString(fmt.Sprintf("- **原镜像**：`%s`\n", res.InputImagePath))
	b.WriteString(fmt.Sprintf("- **原镜像 SHA-256**：`%s`\n", res.InputSHA256))
	b.WriteString(fmt.Sprintf("- **输出镜像**：`%s`（%d 字节）\n", res.OutputImagePath, res.OutputSize))
	b.WriteString(fmt.Sprintf("- **输出 SHA-256**：`%s`\n", res.OutputSHA256))
	b.WriteString(fmt.Sprintf("- **Boot 头版本**：`v%d` · Ramdisk 格式：`%s`（条目 %d → %d）\n", res.HeaderVersion, res.RamdiskFormat, res.RamdiskEntryBefore, res.RamdiskEntryAfter))
	b.WriteString(fmt.Sprintf("- **内核 Banner**：`%s` → `%s`\n", res.OldKernelBanner, res.NewKernelBanner))
	b.WriteString(fmt.Sprintf("- **回读校验**：`%t` · 完成时间：`%s`\n\n", res.Verified, res.CompletedAt))
	if len(res.InjectedArtifacts) > 0 {
		b.WriteString("## 注入清单\n\n")
		for _, a := range res.InjectedArtifacts {
			b.WriteString(fmt.Sprintf("- %s\n", a))
		}
		b.WriteString("\n")
	}
	if len(res.Warnings) > 0 {
		b.WriteString("## 注意事项与边界提醒\n\n")
		for _, w := range res.Warnings {
			b.WriteString(fmt.Sprintf("- %s\n", w))
		}
	}
	return b.String()
}
