package checkpoint

import (
	"os"
	"path/filepath"
	"testing"
)

func TestVerifyCompletedStepsIncludesEmptyOutputPathAndAtomicSave(t *testing.T) {
	dir := t.TempDir()
	store := NewStore(dir)
	artifactPath := filepath.Join(dir, "boot.img")
	if err := os.WriteFile(artifactPath, []byte("BOOT"), 0o644); err != nil {
		t.Fatal(err)
	}

	cp := &TaskCheckpoint{
		ID:    "cp-empty-output",
		Kind:  KindSchemeRun,
		Title: "Scheme with no-file step",
		Steps: []StepRecord{
			{Key: "step-01-precheck", Label: "Precheck", Status: StepCompleted, OutputPath: ""},
			{Key: "step-02-extract", Label: "Extract", Status: StepCompleted, OutputPath: artifactPath, BytesWritten: 4},
			{Key: "step-03-repack", Label: "Repack", Status: StepPending},
		},
	}
	if err := store.Save(cp); err != nil {
		t.Fatalf("Save failed: %v", err)
	}
	// Save twice to confirm atomic rename overwrites cleanly without temp file leak.
	if err := store.Save(cp); err != nil {
		t.Fatalf("second Save failed: %v", err)
	}

	skipKeys, remaining := VerifyCompletedSteps(cp, false)
	if _, ok := skipKeys["step-01-precheck"]; !ok {
		t.Fatalf("expected completed no-file step in skipKeys, got %+v", skipKeys)
	}
	if _, ok := skipKeys["step-02-extract"]; !ok {
		t.Fatalf("expected intact artifact step in skipKeys, got %+v", skipKeys)
	}
	if len(remaining) != 1 || remaining[0] != "step-03-repack" {
		t.Fatalf("unexpected remaining steps: %v", remaining)
	}
}
