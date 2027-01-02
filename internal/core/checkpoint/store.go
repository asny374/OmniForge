// Package checkpoint implements Spec Section 5 & Section 9 resumable background task
// persistence ("断点续做"): every long-running job's progress and completed step artifacts
// are atomically flushed to disk so that after a cancellation, crash, or application restart,
// unfinished tasks can resume cleanly without re-running already completed steps.
//
// Zero GUI/Wails imports. All checkpoint files are human-readable JSON with schema_version.
package checkpoint

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"omniforge/internal/core/apperr"
)

const (
	SchemaVersion = 1

	StatusInProgress  = "in_progress"
	StatusInterrupted = "interrupted"
	StatusFailed      = "failed"
	StatusCompleted   = "completed"

	StepPending   = "pending"
	StepCompleted = "completed"
	StepFailed    = "failed"
	StepSkipped   = "skipped"

	KindPayloadExtract = "payload_extract"
	KindSchemeRun      = "scheme_run"
)

// StepRecord tracks one resumable unit of work (e.g., one payload partition or one pipeline step).
type StepRecord struct {
	Key          string `json:"key"`
	Label        string `json:"label"`
	Status       string `json:"status"` // pending | completed | failed | skipped
	OutputPath      string `json:"outputPath,omitempty"`
	SHA256          string `json:"sha256,omitempty"`
	BytesWritten    int64  `json:"bytesWritten,omitempty"`
	ProcessedOffset int64  `json:"processedOffset,omitempty"`
	ElapsedMs       int64  `json:"elapsedMs,omitempty"`
	CompletedAt  string `json:"completedAt,omitempty"`
	ErrorMessage string `json:"errorMessage,omitempty"`
}

// TaskCheckpoint is the persisted human-readable state of a resumable long-running task.
type TaskCheckpoint struct {
	SchemaVersion int            `json:"schemaVersion"`
	ID            string         `json:"id"`
	Kind          string         `json:"kind"` // payload_extract | scheme_run
	Title         string         `json:"title"`
	InputPath     string         `json:"inputPath"`
	OutputDir     string         `json:"outputDir"`
	Params        map[string]any `json:"params,omitempty"`
	Status        string         `json:"status"` // in_progress | interrupted | failed | completed
	Percent       float64        `json:"percent"`
	CompletedCnt  int            `json:"completedCount"`
	TotalCnt      int            `json:"totalCount"`
	ResumedTimes  int            `json:"resumedTimes"`
	LastError     string         `json:"lastError,omitempty"`
	CreatedAt     string         `json:"createdAt"`
	UpdatedAt     string         `json:"updatedAt"`
	CompletedAt   string         `json:"completedAt,omitempty"`
	Steps         []StepRecord   `json:"steps"`
}

// Store persists TaskCheckpoint files atomically under a managed directory (`OmniForge_Data/checkpoints`).
type Store struct {
	mu  sync.Mutex
	dir string
}

// NewStore creates a checkpoint store backed by dir.
func NewStore(dir string) *Store {
	return &Store{dir: filepath.Clean(dir)}
}

// Dir returns the store root directory.
func (s *Store) Dir() string { return s.dir }

func (s *Store) filePath(id string) (string, error) {
	id = strings.TrimSpace(id)
	if id == "" || strings.ContainsAny(id, `/\:*?"<>|..`) {
		return "", apperr.New(apperr.CodeInvalidPath, "检查点 ID 无效。", id)
	}
	return filepath.Join(s.dir, id+".json"), nil
}

func recalculateCounters(cp *TaskCheckpoint) {
	cp.TotalCnt = len(cp.Steps)
	done := 0
	for _, st := range cp.Steps {
		if st.Status == StepCompleted || st.Status == StepSkipped {
			done++
		}
	}
	cp.CompletedCnt = done
	if cp.TotalCnt > 0 {
		cp.Percent = float64(done) * 100 / float64(cp.TotalCnt)
	}
}

// Save atomically persists cp to disk via `.tmp` + rename.
func (s *Store) Save(cp *TaskCheckpoint) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.saveLocked(cp)
}

func (s *Store) saveLocked(cp *TaskCheckpoint) error {
	if cp == nil {
		return apperr.New(apperr.CodeInvalidPath, "检查点对象为空。", "")
	}
	if cp.SchemaVersion == 0 {
		cp.SchemaVersion = SchemaVersion
	}
	now := time.Now().Format(time.RFC3339Nano)
	if cp.CreatedAt == "" {
		cp.CreatedAt = now
	}
	cp.UpdatedAt = now
	recalculateCounters(cp)

	p, err := s.filePath(cp.ID)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(s.dir, 0o755); err != nil {
		return apperr.Wrap(apperr.CodeStateSaveFailed, "无法创建断点检查点目录。", s.dir, err)
	}
	raw, err := json.MarshalIndent(cp, "", "  ")
	if err != nil {
		return err
	}
	tmpFile, err := os.CreateTemp(s.dir, ".checkpoint-*.tmp")
	if err != nil {
		return apperr.Wrap(apperr.CodeStateSaveFailed, "无法创建任务检查点临时文件。", s.dir, err)
	}
	tmpPath := tmpFile.Name()
	ok := false
	defer func() {
		if !ok {
			_ = tmpFile.Close()
			_ = os.Remove(tmpPath)
		}
	}()
	if _, err := tmpFile.Write(raw); err != nil {
		return apperr.Wrap(apperr.CodeStateSaveFailed, "写入任务检查点临时文件失败。", tmpPath, err)
	}
	if err := tmpFile.Sync(); err != nil {
		return apperr.Wrap(apperr.CodeStateSaveFailed, "刷盘任务检查点临时文件失败。", tmpPath, err)
	}
	if err := tmpFile.Close(); err != nil {
		return apperr.Wrap(apperr.CodeStateSaveFailed, "关闭任务检查点临时文件失败。", tmpPath, err)
	}
	if err := os.Rename(tmpPath, p); err != nil {
		return apperr.Wrap(apperr.CodeStateSaveFailed, "保存任务检查点失败。", p, err)
	}
	ok = true
	return nil
}

// Get loads a single checkpoint by ID.
func (s *Store) Get(id string) (*TaskCheckpoint, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.getLocked(id)
}

func (s *Store) getLocked(id string) (*TaskCheckpoint, error) {
	p, err := s.filePath(id)
	if err != nil {
		return nil, err
	}
	raw, err := os.ReadFile(p)
	if err != nil {
		return nil, apperr.Wrap(apperr.CodeFileNotFound, "找不到指定的任务检查点。", id, err)
	}
	var cp TaskCheckpoint
	if err := json.Unmarshal(raw, &cp); err != nil {
		return nil, apperr.Wrap(apperr.CodeConfigParseFailed, "任务检查点 JSON 损坏。", p, err)
	}
	if cp.SchemaVersion > SchemaVersion {
		return nil, apperr.New(apperr.CodeSchemaIncompatible, fmt.Sprintf("检查点 schema_version=%d 高于当前程序支持版本 %d。", cp.SchemaVersion, SchemaVersion), p)
	}
	recalculateCounters(&cp)
	return &cp, nil
}

// List returns all persisted checkpoints sorted newest-updated first.
func (s *Store) List() ([]TaskCheckpoint, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	entries, err := os.ReadDir(s.dir)
	if os.IsNotExist(err) {
		return []TaskCheckpoint{}, nil
	}
	if err != nil {
		return nil, apperr.Wrap(apperr.CodeStateSaveFailed, "无法读取断点检查点目录。", s.dir, err)
	}
	out := make([]TaskCheckpoint, 0, len(entries))
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(strings.ToLower(e.Name()), ".json") {
			continue
		}
		id := strings.TrimSuffix(e.Name(), ".json")
		if cp, gErr := s.getLocked(id); gErr == nil {
			out = append(out, *cp)
		}
	}
	sort.Slice(out, func(i, j int) bool {
		ti, ei := time.Parse(time.RFC3339Nano, out[i].UpdatedAt)
		tj, ej := time.Parse(time.RFC3339Nano, out[j].UpdatedAt)
		if ei == nil && ej == nil && !ti.Equal(tj) {
			return ti.After(tj)
		}
		if out[i].UpdatedAt != out[j].UpdatedAt {
			return out[i].UpdatedAt > out[j].UpdatedAt
		}
		return out[i].ID > out[j].ID
	})
	return out, nil
}

// MarkOrphanedInProgressAsInterrupted is called on application boot so any task left in
// `in_progress` when the process crashed or closed is immediately promoted to `interrupted`
// and offered for one-click resumption without re-running completed steps.
func (s *Store) MarkOrphanedInProgressAsInterrupted() (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	entries, err := os.ReadDir(s.dir)
	if os.IsNotExist(err) {
		return 0, nil
	}
	if err != nil {
		return 0, err
	}
	recovered := 0
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(strings.ToLower(e.Name()), ".json") {
			continue
		}
		id := strings.TrimSuffix(e.Name(), ".json")
		cp, gErr := s.getLocked(id)
		if gErr != nil {
			continue
		}
		if cp.Status == StatusInProgress {
			cp.Status = StatusInterrupted
			if cp.LastError == "" {
				cp.LastError = "上次任务未完成即退出，可一键断点续做（自动跳过已完成步骤）"
			}
			if err := s.saveLocked(cp); err == nil {
				recovered++
			}
		}
	}
	return recovered, nil
}

// MarkStep updates a single step record inside checkpoint id and atomically flushes it.
func (s *Store) MarkStep(id, key string, update func(*StepRecord)) (*TaskCheckpoint, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	cp, err := s.getLocked(id)
	if err != nil {
		return nil, err
	}
	for i := range cp.Steps {
		if cp.Steps[i].Key == key {
			update(&cp.Steps[i])
			break
		}
	}
	if err := s.saveLocked(cp); err != nil {
		return nil, err
	}
	return cp, nil
}

// UpsertStep updates an existing step record by key or appends a new one (e.g. dynamically expanded
// loop steps inside a scheme pipeline), then atomically flushes the checkpoint to disk.
func (s *Store) UpsertStep(id, key, label string, update func(*StepRecord)) (*TaskCheckpoint, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	cp, err := s.getLocked(id)
	if err != nil {
		return nil, err
	}
	found := false
	for i := range cp.Steps {
		if cp.Steps[i].Key == key {
			if label != "" {
				cp.Steps[i].Label = label
			}
			update(&cp.Steps[i])
			found = true
			break
		}
	}
	if !found {
		rec := StepRecord{
			Key:    key,
			Label:  label,
			Status: StepPending,
		}
		update(&rec)
		cp.Steps = append(cp.Steps, rec)
	}
	if err := s.saveLocked(cp); err != nil {
		return nil, err
	}
	return cp, nil
}

// Delete removes one checkpoint record from disk.
func (s *Store) Delete(id string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	p, err := s.filePath(id)
	if err != nil {
		return err
	}
	if err := os.Remove(p); err != nil && !os.IsNotExist(err) {
		return apperr.Wrap(apperr.CodeStateSaveFailed, "删除任务检查点失败。", p, err)
	}
	return nil
}

// ClearCompleted removes all checkpoints whose status is `completed`.
func (s *Store) ClearCompleted() (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	entries, err := os.ReadDir(s.dir)
	if os.IsNotExist(err) {
		return 0, nil
	}
	if err != nil {
		return 0, err
	}
	removed := 0
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(strings.ToLower(e.Name()), ".json") {
			continue
		}
		id := strings.TrimSuffix(e.Name(), ".json")
		cp, gErr := s.getLocked(id)
		if gErr == nil && cp.Status == StatusCompleted {
			if p, pErr := s.filePath(id); pErr == nil && os.Remove(p) == nil {
				removed++
			}
		}
	}
	return removed, nil
}

// VerifyCompletedSteps checks every `completed` step's persisted OutputPath on disk (and verifies
// SHA-256 when checkHash is true). Steps whose output file is still intact remain `completed` and
// are returned in skipKeys; missing/corrupted outputs are demoted back to `pending` so resumption
// seamlessly regenerates only the missing artifacts.
func VerifyCompletedSteps(cp *TaskCheckpoint, checkHash bool) (skipKeys map[string]StepRecord, remainingKeys []string) {
	skipKeys = make(map[string]StepRecord)
	for i := range cp.Steps {
		st := &cp.Steps[i]
		if st.Status == StepCompleted {
			if st.OutputPath == "" {
				skipKeys[st.Key] = *st
				continue
			}
			if artifactIntact(st.OutputPath, st.BytesWritten, st.SHA256, checkHash) {
				skipKeys[st.Key] = *st
				continue
			}
			// Artifact disappeared or was modified externally -> re-run this step.
			st.Status = StepPending
			st.OutputPath = ""
			st.ErrorMessage = ""
		}
		if st.Status != StepCompleted && st.Status != StepSkipped {
			remainingKeys = append(remainingKeys, st.Key)
		}
	}
	recalculateCounters(cp)
	return skipKeys, remainingKeys
}

func artifactIntact(path string, expectedSize int64, expectedSHA string, checkHash bool) bool {
	fi, err := os.Stat(filepath.Clean(path))
	if err != nil || fi.IsDir() {
		return false
	}
	if expectedSize > 0 && fi.Size() != expectedSize {
		return false
	}
	if !checkHash || expectedSHA == "" {
		return true
	}
	f, err := os.Open(filepath.Clean(path))
	if err != nil {
		return false
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return false
	}
	return strings.EqualFold(hex.EncodeToString(h.Sum(nil)), expectedSHA)
}
