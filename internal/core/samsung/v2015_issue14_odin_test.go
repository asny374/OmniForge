package samsung

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"omniforge/internal/core/apperr"
)

func TestV2015_14_2_OdinRepackRejectsExternalExtractedPathAndTraversalName(t *testing.T) {
	tmp := t.TempDir()
	secretPath := filepath.Join(tmp, "secret.txt")
	if err := os.WriteFile(secretPath, []byte("TOP_SECRET"), 0o644); err != nil {
		t.Fatal(err)
	}

	unpackedDir := filepath.Join(tmp, "unpacked")
	if err := os.MkdirAll(filepath.Join(unpackedDir, "images"), 0o755); err != nil {
		t.Fatal(err)
	}
	outDir := filepath.Join(tmp, "out")

	// Case 1: Crafted odin-manifest.json points ExtractedPath outside unpackedDir.
	manifest := OdinUnpackResult{
		Members: []OdinMemberInfo{
			{Name: "boot.img", ExtractedPath: secretPath},
		},
	}
	raw, _ := json.Marshal(manifest)
	if err := os.WriteFile(filepath.Join(unpackedDir, odinManifestFileName), raw, 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := RepackFromUnpackedDir(context.Background(), unpackedDir, outDir, "AP_test.tar", nil); err == nil {
		t.Fatalf("expected RepackFromUnpackedDir to reject ExtractedPath outside unpackedDir")
	} else if apperr.ToPublic(err).Code != apperr.CodeInvalidPath {
		t.Fatalf("expected CodeInvalidPath, got %v", err)
	}

	// Case 2: Crafted odin-manifest.json uses traversal Name with in-tree ExtractedPath.
	inTree := filepath.Join(unpackedDir, "images", "boot.img")
	if err := os.WriteFile(inTree, []byte("IMG"), 0o644); err != nil {
		t.Fatal(err)
	}
	manifest.Members[0] = OdinMemberInfo{Name: "../../evil.img", ExtractedPath: inTree}
	raw, _ = json.Marshal(manifest)
	if err := os.WriteFile(filepath.Join(unpackedDir, odinManifestFileName), raw, 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := RepackFromUnpackedDir(context.Background(), unpackedDir, outDir, "AP_test.tar", nil); err == nil {
		t.Fatalf("expected RepackFromUnpackedDir to reject traversal tar member name")
	}

	// Case 3: sanitizeTarMemberName rejects trailing dot/space and Windows reserved names.
	for _, bad := range []string{"boot.img.", "boot.img ", "CON.img", "AUX", "sub/NUL.bin"} {
		if _, err := sanitizeTarMemberName(bad); err == nil {
			t.Fatalf("sanitizeTarMemberName(%q) must be rejected", bad)
		}
	}
}
