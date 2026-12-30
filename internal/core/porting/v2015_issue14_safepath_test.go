package porting

import (
	"os"
	"path/filepath"
	"testing"

	"omniforge/internal/core/apperr"
)

func TestV2015_14_7_ApplyFilePatchesRejectsHardlinkAndDriveTraversal(t *testing.T) {
	tmp := t.TempDir()
	outside := filepath.Join(tmp, "outside.txt")
	if err := os.WriteFile(outside, []byte("OUTSIDE_KEEP"), 0o644); err != nil {
		t.Fatal(err)
	}
	targetRoot := filepath.Join(tmp, "target")
	if err := os.MkdirAll(targetRoot, 0o755); err != nil {
		t.Fatal(err)
	}
	// Pre-plant a hardlink inside targetRoot pointing to outside.txt.
	planted := filepath.Join(targetRoot, "build.prop")
	if err := os.Link(outside, planted); err != nil {
		t.Fatal(err)
	}

	_, err := ApplyFilePatches("", targetRoot, []FilePatchRule{
		{Op: "write_text", TargetRel: "build.prop", Content: "PWNED"},
	}, nil, nil)
	if err == nil {
		t.Fatalf("expected ApplyFilePatches to reject writing through pre-planted hardlink")
	}
	got, _ := os.ReadFile(outside)
	if string(got) != "OUTSIDE_KEEP" {
		t.Fatalf("outside file was modified via hardlink! got=%q", string(got))
	}

	// Drive-letter / ADS colon injection must be rejected.
	_, err = ApplyFilePatches("", targetRoot, []FilePatchRule{
		{Op: "write_text", TargetRel: "C:evil.txt", Content: "PWNED"},
	}, nil, nil)
	if err == nil || apperr.ToPublic(err).Code != apperr.CodeInvalidPath {
		t.Fatalf("expected CodeInvalidPath on colon path, got %v", err)
	}
}
