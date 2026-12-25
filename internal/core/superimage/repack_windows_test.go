package superimage

import (
	"bytes"
	"context"
	"crypto/sha256"
	"os"
	"path/filepath"
	"testing"

	"omniforge/internal/core/executil"
	"omniforge/internal/core/toolset"
)

func TestLpmakeRoundTripWithChineseSpacePaths(t *testing.T) {
	ctx := context.Background()
	root := filepath.Join(t.TempDir(), "工具与产物 中文空格")
	if err := os.MkdirAll(root, 0755); err != nil {
		t.Fatal(err)
	}
	tools, err := toolset.NewManager(nil).EnsurePartitionTools(root)
	if err != nil {
		t.Fatal(err)
	}
	runner := executil.NewRunner(nil)
	system := bytes.Repeat([]byte("system-a"), 512)
	vendor := bytes.Repeat([]byte("vendor-a"), 512)
	replacement := []byte("new vendor")
	for name, content := range map[string][]byte{"system.img": system, "vendor.img": vendor, "替换 分区.img": replacement} {
		if err := os.WriteFile(filepath.Join(root, name), content, 0644); err != nil {
			t.Fatal(err)
		}
	}
	for _, name := range []string{"raw", "sparse"} {
		t.Run(name, func(t *testing.T) {
			source := name + ".img"
			args := []string{"--metadata-size", "65536", "--metadata-slots", "2", "--device", "super:16777216:1048576:0",
				"--group", "main_a:7340032", "--group", "main_b:7340032", "--partition", "system_a:readonly:4096:main_a",
				"--partition", "vendor_a:readonly:4096:main_a", "--partition", "system_b:readonly:0:main_b",
				"--image", "system_a=system.img", "--image", "vendor_a=vendor.img", "--output", source}
			if name == "sparse" {
				args = append(args, "--sparse", "--virtual-ab")
			}
			if _, err := runner.Run(ctx, executil.Request{BinaryPath: tools.MakeExe, WorkDir: root, Args: args}); err != nil {
				t.Fatal(err)
			}
			source = filepath.Join(root, source)
			original, err := os.ReadFile(source)
			if err != nil {
				t.Fatal(err)
			}
			image, err := Open(ctx, source, 1)
			if err != nil {
				t.Fatal(err)
			}
			defer image.Close()
			planImage := *image
			planImage.Layout.Geometry.SlotCount = 1
			planImage.Layout.Groups = append([]Group(nil), image.Layout.Groups...)
			planImage.Layout.Groups[1].MaximumBytes = 4096
			if _, _, err := planImage.repackPlan(ctx); err == nil {
				t.Fatal("repack plan accepted a group above its capacity")
			}
			out := filepath.Join(root, "重组成品 "+name+".img")
			report, err := image.Repack(ctx, tools, runner, out, Replacement{Partition: "vendor_a", Path: filepath.Join(root, "替换 分区.img")}, nil)
			if err != nil {
				t.Fatal(err)
			}
			if len(report.PartitionHashes) != 2 || report.Sparse != (name == "sparse") || report.Replacement != "vendor_a" {
				t.Fatalf("unexpected report: %+v", report)
			}
			got, err := Open(ctx, out, 0)
			if err != nil {
				t.Fatal(err)
			}
			defer got.Close()
			newVendor := make([]byte, len(vendor))
			copy(newVendor, replacement)
			for part, expected := range map[string][]byte{"system_a": system, "vendor_a": newVendor} {
				path := filepath.Join(t.TempDir(), part+".img")
				if _, err := got.Extract(ctx, part, path, nil); err != nil {
					t.Fatal(err)
				}
				readBack, err := os.ReadFile(path)
				if err != nil || !bytes.Equal(readBack, expected) {
					t.Fatalf("%s round trip mismatch: %v", part, err)
				}
			}
			current, err := os.ReadFile(source)
			if err != nil || sha256.Sum256(current) != sha256.Sum256(original) {
				t.Fatalf("source image changed: %v", err)
			}
		})
	}
}
