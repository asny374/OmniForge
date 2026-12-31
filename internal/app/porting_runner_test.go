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

func TestPortingEmptyBoardAndCardsRejectFalseSuccess(t *testing.T) {
	tmp := sysinfo.ExpandLongPath(t.TempDir())
	dataRoot := filepath.Join(tmp, "OmniForge_Data")
	svc, err := NewService(dataRoot)
	if err != nil {
		t.Fatal(err)
	}
	defer svc.Shutdown(nil)

	// 1. Completely empty board (0 cards) must fail validation and fail execution.
	created := svc.CreatePortingBoard("空看板测试", string(porting.PortSameBrand))
	if !created.OK {
		t.Fatalf("CreatePortingBoard: %+v", created.Error)
	}
	emptyBoard := created.Data
	emptyBoard.Cards = nil
	if resp := svc.SavePortingBoard(emptyBoard); !resp.OK {
		t.Fatalf("SavePortingBoard empty: %+v", resp.Error)
	} else {
		emptyBoard = resp.Data
	}
	valEmpty := svc.ValidatePortingBoard(emptyBoard.ID)
	if !valEmpty.OK {
		t.Fatalf("ValidatePortingBoard failed: %+v", valEmpty.Error)
	}
	hasEmptyErr := false
	for _, iss := range valEmpty.Data {
		if iss.Severity == "error" {
			hasEmptyErr = true
			break
		}
	}
	if !hasEmptyErr {
		t.Fatalf("expected validation error for 0-card empty board, got %+v", valEmpty.Data)
	}
	if runEmpty := svc.RunPortingBoard(emptyBoard.ID, ""); runEmpty.OK {
		t.Fatalf("expected RunPortingBoard on 0-card board to reject, got task %s", runEmpty.Data)
	}

	// 2. Unconfigured cards across every column must report validation errors AND fail execution (never StatusSucceeded).
	cardTypes := []struct {
		ct  porting.CardType
		col porting.ColumnID
	}{
		{porting.CardInputDonor, porting.ColInput},
		{porting.CardInputBase, porting.ColInput},
		{porting.CardInputExternal, porting.ColInput},
		{porting.CardDecisionPartitions, porting.ColDecision},
		{porting.CardDecisionProps, porting.ColDecision},
		{porting.CardDecisionFeatures, porting.ColDecision},
		{porting.CardModifyFilePatch, porting.ColModify},
		{porting.CardModifyFstab, porting.ColModify},
		{porting.CardModifyVintf, porting.ColModify},
		{porting.CardModifySELinux, porting.ColModify},
		{porting.CardModifyDebloat, porting.ColModify},
		{porting.CardModifyRoot, porting.ColModify},
		{porting.CardModifyScript, porting.ColModify},
		{porting.CardOutputSuper, porting.ColOutput},
		{porting.CardOutputAVB, porting.ColOutput},
		{porting.CardOutputExportFastboot, porting.ColOutput},
		{porting.CardOutputReleaseNotes, porting.ColOutput},
	}

	cards := make([]porting.Card, 0, len(cardTypes))
	for _, spec := range cardTypes {
		cards = append(cards, porting.NewCard(spec.ct, spec.col))
	}
	emptyBoard.Cards = cards
	if resp := svc.SavePortingBoard(emptyBoard); !resp.OK {
		t.Fatalf("SavePortingBoard unconfigured cards: %+v", resp.Error)
	}

	valCards := svc.ValidatePortingBoard(emptyBoard.ID)
	if !valCards.OK {
		t.Fatalf("ValidatePortingBoard cards failed: %+v", valCards.Error)
	}
	errByCard := map[string]bool{}
	for _, iss := range valCards.Data {
		if iss.Severity == "error" && iss.CardID != "" {
			errByCard[iss.CardID] = true
		}
	}
	for _, c := range cards {
		if !errByCard[c.ID] {
			t.Errorf("expected ValidatePortingBoard error for unconfigured card type=%s id=%s", c.Type, c.ID)
		}
	}

	// Execute each unconfigured card individually: EVERY ONE must fail (never StatusSucceeded).
	for _, c := range cards {
		runResp := svc.RunPortingCard(emptyBoard.ID, c.ID)
		if !runResp.OK {
			continue // Rejected synchronously before enqueue — also valid!
		}
		snap := waitPortingTask(t, svc, runResp.Data)
		if snap.Status != taskqueue.StatusFailed {
			t.Errorf("unconfigured card type=%s falsely ended with status=%s (%+v)", c.Type, snap.Status, snap)
		}
		latest := svc.GetPortingBoard(emptyBoard.ID).Data
		for _, lc := range latest.Cards {
			if lc.ID == c.ID && lc.Status == porting.StatusSucceeded {
				t.Errorf("unconfigured card type=%s falsely persisted StatusSucceeded", c.Type)
			}
		}
	}

	// 3. Manual GeneratePortingReleaseNotes on blank release-notes card must also reject.
	var rnCardID string
	for _, c := range cards {
		if c.Type == porting.CardOutputReleaseNotes {
			rnCardID = c.ID
			break
		}
	}
	if rnResp := svc.GeneratePortingReleaseNotes(emptyBoard.ID, rnCardID); rnResp.OK {
		t.Fatalf("expected GeneratePortingReleaseNotes on empty card to fail, got: %q", rnResp.Data)
	}
}
