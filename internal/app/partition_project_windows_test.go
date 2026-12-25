package app

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/diskfs/go-diskfs/backend/file"
	"github.com/diskfs/go-diskfs/filesystem/ext4"

	"omniforge/internal/core/imgengine"
	"omniforge/internal/core/propedit"
	"omniforge/internal/core/sparse"
	"omniforge/internal/core/taskqueue"
)

func TestPartitionProjectInCustomLocation(t *testing.T) {
	dataRoot := filepath.Join(t.TempDir(), "程序 数据")
	outputRoot := filepath.Join(t.TempDir(), "自选 工程")
	source := makePartitionTestImage(t)
	ctx := context.Background()
	svc, err := NewService(dataRoot)
	if err != nil {
		t.Fatal(err)
	}
	stop := func() {
		if svc != nil {
			svc.Shutdown(ctx)
			svc = nil
		}
	}
	t.Cleanup(stop)

	task := partitionTestTask(t, svc, svc.UnpackPartitionTo(source, outputRoot))
	unpacked, ok := task.ResultData.(imgengine.UnpackResult)
	if task.Status != taskqueue.StatusSucceeded || !ok {
		t.Fatalf("custom unpack failed: %+v", task.PublicError)
	}
	projectDir := filepath.Dir(filepath.Dir(unpacked.WorkTreeDir))
	if pathIdentity(filepath.Dir(projectDir)) != pathIdentity(outputRoot) {
		t.Fatalf("unpack did not use the selected location: %s", projectDir)
	}
	if pathIdentity(unpacked.ProjectDir) != pathIdentity(projectDir) {
		t.Fatalf("unpack did not publish the project directory: %s", unpacked.ProjectDir)
	}
	stateDir := filepath.Dir(unpacked.ContextDir)
	if pathIdentity(filepath.Dir(stateDir)) != pathIdentity(filepath.Join(dataRoot, internalDataDir, "project-state")) {
		t.Fatalf("unexpected state path: %s", stateDir)
	}
	for _, path := range []string{filepath.Join(dataRoot, "config", "settings.yaml"),
		filepath.Join(stateDir, partitionProjectFile), filepath.Join(unpacked.ContextDir, "context.yaml")} {
		if _, err := os.Stat(path); err != nil {
			t.Fatal(err)
		}
	}
	if entries, err := os.ReadDir(filepath.Dir(unpacked.WorkTreeDir)); err != nil || len(entries) != 1 {
		t.Fatalf("work directory should contain only the partition tree: %v, %v", entries, err)
	}
	propPath := filepath.Join(unpacked.WorkTreeDir, "build.prop")
	before := svc.ReadProp(unpacked.WorkTreeDir, propPath)
	if !before.OK || len(before.Data.Properties) != 1 || before.Data.Properties[0].Value != "original" {
		t.Fatalf("could not read unpacked property: %+v", before)
	}
	edit := svc.EditProp(unpacked.WorkTreeDir, propPath, before.Data.SHA256, propedit.Edit{Line: 1, Key: "ro.test", Value: "edited"})
	if !edit.OK || len(edit.Data.History) != 1 {
		t.Fatalf("could not edit property: %+v", edit)
	}
	if _, err := os.Stat(filepath.Join(stateDir, "logs", "prop")); err != nil {
		t.Fatal(err)
	}
	stop()
	svc, err = NewService(dataRoot)
	if err != nil {
		t.Fatal(err)
	}
	afterRestart := svc.ReadProp(unpacked.WorkTreeDir, propPath)
	if !afterRestart.OK || afterRestart.Data.SHA256 != edit.Data.SHA256 || len(afterRestart.Data.History) != 1 {
		t.Fatalf("could not recover project and edit history: %+v", afterRestart)
	}
	restored := svc.RestoreProp(unpacked.WorkTreeDir, propPath, afterRestart.Data.SHA256, 0)
	if !restored.OK || restored.Data.SHA256 != before.Data.SHA256 {
		t.Fatalf("could not restore original property: %+v", restored)
	}

	task = partitionTestTask(t, svc, svc.RepackExt4(unpacked.WorkTreeDir))
	repacked, ok := task.ResultData.(ext4Export)
	if task.Status != taskqueue.StatusSucceeded || !ok {
		t.Fatalf("repack from custom location failed: %+v", task.PublicError)
	}
	if filepath.Dir(repacked.OutputDir) != filepath.Join(projectDir, "out") ||
		filepath.Dir(repacked.ReportDir) != filepath.Join(stateDir, "reports") {
		t.Fatalf("unexpected repack paths: %+v", repacked)
	}
	if files, err := os.ReadDir(repacked.OutputDir); err != nil || len(files) != 1 || files[0].Name() != "partition.img" {
		t.Fatalf("repack output should contain only the image: %v, %v", files, err)
	}
	if _, err := os.Stat(repacked.ReportPath); err != nil {
		t.Fatal(err)
	}

	badImage := filepath.Join(t.TempDir(), "坏镜像.img")
	if err := os.WriteFile(badImage, []byte("invalid"), 0644); err != nil {
		t.Fatal(err)
	}
	task = partitionTestTask(t, svc, svc.UnpackPartitionTo(badImage, outputRoot))
	if task.Status != taskqueue.StatusFailed {
		t.Fatalf("expected unsupported image to fail: %+v", task)
	}
	for _, dir := range []string{outputRoot, filepath.Dir(stateDir)} {
		if entries, err := os.ReadDir(dir); err != nil || len(entries) != 1 {
			t.Fatalf("failed unpack changed %s: %v, %v", dir, entries, err)
		}
	}
}

func makePartitionTestImage(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	raw := filepath.Join(dir, "raw.img")
	img, err := os.Create(raw)
	if err != nil {
		t.Fatal(err)
	}
	defer img.Close()
	const size = 16 * 1024 * 1024
	if err := img.Truncate(size); err != nil {
		t.Fatal(err)
	}
	fsys, err := ext4.Create(file.New(img, false), size, 0, 512, &ext4.Params{VolumeName: "test"})
	if err != nil {
		t.Fatal(err)
	}
	prop, err := fsys.OpenFile("build.prop", os.O_CREATE|os.O_RDWR)
	if err != nil {
		t.Fatal(err)
	}
	_, writeErr := prop.Write([]byte("ro.test=original\n"))
	closeErr := prop.Close()
	if writeErr != nil || closeErr != nil {
		t.Fatalf("could not write test property: %v, %v", writeErr, closeErr)
	}
	if err := fsys.Close(); err != nil {
		t.Fatal(err)
	}
	input := filepath.Join(dir, "原始 稀疏镜像.img")
	if err := sparse.SparseFromFile(context.Background(), raw, input, 4096, nil); err != nil {
		t.Fatal(err)
	}
	return input
}

func partitionTestTask(t *testing.T, svc *Service, queued Response[string]) taskqueue.TaskSnapshot {
	t.Helper()
	if !queued.OK {
		t.Fatalf("could not queue task: %+v", queued.Error)
	}
	deadline := time.Now().Add(30 * time.Second)
	for time.Now().Before(deadline) {
		task, _ := svc.queue.Get(queued.Data)
		switch task.Status {
		case taskqueue.StatusSucceeded, taskqueue.StatusFailed, taskqueue.StatusCancelled:
			return task
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for task %s", queued.Data)
	return taskqueue.TaskSnapshot{}
}
