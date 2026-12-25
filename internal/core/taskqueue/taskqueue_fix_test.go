package taskqueue

import (
	"context"
	"sync"
	"testing"
)

func TestTaskQueueSubmitAfterShutdownAndTerminalEventOrdering(t *testing.T) {
	var mu sync.Mutex
	seenTerminal := make(map[string]bool)
	outOfOrder := false

	q := New(2, nil, func(snap TaskSnapshot) {
		mu.Lock()
		defer mu.Unlock()
		if seenTerminal[snap.ID] {
			outOfOrder = true
		}
		if isTerminalStatus(snap.Status) {
			seenTerminal[snap.ID] = true
		}
	})

	// Run a task that fires concurrent progress reports right up to completion.
	for i := 0; i < 20; i++ {
		id, err := q.Submit("race", "concurrent progress", func(ctx context.Context, rep Reporter) (any, error) {
			var wg sync.WaitGroup
			for g := 0; g < 4; g++ {
				wg.Add(1)
				go func(n int) {
					defer wg.Done()
					for p := 0; p < 10; p++ {
						rep.Report(float64(p*10), "working")
					}
				}(g)
			}
			wg.Wait()
			return "done", nil
		})
		if err != nil {
			t.Fatalf("Submit %d failed: %v", i, err)
		}
		waitForTerminal(t, q, id)
	}

	q.Shutdown()

	mu.Lock()
	bad := outOfOrder
	mu.Unlock()
	if bad {
		t.Fatal("observed event delivered after terminal status")
	}

	if _, err := q.Submit("after", "should fail", func(ctx context.Context, rep Reporter) (any, error) {
		return nil, nil
	}); err == nil {
		t.Fatal("expected Submit after Shutdown to fail")
	}
}
