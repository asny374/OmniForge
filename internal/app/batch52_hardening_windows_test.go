package app

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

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
