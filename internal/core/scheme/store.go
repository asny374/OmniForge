package scheme

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"

	"gopkg.in/yaml.v3"

	"omniforge/internal/core/apperr"
)

const maxSchemeFileBytes = 1 << 20 // 1 MiB

// BuiltinDefinition describes an embedded read-only builtin scheme.
type BuiltinDefinition struct {
	ID       string
	FileName string // relative to schemes/ directory, e.g. "xiaomi-fastboot.yaml"
	RawYAML  []byte
}

type activeStateFile struct {
	SchemaVersion  int    `yaml:"schema_version"`
	ActiveSchemeID string `yaml:"active_scheme_id"`
}

// Store manages builtin read-only schemes and user-editable schemes under <dataRoot>/schemes.
type Store struct {
	mu       sync.RWMutex
	dir      string
	builtins []BuiltinDefinition
}

// Dir returns the root directory storing scheme YAML files.
func (s *Store) Dir() string {
	return s.dir
}

// ListCorruptedFiles scans schemes/user/ and returns filenames of corrupted YAML files that
// are skipped during List() so callers can surface clear warnings without failing the list.
func isSchemeYAMLFile(name string) bool {
	low := strings.ToLower(name)
	return strings.HasSuffix(low, ".yaml") || strings.HasSuffix(low, ".yml")
}

func (s *Store) ListCorruptedFiles() []string {
	s.mu.RLock()
	defer s.mu.RUnlock()
	userDir := filepath.Join(s.dir, "user")
	dirEntries, err := os.ReadDir(userDir)
	if err != nil {
		return nil
	}
	var bad []string
	for _, de := range dirEntries {
		if de.IsDir() || !isSchemeYAMLFile(de.Name()) {
			continue
		}
		id := strings.TrimSuffix(de.Name(), filepath.Ext(de.Name()))
		if !safeIDRe.MatchString(id) || s.isBuiltinID(id) {
			continue
		}
		fullPath := filepath.Join(userDir, de.Name())
		raw, err := readBoundedFile(fullPath, maxSchemeFileBytes)
		if err != nil {
			bad = append(bad, de.Name())
			continue
		}
		if _, err := ParseYAML(raw); err != nil {
			bad = append(bad, de.Name())
		}
	}
	return bad
}

var safeIDRe = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9_-]{0,63}$`)

// NewStore opens or initializes the scheme storage directory.
func NewStore(schemesDir string, builtins []BuiltinDefinition) (*Store, error) {
	abs, err := filepath.Abs(schemesDir)
	if err != nil {
		return nil, err
	}
	s := &Store{
		dir:      abs,
		builtins: slices.Clone(builtins),
	}
	if err := s.EnsureBuiltins(); err != nil {
		return nil, err
	}
	return s, nil
}

// EnsureBuiltins installs missing builtin scheme YAML files without overwriting user copies.
func (s *Store) EnsureBuiltins() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := os.MkdirAll(filepath.Join(s.dir, "user"), 0755); err != nil {
		return apperr.Wrap(apperr.CodeStateSaveFailed, "无法创建方案存储目录。", s.dir, err)
	}
	root, err := os.OpenRoot(s.dir)
	if err != nil {
		return err
	}
	defer root.Close()
	for _, b := range s.builtins {
		f, err := root.OpenFile(b.FileName, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0644)
		if os.IsExist(err) {
			continue
		}
		if err != nil {
			return apperr.Wrap(apperr.CodeStateSaveFailed, "无法写入内置方案文件。", b.FileName, err)
		}
		_, writeErr := f.Write(b.RawYAML)
		closeErr := f.Close()
		if writeErr != nil {
			_ = root.Remove(b.FileName)
			return writeErr
		}
		if closeErr != nil {
			return closeErr
		}
	}
	return nil
}

// List returns all builtin and user schemes, flagging active selection and builtin update notices.
func (s *Store) List() ([]Entry, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.listLocked()
}

func (s *Store) listLocked() ([]Entry, error) {
	activeID := s.readActiveIDLocked()
	builtinVersions := make(map[string]string, len(s.builtins))
	var entries []Entry

	for _, b := range s.builtins {
		doc, err := ParseYAML(b.RawYAML)
		if err != nil {
			return nil, err
		}
		builtinVersions[b.ID] = doc.Meta.Version
		sum := sha256.Sum256(b.RawYAML)
		entries = append(entries, Entry{
			ID:         b.ID,
			Builtin:    true,
			ReadOnly:   true,
			Active:     activeID == b.ID,
			Source:     "builtin",
			SourceHash: hex.EncodeToString(sum[:]),
			Path:       filepath.Join(s.dir, b.FileName),
			Document:   doc,
			RawYAML:    string(b.RawYAML),
		})
	}

	userDir := filepath.Join(s.dir, "user")
	dirEntries, err := os.ReadDir(userDir)
	if err != nil && !os.IsNotExist(err) {
		return nil, apperr.Wrap(apperr.CodeStateSaveFailed, "无法读取用户方案目录。", userDir, err)
	}
	var userItems []Entry
	seenUserID := make(map[string]bool)
	// Sort dir entries so .yaml deterministically takes precedence over .yml on same-stem collision.
	slices.SortFunc(dirEntries, func(a, b os.DirEntry) int { return strings.Compare(a.Name(), b.Name()) })
	for _, de := range dirEntries {
		if de.IsDir() || !isSchemeYAMLFile(de.Name()) {
			continue
		}
		id := strings.TrimSuffix(de.Name(), filepath.Ext(de.Name()))
		if !safeIDRe.MatchString(id) || s.isBuiltinID(id) || seenUserID[id] {
			continue
		}
		fullPath := filepath.Join(userDir, de.Name())
		raw, err := readBoundedFile(fullPath, maxSchemeFileBytes)
		if err != nil {
			continue
		}
		doc, err := ParseYAML(raw)
		if err != nil {
			continue
		}
		seenUserID[id] = true
		sum := sha256.Sum256(raw)
		srcKind := strings.ToLower(strings.TrimSpace(doc.Meta.Source))
		if srcKind != "imported" && srcKind != "user" {
			srcKind = "user"
		}
		srcHash := hex.EncodeToString(sum[:])
		entry := Entry{
			ID:         id,
			Builtin:    false,
			ReadOnly:   false,
			Active:     activeID == id,
			Source:     srcKind,
			SourceHash: srcHash,
			Path:       fullPath,
			Document:   doc,
			RawYAML:    string(raw),
		}
		if baseID := doc.Meta.DerivedFromBuiltin; baseID != "" {
			if latest, ok := builtinVersions[baseID]; ok && latest != "" && latest != doc.Meta.DerivedBuiltinVersion {
				entry.BuiltinUpdateAvailable = true
				entry.LatestBuiltinVersion = latest
			}
		}
		userItems = append(userItems, entry)
	}
	slices.SortFunc(userItems, func(a, b Entry) int { return strings.Compare(a.ID, b.ID) })
	entries = append(entries, userItems...)
	return entries, nil
}

// Get retrieves one scheme by ID.
func (s *Store) Get(id string) (Entry, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	entries, err := s.listLocked()
	if err != nil {
		return Entry{}, err
	}
	for _, e := range entries {
		if e.ID == id {
			return e, nil
		}
	}
	return Entry{}, apperr.New(apperr.CodeFileNotFound, "未找到指定的方案。", id)
}

// SaveUserYAML validates YAML and saves it as a user scheme. If id is empty or
// matches a builtin scheme ID, a new user scheme ID is allocated automatically
// (copy-on-edit builtin protection, Spec Section 4).
func (s *Store) SaveUserYAML(id string, rawYAML []byte) (Entry, error) {
	if len(rawYAML) > maxSchemeFileBytes {
		return Entry{}, apperr.New(apperr.CodeConfigParseFailed, "方案文件超过 1 MiB 上限。", fmt.Sprintf("bytes=%d", len(rawYAML)))
	}
	doc, err := ParseYAML(rawYAML)
	if err != nil {
		return Entry{}, err
	}
	return s.saveUserLockedEntry(id, doc, rawYAML)
}

// SaveUserDocument validates and serializes a structured Document as a user scheme.
func (s *Store) SaveUserDocument(id string, doc Document) (Entry, error) {
	raw, err := RenderYAML(doc)
	if err != nil {
		return Entry{}, err
	}
	return s.saveUserLockedEntry(id, doc, raw)
}

func (s *Store) saveUserLockedEntry(id string, doc Document, rawYAML []byte) (Entry, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	targetID := strings.TrimSpace(id)
	if targetID == "" || s.isBuiltinID(targetID) {
		if s.isBuiltinID(targetID) {
			// Builtin copy-on-edit protection: never overwrite builtin!
			if doc.Meta.DerivedFromBuiltin == "" {
				doc.Meta.DerivedFromBuiltin = targetID
				for _, b := range s.builtins {
					if b.ID == targetID {
						if bDoc, err := ParseYAML(b.RawYAML); err == nil {
							doc.Meta.DerivedBuiltinVersion = bDoc.Meta.Version
						}
					}
				}
			}
			if strings.EqualFold(doc.Meta.Author, "builtin") {
				doc.Meta.Author = "user"
			}
			var err error
			rawYAML, err = RenderYAML(doc)
			if err != nil {
				return Entry{}, err
			}
		}
		targetID = generateUserSchemeID(doc.Meta.Name)
	}
	if !safeIDRe.MatchString(targetID) {
		return Entry{}, apperr.New(apperr.CodeInvalidPath, "方案标识仅支持字母、数字、连字符和下划线。", targetID)
	}
	userDir := filepath.Join(s.dir, "user")
	if err := os.MkdirAll(userDir, 0755); err != nil {
		return Entry{}, apperr.Wrap(apperr.CodeStateSaveFailed, "无法创建用户方案目录。", userDir, err)
	}
	targetPath := filepath.Join(userDir, targetID+".yaml")
	if err := atomicWriteFile(targetPath, rawYAML); err != nil {
		return Entry{}, apperr.Wrap(apperr.CodeStateSaveFailed, "无法保存用户方案文件。", targetPath, err)
	}
	// Remove stale .yml twin if an older migration left targetID.yml alongside targetID.yaml.
	_ = os.Remove(filepath.Join(userDir, targetID+".yml"))
	entries, err := s.listLocked()
	if err != nil {
		return Entry{}, err
	}
	for _, e := range entries {
		if e.ID == targetID {
			return e, nil
		}
	}
	return Entry{}, apperr.New(apperr.CodeStateSaveFailed, "保存用户方案后无法回读。", targetID)
}

// CloneBuiltin duplicates a builtin scheme into an editable user scheme.
func (s *Store) CloneBuiltin(builtinID, customName string) (Entry, error) {
	s.mu.RLock()
	var found *BuiltinDefinition
	for i := range s.builtins {
		if s.builtins[i].ID == builtinID {
			found = &s.builtins[i]
			break
		}
	}
	s.mu.RUnlock()
	if found == nil {
		return Entry{}, apperr.New(apperr.CodeFileNotFound, "未找到指定的内置方案。", builtinID)
	}
	src, err := ParseYAML(found.RawYAML)
	if err != nil {
		return Entry{}, err
	}
	cloned := CloneAsUser(src, builtinID, customName)
	return s.SaveUserDocument("", cloned)
}

// ImportFile reads an external YAML file, validates it, tags provenance ("imported" + SHA-256), and saves it as a user scheme.
func (s *Store) ImportFile(sourcePath string) (Entry, error) {
	raw, err := readBoundedFile(sourcePath, maxSchemeFileBytes)
	if err != nil {
		return Entry{}, apperr.Wrap(apperr.CodeInvalidPath, "无法读取要导入的方案文件（或文件超过 1 MiB）。", sourcePath, err)
	}
	doc, err := ParseYAML(raw)
	if err != nil {
		return Entry{}, err
	}
	sum := sha256.Sum256(raw)
	doc.Meta.Source = "imported"
	doc.Meta.SourceHash = hex.EncodeToString(sum[:])
	return s.SaveUserDocument("", doc)
}

// ExportFile writes a scheme's YAML content to destPath atomically.
func (s *Store) ExportFile(id, destPath string) (string, error) {
	entry, err := s.Get(id)
	if err != nil {
		return "", err
	}
	if strings.TrimSpace(destPath) == "" {
		return "", apperr.New(apperr.CodeInvalidPath, "请指定方案导出路径。", "")
	}
	abs, err := filepath.Abs(destPath)
	if err != nil {
		return "", err
	}
	if err := os.MkdirAll(filepath.Dir(abs), 0755); err != nil {
		return "", apperr.Wrap(apperr.CodeStateSaveFailed, "无法创建导出目录。", abs, err)
	}
	if err := atomicWriteFile(abs, []byte(entry.RawYAML)); err != nil {
		return "", apperr.Wrap(apperr.CodeStateSaveFailed, "无法导出方案文件。", abs, err)
	}
	return abs, nil
}

// DeleteUser removes a user scheme. Builtin schemes are strictly protected.
func (s *Store) DeleteUser(id string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.isBuiltinID(id) {
		return apperr.New(apperr.CodeBlocked, "内置方案受只读保护，不可删除。", id)
	}
	if !safeIDRe.MatchString(id) {
		return apperr.New(apperr.CodeInvalidPath, "无效的用户方案标识。", id)
	}
	targetYAML := filepath.Join(s.dir, "user", id+".yaml")
	targetYML := filepath.Join(s.dir, "user", id+".yml")
	removed := false
	for _, target := range []string{targetYAML, targetYML} {
		err := os.Remove(target)
		if err == nil {
			removed = true
		} else if !os.IsNotExist(err) {
			return apperr.Wrap(apperr.CodeStateSaveFailed, "无法删除用户方案文件。", target, err)
		}
	}
	if !removed {
		return apperr.New(apperr.CodeFileNotFound, "未找到要删除的用户方案。", id)
	}
	if s.readActiveIDLocked() == id {
		_ = s.writeActiveIDLocked("")
	}
	return nil
}

// SetActive persists the active scheme ID ("" clears active scheme).
func (s *Store) SetActive(id string) (*Entry, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if strings.TrimSpace(id) == "" {
		if err := s.writeActiveIDLocked(""); err != nil {
			return nil, err
		}
		return nil, nil
	}
	entries, err := s.listLocked()
	if err != nil {
		return nil, err
	}
	var target *Entry
	for i := range entries {
		if entries[i].ID == id {
			e := entries[i]
			e.Active = true
			target = &e
			break
		}
	}
	if target == nil {
		return nil, apperr.New(apperr.CodeFileNotFound, "无法激活不存在的方案。", id)
	}
	if err := s.writeActiveIDLocked(id); err != nil {
		return nil, err
	}
	return target, nil
}

// Active returns the currently active scheme entry, if any.
func (s *Store) Active() (*Entry, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	activeID := s.readActiveIDLocked()
	if activeID == "" {
		return nil, nil
	}
	entries, err := s.listLocked()
	if err != nil {
		return nil, err
	}
	for i := range entries {
		if entries[i].ID == activeID {
			e := entries[i]
			return &e, nil
		}
	}
	return nil, nil
}

func (s *Store) isBuiltinID(id string) bool {
	for _, b := range s.builtins {
		if b.ID == id {
			return true
		}
	}
	return false
}

func (s *Store) readActiveIDLocked() string {
	raw, err := os.ReadFile(filepath.Join(s.dir, "active.yaml"))
	if err != nil {
		return ""
	}
	var st activeStateFile
	if yaml.Unmarshal(raw, &st) != nil || st.SchemaVersion != CurrentSchemaVersion {
		return ""
	}
	return strings.TrimSpace(st.ActiveSchemeID)
}

func (s *Store) writeActiveIDLocked(id string) error {
	raw, err := yaml.Marshal(activeStateFile{
		SchemaVersion:  CurrentSchemaVersion,
		ActiveSchemeID: strings.TrimSpace(id),
	})
	if err != nil {
		return err
	}
	return atomicWriteFile(filepath.Join(s.dir, "active.yaml"), raw)
}

func generateUserSchemeID(name string) string {
	var slug strings.Builder
	for _, r := range strings.ToLower(name) {
		switch {
		case (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9'):
			slug.WriteRune(r)
		case r == '-' || r == '_' || r == ' ':
			if slug.Len() > 0 && slug.String()[slug.Len()-1] != '-' {
				slug.WriteByte('-')
			}
		}
		if slug.Len() >= 24 {
			break
		}
	}
	prefix := strings.Trim(slug.String(), "-")
	if prefix == "" {
		prefix = "scheme"
	}
	var rnd [4]byte
	_, _ = rand.Read(rnd[:])
	return fmt.Sprintf("user-%s-%s", prefix, hex.EncodeToString(rnd[:]))
}

func readBoundedFile(p string, limit int64) ([]byte, error) {
	f, err := os.Open(p)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil || !st.Mode().IsRegular() || st.Size() > limit {
		return nil, fmt.Errorf("invalid or oversized file")
	}
	raw, err := io.ReadAll(io.LimitReader(f, limit+1))
	if err != nil {
		return nil, err
	}
	if int64(len(raw)) > limit {
		return nil, fmt.Errorf("oversized file")
	}
	return raw, nil
}

func atomicWriteFile(path string, data []byte) error {
	dir := filepath.Dir(path)
	tmp, err := os.CreateTemp(dir, ".scheme-*.tmp")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	ok := false
	defer func() {
		if !ok {
			_ = os.Remove(tmpName)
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
	if err := os.Rename(tmpName, path); err != nil {
		bak := fmt.Sprintf("%s.swapbak-%d", path, time.Now().UnixNano())
		moved := false
		if _, stErr := os.Lstat(path); stErr == nil {
			if mvErr := os.Rename(path, bak); mvErr != nil {
				return mvErr
			}
			moved = true
		}
		if err2 := os.Rename(tmpName, path); err2 != nil {
			if moved {
				_ = os.Rename(bak, path)
			}
			return err2
		}
		if moved {
			_ = os.Remove(bak)
		}
	}
	ok = true
	return nil
}
