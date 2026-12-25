package propedit

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
)

func fixture(t *testing.T, text string) (state, work, path string) {
	t.Helper()
	state = filepath.Join(t.TempDir(), "程序 数据")
	work = filepath.Join(t.TempDir(), "测试 工程", "work", "分区内容")
	path = filepath.Join(work, "etc", "build.prop")
	contextDir := filepath.Join(state, "分区内容.ctx")
	for _, dir := range []string{filepath.Dir(path), contextDir} {
		if err := os.MkdirAll(dir, 0755); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(contextDir, "context.yaml"), []byte("schema_version: 1\n"), 0644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(text), 0644); err != nil {
		t.Fatal(err)
	}
	return
}

func openFixture(t *testing.T, state, work, path string) *File {
	t.Helper()
	file, err := Open(work, filepath.Join(state, "分区内容.ctx"), state, path)
	if err != nil {
		t.Fatal(err)
	}
	return file
}

func TestEditAndRestorePreservePropertyFileBytes(t *testing.T) {
	const original = "\ufeff# 中文 注释\r\nro.demo = old \t\r\nimport /vendor/default.prop\r\nro.demo=second#literal\r\nro.empty= \r\nignored text"
	state, work, path := fixture(t, original)
	file := openFixture(t, state, work, path)
	current, err := file.Snapshot()
	if err != nil {
		t.Fatal(err)
	}
	if len(current.Properties) != 3 || current.Properties[1].Value != "second#literal" || current.Properties[0].Line != 2 {
		t.Fatalf("unexpected property lines: %+v", current.Properties)
	}
	edited, err := file.Apply(current.SHA256, Edit{Line: 2, Key: "ro.demo", Value: "新值=2"})
	if err != nil {
		t.Fatal(err)
	}
	want := "\ufeff# 中文 注释\r\nro.demo = 新值=2 \t\r\nimport /vendor/default.prop\r\nro.demo=second#literal\r\nro.empty= \r\nignored text"
	if onDisk, err := os.ReadFile(path); err != nil || string(onDisk) != want {
		t.Fatalf("unrelated bytes changed: %q (%v)", onDisk, err)
	}
	if _, err := file.Apply(current.SHA256, Edit{Line: 2, Key: "ro.demo", Value: "stale"}); err == nil {
		t.Fatal("stale edit was accepted")
	}
	deleted, err := file.Apply(edited.SHA256, Edit{Line: 2, Key: "ro.demo", Delete: true})
	if err != nil {
		t.Fatal(err)
	}
	if len(deleted.Properties) != 2 || deleted.Properties[0].Value != "second#literal" ||
		len(deleted.History[1].Changes) != 1 || *deleted.History[1].Changes[0].Before != "新值=2" ||
		deleted.History[1].Changes[0].After != nil {
		t.Fatalf("wrong occurrence was removed: %+v", deleted)
	}
	file.Close()

	file = openFixture(t, state, work, path)
	defer file.Close()
	added, err := file.Apply(deleted.SHA256, Edit{Key: "ro.extra", Value: "enabled"})
	if err != nil || len(added.History) != 3 {
		t.Fatalf("add or reopen failed: %+v, %v", added, err)
	}
	first, err := file.Restore(added.SHA256, 1)
	if err != nil || first.SHA256 != edited.SHA256 || len(first.History) != 4 || first.History[3].RestoreID != 1 {
		t.Fatalf("revision restore failed: %+v, %v", first, err)
	}
	initial, err := file.Restore(first.SHA256, 0)
	if err != nil || len(initial.History) != 5 || initial.SHA256 != current.SHA256 {
		t.Fatalf("initial restore failed: %+v, %v", initial, err)
	}
	if onDisk, err := os.ReadFile(path); err != nil || string(onDisk) != original {
		t.Fatalf("initial bytes not restored: %q, %v", onDisk, err)
	}
}

func TestPendingRecordRecovery(t *testing.T) {
	const before = "ro.test=old\n"
	const after = "ro.test=new\n"
	for _, trial := range []struct {
		name, contents string
		committed      int
		reject         bool
	}{
		{"stopped before changing file", before, 0, false},
		{"stopped after changing file", after, 1, false},
		{"file edited externally after stop", "ro.test=other\n", 0, true},
	} {
		t.Run(trial.name, func(t *testing.T) {
			state, work, path := fixture(t, before)
			file := openFixture(t, state, work, path)
			pending := revisionFile{Revision: Revision{ID: 1, Action: "edit", BeforeSHA: digest(before), AfterSHA: digest(after)},
				BeforeText: before, AfterText: after}
			raw, err := json.Marshal(pending)
			if err != nil {
				t.Fatal(err)
			}
			if err := file.journal.WriteFile(pendingName, raw, 0600); err != nil {
				t.Fatal(err)
			}
			file.Close()
			if err := os.WriteFile(path, []byte(trial.contents), 0644); err != nil {
				t.Fatal(err)
			}
			file, err = Open(work, filepath.Join(state, "分区内容.ctx"), state, path)
			if trial.reject {
				if err == nil {
					file.Close()
					t.Fatal("uncertain pending edit should require inspection")
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			defer file.Close()
			data, err := file.Snapshot()
			if err != nil || len(data.History) != trial.committed || data.SHA256 != digest(trial.contents) {
				t.Fatalf("unexpected recovery: %+v, %v", data, err)
			}
		})
	}
}

func TestOutsideWorktreeIsRejected(t *testing.T) {
	state, work, _ := fixture(t, "ro.test=old\n")
	original := filepath.Join(filepath.Dir(filepath.Dir(work)), "original.prop")
	if err := os.WriteFile(original, []byte("ro.test=untouched"), 0644); err != nil {
		t.Fatal(err)
	}
	if file, err := Open(work, filepath.Join(state, "分区内容.ctx"), state, original); err == nil {
		file.Close()
		t.Fatal("outside file was opened for editing")
	}
}
