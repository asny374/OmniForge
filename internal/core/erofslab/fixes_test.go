package erofslab

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/binary"
	iofs "io/fs"
	"os"
	"path/filepath"
	"testing"

	erofs "github.com/erofs/go-erofs"

	"omniforge/internal/core/fsctx"
)

func TestRepackGoErofsPlainPreservesRawSecurityXattrs(t *testing.T) {
	base := t.TempDir()
	workDir := filepath.Join(base, "work")
	ctxDir := filepath.Join(base, "ctx")
	outImg := filepath.Join(base, "plain.erofs.img")

	if err := os.MkdirAll(filepath.Join(workDir, "bin"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(workDir, "bin", "capv3"), []byte("hello-v3"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(workDir, "bin", "capv2"), []byte("hello-v2"), 0o755); err != nil {
		t.Fatal(err)
	}

	var capV3 [24]byte
	binary.LittleEndian.PutUint32(capV3[0:4], 0x03000001)
	binary.LittleEndian.PutUint32(capV3[4:8], 0x000000c0)
	binary.LittleEndian.PutUint32(capV3[8:12], 0x00000020)
	binary.LittleEndian.PutUint32(capV3[20:24], 2000)

	bundle := &fsctx.ContextBundle{
		Meta: fsctx.Metadata{
			PartitionName:  "vendor",
			FilesystemType: "erofs",
			BlockSize:      4096,
			FixedTimestamp: 1700000000,
			Compressor:     "none",
		},
		FsConfig: map[string]fsctx.FsConfigEntry{
			"":          {RelPath: "", UID: 0, GID: 0, Mode: 0o755},
			"bin":       {RelPath: "bin", UID: 0, GID: 2000, Mode: 0o755},
			"bin/capv3": {RelPath: "bin/capv3", UID: 0, GID: 2000, Mode: 0o755, Capabilities: 0xc0},
			"bin/capv2": {RelPath: "bin/capv2", UID: 0, GID: 2000, Mode: 0o755, Capabilities: 0xc0},
		},
		FileContexts: map[string]string{
			"":          "u:object_r:vendor_file:s0",
			"bin":       "u:object_r:vendor_file:s0",
			"bin/capv3": "u:object_r:vendor_exec:s0",
			"bin/capv2": "u:object_r:vendor_exec:s0",
		},
		SecurityXattrs: map[string]map[string]string{
			"bin/capv3": {
				"security.capability": base64.StdEncoding.EncodeToString(capV3[:]),
				"security.selinux":    base64.StdEncoding.EncodeToString([]byte("u:object_r:vendor_exec:s0\x00")),
			},
		},
	}
	if err := bundle.Save(ctxDir); err != nil {
		t.Fatal(err)
	}

	lab := New(nil, nil, nil)
	if _, err := lab.Repack(context.Background(), RepackRequest{
		Route:           RouteGoErofsPlain,
		WorkTreeDir:     workDir,
		ContextDir:      ctxDir,
		OutputImagePath: outImg,
	}); err != nil {
		t.Fatalf("RouteGoErofsPlain Repack failed: %v", err)
	}

	f, err := os.Open(outImg)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	efs, err := erofs.Open(f)
	if err != nil {
		t.Fatalf("erofs.Open failed: %v", err)
	}

	infoV3, err := iofs.Stat(efs, "bin/capv3")
	if err != nil {
		t.Fatal(err)
	}
	stV3 := infoV3.Sys().(*erofs.Stat)
	if !bytes.Equal([]byte(stV3.Xattrs["security.capability"]), capV3[:]) {
		t.Fatalf("go-erofs did not preserve raw V3 security.capability: got %x", []byte(stV3.Xattrs["security.capability"]))
	}
	if stV3.Xattrs["security.selinux"] != "u:object_r:vendor_exec:s0\x00" {
		t.Fatalf("go-erofs security.selinux mismatch: %q", stV3.Xattrs["security.selinux"])
	}

	infoV2, err := iofs.Stat(efs, "bin/capv2")
	if err != nil {
		t.Fatal(err)
	}
	stV2 := infoV2.Sys().(*erofs.Stat)
	if !bytes.Equal([]byte(stV2.Xattrs["security.capability"]), fsctx.EncodeVfsCapV2(0xc0)) {
		t.Fatalf("go-erofs V2 fallback mismatch: got %x", []byte(stV2.Xattrs["security.capability"]))
	}
}
