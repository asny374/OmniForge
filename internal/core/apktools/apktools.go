// Package apktools integrates external Android SDK build-tools (`aapt2`, `zipalign`, `apksigner`)
// for APK resource compilation/linking, 4-byte alignment, and re-signing with a user-supplied keystore.
//
// Security invariant: OmniForge NEVER bundles or generates fake OEM/vendor signing keys.
// Signing always requires an explicit user-supplied keystore, and passwords are passed via
// environment variables (never on the command line or in logs).
package apktools

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"omniforge/internal/core/apperr"
	"omniforge/internal/core/safepath"
	"omniforge/internal/core/toolset"
)

// APKProcessRequest describes an APK resource compile/link, alignment, and re-signing job.
type APKProcessRequest struct {
	// Mode: "sign_only" (align & re-sign an existing modified APK) |
	// "compile_and_sign" (run aapt2 compile + aapt2 link to build/overlay resources, then align & re-sign).
	Mode string `json:"mode"`

	// BaseAPK is the input modified APK (required for "sign_only"; optional for "compile_and_sign"
	// when merging compiled resources.arsc / res/ into an existing APK).
	BaseAPK string `json:"baseApk,omitempty"`

	// aapt2 inputs (required when Mode == "compile_and_sign").
	ResDir       string `json:"resDir,omitempty"`
	ManifestPath string `json:"manifestPath,omitempty"`
	FrameworkAPK string `json:"frameworkApk,omitempty"` // android.jar or framework-res.apk

	// OutputAPK is the destination path for the signed APK (if empty, placed in OutputDir).
	OutputAPK string `json:"outputApk,omitempty"`
	OutputDir string `json:"outputDir,omitempty"`

	// Align enables `zipalign -f -p 4` prior to signing.
	Align bool `json:"align"`

	// User-supplied keystore parameters (required; tool never bundles or generates fake OEM keys).
	KeystorePath string `json:"keystorePath"`
	KeystorePass string `json:"keystorePass"`
	KeyAlias     string `json:"keyAlias,omitempty"`
	KeyPass      string `json:"keyPass,omitempty"`
}

// APKProcessResult summarizes the output of APK compilation, alignment, signing, and verification.
type APKProcessResult struct {
	OutputAPK      string   `json:"outputApk"`
	OutputBytes    int64    `json:"outputBytes"`
	OutputSHA256   string   `json:"outputSha256"`
	Aapt2Used      bool     `json:"aapt2Used"`
	Aligned        bool     `json:"aligned"`
	Verified       bool     `json:"verified"`
	VerifySummary  string   `json:"verifySummary"`
	CertSummary    string   `json:"certSummary,omitempty"`
	Warnings       []string `json:"warnings,omitempty"`
	ToolPaths      map[string]string `json:"toolPaths,omitempty"`
}

// APKVerifyResult summarizes a standalone `apksigner verify` check.
type APKVerifyResult struct {
	APKPath       string `json:"apkPath"`
	Verified      bool   `json:"verified"`
	VerifySummary string `json:"verifySummary"`
	CertSummary   string `json:"certSummary,omitempty"`
	ApksignerPath string `json:"apksignerPath"`
}

// ResolvedTools holds resolved binary paths for an APK processing job.
type ResolvedTools struct {
	Aapt2Path     string
	ZipalignPath  string
	ApksignerPath string
}

func runTool(ctx context.Context, toolPath, workDir string, extraEnv []string, args ...string) (string, error) {
	cmd, err := toolset.BuildExternalToolCommand(ctx, toolPath, args...)
	if err != nil {
		return "", err
	}
	if workDir != "" {
		cmd.Dir = workDir
	}
	if len(extraEnv) > 0 {
		baseEnv := cmd.Env
		if len(baseEnv) == 0 {
			baseEnv = os.Environ()
		}
		cmd.Env = append(baseEnv, extraEnv...)
	}
	var out bytes.Buffer
	cmd.Stdout = &out
	cmd.Stderr = &out
	err = cmd.Run()
	return out.String(), err
}

// ProcessAndSign executes the full aapt2 (optional) -> strip old META-INF sigs -> zipalign (optional)
// -> apksigner sign (user keystore) -> apksigner verify pipeline.
func ProcessAndSign(ctx context.Context, tools ResolvedTools, req APKProcessRequest) (APKProcessResult, error) {
	mode := strings.ToLower(strings.TrimSpace(req.Mode))
	if mode == "" {
		if strings.TrimSpace(req.ResDir) != "" {
			mode = "compile_and_sign"
		} else {
			mode = "sign_only"
		}
	}
	if mode != "sign_only" && mode != "compile_and_sign" {
		return APKProcessResult{}, apperr.New(apperr.CodeInvalidPath, fmt.Sprintf("不支持的 APK 处理模式：%s", mode), mode)
	}

	// Strictly enforce user-supplied keystore (never embed or generate fake OEM keys).
	ksPath := filepath.Clean(strings.TrimSpace(req.KeystorePath))
	if ksPath == "" || ksPath == "." {
		return APKProcessResult{}, apperr.New(
			apperr.CodeInvalidPath,
			"请提供用户自备的签名密钥库（.jks / .keystore / .p12）。OmniForge 不内置也不生成冒充原厂的签名密钥。",
			"",
		)
	}
	if st, err := os.Stat(ksPath); err != nil || st.IsDir() {
		return APKProcessResult{}, apperr.New(apperr.CodeFileNotFound, fmt.Sprintf("指定的签名密钥库文件不存在：%s", ksPath), ksPath)
	}
	if strings.TrimSpace(req.KeystorePass) == "" {
		return APKProcessResult{}, apperr.New(apperr.CodeInvalidPath, "请填写签名密钥库密码（keystore 密码）。", ksPath)
	}
	if strings.TrimSpace(tools.ApksignerPath) == "" {
		return APKProcessResult{}, apperr.New(apperr.CodeToolNotFound, "缺少 apksigner 工具路径，无法执行 APK 重签。", "apksigner")
	}
	if req.Align && strings.TrimSpace(tools.ZipalignPath) == "" {
		return APKProcessResult{}, apperr.New(apperr.CodeToolNotFound, "已启用 4 字节对齐，但缺少 zipalign 工具路径。", "zipalign")
	}

	stageDir, err := os.MkdirTemp("", "omniforge-apk-*")
	if err != nil {
		return APKProcessResult{}, apperr.Wrap(apperr.CodeInternalError, "创建 APK 处理临时目录失败。", "", err)
	}
	defer os.RemoveAll(stageDir)

	usedTools := map[string]string{
		"apksigner": tools.ApksignerPath,
	}
	var warnings []string
	var workingAPK string
	aapt2Used := false

	if mode == "compile_and_sign" {
		if strings.TrimSpace(tools.Aapt2Path) == "" {
			return APKProcessResult{}, apperr.New(apperr.CodeToolNotFound, "资源编译模式需要 aapt2，当前未配置或未找到 aapt2。", "aapt2")
		}
		resDir := filepath.Clean(strings.TrimSpace(req.ResDir))
		manifestPath := filepath.Clean(strings.TrimSpace(req.ManifestPath))
		frameworkAPK := filepath.Clean(strings.TrimSpace(req.FrameworkAPK))
		if st, err := os.Stat(resDir); err != nil || !st.IsDir() {
			return APKProcessResult{}, apperr.New(apperr.CodeFileNotFound, fmt.Sprintf("资源目录 (res) 不存在：%s", resDir), resDir)
		}
		if st, err := os.Stat(manifestPath); err != nil || st.IsDir() {
			return APKProcessResult{}, apperr.New(apperr.CodeFileNotFound, fmt.Sprintf("AndroidManifest.xml 不存在：%s", manifestPath), manifestPath)
		}
		if frameworkAPK == "" || frameworkAPK == "." {
			return APKProcessResult{}, apperr.New(apperr.CodeInvalidPath, "aapt2 link 需要指定平台框架包（android.jar 或 framework-res.apk）。", "")
		}
		if st, err := os.Stat(frameworkAPK); err != nil || st.IsDir() {
			return APKProcessResult{}, apperr.New(apperr.CodeFileNotFound, fmt.Sprintf("平台框架包不存在：%s", frameworkAPK), frameworkAPK)
		}

		usedTools["aapt2"] = tools.Aapt2Path
		compiledZip := filepath.Join(stageDir, "compiled_res.zip")
		if out, err := runTool(ctx, tools.Aapt2Path, stageDir, nil, "compile", "--dir", resDir, "-o", compiledZip); err != nil {
			return APKProcessResult{}, apperr.Wrap(apperr.CodeImageRepackFailed, fmt.Sprintf("aapt2 compile 失败：%s", trimToolOutput(out)), resDir, err)
		}
		linkedAPK := filepath.Join(stageDir, "linked.apk")
		linkArgs := []string{
			"link",
			"-o", linkedAPK,
			"-I", frameworkAPK,
			"--manifest", manifestPath,
			"--auto-add-overlay",
			compiledZip,
		}
		if out, err := runTool(ctx, tools.Aapt2Path, stageDir, nil, linkArgs...); err != nil {
			return APKProcessResult{}, apperr.Wrap(apperr.CodeImageRepackFailed, fmt.Sprintf("aapt2 link 失败：%s", trimToolOutput(out)), manifestPath, err)
		}
		aapt2Used = true

		if strings.TrimSpace(req.BaseAPK) != "" {
			baseClean := filepath.Clean(strings.TrimSpace(req.BaseAPK))
			if st, err := os.Stat(baseClean); err != nil || st.IsDir() {
				return APKProcessResult{}, apperr.New(apperr.CodeFileNotFound, fmt.Sprintf("基础 APK 文件不存在：%s", baseClean), baseClean)
			}
			mergedAPK := filepath.Join(stageDir, "merged.apk")
			if err := mergeLinkedResourcesIntoBaseAPK(baseClean, linkedAPK, mergedAPK); err != nil {
				return APKProcessResult{}, err
			}
			workingAPK = mergedAPK
		} else {
			workingAPK = linkedAPK
		}
	} else {
		baseClean := filepath.Clean(strings.TrimSpace(req.BaseAPK))
		if baseClean == "" || baseClean == "." {
			return APKProcessResult{}, apperr.New(apperr.CodeInvalidPath, "请选择要对齐或重签的 APK 文件。", "")
		}
		if st, err := os.Stat(baseClean); err != nil || st.IsDir() {
			return APKProcessResult{}, apperr.New(apperr.CodeFileNotFound, fmt.Sprintf("指定的 APK 文件不存在：%s", baseClean), baseClean)
		}
		strippedAPK := filepath.Join(stageDir, "unsigned.apk")
		if err := stripOldAPKSignatures(baseClean, strippedAPK); err != nil {
			return APKProcessResult{}, err
		}
		workingAPK = strippedAPK
	}

	aligned := false
	if req.Align {
		usedTools["zipalign"] = tools.ZipalignPath
		alignedAPK := filepath.Join(stageDir, "aligned.apk")
		if out, err := runTool(ctx, tools.ZipalignPath, stageDir, nil, "-f", "-p", "4", workingAPK, alignedAPK); err != nil {
			return APKProcessResult{}, apperr.Wrap(apperr.CodeImageRepackFailed, fmt.Sprintf("zipalign 对齐失败：%s", trimToolOutput(out)), workingAPK, err)
		}
		workingAPK = alignedAPK
		aligned = true
	}

	outAPK, err := resolveAPKOutputPath(req)
	if err != nil {
		return APKProcessResult{}, err
	}
	if err := os.MkdirAll(filepath.Dir(outAPK), 0o755); err != nil {
		return APKProcessResult{}, apperr.Wrap(apperr.CodeInvalidPath, "无法创建 APK 输出目录。", filepath.Dir(outAPK), err)
	}

	stagedSigned := filepath.Join(stageDir, "signed.apk")
	signArgs := []string{
		"sign",
		"--ks", ksPath,
		"--ks-pass", "env:OMNIFORGE_KS_PASS",
	}
	extraEnv := []string{"OMNIFORGE_KS_PASS=" + req.KeystorePass}
	if alias := strings.TrimSpace(req.KeyAlias); alias != "" {
		signArgs = append(signArgs, "--ks-key-alias", alias)
	}
	if keyPass := strings.TrimSpace(req.KeyPass); keyPass != "" {
		signArgs = append(signArgs, "--key-pass", "env:OMNIFORGE_KEY_PASS")
		extraEnv = append(extraEnv, "OMNIFORGE_KEY_PASS="+keyPass)
	}
	signArgs = append(signArgs, "--out", stagedSigned, workingAPK)

	if out, err := runTool(ctx, tools.ApksignerPath, stageDir, extraEnv, signArgs...); err != nil {
		return APKProcessResult{}, apperr.Wrap(apperr.CodeImageRepackFailed, fmt.Sprintf("apksigner 签名失败：%s", trimToolOutput(out)), ksPath, err)
	}

	verifyRes, err := VerifyAPK(ctx, tools.ApksignerPath, stagedSigned)
	if err != nil || !verifyRes.Verified {
		if err != nil {
			return APKProcessResult{}, err
		}
		return APKProcessResult{}, apperr.New(apperr.CodeImageRepackFailed, fmt.Sprintf("apksigner verify 未通过：%s", verifyRes.VerifySummary), stagedSigned)
	}

	signedBytes, err := os.ReadFile(stagedSigned)
	if err != nil {
		return APKProcessResult{}, apperr.Wrap(apperr.CodeImageRepackFailed, "读取签名后 APK 失败。", stagedSigned, err)
	}
	if err := safepath.WriteFileInRoot(filepath.Dir(outAPK), outAPK, signedBytes, 0o644); err != nil {
		return APKProcessResult{}, apperr.Wrap(apperr.CodeImageRepackFailed, "写入最终签名 APK 失败。", outAPK, err)
	}
	sum := sha256.Sum256(signedBytes)

	warnings = append(warnings, "已使用用户自备 keystore 重签并通过 apksigner verify；若为系统特权 APK（sharedUserId / platform 签名），能否被目标系统接受取决于系统签名策略与核心破解状态。")

	return APKProcessResult{
		OutputAPK:     outAPK,
		OutputBytes:   int64(len(signedBytes)),
		OutputSHA256:  hex.EncodeToString(sum[:]),
		Aapt2Used:     aapt2Used,
		Aligned:       aligned,
		Verified:      true,
		VerifySummary: verifyRes.VerifySummary,
		CertSummary:   verifyRes.CertSummary,
		Warnings:      warnings,
		ToolPaths:     usedTools,
	}, nil
}

// VerifyAPK executes `apksigner verify --verbose --print-certs <apkPath>`.
func VerifyAPK(ctx context.Context, apksignerPath, apkPath string) (APKVerifyResult, error) {
	cleanAPK := filepath.Clean(strings.TrimSpace(apkPath))
	if cleanAPK == "" || cleanAPK == "." {
		return APKVerifyResult{}, apperr.New(apperr.CodeInvalidPath, "请选择要校验签名的 APK 文件。", "")
	}
	if st, err := os.Stat(cleanAPK); err != nil || st.IsDir() {
		return APKVerifyResult{}, apperr.New(apperr.CodeFileNotFound, fmt.Sprintf("APK 文件不存在：%s", cleanAPK), cleanAPK)
	}
	if strings.TrimSpace(apksignerPath) == "" {
		return APKVerifyResult{}, apperr.New(apperr.CodeToolNotFound, "缺少 apksigner 工具路径。", "apksigner")
	}
	out, err := runTool(ctx, apksignerPath, filepath.Dir(cleanAPK), nil, "verify", "--verbose", "--print-certs", cleanAPK)
	trimmed := strings.TrimSpace(out)
	if err != nil {
		return APKVerifyResult{
			APKPath:       cleanAPK,
			Verified:      false,
			VerifySummary: trimToolOutput(trimmed),
			ApksignerPath: apksignerPath,
		}, apperr.Wrap(apperr.CodeImageRepackFailed, fmt.Sprintf("apksigner verify 校验失败：%s", trimToolOutput(trimmed)), cleanAPK, err)
	}

	var certLines []string
	for _, line := range strings.Split(strings.ReplaceAll(trimmed, "\r\n", "\n"), "\n") {
		l := strings.TrimSpace(line)
		if strings.HasPrefix(l, "Signer #") {
			certLines = append(certLines, l)
		}
	}
	return APKVerifyResult{
		APKPath:       cleanAPK,
		Verified:      true,
		VerifySummary: trimToolOutput(trimmed),
		CertSummary:   strings.Join(certLines, "\n"),
		ApksignerPath: apksignerPath,
	}, nil
}

func resolveAPKOutputPath(req APKProcessRequest) (string, error) {
	if out := strings.TrimSpace(req.OutputAPK); out != "" {
		return filepath.Clean(out), nil
	}
	outDir := strings.TrimSpace(req.OutputDir)
	if outDir == "" {
		if base := strings.TrimSpace(req.BaseAPK); base != "" {
			outDir = filepath.Dir(filepath.Clean(base))
		} else {
			return "", apperr.New(apperr.CodeInvalidPath, "请指定输出 APK 路径或输出目录。", "")
		}
	}
	stem := "compiled"
	if base := strings.TrimSpace(req.BaseAPK); base != "" {
		stem = strings.TrimSuffix(filepath.Base(base), filepath.Ext(base))
		if stem == "" {
			stem = "app"
		}
	}
	return filepath.Join(filepath.Clean(outDir), stem+"-signed.apk"), nil
}

func isSignatureMetaEntry(name string) bool {
	norm := strings.ToUpper(strings.ReplaceAll(name, "\\", "/"))
	if !strings.HasPrefix(norm, "META-INF/") {
		return false
	}
	if norm == "META-INF/MANIFEST.MF" {
		return true
	}
	return strings.HasSuffix(norm, ".SF") ||
		strings.HasSuffix(norm, ".RSA") ||
		strings.HasSuffix(norm, ".DSA") ||
		strings.HasSuffix(norm, ".EC")
}

func stripOldAPKSignatures(srcAPK, dstAPK string) error {
	zr, err := zip.OpenReader(srcAPK)
	if err != nil {
		return apperr.Wrap(apperr.CodeCorruptedInput, "无法打开输入 APK（非合法 ZIP 归档）。", srcAPK, err)
	}
	defer zr.Close()

	out, err := os.Create(dstAPK)
	if err != nil {
		return apperr.Wrap(apperr.CodeImageRepackFailed, "创建临时未签名 APK 失败。", dstAPK, err)
	}
	zw := zip.NewWriter(out)
	for _, f := range zr.File {
		if isSignatureMetaEntry(f.Name) {
			continue
		}
		if err := copyZipEntry(zw, f); err != nil {
			_ = zw.Close()
			_ = out.Close()
			return err
		}
	}
	if err := zw.Close(); err != nil {
		_ = out.Close()
		return err
	}
	return out.Close()
}

// mergeLinkedResourcesIntoBaseAPK copies all non-signature entries from baseAPK while
// replacing AndroidManifest.xml, resources.arsc, and any matching res/* files from linkedAPK.
func mergeLinkedResourcesIntoBaseAPK(baseAPK, linkedAPK, dstAPK string) error {
	baseZR, err := zip.OpenReader(baseAPK)
	if err != nil {
		return apperr.Wrap(apperr.CodeCorruptedInput, "无法打开基础 APK。", baseAPK, err)
	}
	defer baseZR.Close()

	linkedZR, err := zip.OpenReader(linkedAPK)
	if err != nil {
		return apperr.Wrap(apperr.CodeCorruptedInput, "无法打开 aapt2 link 产出的资源 APK。", linkedAPK, err)
	}
	defer linkedZR.Close()

	override := make(map[string]*zip.File, len(linkedZR.File))
	for _, lf := range linkedZR.File {
		if isSignatureMetaEntry(lf.Name) {
			continue
		}
		override[lf.Name] = lf
	}

	out, err := os.Create(dstAPK)
	if err != nil {
		return err
	}
	zw := zip.NewWriter(out)

	written := make(map[string]bool)
	for _, bf := range baseZR.File {
		if isSignatureMetaEntry(bf.Name) {
			continue
		}
		if lf, ok := override[bf.Name]; ok {
			if err := copyZipEntry(zw, lf); err != nil {
				_ = zw.Close()
				_ = out.Close()
				return err
			}
			written[bf.Name] = true
			continue
		}
		if err := copyZipEntry(zw, bf); err != nil {
			_ = zw.Close()
			_ = out.Close()
			return err
		}
		written[bf.Name] = true
	}
	for _, lf := range linkedZR.File {
		if isSignatureMetaEntry(lf.Name) || written[lf.Name] {
			continue
		}
		if err := copyZipEntry(zw, lf); err != nil {
			_ = zw.Close()
			_ = out.Close()
			return err
		}
		written[lf.Name] = true
	}
	if err := zw.Close(); err != nil {
		_ = out.Close()
		return err
	}
	return out.Close()
}

func copyZipEntry(zw *zip.Writer, f *zip.File) error {
	hdr := f.FileHeader
	// Keep resources.arsc uncompressed (STORE) for Android R+ compatibility.
	if strings.EqualFold(hdr.Name, "resources.arsc") {
		hdr.Method = zip.Store
	}
	w, err := zw.CreateHeader(&hdr)
	if err != nil {
		return err
	}
	rc, err := f.Open()
	if err != nil {
		return err
	}
	defer rc.Close()
	_, err = io.Copy(w, rc)
	return err
}

func trimToolOutput(s string) string {
	s = strings.TrimSpace(s)
	if len(s) > 1200 {
		return s[:1200] + "..."
	}
	return s
}
