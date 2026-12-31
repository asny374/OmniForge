package porting

import (
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"testing"
)

func makeSnapshotDirLink(t *testing.T, target, link string) {
	t.Helper()
	if runtime.GOOS == "windows" {
		if out, err := exec.Command("cmd.exe", "/d", "/c", "mklink", "/J", link, target).CombinedOutput(); err != nil {
			t.Fatalf("junction: %v %s", err, out)
		}
	} else if err := os.Symlink(target, link); err != nil {
		t.Fatal(err)
	}
}

func TestSnapshotRejectsLinksWithoutFollowingOrPartialManifest(t *testing.T) {
	tmp := t.TempDir()
	store, err := NewSnapshotStore(filepath.Join(tmp, "snaps"))
	if err != nil {
		t.Fatal(err)
	}
	work := filepath.Join(tmp, "work")
	outside := filepath.Join(tmp, "outside")
	for _, dir := range []string{work, outside} {
		if err := os.Mkdir(dir, 0755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, "a.txt"), []byte("keep"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	link := filepath.Join(work, "linked")
	makeSnapshotDirLink(t, outside, link)
	makeSnapshotDirLink(t, work, filepath.Join(work, "cycle"))
	for _, p := range []string{work, link, filepath.Join(link, "a.txt"), filepath.Join(link, "new.txt"), tmp} {
		m := store.Begin("board", "card", "")
		if err := store.RecordBeforeWrite(m, filepath.Join(outside, "a.txt")); err != nil {
			t.Fatal(err)
		}
		if err := store.RecordBeforeWrite(m, p); err == nil || len(m.Entries) != 1 {
			t.Fatalf("unexpected snapshot for %s: %v, %v", p, m.Entries, err)
		}
		files, err := os.ReadDir(filepath.Join(store.snapDir(m.BoardID, m.ID), "files"))
		if err != nil || len(files) != 1 || files[0].Name() != filepath.Base(m.Entries[0].BackupRelPath) {
			t.Fatalf("failed walk leaked a copy or removed earlier data: %v %v", files, err)
		}
	}
	if err := os.RemoveAll(work); err != nil {
		t.Fatal(err)
	}
	if got, err := os.ReadFile(filepath.Join(outside, "a.txt")); err != nil || string(got) != "keep" {
		t.Fatalf("linked data changed: %v", err)
	}
}

func TestSnapshotRejectsRedirectedRollback(t *testing.T) {
	tmp := t.TempDir()
	s, err := NewSnapshotStore(filepath.Join(tmp, "snaps"))
	if err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(tmp, "work", "folder")
	if err := os.MkdirAll(dir, 0755); err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(dir, "file")
	if err := os.WriteFile(file, []byte("before"), 0600); err != nil {
		t.Fatal(err)
	}
	m := s.Begin("board", "card", "")
	if err := s.RecordBeforeWrite(m, file); err != nil {
		t.Fatal(err)
	}
	if err := s.Commit(m); err != nil {
		t.Fatal(err)
	}
	moved := filepath.Join(tmp, "work", "elsewhere")
	if err := os.Rename(dir, moved); err != nil {
		t.Fatal(err)
	}
	makeSnapshotDirLink(t, moved, dir)
	real := filepath.Join(moved, "file")
	if err := os.WriteFile(real, []byte("after"), 0600); err != nil {
		t.Fatal(err)
	}
	roots := []string{filepath.Dir(dir)}
	if _, err := s.Restore(m.BoardID, m.ID, roots); err == nil {
		t.Fatal("accepted redirected restore")
	}
	if err := s.RestoreSingleFile(m.BoardID, m.ID, file, roots); err == nil {
		t.Fatal("accepted redirected file")
	}
	if got, err := os.ReadFile(real); err != nil || string(got) != "after" {
		t.Fatalf("rollback crossed link: %v", err)
	}
}
