package app

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"omniforge/internal/core/apperr"
	"omniforge/internal/core/porting"
)

func TestV2015_15_ArchiveWorkspaceWorkTreesScansWsDirPartitionsAndDeleteActiveBoardBlocked(t *testing.T) {
	tmp := t.TempDir()
	svc, err := NewService(filepath.Join(tmp, "data"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { svc.Shutdown(context.Background()) })

	// 1. ArchiveWorkspaceWorkTrees must archive nested worktrees inside <ws>/03-已解包分区/<part>/work.
	projRoot, err := createReadableDir(svc.settingsMgr.Get().Paths.ProjectsDir, "线刷包解包", "demo")
	if err != nil {
		t.Fatal(err)
	}
	nestedWork := filepath.Join(projRoot, wsDirPartitions, "system", "work")
	if err := os.MkdirAll(nestedWork, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(nestedWork, "big.bin"), make([]byte, 8192), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := svc.recordProjectOutput(projRoot); err != nil {
		t.Fatal(err)
	}

	archResp := svc.ArchiveWorkspaceWorkTrees([]string{projRoot})
	if !archResp.OK {
		t.Fatalf("ArchiveWorkspaceWorkTrees failed: %+v", archResp.Error)
	}
	if archResp.Data.ArchivedCount != 1 || archResp.Data.FreedBytes < 8192 {
		t.Fatalf("expected 03-已解包分区 worktree to be archived (count=1, freed>=8192), got %+v", archResp.Data)
	}
	if _, err := os.Stat(nestedWork); !os.IsNotExist(err) {
		t.Fatalf("expected nestedWork %s to be deleted after archive", nestedWork)
	}

	// 2. DeletePortingBoard must reject deleting an actively running board.
	created := svc.SavePortingBoard(porting.Board{Name: "Running Board"})
	if !created.OK {
		t.Fatalf("SavePortingBoard failed: %+v", created.Error)
	}
	boardID := created.Data.ID
	svc.portingRunMu.Lock()
	svc.portingActiveBoards[boardID] = "task-fake-running"
	svc.portingRunMu.Unlock()

	delResp := svc.DeletePortingBoard(boardID, created.Data.Revision, created.Data.Generation)
	if delResp.OK {
		t.Fatalf("DeletePortingBoard must reject deleting an actively running board")
	}
	if delResp.Error == nil || delResp.Error.Code != apperr.CodeBlocked {
		t.Fatalf("expected CodeBlocked, got %+v", delResp.Error)
	}

	// After clearing active flag, delete succeeds cleanly.
	svc.portingRunMu.Lock()
	delete(svc.portingActiveBoards, boardID)
	svc.portingRunMu.Unlock()

	delResp2 := svc.DeletePortingBoard(boardID, created.Data.Revision, created.Data.Generation)
	if !delResp2.OK {
		t.Fatalf("DeletePortingBoard should succeed once board is idle: %+v", delResp2.Error)
	}
}
