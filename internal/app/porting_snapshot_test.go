package app

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"testing"

	"omniforge/internal/core/porting"
)

func checkSnapshotCard(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func TestSnapshotRevertsEarlierWritesWhenLaterTargetIsLinked(t *testing.T) {
	for _, kind := range []porting.CardType{porting.CardInputExternal, porting.CardModifyFilePatch} {
		t.Run(string(kind), func(t *testing.T) {
			root := t.TempDir()
			project, other := filepath.Join(root, "project"), filepath.Join(root, "other")
			checkSnapshotCard(t, os.Mkdir(project, 0755))
			checkSnapshotCard(t, os.Mkdir(other, 0755))
			dst := filepath.Join(project, "first.txt")
			src := filepath.Join(root, "replacement.txt")
			keep := filepath.Join(other, "second.txt")
			checkSnapshotCard(t, os.WriteFile(dst, []byte("before"), 0600))
			checkSnapshotCard(t, os.WriteFile(src, []byte("changed"), 0600))
			checkSnapshotCard(t, os.WriteFile(keep, []byte("outside"), 0600))
			link := filepath.Join(project, "linked")
			if runtime.GOOS == "windows" {
				checkSnapshotCard(t, exec.Command("cmd.exe", "/d", "/c", "mklink", "/J", link, other).Run())
			} else {
				checkSnapshotCard(t, os.Symlink(other, link))
			}
			snapshots := filepath.Join(root, "history")
			st, err := porting.NewSnapshotStore(snapshots)
			checkSnapshotCard(t, err)
			svc := &Service{portingSnaps: st}
			c := porting.Card{ID: "one", Type: kind, Enabled: true, Config: map[string]any{
				"targetRoot": project,
				"files": []any{
					map[string]any{"path": src, "target": "first.txt"},
					map[string]any{"path": src, "target": "new.txt"},
					map[string]any{"path": src, "target": "linked/second.txt"},
				},
				"rules": []porting.FilePatchRule{
					{Op: "write_text", TargetRel: "first.txt", Content: "changed"},
					{Op: "write_text", TargetRel: "new.txt", Content: "new"},
					{Op: "write_text", TargetRel: "linked/second.txt", Content: "changed"},
				},
			}}
			b := porting.Board{ID: "board", Cards: []porting.Card{c}}
			_, id, err := svc.executeSinglePortingCard(context.Background(), &b, &b.Cards[0], nil, "", "", nil, nil)
			if err == nil {
				outside, readErr := os.ReadFile(keep)
				checkSnapshotCard(t, readErr)
				t.Fatalf("expected rejection; accepted second item, linked file now=%s", outside)
			}
			if _, e := os.Stat(filepath.Join(project, "new.txt")); !os.IsNotExist(e) {
				t.Fatal("new file left behind")
			}
			outside, err := os.ReadFile(keep)
			checkSnapshotCard(t, err)
			if string(outside) != "outside" {
				t.Fatal("linked file modified")
			}
			got, err := os.ReadFile(dst)
			checkSnapshotCard(t, err)
			list, err := st.List("board")
			checkSnapshotCard(t, err)
			copies, err := filepath.Glob(filepath.Join(snapshots, "board", "*", "files", "*"))
			checkSnapshotCard(t, err)
			if string(got) != "before" || len(list) != 0 || id != "" || len(copies) != 0 {
				t.Errorf("first=%s outside=%s snapshotID=%q visible snapshots=%d backup copies=%d", got, outside, id, len(list), len(copies))
			}
		})
	}
}

func TestSnapshotDataRootPreflightBeforeServiceWrites(t *testing.T) {
	root := t.TempDir()
	data := filepath.Join(root, "data")
	moved := filepath.Join(root, "physical")
	checkSnapshotCard(t, os.Mkdir(moved, 0755))
	if runtime.GOOS == "windows" {
		checkSnapshotCard(t, exec.Command("cmd.exe", "/d", "/c", "mklink", "/J", data, moved).Run())
	} else {
		checkSnapshotCard(t, os.Symlink(moved, data))
	}
	svc, err := NewService(data)
	if svc != nil {
		defer svc.Shutdown(nil)
	}
	entries, e := os.ReadDir(moved)
	checkSnapshotCard(t, e)
	if svc != nil || err == nil || len(entries) != 0 {
		t.Fatalf("service ready=%v, startup error=%v, created entries=%d", svc != nil, err, len(entries))
	}
}
