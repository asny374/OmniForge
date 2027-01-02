package imgengine

import (
	"context"
	"encoding/binary"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/diskfs/go-diskfs/backend/file"
	"github.com/diskfs/go-diskfs/filesystem/ext4"

	"omniforge/internal/core/executil"
)

func TestReq03UnshareExt4SharedBlocksAndExplicitErofsCompressor(t *testing.T) {
	dir := t.TempDir()
	imgPath := filepath.Join(dir, "system_shared.img")

	// Create a valid small ext4 image with a sample file inside, then set EXT4_FEATURE_RO_COMPAT_SHARED_BLOCKS (0x4000).
	f, err := os.Create(imgPath)
	if err != nil {
		t.Fatal(err)
	}
	const imgSize = 16 * 1024 * 1024
	if err := f.Truncate(imgSize); err != nil {
		_ = f.Close()
		t.Fatal(err)
	}
	be := file.New(f, false)
	fsObj, err := ext4.Create(be, imgSize, 0, 512, &ext4.Params{VolumeName: "shared_test"})
	if err != nil {
		_ = f.Close()
		t.Fatalf("ext4.Create failed: %v", err)
	}
	wf, err := fsObj.OpenFile("build.prop", os.O_CREATE|os.O_RDWR)
	if err != nil {
		_ = f.Close()
		t.Fatal(err)
	}
	_, _ = wf.Write([]byte("ro.test.shared=1\n"))
	_ = wf.Close()
	_ = fsObj.Close()
	_ = f.Close()

	// Set shared_blocks bit (0x4000) in superblock ro_compat flags.
	rw, err := os.OpenFile(imgPath, os.O_RDWR, 0)
	if err != nil {
		t.Fatal(err)
	}
	var sbFlags [4]byte
	_, _ = rw.ReadAt(sbFlags[:], superblockOff+0x64)
	orig := binary.LittleEndian.Uint32(sbFlags[:])
	binary.LittleEndian.PutUint32(sbFlags[:], orig|ext4RoCompatShared)
	_, _ = rw.WriteAt(sbFlags[:], superblockOff+0x64)
	_ = rw.Close()

	beforeSum, err := InspectImage(imgPath)
	if err != nil || !beforeSum.HasSharedBlocks {
		t.Fatalf("expected HasSharedBlocks=true before repair, got %+v err=%v", beforeSum, err)
	}

	// 1. Fail-closed when e2fsprogs runner/toolsDir is absent (MUST NOT blindly clear 0x4000!)
	outImg := filepath.Join(dir, "system_unshared.img")
	if _, err := UnshareExt4SharedBlocks(context.Background(), imgPath, outImg, "", nil); err == nil {
		t.Fatal("expected fail-closed error when e2fsprogs runner/toolsDir is missing")
	}
	// Reject srcImg == outImg
	if _, err := UnshareExt4SharedBlocks(context.Background(), imgPath, imgPath, dir, executil.NewRunner(nil)); err == nil {
		t.Fatal("expected error when srcImg == outImg")
	}

	// 2. End-to-end real e2fsck -E unshare_blocks + e2fsck -fn on Windows using embedded e2fsprogs
	if runtime.GOOS == "windows" {
		toolsDir := filepath.Join(dir, "tools")
		res, err := UnshareExt4SharedBlocks(context.Background(), imgPath, outImg, toolsDir, executil.NewRunner(nil))
		if err != nil {
			t.Fatalf("UnshareExt4SharedBlocks with bundled e2fsprogs failed: %v", err)
		}
		if !res.BeforeHasSharedBlocks || res.AfterHasSharedBlocks || !res.Verified {
			t.Fatalf("unexpected repair result: %+v", res)
		}
		if res.BeforeFileCount != res.AfterFileCount || res.BeforeDigest != res.AfterDigest {
			t.Fatalf("file inventory digest mismatch: %+v", res)
		}
		afterSum, err := InspectImage(outImg)
		if err != nil || afterSum.HasSharedBlocks {
			t.Fatalf("expected HasSharedBlocks=false after repair, got %+v err=%v", afterSum, err)
		}
	}

	// 3. REQ-03: EROFS explicit compressor enforcement + anchored kernel config provenance
	kdir := t.TempDir()
	// Commented-out ZSTD MUST NOT match; active LZMA=y MUST match!
	_ = os.WriteFile(filepath.Join(kdir, "config"), []byte("# CONFIG_EROFS_FS_ZIP_ZSTD=y\nCONFIG_EROFS_FS_ZIP_LZMA=y\n"), 0o644)
	algos := DetectErofsCompressionSupport(kdir, "")
	foundLzma := false
	foundZstd := false
	for _, o := range algos.Options {
		if o.Algo == "lzma" && o.Source == "内核 config" {
			foundLzma = true
		}
		if o.Algo == "zstd" {
			foundZstd = true
		}
	}
	if !foundLzma {
		t.Fatalf("expected lzma detected from kernel config, got %+v", algos.Options)
	}
	if foundZstd {
		t.Fatalf("commented # CONFIG_EROFS_FS_ZIP_ZSTD=y must NOT be detected, got %+v", algos.Options)
	}
	if _, err := ValidateExplicitErofsCompressor("", algos); err == nil || !strings.Contains(err.Error(), "lz4hc,9") {
		t.Fatalf("expected explicit compressor error listing options, got %v", err)
	}
	if _, err := ValidateExplicitErofsCompressor("lz4hc --evil-flag", algos); err == nil {
		t.Fatal("expected CLI flag injection compressor string to be rejected")
	}
	if got, err := ValidateExplicitErofsCompressor("lz4hc,9", algos); err != nil || got != "lz4hc,9" {
		t.Fatalf("expected valid lz4hc,9, got %q err=%v", got, err)
	}
}
