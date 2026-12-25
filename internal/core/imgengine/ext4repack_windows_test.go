package imgengine

import (
	"context"
	"encoding/base64"
	"os"
	"path/filepath"
	"testing"

	"omniforge/internal/core/apperr"
	"omniforge/internal/core/cygsymlink"
	"omniforge/internal/core/fsctx"
)

func TestExt4RepackPreservesDirectoryDataAndSecurity(t *testing.T) {
	ctx := context.Background()
	root := filepath.Join(t.TempDir(), "工作区 中文路径")
	tree := filepath.Join(root, "解包目录")
	meta := filepath.Join(root, "锁定 上下文")
	if err := os.MkdirAll(filepath.Join(tree, "etc"), 0755); err != nil {
		t.Fatal(err)
	}
	const prop = "etc/属性  文件.prop"
	const alias = "etc/链接副本.prop"
	if err := os.WriteFile(filepath.Join(tree, filepath.FromSlash(prop)), []byte("ro.test=edited 中文\n"), 0644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(tree, filepath.FromSlash(alias)), []byte("ro.test=edited 中文\n"), 0644); err != nil {
		t.Fatal(err)
	}
	if err := cygsymlink.Write(filepath.Join(tree, "配置 链接"), prop); err != nil {
		t.Fatal(err)
	}
	const label = "u:object_r:vendor_configs_file:s0"
	capability := fsctx.EncodeVfsCapV2(0xc0)
	capability[8] = 0x40 // Inheritable bits must survive in addition to the displayed permitted mask.
	bundle := &fsctx.ContextBundle{
		Meta: fsctx.Metadata{PartitionName: "vendor", FilesystemType: "ext4", BlockSize: 4096, SparseBlockSize: 4096,
			LogicalImageBytes: 16 << 20, FilesystemBytes: 8 << 20, UUID: "d4e41a38-4cf5-4ced-bc29-29ff6d540e6f", VolumeLabel: "vendor",
			Ext4HardLinks: map[string]string{alias: prop}},
		FsConfig: map[string]fsctx.FsConfigEntry{
			"":      {UID: 123, GID: 321, Mode: 0711},
			"etc":   {UID: 78, GID: 123, Mode: 01755},
			prop:    {UID: 42, GID: 2000, Mode: 04755, Capabilities: 0xc0},
			alias:   {UID: 42, GID: 2000, Mode: 04755, Capabilities: 0xc0},
			"配置 链接": {UID: 101, GID: 102, Mode: 0777},
		},
		FileContexts: map[string]string{"": label, "etc": label, prop: label, alias: label, "配置 链接": label},
		SecurityXattrs: map[string]map[string]string{
			prop:  {"security.capability": base64.StdEncoding.EncodeToString(capability)},
			alias: {"security.capability": base64.StdEncoding.EncodeToString(capability)},
		},
	}
	engine := New(nil, nil, nil)
	for _, name := range []string{"raw", "sparse"} {
		t.Run(name, func(t *testing.T) {
			bundle.Meta.WasSparse = name == "sparse"
			if err := bundle.Save(meta); err != nil {
				t.Fatal(err)
			}
			res, err := engine.RepackExt4(ctx, Ext4RepackRequest{WorkTreeDir: tree, ContextDir: meta,
				OutputPath: filepath.Join(root, "成品 "+name+".img"), ToolsDir: filepath.Join(root, "工具 仓")}, nil)
			if err != nil {
				t.Fatalf("ext4 repack: %s", apperr.AsError(err).LogSummary())
			}
			if res.FilesVerified != 2 || res.NodesVerified != 5 || res.SymlinksVerified != 1 || res.HardLinksVerified != 1 ||
				res.LabelledNodes != 5 || res.CapabilityNodes != 2 || res.Sparse != bundle.Meta.WasSparse ||
				res.LogicalBytes != 16<<20 || res.FilesystemBytes != 8<<20 || len(res.SHA256) != 64 {
				t.Fatalf("unexpected verification counts: %+v", res)
			}
			roundTrip := filepath.Join(root, "解回 "+name)
			unpacked, err := engine.UnpackImage(ctx, UnpackRequest{ImagePath: res.ImagePath, ContextDir: roundTrip + ".ctx", WorkTreeDir: roundTrip}, nil)
			if err != nil {
				t.Fatalf("ext4 unpack: %s", apperr.AsError(err).LogSummary())
			}
			got, err := fsctx.Load(unpacked.ContextDir)
			if err != nil {
				t.Fatal(err)
			}
			if got.Meta.FilesystemBytes != bundle.Meta.FilesystemBytes ||
				got.SecurityXattrs[prop]["security.capability"] != bundle.SecurityXattrs[prop]["security.capability"] ||
				len(got.Meta.Ext4HardLinks) != 1 {
				t.Fatalf("unpacked metadata differs: %+v", got)
			}
		})
	}
}
