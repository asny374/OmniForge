package recipe

import (
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"
	"unicode"

	"omniforge/internal/core/apperr"
)

const maxRecipeFileBytes = 1 << 20 // 1 MiB cap on imported/stored recipe YAML files

// Store persists user recipes as human-readable YAML files inside <dataRoot>/recipes/.
type Store struct {
	rootDir string
}

// NewStore initializes a recipe store anchored at rootDir.
func NewStore(rootDir string) (*Store, error) {
	if strings.TrimSpace(rootDir) == "" {
		return nil, apperr.New(apperr.CodeInvalidPath, "配方存储目录不能为空。", "")
	}
	abs, err := filepath.Abs(filepath.Clean(rootDir))
	if err != nil {
		return nil, apperr.Wrap(apperr.CodeInvalidPath, "无法解析配方存储目录路径。", rootDir, err)
	}
	if err := os.MkdirAll(abs, 0755); err != nil {
		return nil, apperr.Wrap(apperr.CodeStateSaveFailed, "无法创建配方存储目录。", abs, err)
	}
	return &Store{rootDir: abs}, nil
}

// RootDir returns the canonical directory storing recipe YAML files.
func (s *Store) RootDir() string {
	return s.rootDir
}

// ListCorruptedFiles scans the recipe directory and returns filenames of corrupted YAML files
// skipped during List() so callers can notify the user without breaking the rest of the list.
func (s *Store) ListCorruptedFiles() []string {
	dirEntries, err := os.ReadDir(s.rootDir)
	if err != nil {
		return nil
	}
	var bad []string
	for _, de := range dirEntries {
		if de.IsDir() || !de.Type().IsRegular() {
			continue
		}
		name := de.Name()
		lower := strings.ToLower(name)
		if !strings.HasSuffix(lower, ".yaml") && !strings.HasSuffix(lower, ".yml") {
			continue
		}
		id := strings.TrimSuffix(name, filepath.Ext(name))
		if _, err := s.Get(id); err != nil {
			bad = append(bad, name)
		}
	}
	return bad
}

// List loads all valid stored recipes sorted by ID.
func (s *Store) List() ([]Entry, error) {
	if err := os.MkdirAll(s.rootDir, 0755); err != nil {
		return nil, apperr.Wrap(apperr.CodeStateSaveFailed, "无法访问配方存储目录。", s.rootDir, err)
	}
	dirEntries, err := os.ReadDir(s.rootDir)
	if err != nil {
		return nil, apperr.Wrap(apperr.CodeStateSaveFailed, "无法读取配方目录。", s.rootDir, err)
	}
	entries := make([]Entry, 0, len(dirEntries))
	seenIDs := make(map[string]bool, len(dirEntries))
	for _, de := range dirEntries {
		if de.IsDir() || !de.Type().IsRegular() {
			continue
		}
		name := de.Name()
		lower := strings.ToLower(name)
		if !strings.HasSuffix(lower, ".yaml") && !strings.HasSuffix(lower, ".yml") {
			continue
		}
		id := strings.TrimSuffix(name, filepath.Ext(name))
		idKey := strings.ToLower(id)
		if seenIDs[idKey] {
			continue
		}
		seenIDs[idKey] = true
		entry, err := s.Get(id)
		if err != nil {
			continue
		}
		entries = append(entries, entry)
	}
	slices.SortFunc(entries, func(a, b Entry) int {
		if a.Document.Meta.CreatedAt != b.Document.Meta.CreatedAt {
			return strings.Compare(b.Document.Meta.CreatedAt, a.Document.Meta.CreatedAt)
		}
		return strings.Compare(a.ID, b.ID)
	})
	return entries, nil
}

// Get reads and validates one stored recipe by ID.
func (s *Store) Get(id string) (Entry, error) {
	safeID, err := validateRecipeID(id)
	if err != nil {
		return Entry{}, err
	}
	fullPath, err := s.resolveEntryPath(safeID)
	if err != nil {
		return Entry{}, err
	}
	raw, err := readBoundedFile(fullPath, maxRecipeFileBytes)
	if err != nil {
		if os.IsNotExist(err) {
			return Entry{}, apperr.New(apperr.CodeFileNotFound, "未找到指定的修改配方。", safeID)
		}
		return Entry{}, apperr.Wrap(apperr.CodeStateSaveFailed, "无法读取修改配方文件。", fullPath, err)
	}
	doc, err := ParseYAML(raw)
	if err != nil {
		return Entry{}, err
	}
	return Entry{
		ID:       safeID,
		Path:     fullPath,
		Document: doc,
		RawYAML:  string(raw),
	}, nil
}

func (s *Store) resolveEntryPath(safeID string) (string, error) {
	for _, ext := range []string{".yaml", ".yml"} {
		candidate := filepath.Join(s.rootDir, safeID+ext)
		if info, err := os.Lstat(candidate); err == nil && info.Mode().IsRegular() {
			return candidate, nil
		}
	}
	return "", apperr.New(apperr.CodeFileNotFound, "未找到指定的修改配方。", safeID)
}

// SaveDocument validates, renders, and atomically stores a recipe Document.
func (s *Store) SaveDocument(id string, doc Document) (Entry, error) {
	if doc.SchemaVersion == 0 {
		doc.SchemaVersion = CurrentSchemaVersion
	}
	rendered, err := RenderYAML(doc)
	if err != nil {
		return Entry{}, err
	}
	return s.SaveYAML(id, rendered)
}

// SaveYAML validates raw YAML bytes and writes them atomically to <rootDir>/<id>.yaml.
func (s *Store) SaveYAML(id string, rawYAML []byte) (Entry, error) {
	if len(rawYAML) > maxRecipeFileBytes {
		return Entry{}, apperr.New(apperr.CodeConfigParseFailed, "配方 YAML 文件超过 1 MiB 大小上限。", "")
	}
	doc, err := ParseYAML(rawYAML)
	if err != nil {
		return Entry{}, err
	}
	normalized, err := RenderYAML(doc)
	if err != nil {
		return Entry{}, err
	}
	safeID := strings.TrimSpace(id)
	if safeID == "" {
		safeID = s.nextUniqueID(doc.Meta.Name)
	} else {
		safeID, err = validateRecipeID(safeID)
		if err != nil {
			return Entry{}, err
		}
	}
	if err := os.MkdirAll(s.rootDir, 0755); err != nil {
		return Entry{}, apperr.Wrap(apperr.CodeStateSaveFailed, "无法创建配方目录。", s.rootDir, err)
	}
	dest := filepath.Join(s.rootDir, safeID+".yaml")
	if err := writeAtomicFile(dest, normalized, 0644); err != nil {
		return Entry{}, apperr.Wrap(apperr.CodeStateSaveFailed, "无法保存修改配方文件。", dest, err)
	}
	staleYML := filepath.Join(s.rootDir, safeID+".yml")
	_ = os.Remove(staleYML)
	return Entry{
		ID:       safeID,
		Path:     dest,
		Document: doc,
		RawYAML:  string(normalized),
	}, nil
}

// Delete removes a stored recipe by ID.
func (s *Store) Delete(id string) error {
	safeID, err := validateRecipeID(id)
	if err != nil {
		return err
	}
	dest, err := s.resolveEntryPath(safeID)
	if err != nil {
		return err
	}
	if err := os.Remove(dest); err != nil {
		return apperr.Wrap(apperr.CodeStateSaveFailed, "无法删除修改配方文件。", dest, err)
	}
	return nil
}

// ImportFile reads an external YAML recipe (bounded to 1 MiB, read-only), validates it,
// and saves a managed copy into the recipe store.
func (s *Store) ImportFile(sourcePath string) (Entry, error) {
	if strings.TrimSpace(sourcePath) == "" {
		return Entry{}, apperr.New(apperr.CodeInvalidPath, "请选择要导入的配方 YAML 文件。", "")
	}
	abs, err := filepath.Abs(filepath.Clean(sourcePath))
	if err != nil {
		return Entry{}, apperr.Wrap(apperr.CodeInvalidPath, "无法解析导入文件路径。", sourcePath, err)
	}
	raw, err := readBoundedFile(abs, maxRecipeFileBytes)
	if err != nil {
		if os.IsNotExist(err) {
			return Entry{}, apperr.New(apperr.CodeFileNotFound, "指定的配方文件不存在。", abs)
		}
		return Entry{}, apperr.Wrap(apperr.CodeInvalidPath, "无法读取配方文件（请确认文件为普通文本且不超过 1 MiB）。", abs, err)
	}
	doc, err := ParseYAML(raw)
	if err != nil {
		return Entry{}, err
	}
	baseID := strings.TrimSuffix(filepath.Base(abs), filepath.Ext(abs))
	id := s.nextUniqueID(baseID)
	if id == "" {
		id = s.nextUniqueID(doc.Meta.Name)
	}
	return s.SaveDocument(id, doc)
}

// ExportFile writes a stored recipe YAML to destPath atomically.
func (s *Store) ExportFile(id, destPath string) (string, error) {
	entry, err := s.Get(id)
	if err != nil {
		return "", err
	}
	if strings.TrimSpace(destPath) == "" {
		return "", apperr.New(apperr.CodeInvalidPath, "导出目标路径不能为空。", "")
	}
	abs, err := filepath.Abs(filepath.Clean(destPath))
	if err != nil {
		return "", apperr.Wrap(apperr.CodeInvalidPath, "无法解析导出目标路径。", destPath, err)
	}
	if err := os.MkdirAll(filepath.Dir(abs), 0755); err != nil {
		return "", apperr.Wrap(apperr.CodeStateSaveFailed, "无法创建导出目标目录。", abs, err)
	}
	if err := writeAtomicFile(abs, []byte(entry.RawYAML), 0644); err != nil {
		return "", apperr.Wrap(apperr.CodeStateSaveFailed, "无法写入导出的配方文件。", abs, err)
	}
	return abs, nil
}

func (s *Store) nextUniqueID(seed string) string {
	base := sanitizeSlug(seed)
	if base == "" {
		base = "recipe-" + time.Now().Format("20060102-150405")
	}
	candidate := base
	for i := 2; i < 1000; i++ {
		_, errYAML := os.Lstat(filepath.Join(s.rootDir, candidate+".yaml"))
		_, errYML := os.Lstat(filepath.Join(s.rootDir, candidate+".yml"))
		if os.IsNotExist(errYAML) && os.IsNotExist(errYML) {
			return candidate
		}
		candidate = fmt.Sprintf("%s-%d", base, i)
	}
	return fmt.Sprintf("%s-%d", base, time.Now().Unix())
}

func validateRecipeID(id string) (string, error) {
	trimmed := strings.TrimSpace(id)
	if trimmed == "" || trimmed == "." || trimmed == ".." {
		return "", apperr.New(apperr.CodeInvalidPath, "配方 ID 无效。", id)
	}
	if strings.ContainsAny(trimmed, "/\\:*?\"<>|\x00\r\n") || strings.Contains(trimmed, "..") {
		return "", apperr.New(apperr.CodeInvalidPath, "配方 ID 包含非法路径字符。", id)
	}
	return trimmed, nil
}

func sanitizeSlug(input string) string {
	var b strings.Builder
	prevDash := false
	for _, r := range strings.TrimSpace(input) {
		switch {
		case unicode.IsLetter(r) || unicode.IsDigit(r):
			b.WriteRune(unicode.ToLower(r))
			prevDash = false
		case r == '-' || r == '_' || unicode.IsSpace(r):
			if b.Len() > 0 && !prevDash {
				b.WriteByte('-')
				prevDash = true
			}
		}
		if b.Len() >= 64 {
			break
		}
	}
	return strings.Trim(b.String(), "-")
}

func readBoundedFile(path string, maxBytes int64) ([]byte, error) {
	info, err := os.Lstat(path)
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() {
		return nil, fmt.Errorf("not a regular file: %s", path)
	}
	if info.Size() > maxBytes {
		return nil, fmt.Errorf("file size %d exceeds %d bytes", info.Size(), maxBytes)
	}
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, maxBytes+1))
	if err != nil {
		return nil, err
	}
	if int64(len(data)) > maxBytes {
		return nil, fmt.Errorf("file exceeds %d bytes", maxBytes)
	}
	return data, nil
}

func writeAtomicFile(dest string, data []byte, perm os.FileMode) error {
	dir := filepath.Dir(dest)
	tmp, err := os.CreateTemp(dir, ".recipe-*.tmp")
	if err != nil {
		return err
	}
	tmpPath := tmp.Name()
	ok := false
	defer func() {
		if !ok {
			_ = os.Remove(tmpPath)
		}
	}()
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	_ = os.Chmod(tmpPath, perm)
	if err := os.Rename(tmpPath, dest); err != nil {
		return err
	}
	ok = true
	return nil
}
