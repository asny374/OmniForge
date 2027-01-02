//go:build windows

package app

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"os"
	"path/filepath"
	"testing"
	"time"

	"omniforge/internal/core/checkpoint"
	"omniforge/internal/core/payload"
	"omniforge/internal/core/taskqueue"
)

func TestBatch75CrashRestartCheckpointResumeAndProjectAuditViewer(t *testing.T) {
	root := t.TempDir()
	dataRoot := filepath.Join(root, "程序 数据")
	outRoot := filepath.Join(root, "断点 输出 目录")
	srcDir := filepath.Join(root, "原始 分区")
	_ = os.MkdirAll(srcDir, 0o755)

	// 1. Build a 2-partition structural payload.bin (boot + vbmeta)
	bootData := bytes.Repeat([]byte("RESUME_BOOT_DATA"), 2048)
	vbData := bytes.Repeat([]byte("RESUME_VBMETA_DT"), 1024)
	bootSrc := filepath.Join(srcDir, "boot.img")
	vbSrc := filepath.Join(srcDir, "vbmeta.img")
	_ = os.WriteFile(bootSrc, bootData, 0o644)
	_ = os.WriteFile(vbSrc, vbData, 0o644)

	built, err := payload.BuildStructuralPayload(context.Background(), []string{bootSrc, vbSrc}, filepath.Join(root, "payload源"), 4096, nil)
	if err != nil {
		t.Fatalf("BuildStructuralPayload failed: %v", err)
	}

	// 2. Simulate an interrupted extraction where boot.img is already extracted & verified on disk,
	//    vbmeta.img is still pending, and checkpoint was left in StatusInProgress before crash/restart!
	resumeOutDir := filepath.Join(outRoot, "Payload提取-999001")
	imagesDir := filepath.Join(resumeOutDir, "images")
	if err := os.MkdirAll(imagesDir, 0o755); err != nil {
		t.Fatal(err)
	}
	existingBoot := filepath.Join(imagesDir, "boot.img")
	if err := os.WriteFile(existingBoot, bootData, 0o644); err != nil {
		t.Fatal(err)
	}
	oldModTime := time.Now().Add(-5 * time.Minute).Truncate(time.Second)
	_ = os.Chtimes(existingBoot, oldModTime, oldModTime)

	bootHash := sha256.Sum256(bootData)
	cpStore := checkpoint.NewStore(filepath.Join(dataRoot, checkpointsDir))
	cpID := "cp-crash-sim-1"
	if err := cpStore.Save(&checkpoint.TaskCheckpoint{
		SchemaVersion: checkpoint.SchemaVersion,
		ID:            cpID,
		Kind:          checkpoint.KindPayloadExtract,
		Title:         "崩溃恢复测试 payload.bin",
		InputPath:     built.OutputPath,
		OutputDir:     resumeOutDir,
		Status:        checkpoint.StatusInProgress,
		Steps: []checkpoint.StepRecord{
			{
				Key:          "boot",
				Label:        "boot.img",
				Status:       checkpoint.StepCompleted,
				OutputPath:   existingBoot,
				SHA256:       hex.EncodeToString(bootHash[:]),
				BytesWritten: int64(len(bootData)),
			},
			{
				Key:    "vbmeta",
				Label:  "vbmeta.img",
				Status: checkpoint.StepPending,
			},
		},
	}); err != nil {
		t.Fatal(err)
	}

	// 3. Boot a fresh Service -> orphaned in_progress checkpoint must automatically become interrupted!
	svc, err := NewService(dataRoot)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { svc.Shutdown(context.Background()) })

	listed := svc.ListTaskCheckpoints()
	if !listed.OK || len(listed.Data) != 1 || listed.Data[0].Status != checkpoint.StatusInterrupted {
		t.Fatalf("expected 1 interrupted checkpoint after restart, got %+v", listed)
	}

	// 4. ResumeTaskCheckpoint: boot.img must be SKIPPED (modtime preserved) while vbmeta.img is newly extracted!
	resTask := waitImageTestTask(t, svc, svc.ResumeTaskCheckpoint(cpID))
	if resTask.Status != taskqueue.StatusSucceeded {
		t.Fatalf("ResumeTaskCheckpoint failed: %+v", resTask.PublicError)
	}
	resExp := resTask.ResultData.(PayloadExtractExport)
	if len(resExp.Report.Partitions) != 2 {
		t.Fatalf("expected 2 partitions in resumed report, got %+v", resExp.Report.Partitions)
	}
	fiAfter, err := os.Stat(existingBoot)
	if err != nil || !fiAfter.ModTime().Equal(oldModTime) {
		t.Fatalf("expected already-completed boot.img NOT to be overwritten on resume: before=%v after=%v", oldModTime, fiAfter.ModTime())
	}
	gotVB, err := os.ReadFile(filepath.Join(imagesDir, "vbmeta.img"))
	if err != nil || !bytes.Equal(gotVB, vbData) {
		t.Fatalf("resumed vbmeta.img mismatch: err=%v", err)
	}

	// 5. Checkpoint is now completed with ResumedTimes == 1
	afterList := svc.ListTaskCheckpoints()
	if !afterList.OK || afterList.Data[0].Status != checkpoint.StatusCompleted || afterList.Data[0].ResumedTimes != 1 {
		t.Fatalf("expected completed resumed checkpoint, got %+v", afterList)
	}

	// 6. GetProjectAuditEntries returns unified Source=="audit" entries for shared ReusableLogViewer
	auditRes := svc.GetProjectAuditEntries()
	if !auditRes.OK || len(auditRes.Data) < 2 {
		t.Fatalf("expected audit entries for checkpoint + payload report, got %+v", auditRes)
	}
	if auditRes.Data[0].Source != "audit" {
		t.Fatalf("expected audit Source=='audit', got %+v", auditRes.Data[0])
	}

	// 7. FactoryReset cleans checkpoints/ and resumed outputs cleanly
	reset := svc.FactoryReset(factoryResetConfirmation)
	if !reset.OK {
		t.Fatalf("FactoryReset failed: %+v", reset.Error)
	}
	if _, err := os.Stat(filepath.Join(dataRoot, checkpointsDir)); !os.IsNotExist(err) {
		t.Fatalf("expected checkpoints/ removed by FactoryReset")
	}
}

func TestBatch77SchemePipelineCheckpointPersistAndResume(t *testing.T) {
	root := t.TempDir()
	dataRoot := filepath.Join(root, "方案断点 数据")
	svc, err := NewService(dataRoot)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { svc.Shutdown(context.Background()) })

	outRoot := filepath.Join(root, "方案输出")
	goodYAML := `schema_version: 1
meta:
  name: "断点测试方案"
  author: "test"
  description: "verify scheme checkpoint persistence"
pipeline:
  - step: run_command
    params:
      cmd: "cmd.exe"
      args: ["/c", "echo", "omniforge-ok"]
`
	resTask := waitImageTestTask(t, svc, svc.RunSchemePipeline(SchemeRunRequest{
		RawYAML:               goodYAML,
		OutputRoot:            outRoot,
		ConfirmRunCommand:     true,
		ApprovedCommandHashes: inspectApprovedCmdHashes(t, svc, "", goodYAML),
	}))
	if resTask.Status != taskqueue.StatusSucceeded {
		t.Fatalf("scheme pipeline failed: %+v", resTask.PublicError)
	}
	listed := svc.ListTaskCheckpoints()
	if !listed.OK || len(listed.Data) != 1 {
		t.Fatalf("expected 1 persisted scheme checkpoint, got %+v", listed)
	}
	if listed.Data[0].Kind != checkpoint.KindSchemeRun || listed.Data[0].Status != checkpoint.StatusCompleted || listed.Data[0].CompletedCnt != 1 {
		t.Fatalf("unexpected scheme checkpoint state: %+v", listed.Data[0])
	}

	// Failing scheme pipeline -> checkpoint recorded as StatusFailed (not silently completed!)
	badYAML := `schema_version: 1
meta:
  name: "失败断点方案"
  author: "test"
  description: "verify failed checkpoint remains resumable"
pipeline:
  - step: run_command
    params:
      cmd: "cmd.exe"
      args: ["/c", "exit", "7"]
`
	failTask := waitImageTestTask(t, svc, svc.RunSchemePipeline(SchemeRunRequest{
		RawYAML:               badYAML,
		OutputRoot:            outRoot,
		ConfirmRunCommand:     true,
		ApprovedCommandHashes: inspectApprovedCmdHashes(t, svc, "", badYAML),
	}))
	if failTask.Status != taskqueue.StatusFailed {
		t.Fatalf("expected failed scheme pipeline, got %+v", failTask.Status)
	}
	afterFail := svc.ListTaskCheckpoints()
	if !afterFail.OK || len(afterFail.Data) != 2 {
		t.Fatalf("expected 2 checkpoints after failed run, got %+v", afterFail)
	}
	if afterFail.Data[0].Status != checkpoint.StatusFailed {
		t.Fatalf("expected newest checkpoint StatusFailed, got %+v", afterFail.Data[0])
	}
	// Resume the failed scheme checkpoint: it must still end StatusFailed (never prematurely marked completed!)
	resFail := waitImageTestTask(t, svc, svc.ResumeTaskCheckpoint(afterFail.Data[0].ID))
	if resFail.Status != taskqueue.StatusFailed {
		t.Fatalf("expected resumed bad scheme to fail again, got %+v", resFail.Status)
	}
	afterResume := svc.ListTaskCheckpoints()
	if !afterResume.OK || afterResume.Data[0].Status != checkpoint.StatusFailed || afterResume.Data[0].ResumedTimes != 1 {
		t.Fatalf("expected resumed failed checkpoint to stay StatusFailed with ResumedTimes=1, got %+v", afterResume.Data[0])
	}
}
