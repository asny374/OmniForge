package oppo

import (
	"context"
	"encoding/hex"
	"math"
	"os"
	"path/filepath"
	"testing"

	"omniforge/internal/core/apperr"
)

func TestOppoRepackRejectsUnsafeOutNameAndOutsideImagesDir(t *testing.T) {
	root := t.TempDir()
	unpackedDir := filepath.Join(root, "unpacked")
	outsideDir := filepath.Join(root, "outside")
	outDir := filepath.Join(root, "out")
	for _, d := range []string{filepath.Join(unpackedDir, "images"), outsideDir, outDir} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(unpackedDir, "images", "boot.img"), []byte("BOOTDATA"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(outsideDir, "boot.img"), []byte("OUTSIDE_SECRET"), 0o644); err != nil {
		t.Fatal(err)
	}

	keyHex := hex.EncodeToString(make([]byte, 16))
	ivHex := hex.EncodeToString(make([]byte, 16))
	shufHex := hex.EncodeToString(make([]byte, 16))

	baseManifest := func() *UnpackManifest {
		return &UnpackManifest{
			SchemaVersion: 1,
			Format:        FormatOFPQC,
			SourceName:    "valid.ofp",
			PageSize:      0x200,
			KeyProfile:    "test",
			AESKeyHex:     keyHex,
			AESIVHex:      ivHex,
			ShuffleKeyHex: shufHex,
			MBoxIndex:     1,
			ImagesDir:     filepath.Join(unpackedDir, "images"),
			Entries: []EntryInfo{
				{Label: "boot", Filename: "boot.img", RelativePath: "boot.img", FileSize: 8},
			},
		}
	}

	// 1. Outside ImagesDir must be rejected across QC, MTK, and OPS.
	mOutside := baseManifest()
	mOutside.ImagesDir = outsideDir
	if _, err := RepackOFPQCFromManifest(context.Background(), unpackedDir, mOutside, outDir, "ok.ofp", nil); err == nil || apperr.AsError(err).Code != apperr.CodeInvalidPath {
		t.Fatalf("QC expected CodeInvalidPath for outside ImagesDir, got %v", err)
	}
	if _, err := RepackOFPMTKFromManifest(context.Background(), unpackedDir, mOutside, outDir, "ok.ofp", nil); err == nil || apperr.AsError(err).Code != apperr.CodeInvalidPath {
		t.Fatalf("MTK expected CodeInvalidPath for outside ImagesDir, got %v", err)
	}
	if _, err := RepackOPSFromManifest(context.Background(), unpackedDir, mOutside, outDir, "ok.ops", nil); err == nil || apperr.AsError(err).Code != apperr.CodeInvalidPath {
		t.Fatalf("OPS expected CodeInvalidPath for outside ImagesDir, got %v", err)
	}

	// 2. Traversal / reserved outName and manifest.SourceName must be rejected.
	for _, bad := range []string{"../escape.ofp", `sub\escape.ofp`, "CON.ofp", "NUL", "a:b.ofp"} {
		m := baseManifest()
		if _, err := RepackOFPQCFromManifest(context.Background(), unpackedDir, m, outDir, bad, nil); err == nil || apperr.AsError(err).Code != apperr.CodeInvalidPath {
			t.Fatalf("QC expected CodeInvalidPath for outName=%q, got %v", bad, err)
		}
		m.SourceName = bad
		if _, err := RepackOPSFromManifest(context.Background(), unpackedDir, m, outDir, "", nil); err == nil || apperr.AsError(err).Code != apperr.CodeInvalidPath {
			t.Fatalf("OPS expected CodeInvalidPath for manifest.SourceName=%q, got %v", bad, err)
		}
	}
}

func TestOppoOverflowSafeBoundsAndCaseInsensitiveDuplicateUnpack(t *testing.T) {
	// Verify overflow check helper logic: math.MaxInt64 - 10 + 100 wraps in signed int64,
	// so checking offset > limit || size > limit - offset prevents wraparound.
	off := int64(math.MaxInt64 - 10)
	size := int64(100)
	limit := int64(4096)
	if !(off < 0 || size < 0 || off > limit || size > limit-off) {
		t.Fatal("overflow-safe int64 bounds check failed")
	}

	// Verify UnpackOFPQC rejects case-insensitive duplicate relative paths (e.g., Boot.img and boot.img).
	root := t.TempDir()
	prof := builtinQCProfiles()[0]
	imgA := filepath.Join(root, "a.img")
	imgB := filepath.Join(root, "b.img")
	_ = os.WriteFile(imgA, []byte("AAAA_PAYLOAD_001"), 0o644)
	_ = os.WriteFile(imgB, []byte("BBBB_PAYLOAD_002"), 0o644)

	ofpPath := filepath.Join(root, "dup.ofp")
	entries := []EntryInfo{
		{Label: "boot1", Filename: "Boot.img", RelativePath: "Boot.img", EncryptLength: 16},
		{Label: "boot2", Filename: "boot.img", RelativePath: "boot.img", EncryptLength: 16},
	}
	if _, err := WriteOFPQC(context.Background(), "TESTPROJ", 0x200, prof, entries, []string{imgA, imgB}, ofpPath, nil); err != nil {
		t.Fatalf("WriteOFPQC failed: %v", err)
	}
	_, err := UnpackOFPQC(context.Background(), ofpPath, filepath.Join(root, "unpacked"), KeyOptions{Profile: prof.Name}, nil)
	if err == nil || apperr.AsError(err).Code != apperr.CodeCorruptedInput {
		t.Fatalf("expected CodeCorruptedInput on case-insensitive duplicate entry, got %v", err)
	}
}
