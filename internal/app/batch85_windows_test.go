package app

import (
	"context"
	"encoding/json"
	"fmt"
	"omniforge/internal/core/recipe"
	"omniforge/internal/core/taskqueue"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestBatch85QuickPropPathsAndLargeTree(t *testing.T) {
	root := t.TempDir()
	s, err := NewService(filepath.Join(root, "数据"))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Shutdown(context.Background())
	p := createManagedPartitionProject(t, s, filepath.Join(root, "工程 目录"), "system", "ext4", "ro.test=1\n", false)
	dir := filepath.Join(p.WorkTree, "aaa")
	if err = os.Mkdir(dir, 0755); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 205; i++ {
		if err = os.WriteFile(filepath.Join(dir, fmt.Sprintf("%d.prop", i)), []byte("ro.test=2\n"), 0644); err != nil {
			t.Fatal(err)
		}
	}
	nested := filepath.Join(p.WorkTree, "中文 空格", "prop.default")
	if err = os.Mkdir(filepath.Dir(nested), 0755); err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(nested, []byte("ro.test=3\n"), 0644); err != nil {
		t.Fatal(err)
	}
	rows := s.ListPropFiles(p.WorkTree)
	if !rows.OK || len(rows.Data) != 207 || rows.Data[0] != "build.prop" {
		t.Fatal(len(rows.Data), rows.Error)
	}
	for _, path := range []string{rows.Data[0], "中文 空格/prop.default", nested} {
		got := s.ReadProp(p.WorkTree, path)
		if !got.OK || len(got.Data.Properties) != 1 {
			t.Fatal(path, got.Error)
		}
	}
	if s.ReadProp(p.WorkTree, "../outside.prop").OK {
		t.Fatal("outside accepted")
	}
}

func TestBatch85CancelWithReport(t *testing.T) {
	root := t.TempDir()
	s, err := NewService(filepath.Join(root, "数据"))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Shutdown(context.Background())
	var trees []string
	for i := 0; i < 3; i++ {
		p := createManagedPartitionProject(t, s, filepath.Join(root, "工程 目录"), "product", "erofs", "ro.test=1\n", false)
		trees = append(trees, p.WorkTree)
	}
	r := s.CaptureProjectRecipe(RecipeCaptureRequest{WorkTree: trees[0], Name: "中途取消", PropEdits: []recipe.PropEditRule{{File: "build.prop", Key: "ro.test", Value: "2"}}})
	if !r.OK {
		t.Fatal(r.Error)
	}
	s.queue.SetEventSink(func(snap taskqueue.TaskSnapshot) {
		if snap.Kind == "recipe_batch_replay" && snap.Status == taskqueue.StatusRunning && strings.Contains(snap.StageText, "第 2/3") {
			s.queue.Cancel(snap.ID)
		}
	})
	task := waitImageTestTask(t, s, s.ReplayRecipeBatch(r.Data.ID, trees, root, false))
	result, ok := task.ResultData.(BatchReplayExport)
	if task.Status != taskqueue.StatusCancelled || !ok || !result.Cancelled || result.SucceededCount != 1 || result.SkippedCount != 2 {
		t.Fatalf("%+v", task)
	}
	data, err := os.ReadFile(result.ReportPath)
	var got BatchReplayExport
	if err != nil || json.Unmarshal(data, &got) != nil || len(got.Items) != 3 || got.Items[1].Status != "skipped" || got.Items[2].Status != "skipped" {
		t.Fatal(err, got)
	}
	md, err := os.ReadFile(result.MarkdownPath)
	if err != nil || !strings.Contains(string(md), "未执行 2") {
		t.Fatal(err, string(md))
	}
	for i, tree := range trees {
		b, err := os.ReadFile(filepath.Join(tree, "build.prop"))
		if err != nil || strings.Contains(string(b), "ro.test=2") != (i == 0) {
			t.Fatal(i, err, string(b))
		}
	}
}
