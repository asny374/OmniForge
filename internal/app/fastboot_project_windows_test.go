package app

import (
	"bytes"
	"context"
	"crypto/sha256"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"omniforge/internal/core/fastboot"
	"omniforge/internal/core/imgengine"
	"omniforge/internal/core/taskqueue"
)

func TestFastbootMarkedProjectReopensAfterRestart(t *testing.T) {
	root := t.TempDir()
	dataRoot := filepath.Join(root, "程序 数据")
	output := filepath.Join(root, "自定义 工程位置")
	source := filepath.Join(root, "原厂结构 测试包.tgz")
	svc, err := NewService(dataRoot)
	if err != nil {
		t.Fatal(err)
	}
	stop := func() {
		if svc != nil {
			svc.Shutdown(context.Background())
			svc = nil
		}
	}
	t.Cleanup(stop)
	image, err := os.ReadFile(makePartitionTestImage(t))
	if err != nil {
		t.Fatal(err)
	}
	const vendor, boot, alternate = "rom/images/vendor.img", "rom/images/boot.img", "other/images/boot.img"
	members := map[string][]byte{vendor: image, boot: []byte("boot bytes"), alternate: []byte("other boot bytes"),
		"rom/images/system.img": []byte("unselected"), "other/flash_all.bat": []byte("rem other")}
	writeP1Archive(t, source, members)
	archive, err := os.ReadFile(source)
	if err != nil {
		t.Fatal(err)
	}
	preview := waitImageTestTask(t, svc, svc.PreviewFastboot(source))
	if preview.Status != taskqueue.StatusSucceeded {
		t.Fatal(preview.PublicError)
	}
	for _, invalid := range [][]string{nil, {vendor, vendor}, {vendor, "../bad.img"}} {
		if svc.ImportFastbootProject(preview.ID, invalid, output).OK {
			t.Fatalf("invalid project selection accepted: %v", invalid)
		}
	}
	selection := []string{vendor, alternate, boot}
	job := waitImageTestTask(t, svc, svc.ImportFastbootProject(preview.ID, selection, output))
	if job.Status != taskqueue.StatusSucceeded {
		t.Fatal(job.PublicError)
	}
	created := job.ResultData.(fastbootProjectStatus)
	if created.SourceSHA256 != fmt.Sprintf("%x", sha256.Sum256(archive)) || !created.SourceAvailable ||
		pathIdentity(filepath.Dir(created.Directory)) != pathIdentity(output) || len(created.Images) != 3 {
		t.Fatalf("unexpected imported project: %+v", created)
	}
	if _, err := os.Stat(filepath.Join(dataRoot, fastbootProjectsDir, created.ID+".json")); err != nil {
		t.Fatalf("missing program-side project record: %v", err)
	}
	expectedOrder := []string{alternate, boot, vendor}
	for i, entry := range created.Images {
		if entry.Image.Member != expectedOrder[i] || !entry.Available || filepath.Base(entry.Path) != entry.Image.Name ||
			entry.Path != filepath.Join(created.Directory, filepath.FromSlash(fastbootProjectImagePath(i, entry.Image.Name))) {
			t.Fatalf("wrong imported member %d: %+v", i, entry)
		}
		want := members[entry.Image.Member]
		got, err := os.ReadFile(entry.Path)
		if err != nil || !bytes.Equal(got, want) || entry.SHA256 != fmt.Sprintf("%x", sha256.Sum256(want)) {
			t.Fatalf("wrong bytes for %s: %v", entry.Image.Member, err)
		}
	}
	if entries, err := os.ReadDir(created.Directory); err != nil || len(entries) != 1 || entries[0].Name() != "partitions" {
		t.Fatalf("project should contain only its imported partitions: %v %v", entries, err)
	}
	if contents, err := os.ReadFile(source); err != nil || !bytes.Equal(contents, archive) {
		t.Fatalf("original archive changed during import: %v", err)
	}
	stop()
	svc, err = NewService(dataRoot)
	if err != nil {
		t.Fatal(err)
	}
	listed := svc.ListFastbootProjects()
	if !listed.OK || len(listed.Data) != 1 || listed.Data[0] != created.fastbootProjectSummary {
		t.Fatalf("project not listed on restart: %+v", listed)
	}
	if svc.OpenFastbootProject("../outside").OK {
		t.Fatal("invalid project ID accepted")
	}
	reopened := svc.OpenFastbootProject(created.ID)
	if !reopened.OK || reopened.Data.SourceSHA256 != created.SourceSHA256 || len(reopened.Data.Images) != len(created.Images) {
		t.Fatalf("project could not reopen on restart: %+v", reopened)
	}
	for i, entry := range reopened.Data.Images {
		if entry != created.Images[i] {
			t.Fatalf("project reopened with different member settings: %+v", entry)
		}
	}
	newPreview := waitImageTestTask(t, svc, svc.PreviewFastbootProject(created.ID))
	if result, ok := newPreview.ResultData.(fastboot.Preview); newPreview.Status != taskqueue.StatusSucceeded || !ok || result.SHA256 != created.SourceSHA256 {
		t.Fatalf("source preview not restored: %+v", newPreview.PublicError)
	}
	unpack := waitImageTestTask(t, svc, svc.UnpackPartitionTo(reopened.Data.Images[2].Path, created.Directory))
	if result, ok := unpack.ResultData.(imgengine.UnpackResult); unpack.Status != taskqueue.StatusSucceeded || !ok ||
		result.Filesystem != "ext4" || filepath.Dir(result.ProjectDir) != created.Directory {
		t.Fatalf("marked partition could not unpack into its project: %+v", unpack.PublicError)
	}
	members["rom/images/system.img"] = []byte("changed unselected contents")
	writeP1Archive(t, source, members)
	changed := waitImageTestTask(t, svc, svc.PreviewFastbootProject(created.ID))
	if changed.Status != taskqueue.StatusFailed || !strings.Contains(changed.PublicError.UserMessage, "指纹已变化") {
		t.Fatalf("project reopened a different source archive: %+v", changed)
	}
	staleImport := waitImageTestTask(t, svc, svc.ImportFastbootProject(newPreview.ID, selection, output))
	if staleImport.Status != taskqueue.StatusFailed || !strings.Contains(staleImport.PublicError.UserMessage, "已变化") {
		t.Fatalf("import accepted a different archive: %+v", staleImport)
	}
	if entries, err := os.ReadDir(output); err != nil || len(entries) != 1 {
		t.Fatalf("failed import left project artifacts: %v %v", entries, err)
	}
	moved := filepath.Join(root, "暂时移走.tgz")
	if err := os.Rename(source, moved); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(reopened.Data.Images[0].Path); err != nil {
		t.Fatal(err)
	}
	missing := svc.OpenFastbootProject(created.ID)
	if !missing.OK || missing.Data.SourceAvailable || missing.Data.Images[0].Available || !missing.Data.Images[2].Available {
		t.Fatalf("project did not distinguish missing inputs: %+v", missing)
	}
	if reset := svc.FactoryReset(factoryResetConfirmation); !reset.OK {
		t.Fatal(reset.Error)
	}
	if _, err := os.Stat(created.Directory); !os.IsNotExist(err) {
		t.Fatalf("factory reset left imported project: %v", err)
	}
	if listed := svc.ListFastbootProjects(); !listed.OK || len(listed.Data) != 0 {
		t.Fatalf("factory reset left program-side records: %+v", listed)
	}
	if _, err := os.Stat(moved); err != nil {
		t.Fatalf("factory reset touched an original archive: %v", err)
	}
}
