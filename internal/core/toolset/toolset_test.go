package toolset

import (
	"os"
	"path/filepath"
	"testing"
)

func TestEnsureErofsToolsSelfExtractAndTamperHealOnChineseSpacePath(t *testing.T) {
	workRoot := filepath.Join(t.TempDir(), "内嵌工具仓 运行目录", "Tools With Spaces")
	mgr := NewManager(nil)

	paths, err := mgr.EnsureErofsTools(workRoot)
	if err != nil {
		t.Fatalf("EnsureErofsTools failed: %v", err)
	}

	statuses := mgr.InspectStatus(workRoot)
	if len(statuses) != len(LockedErofsSpecs) {
		t.Fatalf("expected %d statuses, got %d", len(LockedErofsSpecs), len(statuses))
	}
	for _, st := range statuses {
		if !st.Extracted || !st.Verified {
			t.Fatalf("expected extracted & verified tool %s, got %+v", st.Name, st)
		}
	}

	// Simulate corruption/tampering of fsck.erofs.exe on disk and confirm EnsureErofsTools self-heals!
	if err := os.WriteFile(paths.FsckExe, []byte("corrupted"), 0o644); err != nil {
		t.Fatal(err)
	}
	brokenStatuses := mgr.InspectStatus(workRoot)
	var foundTampered bool
	for _, st := range brokenStatuses {
		if st.Name == "fsck.erofs.exe" && !st.Verified {
			foundTampered = true
		}
	}
	if !foundTampered {
		t.Fatal("expected InspectStatus to flag corrupted fsck.erofs.exe")
	}

	if _, err := mgr.EnsureErofsTools(workRoot); err != nil {
		t.Fatalf("EnsureErofsTools heal failed: %v", err)
	}
	for _, st := range mgr.InspectStatus(workRoot) {
		if !st.Verified {
			t.Fatalf("expected self-healed tool %s to verify cleanly", st.Name)
		}
	}
}
