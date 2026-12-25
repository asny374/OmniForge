package app

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"omniforge/internal/core/romdiff"
	"omniforge/internal/core/sparse"
	"omniforge/internal/core/taskqueue"
)

func TestFirmwareComparison(t *testing.T) {
	root := t.TempDir()
	svc, err := NewService(filepath.Join(root, "隔离 数据"))
	if err != nil {
		t.Fatal(err)
	}
	defer svc.Shutdown(context.Background())
	run := func(mode, left, right string) comparisonResult {
		t.Helper()
		task := waitImageTestTask(t, svc, svc.CompareFirmware(mode, left, right))
		if task.Status != taskqueue.StatusSucceeded {
			t.Fatalf("compare failed: %+v", task.PublicError)
		}
		result := task.ResultData.(comparisonResult)
		if result.Left != left || result.Right != right || result.Mode != mode {
			t.Fatal(result)
		}
		return result
	}
	read := func(name string) []byte {
		t.Helper()
		b, err := os.ReadFile(name)
		if err != nil {
			t.Fatal(err)
		}
		return b
	}
	left, right := filepath.Join(root, "基准 目录"), filepath.Join(root, "对照 目录")
	for _, dir := range []string{left, right} {
		if err := os.MkdirAll(filepath.Join(dir, "etc"), 0700); err != nil {
			t.Fatal(err)
		}
		writeP1Fixture(t, filepath.Join(dir, "相同"), nil)
	}
	writeP1Fixture(t, filepath.Join(left, "etc", "配置.prop"), []byte("a=1"))
	writeP1Fixture(t, filepath.Join(right, "etc", "配置.prop"), []byte("a=2"))
	writeP1Fixture(t, filepath.Join(left, "删除"), []byte("x"))
	for i := 0; i < 105; i++ {
		writeP1Fixture(t, filepath.Join(right, fmt.Sprint(i)), []byte("x"))
	}
	result := run("directory", left, right)
	if result.Added != 105 || result.Removed != 1 || result.Modified != 1 || result.Same != 1 || len(result.Changes) != 100 {
		t.Fatalf("incorrect summary: %+v", result.Summary)
	}
	var report struct {
		Summary romdiff.Summary
		Entries []romdiff.Change
	}
	if err := json.Unmarshal(read(filepath.Join(result.ReportDir, "compare.json")), &report); err != nil || len(report.Entries) != 107 || report.Summary != result.Summary {
		t.Fatal(err, len(report.Entries))
	}
	if !bytes.Contains(read(filepath.Join(result.ReportDir, "compare.md")), []byte("etc/配置.prop")) {
		t.Fatal("missing file beyond preview")
	}
	if same := run("directory", left, left); same.Same != 3 || len(same.Changes) != 0 {
		t.Fatal(same)
	}
	raw := filepath.Join(root, "raw.img")
	writeP1Fixture(t, raw, make([]byte, 4096))
	encoded := filepath.Join(root, "vendor.img")
	if err := sparse.SparseFromFile(context.Background(), raw, encoded, 4096, nil); err != nil {
		t.Fatal(err)
	}
	vendor := read(encoded)
	makeTGZ := func(prefix string, index uint64, duplicate bool) string {
		var buf bytes.Buffer
		gz := gzip.NewWriter(&buf)
		tw := tar.NewWriter(gz)
		add := func(name string, b []byte) {
			if err := tw.WriteHeader(&tar.Header{Name: prefix + "/" + name, Size: int64(len(b)), Mode: 0644}); err != nil {
				t.Fatal(err)
			}
			if _, err := tw.Write(b); err != nil {
				t.Fatal(err)
			}
		}
		add("flash_all.bat", []byte("rem test"))
		add("images/vendor.img", vendor)
		add("images/vbmeta.img", fixtureVBMeta(t, index, vendor))
		add("images/boot.img", append(make([]byte, 8192), byte(index)))
		if duplicate {
			add("flash_all.bat", nil)
		}
		if err := tw.Close(); err != nil {
			t.Fatal(err)
		}
		if err := gz.Close(); err != nil {
			t.Fatal(err)
		}
		dest := filepath.Join(root, prefix+".tgz")
		writeP1Fixture(t, dest, buf.Bytes())
		return dest
	}
	a, b := makeTGZ("版本 A", 1, false), makeTGZ("版本 B", 2, false)
	archive := run("archive", a, b)
	if archive.Partitions != 3 || archive.ChangedPartitions != 2 || archive.Modified != 2 || archive.Same != 2 || archive.LeftSHA != fmt.Sprintf("%x", sha256.Sum256(read(a))) {
		t.Fatal(archive)
	}
	if archive.Changes[0].Path != "images/boot.img" || archive.Changes[0].Before.SHA256 == archive.Changes[0].After.SHA256 || !strings.Contains(archive.Changes[1].After.AVB, "回滚 2") {
		t.Fatal(archive.Changes)
	}
	if !bytes.Contains(read(filepath.Join(archive.ReportDir, "compare.md")), []byte("展开 4096 字节")) {
		t.Fatal("missing Sparse size")
	}
	invalid := waitImageTestTask(t, svc, svc.CompareFirmware("archive", a, makeTGZ("重复", 3, true)))
	if invalid.Status != taskqueue.StatusFailed {
		t.Fatal("accepted duplicate")
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := saveComparison(ctx, svc.dataRoot, romdiff.Report{}); err == nil {
		t.Fatal("published cancelled report")
	}
	dirs, err := os.ReadDir(filepath.Join(svc.dataRoot, comparisonReports))
	if err != nil || len(dirs) != 3 {
		t.Fatal("partial report left", len(dirs), err)
	}
	if reset := svc.FactoryReset(factoryResetConfirmation); !reset.OK {
		t.Fatal(reset.Error)
	}
	if _, err := os.Stat(archive.ReportDir); !os.IsNotExist(err) {
		t.Fatal("reset left reports")
	}
	if !bytes.Equal(read(filepath.Join(left, "etc", "配置.prop")), []byte("a=1")) {
		t.Fatal("changed source")
	}
}
