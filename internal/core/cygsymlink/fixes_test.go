package cygsymlink

import (
	"os"
	"path/filepath"
	"testing"
)

func TestHealTreeForCygwinRejectsEscapingExpectedLinks(t *testing.T) {
	parent := t.TempDir()
	root := filepath.Join(parent, "worktree")
	if err := os.MkdirAll(filepath.Join(root, "a"), 0o755); err != nil {
		t.Fatal(err)
	}

	outsideLink := filepath.Join(parent, "outside_link")
	if err := Write(outsideLink, "/original/target"); err != nil {
		t.Fatal(err)
	}
	if err := clearSpecialAttributes(outsideLink); err != nil {
		t.Fatal(err)
	}
	if hasSystemAttribute(outsideLink) {
		t.Fatal("expected system attribute cleared on outsideLink")
	}

	expected := map[string]string{
		"a/../../outside_link": "/hijacked",
		"../outside_link":      "/hijacked",
		"/outside_link":        "/hijacked",
		outsideLink:            "/hijacked",
	}
	healed, err := HealTreeForCygwin(root, expected)
	if err != nil {
		t.Fatalf("HealTreeForCygwin returned unexpected error: %v", err)
	}
	if healed != 0 {
		t.Fatalf("expected healed=0 for escaping paths, got %d", healed)
	}
	if hasSystemAttribute(outsideLink) {
		t.Fatalf("outsideLink was modified despite being outside rootDir")
	}
	target, isLink, err := Read(outsideLink)
	if err != nil || !isLink || target != "/original/target" {
		t.Fatalf("outsideLink content was altered: target=%q isLink=%v err=%v", target, isLink, err)
	}
}
