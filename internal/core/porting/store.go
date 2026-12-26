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

// List loads all valid boards from disk ordered by UpdatedAt descending (newest first).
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
		var b Board
		if jErr := json.Unmarshal(raw, &b); jErr != nil {
			corrupted = append(corrupted, ent.Name())
			continue
		}
		NormalizeBoard(&b)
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
	var b Board
	if err := json.Unmarshal(raw, &b); err != nil {
		return Board{}, apperr.Wrap(apperr.CodeConfigParseFailed, "移植看板文件格式损坏。", full, err)
	}
	NormalizeBoard(&b)
	return b, nil
}

// Save normalizes and atomically writes board to disk.
func (s *Store) Save(b Board) (Board, error) {
	NormalizeBoard(&b)
	b.UpdatedAt = time.Now().Format("2006-01-02 15:04:05")
	fname, err := safeBoardFileName(b.ID)
	if err != nil {
		return Board{}, err
	}
	raw, err := json.MarshalIndent(b, "", "  ")
	if err != nil {
		return Board{}, apperr.Wrap(apperr.CodeStateSaveFailed, "序列化移植看板失败。", b.ID, err)
	}

	s.mu.Lock()
	defer s.mu.Unlock()
	if err := os.MkdirAll(s.dir, 0o755); err != nil {
		return Board{}, apperr.Wrap(apperr.CodeStateSaveFailed, "无法创建移植看板目录。", s.dir, err)
	}
	dst := filepath.Join(s.dir, fname)
	tmp := dst + ".tmp"
	if err := os.WriteFile(tmp, raw, 0o644); err != nil {
		return Board{}, apperr.Wrap(apperr.CodeStateSaveFailed, "写入移植看板临时文件失败。", tmp, err)
	}
	if err := os.Rename(tmp, dst); err != nil {
		_ = os.Remove(dst)
		if err2 := os.Rename(tmp, dst); err2 != nil {
			_ = os.Remove(tmp)
			return Board{}, apperr.Wrap(apperr.CodeStateSaveFailed, "保存移植看板失败。", dst, err2)
		}
	}
	return b, nil
}

// CreateBlank creates and saves a fresh empty Kanban board with the given name and portType.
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

// Delete removes a board JSON file from disk.
func (s *Store) Delete(id string) error {
	fname, err := safeBoardFileName(id)
	if err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	full := filepath.Join(s.dir, fname)
	if err := os.Remove(full); err != nil && !os.IsNotExist(err) {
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
