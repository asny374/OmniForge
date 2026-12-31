package porting

import (
	"testing"
)

func TestBoardDeleteChecksVersionAndLifetime(t *testing.T) {
	dir := t.TempDir()
	first, err := NewStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	second, err := NewStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	original, err := first.CreateBlank("first", PortBlank)
	if err != nil {
		t.Fatal(err)
	}
	edit := original
	edit.Name = "changed"
	current, err := second.Save(edit)
	if err != nil {
		t.Fatal(err)
	}
	if err := first.Delete(original.ID, original.Revision, original.Generation); err == nil {
		t.Fatal("stale deletion succeeded")
	}
	if got, err := first.Get(current.ID); err != nil || got.Name != "changed" {
		t.Fatalf("edit was lost: %+v %v", got, err)
	}
	if err := second.Delete(current.ID, current.Revision, current.Generation); err != nil {
		t.Fatal(err)
	}
	replacement, err := second.Save(Board{ID: original.ID, Name: "new", Generation: original.Generation})
	if err != nil {
		t.Fatal(err)
	}
	if replacement.Generation == "" || replacement.Generation == original.Generation || replacement.Revision != original.Revision {
		t.Fatal("new board reused the previous lifetime")
	}
	if _, err := first.Save(original); err == nil {
		t.Fatal("old editor overwrote replacement")
	}
	if err := first.Delete(original.ID, original.Revision, original.Generation); err == nil {
		t.Fatal("old editor deleted replacement")
	}
	if got, err := first.Get(original.ID); err != nil || got.Name != "new" {
		t.Fatalf("replacement lost: %+v %v", got, err)
	}
}
