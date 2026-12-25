package fastboot

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"fmt"
	"path/filepath"
	"testing"

	"omniforge/internal/core/apperr"
)

func TestBatch52RejectsCollidingAndSelfSymlinks(t *testing.T) {
	ctx := context.Background()
	bootBytes := bytes.Repeat([]byte("A"), 4096)

	buildTar := func(extra func(tw *tar.Writer)) []byte {
		var buf bytes.Buffer
		gz := gzip.NewWriter(&buf)
		tw := tar.NewWriter(gz)
		writeReg := func(name string, data []byte) {
			if err := tw.WriteHeader(&tar.Header{Name: name, Typeflag: tar.TypeReg, Mode: 0o644, Size: int64(len(data))}); err != nil {
				t.Fatal(err)
			}
			if _, err := tw.Write(data); err != nil {
				t.Fatal(err)
			}
		}
		writeReg("rom/flash_all.sh", []byte("#!/bin/sh\n"))
		writeReg("rom/images/boot.img", bootBytes)
		extra(tw)
		if err := tw.Close(); err != nil {
			t.Fatal(err)
		}
		if err := gz.Close(); err != nil {
			t.Fatal(err)
		}
		return buf.Bytes()
	}

	cases := []struct {
		name  string
		extra func(tw *tar.Writer)
	}{
		{
			name: "colliding_file_symlink",
			extra: func(tw *tar.Writer) {
				_ = tw.WriteHeader(&tar.Header{Name: "rom/images/boot.img", Typeflag: tar.TypeSymlink, Linkname: "other.img", Mode: 0o777})
			},
		},
		{
			name: "self_dot_symlink",
			extra: func(tw *tar.Writer) {
				_ = tw.WriteHeader(&tar.Header{Name: "rom/loop", Typeflag: tar.TypeSymlink, Linkname: ".", Mode: 0o777})
			},
		},
		{
			name: "parent_dir_symlink",
			extra: func(tw *tar.Writer) {
				_ = tw.WriteHeader(&tar.Header{Name: "rom/images", Typeflag: tar.TypeSymlink, Linkname: "alt", Mode: 0o777})
			},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			src := filepath.Join(dir, "crafted.tgz")
			writeBaselineFixture(t, src, buildTar(tc.extra))
			preview, err := InspectWithScratch(ctx, src, dir, nil)
			if err != nil {
				t.Fatal(err)
			}
			rep := filepath.Join(dir, "boot.img")
			writeBaselineFixture(t, rep, bytes.Repeat([]byte("B"), 4096))
			out := filepath.Join(dir, "out.tgz")
			_, err = Repack(ctx, preview, []Replacement{{Member: "rom/images/boot.img", Source: rep}}, out, 1, nil, nil)
			if err == nil || apperr.AsError(err).Code != apperr.CodeInvalidPath {
				t.Fatalf("expected CodeInvalidPath for %s, got %v", tc.name, err)
			}
		})
	}
}

func TestBatch52ChecksumFilesCappedAndScoped(t *testing.T) {
	ctx := context.Background()
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gz)
	writeReg := func(name string, data []byte) {
		if err := tw.WriteHeader(&tar.Header{Name: name, Typeflag: tar.TypeReg, Mode: 0o644, Size: int64(len(data))}); err != nil {
			t.Fatal(err)
		}
		if _, err := tw.Write(data); err != nil {
			t.Fatal(err)
		}
	}
	writeReg("rom/flash_all.sh", []byte("#!/bin/sh\n"))
	writeReg("rom/images/boot.img", bytes.Repeat([]byte("A"), 4096))
	// 80 unrelated md5sum.xml files outside recognized ROM root.
	for i := 0; i < 80; i++ {
		writeReg(fmt.Sprintf("junk_%03d/md5sum.xml", i), []byte("<data/>"))
	}
	if err := tw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := gz.Close(); err != nil {
		t.Fatal(err)
	}

	dir := t.TempDir()
	src := filepath.Join(dir, "many_manifests.tgz")
	writeBaselineFixture(t, src, buf.Bytes())
	preview, err := InspectWithScratch(ctx, src, dir, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(preview.checksumFiles) != 0 {
		t.Fatalf("expected unrelated checksumFiles to be pruned, got %d entries", len(preview.checksumFiles))
	}
}
