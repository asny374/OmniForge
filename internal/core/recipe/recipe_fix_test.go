package recipe

import (
	"os"
	"path/filepath"
	"testing"
)

func TestStoreListDeduplicatesYamlAndYmlAndRemovesStale(t *testing.T) {
	dir := t.TempDir()
	store, err := NewStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	sampleYAML, err := RenderYAML(Document{
		SchemaVersion: CurrentSchemaVersion,
		Meta:          Meta{Name: "Test Recipe"},
		TargetLayout:  TargetLayout{Partition: "system"},
		PropEdits: []PropEditRule{
			{File: "build.prop", Key: "ro.test", Value: "1"},
		},
	})
	if err != nil {
		t.Fatal(err)
	}

	// Write both .yaml and .yml with the same ID.
	if err := os.WriteFile(filepath.Join(dir, "dup.yaml"), sampleYAML, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "dup.yml"), sampleYAML, 0o644); err != nil {
		t.Fatal(err)
	}
	entries, err := store.List()
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 1 || entries[0].ID != "dup" {
		t.Fatalf("expected deduplicated single entry 'dup', got %+v", entries)
	}

	// nextUniqueID must consider .yml as occupied.
	if err := os.WriteFile(filepath.Join(dir, "onlyyml.yml"), sampleYAML, 0o644); err != nil {
		t.Fatal(err)
	}
	if next := store.nextUniqueID("onlyyml"); next == "onlyyml" {
		t.Fatalf("expected nextUniqueID to avoid colliding with onlyyml.yml, got %q", next)
	}

	// Saving "onlyyml" as .yaml must remove stale .yml.
	if _, err := store.SaveYAML("onlyyml", sampleYAML); err != nil {
		t.Fatalf("SaveYAML failed: %v", err)
	}
	if _, err := os.Lstat(filepath.Join(dir, "onlyyml.yml")); !os.IsNotExist(err) {
		t.Fatalf("expected stale onlyyml.yml to be removed after saving onlyyml.yaml, err=%v", err)
	}
}
