package debloat

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"

	"gopkg.in/yaml.v3"

	"omniforge/internal/core/apperr"
)

const (
	// MaxPresetFileBytes caps imported/stored debloat preset files at 2 MiB.
	MaxPresetFileBytes = 2 << 20
)

// Preset represents a reusable user-defined debloat selection preset persisted as YAML.
type Preset struct {
	ID           string   `json:"id" yaml:"id"`
	Name         string   `json:"name" yaml:"name"`
	Description  string   `json:"description,omitempty" yaml:"description,omitempty"`
	Mode         string   `json:"mode,omitempty" yaml:"mode,omitempty"`
	Packages     []string `json:"packages,omitempty" yaml:"packages,omitempty"`
	RelPaths     []string `json:"relPaths,omitempty" yaml:"relPaths,omitempty"`
	ReplacePaths []string `json:"replacePaths,omitempty" yaml:"replacePaths,omitempty"`
	UpdatedAt    string   `json:"updatedAt" yaml:"updatedAt"`
}

// PresetStore persists custom debloat presets as YAML files under a directory
// (typically <dataRoot>/debloat-presets/).
type PresetStore struct {
	dir string
}

// NewPresetStore returns a PresetStore anchored at dir.
func NewPresetStore(dir string) *PresetStore {
	clean := strings.TrimSpace(dir)
	if clean != "" {
		if abs, err := filepath.Abs(filepath.Clean(clean)); err == nil {
			clean = abs
		} else {
			clean = filepath.Clean(clean)
		}
	}
	return &PresetStore{dir: clean}
}

// RootDir returns the directory backing this PresetStore.
func (s *PresetStore) RootDir() string {
	return s.dir
}

var (
	presetIDRegexp    = regexp.MustCompile(`^[a-zA-Z0-9._-]+$`)
	packageNameRegexp = regexp.MustCompile(`^[a-zA-Z][a-zA-Z0-9_]*(\.[a-zA-Z0-9_]+)+$`)
	nonPackageExts    = map[string]bool{
		".apk":  true,
		".apex": true,
		".capex": true,
		".zip":  true,
		".img":  true,
		".so":   true,
		".odex": true,
		".vdex": true,
		".art":  true,
		".xml":  true,
		".json": true,
		".yaml": true,
		".yml":  true,
		".txt":  true,
		".prop": true,
	}
)

// List returns all valid presets stored in the directory, sorted by Name (ascending,
// case-insensitive) and then UpdatedAt (descending).
func (s *PresetStore) List() ([]Preset, error) {
	if s.dir == "" {
		return nil, apperr.New(apperr.CodeInvalidPath, "精简方案存储目录不能为空。", "")
	}
	dirEntries, err := os.ReadDir(s.dir)
	if err != nil {
		if os.IsNotExist(err) {
			return []Preset{}, nil
		}
		return nil, apperr.Wrap(apperr.CodeStateSaveFailed, "无法读取自定义精简方案目录。", s.dir, err)
	}
	presets := make([]Preset, 0, len(dirEntries))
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
		p, err := s.Get(id)
		if err != nil {
			continue
		}
		presets = append(presets, p)
	}
	slices.SortFunc(presets, func(a, b Preset) int {
		if cmp := strings.Compare(strings.ToLower(a.Name), strings.ToLower(b.Name)); cmp != 0 {
			return cmp
		}
		if cmp := strings.Compare(a.Name, b.Name); cmp != 0 {
			return cmp
		}
		if cmp := strings.Compare(b.UpdatedAt, a.UpdatedAt); cmp != 0 {
			return cmp
		}
		return strings.Compare(a.ID, b.ID)
	})
	return presets, nil
}

// Get loads a single preset by its validated local ID.
func (s *PresetStore) Get(id string) (Preset, error) {
	if s.dir == "" {
		return Preset{}, apperr.New(apperr.CodeInvalidPath, "精简方案存储目录不能为空。", "")
	}
	safeID, err := validatePresetID(id)
	if err != nil {
		return Preset{}, err
	}
	fullPath, err := s.resolvePresetPath(safeID)
	if err != nil {
		return Preset{}, err
	}
	raw, err := readBoundedPresetFile(fullPath, MaxPresetFileBytes)
	if err != nil {
		if os.IsNotExist(err) {
			return Preset{}, apperr.New(apperr.CodeFileNotFound, "未找到指定的自定义精简方案。", safeID)
		}
		return Preset{}, apperr.Wrap(apperr.CodeStateSaveFailed, "无法读取自定义精简方案文件。", fullPath, err)
	}
	var p Preset
	if err := yaml.Unmarshal(raw, &p); err != nil {
		return Preset{}, apperr.Wrap(apperr.CodeConfigParseFailed, "自定义精简方案 YAML 解析失败。", fullPath, err)
	}
	p.ID = safeID
	p.Name = strings.TrimSpace(p.Name)
	if p.Name == "" {
		p.Name = safeID
	}
	p.Description = strings.TrimSpace(p.Description)
	p.Mode = strings.ToLower(strings.TrimSpace(p.Mode))
	p.Packages = normalizeUniquePackages(p.Packages)
	p.RelPaths = normalizeUniqueRelPaths(p.RelPaths)
	p.ReplacePaths = normalizeUniqueReplacePaths(p.ReplacePaths)
	return p, nil
}

// Save validates, normalizes, and atomically persists a Preset as <dir>/<id>.yaml.
func (s *PresetStore) Save(p Preset) (Preset, error) {
	if s.dir == "" {
		return Preset{}, apperr.New(apperr.CodeInvalidPath, "精简方案存储目录不能为空。", "")
	}
	p.Name = strings.TrimSpace(p.Name)
	if p.Name == "" {
		return Preset{}, apperr.New(apperr.CodeInvalidPath, "自定义精简方案名称不能为空。", "")
	}
	p.Description = strings.TrimSpace(p.Description)
	p.Mode = strings.ToLower(strings.TrimSpace(p.Mode))
	if p.Mode != "" {
		validMode, err := ValidateMode(p.Mode)
		if err != nil {
			return Preset{}, err
		}
		p.Mode = validMode
	}
	p.Packages = normalizeUniquePackages(p.Packages)
	p.RelPaths = normalizeUniqueRelPaths(p.RelPaths)
	p.ReplacePaths = normalizeUniqueReplacePaths(p.ReplacePaths)
	if len(p.Packages)+len(p.RelPaths)+len(p.ReplacePaths) == 0 {
		return Preset{}, apperr.New(apperr.CodeInvalidPath, "自定义精简方案至少需要包含一个应用包名、相对目录或挂载路径。", "")
	}

	if err := os.MkdirAll(s.dir, 0755); err != nil {
		return Preset{}, apperr.Wrap(apperr.CodeStateSaveFailed, "无法创建自定义精简方案目录。", s.dir, err)
	}

	rawID := strings.TrimSpace(p.ID)
	if rawID == "" {
		p.ID = s.nextUniqueID(p.Name)
	} else {
		safeID, err := validatePresetID(rawID)
		if err != nil {
			return Preset{}, err
		}
		p.ID = safeID
	}
	p.UpdatedAt = time.Now().Format(time.RFC3339)

	data, err := ExportYAML(p)
	if err != nil {
		return Preset{}, err
	}
	dest := filepath.Join(s.dir, p.ID+".yaml")
	if err := writePresetAtomicFile(dest, data, 0644); err != nil {
		return Preset{}, apperr.Wrap(apperr.CodeStateSaveFailed, "无法保存自定义精简方案文件。", dest, err)
	}
	_ = os.Remove(filepath.Join(s.dir, p.ID+".yml"))
	return p, nil
}

// Delete removes a stored preset by ID. Returns (true, nil) if removed, (false, nil)
// if not present, or (false, err) if id is invalid or removal fails.
func (s *PresetStore) Delete(id string) (bool, error) {
	if s.dir == "" {
		return false, apperr.New(apperr.CodeInvalidPath, "精简方案存储目录不能为空。", "")
	}
	safeID, err := validatePresetID(id)
	if err != nil {
		return false, err
	}
	removed := false
	for _, ext := range []string{".yaml", ".yml"} {
		candidate := filepath.Join(s.dir, safeID+ext)
		info, statErr := os.Lstat(candidate)
		if os.IsNotExist(statErr) {
			continue
		}
		if statErr != nil {
			return removed, apperr.Wrap(apperr.CodeStateSaveFailed, "无法检查精简方案文件状态。", candidate, statErr)
		}
		if !info.Mode().IsRegular() {
			return removed, apperr.New(apperr.CodeInvalidPath, "精简方案目标不是普通文件，已拒绝删除。", candidate)
		}
		if err := os.Remove(candidate); err != nil {
			return removed, apperr.Wrap(apperr.CodeStateSaveFailed, "无法删除自定义精简方案文件。", candidate, err)
		}
		removed = true
	}
	return removed, nil
}

// ExportFile writes a stored preset as YAML atomically to destPath.
func (s *PresetStore) ExportFile(id, destPath string) (string, error) {
	p, err := s.Get(id)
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
	data, err := ExportYAML(p)
	if err != nil {
		return "", err
	}
	if err := os.MkdirAll(filepath.Dir(abs), 0755); err != nil {
		return "", apperr.Wrap(apperr.CodeStateSaveFailed, "无法创建导出目标目录。", abs, err)
	}
	if err := writePresetAtomicFile(abs, data, 0644); err != nil {
		return "", apperr.Wrap(apperr.CodeStateSaveFailed, "无法写入导出的精简方案文件。", abs, err)
	}
	return abs, nil
}

// ImportBytes parses a preset from OmniForge Preset YAML/JSON, OmniForge ChecklistDocument
// YAML/JSON, or a plain-text list (.txt, e.g. UAD-ng selection_export.txt).
func (s *PresetStore) ImportBytes(raw []byte, fallbackName string) (Preset, error) {
	return ImportBytes(raw, fallbackName)
}

// ExportYAML serializes a Preset into human-readable YAML.
func (s *PresetStore) ExportYAML(p Preset) ([]byte, error) {
	return ExportYAML(p)
}

type importChecklistApp struct {
	PackageName     string `json:"packageName" yaml:"package_name"`
	PackageNameAlt  string `json:"package_name" yaml:"packageName"`
	RelPath         string `json:"relPath" yaml:"rel_path"`
	RelPathAlt      string `json:"rel_path" yaml:"relPath"`
	SystemMountPath string `json:"systemMountPath" yaml:"system_mount_path"`
	SystemMountAlt  string `json:"system_mount_path" yaml:"systemMountPath"`
}

type importEnvelope struct {
	ID              string               `json:"id" yaml:"id"`
	Name            string               `json:"name" yaml:"name"`
	Description     string               `json:"description" yaml:"description"`
	Mode            string               `json:"mode" yaml:"mode"`
	Partition       string               `json:"partition" yaml:"partition"`
	UpdatedAt       string               `json:"updatedAt" yaml:"updatedAt"`
	UpdatedAtAlt    string               `json:"updated_at" yaml:"updated_at"`
	Packages        []string             `json:"packages" yaml:"packages"`
	RelPaths        []string             `json:"relPaths" yaml:"relPaths"`
	RelPathsAlt     []string             `json:"rel_paths" yaml:"rel_paths"`
	ReplacePaths    []string             `json:"replacePaths" yaml:"replacePaths"`
	ReplacePathsAlt []string             `json:"replace_paths" yaml:"replace_paths"`
	Apps            []importChecklistApp `json:"apps" yaml:"apps"`
	List            []string             `json:"list" yaml:"list"`
}

// ImportBytes automatically detects and parses:
//  1. OmniForge Preset YAML/JSON (packages / relPaths / replacePaths)
//  2. OmniForge ChecklistDocument YAML/JSON (apps: [{packageName, relPath, systemMountPath}])
//  3. Plain-text list (.txt, e.g. UAD-ng selection_export.txt)
func ImportBytes(raw []byte, fallbackName string) (Preset, error) {
	if len(raw) > MaxPresetFileBytes {
		return Preset{}, apperr.New(apperr.CodeConfigParseFailed, "精简方案文件超过 2 MiB 大小上限。", "")
	}
	trimmed := bytes.TrimSpace(bytes.TrimPrefix(raw, []byte{0xef, 0xbb, 0xbf}))
	if len(trimmed) == 0 {
		return Preset{}, apperr.New(apperr.CodeConfigParseFailed, "精简方案内容为空。", "")
	}

	// 1. JSON object (Preset JSON or ChecklistDocument JSON)
	if trimmed[0] == '{' {
		var env importEnvelope
		if err := json.Unmarshal(trimmed, &env); err != nil {
			return Preset{}, apperr.Wrap(apperr.CodeConfigParseFailed, "精简方案 JSON 格式无效。", "", err)
		}
		return buildPresetFromEnvelope(env, fallbackName)
	}

	// 2. JSON array of strings (["com.foo.bar", "/system/app/Baz"])
	if trimmed[0] == '[' {
		var items []string
		if err := json.Unmarshal(trimmed, &items); err != nil {
			return Preset{}, apperr.Wrap(apperr.CodeConfigParseFailed, "精简方案 JSON 列表格式无效。", "", err)
		}
		return buildPresetFromLines(items, fallbackName)
	}

	// 3. YAML mapping / sequence vs plain-text list
	var node yaml.Node
	if err := yaml.Unmarshal(trimmed, &node); err == nil && len(node.Content) > 0 {
		switch node.Content[0].Kind {
		case yaml.MappingNode:
			var env importEnvelope
			if err := node.Content[0].Decode(&env); err == nil {
				if p, bErr := buildPresetFromEnvelope(env, fallbackName); bErr == nil {
					return p, nil
				} else if hasKnownEnvelopeField(env) {
					return Preset{}, bErr
				}
				// No recognized Preset/Checklist YAML fields matched (e.g. plain-text
				// `package:com.foo.bar` from `adb shell pm list packages`); fall back to lines.
			}
		case yaml.SequenceNode:
			var items []string
			if err := node.Content[0].Decode(&items); err == nil {
				return buildPresetFromLines(items, fallbackName)
			}
		}
	}

	// 4. Plain-text list (.txt, UAD-ng selection_export.txt, `adb pm list packages`, etc.)
	lines := strings.Split(string(trimmed), "\n")
	return buildPresetFromLines(lines, fallbackName)
}

func hasKnownEnvelopeField(env importEnvelope) bool {
	return len(env.Packages) > 0 ||
		len(env.RelPaths) > 0 ||
		len(env.RelPathsAlt) > 0 ||
		len(env.ReplacePaths) > 0 ||
		len(env.ReplacePathsAlt) > 0 ||
		len(env.Apps) > 0 ||
		len(env.List) > 0 ||
		strings.TrimSpace(env.Name) != "" ||
		strings.TrimSpace(env.Mode) != ""
}

func buildPresetFromEnvelope(env importEnvelope, fallbackName string) (Preset, error) {
	packages := append([]string(nil), env.Packages...)
	relPaths := append([]string(nil), env.RelPaths...)
	relPaths = append(relPaths, env.RelPathsAlt...)
	replacePaths := append([]string(nil), env.ReplacePaths...)
	replacePaths = append(replacePaths, env.ReplacePathsAlt...)

	for _, app := range env.Apps {
		if pkg := firstNonEmpty(app.PackageName, app.PackageNameAlt); pkg != "" {
			packages = append(packages, pkg)
		}
		if rel := firstNonEmpty(app.RelPath, app.RelPathAlt); rel != "" {
			relPaths = append(relPaths, rel)
		}
		if mp := firstNonEmpty(app.SystemMountPath, app.SystemMountAlt); mp != "" {
			replacePaths = append(replacePaths, mp)
		}
	}
	for _, entry := range env.List {
		classifyPlainEntry(entry, &packages, &relPaths, &replacePaths)
	}

	name := strings.TrimSpace(env.Name)
	if name == "" {
		name = strings.TrimSpace(fallbackName)
	}
	if name == "" {
		if part := strings.TrimSpace(env.Partition); part != "" {
			name = fmt.Sprintf("精简清单 (%s)", part)
		} else {
			name = "导入的精简方案"
		}
	}

	mode := strings.ToLower(strings.TrimSpace(env.Mode))
	if mode != "" {
		validMode, err := ValidateMode(mode)
		if err != nil {
			return Preset{}, err
		}
		mode = validMode
	}

	p := Preset{
		Name:         name,
		Description:  strings.TrimSpace(env.Description),
		Mode:         mode,
		Packages:     normalizeUniquePackages(packages),
		RelPaths:     normalizeUniqueRelPaths(relPaths),
		ReplacePaths: normalizeUniqueReplacePaths(replacePaths),
		UpdatedAt:    firstNonEmpty(env.UpdatedAt, env.UpdatedAtAlt),
	}
	if safeID, err := validatePresetID(env.ID); err == nil {
		p.ID = safeID
	}
	if len(p.Packages)+len(p.RelPaths)+len(p.ReplacePaths) == 0 {
		return Preset{}, apperr.New(apperr.CodeConfigParseFailed, "导入的精简方案未包含任何有效的应用包名、相对目录或挂载路径。", "")
	}
	if p.UpdatedAt == "" {
		p.UpdatedAt = time.Now().Format(time.RFC3339)
	}
	return p, nil
}

func buildPresetFromLines(lines []string, fallbackName string) (Preset, error) {
	var packages, relPaths, replacePaths []string
	for _, rawLine := range lines {
		line := strings.TrimSpace(strings.TrimRight(rawLine, "\r"))
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		if idx := strings.Index(line, " #"); idx >= 0 {
			line = strings.TrimSpace(line[:idx])
		} else if idx := strings.Index(line, "\t#"); idx >= 0 {
			line = strings.TrimSpace(line[:idx])
		}
		if line == "" {
			continue
		}
		classifyPlainEntry(line, &packages, &relPaths, &replacePaths)
	}
	name := strings.TrimSpace(fallbackName)
	if name == "" {
		name = "导入的精简方案"
	}
	p := Preset{
		Name:         name,
		Packages:     normalizeUniquePackages(packages),
		RelPaths:     normalizeUniqueRelPaths(relPaths),
		ReplacePaths: normalizeUniqueReplacePaths(replacePaths),
		UpdatedAt:    time.Now().Format(time.RFC3339),
	}
	if len(p.Packages)+len(p.RelPaths)+len(p.ReplacePaths) == 0 {
		return Preset{}, apperr.New(apperr.CodeConfigParseFailed, "导入的文本列表未包含任何有效的应用包名、相对目录或挂载路径。", "")
	}
	return p, nil
}

func classifyPlainEntry(entry string, packages, relPaths, replacePaths *[]string) {
	s := strings.TrimSpace(entry)
	if s == "" {
		return
	}
	// Support raw `adb shell pm list packages` (`package:com.foo.bar`) and
	// `pm list packages -f` (`package:/system/app/Foo/Foo.apk=com.foo.bar`) lines.
	if strings.HasPrefix(strings.ToLower(s), "package:") {
		rest := strings.TrimSpace(s[len("package:"):])
		if eq := strings.LastIndexByte(rest, '='); eq > 0 && eq < len(rest)-1 {
			rest = strings.TrimSpace(rest[eq+1:])
		}
		if rest != "" {
			s = rest
		}
	}
	if strings.HasPrefix(s, "/") {
		*replacePaths = append(*replacePaths, s)
		return
	}
	if looksLikePackageName(s) {
		*packages = append(*packages, s)
		return
	}
	*relPaths = append(*relPaths, s)
}

func looksLikePackageName(s string) bool {
	if !packageNameRegexp.MatchString(s) {
		return false
	}
	ext := strings.ToLower(path.Ext(s))
	return !nonPackageExts[ext]
}

// ExportYAML serializes a Preset into human-readable YAML.
func ExportYAML(p Preset) ([]byte, error) {
	var buf bytes.Buffer
	buf.WriteString("# OmniForge 自定义应用精简方案\n")
	enc := yaml.NewEncoder(&buf)
	enc.SetIndent(2)
	if err := enc.Encode(&p); err != nil {
		return nil, apperr.Wrap(apperr.CodeStateSaveFailed, "无法序列化自定义精简方案 YAML。", p.ID, err)
	}
	if err := enc.Close(); err != nil {
		return nil, apperr.Wrap(apperr.CodeStateSaveFailed, "无法完成精简方案 YAML 编码。", p.ID, err)
	}
	return buf.Bytes(), nil
}

func (s *PresetStore) resolvePresetPath(safeID string) (string, error) {
	for _, ext := range []string{".yaml", ".yml"} {
		candidate := filepath.Join(s.dir, safeID+ext)
		if info, err := os.Lstat(candidate); err == nil && info.Mode().IsRegular() {
			return candidate, nil
		}
	}
	return "", apperr.New(apperr.CodeFileNotFound, "未找到指定的自定义精简方案。", safeID)
}

func (s *PresetStore) nextUniqueID(seed string) string {
	base := sanitizePresetSlug(seed)
	if base == "" {
		base = "preset-" + time.Now().Format("20060102-150405")
	}
	candidate := base
	for i := 2; i < 10000; i++ {
		_, errYAML := os.Lstat(filepath.Join(s.dir, candidate+".yaml"))
		_, errYML := os.Lstat(filepath.Join(s.dir, candidate+".yml"))
		if os.IsNotExist(errYAML) && os.IsNotExist(errYML) {
			return candidate
		}
		candidate = fmt.Sprintf("%s-%d", base, i)
	}
	return fmt.Sprintf("%s-%d", base, time.Now().UnixNano())
}

func sanitizePresetSlug(input string) string {
	var b strings.Builder
	prevDash := false
	for _, r := range strings.TrimSpace(input) {
		switch {
		case (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9'):
			b.WriteRune(r)
			prevDash = false
		case r >= 'A' && r <= 'Z':
			b.WriteRune(r + ('a' - 'A'))
			prevDash = false
		case r == '-' || r == '_' || r == ' ' || r == '\t':
			if b.Len() > 0 && !prevDash {
				b.WriteByte('-')
				prevDash = true
			}
		}
		if b.Len() >= 64 {
			break
		}
	}
	return strings.Trim(b.String(), "-._")
}

func validatePresetID(id string) (string, error) {
	trimmed := strings.TrimSpace(id)
	if trimmed == "" || len(trimmed) > 128 {
		return "", apperr.New(apperr.CodeInvalidPath, "精简方案 ID 无效。", id)
	}
	if trimmed == "." || trimmed == ".." || strings.Contains(trimmed, "..") || strings.HasPrefix(trimmed, ".") {
		return "", apperr.New(apperr.CodeInvalidPath, "精简方案 ID 包含非法路径字符。", id)
	}
	if !presetIDRegexp.MatchString(trimmed) || !filepath.IsLocal(trimmed+".yaml") {
		return "", apperr.New(apperr.CodeInvalidPath, "精简方案 ID 仅支持字母、数字、点、下划线与连字符。", id)
	}
	return trimmed, nil
}

func normalizeUniquePackages(inputs []string) []string {
	if len(inputs) == 0 {
		return nil
	}
	seen := make(map[string]bool, len(inputs))
	out := make([]string, 0, len(inputs))
	for _, raw := range inputs {
		v := strings.TrimSpace(raw)
		if v == "" || seen[v] {
			continue
		}
		seen[v] = true
		out = append(out, v)
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

func normalizeUniqueRelPaths(inputs []string) []string {
	if len(inputs) == 0 {
		return nil
	}
	seen := make(map[string]bool, len(inputs))
	out := make([]string, 0, len(inputs))
	for _, raw := range inputs {
		v := strings.TrimSpace(raw)
		if v == "" {
			continue
		}
		v = strings.ReplaceAll(v, "\\", "/")
		v = strings.TrimLeft(v, "/")
		if v == "" {
			continue
		}
		clean := path.Clean(v)
		if clean == "" || clean == "." || clean == ".." || strings.HasPrefix(clean, "../") {
			continue
		}
		if seen[clean] {
			continue
		}
		seen[clean] = true
		out = append(out, clean)
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

func normalizeUniqueReplacePaths(inputs []string) []string {
	if len(inputs) == 0 {
		return nil
	}
	seen := make(map[string]bool, len(inputs))
	out := make([]string, 0, len(inputs))
	for _, raw := range inputs {
		v := strings.TrimSpace(raw)
		if v == "" {
			continue
		}
		v = strings.ReplaceAll(v, "\\", "/")
		if !strings.HasPrefix(v, "/") {
			v = "/" + v
		}
		if hasDotDotSegment(v) {
			continue
		}
		clean := path.Clean(v)
		if clean == "" || clean == "/" {
			continue
		}
		if seen[clean] {
			continue
		}
		seen[clean] = true
		out = append(out, clean)
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

func hasDotDotSegment(p string) bool {
	for _, seg := range strings.Split(p, "/") {
		if seg == ".." {
			return true
		}
	}
	return false
}

func firstNonEmpty(values ...string) string {
	for _, v := range values {
		if s := strings.TrimSpace(v); s != "" {
			return s
		}
	}
	return ""
}

func readBoundedPresetFile(filePath string, maxBytes int64) ([]byte, error) {
	info, err := os.Lstat(filePath)
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() {
		return nil, fmt.Errorf("not a regular file: %s", filePath)
	}
	if info.Size() > maxBytes {
		return nil, fmt.Errorf("file size %d exceeds %d bytes", info.Size(), maxBytes)
	}
	f, err := os.Open(filePath)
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

func writePresetAtomicFile(dest string, data []byte, perm os.FileMode) error {
	dir := filepath.Dir(dest)
	tmp, err := os.CreateTemp(dir, ".preset-*.tmp")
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
