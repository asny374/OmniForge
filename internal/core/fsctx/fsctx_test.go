package fsctx

import (
	"archive/tar"
	"bytes"
	"io"
	"os"
	"path/filepath"
	"testing"

	"omniforge/internal/core/cygsymlink"
)

func TestContextBundleSaveLoadReconcileAndPAXTar(t *testing.T) {
	base := filepath.Join(t.TempDir(), "上下文 测试 工程")
	workDir := filepath.Join(base, "work", "opcust")
	ctxDir := filepath.Join(base, "work", "opcust.ctx")

	if err := os.MkdirAll(filepath.Join(workDir, "etc"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(workDir, "bin"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(workDir, "etc", "prop.default"), []byte("ro.vendor.test=1\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(workDir, "bin", "helper"), []byte("#!/system/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := cygsymlink.Write(filepath.Join(workDir, "etc", "prop.link"), "prop.default"); err != nil {
		t.Fatal(err)
	}

	rawFsCfg := `/ 0 0 0755
/etc 0 0 0755
/etc/prop.default 0 0 0644
/bin 0 2000 0755
/bin/helper 0 2000 0755 capabilities=0xc0
`
	rawFileCtx := `/ u:object_r:vendor_file:s0
/etc u:object_r:vendor_configs_file:s0
/etc/prop\.default u:object_r:vendor_configs_file:s0
/bin(/.*)? u:object_r:vendor_toolbox_exec:s0
`
	lits, pats := ParseFileContexts(rawFileCtx, "opcust")
	bundle := &ContextBundle{
		Meta: Metadata{
			PartitionName:     "opcust",
			FilesystemType:    "erofs",
			LogicalImageBytes: 65536,
			BlockSize:         4096,
			AlignmentBytes:    4096,
			FixedTimestamp:    1700000000,
			Compressor:        "lz4hc,9",
		},
		FsConfig:     ParseFsConfig(rawFsCfg, "opcust"),
		FileContexts: lits,
		RawRegexCtx:  pats,
	}

	// Reconcile must pick up the newly added symlink etc/prop.link and infer SELinux label from /etc
	if err := bundle.ReconcileWithTree(workDir); err != nil {
		t.Fatalf("ReconcileWithTree failed: %v", err)
	}
	if bundle.Symlinks["etc/prop.link"] != "prop.default" {
		t.Fatalf("expected symlink recorded, got %+v", bundle.Symlinks)
	}
	if bundle.FileContexts["etc/prop.link"] != "u:object_r:vendor_configs_file:s0" {
		t.Fatalf("expected inferred vendor_configs_file label on etc/prop.link, got %q", bundle.FileContexts["etc/prop.link"])
	}
	if bundle.FileContexts["bin/helper"] != "u:object_r:vendor_toolbox_exec:s0" {
		t.Fatalf("expected regex matched vendor_toolbox_exec on bin/helper, got %q", bundle.FileContexts["bin/helper"])
	}
	if bundle.FsConfig["bin/helper"].Capabilities != 0xc0 {
		t.Fatalf("expected capabilities 0xc0 preserved, got 0x%x", bundle.FsConfig["bin/helper"].Capabilities)
	}

	// Save & Load roundtrip
	if err := bundle.Save(ctxDir); err != nil {
		t.Fatalf("Save failed: %v", err)
	}
	loaded, err := Load(ctxDir)
	if err != nil {
		t.Fatalf("Load failed: %v", err)
	}
	if loaded.Meta.Compressor != "lz4hc,9" || loaded.Symlinks["etc/prop.link"] != "prop.default" {
		t.Fatalf("loaded context mismatch: %+v", loaded)
	}

	// Build PAX tar and verify native TypeSymlink + SCHILY.xattr.security.selinux
	var tarBuf bytes.Buffer
	if err := loaded.WritePAXTar(workDir, &tarBuf); err != nil {
		t.Fatalf("WritePAXTar failed: %v", err)
	}

	tr := tar.NewReader(&tarBuf)
	foundSymlink := false
	foundCapFile := false
	for {
		hdr, rErr := tr.Next()
		if rErr == io.EOF {
			break
		}
		if rErr != nil {
			t.Fatalf("tar read error: %v", rErr)
		}
		if hdr.Name == "etc/prop.link" {
			foundSymlink = true
			if hdr.Typeflag != tar.TypeSymlink || hdr.Linkname != "prop.default" {
				t.Fatalf("expected tar.TypeSymlink -> prop.default, got type=%v link=%q", hdr.Typeflag, hdr.Linkname)
			}
			if hdr.PAXRecords["SCHILY.xattr.security.selinux"] != "u:object_r:vendor_configs_file:s0\x00" {
				t.Fatalf("unexpected selinux xattr on symlink: %q", hdr.PAXRecords["SCHILY.xattr.security.selinux"])
			}
		}
		if hdr.Name == "bin/helper" {
			foundCapFile = true
			if hdr.Gid != 2000 || hdr.Mode != 0o755 {
				t.Fatalf("expected gid=2000 mode=0755, got gid=%d mode=%o", hdr.Gid, hdr.Mode)
			}
			if len(hdr.PAXRecords["SCHILY.xattr.security.capability"]) != 20 {
				t.Fatalf("expected 20-byte vfs_cap_data xattr, got len=%d", len(hdr.PAXRecords["SCHILY.xattr.security.capability"]))
			}
		}
	}
	if !foundSymlink || !foundCapFile {
		t.Fatalf("missing expected entries in PAX tar: symlink=%v capFile=%v", foundSymlink, foundCapFile)
	}
}
