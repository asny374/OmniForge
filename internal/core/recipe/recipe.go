// Package recipe implements Spec Section 3 & Section 5 Modification Recipe
// save, validation, target-layout compatibility precheck, and replay.
//
// This package is pure Go with zero GUI/Wails imports.
package recipe

import (
	"bytes"
	"fmt"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"gopkg.in/yaml.v3"

	"omniforge/internal/core/apperr"
	"omniforge/internal/core/debloat"
	"omniforge/internal/core/propedit"
)

// CurrentSchemaVersion is the supported recipe YAML schema version.
const CurrentSchemaVersion = 1

// Document is the persistent, human-readable modification recipe saved as YAML.
type Document struct {
	SchemaVersion int            `yaml:"schema_version" json:"schemaVersion"`
	Meta          Meta           `yaml:"meta" json:"meta"`
	TargetLayout  TargetLayout   `yaml:"target_layout" json:"targetLayout"`
	PropEdits     []PropEditRule `yaml:"prop_edits,omitempty" json:"propEdits,omitempty"`
	Debloat       *DebloatPlan   `yaml:"debloat,omitempty" json:"debloat,omitempty"`
}

// Meta records recipe provenance and human-readable metadata.
type Meta struct {
	Name          string `yaml:"name" json:"name"`
	Description   string `yaml:"description,omitempty" json:"description,omitempty"`
	CreatedAt     string `yaml:"created_at,omitempty" json:"createdAt,omitempty"`
	SourceModel   string `yaml:"source_model,omitempty" json:"sourceModel,omitempty"`
	SourceVersion string `yaml:"source_version,omitempty" json:"sourceVersion,omitempty"`
}

// TargetLayout defines the target partition/filesystem and file/directory invariants
// required before a recipe is allowed to replay (Spec Section 5).
type TargetLayout struct {
	Partition       string   `yaml:"partition" json:"partition"`
	Filesystem      string   `yaml:"filesystem,omitempty" json:"filesystem,omitempty"`
	RequiredFiles   []string `yaml:"required_files,omitempty" json:"requiredFiles,omitempty"`
	RequiredAppDirs []string `yaml:"required_app_dirs,omitempty" json:"requiredAppDirs,omitempty"`
}

// PropEditRule describes one declarative Android property modification rule.
type PropEditRule struct {
	File   string `yaml:"file" json:"file"`
	Key    string `yaml:"key" json:"key"`
	Value  string `yaml:"value,omitempty" json:"value,omitempty"`
	Delete bool   `yaml:"delete,omitempty" json:"delete,omitempty"`
}

// DebloatPlan describes a replayable debloat selection and execution mode.
type DebloatPlan struct {
	Mode  string   `yaml:"mode" json:"mode"` // "module" | "remove"
	Paths []string `yaml:"paths" json:"paths"`
}

// Entry represents a stored recipe on disk along with its parsed document and raw YAML.
type Entry struct {
	ID       string   `json:"id"`
	Path     string   `json:"path"`
	Document Document `json:"document"`
	RawYAML  string   `json:"rawYaml"`
}

// NormalizePartition normalizes an Android partition name by lowercasing and removing
// A/B slot suffixes (_a / _b) so cross-slot layouts on the same partition remain compatible.
func NormalizePartition(name string) string {
	s := strings.ToLower(strings.TrimSpace(name))
	s = strings.Trim(s, "/")
	s = strings.TrimSuffix(s, "_a")
	s = strings.TrimSuffix(s, "_b")
	return s
}

// NormalizeFilesystem normalizes filesystem identifiers (e.g. erofs, ext4).
func NormalizeFilesystem(fsType string) string {
	return strings.ToLower(strings.TrimSpace(fsType))
}

// ParseYAML decodes and strictly validates a recipe YAML document.
func ParseYAML(data []byte) (Document, error) {
	trimmed := bytes.TrimSpace(data)
	if len(trimmed) == 0 {
		return Document{}, apperr.New(apperr.CodeConfigParseFailed, "配方 YAML 内容为空。", "")
	}
	var doc Document
	dec := yaml.NewDecoder(bytes.NewReader(trimmed))
	dec.KnownFields(true)
	if err := dec.Decode(&doc); err != nil {
		return Document{}, apperr.Wrap(apperr.CodeConfigParseFailed, "配方 YAML 语法或字段无效，请检查格式。", "", err)
	}
	if err := Validate(&doc); err != nil {
		return Document{}, err
	}
	return doc, nil
}

// Validate normalizes and validates a recipe Document in place.
func Validate(doc *Document) error {
	if doc == nil {
		return apperr.New(apperr.CodeConfigParseFailed, "配方对象不能为空。", "")
	}
	if doc.SchemaVersion > CurrentSchemaVersion {
		return apperr.New(
			apperr.CodeSchemaIncompatible,
			fmt.Sprintf("当前版本仅支持 schema_version %d，无法加载 schema_version %d 的配方，请升级 OmniForge。", CurrentSchemaVersion, doc.SchemaVersion),
			fmt.Sprintf("schema_version=%d supported=%d", doc.SchemaVersion, CurrentSchemaVersion),
		)
	}
	if doc.SchemaVersion < 1 {
		return apperr.New(
			apperr.CodeConfigParseFailed,
			"配方缺少有效的 schema_version（必须为 1）。",
			fmt.Sprintf("schema_version=%d", doc.SchemaVersion),
		)
	}

	doc.Meta.Name = strings.TrimSpace(doc.Meta.Name)
	doc.Meta.Description = strings.TrimSpace(doc.Meta.Description)
	doc.Meta.SourceModel = strings.TrimSpace(doc.Meta.SourceModel)
	doc.Meta.SourceVersion = strings.TrimSpace(doc.Meta.SourceVersion)
	if doc.Meta.Name == "" {
		return apperr.New(apperr.CodeConfigParseFailed, "配方名称（meta.name）不能为空。", "")
	}
	if doc.Meta.CreatedAt == "" {
		doc.Meta.CreatedAt = time.Now().Format(time.RFC3339)
	}

	doc.TargetLayout.Partition = NormalizePartition(doc.TargetLayout.Partition)
	if doc.TargetLayout.Partition == "" {
		return apperr.New(apperr.CodeConfigParseFailed, "目标布局分区名（target_layout.partition）不能为空。", "")
	}
	doc.TargetLayout.Filesystem = NormalizeFilesystem(doc.TargetLayout.Filesystem)
	if doc.TargetLayout.Filesystem != "" && doc.TargetLayout.Filesystem != "erofs" && doc.TargetLayout.Filesystem != "ext4" {
		return apperr.New(
			apperr.CodeConfigParseFailed,
			"目标文件系统仅支持 erofs、ext4 或留空。",
			doc.TargetLayout.Filesystem,
		)
	}

	reqFiles, err := normalizeUniqueRelPaths(doc.TargetLayout.RequiredFiles, false)
	if err != nil {
		return err
	}
	doc.TargetLayout.RequiredFiles = reqFiles

	reqAppDirs, err := normalizeUniqueRelPaths(doc.TargetLayout.RequiredAppDirs, false)
	if err != nil {
		return err
	}
	doc.TargetLayout.RequiredAppDirs = reqAppDirs

	cleanEdits := make([]PropEditRule, 0, len(doc.PropEdits))
	for i, rule := range doc.PropEdits {
		normFile, err := NormalizeRelPath(rule.File)
		if err != nil {
			return apperr.Wrap(apperr.CodeInvalidPath, fmt.Sprintf("第 %d 条 Prop 规则的文件路径无效。", i+1), rule.File, err)
		}
		if !looksLikePropName(path.Base(normFile)) {
			return apperr.New(apperr.CodeInvalidPath, fmt.Sprintf("第 %d 条 Prop 规则必须指向 .prop 或 prop.default 文件。", i+1), rule.File)
		}
		key := strings.TrimSpace(rule.Key)
		if !propedit.ValidKey(key) {
			return apperr.New(apperr.CodeConfigParseFailed, fmt.Sprintf("第 %d 条 Prop 规则的属性键名无效：%s", i+1, key), key)
		}
		if strings.ContainsAny(rule.Value, "\r\n\x00") {
			return apperr.New(apperr.CodeConfigParseFailed, fmt.Sprintf("第 %d 条 Prop 规则的属性值包含非法换行或空字符。", i+1), key)
		}
		val := rule.Value
		if rule.Delete {
			val = ""
		}
		cleanEdits = append(cleanEdits, PropEditRule{
			File:   normFile,
			Key:    key,
			Value:  val,
			Delete: rule.Delete,
		})
	}
	doc.PropEdits = cleanEdits

	if doc.Debloat != nil {
		mode, err := debloat.ValidateMode(doc.Debloat.Mode)
		if err != nil {
			return err
		}
		paths, err := normalizeUniqueRelPaths(doc.Debloat.Paths, false)
		if err != nil {
			return err
		}
		if len(paths) == 0 {
			doc.Debloat = nil
		} else {
			doc.Debloat = &DebloatPlan{
				Mode:  mode,
				Paths: paths,
			}
		}
	}

	if len(doc.PropEdits) == 0 && (doc.Debloat == nil || len(doc.Debloat.Paths) == 0) {
		return apperr.New(apperr.CodeConfigParseFailed, "配方至少需要包含一条 Prop 修改规则或一个精简应用路径。", "")
	}

	// Ensure every prop edit file and debloat path is reflected in target layout invariants
	// so compatibility checks and human inspection of the YAML always show complete requirements.
	for _, edit := range doc.PropEdits {
		if !slices.Contains(doc.TargetLayout.RequiredFiles, edit.File) {
			doc.TargetLayout.RequiredFiles = append(doc.TargetLayout.RequiredFiles, edit.File)
		}
	}
	slices.Sort(doc.TargetLayout.RequiredFiles)

	if doc.Debloat != nil {
		for _, p := range doc.Debloat.Paths {
			if !slices.Contains(doc.TargetLayout.RequiredAppDirs, p) {
				doc.TargetLayout.RequiredAppDirs = append(doc.TargetLayout.RequiredAppDirs, p)
			}
		}
		slices.Sort(doc.TargetLayout.RequiredAppDirs)
	}

	return nil
}

// RenderYAML validates and serializes a recipe Document into clean, readable YAML.
func RenderYAML(doc Document) ([]byte, error) {
	if err := Validate(&doc); err != nil {
		return nil, err
	}
	var buf bytes.Buffer
	enc := yaml.NewEncoder(&buf)
	enc.SetIndent(2)
	if err := enc.Encode(doc); err != nil {
		_ = enc.Close()
		return nil, apperr.Wrap(apperr.CodeStateSaveFailed, "无法序列化配方 YAML。", doc.Meta.Name, err)
	}
	if err := enc.Close(); err != nil {
		return nil, apperr.Wrap(apperr.CodeStateSaveFailed, "无法完成配方 YAML 序列化。", doc.Meta.Name, err)
	}
	return buf.Bytes(), nil
}

// NormalizeRelPath validates a worktree-relative POSIX path and rejects traversal,
// drive letters, absolute paths, and unsafe Windows characters.
func NormalizeRelPath(raw string) (string, error) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return "", apperr.New(apperr.CodeInvalidPath, "相对路径不能为空。", raw)
	}
	if strings.ContainsAny(s, "\x00\r\n<>\"|?*:") {
		return "", apperr.New(apperr.CodeInvalidPath, "路径包含非法字符或驱动器前缀。", raw)
	}
	if strings.HasPrefix(s, "/") || strings.HasPrefix(s, "\\") || filepath.IsAbs(s) {
		return "", apperr.New(apperr.CodeInvalidPath, "配方路径必须为工作树内的相对路径，不能使用绝对路径。", raw)
	}
	slashed := strings.ReplaceAll(s, "\\", "/")
	for _, seg := range strings.Split(slashed, "/") {
		if seg == ".." {
			return "", apperr.New(apperr.CodeInvalidPath, "配方路径不允许包含上级目录跳转（..）。", raw)
		}
	}
	cleaned := path.Clean(slashed)
	if cleaned == "." || cleaned == "" || strings.HasPrefix(cleaned, "../") || cleaned == ".." || strings.HasPrefix(cleaned, "/") {
		return "", apperr.New(apperr.CodeInvalidPath, "配方相对路径无效。", raw)
	}
	return cleaned, nil
}

func normalizeUniqueRelPaths(inputs []string, allowEmpty bool) ([]string, error) {
	if len(inputs) == 0 {
		if allowEmpty {
			return nil, nil
		}
		return nil, nil
	}
	seen := make(map[string]bool, len(inputs))
	out := make([]string, 0, len(inputs))
	for _, raw := range inputs {
		if strings.TrimSpace(raw) == "" {
			continue
		}
		norm, err := NormalizeRelPath(raw)
		if err != nil {
			return nil, err
		}
		if seen[norm] {
			continue
		}
		seen[norm] = true
		out = append(out, norm)
	}
	slices.Sort(out)
	return out, nil
}

func looksLikePropName(name string) bool {
	lower := strings.ToLower(strings.TrimSpace(name))
	return strings.HasSuffix(lower, ".prop") || lower == "prop.default"
}
