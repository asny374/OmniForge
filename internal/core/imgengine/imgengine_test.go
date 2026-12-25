package imgengine

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/diskfs/go-diskfs/backend/file"
	"github.com/diskfs/go-diskfs/filesystem/ext4"

	"omniforge/internal/core/cygsymlink"
	"omniforge/internal/core/fsctx"
	"omniforge/internal/core/sparse"
)

func TestInspectAndUnpackSparseWrappedExt4WithChineseSpacePaths(t *testing.T) {
	t.Run("metadata CRC32C", func(t *testing.T) { testSparseWrappedExt4(t, false) })
	t.Run("legacy group descriptor CRC16", func(t *testing.T) { testSparseWrappedExt4(t, true) })
}

func testSparseWrappedExt4(t *testing.T, legacy bool) {
	t.Helper()
	base := filepath.Join(t.TempDir(), "镜像引擎 测试 目录", "Ext4 Sparse Sample")
	if err := os.MkdirAll(base, 0o755); err != nil {
		t.Fatal(err)
	}

	rawExt4Path := filepath.Join(base, "vendor_raw.img")
	const imgSize = 16 * 1024 * 1024 // 16 MiB minimal ext4 image
	rawF, err := os.OpenFile(rawExt4Path, os.O_CREATE|os.O_TRUNC|os.O_RDWR, 0o644)
	if err != nil {
		t.Fatal(err)
	}
	if err := rawF.Truncate(imgSize); err != nil {
		rawF.Close()
		t.Fatal(err)
	}

	storage := file.New(rawF, false)
	params := &ext4.Params{VolumeName: "vendor_test"}
	if legacy {
		params.Features = []ext4.FeatureOpt{
			ext4.WithFeatureFS64Bit(false),
			ext4.WithFeatureMetadataChecksums(false),
			ext4.WithFeatureGDTChecksum(true),
		}
	}
	fsys, err := ext4.Create(storage, imgSize, 0, 512, params)
	if err != nil {
		rawF.Close()
		t.Fatalf("ext4.Create failed: %v", err)
	}

	if err := fsys.Mkdir("etc"); err != nil {
		rawF.Close()
		t.Fatalf("Mkdir etc failed: %v", err)
	}
	wf, err := fsys.OpenFile("etc/build.prop", os.O_CREATE|os.O_RDWR)
	if err != nil {
		rawF.Close()
		t.Fatalf("OpenFile build.prop failed: %v", err)
	}
	propPayload := []byte("ro.vendor.product.name=dada\n")
	if _, err := wf.Write(propPayload); err != nil {
		_ = wf.Close()
		rawF.Close()
		t.Fatal(err)
	}
	_ = wf.Close()
	_ = fsys.Chown("etc/build.prop", 0, 2000)
	_ = fsys.Chmod("etc/build.prop", 0o640)

	if err := fsys.Symlink("build.prop", "etc/prop.link"); err != nil {
		rawF.Close()
		t.Fatalf("ext4 Symlink failed: %v", err)
	}
	_ = fsys.Close()
	_ = rawF.Close()
	if legacy {
		f, err := os.OpenFile(rawExt4Path, os.O_RDWR, 0)
		if err != nil {
			t.Fatal(err)
		}
		_, writeErr := f.WriteAt([]byte{0}, superblockOff+0x175)
		closeErr := f.Close()
		if writeErr != nil {
			t.Fatal(writeErr)
		}
		if closeErr != nil {
			t.Fatal(closeErr)
		}
	}

	// Wrap raw ext4 image into Android Sparse image to test sparse(ext4) peeking & streaming unpack!
	sparseExt4Path := filepath.Join(base, "vendor 稀疏包.img")
	if err := sparse.SparseFromFile(context.Background(), rawExt4Path, sparseExt4Path, 4096, nil); err != nil {
		t.Fatalf("SparseFromFile failed: %v", err)
	}

	// 1. InspectImage must peek through Sparse header and detect inner "ext4" + label "vendor_test"!
	sum, err := InspectImage(sparseExt4Path)
	if err != nil {
		t.Fatalf("InspectImage failed: %v", err)
	}
	if !sum.IsSparse || sum.Filesystem != "ext4" || sum.VolumeLabel != "vendor_test" || sum.LogicalBytes != imgSize {
		t.Fatalf("InspectImage mismatch on sparse(ext4): %+v", sum)
	}

	// 2. UnpackImage must stream-unsparse, extract files + Cygwin symlinks + fs_config context!
	eng := New(nil, nil, nil)
	workTree := filepath.Join(base, "work", "vendor")
	ctxDir := filepath.Join(base, "work", "vendor.ctx")
	res, err := eng.UnpackImage(context.Background(), UnpackRequest{
		ImagePath:     sparseExt4Path,
		PartitionName: "vendor",
		WorkTreeDir:   workTree,
		ContextDir:    ctxDir,
	}, nil)
	if err != nil {
		t.Fatalf("UnpackImage sparse(ext4) failed: %v", err)
	}
	if res.Filesystem != "ext4" || !res.WasSparse || res.FileCount < 1 || res.SymlinkCount != 1 {
		t.Fatalf("unexpected UnpackResult: %+v", res)
	}

	// Verify file content
	gotProp, err := os.ReadFile(filepath.Join(workTree, "etc", "build.prop"))
	if err != nil || string(gotProp) != string(propPayload) {
		t.Fatalf("extracted build.prop mismatch: %q err=%v", string(gotProp), err)
	}

	// Verify Cygwin symlink on disk without Admin privileges
	target, isLink, err := cygsymlink.Read(filepath.Join(workTree, "etc", "prop.link"))
	if err != nil || !isLink || target != "build.prop" {
		t.Fatalf("extracted symlink mismatch: isLink=%v target=%q err=%v", isLink, target, err)
	}

	// Verify locked fs_config preserved uid=0 gid=2000 mode=0640
	bundle, err := fsctx.Load(ctxDir)
	if err != nil {
		t.Fatalf("fsctx.Load failed: %v", err)
	}
	ent := bundle.FsConfig["etc/build.prop"]
	if ent.GID != 2000 || ent.Mode != 0o640 {
		t.Fatalf("expected gid=2000 mode=0640 in locked fs_config, got %+v", ent)
	}
	if _, ok := bundle.FileContexts["etc/build.prop"]; ok {
		t.Fatal("unlabelled ext4 fixture acquired a synthetic SELinux label")
	}
}
