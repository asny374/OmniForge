package app

import (
	"bytes"
	"context"
	"fmt"
	"github.com/erofs/go-erofs"
	"omniforge/internal/core/imgengine"
	"omniforge/internal/core/sparse"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestBrowsePartition(t *testing.T) {
	ctx := context.Background()
	root := t.TempDir()
	svc, err := NewService(filepath.Join(root, "隔离 数据"))
	if err != nil {
		t.Fatal(err)
	}
	defer svc.Shutdown(ctx)
	ext := makePartitionTestImage(t)
	er := filepath.Join(root, "中文 镜像.img")
	f, err := os.Create(er)
	if err != nil {
		t.Fatal(err)
	}
	w := erofs.Create(f, erofs.WithTempDir(root))
	if err = w.Mkdir("/etc", 0755); err != nil {
		t.Fatal(err)
	}
	add := func(name, data string) {
		o, err := w.Create(name)
		if err != nil {
			t.Fatal(err)
		}
		if _, err = o.Write([]byte(data)); err != nil {
			t.Fatal(err)
		}
		if err = o.Close(); err != nil {
			t.Fatal(err)
		}
	}
	add("/etc/配置 文件.prop", "ro.test=中文\n")
	add("/binary", "a\x00b")
	add("/large", strings.Repeat("a", 65537))
	if err = w.Symlink("etc", "/alias"); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 100; i++ {
		add(fmt.Sprintf("/z%03d", i), "x")
	}
	if err = w.Close(); err != nil {
		t.Fatal(err)
	}
	f.Close()
	se := er + ".sparse"
	if err = sparse.SparseFromFile(ctx, er, se, 4096, nil); err != nil {
		t.Fatal(err)
	}
	for _, src := range []string{ext, filepath.Join(filepath.Dir(ext), "raw.img"), er, se} {
		before, _ := os.ReadFile(src)
		task := partitionTestTask(t, svc, svc.BrowsePartition(src, ".", "", 0))
		page, ok := task.ResultData.(imgengine.BrowserPage)
		if !ok || page.Sparse != (src == ext || src == se) {
			t.Fatalf("%s %+v", src, task)
		}
		dir, leaf, want := ".", "build.prop", "ro.test=original\n"
		if src == er || src == se {
			dir, leaf, want = "etc", "配置 文件.prop", "ro.test=中文\n"
			if len(page.Items) != 100 || page.Total != 104 || page.Items[0].Name != "etc" {
				t.Fatal(page.Total, page.Items[0])
			}
			p, e := imgengine.Browse(ctx, src, ".", "", 1)
			if e != nil || len(p.Items) != 4 {
				t.Fatal(e)
			}
		}
		result, e := imgengine.Browse(ctx, src, dir, leaf, 0)
		if e != nil || result.Text != want {
			t.Fatalf("%s %v got %q", src, e, result.Text)
		}
		after, _ := os.ReadFile(src)
		if !bytes.Equal(before, after) {
			t.Fatal("modified")
		}
	}
	for _, pair := range [][2]string{{".", "large"}, {".", "binary"}, {".", "alias"}, {"alias", ""}, {"..", ""}, {"etc", "../binary"}, {".", "missing"}} {
		if _, err := imgengine.Browse(ctx, er, pair[0], pair[1], 0); err == nil {
			t.Fatal(pair)
		}
	}
	cancelled, cancel := context.WithCancel(ctx)
	cancel()
	if _, err := imgengine.Browse(cancelled, er, ".", "", 0); err != context.Canceled {
		t.Fatal(err)
	}
}
