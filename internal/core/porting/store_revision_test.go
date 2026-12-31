package porting

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
)

func TestBoardFormatAndRevisionGuards(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "board.json")
	store, err := NewStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	legacy := []byte("{\"id\":\"board\",\"name\":\"legacy\",\"version\":7}")
	if err := os.WriteFile(path, legacy, 0600); err != nil {
		t.Fatal(err)
	}
	b, err := store.Get("board")
	if err != nil || b.SchemaVersion != CurrentSchemaVersion {
		t.Fatalf("legacy: %+v %v", b, err)
	}
	if raw, err := os.ReadFile(path); err != nil || !bytes.Equal(raw, legacy) {
		t.Fatal("read migrated file in place")
	}
	if err := store.Delete(b.ID, b.Revision, b.Generation); err != nil {
		t.Fatal(err)
	}
	if _, err := store.Save(b); err == nil {
		t.Fatal("recreated a deleted legacy board")
	}
	if err := os.WriteFile(path, legacy, 0600); err != nil {
		t.Fatal(err)
	}
	saved, err := store.Save(b)
	if err != nil || saved.Revision != 2 || saved.Version != 7 {
		t.Fatalf("save: %+v %v", saved, err)
	}
	// Simulate another version writing the file after our last read.
	for _, raw := range [][]byte{[]byte("{\"id\":\"board\",\"schemaVersion\":999,\"unknown\":1}"), []byte("{invalid")} {
		if err := os.WriteFile(path, raw, 0600); err != nil {
			t.Fatal(err)
		}
		if _, err := store.Get("board"); err == nil {
			t.Fatal("opened unsupported or broken file")
		}
		if list, err := store.List(); err != nil || len(list) != 0 {
			t.Fatalf("listed invalid file: %v %v", list, err)
		}
		if _, err := store.Save(saved); err == nil {
			t.Fatal("overwrote invalid file")
		}
		got, err := os.ReadFile(path)
		if err != nil || !bytes.Equal(got, raw) {
			t.Fatal("invalid file changed")
		}
	}
	saved.SchemaVersion = CurrentSchemaVersion + 1
	saved.ID = "future"
	saved.Revision = 0
	if _, err := store.Save(saved); err == nil {
		t.Fatal("accepted future format")
	}
}

func TestIndependentBoardWritersAndFailedSave(t *testing.T) {
	dir := t.TempDir()
	first, err := NewStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	second, err := NewStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	b, err := first.CreateBlank("original", PortBlank)
	if err != nil {
		t.Fatal(err)
	}
	stale, err := second.Get(b.ID)
	if err != nil {
		t.Fatal(err)
	}
	b.Name = "new"
	saved, err := first.Save(b)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := second.Save(stale); err == nil {
		t.Fatal("stale writer succeeded")
	}
	path := filepath.Join(dir, b.ID+".json")
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var disk Board
	if err := json.Unmarshal(raw, &disk); err != nil || disk.Name != "new" || disk.SchemaVersion != CurrentSchemaVersion || disk.Revision != 2 {
		t.Fatal("bad revision on disk")
	}
	saved.Cards = []Card{{ID: "bad", Config: map[string]any{"bad": make(chan int)}}}
	if _, err := first.Save(saved); err == nil {
		t.Fatal("marshalled channel")
	}
	if after, err := os.ReadFile(path); err != nil || !bytes.Equal(after, raw) {
		t.Fatal("original lost")
	}
	if err := first.Delete(b.ID, saved.Revision, saved.Generation); err != nil {
		t.Fatal(err)
	}
	if _, err := second.Save(stale); err == nil {
		t.Fatal("resurrected deleted board")
	}
}
