package app

import (
	"path/filepath"
	"testing"

	"omniforge/internal/core/porting"
	"omniforge/internal/core/sysinfo"
)

func TestPortingBoardLifecyclePersistsAcrossServiceRestart(t *testing.T) {
	dataRoot := filepath.Join(sysinfo.ExpandLongPath(t.TempDir()), "OmniForge_Data")
	svc1, err := NewService(dataRoot)
	if err != nil {
		t.Fatalf("NewService failed: %v", err)
	}

	cat := svc1.GetPortingCatalog()
	if !cat.OK || len(cat.Data) < 20 {
		t.Fatalf("expected full built-in catalog, got ok=%v len=%d", cat.OK, len(cat.Data))
	}

	created := svc1.CreatePortingBoard("我的移植看板", string(porting.PortCrossBrand))
	if !created.OK {
		t.Fatalf("CreatePortingBoard failed: %+v", created.Error)
	}
	board := created.Data
	c1 := porting.NewCard(porting.CardInputDonor, porting.ColInput)
	c2 := porting.NewCard(porting.CardDecisionProps, porting.ColDecision)
	c2.Note = "保留目标机型标识"
	c3 := porting.NewCard(porting.CardOutputExportFastboot, porting.ColOutput)
	c3.Enabled = false
	board.Cards = []porting.Card{c1, c2, c3}

	saved := svc1.SavePortingBoard(board)
	if !saved.OK {
		t.Fatalf("SavePortingBoard failed: %+v", saved.Error)
	}
	svc1.Shutdown(nil)

	// Simulate app restart
	svc2, err := NewService(dataRoot)
	if err != nil {
		t.Fatalf("reopen NewService failed: %v", err)
	}
	defer svc2.Shutdown(nil)

	listed := svc2.ListPortingBoards()
	if !listed.OK || len(listed.Data) != 1 {
		t.Fatalf("expected 1 persisted board after restart, got ok=%v len=%d", listed.OK, len(listed.Data))
	}
	got := listed.Data[0]
	if got.ID != board.ID || len(got.Cards) != 3 || got.Cards[1].Note != "保留目标机型标识" || got.Cards[2].Status != porting.StatusSkipped {
		t.Fatalf("reloaded board mismatch: %+v", got)
	}

	del := svc2.DeletePortingBoard(board.ID, got.Revision, got.Generation)
	if !del.OK || !del.Data {
		t.Fatalf("DeletePortingBoard failed: %+v", del.Error)
	}
	listedAfter := svc2.ListPortingBoards()
	if !listedAfter.OK || len(listedAfter.Data) != 0 {
		t.Fatalf("expected 0 boards after delete, got %+v", listedAfter.Data)
	}
}
