package checkpoint

import (
	"crypto/sha256"
	"encoding/hex"
	"os"
	"path/filepath"
	"testing"
)

func TestCheckpointPersistenceOrphanRecoveryAndStepVerification(t *testing.T) {
	root := t.TempDir()
	storeDir := filepath.Join(root, "断点 数据 目录")
	outDir := filepath.Join(root, "输出 目录")
	_ = os.MkdirAll(outDir, 0o755)

	part1Path := filepath.Join(outDir, "boot.img")
	part1Data := []byte("INTACT_BOOT_PARTITION_BYTES")
	if err := os.WriteFile(part1Path, part1Data, 0o644); err != nil {
		t.Fatal(err)
	}
	part1Hash := sha256.Sum256(part1Data)

	st := NewStore(storeDir)
	cp := &TaskCheckpoint{
		SchemaVersion: SchemaVersion,
		ID:            "cp-test-1",
		Kind:          KindPayloadExtract,
		Title:         "Payload 断点测试",
		InputPath:     filepath.Join(root, "payload.bin"),
		OutputDir:     outDir,
		Status:        StatusInProgress,
		Steps: []StepRecord{
			{
				Key:          "boot",
				Label:        "boot.img",
				Status:       StepCompleted,
				OutputPath:   part1Path,
				SHA256:       hex.EncodeToString(part1Hash[:]),
				BytesWritten: int64(len(part1Data)),
			},
			{
				Key:    "vbmeta",
				Label:  "vbmeta.img",
				Status: StepPending,
			},
		},
	}
	if err := st.Save(cp); err != nil {
		t.Fatalf("Save failed: %v", err)
	}

	// Simulate app restart -> orphaned in_progress becomes interrupted
	st2 := NewStore(storeDir)
	recovered, err := st2.MarkOrphanedInProgressAsInterrupted()
	if err != nil || recovered != 1 {
		t.Fatalf("expected 1 orphaned checkpoint recovered, got %d err=%v", recovered, err)
	}
	loaded, err := st2.Get("cp-test-1")
	if err != nil || loaded.Status != StatusInterrupted || loaded.CompletedCnt != 1 || loaded.TotalCnt != 2 {
		t.Fatalf("unexpected loaded checkpoint: %+v err=%v", loaded, err)
	}

	// VerifyCompletedSteps skips intact boot.img and queues only vbmeta
	skip, rem := VerifyCompletedSteps(loaded, true)
	if len(skip) != 1 || len(rem) != 1 || rem[0] != "vbmeta" {
		t.Fatalf("unexpected VerifyCompletedSteps: skip=%+v rem=%+v", skip, rem)
	}

	// If user deletes boot.img externally, VerifyCompletedSteps demotes boot back to pending!
	_ = os.Remove(part1Path)
	skip2, rem2 := VerifyCompletedSteps(loaded, true)
	if len(skip2) != 0 || len(rem2) != 2 {
		t.Fatalf("expected deleted artifact demoted to pending: skip=%+v rem=%+v", skip2, rem2)
	}
}
