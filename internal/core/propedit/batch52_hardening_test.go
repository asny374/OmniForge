package propedit

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestBatch52SharedStateDirDifferentWorktreesDoNotCollide(t *testing.T) {
	root := filepath.Join(t.TempDir(), "共享 状态")
	stateDir := filepath.Join(root, "shared-state")
	ctxA := filepath.Join(root, "a.ctx")
	ctxB := filepath.Join(root, "b.ctx")
	workA := filepath.Join(root, "slot_a", "system")
	workB := filepath.Join(root, "slot_b", "system")
	propA := filepath.Join(workA, "build.prop")
	propB := filepath.Join(workB, "build.prop")

	for _, d := range []string{stateDir, ctxA, ctxB, workA, workB} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(ctxA, "context.yaml"), []byte("schema_version: 1\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(ctxB, "context.yaml"), []byte("schema_version: 1\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(propA, []byte("ro.slot=a\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(propB, []byte("ro.slot=b\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	fa, err := Open(workA, ctxA, stateDir, propA)
	if err != nil {
		t.Fatal(err)
	}
	defer fa.Close()
	snapA, err := fa.Snapshot()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := fa.Apply(snapA.SHA256, Edit{Line: 1, Key: "ro.slot", Value: "a2"}); err != nil {
		t.Fatal(err)
	}

	fb, err := Open(workB, ctxB, stateDir, propB)
	if err != nil {
		t.Fatal(err)
	}
	defer fb.Close()
	snapB, err := fb.Snapshot()
	if err != nil {
		t.Fatal(err)
	}
	if len(snapB.History) != 0 {
		t.Fatalf("worktree B collided with worktree A history: %+v", snapB.History)
	}
}

func TestBatch52EditReadOnlyPropFileWithoutTempLeak(t *testing.T) {
	state, work, path := fixture(t, "ro.readonly=1\n")
	if err := os.Chmod(path, 0o444); err != nil {
		t.Fatal(err)
	}
	file := openFixture(t, state, work, path)
	defer file.Close()
	snap, err := file.Snapshot()
	if err != nil {
		t.Fatal(err)
	}
	after, err := file.Apply(snap.SHA256, Edit{Line: 1, Key: "ro.readonly", Value: "2"})
	if err != nil {
		t.Fatalf("editing read-only prop file failed: %v", err)
	}
	if after.Properties[0].Value != "2" {
		t.Fatalf("unexpected edited value: %+v", after.Properties)
	}
	entries, err := os.ReadDir(filepath.Dir(path))
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		if strings.HasPrefix(e.Name(), ".prop-") {
			t.Fatalf("leaked temp file in worktree: %s", e.Name())
		}
	}
}
