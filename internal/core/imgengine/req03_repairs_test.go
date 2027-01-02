package imgengine

import (
	"context"
	"encoding/binary"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/diskfs/go-diskfs/backend/file"
	"github.com/diskfs/go-diskfs/filesystem/ext4"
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

	outImg := filepath.Join(dir, "system_unshared.img")
	rep, err := UnshareExt4SharedBlocks(context.Background(), imgPath, outImg, "", nil)
	if err != nil {
		t.Fatalf("UnshareExt4SharedBlocks failed: %v", err)
	}
	if !rep.BeforeHasSharedBlocks || rep.AfterHasSharedBlocks || !rep.Verified {
		t.Fatalf("unexpected shared_blocks repair result: %+v", rep)
	}
	if rep.BeforeDigest == "" || rep.BeforeDigest != rep.AfterDigest || rep.BeforeFileCount != rep.AfterFileCount {
		t.Fatalf("file inventory digest mismatch after unshare: %+v", rep)
	}

	afterSum, err := InspectImage(outImg)
	if err != nil || afterSum.HasSharedBlocks {
		t.Fatalf("expected HasSharedBlocks=false on output image, got %+v err=%v", afterSum, err)
	}

	// REQ-03: EROFS compressor explicit validation & kernel config provenance detection
	kdir := filepath.Join(dir, "kernel")
	_ = os.MkdirAll(kdir, 0o755)
	_ = os.WriteFile(filepath.Join(kdir, "config"), []byte("CONFIG_EROFS_FS_ZIP=y\nCONFIG_EROFS_FS_ZIP_LZMA=y\n"), 0o644)
	algoRep := DetectErofsCompressionSupport(kdir, "")
	foundLZMA := false
	for _, o := range algoRep.Options {
		if o.Algo == "lzma" && o.Source == "内核 config" {
			foundLZMA = true
		}
	}
	if !foundLZMA {
		t.Fatalf("expected lzma from kernel config, got %+v", algoRep.Options)
	}
	if _, err := ValidateExplicitErofsCompressor("", algoRep); err == nil {
		t.Fatal("expected error when EROFS compressor is empty")
	}
	if c, err := ValidateExplicitErofsCompressor("lz4hc,9", algoRep); err != nil || !strings.HasPrefix(c, "lz4hc") {
		t.Fatalf("expected explicit lz4hc,9 to pass, got %q err=%v", c, err)
	}
}
