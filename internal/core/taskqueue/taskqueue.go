// Package taskqueue implements the asynchronous task execution engine and progress event dispatcher
// required by Spec Global Hard Constraint #4 and Section 2.
//
// Core library constraint: zero GUI/Wails dependency. Events are emitted through a plain Go callback.
package taskqueue

import (
	"context"
	"errors"
	"fmt"
	"runtime"
	"runtime/debug"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"omniforge/internal/core/apperr"
	"omniforge/internal/core/applog"
)

// Status represents the lifecycle state of an asynchronous task.
type Status string

const (
	StatusQueued    Status = "queued"
	StatusRunning   Status = "running"
	StatusSucceeded Status = "succeeded"
	StatusFailed    Status = "failed"
	StatusCancelled Status = "cancelled"
)

// TaskSnapshot is the immutable, JSON-serializable view of a task emitted to UI/listeners.
type TaskSnapshot struct {
	ID          string              `json:"id"`
	Kind        string              `json:"kind"`
	Title       string              `json:"title"`
	Status      Status              `json:"status"`
	Percent     float64             `json:"percent"` // 0..100
	StageText   string              `json:"stageText"`
	CreatedAt   string              `json:"createdAt"`
	StartedAt   string              `json:"startedAt,omitempty"`
	FinishedAt     string              `json:"finishedAt,omitempty"`
	ElapsedMs      int64               `json:"elapsedMs"`
	ProcessedBytes int64               `json:"processedBytes,omitempty"`
	TotalBytes     int64               `json:"totalBytes,omitempty"`
	BytesPerSec    float64             `json:"bytesPerSec,omitempty"`
	ETASeconds     float64             `json:"etaSeconds,omitempty"`
	PeakRSSBytes   uint64              `json:"peakRssBytes,omitempty"`
	ResultData     any                 `json:"resultData,omitempty"`
	PublicError    *apperr.PublicError `json:"error,omitempty"`
}

// Reporter allows a running TaskFunc to report incremental progress without blocking.
type Reporter interface {
	Report(percent float64, stageText string)
}

// TaskFunc is the unit of work executed by a background worker.
type TaskFunc func(ctx context.Context, rep Reporter) (any, error)

// EventSink receives task state/progress updates.
type EventSink func(snapshot TaskSnapshot)

// SubmitHooks provides optional lifecycle callbacks around task enqueue and terminal completion.
// OnBeforeEnqueue runs synchronously BEFORE the task is visible to workers, allowing callers to
// register taskID without any race against fast-finishing workers.
// OnDone runs at most once when an accepted task reaches any terminal state (succeeded, failed,
// cancelled while running, cancelled while queued, or dropped on Shutdown). It is NOT called if
// SubmitWithHooks itself returns an enqueue error.
type SubmitHooks struct {
	OnBeforeEnqueue func(taskID string)
	OnDone          func(taskID string, status Status)
}

type managedTask struct {
	mu              sync.Mutex
	snap            TaskSnapshot
	startedAt       time.Time
	cancel          context.CancelFunc
	fn              TaskFunc
	onDone          func(taskID string, status Status)
	doneFired       bool
	eventSeq        uint64
	emitMu          sync.Mutex
	lastEmitSeq     uint64
	terminalEmitted bool
}

func (mt *managedTask) fireDone(status Status) {
	mt.mu.Lock()
	if mt.doneFired || mt.onDone == nil {
		mt.mu.Unlock()
		return
	}
	mt.doneFired = true
	cb := mt.onDone
	id := mt.snap.ID
	mt.mu.Unlock()
	cb(id, status)
}

func isTerminalStatus(s Status) bool {
	return s == StatusSucceeded || s == StatusFailed || s == StatusCancelled
}

func (mt *managedTask) snapshot() TaskSnapshot {
	mt.mu.Lock()
	defer mt.mu.Unlock()
	if mt.snap.Status == StatusRunning && !mt.startedAt.IsZero() {
		s := mt.snap
		s.ElapsedMs = time.Since(mt.startedAt).Milliseconds()
		return s
	}
	return mt.snap
}

type taskReporter struct {
	q            *Queue
	mt           *managedTask
	tracker      *SlidingThroughputTracker
	lastLogStage string
	lastLogPct   int
	lastEmitAt   time.Time
}

func (r *taskReporter) ReportBytes(processedBytes, totalBytes int64, stageText string) {
	if r.tracker == nil {
		r.tracker = NewSlidingThroughputTracker(10 * time.Second)
	}
	pct, bps, eta, peakRSS := r.tracker.Record(processedBytes, totalBytes)
	r.mt.mu.Lock()
	if r.mt.snap.Status == StatusRunning {
		r.mt.snap.ProcessedBytes = processedBytes
		r.mt.snap.TotalBytes = totalBytes
		r.mt.snap.BytesPerSec = bps
		r.mt.snap.ETASeconds = eta
		if peakRSS > r.mt.snap.PeakRSSBytes {
			r.mt.snap.PeakRSSBytes = peakRSS
		}
	}
	r.mt.mu.Unlock()
	r.Report(pct, stageText)
}

func (r *taskReporter) Report(percent float64, stageText string) {
	if percent < 0 {
		percent = 0
	}
	if percent > 100 {
		percent = 100
	}
	now := time.Now()
	r.mt.mu.Lock()
	if r.mt.snap.Status != StatusRunning {
		r.mt.mu.Unlock()
		return
	}
	r.mt.snap.Percent = percent
	trimmedStage := strings.TrimSpace(stageText)
	if trimmedStage != "" {
		r.mt.snap.StageText = trimmedStage
	}
	if !r.mt.startedAt.IsZero() {
		r.mt.snap.ElapsedMs = now.Sub(r.mt.startedAt).Milliseconds()
	}
	stageChanged := trimmedStage != "" && trimmedStage != r.lastLogStage
	pctBucket := int(percent) / 25
	pctMilestone := pctBucket > r.lastLogPct && pctBucket > 0 && pctBucket < 4
	if stageChanged {
		r.lastLogStage = trimmedStage
	}
	if pctBucket > r.lastLogPct {
		r.lastLogPct = pctBucket
	}
	shouldEmit := stageChanged || percent <= 0 || percent >= 100 || r.lastEmitAt.IsZero() || now.Sub(r.lastEmitAt) >= 100*time.Millisecond
	var seq uint64
	if shouldEmit {
		r.lastEmitAt = now
		r.mt.eventSeq++
		seq = r.mt.eventSeq
	}
	snap := r.mt.snap
	r.mt.mu.Unlock()

	if r.q.logger != nil && (stageChanged || pctMilestone) {
		r.q.logger.Info(
			"taskqueue",
			fmt.Sprintf("[%s] %.0f%% · %s", snap.ID, snap.Percent, snap.StageText),
			fmt.Sprintf("kind=%s title=%q elapsed_ms=%d", snap.Kind, snap.Title, snap.ElapsedMs),
		)
	}

	if shouldEmit {
		r.q.emitTask(r.mt, seq, snap)
	}
}

// Queue manages background worker goroutines and task lifecycles.
type Queue struct {
	logger *applog.Logger
	sink   EventSink

	seq             uint64
	mu              sync.RWMutex
	order           []string
	tasks           map[string]*managedTask
	inFlightSubmits map[string]struct{}
	pendingCancels  map[string]struct{}

	workCh chan *managedTask
	stopCh chan struct{}
	wg     sync.WaitGroup
	closed bool
}

// New creates and starts an asynchronous task queue with workerCount concurrent workers.
func New(workerCount int, logger *applog.Logger, sink EventSink) *Queue {
	if workerCount <= 0 {
		workerCount = 2
	}
	q := &Queue{
		logger:          logger,
		sink:            sink,
		tasks:           make(map[string]*managedTask),
		inFlightSubmits: make(map[string]struct{}),
		pendingCancels:  make(map[string]struct{}),
		workCh:          make(chan *managedTask, 256),
		stopCh:          make(chan struct{}),
	}
	for i := 0; i < workerCount; i++ {
		q.wg.Add(1)
		go q.workerLoop()
	}
	return q
}

// SetEventSink sets or updates the event listener callback safely.
func (q *Queue) SetEventSink(sink EventSink) {
	q.mu.Lock()
	q.sink = sink
	q.mu.Unlock()
}

// Submit enqueues a task immediately and returns its generated TaskID without blocking the caller.
func (q *Queue) Submit(kind, title string, fn TaskFunc) (string, error) {
	return q.SubmitWithHooks(kind, title, fn, SubmitHooks{})
}

// SubmitWithHooks enqueues a task with pre-enqueue and guaranteed terminal cleanup callbacks.
func (q *Queue) SubmitWithHooks(kind, title string, fn TaskFunc, hooks SubmitHooks) (string, error) {
	if fn == nil {
		return "", apperr.New(apperr.CodeInternalError, "任务执行函数不能为空。", "nil TaskFunc")
	}

	idNum := atomic.AddUint64(&q.seq, 1)
	taskID := fmt.Sprintf("task-%04d", idNum)
	nowStr := time.Now().Format("2006-01-02T15:04:05.000-07:00")

	baseCtx, cancel := context.WithCancel(context.Background())
	ctx := applog.WithTaskID(baseCtx, taskID)
	mt := &managedTask{
		snap: TaskSnapshot{
			ID:        taskID,
			Kind:      kind,
			Title:     title,
			Status:    StatusQueued,
			Percent:   0,
			StageText: "等待执行",
			CreatedAt: nowStr,
		},
		cancel:   cancel,
		onDone:   hooks.OnDone,
		eventSeq: 1,
		fn: func(_ context.Context, rep Reporter) (any, error) {
			return fn(ctx, rep)
		},
	}
	queuedSnap := mt.snap

	// Register taskID as in-flight before OnBeforeEnqueue so a Cancel(taskID) arriving
	// between OnBeforeEnqueue and enqueue lock acquisition is persisted in pendingCancels.
	q.mu.Lock()
	if q.closed {
		q.mu.Unlock()
		cancel()
		return "", apperr.New(apperr.CodeInternalError, "任务队列已关闭，无法提交新任务。", "queue closed")
	}
	q.inFlightSubmits[taskID] = struct{}{}
	q.mu.Unlock()

	if hooks.OnBeforeEnqueue != nil {
		hooks.OnBeforeEnqueue(taskID)
	}

	q.mu.Lock()
	delete(q.inFlightSubmits, taskID)
	_, preCancelled := q.pendingCancels[taskID]
	delete(q.pendingCancels, taskID)
	if q.closed {
		q.mu.Unlock()
		cancel()
		return "", apperr.New(apperr.CodeInternalError, "任务队列已关闭，无法提交新任务。", "queue closed")
	}
	if preCancelled {
		mt.mu.Lock()
		mt.snap.Status = StatusCancelled
		mt.snap.StageText = "已取消"
		mt.snap.FinishedAt = time.Now().Format("2006-01-02T15:04:05.000-07:00")
		pub := apperr.New(apperr.CodeTaskCancelled, "任务已由用户取消。", fmt.Sprintf("taskID=%s", taskID)).Public()
		mt.snap.PublicError = &pub
		mt.eventSeq++
		cancelSeq := mt.eventSeq
		cancelSnap := mt.snap
		mt.mu.Unlock()
		q.order = append(q.order, taskID)
		q.tasks[taskID] = mt
		q.mu.Unlock()
		cancel()
		if q.logger != nil {
			q.logger.Info("taskqueue", fmt.Sprintf("任务在入队前已被取消: %s (%s)", cancelSnap.Title, cancelSnap.ID), "")
		}
		mt.fireDone(StatusCancelled)
		q.emitTask(mt, cancelSeq, cancelSnap)
		return taskID, nil
	}
	q.order = append(q.order, taskID)
	q.tasks[taskID] = mt
	select {
	case q.workCh <- mt:
		q.mu.Unlock()
	default:
		delete(q.tasks, taskID)
		q.order = q.order[:len(q.order)-1]
		q.mu.Unlock()
		cancel()
		return "", apperr.New(apperr.CodeInternalError, "后台任务队列已满，请稍后再试。", "workCh capacity exceeded")
	}

	if q.logger != nil {
		q.logger.Info("taskqueue", fmt.Sprintf("任务已入队: %s (%s)", title, taskID), fmt.Sprintf("kind=%s", kind))
	}
	q.emitTask(mt, 1, queuedSnap)
	return taskID, nil
}

// Cancel requests cancellation of a queued, in-flight-submit, or running task.
func (q *Queue) Cancel(taskID string) error {
	q.mu.Lock()
	mt, ok := q.tasks[taskID]
	if !ok {
		if _, submitting := q.inFlightSubmits[taskID]; submitting {
			q.pendingCancels[taskID] = struct{}{}
			q.mu.Unlock()
			return nil
		}
		q.mu.Unlock()
		return apperr.New(apperr.CodeInvalidPath, "未找到指定的后台任务。", fmt.Sprintf("taskID=%s", taskID))
	}
	q.mu.Unlock()

	mt.mu.Lock()
	status := mt.snap.Status
	cancelFn := mt.cancel
	var cancelSeq uint64
	if status == StatusQueued {
		mt.snap.Status = StatusCancelled
		mt.snap.StageText = "已取消"
		mt.snap.FinishedAt = time.Now().Format("2006-01-02T15:04:05.000-07:00")
		pub := apperr.New(apperr.CodeTaskCancelled, "任务已由用户取消。", fmt.Sprintf("taskID=%s", taskID)).Public()
		mt.snap.PublicError = &pub
		mt.eventSeq++
		cancelSeq = mt.eventSeq
	}
	snap := mt.snap
	mt.mu.Unlock()

	if cancelFn != nil {
		cancelFn()
	}
	if status == StatusQueued {
		if q.logger != nil {
			q.logger.Info("taskqueue", fmt.Sprintf("排队中的任务已取消: %s (%s)", snap.Title, snap.ID), "")
		}
		mt.fireDone(StatusCancelled)
		q.emitTask(mt, cancelSeq, snap)
	}
	return nil
}

// Get returns a snapshot of a single task by ID.
func (q *Queue) Get(taskID string) (TaskSnapshot, bool) {
	q.mu.RLock()
	mt, ok := q.tasks[taskID]
	q.mu.RUnlock()
	if !ok {
		return TaskSnapshot{}, false
	}
	return mt.snapshot(), true
}

// List returns snapshots of all tasks (newest first).
func (q *Queue) List() []TaskSnapshot {
	q.mu.RLock()
	ids := make([]string, len(q.order))
	copy(ids, q.order)
	out := make([]TaskSnapshot, 0, len(ids))
	for i := len(ids) - 1; i >= 0; i-- {
		if mt, ok := q.tasks[ids[i]]; ok {
			out = append(out, mt.snapshot())
		}
	}
	q.mu.RUnlock()
	return out
}

// ClearCompleted removes finished tasks while retaining any active task.
func (q *Queue) ClearCompleted() {
	q.mu.Lock()
	defer q.mu.Unlock()
	remaining := q.order[:0]
	for _, id := range q.order {
		switch q.tasks[id].snapshot().Status {
		case StatusQueued, StatusRunning:
			remaining = append(remaining, id)
		default:
			delete(q.tasks, id)
		}
	}
	q.order = remaining
}

// Shutdown stops accepting new tasks, cancels active ones, and waits for workers to exit.
func (q *Queue) Shutdown() {
	q.mu.Lock()
	if q.closed {
		q.mu.Unlock()
		return
	}
	q.closed = true
	close(q.stopCh)

	cancels := make([]context.CancelFunc, 0, len(q.tasks))
	for _, mt := range q.tasks {
		mt.mu.Lock()
		if mt.cancel != nil {
			cancels = append(cancels, mt.cancel)
		}
		mt.mu.Unlock()
	}
	q.mu.Unlock()

	for _, c := range cancels {
		c()
	}

	q.wg.Wait()

	// Fire terminal cleanup for any queued tasks that never started before Shutdown.
	q.mu.RLock()
	remaining := make([]*managedTask, 0, len(q.tasks))
	for _, mt := range q.tasks {
		remaining = append(remaining, mt)
	}
	q.mu.RUnlock()
	for _, mt := range remaining {
		mt.mu.Lock()
		wasQueued := mt.snap.Status == StatusQueued
		if wasQueued {
			mt.snap.Status = StatusCancelled
			mt.snap.StageText = "已取消"
			mt.snap.FinishedAt = time.Now().Format("2006-01-02T15:04:05.000-07:00")
		}
		mt.mu.Unlock()
		if wasQueued {
			mt.fireDone(StatusCancelled)
		}
	}
}

func (q *Queue) workerLoop() {
	defer q.wg.Done()
	for {
		select {
		case <-q.stopCh:
			return
		default:
		}
		select {
		case <-q.stopCh:
			return
		case mt := <-q.workCh:
			select {
			case <-q.stopCh:
				return
			default:
			}
			q.executeTask(mt)
		}
	}
}

func runtimeTelemetryLine() string {
	var ms runtime.MemStats
	runtime.ReadMemStats(&ms)
	return fmt.Sprintf("goroutines=%d heap_alloc_mb=%.1f heap_inuse_mb=%.1f sys_mb=%.1f gc_cycles=%d",
		runtime.NumGoroutine(),
		float64(ms.HeapAlloc)/(1024*1024),
		float64(ms.HeapInuse)/(1024*1024),
		float64(ms.Sys)/(1024*1024),
		ms.NumGC,
	)
}

func (q *Queue) executeTask(mt *managedTask) {
	mt.mu.Lock()
	if mt.snap.Status == StatusCancelled {
		mt.mu.Unlock()
		mt.fireDone(StatusCancelled)
		return
	}
	now := time.Now()
	mt.startedAt = now
	mt.snap.Status = StatusRunning
	mt.snap.StartedAt = now.Format("2006-01-02T15:04:05.000-07:00")
	mt.snap.StageText = "正在执行..."
	mt.eventSeq++
	startSeq := mt.eventSeq
	startSnap := mt.snap
	mt.mu.Unlock()

	unbind := applog.BindGoroutineTask(startSnap.ID)
	defer unbind()

	if q.logger != nil {
		q.logger.Info(
			"taskqueue",
			fmt.Sprintf("开始执行任务: %s (%s)", startSnap.Title, startSnap.ID),
			fmt.Sprintf("task_id=%s kind=%s created_at=%s started_at=%s\n%s", startSnap.ID, startSnap.Kind, startSnap.CreatedAt, startSnap.StartedAt, runtimeTelemetryLine()),
		)
	}
	q.emitTask(mt, startSeq, startSnap)

	rep := &taskReporter{q: q, mt: mt, tracker: NewSlidingThroughputTracker(10 * time.Second)}
	var result any
	var runErr error
	execCtx := applog.WithTaskID(context.Background(), startSnap.ID)

	func() {
		defer func() {
			if r := recover(); r != nil {
				stack := string(debug.Stack())
				pe := apperr.New(apperr.CodeTaskPanicked, "后台任务执行过程中发生未预期异常，详情已记录至程序运行日志。", fmt.Sprintf("panic=%v", r))
				pe.Stack = stack
				runErr = pe
			}
		}()
		result, runErr = mt.fn(execCtx, rep)
	}()

	finished := time.Now()
	elapsed := finished.Sub(now).Milliseconds()

	mt.mu.Lock()
	lastStage := mt.snap.StageText
	lastPct := mt.snap.Percent
	mt.snap.FinishedAt = finished.Format("2006-01-02T15:04:05.000-07:00")
	mt.snap.ElapsedMs = elapsed

	if runErr == nil {
		peakRSS := rep.tracker.PeakRSSBytes()
		if peakRSS > mt.snap.PeakRSSBytes {
			mt.snap.PeakRSSBytes = peakRSS
		}
		mt.snap.Status = StatusSucceeded
		mt.snap.Percent = 100
		mt.snap.StageText = "已完成"
		mt.snap.ResultData = result
		mt.eventSeq++
		finalSeq := mt.eventSeq
		finalSnap := mt.snap
		mt.mu.Unlock()

		if q.logger != nil {
			q.logger.Info(
				"taskqueue",
				fmt.Sprintf("任务完成: %s (%s, %d ms)", finalSnap.Title, finalSnap.ID, elapsed),
				fmt.Sprintf("task_id=%s kind=%s last_stage=%q elapsed_ms=%d peak_rss_mb=%.1f processed_bytes=%d finished_at=%s\n%s",
					finalSnap.ID, finalSnap.Kind, lastStage, elapsed, float64(finalSnap.PeakRSSBytes)/(1024*1024), finalSnap.ProcessedBytes, finalSnap.FinishedAt, runtimeTelemetryLine()),
			)
		}
		mt.fireDone(finalSnap.Status)
		q.emitTask(mt, finalSeq, finalSnap)
		return
	}

	if errors.Is(runErr, context.Canceled) {
		if peakRSS := rep.tracker.PeakRSSBytes(); peakRSS > mt.snap.PeakRSSBytes {
			mt.snap.PeakRSSBytes = peakRSS
		}
		ce := apperr.New(apperr.CodeTaskCancelled, "任务已取消。", fmt.Sprintf("taskID=%s", mt.snap.ID))
		pub := ce.Public()
		mt.snap.Status = StatusCancelled
		mt.snap.StageText = "已取消"
		if partial, ok := result.(interface{ CancellationReport() any }); ok {
			mt.snap.ResultData = partial.CancellationReport()
			mt.snap.StageText = "已取消，已保存部分结果"
		}
		mt.snap.PublicError = &pub
		mt.eventSeq++
		finalSeq := mt.eventSeq
		finalSnap := mt.snap
		mt.mu.Unlock()

		if q.logger != nil {
			q.logger.Warn(
				"taskqueue",
				apperr.CodeTaskCancelled,
				fmt.Sprintf("任务已取消: %s (%s, %d ms)", finalSnap.Title, finalSnap.ID, elapsed),
				fmt.Sprintf("task_id=%s kind=%s last_stage=%q progress=%.1f%% elapsed_ms=%d peak_rss_mb=%.1f", finalSnap.ID, finalSnap.Kind, lastStage, lastPct, elapsed, float64(finalSnap.PeakRSSBytes)/(1024*1024)),
			)
		}
		mt.fireDone(finalSnap.Status)
		q.emitTask(mt, finalSeq, finalSnap)
		return
	}

	if peakRSS := rep.tracker.PeakRSSBytes(); peakRSS > mt.snap.PeakRSSBytes {
		mt.snap.PeakRSSBytes = peakRSS
	}
	ae := apperr.AsError(runErr)
	pub := ae.Public()
	mt.snap.Status = StatusFailed
	mt.snap.StageText = "执行失败"
	mt.snap.PublicError = &pub
	mt.eventSeq++
	finalSeq := mt.eventSeq
	finalSnap := mt.snap
	mt.mu.Unlock()

	if q.logger != nil {
		q.logger.Error(
			"taskqueue",
			ae.Code,
			fmt.Sprintf("任务失败: %s (%s, %d ms) — %s", finalSnap.Title, finalSnap.ID, elapsed, ae.UserMessage),
			fmt.Sprintf("task_id=%s kind=%s last_stage=%q progress=%.1f%% elapsed_ms=%d\n%s", finalSnap.ID, finalSnap.Kind, lastStage, lastPct, elapsed, ae.LogSummary()),
		)
	}
	mt.fireDone(finalSnap.Status)
	q.emitTask(mt, finalSeq, finalSnap)
}

func (q *Queue) emitTask(mt *managedTask, seq uint64, snap TaskSnapshot) {
	mt.emitMu.Lock()
	defer mt.emitMu.Unlock()
	if mt.terminalEmitted || seq <= mt.lastEmitSeq {
		return
	}
	mt.lastEmitSeq = seq
	if isTerminalStatus(snap.Status) {
		mt.terminalEmitted = true
	}
	q.emit(snap)
}

func (q *Queue) emit(snap TaskSnapshot) {
	q.mu.RLock()
	sink := q.sink
	q.mu.RUnlock()
	if sink != nil {
		sink(snap)
	}
}
