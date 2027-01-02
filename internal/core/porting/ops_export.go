package porting

import (
	"archive/zip"
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"omniforge/internal/core/apperr"
	"omniforge/internal/core/sparse"
	"omniforge/internal/core/sysinfo"
)

// ExportDSUZip packages selected partition .img files into a DSU-compatible zip archive
// without ever overwriting existing output archives.
func ExportDSUZip(imagePaths []string, desiredZipPath string) (string, error) {
	if len(imagePaths) == 0 {
		return "", apperr.New(apperr.CodeInvalidPath, "导出 DSU 包至少需要一个分区镜像（如 system.img）。", "")
	}
	f, outPath, _, err := sysinfo.ReserveUniqueFile(desiredZipPath, 0o644)
	if err != nil {
		return "", apperr.Wrap(apperr.CodeStateSaveFailed, "创建 DSU 压缩包失败。", desiredZipPath, err)
	}
	zw := zip.NewWriter(f)
	for _, img := range imagePaths {
		if err := addFileToZip(zw, img, filepath.Base(img), zip.Store); err != nil {
			_ = zw.Close()
			_ = f.Close()
			_ = os.Remove(outPath)
			return "", err
		}
	}
	if err := zw.Close(); err != nil {
		_ = f.Close()
		_ = os.Remove(outPath)
		return "", err
	}
	if err := f.Close(); err != nil {
		_ = os.Remove(outPath)
		return "", err
	}
	return outPath, nil
}

type recoveryPartitionEntry struct {
	Part      string
	ImageName string
	SizeLabel string
}

func shellSingleQuote(s string) string {
	clean := strings.ReplaceAll(s, "\r", "")
	clean = strings.ReplaceAll(clean, "\n", " ")
	return "'" + strings.ReplaceAll(clean, "'", `'\''`) + "'"
}

func sanitizeBatchText(s string) string {
	r := strings.NewReplacer("\r", "", "\n", " ", `"`, "'", "%", "%%", "&", " ", "|", " ", "<", " ", ">", " ", "^", " ")
	return strings.TrimSpace(r.Replace(s))
}

func buildRecoveryUpdateBinary(boardName string, entries []recoveryPartitionEntry) string {
	var sb strings.Builder
	sb.WriteString("#!/sbin/sh\n")
	sb.WriteString("# OmniForge Recovery Flashable Installer (AnyKernel-style shell update-binary)\n")
	sb.WriteString("# Requires a custom recovery (TWRP / OrangeFox); stock recovery is NOT supported.\n\n")
	sb.WriteString("PATH=\"/sbin:/system/bin:/system/xbin:/vendor/bin:/usr/bin:/bin:$PATH\"\n")
	sb.WriteString("export PATH\n\n")
	sb.WriteString("OUTFD=\"$2\"\n")
	sb.WriteString("ZIPFILE=\"$3\"\n")
	sb.WriteString("WORKDIR=\"/tmp/omniforge\"\n")
	sb.WriteString("FLASHED=\"\"\n\n")

	sb.WriteString("ui_print() {\n")
	sb.WriteString("  if [ -n \"$OUTFD\" ] && [ -e \"/proc/self/fd/$OUTFD\" ]; then\n")
	sb.WriteString("    printf 'ui_print %s\\nui_print\\n' \"$1\" > \"/proc/self/fd/$OUTFD\"\n")
	sb.WriteString("  else\n")
	sb.WriteString("    printf '%s\\n' \"$1\"\n")
	sb.WriteString("  fi\n")
	sb.WriteString("}\n\n")

	sb.WriteString("cleanup() {\n")
	sb.WriteString("  if [ -d \"$WORKDIR\" ]; then\n")
	sb.WriteString("    rm -rf \"$WORKDIR\"\n")
	sb.WriteString("  fi\n")
	sb.WriteString("}\n\n")

	sb.WriteString("abort() {\n")
	sb.WriteString("  ui_print \"ERROR: $1\"\n")
	sb.WriteString("  if [ -n \"$FLASHED\" ]; then\n")
	sb.WriteString("    ui_print \"Already flashed partitions before failure: $FLASHED\"\n")
	sb.WriteString("  else\n")
	sb.WriteString("    ui_print \"No partitions were flashed before failure.\"\n")
	sb.WriteString("  fi\n")
	sb.WriteString("  cleanup\n")
	sb.WriteString("  exit 1\n")
	sb.WriteString("}\n\n")

	sb.WriteString("if [ -z \"$OUTFD\" ] || [ -z \"$ZIPFILE\" ]; then\n")
	sb.WriteString("  abort \"Invalid recovery arguments (expected: update-binary <ver> <fd> <zip>).\"\n")
	sb.WriteString("fi\n\n")
	sb.WriteString("if [ ! -f \"$ZIPFILE\" ]; then\n")
	sb.WriteString("  abort \"Zip package not found: $ZIPFILE\"\n")
	sb.WriteString("fi\n\n")

	sb.WriteString("ui_print \"========================================\"\n")
	fmt.Fprintf(&sb, "ui_print %s\n", shellSingleQuote("OmniForge Porting Package: "+strings.TrimSpace(boardName)))
	sb.WriteString("ui_print \"Custom Recovery Installer (TWRP / OrangeFox)\"\n")
	sb.WriteString("ui_print \"========================================\"\n\n")

	sb.WriteString("cleanup\n")
	sb.WriteString("mkdir -p \"$WORKDIR\"\n")
	sb.WriteString("if [ \"$?\" -ne 0 ]; then\n")
	sb.WriteString("  abort \"Failed to create temp directory: $WORKDIR\"\n")
	sb.WriteString("fi\n\n")

	sb.WriteString("ui_print \"Extracting images/ to $WORKDIR ...\"\n")
	sb.WriteString("unzip -o \"$ZIPFILE\" \"images/*\" -d \"$WORKDIR\"\n")
	sb.WriteString("RC=\"$?\"\n")
	sb.WriteString("if [ \"$RC\" -ne 0 ]; then\n")
	sb.WriteString("  abort \"Failed to extract images/ from zip (unzip exit $RC).\"\n")
	sb.WriteString("fi\n\n")

	sb.WriteString("# Detect current A/B slot suffix via getprop, falling back to /dev/block/by-name/*_a probe.\n")
	sb.WriteString("SLOT=\"$(getprop ro.boot.slot_suffix 2>/dev/null)\"\n")
	sb.WriteString("case \"$SLOT\" in\n")
	sb.WriteString("  a|b) SLOT=\"_$SLOT\" ;;\n")
	sb.WriteString("  _a|_b) ;;\n")
	sb.WriteString("  *) SLOT=\"\" ;;\n")
	sb.WriteString("esac\n")
	sb.WriteString("if [ -z \"$SLOT\" ]; then\n")
	sb.WriteString("  if [ -e \"/dev/block/by-name/boot_a\" ] || [ -e \"/dev/block/by-name/system_a\" ] || [ -e \"/dev/block/by-name/vbmeta_a\" ]; then\n")
	sb.WriteString("    SLOT=\"_a\"\n")
	sb.WriteString("  fi\n")
	sb.WriteString("fi\n\n")
	sb.WriteString("if [ -n \"$SLOT\" ]; then\n")
	sb.WriteString("  ui_print \"Detected A/B slot suffix: $SLOT\"\n")
	sb.WriteString("else\n")
	sb.WriteString("  ui_print \"Detected slot layout: A-only (no slot suffix)\"\n")
	sb.WriteString("fi\n\n")

	sb.WriteString("resolve_target() {\n")
	sb.WriteString("  PART=\"$1\"\n")
	sb.WriteString("  if [ \"$PART\" = \"super\" ]; then\n")
	sb.WriteString("    if [ -e \"/dev/block/by-name/super\" ]; then\n")
	sb.WriteString("      printf '%s' \"/dev/block/by-name/super\"\n")
	sb.WriteString("      return 0\n")
	sb.WriteString("    fi\n")
	sb.WriteString("    return 1\n")
	sb.WriteString("  fi\n\n")
	sb.WriteString("  EFF_SLOT=\"$SLOT\"\n")
	sb.WriteString("  if [ -z \"$EFF_SLOT\" ] && [ -e \"/dev/block/by-name/${PART}_a\" ]; then\n")
	sb.WriteString("    EFF_SLOT=\"_a\"\n")
	sb.WriteString("  fi\n\n")
	sb.WriteString("  if [ -n \"$EFF_SLOT\" ] && [ -e \"/dev/block/by-name/${PART}${EFF_SLOT}\" ]; then\n")
	sb.WriteString("    printf '%s' \"/dev/block/by-name/${PART}${EFF_SLOT}\"\n")
	sb.WriteString("    return 0\n")
	sb.WriteString("  fi\n")
	sb.WriteString("  if [ -e \"/dev/block/by-name/${PART}\" ]; then\n")
	sb.WriteString("    printf '%s' \"/dev/block/by-name/${PART}\"\n")
	sb.WriteString("    return 0\n")
	sb.WriteString("  fi\n")
	sb.WriteString("  if [ -n \"$EFF_SLOT\" ] && [ -e \"/dev/block/mapper/${PART}${EFF_SLOT}\" ]; then\n")
	sb.WriteString("    printf '%s' \"/dev/block/mapper/${PART}${EFF_SLOT}\"\n")
	sb.WriteString("    return 0\n")
	sb.WriteString("  fi\n")
	sb.WriteString("  if [ -e \"/dev/block/mapper/${PART}\" ]; then\n")
	sb.WriteString("    printf '%s' \"/dev/block/mapper/${PART}\"\n")
	sb.WriteString("    return 0\n")
	sb.WriteString("  fi\n")
	sb.WriteString("  return 1\n")
	sb.WriteString("}\n\n")

	sb.WriteString("flash_partition() {\n")
	sb.WriteString("  PART=\"$1\"\n")
	sb.WriteString("  IMG_NAME=\"$2\"\n")
	sb.WriteString("  SIZE_LABEL=\"$3\"\n")
	sb.WriteString("  IMG_PATH=\"$WORKDIR/images/$IMG_NAME\"\n\n")
	sb.WriteString("  if [ ! -f \"$IMG_PATH\" ]; then\n")
	sb.WriteString("    abort \"Extracted image missing for partition '$PART': $IMG_PATH\"\n")
	sb.WriteString("  fi\n\n")
	sb.WriteString("  TARGET=\"$(resolve_target \"$PART\")\"\n")
	sb.WriteString("  if [ \"$?\" -ne 0 ] || [ -z \"$TARGET\" ]; then\n")
	sb.WriteString("    abort \"Target block device not found for partition '$PART' (checked /dev/block/by-name/${PART}${SLOT} and /dev/block/by-name/${PART}).\"\n")
	sb.WriteString("  fi\n\n")
	sb.WriteString("  ui_print \"Flashing $PART ($SIZE_LABEL) -> $TARGET ...\"\n")
	sb.WriteString("  dd if=\"$IMG_PATH\" of=\"$TARGET\" bs=1048576\n")
	sb.WriteString("  RC=\"$?\"\n")
	sb.WriteString("  if [ \"$RC\" -ne 0 ]; then\n")
	sb.WriteString("    abort \"dd failed while flashing '$PART' to '$TARGET' (exit $RC).\"\n")
	sb.WriteString("  fi\n\n")
	sb.WriteString("  if [ -n \"$FLASHED\" ]; then\n")
	sb.WriteString("    FLASHED=\"$FLASHED, $PART\"\n")
	sb.WriteString("  else\n")
	sb.WriteString("    FLASHED=\"$PART\"\n")
	sb.WriteString("  fi\n")
	sb.WriteString("  ui_print \"OK: $PART flashed.\"\n")
	sb.WriteString("}\n\n")

	sb.WriteString("# Partition flash list\n")
	for _, ent := range entries {
		fmt.Fprintf(&sb, "flash_partition %s %s %s\n",
			shellSingleQuote(ent.Part),
			shellSingleQuote(ent.ImageName),
			shellSingleQuote(ent.SizeLabel),
		)
	}
	sb.WriteString("\nsync\n")
	sb.WriteString("cleanup\n")
	sb.WriteString("ui_print \"Done. Flashed partitions: $FLASHED\"\n")
	sb.WriteString("exit 0\n")
	return sb.String()
}

// ExportRecoveryZip packages selected partition images + an executable AnyKernel-style shell
// update-binary installer into a custom Recovery (TWRP / OrangeFox) flashable zip.
func ExportRecoveryZip(imagePaths []string, desiredZipPath, boardName string) (string, error) {
	if len(imagePaths) == 0 {
		return "", apperr.New(apperr.CodeInvalidPath, "导出卡刷包至少需要一个分区镜像。", "")
	}
	f, outPath, _, err := sysinfo.ReserveUniqueFile(desiredZipPath, 0o644)
	if err != nil {
		return "", apperr.Wrap(apperr.CodeStateSaveFailed, "创建卡刷包失败。", desiredZipPath, err)
	}
	zw := zip.NewWriter(f)

	entries := make([]recoveryPartitionEntry, 0, len(imagePaths))
	var tempRawDirs []string
	defer func() {
		for _, d := range tempRawDirs {
			_ = os.RemoveAll(d)
		}
	}()

	for _, img := range imagePaths {
		info, statErr := os.Stat(img)
		if statErr != nil {
			_ = zw.Close()
			_ = f.Close()
			_ = os.Remove(outPath)
			return "", apperr.Wrap(apperr.CodeFileNotFound, "打包卡刷包时无法读取镜像文件。", img, statErr)
		}
		base := filepath.Base(img)
		part := normalizePartName(base)
		packSrc := img
		packSize := info.Size()

		// Critical safety check: Recovery `dd` writes raw blocks directly and CANNOT unpack Android Sparse images.
		// Automatically convert sparse images to raw before embedding into images/ so flashing never bricks partitions.
		if _, isSparse, spErr := sparse.Inspect(img); spErr == nil && isSparse {
			tmpDir, tmpErr := os.MkdirTemp(filepath.Dir(outPath), ".omniforge-raw-*")
			if tmpErr != nil {
				_ = zw.Close()
				_ = f.Close()
				_ = os.Remove(outPath)
				return "", apperr.Wrap(apperr.CodeStateSaveFailed, "创建临时 Raw 转换目录失败（Sparse 转 Raw）。", img, tmpErr)
			}
			tempRawDirs = append(tempRawDirs, tmpDir)
			tmpPath := filepath.Join(tmpDir, base)
			if err := sparse.UnsparseToFile(context.Background(), img, tmpPath, nil); err != nil {
				_ = zw.Close()
				_ = f.Close()
				_ = os.Remove(outPath)
				return "", apperr.Wrap(apperr.CodeCorruptedInput, fmt.Sprintf("卡刷包打包前将 Sparse 镜像转为 Raw 失败：%s", base), img, err)
			}
			if rawInfo, rStatErr := os.Stat(tmpPath); rStatErr == nil {
				packSize = rawInfo.Size()
			}
			packSrc = tmpPath
		}

		if err := addFileToZip(zw, packSrc, "images/"+base, zip.Store); err != nil {
			_ = zw.Close()
			_ = f.Close()
			_ = os.Remove(outPath)
			return "", err
		}
		entries = append(entries, recoveryPartitionEntry{
			Part:      part,
			ImageName: base,
			SizeLabel: sysinfo.FormatBytesHuman(uint64(max(int64(0), packSize))),
		})
	}

	updateBinary := buildRecoveryUpdateBinary(boardName, entries)
	hdr := &zip.FileHeader{
		Name:   "META-INF/com/google/android/update-binary",
		Method: zip.Deflate,
	}
	hdr.SetMode(0o755)
	w, wErr := zw.CreateHeader(hdr)
	if wErr != nil {
		_ = zw.Close()
		_ = f.Close()
		_ = os.Remove(outPath)
		return "", apperr.Wrap(apperr.CodeStateSaveFailed, "写入卡刷包 update-binary 失败。", outPath, wErr)
	}
	if _, wErr = w.Write([]byte(updateBinary)); wErr != nil {
		_ = zw.Close()
		_ = f.Close()
		_ = os.Remove(outPath)
		return "", apperr.Wrap(apperr.CodeStateSaveFailed, "写入卡刷包 update-binary 内容失败。", outPath, wErr)
	}

	if err := zw.Close(); err != nil {
		_ = f.Close()
		_ = os.Remove(outPath)
		return "", err
	}
	if err := f.Close(); err != nil {
		_ = os.Remove(outPath)
		return "", err
	}
	return outPath, nil
}

// FastbootExportOptions controls additional safety scripts generated alongside flash_all.bat/.sh.
type FastbootExportOptions struct {
	InactiveSlotSafe bool `json:"inactiveSlotSafe"`
	IncludeWipeData  bool `json:"includeWipeData"`
}

// ExportFastbootFolder creates a fastboot-flashable directory containing images/ + flash_all.bat + flash_all.sh.
// Both scripts flash the current active slot by default and accept optional slot arguments (a / b / all),
// while keeping super partition un-suffixed.
func ExportFastbootFolder(imagePaths []string, desiredDir, boardName string) (string, error) {
	return ExportFastbootFolderWithOptions(imagePaths, desiredDir, boardName, FastbootExportOptions{})
}

// ExportFastbootFolderWithOptions exports a fastboot folder and optionally generates A/B inactive-slot
// safe-flashing scripts (flash_inactive_slot.bat/.sh) plus rollback templates (rollback_original.bat/.sh).
func ExportFastbootFolderWithOptions(imagePaths []string, desiredDir, boardName string, opts FastbootExportOptions) (string, error) {
	if len(imagePaths) == 0 {
		return "", apperr.New(apperr.CodeInvalidPath, "导出线刷包至少需要一个分区镜像。", "")
	}
	outDir, _, err := sysinfo.ReserveUniqueDir(desiredDir)
	if err != nil {
		return "", err
	}
	committed := false
	defer func() {
		if !committed {
			_ = os.RemoveAll(outDir)
		}
	}()
	imgDir := filepath.Join(outDir, "images")
	if err := os.MkdirAll(imgDir, 0o755); err != nil {
		return "", apperr.Wrap(apperr.CodeStateSaveFailed, "无法创建线刷包输出目录。", imgDir, err)
	}

	safeBatBoard := sanitizeBatchText(boardName)
	var bat, sh strings.Builder

	bat.WriteString("@echo off\r\n")
	bat.WriteString("setlocal\r\n")
	fmt.Fprintf(&bat, "rem OmniForge Porting Fastboot Package: %s\r\n", safeBatBoard)
	bat.WriteString("rem Slot usage (A/B & A-only):\r\n")
	bat.WriteString("rem   flash_all.bat          -> flash current active slot (default)\r\n")
	bat.WriteString("rem   flash_all.bat a        -> flash slot _a (fastboot flash <part>_a ...)\r\n")
	bat.WriteString("rem   flash_all.bat b        -> flash slot _b (fastboot flash <part>_b ...)\r\n")
	bat.WriteString("rem   flash_all.bat all      -> flash both slots (fastboot --slot=all flash <part> ...)\r\n")
	bat.WriteString("rem Note: super partition has no slot suffix and is always flashed as \"fastboot flash super\".\r\n\r\n")
	bat.WriteString("set \"SLOT_ARG=%~1\"\r\n")
	bat.WriteString("set \"SLOT_SUFFIX=\"\r\n")
	bat.WriteString("set \"SLOT_FLAG=\"\r\n")
	bat.WriteString("if /I \"%SLOT_ARG%\"==\"a\" set \"SLOT_SUFFIX=_a\"\r\n")
	bat.WriteString("if /I \"%SLOT_ARG%\"==\"_a\" set \"SLOT_SUFFIX=_a\"\r\n")
	bat.WriteString("if /I \"%SLOT_ARG%\"==\"b\" set \"SLOT_SUFFIX=_b\"\r\n")
	bat.WriteString("if /I \"%SLOT_ARG%\"==\"_b\" set \"SLOT_SUFFIX=_b\"\r\n")
	bat.WriteString("if /I \"%SLOT_ARG%\"==\"all\" set \"SLOT_FLAG=--slot=all \"\r\n")
	bat.WriteString("if not \"%SLOT_ARG%\"==\"\" if \"%SLOT_SUFFIX%\"==\"\" if \"%SLOT_FLAG%\"==\"\" (\r\n")
	bat.WriteString("  echo Unsupported slot argument: %SLOT_ARG% ^(use: a, b, all, or omit for current slot^)\r\n")
	bat.WriteString("  exit /b 1\r\n")
	bat.WriteString(")\r\n\r\n")
	fmt.Fprintf(&bat, "echo OmniForge Porting Fastboot Package: %s\r\n", safeBatBoard)
	bat.WriteString("if not \"%SLOT_SUFFIX%\"==\"\" echo Target slot: %SLOT_SUFFIX%\r\n")
	bat.WriteString("if not \"%SLOT_FLAG%\"==\"\" echo Target slot: all slots (--slot=all)\r\n")
	bat.WriteString("if \"%SLOT_ARG%\"==\"\" echo Target slot: current active slot (default)\r\n\r\n")

	sh.WriteString("#!/usr/bin/env sh\n")
	fmt.Fprintf(&sh, "# OmniForge Porting Fastboot Package: %s\n", strings.ReplaceAll(boardName, "\n", " "))
	sh.WriteString("# Slot usage (A/B & A-only):\n")
	sh.WriteString("#   ./flash_all.sh          -> flash current active slot (default)\n")
	sh.WriteString("#   ./flash_all.sh a        -> flash slot _a (fastboot flash <part>_a ...)\n")
	sh.WriteString("#   ./flash_all.sh b        -> flash slot _b (fastboot flash <part>_b ...)\n")
	sh.WriteString("#   ./flash_all.sh all      -> flash both slots (fastboot --slot=all flash <part> ...)\n")
	sh.WriteString("# Note: super partition has no slot suffix and is always flashed as \"fastboot flash super\".\n\n")
	sh.WriteString("SCRIPT_DIR=\"$(dirname \"$0\")\"\n")
	sh.WriteString("SLOT_ARG=\"$1\"\n")
	sh.WriteString("SLOT_SUFFIX=\"\"\n")
	sh.WriteString("SLOT_MODE=\"current\"\n\n")
	sh.WriteString("case \"$SLOT_ARG\" in\n")
	sh.WriteString("  \"\") ;;\n")
	sh.WriteString("  a|A|_a|_A) SLOT_SUFFIX=\"_a\"; SLOT_MODE=\"slot _a\" ;;\n")
	sh.WriteString("  b|B|_b|_B) SLOT_SUFFIX=\"_b\"; SLOT_MODE=\"slot _b\" ;;\n")
	sh.WriteString("  all|ALL) SLOT_MODE=\"all\" ;;\n")
	sh.WriteString("  *)\n")
	sh.WriteString("    echo \"Unsupported slot argument: $SLOT_ARG (use: a, b, all, or omit for current slot)\" >&2\n")
	sh.WriteString("    exit 1\n")
	sh.WriteString("    ;;\n")
	sh.WriteString("esac\n\n")
	sh.WriteString("flash_fb() {\n")
	sh.WriteString("  PART=\"$1\"\n")
	sh.WriteString("  IMG=\"$2\"\n")
	sh.WriteString("  if [ \"$PART\" = \"super\" ]; then\n")
	sh.WriteString("    echo \"Flashing super -> $IMG ...\"\n")
	sh.WriteString("    fastboot flash super \"$SCRIPT_DIR/images/$IMG\"\n")
	sh.WriteString("  elif [ \"$SLOT_MODE\" = \"all\" ]; then\n")
	sh.WriteString("    echo \"Flashing $PART (all slots) -> $IMG ...\"\n")
	sh.WriteString("    fastboot --slot=all flash \"$PART\" \"$SCRIPT_DIR/images/$IMG\"\n")
	sh.WriteString("  else\n")
	sh.WriteString("    echo \"Flashing ${PART}${SLOT_SUFFIX} -> $IMG ...\"\n")
	sh.WriteString("    fastboot flash \"${PART}${SLOT_SUFFIX}\" \"$SCRIPT_DIR/images/$IMG\"\n")
	sh.WriteString("  fi\n")
	sh.WriteString("  RC=\"$?\"\n")
	sh.WriteString("  if [ \"$RC\" -ne 0 ]; then\n")
	sh.WriteString("    echo \"ERROR: fastboot failed on $PART (exit $RC).\" >&2\n")
	sh.WriteString("    exit 1\n")
	sh.WriteString("  fi\n")
	sh.WriteString("}\n\n")
	fmt.Fprintf(&sh, "echo %s\n", shellSingleQuote("OmniForge Porting Fastboot Package: "+strings.TrimSpace(boardName)))
	sh.WriteString("echo \"Target slot: $SLOT_MODE\"\n")

	type partImg struct {
		part string
		base string
	}
	entries := make([]partImg, 0, len(imagePaths))
	escapeBatQuoted := func(s string) string {
		// Inside double-quoted Windows .bat arguments (with delayed expansion OFF), doubling '%'
		// prevents %VAR% expansion while double quotes neutralize spaces, ';', '&', '|', '<', '>', '^', '(', ')'.
		s = strings.ReplaceAll(s, "%", "%%")
		s = strings.ReplaceAll(s, "\r", "")
		s = strings.ReplaceAll(s, "\n", "")
		return s
	}
	isSimpleBatToken := func(s string) bool {
		if s == "" {
			return false
		}
		for _, r := range s {
			if !((r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '_' || r == '-') {
				return false
			}
		}
		return true
	}
	formatBatPartWithSuffix := func(part, suffix string) string {
		if isSimpleBatToken(part) {
			return part + suffix
		}
		return `"` + escapeBatQuoted(part) + suffix + `"`
	}
	hasSuper := false
	for _, img := range imagePaths {
		base := filepath.Base(img)
		if base == "" || base == "." || base == ".." || !filepath.IsLocal(base) || strings.ContainsAny(base, "\"\r\n\x00/\\") {
			return "", apperr.New(apperr.CodeInvalidPath, "导出镜像文件名包含非法控制字符或引号，已阻止生成脚本。", base)
		}
		part := normalizePartName(base)
		if strings.ContainsAny(part, "\"\r\n\x00/\\") {
			return "", apperr.New(apperr.CodeInvalidPath, "导出分区名称包含非法控制字符或引号，已阻止生成脚本。", part)
		}
		if err := copyFileSimple(img, filepath.Join(imgDir, base)); err != nil {
			return "", err
		}
		entries = append(entries, partImg{part: part, base: base})
		safeBase := escapeBatQuoted(base)
		if part == "super" {
			hasSuper = true
			fmt.Fprintf(&bat, "fastboot flash super \"%%~dp0images\\%s\" || exit /b 1\r\n", safeBase)
		} else {
			fmt.Fprintf(&bat, "fastboot %%SLOT_FLAG%%flash %s \"%%~dp0images\\%s\" || exit /b 1\r\n", formatBatPartWithSuffix(part, "%SLOT_SUFFIX%"), safeBase)
		}
		fmt.Fprintf(&sh, "flash_fb %s %s\n", shellSingleQuote(part), shellSingleQuote(base))
	}
	if opts.IncludeWipeData {
		bat.WriteString("fastboot -w || exit /b 1\r\n")
		sh.WriteString("fastboot -w || exit 1\n")
	}
	bat.WriteString("fastboot reboot\r\n")
	bat.WriteString("endlocal\r\n")
	sh.WriteString("fastboot reboot\n")

	if err := os.WriteFile(filepath.Join(outDir, "flash_all.bat"), []byte(bat.String()), 0o644); err != nil {
		return "", err
	}
	if err := os.WriteFile(filepath.Join(outDir, "flash_all.sh"), []byte(sh.String()), 0o755); err != nil {
		return "", err
	}

	if opts.InactiveSlotSafe {
		var inBat, inSh, rbBat, rbSh strings.Builder

		inBat.WriteString("@echo off\r\n")
		inBat.WriteString("setlocal\r\n")
		fmt.Fprintf(&inBat, "rem OmniForge A/B Inactive-Slot Safe Flasher: %s\r\n", safeBatBoard)
		inBat.WriteString("rem Detects current active slot and flashes ONLY the opposite slot so your working slot remains intact.\r\n")
		if hasSuper {
			inBat.WriteString("echo [WARNING] super.img is shared between A and B slots! Back up original super before flashing.\r\n")
		}
		inBat.WriteString("set \"CUR_SLOT=\"\r\n")
		inBat.WriteString("for /f \"tokens=2 delims=: \" %%A in ('fastboot getvar current-slot 2^>^&1 ^| findstr /I \"current-slot\"') do set \"CUR_SLOT=%%A\"\r\n")
		inBat.WriteString("set \"CUR_SLOT=%CUR_SLOT:_=%\"\r\n")
		inBat.WriteString("if /I \"%CUR_SLOT%\"==\"a\" (\r\n")
		inBat.WriteString("  set \"TARGET_SLOT=b\"\r\n")
		inBat.WriteString(") else if /I \"%CUR_SLOT%\"==\"b\" (\r\n")
		inBat.WriteString("  set \"TARGET_SLOT=a\"\r\n")
		inBat.WriteString(") else (\r\n")
		inBat.WriteString("  echo [ERROR] Unable to detect A/B current-slot via fastboot ^(got: %CUR_SLOT%^). Aborted safely.\r\n")
		inBat.WriteString("  exit /b 1\r\n")
		inBat.WriteString(")\r\n")
		inBat.WriteString("echo Current active slot: _%CUR_SLOT%  ^|  Safe target (inactive) slot: _%TARGET_SLOT%\r\n")
		for _, e := range entries {
			safeBase := escapeBatQuoted(e.base)
			if e.part == "super" {
				fmt.Fprintf(&inBat, "fastboot flash super \"%%~dp0images\\%s\" || exit /b 1\r\n", safeBase)
			} else {
				fmt.Fprintf(&inBat, "fastboot flash %s \"%%~dp0images\\%s\" || exit /b 1\r\n", formatBatPartWithSuffix(e.part, "_%TARGET_SLOT%"), safeBase)
			}
		}
		inBat.WriteString("fastboot set_active %TARGET_SLOT% || exit /b 1\r\n")
		inBat.WriteString("echo Done! If boot fails, enter fastboot and run: fastboot set_active %CUR_SLOT%\r\n")
		inBat.WriteString("fastboot reboot\r\n")
		inBat.WriteString("endlocal\r\n")

		inSh.WriteString("#!/usr/bin/env sh\n")
		fmt.Fprintf(&inSh, "# OmniForge A/B Inactive-Slot Safe Flasher: %s\n", strings.ReplaceAll(boardName, "\n", " "))
		inSh.WriteString("SCRIPT_DIR=\"$(dirname \"$0\")\"\n")
		if hasSuper {
			inSh.WriteString("echo \"[WARNING] super.img is shared across slots A/B! Back up original super before flashing.\"\n")
		}
		inSh.WriteString("CUR_SLOT=\"$(fastboot getvar current-slot 2>&1 | awk -F': ' '/current-slot/{print $2}' | tr -d '\\r\\n _')\"\n")
		inSh.WriteString("case \"$CUR_SLOT\" in\n")
		inSh.WriteString("  a|A) TARGET_SLOT=\"b\"; CUR_SLOT=\"a\" ;;\n")
		inSh.WriteString("  b|B) TARGET_SLOT=\"a\"; CUR_SLOT=\"b\" ;;\n")
		inSh.WriteString("  *)\n")
		inSh.WriteString("    echo \"[ERROR] Unable to detect A/B current-slot (got: '$CUR_SLOT'). Aborted safely.\" >&2\n")
		inSh.WriteString("    exit 1\n")
		inSh.WriteString("    ;;\n")
		inSh.WriteString("esac\n")
		inSh.WriteString("echo \"Current active slot: _${CUR_SLOT} | Safe target (inactive) slot: _${TARGET_SLOT}\"\n")
		for _, e := range entries {
			if e.part == "super" {
				fmt.Fprintf(&inSh, "fastboot flash super \"$SCRIPT_DIR/images/\"%s || exit 1\n", shellSingleQuote(e.base))
			} else {
				fmt.Fprintf(&inSh, "fastboot flash %s\"_${TARGET_SLOT}\" \"$SCRIPT_DIR/images/\"%s || exit 1\n", shellSingleQuote(e.part), shellSingleQuote(e.base))
			}
		}
		inSh.WriteString("fastboot set_active \"$TARGET_SLOT\" || exit 1\n")
		inSh.WriteString("echo \"Done! If boot fails, enter fastboot and run: fastboot set_active ${CUR_SLOT}\"\n")
		inSh.WriteString("fastboot reboot\n")

		rbBat.WriteString("@echo off\r\n")
		rbBat.WriteString("setlocal\r\n")
		fmt.Fprintf(&rbBat, "rem OmniForge Rollback Script: %s\r\n", safeBatBoard)
		rbBat.WriteString("rem Usage:\r\n")
		rbBat.WriteString("rem   1) Slot rollback only: rollback_original.bat a   (or b)\r\n")
		rbBat.WriteString("rem   2) Image rollback: put your stock backup .img files into backup_images\\ then run rollback_original.bat\r\n\r\n")
		rbBat.WriteString("set \"SWITCH_SLOT=%~1\"\r\n")
		rbBat.WriteString("if /I \"%SWITCH_SLOT%\"==\"a\" (\r\n")
		rbBat.WriteString("  fastboot set_active a || exit /b 1\r\n")
		rbBat.WriteString("  fastboot reboot\r\n")
		rbBat.WriteString("  exit /b 0\r\n")
		rbBat.WriteString(")\r\n")
		rbBat.WriteString("if /I \"%SWITCH_SLOT%\"==\"b\" (\r\n")
		rbBat.WriteString("  fastboot set_active b || exit /b 1\r\n")
		rbBat.WriteString("  fastboot reboot\r\n")
		rbBat.WriteString("  exit /b 0\r\n")
		rbBat.WriteString(")\r\n")
		rbBat.WriteString("if not exist \"%~dp0backup_images\\\" (\r\n")
		rbBat.WriteString("  echo [ERROR] backup_images\\ folder not found. Place stock backup .img files there or pass slot a/b.\r\n")
		rbBat.WriteString("  exit /b 1\r\n")
		rbBat.WriteString(")\r\n")
		for _, e := range entries {
			safeBase := escapeBatQuoted(e.base)
			fmt.Fprintf(&rbBat, "if exist \"%%~dp0backup_images\\%s\" fastboot flash %s \"%%~dp0backup_images\\%s\" || exit /b 1\r\n", safeBase, formatBatPartWithSuffix(e.part, ""), safeBase)
		}
		rbBat.WriteString("fastboot reboot\r\n")
		rbBat.WriteString("endlocal\r\n")

		rbSh.WriteString("#!/usr/bin/env sh\n")
		fmt.Fprintf(&rbSh, "# OmniForge Rollback Script: %s\n", strings.ReplaceAll(boardName, "\n", " "))
		rbSh.WriteString("SCRIPT_DIR=\"$(dirname \"$0\")\"\n")
		rbSh.WriteString("if [ \"$1\" = \"a\" ] || [ \"$1\" = \"b\" ]; then\n")
		rbSh.WriteString("  fastboot set_active \"$1\" || exit 1\n")
		rbSh.WriteString("  fastboot reboot\n")
		rbSh.WriteString("  exit 0\n")
		rbSh.WriteString("fi\n")
		rbSh.WriteString("if [ ! -d \"$SCRIPT_DIR/backup_images\" ]; then\n")
		rbSh.WriteString("  echo \"[ERROR] backup_images/ folder not found. Place stock backup .img files there or pass slot a/b.\" >&2\n")
		rbSh.WriteString("  exit 1\n")
		rbSh.WriteString("fi\n")
		for _, e := range entries {
			fmt.Fprintf(&rbSh, "if [ -f \"$SCRIPT_DIR/backup_images/\"%s ]; then fastboot flash %s \"$SCRIPT_DIR/backup_images/\"%s || exit 1; fi\n", shellSingleQuote(e.base), shellSingleQuote(e.part), shellSingleQuote(e.base))
		}
		rbSh.WriteString("fastboot reboot\n")

		if err := os.WriteFile(filepath.Join(outDir, "flash_inactive_slot.bat"), []byte(inBat.String()), 0o644); err != nil {
			return "", err
		}
		if err := os.WriteFile(filepath.Join(outDir, "flash_inactive_slot.sh"), []byte(inSh.String()), 0o755); err != nil {
			return "", err
		}
		if err := os.WriteFile(filepath.Join(outDir, "rollback_original.bat"), []byte(rbBat.String()), 0o644); err != nil {
			return "", err
		}
		if err := os.WriteFile(filepath.Join(outDir, "rollback_original.sh"), []byte(rbSh.String()), 0o755); err != nil {
			return "", err
		}
		_ = os.MkdirAll(filepath.Join(outDir, "backup_images"), 0o755)
	}

	committed = true
	return outDir, nil
}

func addFileToZip(zw *zip.Writer, srcPath, zipName string, method uint16) error {
	f, err := os.Open(srcPath)
	if err != nil {
		return apperr.Wrap(apperr.CodeFileNotFound, "打包时无法读取源文件。", srcPath, err)
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return err
	}
	hdr, err := zip.FileInfoHeader(info)
	if err != nil {
		return err
	}
	hdr.Name = zipName
	hdr.Method = method
	w, err := zw.CreateHeader(hdr)
	if err != nil {
		return err
	}
	_, err = io.Copy(w, f)
	return err
}

// SearchWorkTreeFilesByName searches rootDir for regular files matching targetBaseName (case-insensitive)
