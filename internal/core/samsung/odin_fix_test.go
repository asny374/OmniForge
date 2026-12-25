package samsung

import (
	"archive/tar"
	"bytes"
	"context"
	"crypto/md5"
	"encoding/hex"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"omniforge/internal/core/apperr"
)

func TestOdinSanitizeTarNameRejectsTraversalAndReserved(t *testing.T) {
	badNames := []string{
		"../evil.tar",
		`..\evil.tar`,
		"sub/evil.tar",
		"C:evil.tar",
		"CON.tar",
		"NUL.tar.md5",
		"COM1",
		"LPT9.tar",
		"bad\x00name.tar",
		"bad\nname.tar",
		"..",
	}
	for _, name := range badNames {
		if _, err := sanitizeOdinTarName(name); err == nil {
			t.Errorf("expected sanitizeOdinTarName(%q) to fail, got nil", name)
		}
	}

	// Verify detectOdinMD5Trailer rejects traversal in trailer filename.
	tmp := filepath.Join(t.TempDir(), "bad_trailer.tar.md5")
	var tarBuf bytes.Buffer
	tw := tar.NewWriter(&tarBuf)
	_ = tw.WriteHeader(&tar.Header{Typeflag: tar.TypeReg, Name: "vbmeta.img", Size: 4, Mode: 0644, Format: tar.FormatGNU})
	_, _ = tw.Write([]byte("AVB0"))
	_ = tw.Close()
	sum := md5.Sum(tarBuf.Bytes())
	trailer := fmt.Sprintf("%s  ../../escape.tar\n", hex.EncodeToString(sum[:]))
	if err := os.WriteFile(tmp, append(tarBuf.Bytes(), []byte(trailer)...), 0644); err != nil {
		t.Fatal(err)
	}
	if _, err := InspectArchive(context.Background(), tmp); err == nil || apperr.AsError(err).Code != apperr.CodeInvalidPath {
		t.Fatalf("expected CodeInvalidPath on traversal MD5 trailer, got %v", err)
	}
}

func TestOdinRepackFailurePreservesExistingOutputAndUsesGNUFormat(t *testing.T) {
	root := t.TempDir()
	inDir := filepath.Join(root, "in")
	outDir := filepath.Join(root, "out")
	if err := os.MkdirAll(inDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(outDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(inDir, "vbmeta.img"), []byte("VBMETA_BODY"), 0o644); err != nil {
		t.Fatal(err)
	}

	// 1. Pre-existing output must survive a failed repack (e.g. cancelled context).
	existingOut := filepath.Join(outDir, "EXISTING.tar.md5")
	sentinel := []byte("ORIGINAL_EXISTING_ARCHIVE_CONTENT")
	if err := os.WriteFile(existingOut, sentinel, 0o644); err != nil {
		t.Fatal(err)
	}
	cancelCtx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := RepackFromUnpackedDir(cancelCtx, inDir, outDir, "EXISTING.tar", nil); err == nil {
		t.Fatalf("expected cancelled repack to fail")
	}
	got, err := os.ReadFile(existingOut)
	if err != nil || !bytes.Equal(got, sentinel) {
		t.Fatalf("existing output was deleted or modified on failed repack: err=%v got=%q", err, string(got))
	}
	// Ensure no leftover temp files.
	entries, _ := os.ReadDir(outDir)
	for _, de := range entries {
		if strings.HasPrefix(de.Name(), ".odin-repack-") {
			t.Fatalf("leaked temp file: %s", de.Name())
		}
	}

	// 2. Successful repack uses GNU tar format (supports >8 GiB members).
	res, err := RepackFromUnpackedDir(context.Background(), inDir, outDir, "VALID_GNU.tar", nil)
	if err != nil {
		t.Fatalf("RepackFromUnpackedDir failed: %v", err)
	}
	f, err := os.Open(res.OutputPath)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	tr := tar.NewReader(f)
	hdr, err := tr.Next()
	if err != nil {
		t.Fatal(err)
	}
	if hdr.Format != tar.FormatGNU {
		t.Fatalf("expected tar.FormatGNU, got %v", hdr.Format)
	}
}
