package imgengine

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"omniforge/internal/core/apperr"
	"omniforge/internal/core/fsctx"
)

func TestBatch52Ext4RepackPreservesHighUIDAndGID(t *testing.T) {
	ctx := context.Background()
	root := filepath.Join(t.TempDir(), "高位 属主 测试")
	tree := filepath.Join(root, "work")
	ctxDir := filepath.Join(root, "work.ctx")
	if err := os.MkdirAll(filepath.Join(tree, "app"), 0o755); err != nil {
		t.Fatal(err)
	}
	const fileRel = "app/high_owner.prop"
	if err := os.WriteFile(filepath.Join(tree, filepath.FromSlash(fileRel)), []byte("ro.uid=high\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	const highUID = 100042 // > 65535 (uid_high = 1, uid = 34506)
	const highGID = 200042 // > 65535 (gid_high = 3, gid = 3434)
	bundle := &fsctx.ContextBundle{
		Meta: fsctx.Metadata{
			PartitionName:     "vendor",
			FilesystemType:    "ext4",
			BlockSize:         4096,
			LogicalImageBytes: 8 << 20,
			FilesystemBytes:   8 << 20,
			VolumeLabel:       "vendor",
		},
		FsConfig: map[string]fsctx.FsConfigEntry{
			"":      {UID: 0, GID: 0, Mode: 0o755},
			"app":   {UID: highUID, GID: highGID, Mode: 0o755},
			fileRel: {UID: highUID, GID: highGID, Mode: 0o644},
		},
		FileContexts: map[string]string{
			"":      "u:object_r:vendor_file:s0",
			"app":   "u:object_r:vendor_file:s0",
			fileRel: "u:object_r:vendor_configs_file:s0",
		},
	}
	if err := bundle.Save(ctxDir); err != nil {
		t.Fatal(err)
	}

	eng := New(nil, nil, nil)
	outImg := filepath.Join(root, "high_uid.img")
	res, err := eng.RepackExt4(ctx, Ext4RepackRequest{
		WorkTreeDir: tree,
		ContextDir:  ctxDir,
		OutputPath:  outImg,
		ToolsDir:    filepath.Join(root, "tools"),
	}, nil)
	if err != nil {
		t.Fatalf("RepackExt4 failed for UID/GID > 65535: %s", apperr.AsError(err).LogSummary())
	}
	if res.NodesVerified != 3 {
		t.Fatalf("expected 3 verified nodes, got %d", res.NodesVerified)
	}

	roundTrip := filepath.Join(root, "roundtrip")
	unpacked, err := eng.UnpackImage(ctx, UnpackRequest{
		ImagePath:   outImg,
		WorkTreeDir: roundTrip,
		ContextDir:  roundTrip + ".ctx",
	}, nil)
	if err != nil {
		t.Fatalf("UnpackImage roundtrip failed: %v", err)
	}
	got, err := fsctx.Load(unpacked.ContextDir)
	if err != nil {
		t.Fatal(err)
	}
	if got.FsConfig[fileRel].UID != highUID || got.FsConfig[fileRel].GID != highGID {
		t.Fatalf("high UID/GID corrupted after roundtrip: got %+v, want %d:%d", got.FsConfig[fileRel], highUID, highGID)
	}
}
