package oppo

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"omniforge/internal/core/apperr"
)

// InspectPackage automatically detects whether inputPath is an OPPO OZIP, Qualcomm OFP,
// OnePlus OPS, or MediaTek OFP package and returns a read-only inspection report.
func InspectPackage(ctx context.Context, inputPath string, opts KeyOptions) (*InspectResult, error) {
	cleanIn := filepath.Clean(inputPath)
	f, err := os.Open(cleanIn)
	if err != nil {
		return nil, apperr.Wrap(apperr.CodeFileNotFound, "无法打开 OPPO / 一加固件包。", cleanIn, err)
	}
	isOZIP := isOZIPFile(f)
	_ = f.Close()

	if isOZIP {
		return InspectOZIP(ctx, cleanIn, opts)
	}
	// If user explicitly requested an OPS MBox, prioritize OPS.
	if opts.MBoxIndex > 0 {
		return InspectOPS(ctx, cleanIn, opts)
	}
	// Try Qualcomm OFP -> OnePlus OPS -> MediaTek OFP in deterministic order.
	if res, qErr := InspectOFPQC(ctx, cleanIn, opts); qErr == nil {
		return res, nil
	}
	if res, oErr := InspectOPS(ctx, cleanIn, opts); oErr == nil {
		return res, nil
	}
	if res, mErr := InspectOFPMTK(ctx, cleanIn, opts); mErr == nil {
		return res, nil
	}
	return nil, apperr.New(
		apperr.CodeUnsupportedFormat,
		"无法识别该文件为有效的 OPPO OFP（高通/联发科）、一加 OPS 或 OZIP 格式，或未匹配到解密密钥。",
		cleanIn,
	)
}

// UnpackPackage auto-detects the package format and streams all decrypted members into outDir.
func UnpackPackage(ctx context.Context, inputPath, outDir string, opts KeyOptions, progress ProgressFunc) (*UnpackManifest, error) {
	insp, err := InspectPackage(ctx, inputPath, opts)
	if err != nil {
		return nil, err
	}
	switch insp.Format {
	case FormatOZIP:
		return UnpackOZIP(ctx, inputPath, outDir, opts, progress)
	case FormatOFPQC:
		return UnpackOFPQC(ctx, inputPath, outDir, opts, progress)
	case FormatOPS:
		return UnpackOPS(ctx, inputPath, outDir, opts, progress)
	case FormatOFPMTK:
		return UnpackOFPMTK(ctx, inputPath, outDir, opts, progress)
	default:
		return nil, apperr.New(apperr.CodeUnsupportedFormat, fmt.Sprintf("暂不支持解包格式：%s", insp.Format), inputPath)
	}
}

// RepackPackage reads the manifest JSON from an unpacked directory and repacks a verified
// OFP (QC or MTK) or OPS container into outDir. OZIP repacking is explicitly rejected with OF-1003.
func RepackPackage(ctx context.Context, unpackedDir, outDir, outName string, progress ProgressFunc) (*RepackResult, error) {
	cleanDir := filepath.Clean(unpackedDir)
	if st, err := os.Stat(cleanDir); err == nil && !st.IsDir() {
		cleanDir = filepath.Dir(cleanDir)
	}

	var manifestPath string
	for _, name := range []string{"ofp-manifest.json", "ops-manifest.json", "ozip-manifest.json"} {
		cand := filepath.Join(cleanDir, name)
		if _, err := os.Stat(cand); err == nil {
			manifestPath = cand
			break
		}
	}
	if manifestPath == "" {
		return nil, apperr.New(apperr.CodeFileNotFound, "未在所选目录中找到 ofp-manifest.json 或 ops-manifest.json，请先使用本插件解包。", cleanDir)
	}

	raw, err := os.ReadFile(manifestPath)
	if err != nil {
		return nil, apperr.Wrap(apperr.CodeCorruptedInput, "无法读取解包清单 JSON。", manifestPath, err)
	}
	var manifest UnpackManifest
	if err := json.Unmarshal(raw, &manifest); err != nil {
		return nil, apperr.Wrap(apperr.CodeCorruptedInput, "解包清单 JSON 格式损坏。", manifestPath, err)
	}
	manifest.ManifestPath = manifestPath

	switch strings.ToLower(strings.TrimSpace(manifest.Format)) {
	case FormatOFPQC:
		return RepackOFPQCFromManifest(ctx, cleanDir, &manifest, outDir, outName, progress)
	case FormatOFPMTK:
		return RepackOFPMTKFromManifest(ctx, cleanDir, &manifest, outDir, outName, progress)
	case FormatOPS:
		return RepackOPSFromManifest(ctx, cleanDir, &manifest, outDir, outName, progress)
	case FormatOZIP:
		return nil, apperr.New(apperr.CodeUnsupportedFormat, "OZIP 为官方签名加密卡刷包，本插件仅提供只读解密提取为标准 ZIP，不伪造官方加密回打包。", manifestPath)
	default:
		return nil, apperr.New(apperr.CodeUnsupportedFormat, fmt.Sprintf("不支持回打包清单格式：%s", manifest.Format), manifestPath)
	}
}
