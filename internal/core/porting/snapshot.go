package porting

import (
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"omniforge/internal/core/apperr"
)

// SnapshotEntry records the pre-execution state of one modified or newly created file.
type SnapshotEntry struct {
	TargetPath    string `json:"targetPath"`
	ExistedBefore bool   `json:"existedBefore"`
	BackupRelPath string `json:"backupRelPath,omitempty"`
}

// SnapshotManifest describes a point-in-time snapshot taken immediately before a card executes.
type SnapshotManifest struct {
	ID         string          `json:"id"`
	BoardID    string          `json:"boardId"`
	CardID     string          `json:"cardId"`
	CardTitle  string          `json:"cardTitle"`
	CreatedAt  string          `json:"createdAt"`
	Summary    string          `json:"summary,omitempty"`
	Entries    []SnapshotEntry `json:"entries"`
	RestoredAt string          `json:"restoredAt,omitempty"`
}

// SnapshotStore manages per-board pre-card file snapshots for safe non-destructive rollback.
type SnapshotStore struct {
	rootDir string
}

// NewSnapshotStore initializes snapshot storage under rootDir.
func NewSnapshotStore(rootDir string) (*SnapshotStore, error) {
	cleaned := filepath.Clean(strings.TrimSpace(rootDir))
	if cleaned == "" || cleaned == "." {
		return nil, apperr.New(apperr.CodeInvalidPath, "快照目录路径无效。", rootDir)
	}
	if err := os.MkdirAll(cleaned, 0o755); err != nil {
		return nil, apperr.Wrap(apperr.CodeStateSaveFailed, "无法创建移植快照目录。", cleaned, err)
	}
	return &SnapshotStore{rootDir: cleaned}, nil
}

// Begin creates a new empty snapshot manifest for (boardID, cardID).
func (s *SnapshotStore) Begin(boardID, cardID, cardTitle string) *SnapshotManifest {
	return &SnapshotManifest{
		ID:        NewID("snap"),
		BoardID:   boardID,
		CardID:    cardID,
		CardTitle: cardTitle,
		CreatedAt: time.Now().Format("2006-01-02 15:04:05"),
		Entries:   []SnapshotEntry{},
	}
}

func (s *SnapshotStore) snapDir(boardID, snapID string) string {
	return filepath.Join(s.rootDir, boardID, snapID)
}

// RecordBeforeWrite backs up targetPath (if it currently exists) before a card mutates it.
// Calling RecordBeforeWrite multiple times for the same targetPath in one snapshot is idempotent.
func (s *SnapshotStore) RecordBeforeWrite(m *SnapshotManifest, targetPath string) error {
	if s == nil || m == nil {
		return nil
	}
	absTarget, err := filepath.Abs(filepath.Clean(targetPath))
	if err != nil {
		return err
	}
	for _, existing := range m.Entries {
		if strings.EqualFold(existing.TargetPath, absTarget) {
			return nil
		}
	}

	st, statErr := os.Stat(absTarget)
	if os.IsNotExist(statErr) {
		m.Entries = append(m.Entries, SnapshotEntry{
			TargetPath:    absTarget,
			ExistedBefore: false,
		})
		return nil
	}
	if statErr != nil {
		return statErr
	}
	if st.IsDir() {
		// Recursively snapshot every file inside the directory so directory-level operations
		// (e.g. debloat.RemoveFromWorkTree) can be fully restored on rollback.
		return filepath.WalkDir(absTarget, func(p string, d os.DirEntry, wErr error) error {
			if wErr != nil || d.IsDir() {
				return nil
			}
			return s.RecordBeforeWrite(m, p)
		})
	}

	dir := s.snapDir(m.BoardID, m.ID)
	filesDir := filepath.Join(dir, "files")
	if err := os.MkdirAll(filesDir, 0o755); err != nil {
		return err
	}
	rel := fmt.Sprintf("files/%04d_%s", len(m.Entries)+1, filepath.Base(absTarget))
	dst := filepath.Join(dir, filepath.FromSlash(rel))
	if err := copyFileSimple(absTarget, dst); err != nil {
		return err
	}
	m.Entries = append(m.Entries, SnapshotEntry{
		TargetPath:    absTarget,
		ExistedBefore: true,
		BackupRelPath: rel,
	})
	return nil
}

// Commit writes the snapshot manifest JSON to disk.
func (s *SnapshotStore) Commit(m *SnapshotManifest) error {
	if s == nil || m == nil {
		return nil
	}
	dir := s.snapDir(m.BoardID, m.ID)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	raw, err := json.MarshalIndent(m, "", "  ")
	if err != nil {
		return err
	}
	dst := filepath.Join(dir, "snapshot.json")
	tmp := dst + ".tmp"
	if err := os.WriteFile(tmp, raw, 0o644); err != nil {
		return err
	}
	if err := os.Rename(tmp, dst); err != nil {
		_ = os.Remove(dst)
		return os.Rename(tmp, dst)
	}
	return nil
}

// List returns all snapshots for boardID ordered newest first.
func (s *SnapshotStore) List(boardID string) ([]SnapshotManifest, error) {
	if s == nil || strings.TrimSpace(boardID) == "" {
		return []SnapshotManifest{}, nil
	}
	boardDir := filepath.Join(s.rootDir, boardID)
	entries, err := os.ReadDir(boardDir)
	if err != nil {
		if os.IsNotExist(err) {
			return []SnapshotManifest{}, nil
		}
		return nil, err
	}
	out := make([]SnapshotManifest, 0, len(entries))
	for _, ent := range entries {
		if !ent.IsDir() {
			continue
		}
		raw, rErr := os.ReadFile(filepath.Join(boardDir, ent.Name(), "snapshot.json"))
		if rErr != nil {
			continue
		}
		var m SnapshotManifest
		if json.Unmarshal(raw, &m) == nil && m.ID != "" {
			out = append(out, m)
		}
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].CreatedAt != out[j].CreatedAt {
			return out[i].CreatedAt > out[j].CreatedAt
		}
		return out[i].ID > out[j].ID
	})
	return out, nil
}

// Restore reverts all files recorded in snapID back to their pre-execution state.
// Files that did not exist before execution are removed; existing files are restored from backup.
// External user files outside recorded targets are never touched.
func (s *SnapshotStore) Restore(boardID, snapID string) (SnapshotManifest, error) {
	if s == nil {
		return SnapshotManifest{}, apperr.New(apperr.CodeInternalError, "快照服务未初始化。", "")
	}
	dir := s.snapDir(boardID, snapID)
	raw, err := os.ReadFile(filepath.Join(dir, "snapshot.json"))
	if err != nil {
		return SnapshotManifest{}, apperr.Wrap(apperr.CodeFileNotFound, "找不到指定的卡片执行快照。", snapID, err)
	}
	var m SnapshotManifest
	if err := json.Unmarshal(raw, &m); err != nil {
		return SnapshotManifest{}, apperr.Wrap(apperr.CodeConfigParseFailed, "快照清单损坏。", snapID, err)
	}

	for i := len(m.Entries) - 1; i >= 0; i-- {
		ent := m.Entries[i]
		if !ent.ExistedBefore {
			_ = os.Remove(ent.TargetPath)
			continue
		}
		bakPath := filepath.Join(dir, filepath.FromSlash(ent.BackupRelPath))
		if err := os.MkdirAll(filepath.Dir(ent.TargetPath), 0o755); err != nil {
			return m, apperr.Wrap(apperr.CodeStateSaveFailed, "回滚快照时无法创建目标目录。", ent.TargetPath, err)
		}
		if err := copyFileSimple(bakPath, ent.TargetPath); err != nil {
			return m, apperr.Wrap(apperr.CodeStateSaveFailed, "回滚快照文件失败。", ent.TargetPath, err)
		}
	}

	m.RestoredAt = time.Now().Format("2006-01-02 15:04:05")
	_ = s.Commit(&m)
	return m, nil
}

// RestoreSingleFile reverts just one file inside snapID (for single-item rollback in File Patch card).
func (s *SnapshotStore) RestoreSingleFile(boardID, snapID, targetPath string) error {
	if s == nil {
		return apperr.New(apperr.CodeInternalError, "快照服务未初始化。", "")
	}
	dir := s.snapDir(boardID, snapID)
	raw, err := os.ReadFile(filepath.Join(dir, "snapshot.json"))
	if err != nil {
		return apperr.Wrap(apperr.CodeFileNotFound, "找不到指定的快照。", snapID, err)
	}
	var m SnapshotManifest
	if err := json.Unmarshal(raw, &m); err != nil {
		return err
	}
	absTarget, _ := filepath.Abs(filepath.Clean(targetPath))
	for _, ent := range m.Entries {
		if strings.EqualFold(ent.TargetPath, absTarget) {
			if !ent.ExistedBefore {
				return os.Remove(ent.TargetPath)
			}
			return copyFileSimple(filepath.Join(dir, filepath.FromSlash(ent.BackupRelPath)), ent.TargetPath)
		}
	}
	return apperr.New(apperr.CodeFileNotFound, "该快照中未记录指定文件。", targetPath)
}

func copyFileSimple(src, dst string) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
		return err
	}
	tmp := dst + ".tmp"
	out, err := os.OpenFile(tmp, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o644)
	if err != nil {
		return err
	}
	_, cpErr := io.Copy(out, in)
	clErr := out.Close()
	if cpErr != nil {
		_ = os.Remove(tmp)
		return cpErr
	}
	if clErr != nil {
		_ = os.Remove(tmp)
		return clErr
	}
	if err := os.Rename(tmp, dst); err != nil {
		_ = os.Remove(dst)
		if err2 := os.Rename(tmp, dst); err2 != nil {
			_ = os.Remove(tmp)
			return err2
		}
	}
	return nil
}
