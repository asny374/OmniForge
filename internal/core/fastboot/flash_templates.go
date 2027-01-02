package fastboot

import (
	"archive/zip"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"omniforge/internal/core/apperr"
	"omniforge/internal/core/safepath"
)

// FlashTemplateOptions configures pure-command flash script and TWRP zip skeleton generation (REQ-10).
type FlashTemplateOptions struct {
	AB                bool   `json:"ab"`
	DynamicPartitions bool   `json:"dynamicPartitions"`
	Vendor            string `json:"vendor"` // generic | mtk | qualcomm
	IncludeWipe       bool   `json:"includeWipe"`
}

// FlashTemplateBundle holds generated pure-command scripts with placeholders and zero tutorial prose (REQ-10).
type FlashTemplateBundle struct {
	Options           FlashTemplateOptions `json:"options"`
	FastbootBat       string               `json:"fastbootBat"`
	FastbootSh        string               `json:"fastbootSh"`
	TwrpUpdateBinary  string               `json:"twrpUpdateBinary"`
	TwrpUpdaterScript string               `json:"twrpUpdaterScript"`
}

// GenerateFlashTemplates renders fastboot/fastbootd (.bat/.sh) and TWRP flashable zip skeletons
// parameterized by A/B, dynamic partitions, and SoC vendor with command placeholders only (REQ-10).
func GenerateFlashTemplates(opts FlashTemplateOptions) FlashTemplateBundle {
	vendor := strings.ToLower(strings.TrimSpace(opts.Vendor))
	if vendor != "mtk" && vendor != "qualcomm" {
		vendor = "generic"
	}
	opts.Vendor = vendor

	slotSuffix := ""
	if opts.AB {
		slotSuffix = "_a"
	}

	var bat, sh []string
	bat = append(bat,
		"@echo off",
		"setlocal enabledelayedexpansion",
		"set FASTBOOT=fastboot",
	)
	sh = append(sh,
		"#!/usr/bin/env sh",
		"set -eu",
		`FASTBOOT="${FASTBOOT:-fastboot}"`,
	)

	addCmd := func(batLine, shLine string) {
		bat = append(bat, batLine)
		sh = append(sh, shLine)
	}

	if opts.AB {
		addCmd(`%FASTBOOT% set_active a || exit /b 1`, `"$FASTBOOT" set_active a`)
	}

	if vendor == "mtk" {
		addCmd(
			fmt.Sprintf(`%%FASTBOOT%% flash lk%s ${lk} || exit /b 1`, slotSuffix),
			fmt.Sprintf(`"$FASTBOOT" flash lk%s "${lk}"`, slotSuffix),
		)
		addCmd(
			fmt.Sprintf(`%%FASTBOOT%% flash preloader%s ${preloader} || exit /b 1`, slotSuffix),
			fmt.Sprintf(`"$FASTBOOT" flash preloader%s "${preloader}"`, slotSuffix),
		)
	} else if vendor == "qualcomm" {
		addCmd(
			fmt.Sprintf(`%%FASTBOOT%% flash dtbo%s ${dtbo} || exit /b 1`, slotSuffix),
			fmt.Sprintf(`"$FASTBOOT" flash dtbo%s "${dtbo}"`, slotSuffix),
		)
	}

	bootParts := []string{"boot", "vendor_boot", "init_boot"}
	for _, p := range bootParts {
		addCmd(
			fmt.Sprintf(`%%FASTBOOT%% flash %s%s ${%s} || exit /b 1`, p, slotSuffix, p),
			fmt.Sprintf(`"$FASTBOOT" flash %s%s "${%s}"`, p, slotSuffix, p),
		)
	}

	vbParts := []string{"vbmeta", "vbmeta_system", "vbmeta_vendor"}
	for _, p := range vbParts {
		addCmd(
			fmt.Sprintf(`%%FASTBOOT%% --disable-verity --disable-verification flash %s%s ${%s} || exit /b 1`, p, slotSuffix, p),
			fmt.Sprintf(`"$FASTBOOT" --disable-verity --disable-verification flash %s%s "${%s}"`, p, slotSuffix, p),
		)
	}

	if opts.DynamicPartitions {
		// Mode A: single super.img flash in bootloader; Mode B (fastbootd logical partitions) is commented
		// so running the template directly never flashes super.img and then contradicts it in fastbootd.
		addCmd(`rem [Mode A: super.img]`, `# [Mode A: super.img]`)
		addCmd(`%FASTBOOT% flash super ${super} || exit /b 1`, `"$FASTBOOT" flash super "${super}"`)
		addCmd(`rem [Mode B: fastbootd logical partitions - uncomment instead of Mode A]`, `# [Mode B: fastbootd logical partitions - uncomment instead of Mode A]`)
		addCmd(`rem %FASTBOOT% reboot fastboot || exit /b 1`, `# "$FASTBOOT" reboot fastboot`)
		addCmd(`rem %FASTBOOT% flash system ${system} || exit /b 1`, `# "$FASTBOOT" flash system "${system}"`)
		addCmd(`rem %FASTBOOT% flash vendor ${vendor} || exit /b 1`, `# "$FASTBOOT" flash vendor "${vendor}"`)
		addCmd(`rem %FASTBOOT% flash product ${product} || exit /b 1`, `# "$FASTBOOT" flash product "${product}"`)
	} else {
		for _, p := range []string{"system", "vendor", "product"} {
			addCmd(
				fmt.Sprintf(`%%FASTBOOT%% flash %s%s ${%s} || exit /b 1`, p, slotSuffix, p),
				fmt.Sprintf(`"$FASTBOOT" flash %s%s "${%s}"`, p, slotSuffix, p),
			)
		}
	}

	if opts.IncludeWipe {
		addCmd(`%FASTBOOT% -w || exit /b 1`, `"$FASTBOOT" -w`)
	}
	addCmd(`%FASTBOOT% reboot || exit /b 1`, `"$FASTBOOT" reboot`)

	// TWRP META-INF/com/google/android/update-binary shell skeleton
	var ub []string
	ub = append(ub,
		"#!/sbin/sh",
		"OUTFD=$2",
		"ZIPFILE=$3",
		`ui_print() { echo "ui_print $1" > /proc/self/fd/$OUTFD; echo "ui_print" > /proc/self/fd/$OUTFD; }`,
		`SLOT=""`,
	)
	if opts.AB {
		ub = append(ub,
			`RAW_SLOT=$(getprop ro.boot.slot_suffix)`,
			`case "$RAW_SLOT" in a|b) SLOT="_$RAW_SLOT" ;; _a|_b) SLOT="$RAW_SLOT" ;; *) SLOT="_a" ;; esac`,
		)
	}
	if vendor == "mtk" {
		ub = append(ub,
			`unzip -p "$ZIPFILE" "${lk}" > /dev/block/by-name/lk${SLOT} || exit 1`,
			`unzip -p "$ZIPFILE" "${preloader}" > /dev/block/by-name/preloader${SLOT} || exit 1`,
		)
	} else if vendor == "qualcomm" {
		ub = append(ub,
			`unzip -p "$ZIPFILE" "${dtbo}" > /dev/block/by-name/dtbo${SLOT} || exit 1`,
		)
	}
	if opts.DynamicPartitions {
		ub = append(ub,
			`unzip -p "$ZIPFILE" "${super}" > /dev/block/by-name/super || exit 1`,
		)
	} else {
		ub = append(ub,
			`unzip -p "$ZIPFILE" "${system}" > /dev/block/by-name/system${SLOT} || exit 1`,
			`unzip -p "$ZIPFILE" "${vendor}" > /dev/block/by-name/vendor${SLOT} || exit 1`,
			`unzip -p "$ZIPFILE" "${product}" > /dev/block/by-name/product${SLOT} || exit 1`,
		)
	}
	ub = append(ub,
		`unzip -p "$ZIPFILE" "${boot}" > /dev/block/by-name/boot${SLOT} || exit 1`,
		`unzip -p "$ZIPFILE" "${vendor_boot}" > /dev/block/by-name/vendor_boot${SLOT} || exit 1`,
		`unzip -p "$ZIPFILE" "${init_boot}" > /dev/block/by-name/init_boot${SLOT} || exit 1`,
		`unzip -p "$ZIPFILE" "${vbmeta}" > /dev/block/by-name/vbmeta${SLOT} || exit 1`,
		`unzip -p "$ZIPFILE" "${vbmeta_system}" > /dev/block/by-name/vbmeta_system${SLOT} || exit 1`,
		`unzip -p "$ZIPFILE" "${vbmeta_vendor}" > /dev/block/by-name/vbmeta_vendor${SLOT} || exit 1`,
	)
	if opts.IncludeWipe {
		ub = append(ub, `find /data -mindepth 1 -maxdepth 1 ! -name media -exec rm -rf {} + || true`)
	}
	ub = append(ub, `exit 0`)

	// TWRP META-INF/com/google/android/updater-script placeholder commands
	var us []string
	if vendor == "mtk" {
		us = append(us,
			fmt.Sprintf(`package_extract_file("${lk}", "/dev/block/by-name/lk%s");`, slotSuffix),
			fmt.Sprintf(`package_extract_file("${preloader}", "/dev/block/by-name/preloader%s");`, slotSuffix),
		)
	} else if vendor == "qualcomm" {
		us = append(us,
			fmt.Sprintf(`package_extract_file("${dtbo}", "/dev/block/by-name/dtbo%s");`, slotSuffix),
		)
	}
	if opts.DynamicPartitions {
		us = append(us, `package_extract_file("${super}", "/dev/block/by-name/super");`)
	} else {
		us = append(us,
			fmt.Sprintf(`package_extract_file("${system}", "/dev/block/by-name/system%s");`, slotSuffix),
			fmt.Sprintf(`package_extract_file("${vendor}", "/dev/block/by-name/vendor%s");`, slotSuffix),
			fmt.Sprintf(`package_extract_file("${product}", "/dev/block/by-name/product%s");`, slotSuffix),
		)
	}
	us = append(us,
		fmt.Sprintf(`package_extract_file("${boot}", "/dev/block/by-name/boot%s");`, slotSuffix),
		fmt.Sprintf(`package_extract_file("${vendor_boot}", "/dev/block/by-name/vendor_boot%s");`, slotSuffix),
		fmt.Sprintf(`package_extract_file("${init_boot}", "/dev/block/by-name/init_boot%s");`, slotSuffix),
		fmt.Sprintf(`package_extract_file("${vbmeta}", "/dev/block/by-name/vbmeta%s");`, slotSuffix),
		fmt.Sprintf(`package_extract_file("${vbmeta_system}", "/dev/block/by-name/vbmeta_system%s");`, slotSuffix),
		fmt.Sprintf(`package_extract_file("${vbmeta_vendor}", "/dev/block/by-name/vbmeta_vendor%s");`, slotSuffix),
	)
	if opts.IncludeWipe {
		us = append(us, `format("ext4", "EMMC", "/dev/block/by-name/userdata", "0", "/data");`)
	}

	return FlashTemplateBundle{
		Options:           opts,
		FastbootBat:       strings.Join(bat, "\r\n") + "\r\n",
		FastbootSh:        strings.Join(sh, "\n") + "\n",
		TwrpUpdateBinary:  strings.Join(ub, "\n") + "\n",
		TwrpUpdaterScript: strings.Join(us, "\n") + "\n",
	}
}

// ExportTwrpSkeletonZip writes a pure-placeholder TWRP flashable zip skeleton to destZipPath atomically (REQ-10).
func ExportTwrpSkeletonZip(opts FlashTemplateOptions, destZipPath string) (string, error) {
	cleanDest := filepath.Clean(strings.TrimSpace(destZipPath))
	if cleanDest == "" || cleanDest == "." {
		return "", apperr.New(apperr.CodeInvalidPath, "目标 TWRP 骨架 ZIP 路径不能为空。", "")
	}
	destDir := filepath.Dir(cleanDest)
	if err := os.MkdirAll(destDir, 0o755); err != nil {
		return "", err
	}
	if err := safepath.CheckNoLinks(destDir); err != nil {
		return "", err
	}
	if err := safepath.CheckNoLinks(cleanDest); err != nil {
		return "", err
	}

	bundle := GenerateFlashTemplates(opts)
	tmpFile, err := os.CreateTemp(destDir, ".omniforge-twrp-*.zip.tmp")
	if err != nil {
		return "", err
	}
	tmpPath := tmpFile.Name()
	committed := false
	defer func() {
		if !committed {
			_ = os.Remove(tmpPath)
		}
	}()

	zw := zip.NewWriter(tmpFile)
	writeEntry := func(name, content string, mode os.FileMode) error {
		hdr := &zip.FileHeader{
			Name:     name,
			Method:   zip.Deflate,
			Modified: time.Now(),
		}
		hdr.SetMode(mode)
		w, wErr := zw.CreateHeader(hdr)
		if wErr != nil {
			return wErr
		}
		_, wErr = w.Write([]byte(content))
		return wErr
	}
	if err := writeEntry("META-INF/com/google/android/update-binary", bundle.TwrpUpdateBinary, 0o755); err != nil {
		_ = zw.Close()
		_ = tmpFile.Close()
		return "", err
	}
	if err := writeEntry("META-INF/com/google/android/updater-script", bundle.TwrpUpdaterScript, 0o644); err != nil {
		_ = zw.Close()
		_ = tmpFile.Close()
		return "", err
	}
	if err := zw.Close(); err != nil {
		_ = tmpFile.Close()
		return "", err
	}
	if err := tmpFile.Sync(); err != nil {
		_ = tmpFile.Close()
		return "", err
	}
	if err := tmpFile.Close(); err != nil {
		return "", err
	}

	// Atomic publish with swap-backup so an existing zip is never destroyed on failure.
	if err := os.Rename(tmpPath, cleanDest); err != nil {
		bakPath := fmt.Sprintf("%s.swapbak-%d", cleanDest, time.Now().UnixNano())
		moved := false
		if _, stErr := os.Lstat(cleanDest); stErr == nil {
			if mvErr := os.Rename(cleanDest, bakPath); mvErr != nil {
				return "", mvErr
			}
			moved = true
		}
		if err2 := os.Rename(tmpPath, cleanDest); err2 != nil {
			if moved {
				_ = os.Rename(bakPath, cleanDest)
			}
			return "", err2
		}
		if moved {
			_ = os.Remove(bakPath)
		}
	}
	committed = true
	return cleanDest, nil
}
