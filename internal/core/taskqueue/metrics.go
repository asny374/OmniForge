package taskqueue

import (
	"context"
	"io"
	"runtime"
	"sync"
	"time"
)

// LargeTaskThresholdBytes is the 1 GiB threshold for full throughput/ETA observability (REQ-12).
const LargeTaskThresholdBytes int64 = 1 << 30

// ByteProgressReporter extends Reporter with byte-level throughput, ETA, and peak RSS metrics (REQ-12).
type ByteProgressReporter interface {
	Reporter
	ReportBytes(processedBytes, totalBytes int64, stageText string)
}

type throughputSample struct {
	at    time.Time
	bytes int64
}

// SlidingThroughputTracker computes instantaneous throughput (bytes/sec) and ETA over a
// sliding time window (default 10s) and tracks peak memory footprint with throttled sampling (REQ-12).
type SlidingThroughputTracker struct {
	mu           sync.Mutex
	window       time.Duration
	nowFn        func() time.Time
	samples      []throughputSample
	head         int
	peakRSSBytes uint64
	lastRSSAt    time.Time
	rssInterval  time.Duration
}

// NewSlidingThroughputTracker constructs a 10-second sliding window throughput & ETA tracker.
func NewSlidingThroughputTracker(window time.Duration) *SlidingThroughputTracker {
	if window <= 0 {
		window = 10 * time.Second
	}
	return &SlidingThroughputTracker{
		window:      window,
		nowFn:       time.Now,
		rssInterval: 500 * time.Millisecond,
	}
}

// Record records cumulative processedBytes against totalBytes and returns monotonic percent,
// instantaneous bytes/sec over the sliding window, ETA in seconds, and peak RSS bytes.
func (t *SlidingThroughputTracker) Record(processedBytes, totalBytes int64) (percent float64, bytesPerSec float64, etaSeconds float64, peakRSS uint64) {
	t.mu.Lock()
	defer t.mu.Unlock()

	now := t.nowFn()
	if processedBytes < 0 {
		processedBytes = 0
	}
	if totalBytes > 0 && processedBytes > totalBytes {
		processedBytes = totalBytes
	}

	// Coalesce rapid updates within 50ms into the latest bucket so high-speed NVMe streams
	// stay O(1) memory instead of appending thousands of samples per second.
	activeLen := len(t.samples) - t.head
	if activeLen > 0 && now.Sub(t.samples[len(t.samples)-1].at) < 50*time.Millisecond {
		t.samples[len(t.samples)-1] = throughputSample{at: now, bytes: processedBytes}
	} else {
		t.samples = append(t.samples, throughputSample{at: now, bytes: processedBytes})
	}

	cutoff := now.Add(-t.window)
	for t.head < len(t.samples)-1 && t.samples[t.head].at.Before(cutoff) {
		t.head++
	}
	if t.head > 64 && t.head*2 >= len(t.samples) {
		n := copy(t.samples, t.samples[t.head:])
		t.samples = t.samples[:n]
		t.head = 0
	}

	if len(t.samples)-t.head >= 2 {
		first := t.samples[t.head]
		last := t.samples[len(t.samples)-1]
		dt := last.at.Sub(first.at).Seconds()
		db := last.bytes - first.bytes
		if dt > 0 && db > 0 {
			bytesPerSec = float64(db) / dt
		}
	}

	if totalBytes > 0 {
		percent = (float64(processedBytes) / float64(totalBytes)) * 100
		if percent < 0 {
			percent = 0
		}
		if percent > 100 {
			percent = 100
		}
		rem := totalBytes - processedBytes
		if rem > 0 && bytesPerSec > 0 {
			etaSeconds = float64(rem) / bytesPerSec
		}
	}

	// Throttle runtime.ReadMemStats (STW) to at most once every rssInterval (500ms).
	if t.lastRSSAt.IsZero() || now.Sub(t.lastRSSAt) >= t.rssInterval {
		rss := sampleProcessRSSBytes()
		if rss > t.peakRSSBytes {
			t.peakRSSBytes = rss
		}
		t.lastRSSAt = now
	}
	return percent, bytesPerSec, etaSeconds, t.peakRSSBytes
}

// PeakRSSBytes returns the highest sampled process memory footprint.
func (t *SlidingThroughputTracker) PeakRSSBytes() uint64 {
	t.mu.Lock()
	defer t.mu.Unlock()
	rss := sampleProcessRSSBytes()
	if rss > t.peakRSSBytes {
		t.peakRSSBytes = rss
	}
	return t.peakRSSBytes
}

func sampleProcessRSSBytes() uint64 {
	var ms runtime.MemStats
	runtime.ReadMemStats(&ms)
	if ms.Sys > ms.HeapInuse {
		return ms.Sys
	}
	return ms.HeapInuse
}

// CopyStreamResumable streams from r to w starting at resumeOffset (seeking both r and w when
// they implement io.Seeker), reporting monotonic progress + 10s sliding-window throughput/ETA
// and invoking onOffset whenever checkpointGranularity bytes are processed (REQ-12).
func CopyStreamResumable(
	ctx context.Context,
	r io.Reader,
	w io.Writer,
	totalBytes int64,
	resumeOffset int64,
	stageText string,
	rep Reporter,
	checkpointGranularity int64,
	onOffset func(offset int64),
) (int64, error) {
	if resumeOffset < 0 {
		resumeOffset = 0
	}
	if resumeOffset > 0 {
		if rs, ok := r.(io.ReadSeeker); ok {
			if _, err := rs.Seek(resumeOffset, io.SeekStart); err != nil {
				return resumeOffset, err
			}
		}
		if ws, ok := w.(io.WriteSeeker); ok {
			if _, err := ws.Seek(resumeOffset, io.SeekStart); err != nil {
				return resumeOffset, err
			}
		}
	}
	if checkpointGranularity <= 0 {
		checkpointGranularity = 16 << 20 // 16 MiB default checkpoint cadence
	}

	buf := make([]byte, 1<<20) // 1 MiB streaming buffer
	processed := resumeOffset
	lastCheckpointAt := processed
	bRep, hasByteRep := rep.(ByteProgressReporter)

	if hasByteRep {
		bRep.ReportBytes(processed, totalBytes, stageText)
	} else if rep != nil && totalBytes > 0 {
		rep.Report(float64(processed)/float64(totalBytes)*100, stageText)
	}

	for {
		if err := ctx.Err(); err != nil {
			if onOffset != nil && processed > lastCheckpointAt {
				onOffset(processed)
			}
			return processed, err
		}
		n, rErr := r.Read(buf)
		if n > 0 {
			if w != nil {
				nw, wErr := w.Write(buf[:n])
				if nw > 0 {
					processed += int64(nw)
				}
				if wErr != nil {
					if onOffset != nil && processed > lastCheckpointAt {
						onOffset(processed)
					}
					return processed, wErr
				}
			} else {
				processed += int64(n)
			}
			if hasByteRep {
				bRep.ReportBytes(processed, totalBytes, stageText)
			} else if rep != nil && totalBytes > 0 {
				rep.Report(float64(processed)/float64(totalBytes)*100, stageText)
			}
			if onOffset != nil && processed-lastCheckpointAt >= checkpointGranularity {
				onOffset(processed)
				lastCheckpointAt = processed
			}
		}
		if rErr == io.EOF {
			if onOffset != nil && processed != lastCheckpointAt {
				onOffset(processed)
			}
			return processed, nil
		}
		if rErr != nil {
			if onOffset != nil && processed > lastCheckpointAt {
				onOffset(processed)
			}
			return processed, rErr
		}
	}
}
