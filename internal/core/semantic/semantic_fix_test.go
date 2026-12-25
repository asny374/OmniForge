package semantic

import (
	"archive/zip"
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"omniforge/internal/core/apperr"
)

func TestZipContainsClassesDexRootOnly(t *testing.T) {
	dir := t.TempDir()

	// APK with classes.dex only inside assets/ must return false!
	nestedAPK := filepath.Join(dir, "nested.apk")
	func() {
		f, err := os.Create(nestedAPK)
		if err != nil {
			t.Fatal(err)
		}
		defer f.Close()
		zw := zip.NewWriter(f)
		w, _ := zw.Create("assets/classes.dex")
		_, _ = w.Write([]byte("NOT_ROOT_DEX"))
		_ = zw.Close()
	}()
	if zipContainsClassesDex(nestedAPK) {
		t.Fatal("expected assets/classes.dex NOT to count as root classes.dex")
	}

	// APK with root classes.dex must return true.
	rootAPK := filepath.Join(dir, "root.apk")
	func() {
		f, err := os.Create(rootAPK)
		if err != nil {
			t.Fatal(err)
		}
		defer f.Close()
		zw := zip.NewWriter(f)
		w, _ := zw.Create("classes.dex")
		_, _ = w.Write([]byte("dex\n035\x00"))
		_ = zw.Close()
	}()
	if !zipContainsClassesDex(rootAPK) {
		t.Fatal("expected root classes.dex to return true")
	}
}

func TestCopyBoundedReaderInRootHashedAtomicAndCap(t *testing.T) {
	tree := t.TempDir()
	target := filepath.Join(tree, "etc", "config.bin")
	if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
		t.Fatal(err)
	}
	orig := []byte("ORIGINAL_SAFE_CONTENT")
	if err := os.WriteFile(target, orig, 0o644); err != nil {
		t.Fatal(err)
	}

	root, err := os.OpenRoot(tree)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()

	// Exceeding maxBytes must fail without corrupting original target and without leaking temp files.
	oversize := bytes.Repeat([]byte("A"), 2048)
	buf := make([]byte, 512)
	_, _, err = copyBoundedReaderInRootHashed(root, "etc/config.bin", bytes.NewReader(oversize), buf, 1024)
	if err == nil || apperr.AsError(err).Code != apperr.CodeCorruptedInput {
		t.Fatalf("expected CodeCorruptedInput when exceeding cap, got %v", err)
	}
	got, _ := os.ReadFile(target)
	if !bytes.Equal(got, orig) {
		t.Fatalf("original file was corrupted on failed atomic write: got %q", string(got))
	}
	entries, _ := os.ReadDir(filepath.Dir(target))
	for _, de := range entries {
		if strings.HasPrefix(de.Name(), ".omniforge-") {
			t.Fatalf("leaked temp file in root: %s", de.Name())
		}
	}
}

func TestApplyGAppsModuleCancelCleansUpTemp(t *testing.T) {
	dir := t.TempDir()
	gappsZip := filepath.Join(dir, "gapps.zip")
	func() {
		f, _ := os.Create(gappsZip)
		defer f.Close()
		zw := zip.NewWriter(f)
		w, _ := zw.Create("system/priv-app/GmsCore/GmsCore.apk")
		_, _ = w.Write([]byte("APK"))
		_ = zw.Close()
	}()
	outDir := filepath.Join(dir, "out")
	cancelCtx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := ApplyGApps(cancelCtx, "", gappsZip, "module", outDir); err == nil {
		t.Fatal("expected cancelled ApplyGApps module mode to fail")
	}
	entries, _ := os.ReadDir(outDir)
	if len(entries) != 0 {
		t.Fatalf("expected no leftover module or temp zip after cancel, got %v", entries)
	}
}
