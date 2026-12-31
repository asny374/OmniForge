package porting

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func requireSnapshotOK(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func TestSnapshotRefusesOwnInputAndReportsSkippedLinks(t *testing.T) {
	root := t.TempDir()
	st, err := NewSnapshotStore(filepath.Join(root, "history"))
	requireSnapshotOK(t, err)
	m := st.Begin("board", "card", "")
	requireSnapshotOK(t, st.Commit(m))
	dir := st.snapDir(m.BoardID, m.ID)
	for _, path := range []string{root, st.rootDir, dir, filepath.Join(dir, "snapshot.json"), filepath.Join(dir, "missing")} {
		if err := st.RecordBeforeWrite(m, path); err == nil || len(m.Entries) != 0 {
			t.Fatalf("accepted own input %s", path)
		}
	}
	makeSnapshotDirLink(t, dir, filepath.Join(st.rootDir, m.BoardID, "redirected"))
	list, err := st.List(m.BoardID)
	if err == nil || !strings.Contains(err.Error(), "跳过") || len(list) != 1 || list[0].ID != m.ID {
		t.Fatalf("expected one usable snapshot and a warning, got %v, %v", list, err)
	}
}

func TestSnapshotSingleFileAndFullRestoreAgree(t *testing.T) {
	project := t.TempDir()
	st, err := NewSnapshotStore(t.TempDir())
	requireSnapshotOK(t, err)
	m := st.Begin("board", "card", "")
	file := filepath.Join(project, "item")
	roots := []string{project}
	requireSnapshotOK(t, st.RecordBeforeWrite(m, file))
	requireSnapshotOK(t, st.Commit(m))
	requireSnapshotOK(t, os.WriteFile(file, []byte("created"), 0600))
	single := func() error { return st.RestoreSingleFile(m.BoardID, m.ID, file, roots) }
	full := func() error { _, e := st.Restore(m.BoardID, m.ID, roots); return e }
	for _, restore := range []func() error{single, single, full} {
		requireSnapshotOK(t, restore())
		if _, err := os.Stat(file); !os.IsNotExist(err) {
			t.Fatal("file was not removed")
		}
	}
	requireSnapshotOK(t, os.Mkdir(file, 0755))
	for _, restore := range []func() error{single, full} {
		if err := restore(); err == nil {
			t.Fatal("accepted a directory in place of a file")
		}
		if info, err := os.Stat(file); err != nil || !info.IsDir() {
			t.Fatal("lost directory")
		}
	}
}

func TestSnapshotCaseSensitivePaths(t *testing.T) {
	project := t.TempDir()
	st, err := NewSnapshotStore(t.TempDir())
	requireSnapshotOK(t, err)
	a, b := filepath.Join(project, "Foo"), filepath.Join(project, "FOO")
	write := func(path, body string) { requireSnapshotOK(t, os.WriteFile(path, []byte(body), 0600)) }
	want := func(path, body string) {
		data, e := os.ReadFile(path)
		if e != nil || string(data) != body {
			t.Fatalf("got %q for %s, want %q: %v", data, path, body, e)
		}
	}
	write(a, "one")
	m := st.Begin("board", "card", "")
	requireSnapshotOK(t, st.RecordBeforeWrite(m, a))
	if _, e := os.Stat(b); e == nil {
		// The default Windows filesystem treats both names as aliases.
		requireSnapshotOK(t, st.RecordBeforeWrite(m, b))
		if len(m.Entries) != 1 {
			t.Fatalf("duplicate aliases: %v", m.Entries)
		}
		return
	}
	write(b, "two")
	requireSnapshotOK(t, st.RecordBeforeWrite(m, project))
	if len(m.Entries) != 2 {
		t.Fatal("mixed directory and file capture lost a distinct path")
	}
	other := st.Begin("board", "card", "")
	for _, path := range []string{a, b, b} {
		requireSnapshotOK(t, st.RecordBeforeWrite(other, path))
	}
	if len(other.Entries) != 2 {
		t.Fatal("direct capture lost a distinct path or added a duplicate")
	}
	requireSnapshotOK(t, st.Commit(m))
	roots := []string{project}
	write(a, "A")
	write(b, "B")
	if err := st.RestoreSingleFile(m.BoardID, m.ID, filepath.Join(project, "foo"), roots); err == nil {
		t.Fatal("accepted unknown spelling")
	}
	requireSnapshotOK(t, st.RestoreSingleFile(m.BoardID, m.ID, b, roots))
	want(a, "A")
	want(b, "two")
	_, err = st.Restore(m.BoardID, m.ID, roots)
	requireSnapshotOK(t, err)
	want(a, "one")
	want(b, "two")
}
