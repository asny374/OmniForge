package settings

import (
	"archive/zip"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
)

func TestBug006MigrationImportRejectsWindowsCaseConflict(t *testing.T) {
	dir := t.TempDir()
	zipPath := filepath.Join(dir, "conflict-migration.zip")

	f, err := os.Create(zipPath)
	if err != nil {
		t.Fatal(err)
	}
	zw := zip.NewWriter(f)

	manifestBytes, _ := json.Marshal(MigrationManifest{
		Format:        MigrationPackFormat,
		SchemaVersion: CurrentSchemaVersion,
	})
	add := func(name string, data []byte) {
		w, wErr := zw.Create(name)
		if wErr != nil {
			t.Fatal(wErr)
		}
		if _, wErr := w.Write(data); wErr != nil {
			t.Fatal(wErr)
		}
	}
	add("manifest.json", manifestBytes)
	add("schemes/user/Foo.yaml", []byte("schema_version: 1\n"))
	add("schemes/user/foo.yaml", []byte("schema_version: 1\n"))
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	_ = f.Close()

	dataRoot := filepath.Join(dir, "OmniForge_Data")
	_, err = ImportMigrationPack(
		zipPath,
		dataRoot,
		filepath.Join(dataRoot, "config", "settings.yaml"),
		filepath.Join(dataRoot, "schemes", "user"),
		filepath.Join(dataRoot, "recipes"),
		nil,
		nil,
	)
	if err == nil {
		t.Fatal("expected Windows case-collision scheme zip to be rejected")
	}
}

func TestBug025ReplaceFileAtomicPreservesExistingOnFailure(t *testing.T) {
	dir := t.TempDir()
	dst := filepath.Join(dir, "existing.zip")
	if err := os.WriteFile(dst, []byte("precious-old-pack"), 0o644); err != nil {
		t.Fatal(err)
	}
	// Passing a nonexistent tmpPath forces replaceFileAtomic to fail after moving dst -> backup,
	// verifying that dst is restored intact rather than deleted.
	if err := replaceFileAtomic(filepath.Join(dir, "missing.tmp"), dst); err == nil {
		t.Fatal("expected error when tmpPath does not exist")
	}
	got, err := os.ReadFile(dst)
	if err != nil {
		t.Fatalf("existing target file was lost after failed replaceFileAtomic: %v", err)
	}
	if string(got) != "precious-old-pack" {
		t.Fatalf("existing target content corrupted: got %q", string(got))
	}
}
