package bootimg

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"omniforge/internal/core/apperr"
)

// TestMagiskbootHelperProcess acts as a faithful magiskboot binary for unit tests,
// unpacking/repacking real Android boot.img & vendor_boot.img binaries using bootimg.ParseBytes/Build.
func TestMagiskbootHelperProcess(t *testing.T) {
	if os.Getenv("OMNIFORGE_MAGISKBOOT_HELPER") != "1" {
		return
	}
	// Find arguments after "--".
	var args []string
	for i, a := range os.Args {
		if a == "--" {
			args = os.Args[i+1:]
			break
		}
	}
	if len(args) < 2 {
		fmt.Fprintln(os.Stderr, "usage: magiskboot unpack|repack ...")
		os.Exit(2)
	}
	switch args[0] {
	case "unpack":
		// unpack [-h] <imgPath>
		img := args[len(args)-1]
		if IsVendorBoot(img) {
			pv, err := ParseVendorBootFile(img)
			if err != nil {
				fmt.Fprintln(os.Stderr, err)
				os.Exit(1)
			}
			_ = os.WriteFile("header", []byte(fmt.Sprintf("header_version=%d\npagesize=%d\ncmdline=%s\n", pv.Info.HeaderVersion, pv.Info.PageSize, pv.Info.Cmdline)), 0o644)
			if len(pv.DTB) > 0 {
				_ = os.WriteFile("dtb", pv.DTB, 0o644)
			}
			if len(pv.Bootconfig) > 0 {
				_ = os.WriteFile("bootconfig", pv.Bootconfig, 0o644)
			}
			rd := pv.VendorRamdisk
			if len(pv.Fragments) > 0 {
				rd = pv.Fragments[0]
			}
			if len(rd) > 0 {
				entries, err := DecodeRamdiskEntries(rd)
				if err == nil {
					rawCPIO := BuildNewcCPIO(entries)
					_ = os.WriteFile("ramdisk.cpio", rawCPIO, 0o644)
				}
			}
			os.Exit(0)
		}
		pb, err := ParseFile(img)
		if err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		_ = os.WriteFile("header", []byte(fmt.Sprintf("header_version=%d\npagesize=%d\ncmdline=%s\n", pb.Info.HeaderVersion, pb.Info.PageSize, pb.Info.Cmdline)), 0o644)
		if len(pb.Kernel) > 0 {
			_ = os.WriteFile("kernel", pb.Kernel, 0o644)
		}
		if len(pb.Ramdisk) > 0 {
			entries, err := DecodeRamdiskEntries(pb.Ramdisk)
			if err == nil {
				rawCPIO := BuildNewcCPIO(entries)
				_ = os.WriteFile("ramdisk.cpio", rawCPIO, 0o644)
			}
		}
		os.Exit(0)
	case "repack":
		if len(args) < 3 {
			fmt.Fprintln(os.Stderr, "repack requires <orig> <out>")
			os.Exit(2)
		}
		origImg := args[1]
		outImg := args[2]
		kv := parseMagiskbootHeaderKV(".")
		if IsVendorBoot(origImg) {
			pv, err := ParseVendorBootFile(origImg)
			if err != nil {
				fmt.Fprintln(os.Stderr, err)
				os.Exit(1)
			}
			if cmdline, ok := kv["cmdline"]; ok {
				pv.Info.Cmdline = cmdline
			}
			if rawCPIO, err := os.ReadFile("ramdisk.cpio"); err == nil && len(rawCPIO) > 0 {
				entries, err := ParseNewcCPIO(rawCPIO)
				if err != nil {
					fmt.Fprintln(os.Stderr, err)
					os.Exit(1)
				}
				enc, err := EncodeRamdiskEntries(entries, pv.Info.RamdiskFormat)
				if err != nil {
					fmt.Fprintln(os.Stderr, err)
					os.Exit(1)
				}
				if len(pv.Fragments) > 0 {
					pv.Fragments[0] = enc
				} else {
					pv.VendorRamdisk = enc
				}
			}
			built, err := pv.Build(0)
			if err != nil {
				fmt.Fprintln(os.Stderr, err)
				os.Exit(1)
			}
			_ = os.WriteFile(outImg, built, 0o644)
			os.Exit(0)
		}
		pb, err := ParseFile(origImg)
		if err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		if cmdline, ok := kv["cmdline"]; ok {
			pb.Info.Cmdline = cmdline
		}
		if rawCPIO, err := os.ReadFile("ramdisk.cpio"); err == nil && len(rawCPIO) > 0 {
			entries, err := ParseNewcCPIO(rawCPIO)
			if err != nil {
				fmt.Fprintln(os.Stderr, err)
				os.Exit(1)
			}
			enc, err := EncodeRamdiskEntries(entries, pb.Info.RamdiskFormat)
			if err != nil {
				fmt.Fprintln(os.Stderr, err)
				os.Exit(1)
			}
			pb.Ramdisk = enc
		}
		built, err := pb.Build(0)
		if err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		_ = os.WriteFile(outImg, built, 0o644)
		os.Exit(0)
	default:
		fmt.Fprintf(os.Stderr, "unsupported subcommand: %s\n", args[0])
		os.Exit(2)
	}
}

func createMagiskbootTestWrapper(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	testBin, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	if runtime.GOOS == "windows" {
		p := filepath.Join(dir, "magiskboot.cmd")
		body := fmt.Sprintf("@echo off\r\nset OMNIFORGE_MAGISKBOOT_HELPER=1\r\n\"%s\" -test.run=^TestMagiskbootHelperProcess$ -- %%*\r\n", testBin)
		if err := os.WriteFile(p, []byte(body), 0o755); err != nil {
			t.Fatal(err)
		}
		return p
	}
	p := filepath.Join(dir, "magiskboot")
	body := fmt.Sprintf("#!/bin/sh\nOMNIFORGE_MAGISKBOOT_HELPER=1 exec \"%s\" -test.run=^TestMagiskbootHelperProcess$ -- \"$@\"\n", testBin)
	if err := os.WriteFile(p, []byte(body), 0o755); err != nil {
		t.Fatal(err)
	}
	return p
}

func TestMagiskbootBootUnpackEditRepackRoundTrip(t *testing.T) {
	mbBin := createMagiskbootTestWrapper(t)
	if realMB := strings.TrimSpace(os.Getenv("OMNIFORGE_REAL_MAGISKBOOT")); realMB != "" {
		mbBin = realMB
	}

	root := t.TempDir()
	// Build a valid Android v3 boot.img with gzip ramdisk.
	pb := &ParsedBoot{
		Info: BootInfo{
			HeaderVersion: 3,
			PageSize:      4096,
			Cmdline:       "console=ttyMSM0 androidboot.hardware=qcom",
		},
		RawOSVersion: packOSVersion(15, 0, 0, 2026, 12),
		Kernel:       []byte("Linux version 6.1.75-android14-11-g12345678\x00" + strings.Repeat("K", 1024)),
		Ramdisk:      makeTestRamdisk(t, "gzip"),
	}
	origBytes, err := pb.Build(0)
	if err != nil {
		t.Fatalf("Build boot.img failed: %v", err)
	}
	origPath := filepath.Join(root, "boot.img")
	if err := os.WriteFile(origPath, origBytes, 0o644); err != nil {
		t.Fatal(err)
	}

	workDir := filepath.Join(root, "unpacked-boot")
	unpacked, err := UnpackToDirWithMagiskboot(context.Background(), mbBin, origPath, workDir)
	if err != nil {
		t.Fatalf("UnpackToDirWithMagiskboot failed: %v", err)
	}
	if unpacked.Meta.Engine != EngineMagiskboot || !unpacked.Meta.RamdiskExtracted || unpacked.RamdiskDir == "" {
		t.Fatalf("unexpected magiskboot unpack result: %+v", unpacked)
	}

	// Edit a file inside ramdisk/ and add a new file.
	fstabPath := filepath.Join(unpacked.RamdiskDir, "fstab.default")
	if err := os.WriteFile(fstabPath, []byte("/dev/block/by-name/system /system erofs ro\n# edited via magiskboot\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	addedPath := filepath.Join(unpacked.RamdiskDir, "port_marker.txt")
	if err := os.WriteFile(addedPath, []byte("omniforge-magiskboot-ok\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	outImg := filepath.Join(root, "out", "boot-repacked.img")
	repacked, err := RepackFromDirWithMagiskboot(context.Background(), mbBin, RepackDirRequest{
		WorkDir:         workDir,
		OutputPath:      outImg,
		Engine:          EngineMagiskboot,
		CmdlineOverride: "console=ttyMSM0 androidboot.selinux=permissive",
		PadToOriginal:   true,
		RamdiskFormat:   "lz4_legacy",
	})
	if err != nil {
		t.Fatalf("RepackFromDirWithMagiskboot failed: %v", err)
	}
	if repacked.ImageBytes == 0 || repacked.Cmdline != "console=ttyMSM0 androidboot.selinux=permissive" {
		t.Fatalf("unexpected repack result: %+v", repacked)
	}
	// N8: magiskboot path MUST explicitly warn about unsupported PadToOriginal and RamdiskFormat overrides.
	warnJoined := strings.Join(repacked.Warnings, "\n")
	if !strings.Contains(warnJoined, "PadToOriginal") || !strings.Contains(warnJoined, "lz4_legacy") {
		t.Fatalf("N8 expected explicit warnings for ignored PadToOriginal/RamdiskFormat options, got %+v", repacked.Warnings)
	}

	// Re-unpack the repacked image using magiskboot and verify edits persisted!
	recheckDir := filepath.Join(root, "recheck-boot")
	recheck, err := UnpackToDirWithMagiskboot(context.Background(), mbBin, outImg, recheckDir)
	if err != nil {
		t.Fatalf("re-unpack with magiskboot failed: %v", err)
	}
	gotFstab, err := os.ReadFile(filepath.Join(recheck.RamdiskDir, "fstab.default"))
	if err != nil || !strings.Contains(string(gotFstab), "# edited via magiskboot") {
		t.Fatalf("edited ramdisk file missing after repack: %q (%v)", string(gotFstab), err)
	}
	gotMarker, err := os.ReadFile(filepath.Join(recheck.RamdiskDir, "port_marker.txt"))
	if err != nil || strings.TrimSpace(string(gotMarker)) != "omniforge-magiskboot-ok" {
		t.Fatalf("added ramdisk file missing after repack: %q (%v)", string(gotMarker), err)
	}
}

func TestMagiskbootVendorBootRoundTripAndMissingBinaryError(t *testing.T) {
	// Missing magiskboot must return CodeToolNotFound (never fake success).
	_, err := UnpackToDirWithMagiskboot(context.Background(), filepath.Join(t.TempDir(), "missing-magiskboot.exe"), "boot.img", t.TempDir())
	if err == nil {
		t.Fatal("expected error for missing magiskboot")
	}
	if pub := apperr.ToPublic(err); pub.Code != apperr.CodeToolNotFound && pub.Code != apperr.CodeFileNotFound {
		t.Fatalf("unexpected error code for missing magiskboot: %+v", pub)
	}

	mbBin := createMagiskbootTestWrapper(t)
	root := t.TempDir()
	pv := &ParsedVendorBoot{
		Info: VendorBootInfo{
			HeaderVersion: 3,
			PageSize:      4096,
			Cmdline:       "vendor.boot=orig",
			RamdiskFormat: "gzip",
		},
		VendorRamdisk: makeTestRamdisk(t, "gzip"),
		DTB:           []byte("\xd0\x0d\xfe\xed" + strings.Repeat("D", 128)),
		Bootconfig:    []byte("androidboot.mode=normal\n"),
	}
	vbBytes, err := pv.Build(0)
	if err != nil {
		t.Fatalf("Build vendor_boot failed: %v", err)
	}
	vbPath := filepath.Join(root, "vendor_boot.img")
	if err := os.WriteFile(vbPath, vbBytes, 0o644); err != nil {
		t.Fatal(err)
	}

	workDir := filepath.Join(root, "unpacked-vboot")
	unpacked, err := UnpackVendorBootWithMagiskboot(context.Background(), mbBin, vbPath, workDir)
	if err != nil {
		t.Fatalf("UnpackVendorBootWithMagiskboot failed: %v", err)
	}
	if unpacked.RamdiskDir == "" || len(unpacked.Fragments) != 1 {
		t.Fatalf("unexpected vendor_boot magiskboot unpack: %+v", unpacked)
	}
	if err := os.WriteFile(filepath.Join(unpacked.RamdiskDir, "vendor_patch.txt"), []byte("patched\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	outDir := filepath.Join(root, "repacked-vboot")
	repacked, err := RepackVendorBootWithMagiskboot(context.Background(), mbBin, workDir, outDir, VendorBootRepackOptions{
		OutputName:      "vendor_boot.img",
		CmdlineOverride: "vendor.boot=patched",
	})
	if err != nil {
		t.Fatalf("RepackVendorBootWithMagiskboot failed: %v", err)
	}
	if repacked.Cmdline != "vendor.boot=patched" {
		t.Fatalf("unexpected vendor_boot cmdline after repack: %+v", repacked)
	}
}
