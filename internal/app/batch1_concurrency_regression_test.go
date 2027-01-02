package app

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"omniforge/internal/core/fsctx"
	"omniforge/internal/core/porting"
	"omniforge/internal/core/taskqueue"
)

func waitTaskTerminal(t *testing.T, svc *Service, taskID string, timeout time.Duration) taskqueue.TaskSnapshot {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		snap, ok := svc.queue.Get(taskID)
		if ok && (snap.Status == taskqueue.StatusSucceeded || snap.Status == taskqueue.StatusFailed || snap.Status == taskqueue.StatusCancelled) {
			return snap
		}
		time.Sleep(15 * time.Millisecond)
	}
	snap, _ := svc.queue.Get(taskID)
	t.Fatalf("timed out waiting for task %s (last status=%s stage=%q)", taskID, snap.Status, snap.StageText)
	return snap
}

// 1.1: Lock order deadlock fix (wireless ADB vs FirmwareHashes) + RecentFiles serialization + corrupt file preservation.
func TestBatch1_1_LockOrderWirelessADBHashesAndRecentFiles(t *testing.T) {
	svc, err := NewService(t.TempDir())
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}
	defer svc.Shutdown(context.Background())

	done := make(chan struct{})
	go func() {
		defer close(done)
		var wg sync.WaitGroup
		for g := 0; g < 6; g++ {
			gid := g
			wg.Add(3)
			go func() {
				defer wg.Done()
				for i := 0; i < 20; i++ {
					addr := fmt.Sprintf("192.168.1.%d:5555", (gid*20+i)%10+1)
					res := svc.SaveWirelessADB(addr, fmt.Sprintf("dev-%d", gid))
					if !res.OK {
						t.Errorf("SaveWirelessADB failed: %+v", res.Error)
					}
					if i%5 == 0 {
						_ = svc.DeleteWirelessADB(addr)
					}
				}
			}()
			go func() {
				defer wg.Done()
				for i := 0; i < 20; i++ {
					res := svc.FirmwareHashes("list", "")
					if !res.OK {
						t.Errorf("FirmwareHashes(list) failed: %+v", res.Error)
					}
					entry := []FirmwareHash{{
						Name:   fmt.Sprintf("fw_%d_%d.tgz", gid, i),
						SHA:    strings.Repeat(fmt.Sprintf("%x", (gid+i)%16), 64),
						Source: "test",
					}}
					raw, _ := json.Marshal(entry)
					mRes := svc.FirmwareHashes("merge", string(raw))
					if !mRes.OK {
						t.Errorf("FirmwareHashes(merge) failed: %+v", mRes.Error)
					}
				}
			}()
			go func() {
				defer wg.Done()
				for i := 0; i < 20; i++ {
					res := svc.RecordRecentFile("image", fmt.Sprintf("C:\\rom\\part_%d_%d.img", gid, i))
					if !res.OK {
						t.Errorf("RecordRecentFile failed: %+v", res.Error)
					}
				}
			}()
		}
		wg.Wait()
	}()

	select {
	case <-done:
	case <-time.After(15 * time.Second):
		t.Fatal("deadlock detected during concurrent wireless ADB / FirmwareHashes / RecordRecentFile")
	}

	// Verify serialized RecentFiles didn't corrupt JSON and retains entries.
	recRes := svc.ListRecentFiles()
	if !recRes.OK || len(recRes.Data) == 0 {
		t.Fatalf("ListRecentFiles expected non-empty valid list, got ok=%v len=%d err=%+v", recRes.OK, len(recRes.Data), recRes.Error)
	}

	// Corrupt file scenario: must return error and NOT overwrite original corrupt file.
	corruptPayload := "{not-valid-json!!!"
	wirelessPath := filepath.Join(svc.dataRoot, wirelessADBRelPath)
	recentPath := filepath.Join(svc.dataRoot, recentFilesRelPath)
	if err := os.WriteFile(wirelessPath, []byte(corruptPayload), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(recentPath, []byte(corruptPayload), 0o644); err != nil {
		t.Fatal(err)
	}

	if res := svc.SaveWirelessADB("10.0.0.2:5555", "x"); res.OK {
		t.Fatal("SaveWirelessADB should reject corrupt wireless_adb_history.json")
	}
	if res := svc.DeleteWirelessADB("10.0.0.2:5555"); res.OK {
		t.Fatal("DeleteWirelessADB should reject corrupt wireless_adb_history.json")
	}
	if res := svc.ListSavedWirelessADB(); res.OK {
		t.Fatal("ListSavedWirelessADB should report corrupt wireless_adb_history.json")
	}
	if got, _ := os.ReadFile(wirelessPath); string(got) != corruptPayload {
		t.Fatalf("corrupt wireless_adb_history.json was overwritten: got %q", string(got))
	}

	if res := svc.RecordRecentFile("image", "C:\\rom\\a.img"); res.OK {
		t.Fatal("RecordRecentFile should reject corrupt recent_files.json")
	}
	if res := svc.ListRecentFiles(); res.OK {
		t.Fatal("ListRecentFiles should report corrupt recent_files.json")
	}
	if got, _ := os.ReadFile(recentPath); string(got) != corruptPayload {
		t.Fatalf("corrupt recent_files.json was overwritten: got %q", string(got))
	}
}

func makeDummyPartitionProject(t *testing.T, svc *Service, fsType string) partitionProject {
	t.Helper()
	projRoot := filepath.Join(t.TempDir(), "proj-"+fsType)
	proj, err := svc.newPartitionProjectNamed(projRoot, "system")
	if err != nil {
		t.Fatalf("newPartitionProjectNamed: %v", err)
	}
	appDir := filepath.Join(proj.WorkTree, "app", "DemoBloat")
	if err := os.MkdirAll(appDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(appDir, "DemoBloat.apk"), []byte("dummy-apk"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(proj.ContextDir, 0o755); err != nil {
		t.Fatal(err)
	}
	bundle := &fsctx.ContextBundle{
		Meta: fsctx.Metadata{
			PartitionName:  "system",
			FilesystemType: fsType,
			BlockSize:      4096,
		},
	}
	if err := bundle.Save(proj.ContextDir); err != nil {
		t.Fatalf("save ctx: %v", err)
	}
	if err := proj.register(); err != nil {
		t.Fatalf("save project record: %v", err)
	}
	return proj
}

func saveEchoScheme(t *testing.T, svc *Service, name string) string {
	t.Helper()
	yamlText := fmt.Sprintf(`schema_version: 1
meta:
  name: %s
  author: test
  description: fast echo scheme
applies_to:
  package_features: []
  models: []
  version_range: ""
overrides:
  layer_name: %s
pipeline:
  - step: run_command
    params:
      cmd: "echo ok"
`, name, name)
	res := svc.SaveUserSchemeYAML("", yamlText)
	if !res.OK {
		t.Fatalf("SaveUserScheme failed: %+v", res.Error)
	}
	return res.Data.ID
}

// 1.2: Queued task cancellation must release active occupancy flags across all 3 paths (board, batch, slim).
func TestBatch1_2_QueuedCancelReleasesActiveFlags(t *testing.T) {
	svc, err := NewService(t.TempDir())
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}
	defer svc.Shutdown(context.Background())

	// Saturate all 2 workers with blocking tasks.
	started := make(chan struct{}, 2)
	release := make(chan struct{})
	for i := 0; i < 2; i++ {
		_, err := svc.queue.Submit("blocker", "blocker", func(ctx context.Context, rep taskqueue.Reporter) (any, error) {
			started <- struct{}{}
			select {
			case <-release:
			case <-ctx.Done():
			}
			return nil, nil
		})
		if err != nil {
			t.Fatalf("submit blocker %d: %v", i, err)
		}
	}
	<-started
	<-started

	// (a) Porting board: submit -> cancel while queued -> re-submit after release.
	bRes := svc.CreatePortingBoard("b12-board", "blank")
	if !bRes.OK {
		t.Fatalf("CreatePortingBoard: %+v", bRes.Error)
	}
	board := bRes.Data
	board.Cards = []porting.Card{{
		ID:      "c1",
		Type:    porting.CardInputDonor,
		Column:  porting.ColInput,
		Title:   "donor",
		Enabled: true,
		Config:  map[string]any{"sourcePath": ""},
	}}
	if sRes := svc.SavePortingBoard(board); !sRes.OK {
		t.Fatalf("SavePortingBoard: %+v", sRes.Error)
	}
	run1 := svc.RunPortingBoard(board.ID, "")
	if !run1.OK {
		t.Fatalf("RunPortingBoard #1 failed: %+v", run1.Error)
	}
	if dup := svc.RunPortingBoard(board.ID, ""); dup.OK {
		t.Fatal("duplicate RunPortingBoard while queued should be blocked")
	}
	if cRes := svc.CancelPortingRun(board.ID); !cRes.OK || !cRes.Data {
		t.Fatalf("CancelPortingRun while queued failed: %+v", cRes)
	}
	// Immediately verify flag was cleared without waiting for workers!
	run2 := svc.RunPortingBoard(board.ID, "")
	if !run2.OK {
		t.Fatalf("RunPortingBoard #2 after queued cancel leaked busy flag: %+v", run2.Error)
	}
	_ = svc.CancelPortingRun(board.ID)

	// (b) Scheme batch: submit -> cancel while queued -> re-submit.
	schemeID := saveEchoScheme(t, svc, "b12-echo")
	hashes := inspectApprovedCmdHashes(t, svc, schemeID, "")
	dummyIn := filepath.Join(t.TempDir(), "in.img")
	if err := os.WriteFile(dummyIn, []byte("abc"), 0o644); err != nil {
		t.Fatal(err)
	}
	batchOut := t.TempDir()
	b1 := svc.RunSchemeBatchFoldersConfirmed(schemeID, []string{dummyIn}, batchOut, true, hashes)
	if !b1.OK {
		t.Fatalf("RunSchemeBatchFolders #1 failed: %+v", b1.Error)
	}
	if bDup := svc.RunSchemeBatchFoldersConfirmed(schemeID, []string{dummyIn}, batchOut, true, hashes); bDup.OK {
		t.Fatal("duplicate RunSchemeBatchFolders while queued should be blocked")
	}
	if err := svc.queue.Cancel(b1.Data); err != nil {
		t.Fatalf("cancel queued batch: %v", err)
	}
	b2 := svc.RunSchemeBatchFoldersConfirmed(schemeID, []string{dummyIn}, batchOut, true, hashes)
	if !b2.OK {
		t.Fatalf("RunSchemeBatchFolders #2 after queued cancel leaked busy flag: %+v", b2.Error)
	}
	_ = svc.queue.Cancel(b2.Data)

	// (c) Slim repack: submit -> cancel while queued -> re-submit.
	proj := makeDummyPartitionProject(t, svc, "ext4")
	s1 := svc.RunWorkTreeSlimAndRepack(proj.WorkTree, []string{"app/DemoBloat"})
	if !s1.OK {
		t.Fatalf("RunWorkTreeSlimAndRepack #1 failed: %+v", s1.Error)
	}
	if sDup := svc.RunWorkTreeSlimAndRepack(proj.WorkTree, []string{"app/DemoBloat"}); sDup.OK {
		t.Fatal("duplicate RunWorkTreeSlimAndRepack while queued should be blocked")
	}
	if err := svc.queue.Cancel(s1.Data); err != nil {
		t.Fatalf("cancel queued slim: %v", err)
	}
	s2 := svc.RunWorkTreeSlimAndRepack(proj.WorkTree, []string{"app/DemoBloat"})
	if !s2.OK {
		t.Fatalf("RunWorkTreeSlimAndRepack #2 after queued cancel leaked busy flag: %+v", s2.Error)
	}
	_ = svc.queue.Cancel(s2.Data)

	close(release)
}

// 1.3: Concurrent Batch x Slim, Batch x Batch, and Batch x BatchAVB must never deadlock on 2-worker queue.
func TestBatch1_3_NoDeadlockConcurrentBatchSlimAndAVB(t *testing.T) {
	svc, err := NewService(t.TempDir())
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}
	defer svc.Shutdown(context.Background())

	schemeID := saveEchoScheme(t, svc, "b13-inline-echo")
	hashes := inspectApprovedCmdHashes(t, svc, schemeID, "")
	in1 := filepath.Join(t.TempDir(), "f1.img")
	in2 := filepath.Join(t.TempDir(), "f2.img")
	_ = os.WriteFile(in1, []byte("data1"), 0o644)
	_ = os.WriteFile(in2, []byte("data2"), 0o644)

	// Combo 1: Batch x Slim concurrently (occupies both workers; neither submits back onto queue).
	proj := makeDummyPartitionProject(t, svc, "ext4")
	rBatch := svc.RunSchemeBatchFoldersConfirmed(schemeID, []string{in1}, t.TempDir(), true, hashes)
	if !rBatch.OK {
		t.Fatalf("RunSchemeBatchFolders failed: %+v", rBatch.Error)
	}
	rSlim := svc.RunWorkTreeSlimAndRepack(proj.WorkTree, []string{"app/DemoBloat"})
	if !rSlim.OK {
		t.Fatalf("RunWorkTreeSlimAndRepack failed: %+v", rSlim.Error)
	}
	snapBatch := waitTaskTerminal(t, svc, rBatch.Data, 20*time.Second)
	snapSlim := waitTaskTerminal(t, svc, rSlim.Data, 20*time.Second)
	if snapBatch.Status != taskqueue.StatusSucceeded {
		t.Fatalf("batch task did not succeed: status=%s err=%+v", snapBatch.Status, snapBatch.PublicError)
	}
	// Slim repack may fail if mke2fs tool isn't provisioned in test env, OR succeed — what matters for
	// deadlock freedom is that it finishes promptly without hanging (never blocked waiting on queue).
	if snapSlim.Status != taskqueue.StatusSucceeded && snapSlim.Status != taskqueue.StatusFailed {
		t.Fatalf("slim task unexpected terminal status: %s", snapSlim.Status)
	}

	// Combo 2: Batch x Batch concurrently.
	bA := svc.RunSchemeBatchFoldersConfirmed(schemeID, []string{in1}, t.TempDir(), true, hashes)
	bB := svc.RunSchemeBatchFoldersConfirmed(schemeID, []string{in2}, t.TempDir(), true, hashes)
	if !bA.OK || !bB.OK {
		t.Fatalf("two concurrent batches must both submit: A=%+v B=%+v", bA.Error, bB.Error)
	}
	if sA := waitTaskTerminal(t, svc, bA.Data, 20*time.Second); sA.Status != taskqueue.StatusSucceeded {
		t.Fatalf("batch A failed: %+v", sA.PublicError)
	}
	if sB := waitTaskTerminal(t, svc, bB.Data, 20*time.Second); sB.Status != taskqueue.StatusSucceeded {
		t.Fatalf("batch B failed: %+v", sB.PublicError)
	}

	// Combo 3: Batch x BatchAVB concurrently.
	bC := svc.RunSchemeBatchFoldersConfirmed(schemeID, []string{in1}, t.TempDir(), true, hashes)
	avbR := svc.RunBatchAVBChainSign(
		filepath.Join(t.TempDir(), "missing-vbmeta.img"),
		[]BatchAVBPartitionUpdate{{Partition: "boot", ReplacementPath: in2}},
		filepath.Join(t.TempDir(), "key.pem"),
		strings.Repeat("a", 64),
		t.TempDir(),
	)
	if !bC.OK || !avbR.OK {
		t.Fatalf("batch x batchAVB submit failed: batch=%+v avb=%+v", bC.Error, avbR.Error)
	}
	if sC := waitTaskTerminal(t, svc, bC.Data, 20*time.Second); sC.Status != taskqueue.StatusSucceeded {
		t.Fatalf("batch C failed: %+v", sC.PublicError)
	}
	_ = waitTaskTerminal(t, svc, avbR.Data, 20*time.Second)
}

// 1.4: Fast-failing porting board must never resurrect occupancy; immediate cancel must work and allow re-run.
func TestBatch1_4_PortingBoardFastFailNoResurrectionAndImmediateCancel(t *testing.T) {
	svc, err := NewService(t.TempDir())
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}
	defer svc.Shutdown(context.Background())

	bRes := svc.CreatePortingBoard("b14-fastfail", "blank")
	if !bRes.OK {
		t.Fatalf("CreatePortingBoard: %+v", bRes.Error)
	}
	board := bRes.Data
	board.Cards = []porting.Card{{
		ID:      "fail-card",
		Type:    porting.CardInputDonor,
		Column:  porting.ColInput,
		Title:   "empty donor",
		Enabled: true,
		Config:  map[string]any{"sourcePath": ""},
	}}
	if sRes := svc.SavePortingBoard(board); !sRes.OK {
		t.Fatalf("SavePortingBoard: %+v", sRes.Error)
	}

	// Repeated fast-fail runs: must NEVER leak/resurrect busy state.
	for i := 0; i < 25; i++ {
		r := svc.RunPortingBoard(board.ID, "")
		if !r.OK {
			t.Fatalf("iter %d: RunPortingBoard failed (resurrected busy state?): %+v", i, r.Error)
		}
		snap := waitTaskTerminal(t, svc, r.Data, 5*time.Second)
		if snap.Status != taskqueue.StatusFailed {
			t.Fatalf("iter %d: expected failed, got %s", i, snap.Status)
		}
	}

	// Immediate cancel right after submit: must cancel cleanly and allow re-running.
	for i := 0; i < 15; i++ {
		r := svc.RunPortingBoard(board.ID, "")
		if !r.OK {
			t.Fatalf("cancel iter %d submit failed: %+v", i, r.Error)
		}
		_ = svc.CancelPortingRun(board.ID)
		_ = waitTaskTerminal(t, svc, r.Data, 5*time.Second)
	}
	finalRun := svc.RunPortingBoard(board.ID, "")
	if !finalRun.OK {
		t.Fatalf("final re-run after cancels failed: %+v", finalRun.Error)
	}
	_ = waitTaskTerminal(t, svc, finalRun.Data, 5*time.Second)
}

// 1.5: All mutating porting card types derive their actual write target and serialize via project lock.
func TestBatch1_5_PortingCardLocksSerializeDifferentMutatingCards(t *testing.T) {
	wt := t.TempDir()
	board := &porting.Board{
		ID: "b15",
		Cards: []porting.Card{{
			ID:     "base",
			Type:   porting.CardInputBase,
			Column: porting.ColInput,
			Config: map[string]any{"unpackedRoot": wt},
		}},
	}

	// Verify every mutating card type resolves to the expected write target.
	cases := []struct {
		name string
		card porting.Card
		want string
	}{
		{"external", porting.Card{Type: porting.CardInputExternal, Config: map[string]any{"targetRoot": wt}}, wt},
		{"props", porting.Card{Type: porting.CardDecisionProps, Config: map[string]any{"baseRoot": wt}}, wt},
		{"features", porting.Card{Type: porting.CardDecisionFeatures, Config: map[string]any{"baseRoot": wt}}, wt},
		{"file_patch", porting.Card{Type: porting.CardModifyFilePatch, Config: map[string]any{"targetRoot": wt}}, wt},
		{"fstab", porting.Card{Type: porting.CardModifyFstab, Config: map[string]any{"rootDir": wt}}, wt},
		{"vintf", porting.Card{Type: porting.CardModifyVintf, Config: map[string]any{"targetRoot": wt}}, wt},
		{"selinux", porting.Card{Type: porting.CardModifySELinux, Config: map[string]any{"targetRoot": wt}}, wt},
		{"force_adb", porting.Card{Type: porting.CardModifyForceADB, Config: map[string]any{"workTree": wt}}, wt},
		{"debloat", porting.Card{Type: porting.CardModifyDebloat, Config: map[string]any{"workTree": wt}}, wt},
		{"script", porting.Card{Type: porting.CardModifyScript, Config: map[string]any{"workDir": wt}}, wt},
	}
	for _, tc := range cases {
		got := derivePortingCardWriteLockTarget(board, &tc.card)
		if projectLockKey(got) != projectLockKey(tc.want) {
			t.Fatalf("card %s lock target = %q, want %q", tc.name, got, tc.want)
		}
	}

	// End-to-end concurrent execution of 2 boards targeting the same worktree via DIFFERENT config keys
	// (CardModifySELinux via targetRoot vs CardModifyScript via workDir) must serialize without interleaving.
	svc, err := NewService(t.TempDir())
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}
	defer svc.Shutdown(context.Background())

	// Hold the worktree lock externally while launching two different mutating cards on two boards.
	unlock := svc.lockProject(wt)

	b1 := svc.CreatePortingBoard("b15-selinux", "blank").Data
	b1.Cards = []porting.Card{{
		ID: "sel", Type: porting.CardModifySELinux, Column: porting.ColModify, Title: "sel", Enabled: true,
		Config: map[string]any{"targetRoot": wt, "permissive": true},
	}}
	svc.SavePortingBoard(b1)

	b2 := svc.CreatePortingBoard("b15-fstab", "blank").Data
	b2.Cards = []porting.Card{{
		ID: "fst", Type: porting.CardModifyFstab, Column: porting.ColModify, Title: "fst", Enabled: true,
		Config: map[string]any{"rootDir": wt, "relPath": "etc/fstab.qcom", "disableAvb": true},
	}}
	svc.SavePortingBoard(b2)

	// Prepare fstab file for b2.
	_ = os.MkdirAll(filepath.Join(wt, "etc"), 0o755)
	_ = os.WriteFile(filepath.Join(wt, "etc", "fstab.qcom"), []byte("/dev/block/by-name/system /system ext4 ro wait,avb=vbmeta\n"), 0o644)

	r1 := svc.RunPortingBoard(b1.ID, "")
	r2 := svc.RunPortingBoard(b2.ID, "")
	if !r1.OK || !r2.OK {
		unlock()
		t.Fatalf("submit two boards failed: r1=%+v r2=%+v", r1.Error, r2.Error)
	}

	// While we hold lockProject(wt), NEITHER card may write to wt!
	time.Sleep(150 * time.Millisecond)
	if _, err := os.Stat(filepath.Join(wt, "etc", "selinux", "omniforge_selinux_mode.conf")); err == nil {
		unlock()
		t.Fatal("SELinux card wrote to worktree while project lock was held!")
	}
	if raw, _ := os.ReadFile(filepath.Join(wt, "etc", "fstab.qcom")); !strings.Contains(string(raw), "avb=vbmeta") {
		unlock()
		t.Fatal("Fstab card modified worktree while project lock was held!")
	}

	unlock()
	s1 := waitTaskTerminal(t, svc, r1.Data, 10*time.Second)
	s2 := waitTaskTerminal(t, svc, r2.Data, 10*time.Second)
	if s1.Status != taskqueue.StatusSucceeded || s2.Status != taskqueue.StatusSucceeded {
		t.Fatalf("boards should both succeed after lock release: s1=%s (%+v) s2=%s (%+v)", s1.Status, s1.PublicError, s2.Status, s2.PublicError)
	}
}

// 1.6: Exclusive cleanup (workspaceMu.Lock) must block submitPortingExecution and unpackFastbootArchiveDirect from enqueueing.
func TestBatch1_6_CleanupExclusivityBlocksSubmitEntries(t *testing.T) {
	svc, err := NewService(t.TempDir())
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}
	defer svc.Shutdown(context.Background())

	b := svc.CreatePortingBoard("b16", "blank").Data
	b.Cards = []porting.Card{{
		ID: "c1", Type: porting.CardInputDonor, Column: porting.ColInput, Title: "d", Enabled: true,
		Config: map[string]any{"sourcePath": ""},
	}}
	svc.SavePortingBoard(b)

	// Simulate FactoryReset / DataCleanup holding exclusive workspaceMu.Lock.
	svc.workspaceMu.Lock()

	var boardDone, fbDone atomic.Bool
	var boardTaskID, fbTaskID string
	var wg sync.WaitGroup
	wg.Add(2)
	go func() {
		defer wg.Done()
		res := svc.RunPortingBoard(b.ID, "")
		boardTaskID = res.Data
		boardDone.Store(true)
	}()
	go func() {
		defer wg.Done()
		res := svc.unpackFastbootArchiveDirect(filepath.Join(t.TempDir(), "missing.tgz"), t.TempDir())
		fbTaskID = res.Data
		fbDone.Store(true)
	}()

	time.Sleep(120 * time.Millisecond)
	if boardDone.Load() || fbDone.Load() {
		svc.workspaceMu.Unlock()
		t.Fatalf("submission bypassed workspaceMu.Lock: boardDone=%v fbDone=%v", boardDone.Load(), fbDone.Load())
	}
	if n := len(svc.queue.List()); n != 0 {
		svc.workspaceMu.Unlock()
		t.Fatalf("expected 0 queued tasks while workspaceMu.Lock held, got %d", n)
	}

	svc.workspaceMu.Unlock()
	wg.Wait()
	if boardTaskID != "" {
		_ = waitTaskTerminal(t, svc, boardTaskID, 5*time.Second)
	}
	if fbTaskID != "" {
		_ = waitTaskTerminal(t, svc, fbTaskID, 5*time.Second)
	}
}

// 1.7: Refcounted projectLocks never suffer eviction race even when 300+ projects churn concurrently.
func TestBatch1_7_ProjectLocksNoEvictionRaceAbove256(t *testing.T) {
	svc, err := NewService(t.TempDir())
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}
	defer svc.Shutdown(context.Background())

	hotPath := filepath.Join(t.TempDir(), "hot-worktree")
	_ = os.MkdirAll(hotPath, 0o755)
	churnRoot := t.TempDir()

	var inCritical atomic.Int32
	var violation atomic.Bool
	var wg sync.WaitGroup

	// 8 goroutines hammering the same hot worktree.
	for g := 0; g < 8; g++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := 0; i < 60; i++ {
				unlock := svc.lockProject(hotPath)
				if inCritical.Add(1) != 1 {
					violation.Store(true)
				}
				time.Sleep(200 * time.Microsecond)
				inCritical.Add(-1)
				unlock()
			}
		}()
	}

	// 4 goroutines churning 320 distinct project keys concurrently to trigger eviction pressure.
	for g := 0; g < 4; g++ {
		gid := g
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := 0; i < 80; i++ {
				p := filepath.Join(churnRoot, fmt.Sprintf("proj-%d-%d", gid, i))
				u := svc.lockProject(p)
				u()
			}
		}()
	}

	wg.Wait()
	if violation.Load() {
		t.Fatal("mutual exclusion violated under projectLocks churn!")
	}
	svc.projectMu.Lock()
	remaining := len(svc.projectLocks)
	svc.projectMu.Unlock()
	if remaining != 0 {
		t.Fatalf("expected 0 remaining projectLocks after all unlocks, got %d", remaining)
	}
}

// 1.8: Relative / absolute / symlink aliases serialize on the same key, and cancelled waiters exit immediately without leaking goroutines.
func TestBatch1_8_ProjectLockAliasesAndCancelNoLeak(t *testing.T) {
	svc, err := NewService(t.TempDir())
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}
	defer svc.Shutdown(context.Background())

	base := t.TempDir()
	realDir := filepath.Join(base, "real_worktree")
	if err := os.MkdirAll(realDir, 0o755); err != nil {
		t.Fatal(err)
	}
	absClean := filepath.Clean(realDir)
	dotDotPath := filepath.Join(base, "sub", "..", "real_worktree")

	// Relative path alias (temporarily chdir to base).
	origWD, _ := os.Getwd()
	if err := os.Chdir(base); err != nil {
		t.Fatal(err)
	}
	relKey := projectLockKey("real_worktree")
	absKey := projectLockKey(absClean)
	dotKey := projectLockKey(dotDotPath)
	_ = os.Chdir(origWD)

	if relKey != absKey || dotKey != absKey {
		t.Fatalf("alias keys diverged: rel=%q abs=%q dot=%q", relKey, absKey, dotKey)
	}

	// Symlink alias (best-effort on Windows if developer mode / privilege allows).
	linkPath := filepath.Join(base, "link_worktree")
	if sErr := os.Symlink(realDir, linkPath); sErr == nil {
		if lk := projectLockKey(linkPath); lk != absKey {
			t.Fatalf("symlink key diverged: link=%q real=%q", lk, absKey)
		}
		// Non-existent child under symlink parent must also resolve to realDir/child!
		if childLk := projectLockKey(filepath.Join(linkPath, "not-yet-created")); childLk != projectLockKey(filepath.Join(realDir, "not-yet-created")) {
			t.Fatalf("non-existent child under symlink diverged: %q vs %q", childLk, projectLockKey(filepath.Join(realDir, "not-yet-created")))
		}
	}

	// Cancellation test: hold lock, spawn 20 waiters that cancel quickly, verify zero leaked goroutines & fast real waiter.
	unlock := svc.lockProject(absClean)
	baseGoroutines := runtime.NumGoroutine()

	var cancelWg sync.WaitGroup
	for i := 0; i < 20; i++ {
		cancelWg.Add(1)
		go func() {
			defer cancelWg.Done()
			ctx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
			defer cancel()
			_, err := svc.lockProjectContext(ctx, dotDotPath)
			if err == nil {
				t.Errorf("cancelled waiter unexpectedly acquired lock")
			}
		}()
	}
	cancelWg.Wait()

	// Real waiter starts while holder is still active; once unlocked it should acquire immediately.
	realAcquired := make(chan time.Duration, 1)
	go func() {
		t0 := time.Now()
		u, err := svc.lockProjectContext(context.Background(), absClean)
		if err != nil {
			t.Errorf("real waiter failed: %v", err)
			return
		}
		realAcquired <- time.Since(t0)
		u()
	}()
	time.Sleep(25 * time.Millisecond)
	unlock()

	select {
	case <-realAcquired:
	case <-time.After(2 * time.Second):
		t.Fatal("real waiter was delayed or blocked after cancelled waiters exited")
	}

	time.Sleep(40 * time.Millisecond)
	afterGoroutines := runtime.NumGoroutine()
	if afterGoroutines > baseGoroutines+4 {
		t.Fatalf("goroutine leak detected after cancelled lock waiters: before=%d after=%d", baseGoroutines, afterGoroutines)
	}
}

// 1.9: Stopping an unresponsive device log stream closes its file handle immediately and isolates new captures from stale writes.
func TestBatch1_9_DeviceLogUnresponsiveStreamStopIsolation(t *testing.T) {
	svc, err := NewService(t.TempDir())
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}
	defer svc.Shutdown(context.Background())

	oldStarted := make(chan struct{})
	allowOldStaleEmit := make(chan struct{})
	oldExited := make(chan struct{})
	newEmitted := make(chan struct{})

	var callNum atomic.Int32
	svc.devLogStreamFn = func(ctx context.Context, serial, filterSpec string, onLine func(string)) error {
		n := callNum.Add(1)
		if n == 1 {
			defer close(oldExited)
			onLine("12-29 10:00:00.001 100 100 I OldTag: old-before-stop")
			close(oldStarted)
			// Deliberately IGNORE ctx.Done() until the test explicitly unblocks us AFTER session #2 starts!
			<-allowOldStaleEmit
			onLine("12-29 10:00:05.001 100 100 E OldTag: old-stale-after-stop")
			return nil
		}
		onLine("12-29 10:00:06.001 200 200 I NewTag: new-session-line")
		close(newEmitted)
		<-ctx.Done()
		return nil
	}

	start1 := svc.StartDeviceLogCapture("tcp", "", "127.0.0.1:5037", "DEV1", "")
	if !start1.OK {
		t.Fatalf("StartDeviceLogCapture #1 failed: %+v", start1.Error)
	}
	oldRawPath := start1.Data.SourceFile
	<-oldStarted

	// Stop #1 while underlying stream #1 is deliberately stuck ignoring ctx.Done().
	stop1 := svc.StopDeviceLogCapture()
	if !stop1.OK {
		t.Fatalf("StopDeviceLogCapture failed: %+v", stop1.Error)
	}

	// On Windows, removing a file fails with sharing violation if ANY handle is still open.
	// Verifying os.Remove succeeds proves stopLocked() genuinely closed outFile immediately!
	oldBytes, err := os.ReadFile(oldRawPath)
	if err != nil {
		t.Fatalf("read old raw log: %v", err)
	}
	if !strings.Contains(string(oldBytes), "old-before-stop") {
		t.Fatalf("old raw log missing pre-stop line: %q", string(oldBytes))
	}
	if err := os.Remove(oldRawPath); err != nil {
		t.Fatalf("old raw log file handle was leaked (still open after StopDeviceLogCapture): %v", err)
	}

	// Start session #2.
	start2 := svc.StartDeviceLogCapture("tcp", "", "127.0.0.1:5037", "DEV2", "")
	if !start2.OK {
		t.Fatalf("StartDeviceLogCapture #2 failed: %+v", start2.Error)
	}
	newRawPath := start2.Data.SourceFile
	<-newEmitted

	// Now let the stuck old stream #1 emit a stale line and exit.
	close(allowOldStaleEmit)
	select {
	case <-oldExited:
	case <-time.After(3 * time.Second):
		t.Fatal("old stream goroutine did not exit")
	}

	// Stop session #2 cleanly and inspect new log + in-memory lines.
	svc.StopDeviceLogCapture()
	newBytes, err := os.ReadFile(newRawPath)
	if err != nil {
		t.Fatalf("read new raw log: %v", err)
	}
	if !strings.Contains(string(newBytes), "new-session-line") {
		t.Fatalf("new raw log missing expected line: %q", string(newBytes))
	}
	if strings.Contains(string(newBytes), "old-stale-after-stop") {
		t.Fatalf("stale line from old session polluted new raw log: %q", string(newBytes))
	}

	svc.devLog.mu.Lock()
	for _, ln := range svc.devLog.lines {
		if strings.Contains(ln.Raw, "old-stale-after-stop") {
			svc.devLog.mu.Unlock()
			t.Fatalf("stale line from old session polluted in-memory lines: %q", ln.Raw)
		}
	}
	svc.devLog.mu.Unlock()
}
