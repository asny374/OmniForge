package app

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"omniforge/internal/core/porting"
	"omniforge/internal/core/sysinfo"
	"omniforge/internal/core/taskqueue"
)

func waitPortingTask(t *testing.T, svc *Service, taskID string) taskqueue.TaskSnapshot {
	t.Helper()
	deadline := time.Now().Add(30 * time.Second)
	for time.Now().Before(deadline) {
		snap, ok := svc.queue.Get(taskID)
		if ok && (snap.Status == taskqueue.StatusSucceeded || snap.Status == taskqueue.StatusFailed || snap.Status == taskqueue.StatusCancelled) {
			return snap
		}
		time.Sleep(40 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for porting task %s", taskID)
	return taskqueue.TaskSnapshot{}
}

func TestPortingRunnerSequentialStopOnFailureResumeAndRollback(t *testing.T) {
	tmp := sysinfo.ExpandLongPath(t.TempDir())
	dataRoot := filepath.Join(tmp, "OmniForge_Data")
	svc, err := NewService(dataRoot)
	if err != nil {
		t.Fatal(err)
	}
	defer svc.Shutdown(nil)

	donor := filepath.Join(tmp, "donor")
	base := filepath.Join(tmp, "base")
	writeF := func(p, body string) {
		t.Helper()
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	writeF(filepath.Join(donor, "03-已解包分区", "system", "work", "system", "build.prop"), "ro.build.version.incremental=OS2.0\n")
	writeF(filepath.Join(base, "03-已解包分区", "system", "work", "system", "build.prop"), "ro.build.version.incremental=V14.0\n")
	writeF(filepath.Join(base, "system.img"), "dummy-system-img-content")
	extFile := filepath.Join(tmp, "user_external.conf")
	writeF(extFile, "keep-me\n")

	created := svc.CreatePortingBoard("同品牌全流程测试", string(porting.PortSameBrand))
	if !created.OK {
		t.Fatalf("CreatePortingBoard: %+v", created.Error)
	}
	b := created.Data

	cDonor := porting.NewCard(porting.CardInputDonor, porting.ColInput)
	cDonor.Config["sourcePath"] = donor
	cBase := porting.NewCard(porting.CardInputBase, porting.ColInput)
	cBase.Config["sourcePath"] = base
	cProps := porting.NewCard(porting.CardDecisionProps, porting.ColDecision)
	cPatch := porting.NewCard(porting.CardModifyFilePatch, porting.ColModify)
	// Deliberately configure a missing external file first to test stop-on-failure!
	cPatch.Config["rules"] = []porting.FilePatchRule{
		{Op: "copy_external", SourcePath: filepath.Join(tmp, "does_not_exist.conf"), TargetRel: "etc/patched.conf"},
	}
	cExport := porting.NewCard(porting.CardOutputExportFastboot, porting.ColOutput)
	cExport.Config["imagePaths"] = []string{filepath.Join(base, "system.img")}
	cExport.Config["outputDir"] = filepath.Join(tmp, "exports")

	b.Cards = []porting.Card{cDonor, cBase, cProps, cPatch, cExport}
	if resp := svc.SavePortingBoard(b); !resp.OK {
		t.Fatalf("SavePortingBoard: %+v", resp.Error)
	}

	// 1. Run all -> must succeed on donor/base/props, FAIL on cPatch, and NOT execute cExport!
	run1 := svc.RunPortingBoard(b.ID, "")
	if !run1.OK {
		t.Fatalf("RunPortingBoard submit failed: %+v", run1.Error)
	}
	snap1 := waitPortingTask(t, svc, run1.Data)
	if snap1.Status != taskqueue.StatusFailed {
		t.Fatalf("expected run1 to fail at broken cPatch, got %s", snap1.Status)
	}
	afterFail := svc.GetPortingBoard(b.ID).Data
	statusMap := map[string]porting.CardStatus{}
	for _, c := range afterFail.Cards {
		statusMap[c.ID] = c.Status
	}
	if statusMap[cProps.ID] != porting.StatusSucceeded || statusMap[cPatch.ID] != porting.StatusFailed || statusMap[cExport.ID] == porting.StatusSucceeded {
		t.Fatalf("unexpected statuses after failure stop: %+v", statusMap)
	}

	// 2. Fix cPatch and resume from cPatch -> must complete cPatch AND cExport (producing fastboot flash_all.bat)!
	for i := range afterFail.Cards {
		if afterFail.Cards[i].ID == cPatch.ID {
			afterFail.Cards[i].Config["rules"] = []porting.FilePatchRule{
				{Op: "copy_external", SourcePath: extFile, TargetRel: "etc/patched.conf"},
			}
		}
	}
	svc.SavePortingBoard(afterFail)

	run2 := svc.RunPortingBoard(b.ID, cPatch.ID)
	if !run2.OK {
		t.Fatalf("resume RunPortingBoard failed: %+v", run2.Error)
	}
	snap2 := waitPortingTask(t, svc, run2.Data)
	if snap2.Status != taskqueue.StatusSucceeded {
		t.Fatalf("expected resumed run2 to succeed, got %+v", snap2)
	}
	afterResume := svc.GetPortingBoard(b.ID).Data
	var patchSnapID, exportOutDir string
	for _, c := range afterResume.Cards {
		if c.ID == cPatch.ID {
			patchSnapID = c.SnapshotID
		}
		if c.ID == cExport.ID && c.LastRun != nil && len(c.LastRun.OutputPaths) > 0 {
			exportOutDir = c.LastRun.OutputPaths[0]
		}
	}
	if exportOutDir == "" {
		t.Fatalf("expected fastboot export output directory")
	}
	if _, err := os.Stat(filepath.Join(exportOutDir, "flash_all.bat")); err != nil {
		t.Fatalf("expected flash_all.bat in exported fastboot folder: %v", err)
	}

	// 3. Rollback cPatch snapshot -> removes etc/patched.conf while preserving user_external.conf!
	rb := svc.RollbackPortingSnapshot(b.ID, patchSnapID)
	if !rb.OK {
		t.Fatalf("RollbackPortingSnapshot failed: %+v", rb.Error)
	}
	if _, err := os.Stat(filepath.Join(base, "etc", "patched.conf")); !os.IsNotExist(err) {
		t.Fatalf("etc/patched.conf should have been removed by snapshot rollback")
	}
	if _, err := os.Stat(extFile); err != nil {
		t.Fatalf("external user file must never be deleted by rollback: %v", err)
	}
	rawProp, _ := os.ReadFile(filepath.Join(base, "03-已解包分区", "system", "work", "system", "build.prop"))
	if !strings.Contains(string(rawProp), "ro.build.version.incremental=OS2.0") {
		t.Fatalf("earlier prop step should remain intact when rolling back later patch step")
	}
}
