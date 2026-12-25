package scheme

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"omniforge/internal/core/apperr"
)

const sampleBuiltinYAML = `schema_version: 1
meta:
  name: 小米线刷包通用
  author: builtin
  version: "1.0.0"
  description: "通用小米线刷包方案"
applies_to:
  package_features: ["images/", "flash_all*.bat"]
  models: []
  version_range: ""
overrides:
  layer_name: 小米线刷包通用
  compression_level: 4
  output_format: fastboot_script
pipeline:
  - step: unpack_package
    params:
      format: xiaomi_tgz
  - step: for_each_partition
    filter: ["boot", "cust*"]
    steps:
      - step: unpack_image
      - step: extract_context
      - step: run_command
        when:
          all:
            - var: model
              equals: polaris
            - any:
                - var: partition
                  equals: cust
                - var: version
                  matches: "V12.*"
        params:
          cmd: "custom-tool.exe"
          args: "--part ${partition} --model ${model} --out ${output_dir}"
  - step: verify_by_reunpack
`

func TestParseYAMLValidationAndNoCommandWhitelist(t *testing.T) {
	doc, err := ParseYAML([]byte(sampleBuiltinYAML))
	if err != nil {
		t.Fatalf("valid scheme rejected: %v", err)
	}
	if doc.Meta.Name != "小米线刷包通用" || len(doc.Pipeline) != 3 {
		t.Fatalf("unexpected parsed doc: %+v", doc)
	}

	// Legacy removed step must return explicit error message instead of silently skipping.
	legacyRemoved := strings.Replace(sampleBuiltinYAML, "- step: verify_by_reunpack", "- step: precheck\n  - step: verify_by_reunpack", 1)
	if _, err := ParseYAML([]byte(legacyRemoved)); err == nil || !strings.Contains(apperr.ToPublic(err).UserMessage, "已移除，请删除该步骤") {
		t.Fatalf("expected explicit removed-step error, got: %v", err)
	}

	// Higher schema_version must return OF-1006 CodeSchemaIncompatible (never silently interpret).
	newer := strings.Replace(sampleBuiltinYAML, "schema_version: 1", "schema_version: 2", 1)
	_, err = ParseYAML([]byte(newer))
	if err == nil || apperr.AsError(err).Code != apperr.CodeSchemaIncompatible {
		t.Fatalf("expected OF-1006 for schema_version=2, got: %v", err)
	}

	// Unknown step rejected.
	badStep := strings.Replace(sampleBuiltinYAML, "unpack_package", "not_a_real_step", 1)
	if _, err := ParseYAML([]byte(badStep)); err == nil || apperr.AsError(err).Code != apperr.CodeConfigParseFailed {
		t.Fatalf("expected OF-1005 for unknown step, got: %v", err)
	}

	// run_command missing cmd rejected; arbitrary cmd accepted without whitelist.
	missingCmd := strings.Replace(sampleBuiltinYAML, `cmd: "custom-tool.exe"`, `cmd: ""`, 1)
	if _, err := ParseYAML([]byte(missingCmd)); err == nil || apperr.AsError(err).Code != apperr.CodeConfigParseFailed {
		t.Fatalf("expected OF-1005 for empty run_command cmd, got: %v", err)
	}
	arbitraryCmd := strings.Replace(sampleBuiltinYAML, `cmd: "custom-tool.exe"`, `cmd: "C:/My Tools/任意 脚本.bat"`, 1)
	if _, err := ParseYAML([]byte(arbitraryCmd)); err != nil {
		t.Fatalf("arbitrary run_command should never be blocked by whitelist: %v", err)
	}

	// Unknown condition variable rejected.
	badVar := strings.Replace(sampleBuiltinYAML, "var: model", "var: unknown_var", 1)
	if _, err := ParseYAML([]byte(badVar)); err == nil || apperr.AsError(err).Code != apperr.CodeConfigParseFailed {
		t.Fatalf("expected OF-1005 for unknown condition var, got: %v", err)
	}
}

func TestDryRunExpandsPartitionsConditionsAndVariables(t *testing.T) {
	doc, err := ParseYAML([]byte(sampleBuiltinYAML))
	if err != nil {
		t.Fatal(err)
	}
	rep := DryRun(doc, DryRunInput{
		PackagePath: "C:/ROM/polaris.tgz",
		Model:       "polaris",
		Version:     "V12.5.1.0",
		Partitions:  []string{"boot", "cust", "vendor"},
		OutputDir:   "C:/Out/成品",
	})
	if !rep.Valid {
		t.Fatalf("expected valid dry-run: %+v", rep)
	}
	var sawVendorSkip, sawCustomCmd bool
	for _, tr := range rep.Traces {
		if tr.Partition == "vendor" && tr.Status == "skipped_filter" {
			sawVendorSkip = true
		}
		if tr.Step == "run_command" && tr.Partition == "cust" && tr.Status == "would_run" {
			if tr.ResolvedParams["args"] != "--part cust --model polaris --out C:/Out/成品" {
				t.Fatalf("unexpected variable substitution: %+v", tr.ResolvedParams)
			}
			sawCustomCmd = true
		}
	}
	if !sawVendorSkip || !sawCustomCmd {
		t.Fatalf("missing expected dry-run traces (vendorSkip=%v, customCmd=%v): %+v", sawVendorSkip, sawCustomCmd, rep.Traces)
	}
}

func TestMatchSchemesPriorityAndConflictDetection(t *testing.T) {
	baseDoc, err := ParseYAML([]byte(sampleBuiltinYAML))
	if err != nil {
		t.Fatal(err)
	}
	narrowBuiltin := baseDoc
	narrowBuiltin.Meta.Name = "内置 polaris 专版"
	narrowBuiltin.AppliesTo = AppliesTo{
		PackageFeatures: []string{"images/", "flash_all*.bat"},
		Models:          []string{"polaris"},
		VersionRange:    ">=12.0, <14.0",
	}
	userWide := baseDoc
	userWide.Meta.Name = "用户通用方案"

	input := MatchInput{
		PackageFeatures: []string{"rom/images/boot.img", "rom/flash_all.bat"},
		Model:           "polaris",
		Version:         "V12.5.1.0",
	}

	// 1. Narrower builtin beats wider builtin.
	r1 := MatchSchemes([]Entry{
		{ID: "b-wide", Builtin: true, Document: baseDoc},
		{ID: "b-narrow", Builtin: true, Document: narrowBuiltin},
	}, input)
	if r1.Conflict || r1.Selected == nil || r1.Selected.ID != "b-narrow" {
		t.Fatalf("narrower builtin should win: %+v", r1)
	}

	// 2. User scheme beats builtin scheme even when builtin is narrower (Spec Section 4: 用户方案 > 内置方案).
	r2 := MatchSchemes([]Entry{
		{ID: "b-narrow", Builtin: true, Document: narrowBuiltin},
		{ID: "u-wide", Builtin: false, Document: userWide},
	}, input)
	if r2.Conflict || r2.Selected == nil || r2.Selected.ID != "u-wide" {
		t.Fatalf("user scheme should outrank builtin: %+v", r2)
	}

	// 3. Equal-rank user schemes produce Conflict=true without guessing.
	userTie := userWide
	userTie.Meta.Name = "用户方案二"
	r3 := MatchSchemes([]Entry{
		{ID: "u-1", Builtin: false, Document: userWide},
		{ID: "u-2", Builtin: false, Document: userTie},
	}, input)
	if !r3.Conflict || r3.Selected != nil || len(r3.Candidates) != 2 {
		t.Fatalf("expected conflict on equal-rank schemes: %+v", r3)
	}
}

func TestStoreBuiltinProtectionCopyOnEditAndUpdateNotice(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "方案 存储 目录")
	builtins := []BuiltinDefinition{{
		ID:       "builtin-xiaomi-fastboot",
		FileName: "xiaomi-fastboot.yaml",
		RawYAML:  []byte(sampleBuiltinYAML),
	}}
	store, err := NewStore(dir, builtins)
	if err != nil {
		t.Fatal(err)
	}

	// Deleting builtin must be refused.
	if err := store.DeleteUser("builtin-xiaomi-fastboot"); err == nil || apperr.AsError(err).Code != apperr.CodeBlocked {
		t.Fatalf("builtin deletion should be blocked, got: %v", err)
	}

	// Saving with builtin ID must copy-on-edit into a new user scheme, leaving builtin untouched.
	editedYAML := strings.Replace(sampleBuiltinYAML, "name: 小米线刷包通用", "name: 我的定制小米方案", 1)
	saved, err := store.SaveUserYAML("builtin-xiaomi-fastboot", []byte(editedYAML))
	if err != nil {
		t.Fatalf("SaveUserYAML copy-on-edit failed: %v", err)
	}
	if saved.Builtin || saved.ID == "builtin-xiaomi-fastboot" || saved.Document.Meta.DerivedFromBuiltin != "builtin-xiaomi-fastboot" {
		t.Fatalf("expected copy-on-edit user scheme: %+v", saved)
	}

	// Export and Import round-trip on Chinese+space path.
	exportPath := filepath.Join(t.TempDir(), "导出 方案.yaml")
	if _, err := store.ExportFile(saved.ID, exportPath); err != nil {
		t.Fatalf("ExportFile failed: %v", err)
	}
	if _, err := os.Stat(exportPath); err != nil {
		t.Fatal(err)
	}
	imported, err := store.ImportFile(exportPath)
	if err != nil || imported.ID == saved.ID || imported.Document.Meta.Name != "我的定制小米方案" {
		t.Fatalf("ImportFile failed: %+v %v", imported, err)
	}

	// Activate persists across reload.
	if _, err := store.SetActive(saved.ID); err != nil {
		t.Fatal(err)
	}
	upgradedBuiltins := []BuiltinDefinition{{
		ID:       "builtin-xiaomi-fastboot",
		FileName: "xiaomi-fastboot.yaml",
		RawYAML:  []byte(strings.Replace(sampleBuiltinYAML, `version: "1.0.0"`, `version: "2.0.0"`, 1)),
	}}
	reloaded, err := NewStore(dir, upgradedBuiltins)
	if err != nil {
		t.Fatal(err)
	}
	active, err := reloaded.Active()
	if err != nil || active == nil || active.ID != saved.ID {
		t.Fatalf("active scheme did not persist: %+v %v", active, err)
	}
	if !active.BuiltinUpdateAvailable || active.LatestBuiltinVersion != "2.0.0" {
		t.Fatalf("expected BuiltinUpdateAvailable on upgraded builtin: %+v", active)
	}
	// User copy content must never be overwritten by builtin update.
	if active.Document.Meta.Name != "我的定制小米方案" {
		t.Fatalf("user copy was overwritten: %+v", active.Document.Meta)
	}
}
