// Package scheme implements the OmniForge Phase 2 Configurable Scheme System
// (Spec v3 Section 4): YAML schema parsing & validation, builtin read-only
// protection with copy-on-edit, package matching & priority resolution, and
// side-effect-free pipeline dry-run simulation.
package scheme

import (
	"bytes"
	"fmt"
	"path"
	"strings"

	"gopkg.in/yaml.v3"

	"omniforge/internal/core/apperr"
	"omniforge/internal/core/propedit"
	"omniforge/internal/core/settings"
)

const CurrentSchemaVersion = 1

// StepSpec documents an official pipeline step primitive from Spec v3 Section 4.
type StepSpec struct {
	Name        string `json:"name"`
	Params      string `json:"params"`
	Description string `json:"description"`
}

// VariableSpec documents a fixed variable available to pipeline steps and conditions.
type VariableSpec struct {
	Name        string `json:"name"`
	Placeholder string `json:"placeholder"`
	Description string `json:"description"`
}

// BuiltinStepDictionary is the canonical list of all 15 pipeline steps in Spec v3 Section 4.
var BuiltinStepDictionary = []StepSpec{
	{Name: "unpack_package", Params: "format (包格式，auto = 自动识别)", Description: "整包拆为分区镜像组"},
	{Name: "for_each_partition", Params: "steps (子步骤列表), filter (分区名过滤)", Description: "对每个（或指定）分区依次执行子步骤"},
	{Name: "unpack_image", Params: "—（按分区格式自动分发）", Description: "单分区镜像解包为目录树"},
	{Name: "extract_context", Params: "—", Description: "提取并锁定分区上下文（fs_config / file_contexts / 大小 / 对齐）"},
	{Name: "edit_prop", Params: "file, set (键值对组)", Description: "修改 prop 文件，触发联动提醒规则"},
	{Name: "debloat", Params: "list (包名清单), mode (remove | module)", Description: "精简预装应用"},
	{Name: "inject_root", Params: "type (magisk | kernelsu | apatch)", Description: "对 boot / init_boot 注入 root 方案"},
	{Name: "run_command", Params: "cmd, args, workdir", Description: "执行任意外部命令（按规格不设白名单限制）"},
	{Name: "repack_image", Params: "partition", Description: "目录树回打包为分区镜像（上下文自动写回）"},
	{Name: "repack_super", Params: "—（布局抄原包）", Description: "逻辑分区重新合成为 super.img"},
	{Name: "sign_avb", Params: "key, mode (footer | vbmeta | flags)", Description: "AVB 重签或重建 vbmeta"},
	{Name: "repack_package", Params: "format", Description: "分区镜像组合成整包（线刷包 / 脚本包等）"},
	{Name: "verify_by_reunpack", Params: "—", Description: "成品解回校验"},
	{Name: "export", Params: "dest, name_template", Description: "按命名模板导出成品"},
}

// PipelineVariables are the fixed variables passed between scheme steps (Spec v3 Section 4).
var PipelineVariables = []VariableSpec{
	{Name: "package_path", Placeholder: "${package_path}", Description: "原包文件路径"},
	{Name: "model", Placeholder: "${model}", Description: "识别出的机型代号"},
	{Name: "version", Placeholder: "${version}", Description: "识别出的系统版本号"},
	{Name: "partition", Placeholder: "${partition}", Description: "当前处理的分区名（for_each_partition 内有效）"},
	{Name: "output_dir", Placeholder: "${output_dir}", Description: "成品输出目录"},
}

var validStepNames = func() map[string]bool {
	m := make(map[string]bool, len(BuiltinStepDictionary))
	for _, s := range BuiltinStepDictionary {
		m[s.Name] = true
	}
	return m
}()

var validVariableNames = func() map[string]bool {
	m := make(map[string]bool, len(PipelineVariables))
	for _, v := range PipelineVariables {
		m[v.Name] = true
	}
	return m
}()

// Meta holds human-readable identification metadata for a scheme.
type Meta struct {
	Name                  string `yaml:"name" json:"name"`
	Author                string `yaml:"author,omitempty" json:"author"`
	Description           string `yaml:"description,omitempty" json:"description"`
	Version               string `yaml:"version,omitempty" json:"version,omitempty"`
	Source                string `yaml:"source,omitempty" json:"source,omitempty"`          // builtin | user | imported
	SourceHash            string `yaml:"source_hash,omitempty" json:"sourceHash,omitempty"` // SHA-256 of imported YAML
	DerivedFromBuiltin    string `yaml:"derived_from_builtin,omitempty" json:"derivedFromBuiltin,omitempty"`
	DerivedBuiltinVersion string `yaml:"derived_builtin_version,omitempty" json:"derivedBuiltinVersion,omitempty"`
}

// AppliesTo declares the package matching criteria for a scheme.
type AppliesTo struct {
	PackageFeatures []string `yaml:"package_features,omitempty" json:"packageFeatures"`
	Models          []string `yaml:"models,omitempty" json:"models"`
	VersionRange    string   `yaml:"version_range,omitempty" json:"versionRange"`
}

// Condition defines single or composite conditional branching on pipeline variables.
type Condition struct {
	Var       string      `yaml:"var,omitempty" json:"var,omitempty"`
	Equals    string      `yaml:"equals,omitempty" json:"equals,omitempty"`
	NotEquals string      `yaml:"not_equals,omitempty" json:"notEquals,omitempty"`
	Contains  string      `yaml:"contains,omitempty" json:"contains,omitempty"`
	Matches   string      `yaml:"matches,omitempty" json:"matches,omitempty"`
	All       []Condition `yaml:"all,omitempty" json:"all,omitempty"`
	Any       []Condition `yaml:"any,omitempty" json:"any,omitempty"`
}

// PipelineStep represents one step node inside a scheme pipeline.
type PipelineStep struct {
	Step   string         `yaml:"step" json:"step"`
	Params map[string]any `yaml:"params,omitempty" json:"params,omitempty"`
	Filter []string       `yaml:"filter,omitempty" json:"filter,omitempty"`
	When   *Condition     `yaml:"when,omitempty" json:"when,omitempty"`
	Steps  []PipelineStep `yaml:"steps,omitempty" json:"steps,omitempty"`
}

// Document is the complete YAML representation of a configurable OmniForge scheme.
type Document struct {
	SchemaVersion int                      `yaml:"schema_version" json:"schemaVersion"`
	Meta          Meta                     `yaml:"meta" json:"meta"`
	AppliesTo     AppliesTo                `yaml:"applies_to" json:"appliesTo"`
	Overrides     *settings.LayerOverrides `yaml:"overrides,omitempty" json:"overrides,omitempty"`
	PropLinks     [][]string               `yaml:"prop_links,omitempty" json:"propLinks,omitempty"`
	Pipeline      []PipelineStep           `yaml:"pipeline" json:"pipeline"`
}

// Entry pairs a parsed scheme document with storage/lifecycle status.
type Entry struct {
	ID                     string   `json:"id"`
	Builtin                bool     `json:"builtin"`
	ReadOnly               bool     `json:"readOnly"`
	Active                 bool     `json:"active"`
	Source                 string   `json:"source"`     // builtin | user | imported
	SourceHash             string   `json:"sourceHash"` // SHA-256 hex of raw YAML
	Path                   string   `json:"path"`
	BuiltinUpdateAvailable bool     `json:"builtinUpdateAvailable,omitempty"`
	LatestBuiltinVersion   string   `json:"latestBuiltinVersion,omitempty"`
	Document               Document `json:"document"`
	RawYAML                string   `json:"rawYaml"`
}

// ParseYAML parses and strictly validates a scheme YAML document.
// Per Spec Section 4, run_command is NOT restricted by any whitelist or content
// filter; only YAML integrity, schema_version, and required structural fields
// are validated.
func ParseYAML(data []byte) (Document, error) {
	if len(bytes.TrimSpace(data)) == 0 {
		return Document{}, apperr.New(apperr.CodeConfigParseFailed, "方案文件内容为空。", "empty yaml")
	}
	var doc Document
	if err := yaml.Unmarshal(data, &doc); err != nil {
		return Document{}, apperr.Wrap(apperr.CodeConfigParseFailed, "方案 YAML 语法解析失败，请检查缩进与字段格式。", err.Error(), err)
	}
	if err := Validate(&doc); err != nil {
		return Document{}, err
	}
	return doc, nil
}

// Validate checks schema version, metadata, overrides, and pipeline step structure.
func Validate(doc *Document) error {
	if doc == nil {
		return apperr.New(apperr.CodeConfigParseFailed, "方案内容为空。", "nil document")
	}
	if doc.SchemaVersion > CurrentSchemaVersion {
		return apperr.New(apperr.CodeSchemaIncompatible,
			fmt.Sprintf("方案文件版本 (schema_version=%d) 高于当前程序支持的版本 (%d)，请升级程序后再导入。", doc.SchemaVersion, CurrentSchemaVersion),
			fmt.Sprintf("schema_version=%d", doc.SchemaVersion))
	}
	if doc.SchemaVersion < 1 {
		return apperr.New(apperr.CodeConfigParseFailed,
			"方案文件缺少有效的 schema_version 字段（当前仅支持 schema_version: 1）。",
			fmt.Sprintf("schema_version=%d", doc.SchemaVersion))
	}

	doc.Meta.Name = strings.TrimSpace(doc.Meta.Name)
	if doc.Meta.Name == "" {
		return apperr.New(apperr.CodeConfigParseFailed, "方案缺少必填字段 meta.name（方案名称）。", "missing meta.name")
	}
	if doc.Meta.Author == "" {
		doc.Meta.Author = "user"
	}
	if doc.AppliesTo.PackageFeatures == nil {
		doc.AppliesTo.PackageFeatures = []string{}
	}
	if doc.AppliesTo.Models == nil {
		doc.AppliesTo.Models = []string{}
	}
	for _, feat := range doc.AppliesTo.PackageFeatures {
		if strings.TrimSpace(feat) == "" {
			return apperr.New(apperr.CodeConfigParseFailed, "applies_to.package_features 包含空白特征项。", "empty package feature")
		}
		if _, err := path.Match(strings.ToLower(feat), "sample"); err != nil {
			return apperr.Wrap(apperr.CodeConfigParseFailed, fmt.Sprintf("applies_to.package_features 通配符语法无效：%s", feat), feat, err)
		}
	}

	if doc.Overrides != nil {
		if err := validateOverrides(doc.Overrides, doc.Meta.Name); err != nil {
			return err
		}
	}

	if len(doc.PropLinks) > 64 {
		return apperr.New(apperr.CodeConfigParseFailed, "prop_links 最多支持 64 组属性。", "prop_links")
	}
	for i, group := range doc.PropLinks {
		if len(group) < 2 || len(group) > 32 {
			return apperr.New(apperr.CodeConfigParseFailed, fmt.Sprintf("prop_links 第 %d 组需包含 2 到 32 个属性名。", i+1), "prop_links")
		}
		seen := map[string]bool{}
		for _, key := range group {
			if len(key) > 256 || !propedit.ValidKey(key) || seen[key] {
				return apperr.New(apperr.CodeConfigParseFailed, fmt.Sprintf("prop_links 第 %d 组存在无效、超长或重复的属性名。", i+1), "prop_links")
			}
			seen[key] = true
		}
	}
	if len(doc.Pipeline) == 0 {
		return apperr.New(apperr.CodeConfigParseFailed, "方案的 pipeline 至少需要包含一个有效步骤。", "empty pipeline")
	}
	if err := validateSteps(doc.Pipeline, "pipeline", 0); err != nil {
		return err
	}
	return nil
}

func validateOverrides(ovr *settings.LayerOverrides, defaultName string) error {
	if strings.TrimSpace(ovr.LayerName) == "" {
		ovr.LayerName = defaultName
	}
	if ovr.CompressionLevel != nil && (*ovr.CompressionLevel < 0 || *ovr.CompressionLevel > 9) {
		return apperr.New(apperr.CodeConfigParseFailed,
			fmt.Sprintf("方案覆盖的 compression_level (%d) 必须在 0–9 之间。", *ovr.CompressionLevel),
			"invalid overrides.compression_level")
	}
	if ovr.OutputFormat != nil {
		switch *ovr.OutputFormat {
		case "single_img", "fastboot_tgz", "fastboot_script":
		default:
			return apperr.New(apperr.CodeConfigParseFailed,
				fmt.Sprintf("方案覆盖的 output_format (%s) 无效，支持 single_img / fastboot_tgz / fastboot_script。", *ovr.OutputFormat),
				"invalid overrides.output_format")
		}
	}
	return nil
}

func validateSteps(steps []PipelineStep, prefix string, depth int) error {
	if depth > 8 {
		return apperr.New(apperr.CodeConfigParseFailed, "方案管线嵌套层数过深（上限 8 层）。", prefix)
	}
	for i, step := range steps {
		loc := fmt.Sprintf("%s[%d]", prefix, i)
		name := strings.TrimSpace(step.Step)
		if name == "" {
			return apperr.New(apperr.CodeConfigParseFailed, fmt.Sprintf("步骤 %s 缺少 step 字段。", loc), loc)
		}
		if name == "precheck" {
			return apperr.New(apperr.CodeConfigParseFailed,
				"precheck 步骤已移除，请删除该步骤",
				loc)
		}
		if !validStepNames[name] {
			return apperr.New(apperr.CodeConfigParseFailed,
				fmt.Sprintf("步骤 %s 使用了未知步骤原语 %q，请对照第 4 节内置步骤字典检查拼写。", loc, name),
				fmt.Sprintf("%s=%s", loc, name))
		}
		if step.When != nil {
			if err := validateCondition(*step.When, loc+".when", 0); err != nil {
				return err
			}
		}
		switch name {
		case "for_each_partition":
			if len(step.Steps) == 0 {
				return apperr.New(apperr.CodeConfigParseFailed,
					fmt.Sprintf("步骤 %s (for_each_partition) 缺少子步骤列表 steps。", loc), loc)
			}
			if err := validateSteps(step.Steps, loc+".steps", depth+1); err != nil {
				return err
			}
		case "run_command":
			// Per Spec Section 4: NO whitelist or command censoring; only check required field cmd.
			cmd, _ := stringParam(step.Params, "cmd")
			if strings.TrimSpace(cmd) == "" {
				return apperr.New(apperr.CodeConfigParseFailed,
					fmt.Sprintf("步骤 %s (run_command) 缺少必填参数 params.cmd。", loc), loc)
			}
		case "sign_avb":
			if mode, ok := stringParam(step.Params, "mode"); ok && mode != "" {
				switch mode {
				case "footer", "vbmeta", "flags":
				default:
					return apperr.New(apperr.CodeConfigParseFailed,
						fmt.Sprintf("步骤 %s (sign_avb) 的 mode=%q 无效，仅支持 footer / vbmeta / flags。", loc, mode), loc)
				}
			}
		case "debloat":
			if mode, ok := stringParam(step.Params, "mode"); ok && mode != "" {
				if mode != "remove" && mode != "module" {
					return apperr.New(apperr.CodeConfigParseFailed,
						fmt.Sprintf("步骤 %s (debloat) 的 mode=%q 无效，仅支持 remove / module。", loc, mode), loc)
				}
			}
		case "inject_root":
			if kind, ok := stringParam(step.Params, "type"); ok && kind != "" {
				switch kind {
				case "magisk", "kernelsu", "apatch":
				default:
					return apperr.New(apperr.CodeConfigParseFailed,
						fmt.Sprintf("步骤 %s (inject_root) 的 type=%q 无效，仅支持 magisk / kernelsu / apatch。", loc, kind), loc)
				}
			}
		default:
			if len(step.Steps) > 0 {
				return apperr.New(apperr.CodeConfigParseFailed,
					fmt.Sprintf("步骤 %s (%s) 不支持嵌套子步骤 steps。", loc, name), loc)
			}
		}
	}
	return nil
}

func validateCondition(cond Condition, loc string, depth int) error {
	if depth > 6 {
		return apperr.New(apperr.CodeConfigParseFailed, "条件表达式嵌套层数过深。", loc)
	}
	hasGroup := len(cond.All) > 0 || len(cond.Any) > 0
	hasLeaf := strings.TrimSpace(cond.Var) != ""
	if !hasGroup && !hasLeaf {
		return apperr.New(apperr.CodeConfigParseFailed, fmt.Sprintf("条件 %s 必须指定 var 或 all/any 组合条件。", loc), loc)
	}
	if hasLeaf {
		if !validVariableNames[cond.Var] {
			return apperr.New(apperr.CodeConfigParseFailed,
				fmt.Sprintf("条件 %s 引用了未知变量 %q（可用变量：package_path, model, version, partition, output_dir）。", loc, cond.Var),
				loc)
		}
		if cond.Equals == "" && cond.NotEquals == "" && cond.Contains == "" && cond.Matches == "" {
			return apperr.New(apperr.CodeConfigParseFailed,
				fmt.Sprintf("条件 %s 需要至少指定 equals / not_equals / contains / matches 之一。", loc), loc)
		}
		if cond.Matches != "" {
			if _, err := path.Match(strings.ToLower(cond.Matches), "sample"); err != nil {
				return apperr.Wrap(apperr.CodeConfigParseFailed, fmt.Sprintf("条件 %s 的 matches 通配符语法无效。", loc), loc, err)
			}
		}
	}
	for i, sub := range cond.All {
		if err := validateCondition(sub, fmt.Sprintf("%s.all[%d]", loc, i), depth+1); err != nil {
			return err
		}
	}
	for i, sub := range cond.Any {
		if err := validateCondition(sub, fmt.Sprintf("%s.any[%d]", loc, i), depth+1); err != nil {
			return err
		}
	}
	return nil
}

func stringParam(params map[string]any, key string) (string, bool) {
	if params == nil {
		return "", false
	}
	v, ok := params[key]
	if !ok || v == nil {
		return "", false
	}
	s, ok := v.(string)
	if ok {
		return s, true
	}
	return fmt.Sprint(v), true
}

// RenderYAML validates and serializes a scheme Document to readable YAML.
func RenderYAML(doc Document) ([]byte, error) {
	if err := Validate(&doc); err != nil {
		return nil, err
	}
	var buf bytes.Buffer
	buf.WriteString("# OmniForge 可配置方案文件 (schema_version: 1)\n")
	enc := yaml.NewEncoder(&buf)
	enc.SetIndent(2)
	if err := enc.Encode(&doc); err != nil {
		return nil, apperr.Wrap(apperr.CodeStateSaveFailed, "序列化方案 YAML 失败。", doc.Meta.Name, err)
	}
	if err := enc.Close(); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

// CloneAsUser creates an editable user copy from a builtin or existing scheme.
func CloneAsUser(src Document, builtinID string, customName string) Document {
	raw, err := yaml.Marshal(&src)
	var dst Document
	if err == nil {
		_ = yaml.Unmarshal(raw, &dst)
	} else {
		dst = src
	}
	dst.SchemaVersion = CurrentSchemaVersion
	if strings.TrimSpace(customName) != "" {
		dst.Meta.Name = strings.TrimSpace(customName)
	} else if builtinID != "" && !strings.HasSuffix(dst.Meta.Name, "（用户副本）") {
		dst.Meta.Name = dst.Meta.Name + "（用户副本）"
	}
	if dst.Meta.Author == "" || strings.EqualFold(dst.Meta.Author, "builtin") {
		dst.Meta.Author = "user"
	}
	if builtinID != "" {
		dst.Meta.DerivedFromBuiltin = builtinID
		dst.Meta.DerivedBuiltinVersion = src.Meta.Version
	}
	if dst.Overrides != nil {
		dst.Overrides.LayerName = dst.Meta.Name
	}
	return dst
}
