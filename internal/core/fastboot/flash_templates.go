package fastboot

import (
	"archive/zip"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"omniforge/internal/core/apperr"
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
		addCmd(`%FASTBOOT% flash lk ${lk} || exit /b 1`, `"$FASTBOOT" flash lk "${lk}"`)
		addCmd(`%FASTBOOT% flash preloader ${preloader} || exit /b 1`, `"$FASTBOOT" flash preloader "${preloader}"`)
	} else if vendor == "qualcomm" {
		addCmd(`%FASTBOOT% flash dtbo ${dtbo} || exit /b 1`, `"$FASTBOOT" flash dtbo "${dtbo}"`)
	}

	bootParts := []string{"boot", "vendor_boot", "init_boot"}
	for _, p := range bootParts {
		if opts.AB {
			addCmd(
				fmt.Sprintf(`%%FASTBOOT%% flash %s_a ${%s} || exit /b 1`, p, p),
				fmt.Sprintf(`"$FASTBOOT" flash %s_a "${%s}"`, p, p),
			)
		} else {
			addCmd(
				fmt.Sprintf(`%%FASTBOOT%% flash %s ${%s} || exit /b 1`, p, p),
				fmt.Sprintf(`"$FASTBOOT" flash %s "${%s}"`, p, p),
			)
		}
	}

	vbParts := []string{"vbmeta", "vbmeta_system", "vbmeta_vendor"}
	for _, p := range vbParts {
		target := p
		if opts.AB {
			target = p + "_a"
		}
		addCmd(
			fmt.Sprintf(`%%FASTBOOT%% --disable-verity --disable-verification flash %s ${%s} || exit /b 1`, target, p),
			fmt.Sprintf(`"$FASTBOOT" --disable-verity --disable-verification flash %s "${%s}"`, target, p),
		)
	}

	if opts.DynamicPartitions {
		addCmd(`%FASTBOOT% flash super ${super} || exit /b 1`, `"$FASTBOOT" flash super "${super}"`)
		addCmd(`%FASTBOOT% reboot fastboot || exit /b 1`, `"$FASTBOOT" reboot fastboot`)
		addCmd(`%FASTBOOT% flash system ${system} || exit /b 1`, `"$FASTBOOT" flash system "${system}"`)
		addCmd(`%FASTBOOT% flash vendor ${vendor} || exit /b 1`, `"$FASTBOOT" flash vendor "${vendor}"`)
		addCmd(`%FASTBOOT% flash product ${product} || exit /b 1`, `"$FASTBOOT" flash product "${product}"`)
	} else {
		for _, p := range []string{"system", "vendor", "product"} {
			target := p
			if opts.AB {
				target = p + "_a"
			}
			addCmd(
				fmt.Sprintf(`%%FASTBOOT%% flash %s ${%s} || exit /b 1`, target, p),
				fmt.Sprintf(`"$FASTBOOT" flash %s "${%s}"`, target, p),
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
		ub = append(ub, `SLOT=$(getprop ro.boot.slot_suffix)`)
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
		`unzip -p "$ZIPFILE" "${vbmeta}" > /dev/block/by-name/vbmeta${SLOT} || exit 1`,
		`unzip -p "$ZIPFILE" "${vbmeta_system}" > /dev/block/by-name/vbmeta_system${SLOT} || exit 1`,
		`exit 0`,
	)

	// TWRP META-INF/com/google/android/updater-script placeholder commands
	var us []string
	if opts.DynamicPartitions {
		us = append(us, `package_extract_file("${super}", "/dev/block/by-name/super");`)
	} else {
		slotSuffix := ""
		if opts.AB {
			slotSuffix = "_a"
		}
		us = append(us,
			fmt.Sprintf(`package_extract_file("${system}", "/dev/block/by-name/system%s");`, slotSuffix),
			fmt.Sprintf(`package_extract_file("${vendor}", "/dev/block/by-name/vendor%s");`, slotSuffix),
			fmt.Sprintf(`package_extract_file("${product}", "/dev/block/by-name/product%s");`, slotSuffix),
		)
	}
	slotSuffix := ""
	if opts.AB {
		slotSuffix = "_a"
	}
	us = append(us,
		fmt.Sprintf(`package_extract_file("${boot}", "/dev/block/by-name/boot%s");`, slotSuffix),
		fmt.Sprintf(`package_extract_file("${vendor_boot}", "/dev/block/by-name/vendor_boot%s");`, slotSuffix),
		fmt.Sprintf(`package_extract_file("${vbmeta}", "/dev/block/by-name/vbmeta%s");`, slotSuffix),
		fmt.Sprintf(`package_extract_file("${vbmeta_system}", "/dev/block/by-name/vbmeta_system%s");`, slotSuffix),
	)

	return FlashTemplateBundle{
		Options:           opts,
		FastbootBat:       strings.Join(bat, "\r\n") + "\r\n",
		FastbootSh:        strings.Join(sh, "\n") + "\n",
		TwrpUpdateBinary:  strings.Join(ub, "\n") + "\n",
		TwrpUpdaterScript: strings.Join(us, "\n") + "\n",
	}
}

// ExportTwrpSkeletonZip writes a pure-placeholder TWRP flashable zip skeleton to destZipPath (REQ-10).
func ExportTwrpSkeletonZip(opts FlashTemplateOptions, destZipPath string) (string, error) {
	cleanDest := filepath.Clean(strings.TrimSpace(destZipPath))
	if cleanDest == "" || cleanDest == "." {
		return "", apperr.New(apperr.CodeInvalidPath, "目标 TWRP 骨架 ZIP 路径不能为空。", "")
	}
	if err := os.MkdirAll(filepath.Dir(cleanDest), 0o755); err != nil {
		return "", err
	}
	bundle := GenerateFlashTemplates(opts)
	f, err := os.Create(cleanDest)
	if err != nil {
		return "", err
	}
	zw := zip.NewWriter(f)
	writeEntry := func(name, content string) error {
		w, wErr := zw.Create(name)
		if wErr != nil {
			return wErr
		}
		_, wErr = w.Write([]byte(content))
		return wErr
	}
	if err := writeEntry("META-INF/com/google/android/update-binary", bundle.TwrpUpdateBinary); err != nil {
		_ = zw.Close()
		_ = f.Close()
		return "", err
	}
	if err := writeEntry("META-INF/com/google/android/updater-script", bundle.TwrpUpdaterScript); err != nil {
		_ = zw.Close()
		_ = f.Close()
		return "", err
	}
	if err := zw.Close(); err != nil {
		_ = f.Close()
		return "", err
	}
	if err := f.Close(); err != nil {
		return "", err
	}
	return cleanDest, nil
}
