//go:build windows

package app

import (
	"context"
	"path/filepath"
	"strings"
	"testing"

	"omniforge/internal/core/scheme"
	"omniforge/internal/core/settings"
)

func TestBatch56ConfigurableSchemeLifecyclePersistenceAndReset(t *testing.T) {
	root := t.TempDir()
	dataRoot := filepath.Join(root, "程序 数据")
	svc, err := NewService(dataRoot)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { svc.Shutdown(context.Background()) })

	// 1. Catalog metadata & initial builtin schemes.
	meta := svc.GetSchemeCatalogMeta()
	if !meta.OK || meta.Data.SchemaVersion != 1 || len(meta.Data.Steps) != 14 || len(meta.Data.Variables) != 5 {
		t.Fatalf("unexpected scheme catalog meta: %+v", meta)
	}
	list := svc.ListSchemes()
	if !list.OK || len(list.Data) < 2 {
		t.Fatalf("expected builtin schemes: %+v", list)
	}

	// 2. Clone builtin scheme into editable user copy, edit with custom run_command & overrides.
	cloned := svc.CloneBuiltinScheme("builtin-xiaomi-fastboot", "测试自定义线刷方案")
	if !cloned.OK || cloned.Data.Builtin || cloned.Data.Document.Meta.Name != "测试自定义线刷方案" {
		t.Fatalf("CloneBuiltinScheme failed: %+v", cloned)
	}
	customYAML := strings.Replace(cloned.Data.RawYAML, "compression_level: 4", "compression_level: 2", 1)
	customYAML = strings.Replace(customYAML, "  - step: verify_by_reunpack", "  - step: run_command\n    params:\n      cmd: \"my_custom_tool.exe\"\n      args: \"--model ${model}\"\n  - step: verify_by_reunpack", 1)
	saved := svc.SaveUserSchemeYAML(cloned.Data.ID, customYAML)
	if !saved.OK || saved.Data.ID != cloned.Data.ID {
		t.Fatalf("SaveUserSchemeYAML failed: %+v", saved)
	}

	// 3. Dry-run and MatchSchemes (user scheme beats builtin).
	dry := svc.DryRunScheme(saved.Data.RawYAML, scheme.DryRunInput{
		PackagePath: "C:/ROM/test.tgz",
		Model:       "dada",
		Version:     "OS4.0.4.0",
		Partitions:  []string{"cust"},
		OutputDir:   filepath.Join(root, "out"),
	})
	if !dry.OK || !dry.Data.Valid || len(dry.Data.Traces) == 0 {
		t.Fatalf("DryRunScheme failed: %+v", dry)
	}
	match := svc.MatchSchemes(scheme.MatchInput{
		PackageFeatures: []string{"images/", "flash_all.bat"},
		Model:           "dada",
		Version:         "OS4.0.4.0",
	})
	if !match.OK || match.Data.Selected == nil || match.Data.Selected.ID != saved.Data.ID {
		t.Fatalf("expected user scheme to win match: %+v", match)
	}

	// 4. Activate user scheme -> immediately updates Effective settings & persists across restart.
	act := svc.ActivateScheme(saved.Data.ID)
	if !act.OK || act.Data.ActiveSchemeID != saved.Data.ID ||
		act.Data.Effective.CompressionLevel.Value != 2 ||
		act.Data.Effective.CompressionLevel.Source != settings.SourceScheme ||
		act.Data.Effective.OutputFormat.Value != "fastboot_script" {
		t.Fatalf("ActivateScheme did not apply scheme overrides: %+v", act)
	}

	// Restart service to verify persistence.
	svc2, err := NewService(dataRoot)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { svc2.Shutdown(context.Background()) })
	boot2 := svc2.GetBootstrapState()
	if !boot2.OK || boot2.Data.ActiveSchemeID != saved.Data.ID || boot2.Data.Effective.CompressionLevel.Value != 2 {
		t.Fatalf("active scheme did not persist across restart: %+v", boot2)
	}

	// 5. Export & Import YAML file on Chinese+space path.
	exportPath := filepath.Join(root, "导出 方案 目录", "我的方案.yaml")
	exp := svc2.ExportSchemeFile(saved.Data.ID, exportPath)
	if !exp.OK {
		t.Fatalf("ExportSchemeFile failed: %+v", exp.Error)
	}
	imp := svc2.ImportSchemeFile(exportPath)
	if !imp.OK || imp.Data.ID == saved.Data.ID {
		t.Fatalf("ImportSchemeFile failed: %+v", imp)
	}

	// 6. Deleting builtin must fail; FactoryReset clears user schemes & active scheme and restores builtins.
	if delBuiltin := svc2.DeleteUserScheme("builtin-xiaomi-fastboot"); delBuiltin.OK {
		t.Fatal("DeleteUserScheme allowed deleting builtin scheme")
	}
	reset := svc2.FactoryReset(factoryResetConfirmation)
	if !reset.OK || reset.Data.ActiveSchemeID != "" || reset.Data.Effective.CompressionLevel.Source != settings.SourceGlobal {
		t.Fatalf("FactoryReset did not clear active scheme: %+v", reset)
	}
	afterReset := svc2.ListSchemes()
	if !afterReset.OK || len(afterReset.Data) != 2 {
		t.Fatalf("expected only 2 clean builtin schemes after FactoryReset: %+v", afterReset)
	}
}
