package app

import (
	"context"
	"encoding/json"
	"omniforge/internal/core/fastboot"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestFirmwareHashes(t *testing.T) {
	root := t.TempDir()
	s, err := NewService(filepath.Join(root, "隔离 数据"))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Shutdown(context.Background())
	src := filepath.Join(root, "测试 A.tgz")
	writeFastbootFixture(t, src, make([]byte, 8192), "hello", true)
	task := partitionTestTask(t, s, s.PreviewFastboot(src))
	p := task.ResultData.(fastboot.Preview)
	if err = s.checkFirmwareHash(src, p.SHA256); err != nil {
		t.Fatal(err)
	}
	r := FirmwareHash{Name: filepath.Base(src), SHA: strings.Repeat("A", 64), Source: "独立参考", Model: "机型", Version: "1"}
	merge := func(rows ...FirmwareHash) bool {
		b, _ := json.Marshal(rows)
		return s.FirmwareHashes("merge", string(b)).OK
	}
	if !merge(r) || !merge(r) {
		t.Fatal("save")
	}
	if s.ImportFastbootProject(task.ID, []string{p.Images[1].Member}, root).OK {
		t.Fatal("accepted mismatch")
	}
	r.SHA = p.SHA256
	other := r
	other.Name = "other.tgz"
	if merge(other, r) || len(s.FirmwareHashes("list", "").Data) != 1 {
		t.Fatal("partial merge")
	}
	if !s.FirmwareHashes("delete", r.Name).OK || !merge(r) || s.checkFirmwareHash(src, p.SHA256) != nil {
		t.Fatal("match")
	}
	accepted := s.ImportFastbootProject(task.ID, []string{p.Images[1].Member}, root)
	if !accepted.OK {
		t.Fatal("rejected match")
	}
	out := s.ExportFirmwareHashes(root)
	b, e := os.ReadFile(out.Data)
	if e != nil || !s.FirmwareHashes("merge", string(b)).OK {
		t.Fatal(e)
	}
	for _, input := range []string{"[]", "null", "[{}]", string(b) + "[]", strings.Repeat("x", maxHashBytes+1)} {
		if s.FirmwareHashes("merge", input).OK {
			t.Fatal("bad input")
		}
	}
	if got := waitImageTestTask(t, s, accepted); got.Status != "succeeded" {
		t.Fatal(got.PublicError)
	}
	if !s.FactoryReset(factoryResetConfirmation).OK || len(s.FirmwareHashes("list", "").Data) != 0 {
		t.Fatal("reset")
	}
	if _, err := os.Stat(out.Data); err != nil {
		t.Fatal(err)
	}
}
