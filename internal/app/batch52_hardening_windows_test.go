package app

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"omniforge/internal/core/apperr"
	"omniforge/internal/core/applog"
	"omniforge/internal/core/imgengine"
	"omniforge/internal/core/taskqueue"
)

func TestBatch52UpdateSettingsRollsBackOnInvalidLogDir(t *testing.T) {
	dataRoot := filepath.Join(t.TempDir(), "设置 回滚")
	svc, err := NewService(dataRoot)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	defer func() {
		if svc != nil {
			svc.Shutdown(ctx)
		}
	}()

	orig := svc.settingsMgr.Get()
	// Create a regular file to act as an unwritable LogDir target.
	blocker := filepath.Join(dataRoot, "not_a_dir.txt")
	if err := os.WriteFile(blocker, []byte("file"), 0o644); err != nil {
		t.Fatal(err)
	}
	bad := orig
	bad.Logging.LogDir = blocker
	resp := svc.UpdateSettings(bad)
	if resp.OK {
		t.Fatalf("expected UpdateSettings to fail for file-occupied LogDir")
	}
	if got := svc.settingsMgr.Get().Logging.LogDir; got != orig.Logging.LogDir {
		t.Fatalf("in-memory LogDir was not rolled back: got %q, want %q", got, orig.Logging.LogDir)
	}

	// Verify restarting NewService succeeds cleanly (settings.yaml was rolled back too).
	svc.Shutdown(ctx)
	svc = nil
	restarted, err := NewService(dataRoot)
	if err != nil {
		t.Fatalf("NewService failed after failed LogDir update (settings.yaml bricked): %v", err)
	}
	restarted.Shutdown(ctx)
}

func TestBatch52ConcurrentSelfChecksSucceed(t *testing.T) {
	dataRoot := filepath.Join(t.TempDir(), "并发 自检")
	svc, err := NewService(dataRoot)
	if err != nil {
		t.Fatal(err)
	}
	defer svc.Shutdown(context.Background())

	q1 := svc.RunFoundationSelfCheck()
	q2 := svc.RunFoundationSelfCheck()
	if !q1.OK || !q2.OK {
		t.Fatalf("failed to queue concurrent self-checks: %+v / %+v", q1.Error, q2.Error)
	}
	wait := func(id string) taskqueue.TaskSnapshot {
		deadline := time.Now().Add(15 * time.Second)
		for time.Now().Before(deadline) {
			snap, _ := svc.queue.Get(id)
			if snap.Status == taskqueue.StatusSucceeded || snap.Status == taskqueue.StatusFailed {
				return snap
			}
			time.Sleep(20 * time.Millisecond)
		}
		t.Fatalf("timeout waiting for self-check %s", id)
		return taskqueue.TaskSnapshot{}
	}
	s1, s2 := wait(q1.Data), wait(q2.Data)
	if s1.Status != taskqueue.StatusSucceeded || s2.Status != taskqueue.StatusSucceeded {
		t.Fatalf("concurrent self-checks failed: s1=%+v s2=%+v", s1.PublicError, s2.PublicError)
	}
}

func TestBatch52LoggerWarnFieldOrderOnForcedExport(t *testing.T) {
	dataRoot := filepath.Join(t.TempDir(), "告警 字段 顺序")
	outputRoot := filepath.Join(t.TempDir(), "工程 目录")
	source := makePartitionTestImage(t)
	ctx := context.Background()

	svc, err := NewService(dataRoot)
	if err != nil {
		t.Fatal(err)
	}
	defer svc.Shutdown(ctx)

	unpackTask := partitionTestTask(t, svc, svc.UnpackPartitionTo(source, outputRoot))
	unpacked, ok := unpackTask.ResultData.(imgengine.UnpackResult)
	if unpackTask.Status != taskqueue.StatusSucceeded || !ok {
		t.Fatalf("unpack failed: %+v", unpackTask.PublicError)
	}
	if err := os.WriteFile(filepath.Join(unpacked.WorkTreeDir, "warn_test.prop"), []byte("ro.w=1\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if res := svc.ApplyPartitionPrecheckFixes(unpacked.WorkTreeDir, false, true, false); !res.OK {
		t.Fatalf("apply P3 failed: %+v", res.Error)
	}
	forced := partitionTestTask(t, svc, svc.RepackExt4WithPrecheck(unpacked.WorkTreeDir, true))
	if forced.Status != taskqueue.StatusSucceeded {
		t.Fatalf("forced export failed: %+v", forced.PublicError)
	}

	entries, err := svc.logger.Query(applog.Filter{MinLevel: applog.LevelWarn, Tag: "precheck"})
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, e := range entries {
		if e.ErrorCode == apperr.CodePrecheckBlocked && strings.Contains(e.Message, "强制导出") && strings.Contains(e.Detail, "skipped=") {
			found = true
			break
		}
	}
	if !found {
		t.Fatalf("expected properly ordered WARN entry (code=OF-4001, msg contains 强制导出, detail contains skipped=), got %+v", entries)
	}
}
