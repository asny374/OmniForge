package taskqueue

import (
	"context"
	"io"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"omniforge/internal/core/applog"
)

// syntheticZeroSeeker simulates a multi-GiB stream without allocating real disk/RAM space.
type syntheticZeroSeeker struct {
	total  int64
	offset int64
}

func (s *syntheticZeroSeeker) Read(p []byte) (int, error) {
	if s.offset >= s.total {
		return 0, io.EOF
	}
	rem := s.total - s.offset
	n := int64(len(p))
	if n > rem {
		n = rem
	}
	s.offset += n
	return int(n), nil
}

func (s *syntheticZeroSeeker) Seek(offset int64, whence int) (int64, error) {
	switch whence {
	case io.SeekStart:
		s.offset = offset
	case io.SeekCurrent:
		s.offset += offset
	case io.SeekEnd:
		s.offset = s.total + offset
	}
	if s.offset < 0 {
		s.offset = 0
	}
	if s.offset > s.total {
		s.offset = s.total
	}
	return s.offset, nil
}

func TestReq12LargeStream4GiBMonotonicProgressETAPeakRSSAndOffsetResume(t *testing.T) {
	const fourGiB int64 = 4 << 30

	// 1. Verify 10-second sliding window throughput & ETA over a simulated 4 GiB stream
	tracker := NewSlidingThroughputTracker(10 * time.Second)
	simNow := time.Date(2027, 1, 2, 12, 0, 0, 0, time.UTC)
	tracker.nowFn = func() time.Time { return simNow }

	var prevPct float64 = -1
	sawPositiveETA := false
	for step := int64(0); step <= 16; step++ {
		processed := (fourGiB / 16) * step // 256 MiB per second -> 16 seconds total
		pct, bps, eta, rss := tracker.Record(processed, fourGiB)
		if pct < prevPct {
			t.Fatalf("progress not monotonic: %.2f < %.2f", pct, prevPct)
		}
		prevPct = pct
		if step > 0 && step < 16 {
			if bps <= 0 {
				t.Fatalf("step %d: expected positive throughput, got %.2f", step, bps)
			}
			if eta <= 0 {
				t.Fatalf("step %d: expected positive ETA, got %.2f", step, eta)
			}
			sawPositiveETA = true
		}
		if rss == 0 {
			t.Fatalf("expected non-zero PeakRSSBytes")
		}
		simNow = simNow.Add(1 * time.Second)
	}
	if !sawPositiveETA || prevPct != 100 {
		t.Fatalf("expected monotonic 0..100 with positive ETA, prevPct=%.2f sawETA=%v", prevPct, sawPositiveETA)
	}

	// 2. Verify live Queue execution logs peak RSS + elapsed time AND CopyStreamResumable resumes from offset
	logDir := filepath.Join(t.TempDir(), "logs")
	logger, err := applog.New(applog.Config{
		LogDir:   logDir,
		MinLevel: applog.LevelInfo,
	})
	if err != nil {
		t.Fatalf("applog.New failed: %v", err)
	}
	defer logger.Close()

	var mu sync.Mutex
	var snapshots []TaskSnapshot
	q := New(1, logger, func(s TaskSnapshot) {
		mu.Lock()
		snapshots = append(snapshots, s)
		mu.Unlock()
	})
	defer q.Shutdown()

	// Part A: Interrupt mid-stream (at 1 GiB) and capture checkpoint offset
	var savedOffset int64
	ctxCancel, cancel := context.WithCancel(context.Background())
	srcA := &syntheticZeroSeeker{total: fourGiB}
	n1, err1 := CopyStreamResumable(ctxCancel, srcA, io.Discard, fourGiB, 0, "校验 4 GiB 镜像", nil, 256<<20, func(off int64) {
		savedOffset = off
		if off >= 1<<30 {
			cancel()
		}
	})
	if err1 == nil || savedOffset < 1<<30 || n1 < 1<<30 {
		t.Fatalf("expected cancellation after 1 GiB with savedOffset>=1GiB, got n=%d saved=%d err=%v", n1, savedOffset, err1)
	}

	// Part B: Resume inside real Queue task from savedOffset -> finishes at 4 GiB with peak RSS logged!
	done := make(chan struct{})
	var resumedBytes int64
	_, err = q.SubmitWithHooks("large_verify", "4 GiB 流式校验续做", func(ctx context.Context, rep Reporter) (any, error) {
		srcB := &syntheticZeroSeeker{total: fourGiB}
		var runErr error
		resumedBytes, runErr = CopyStreamResumable(ctx, srcB, io.Discard, fourGiB, savedOffset, "续做 4 GiB 流式校验", rep, 512<<20, nil)
		return resumedBytes, runErr
	}, SubmitHooks{
		OnDone: func(string, Status) { close(done) },
	})
	if err != nil {
		t.Fatalf("SubmitWithHooks failed: %v", err)
	}
	<-done

	if resumedBytes != fourGiB {
		t.Fatalf("expected resumed stream to finish at 4 GiB, got %d", resumedBytes)
	}

	entries, err := logger.Query(applog.Filter{Limit: 100})
	if err != nil {
		t.Fatalf("logger.Query failed: %v", err)
	}
	foundPeakRSSLog := false
	for _, e := range entries {
		if strings.Contains(e.Detail, "peak_rss_mb=") && strings.Contains(e.Detail, "elapsed_ms=") {
			foundPeakRSSLog = true
			break
		}
	}
	if !foundPeakRSSLog {
		t.Fatalf("expected completion log entry with peak_rss_mb and elapsed_ms, entries=%d", len(entries))
	}
}
