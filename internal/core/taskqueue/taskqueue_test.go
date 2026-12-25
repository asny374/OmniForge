package taskqueue

import (
	"context"
	"sync"
	"testing"
	"time"

	"omniforge/internal/core/apperr"
	"omniforge/internal/core/applog"
)

func TestQueueLifecycleProgressCancelAndPanicSafety(t *testing.T) {
	logger, err := applog.New(applog.Config{
		LogDir:   t.TempDir(),
		MinLevel: applog.LevelDebug,
	})
	if err != nil {
		t.Fatal(err)
	}
	defer logger.Close()

	var evMu sync.Mutex
	var events []TaskSnapshot
	q := New(2, logger, func(snap TaskSnapshot) {
		evMu.Lock()
		events = append(events, snap)
		evMu.Unlock()
	})
	defer q.Shutdown()

	// 1. Successful task with progress updates
	doneCh := make(chan struct{})
	id1, err := q.Submit("selfcheck", "核心任务自检", func(ctx context.Context, rep Reporter) (any, error) {
		defer close(doneCh)
		rep.Report(35, "读取头部")
		rep.Report(80, "校验哈希")
		return map[string]string{"ok": "true"}, nil
	})
	if err != nil {
		t.Fatalf("Submit failed: %v", err)
	}
	<-doneCh
	waitForTerminal(t, q, id1)

	snap1, ok := q.Get(id1)
	if !ok || snap1.Status != StatusSucceeded || snap1.Percent != 100 {
		t.Fatalf("expected succeeded task at 100%%, got %+v", snap1)
	}

	// 2. Panicking task must NOT crash process and must produce OF-9002 without leaking stack in PublicError
	id2, err := q.Submit("fault", "异常恢复测试", func(ctx context.Context, rep Reporter) (any, error) {
		panic("simulated nil pointer dereference")
	})
	if err != nil {
		t.Fatal(err)
	}
	waitForTerminal(t, q, id2)
	snap2, _ := q.Get(id2)
	if snap2.Status != StatusFailed || snap2.PublicError == nil || snap2.PublicError.Code != apperr.CodeTaskPanicked {
		t.Fatalf("expected OF-9002 failed task, got %+v", snap2)
	}

	// 3. Cancellable task
	started := make(chan struct{})
	id3, err := q.Submit("long", "可取消长任务", func(ctx context.Context, rep Reporter) (any, error) {
		close(started)
		<-ctx.Done()
		return nil, ctx.Err()
	})
	if err != nil {
		t.Fatal(err)
	}
	<-started
	if err := q.Cancel(id3); err != nil {
		t.Fatalf("Cancel failed: %v", err)
	}
	waitForTerminal(t, q, id3)
	snap3, _ := q.Get(id3)
	if snap3.Status != StatusCancelled {
		t.Fatalf("expected cancelled status, got %+v", snap3)
	}

	evMu.Lock()
	evCount := len(events)
	evMu.Unlock()
	if evCount < 5 {
		t.Fatalf("expected multiple lifecycle/progress events, got %d", evCount)
	}
}

func waitForTerminal(t *testing.T, q *Queue, id string) {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		snap, ok := q.Get(id)
		if ok && (snap.Status == StatusSucceeded || snap.Status == StatusFailed || snap.Status == StatusCancelled) {
			return
		}
		time.Sleep(15 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for task %s to finish", id)
}
