package app

import (
	"bytes"
	"context"
	"crypto/sha256"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"omniforge/internal/core/executil"
	"omniforge/internal/core/imgengine"
	"omniforge/internal/core/propedit"
	"omniforge/internal/core/taskqueue"
	"omniforge/internal/core/toolset"
)

func TestExt4LayoutExport(t *testing.T) {
	root := t.TempDir()
	svc, err := NewService(filepath.Join(root, "程序 数据"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { svc.Shutdown(context.Background()) })
	projects := filepath.Join(root, "自选 工程")
	source := makeExt4LayoutTestImage(t, svc, "original")
	f, err := os.OpenFile(source, os.O_WRONLY|os.O_APPEND, 0)
	if err != nil {
		t.Fatal(err)
	}
	tail := bytes.Repeat([]byte("nonzero preserved data\n"), 24000)
	_, err = f.Write(tail)
	if closeErr := f.Close(); err != nil || closeErr != nil {
		t.Fatalf("append fixture tail: %v, %v", err, closeErr)
	}
	project := unpackLayoutTestImage(t, svc, source, projects)
	propPath := filepath.Join(project.WorkTreeDir, "build.prop")
	before := svc.ReadProp(project.WorkTreeDir, propPath)
	if !before.OK {
		t.Fatal(before.Error)
	}
	for _, tc := range []struct {
		value string
		bytes int
	}{
		{value: "origina1", bytes: 1},
		{value: "longer than the original value"},
		{value: "x"},
	} {
		t.Run(tc.value, func(t *testing.T) {
			current := svc.ReadProp(project.WorkTreeDir, propPath)
			edit := svc.EditProp(project.WorkTreeDir, propPath, current.Data.SHA256, propedit.Edit{Line: 1, Key: "ro.test", Value: tc.value})
			if !edit.OK {
				t.Fatal(edit.Error)
			}
			if svc.ExportExt4Layout(project.WorkTreeDir, propPath, before.Data.SHA256, source).OK {
				t.Fatal("stale property snapshot was accepted")
			}
			res := exportLayoutTestImage(t, svc, project, source, propPath, edit.Data.SHA256)
			if res.SourceSHA256 != project.SourceSHA256 || res.NewFileBytes != len("ro.test="+tc.value+"\n") ||
				res.TrailingSHA256 != fmt.Sprintf("%x", sha256.Sum256(tail)) || res.FilesystemWarning != "" ||
				(tc.bytes != 0 && res.ChangedBytes != int64(tc.bytes)) {
				t.Fatalf("unexpected layout report: %+v", res)
			}
			if filepath.Dir(res.OutputDir) != filepath.Join(project.ProjectDir, "out") ||
				filepath.Dir(res.ReportDir) != filepath.Join(filepath.Dir(project.ContextDir), "reports") {
				t.Fatalf("output and report locations are wrong: %+v", res)
			}
			if _, err := os.Stat(res.ReportPath); err != nil {
				t.Fatal(err)
			}
			roundTrip := unpackLayoutTestImage(t, svc, res.ImagePath, projects)
			roundProp := svc.ReadProp(roundTrip.WorkTreeDir, filepath.Join(roundTrip.WorkTreeDir, "build.prop"))
			if !roundProp.OK || roundProp.Data.Properties[0].Value != tc.value {
				t.Fatalf("read back exported file: %+v", roundProp)
			}
		})
	}
	edit := svc.ReadProp(project.WorkTreeDir, propPath)
	wrongSource := filepath.Join(root, "other.img")
	changed := bytes.Clone(tail)
	changed[0] ^= 1
	original, err := os.ReadFile(source)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(wrongSource, append(original[:len(original)-len(tail)], changed...), 0644); err != nil {
		t.Fatal(err)
	}
	task := waitImageTestTask(t, svc, svc.ExportExt4Layout(project.WorkTreeDir, propPath, edit.Data.SHA256, wrongSource))
	if task.Status != taskqueue.StatusFailed || !strings.Contains(task.PublicError.UserMessage, "SHA-256") {
		t.Fatalf("accepted wrong source: %+v", task)
	}
	large := svc.EditProp(project.WorkTreeDir, propPath, edit.Data.SHA256, propedit.Edit{Line: 1, Key: "ro.test", Value: strings.Repeat("a", 4096)})
	if !large.OK {
		t.Fatal(large.Error)
	}
	task = waitImageTestTask(t, svc, svc.ExportExt4Layout(project.WorkTreeDir, propPath, large.Data.SHA256, source))
	if task.Status != taskqueue.StatusFailed || !strings.Contains(task.PublicError.UserMessage, "原有文件块边界") {
		t.Fatalf("accepted a file that requires allocating new blocks: %+v", task)
	}
	entries, err := os.ReadDir(filepath.Join(project.ProjectDir, "out"))
	if err != nil || len(entries) != 3 {
		t.Fatalf("failed source should leave three committed exports: %v, %v", entries, err)
	}
}

func makeExt4LayoutTestImage(t *testing.T, svc *Service, value string) string {
	t.Helper()
	root := t.TempDir()
	if err := os.Mkdir(filepath.Join(root, "seed"), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "seed", "build.prop"), []byte("ro.test="+value+"\n"), 0644); err != nil {
		t.Fatal(err)
	}
	tools, err := svc.tools.EnsureExt4Tools(svc.settingsMgr.Get().Paths.ToolsWorkDir)
	if err != nil {
		t.Fatal(err)
	}
	const imageName = "fixture.img"
	req := executil.Request{BinaryPath: tools.E2fsprogsExe, WorkDir: root, Env: toolset.DefaultEnv(), Timeout: time.Minute,
		Args: []string{"--unpin-program=mke2fs", "-F", "-q", "-t", "ext4", "-b", "4096", "-I", "256",
			"-O", "metadata_csum,^has_journal,^metadata_csum_seed,^orphan_file", "-d", "seed", imageName, "1024"}}
	if res, err := svc.runner.Run(context.Background(), req); err != nil {
		t.Fatalf("build ext4 fixture: %v %s", err, res.CombinedOutput())
	}
	return filepath.Join(root, imageName)
}

func TestExt4LayoutOpcustSample(t *testing.T) {
	source := os.Getenv("OMNIFORGE_TEST_OPCUST")
	if source == "" {
		t.Skip("set OMNIFORGE_TEST_OPCUST to the factory opcust.img")
	}
	root := t.TempDir()
	svc, err := NewService(filepath.Join(root, "程序 数据"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { svc.Shutdown(context.Background()) })
	projects := filepath.Join(root, "自选 工程")
	project := unpackLayoutTestImage(t, svc, source, projects)
	propPath := filepath.Join(project.WorkTreeDir, "etc", "carrier.prop")
	for _, tc := range []struct {
		version string
		length  int
		changed int64
	}{
		{version: "3.0.7", length: 201, changed: 3},
		{version: "3.33.374", length: 210, changed: 168},
	} {
		t.Run(tc.version, func(t *testing.T) {
			current := svc.ReadProp(project.WorkTreeDir, propPath)
			count := 0
			for _, row := range current.Data.Properties {
				if strings.Contains(row.Value, ".0.VRFTWXM") {
					prefix := ""
					if strings.HasPrefix(row.Value, "OS") {
						prefix = "OS"
					}
					current = svc.EditProp(project.WorkTreeDir, propPath, current.Data.SHA256,
						propedit.Edit{Line: row.Line, Key: row.Key, Value: prefix + tc.version + ".0.VRFTWXM"})
					if !current.OK {
						t.Fatal(current.Error)
					}
					count++
				}
			}
			if count != 3 {
				t.Fatalf("edited %d fields, want 3", count)
			}
			res := exportLayoutTestImage(t, svc, project, source, propPath, current.Data.SHA256)
			if res.ImageBytes != 400<<20 || res.FilesystemBytes != 2<<20 || res.OldFileBytes != 201 || res.NewFileBytes != tc.length ||
				res.ChangedBytes != tc.changed || res.FilesystemWarning == "" ||
				res.TrailingSHA256 != "1524c087609d7e54e7f3852176d356bda46301adbf70db3b3870ea5d1a437165" {
				t.Fatalf("unexpected factory image result: %+v", res)
			}
			ref := filepath.Join(filepath.Dir(source), "opcust_"+tc.version+".img")
			if f, err := os.Open(ref); err == nil {
				defer f.Close()
				h := sha256.New()
				if _, err := io.Copy(h, f); err != nil || res.SHA256 != fmt.Sprintf("%x", h.Sum(nil)) {
					t.Fatalf("export differs from independently generated reference %s: %v (sha256=%s)", ref, err, res.SHA256)
				}
			}
			t.Logf("%s: %d→%d bytes, %d changed bytes, SHA-256 %s", tc.version, res.OldFileBytes, res.NewFileBytes, res.ChangedBytes, res.SHA256)
		})
	}
}

func unpackLayoutTestImage(t *testing.T, svc *Service, file, projects string) imgengine.UnpackResult {
	t.Helper()
	task := waitImageTestTask(t, svc, svc.UnpackPartitionTo(file, projects))
	if task.Status != taskqueue.StatusSucceeded {
		t.Fatalf("unpack %s: %+v", file, task.PublicError)
	}
	return task.ResultData.(imgengine.UnpackResult)
}

func exportLayoutTestImage(t *testing.T, svc *Service, project imgengine.UnpackResult, source, prop, hash string) ext4LayoutExport {
	t.Helper()
	task := waitImageTestTask(t, svc, svc.ExportExt4Layout(project.WorkTreeDir, prop, hash, source))
	if task.Status != taskqueue.StatusSucceeded {
		t.Fatalf("export %s: %+v", prop, task.PublicError)
	}
	return task.ResultData.(ext4LayoutExport)
}

func waitImageTestTask(t *testing.T, svc *Service, queued Response[string]) taskqueue.TaskSnapshot {
	t.Helper()
	if !queued.OK {
		t.Fatalf("could not queue image test task: %+v", queued.Error)
	}
	var task taskqueue.TaskSnapshot
	deadline := time.Now().Add(2 * time.Minute)
	for time.Now().Before(deadline) {
		task, _ = svc.queue.Get(queued.Data)
		switch task.Status {
		case taskqueue.StatusSucceeded, taskqueue.StatusFailed, taskqueue.StatusCancelled:
			return task
		}
		time.Sleep(100 * time.Millisecond)
	}
	_ = svc.queue.Cancel(queued.Data)
	t.Fatalf("image test task timed out: %+v", task)
	return task
}
