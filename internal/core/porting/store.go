package porting

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"omniforge/internal/core/apperr"
	"omniforge/internal/core/writelock"
)

// Store manages persistent Kanban board JSON files inside <dataRoot>/porting-boards/.
type Store struct {
	mu             sync.RWMutex
	dir            string
	corruptedFiles []string
}

// NewStore initializes a Store anchored at dir, ensuring the directory exists.
func NewStore(dir string) (*Store, error) {
	cleaned := filepath.Clean(strings.TrimSpace(dir))
	if cleaned == "" || cleaned == "." {
		return nil, apperr.New(apperr.CodeInvalidPath, "移植看板存储目录不能为空。", dir)
	}
	if err := os.MkdirAll(cleaned, 0o755); err != nil {
		return nil, apperr.Wrap(apperr.CodeStateSaveFailed, "无法创建移植看板存储目录。", cleaned, err)
	}
	s := &Store{dir: cleaned}
	// Pre-scan once to surface any corrupted JSON files on startup without failing boot.
	_, _ = s.List()
	return s, nil
}

// Dir returns the directory storing board JSON files.
func (s *Store) Dir() string {
	return s.dir
}

// ListCorruptedFiles returns basenames of board JSON files that could not be parsed.
func (s *Store) ListCorruptedFiles() []string {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return append([]string(nil), s.corruptedFiles...)
}

func safeBoardFileName(id string) (string, error) {
	trimmed := strings.TrimSpace(id)
	if trimmed == "" || strings.ContainsAny(trimmed, `/\:*?"<>|`) || strings.Contains(trimmed, "..") {
		return "", apperr.New(apperr.CodeInvalidPath, "无效的看板 ID。", id)
	}
	return trimmed + ".json", nil
}

func checkBoardSchema(b Board) error {
	// The original unversioned format (0) is migrated by NormalizeBoard.
	if b.SchemaVersion < 0 || b.SchemaVersion > CurrentSchemaVersion {
		return apperr.New(apperr.CodeConfigParseFailed, fmt.Sprintf("不支持看板格式版本 %d，已保留原文件。", b.SchemaVersion), b.ID)
	}
	return nil
}

func decodeBoard(raw []byte, file string) (Board, error) {
	var b Board
	if err := json.Unmarshal(raw, &b); err != nil {
		return Board{}, apperr.Wrap(apperr.CodeConfigParseFailed, "移植看板文件格式损坏。", file, err)
	}
	if err := checkBoardSchema(b); err != nil {
		return Board{}, err
	}
	if strings.TrimSpace(b.ID) == "" || !strings.EqualFold(b.ID+".json", filepath.Base(file)) {
		return Board{}, apperr.New(apperr.CodeConfigParseFailed, "看板 ID 与文件名不一致，已保留原文件。", file)
	}
	// Zero identifies a new, never-persisted board. A legacy file was
	// already persisted, so a stale editor must not recreate it on deletion.
	if b.Revision == 0 {
		b.Revision = 1
	}
	NormalizeBoard(&b)
	return b, nil
}

// List loads valid boards, newest first.
func (s *Store) List() ([]Board, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	entries, err := os.ReadDir(s.dir)
	if err != nil {
		if os.IsNotExist(err) {
			return []Board{}, nil
		}
		return nil, apperr.Wrap(apperr.CodeStateSaveFailed, "读取移植看板目录失败。", s.dir, err)
	}

	boards := make([]Board, 0, len(entries))
	corrupted := make([]string, 0)
	for _, ent := range entries {
		if ent.IsDir() || !strings.HasSuffix(strings.ToLower(ent.Name()), ".json") {
			continue
		}
		full := filepath.Join(s.dir, ent.Name())
		raw, rErr := os.ReadFile(full)
		if rErr != nil {
			corrupted = append(corrupted, ent.Name())
			continue
		}
		b, jErr := decodeBoard(raw, full)
		if jErr != nil {
			corrupted = append(corrupted, ent.Name())
			continue
		}
		boards = append(boards, b)
	}
	sort.Strings(corrupted)
	s.corruptedFiles = corrupted

	sort.Slice(boards, func(i, j int) bool {
		if boards[i].UpdatedAt != boards[j].UpdatedAt {
			return boards[i].UpdatedAt > boards[j].UpdatedAt
		}
		return boards[i].ID < boards[j].ID
	})
	return boards, nil
}

// Get reads a single board by ID.
func (s *Store) Get(id string) (Board, error) {
	fname, err := safeBoardFileName(id)
	if err != nil {
		return Board{}, err
	}
	s.mu.RLock()
	defer s.mu.RUnlock()

	full := filepath.Join(s.dir, fname)
	raw, err := os.ReadFile(full)
	if err != nil {
		if os.IsNotExist(err) {
			return Board{}, apperr.New(apperr.CodeFileNotFound, "找不到指定的移植看板。", id)
		}
		return Board{}, apperr.Wrap(apperr.CodeStateSaveFailed, "读取移植看板失败。", full, err)
	}
	return decodeBoard(raw, full)
}

// Save checks the on-disk format and revision under the same lock as the
// replacement. A failed migration or rename must leave the old file intact.
func (s *Store) Save(b Board) (Board, error) {
	if err := checkBoardSchema(b); err != nil {
		return Board{}, err
	}
	NormalizeBoard(&b)
	fname, err := safeBoardFileName(b.ID)
	if err != nil {
		return Board{}, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	dst := filepath.Join(s.dir, fname)
	unlock, err := writelock.Acquire(filepath.Join(s.dir, ".boards.lock"), s.dir)
	if err != nil {
		return Board{}, err
	}
	defer unlock()
	current, err := os.ReadFile(dst)
	if err == nil {
		old, decodeErr := decodeBoard(current, dst)
		if decodeErr != nil {
			return Board{}, decodeErr
		}
		if old.Generation != b.Generation || old.Revision != b.Revision {
			return Board{}, apperr.New(apperr.CodeBlocked, "看板已被其他窗口修改，请重新加载后再保存。", b.ID)
		}
	} else if !os.IsNotExist(err) || b.Revision != 0 {
		return Board{}, apperr.Wrap(apperr.CodeStateSaveFailed, "看板已删除或无法读取，请重新加载。", dst, err)
	}
	if b.Revision >= 1<<53-1 {
		return Board{}, apperr.New(apperr.CodeBlocked, "看板修订号超出可用范围。", b.ID)
	}
	// Assign on creation (including clones) and on the first successful
	// save of a legacy board. Never reuse a caller-provided identity.
	if b.Revision == 0 || b.Generation == "" {
		b.Generation = NewID("gen")
	}
	b.Revision++
	b.UpdatedAt = time.Now().Format("2006-01-02 15:04:05")
	raw, err := json.MarshalIndent(b, "", "  ")
	if err != nil {
		return Board{}, apperr.Wrap(apperr.CodeStateSaveFailed, "序列化移植看板失败。", b.ID, err)
	}
	if err := writeBoard(dst, raw); err != nil {
		return Board{}, apperr.Wrap(apperr.CodeStateSaveFailed, "保存移植看板失败，已保留原文件。", dst, err)
	}
	return b, nil
}

func writeBoard(dst string, raw []byte) error {
	tmp, err := os.CreateTemp(filepath.Dir(dst), ".board-*.tmp")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	_, err = tmp.Write(raw)
	if err == nil {
		err = tmp.Sync()
	}
	closeErr := tmp.Close()
	if err != nil {
		return err
	}
	if closeErr != nil {
		return closeErr
	}
	return os.Rename(tmp.Name(), dst)
}

func (s *Store) CreateBlank(name string, portType PortType) (Board, error) {
	trimmed := strings.TrimSpace(name)
	if trimmed == "" {
		trimmed = "空白移植看板"
	}
	if !IsValidPortType(portType) {
		portType = PortBlank
	}
	now := time.Now().Format("2006-01-02 15:04:05")
	b := Board{
		SchemaVersion: CurrentSchemaVersion,
		ID:            NewID("board"),
		Name:          trimmed,
		PortType:      portType,
		Version:       1,
		CreatedAt:     now,
		UpdatedAt:     now,
		Cards:         []Card{},
	}
	return s.Save(b)
}

// Delete only removes the board the editor actually saw. The read,
// version check and deletion share the same process lock as Save.
func (s *Store) Delete(id string, revision uint64, generation string) error {
	fname, err := safeBoardFileName(id)
	if err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	full := filepath.Join(s.dir, fname)
	unlock, lockErr := writelock.Acquire(filepath.Join(s.dir, ".boards.lock"), s.dir)
	if lockErr != nil {
		return lockErr
	}
	defer unlock()
	raw, err := os.ReadFile(full)
	if err != nil {
		return apperr.Wrap(apperr.CodeStateSaveFailed, "看板已删除或无法读取，请重新加载。", full, err)
	}
	current, err := decodeBoard(raw, full)
	if err != nil {
		return err
	}
	if current.Generation != generation || current.Revision != revision {
		return apperr.New(apperr.CodeBlocked, "看板已被其他窗口修改，请重新加载后再删除。", id)
	}
	if err := os.Remove(full); err != nil {
		return apperr.Wrap(apperr.CodeStateSaveFailed, "删除移植看板失败。", full, err)
	}
	return nil
}

// GenerateSchemePreviewYAML renders a readable OmniForge scheme YAML preview matching
// the board's current column × card execution order (Spec Section 7).
func GenerateSchemePreviewYAML(b Board) string {
	var sb strings.Builder
	sb.WriteString("# 由 OmniForge 移植看板自动生成的 Scheme 流水线视图\n")
	fmt.Fprintf(&sb, "name: %q\n", b.Name)
	fmt.Fprintf(&sb, "id: %q\n", "porting-"+b.ID)
	fmt.Fprintf(&sb, "port_type: %q\n", b.PortType)
	sb.WriteString("steps:\n")
	ordered := b.ExecutionOrder()
	for _, c := range ordered {
		if !c.Enabled {
			continue
		}
		stepName := string(c.Type)
		if entry, ok := LookupCatalog(c.Type); ok && entry.SchemeStep != "" {
			stepName = entry.SchemeStep
		}
		fmt.Fprintf(&sb, "  - step: %s # [%s] %s\n", stepName, c.Column, c.Title)
		fmt.Fprintf(&sb, "    card_id: %q\n", c.ID)
		fmt.Fprintf(&sb, "    card_type: %q\n", c.Type)
	}
	return sb.String()
}
