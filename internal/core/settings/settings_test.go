package settings

import (
	"os"
	"path/filepath"
	"testing"

	"omniforge/internal/core/apperr"
)

func TestLoadUpdateResetWithChineseSpacePath(t *testing.T) {
	root := filepath.Join(t.TempDir(), "用户 配置 目录", "OmniForge Data")
	cfgPath := filepath.Join(root, "settings.yaml")

	mgr, err := LoadOrCreate(cfgPath, root)
	if err != nil {
		t.Fatalf("LoadOrCreate failed: %v", err)
	}

	initial := mgr.Get()
	if initial.Appearance.ThemeMode != ThemeSystem {
		t.Fatalf("expected default theme system, got %s", initial.Appearance.ThemeMode)
	}
	if !initial.PrecheckRules["P1"] || !initial.PrecheckRules["P8"] {
		t.Fatalf("expected P1..P8 enabled by default")
	}

	// Update settings
	modified := initial
	modified.Appearance.ThemeMode = ThemeDark
	modified.Appearance.SeedColorSource = SeedFromCustom
	modified.Appearance.CustomSeedHex = "#00897b"
	modified.PrecheckRules["P7"] = false
	modified.RepackDefaults.CompressionLevel = 9

	saved, err := mgr.Update(modified)
	if err != nil {
		t.Fatalf("Update failed: %v", err)
	}
	if saved.Appearance.CustomSeedHex != "#00897B" {
		t.Fatalf("expected normalized uppercase hex #00897B, got %s", saved.Appearance.CustomSeedHex)
	}

	// Reload from disk to verify persistence
	mgr2, err := LoadOrCreate(cfgPath, root)
	if err != nil {
		t.Fatalf("Reload failed: %v", err)
	}
	reloaded := mgr2.Get()
	if reloaded.Appearance.ThemeMode != ThemeDark || reloaded.PrecheckRules["P7"] != false || reloaded.RepackDefaults.CompressionLevel != 9 {
		t.Fatalf("persisted values mismatch: %+v", reloaded)
	}

	// Reset defaults
	resetVal, err := mgr2.ResetDefaults()
	if err != nil {
		t.Fatalf("ResetDefaults failed: %v", err)
	}
	if resetVal.Appearance.ThemeMode != ThemeSystem || resetVal.PrecheckRules["P7"] != true {
		t.Fatalf("ResetDefaults did not restore defaults: %+v", resetVal)
	}
}

func TestThreeTierPriorityResolution(t *testing.T) {
	global := DefaultSettings(t.TempDir())
	global.RepackDefaults.CompressionLevel = 6
	global.RepackDefaults.OutputFormat = "fastboot_tgz"

	schemeLevel := 4
	schemeFmt := "fastboot_script"
	scheme := &LayerOverrides{
		LayerName:        "小米线刷包通用",
		CompressionLevel: &schemeLevel,
		OutputFormat:     &schemeFmt,
		PrecheckRules:    map[string]bool{"P5": false},
	}

	projLevel := 1
	project := &LayerOverrides{
		LayerName:        "测试工程A",
		CompressionLevel: &projLevel,
		PrecheckRules:    map[string]bool{"P5": true, "P8": false},
	}

	eff := ResolveEffective(global, scheme, project)

	// CompressionLevel overridden by both scheme and project -> project wins
	if eff.CompressionLevel.Value != 1 || eff.CompressionLevel.Source != SourceProject {
		t.Fatalf("expected project override (1, project), got %+v", eff.CompressionLevel)
	}
	// OutputFormat overridden by scheme only -> scheme wins
	if eff.OutputFormat.Value != "fastboot_script" || eff.OutputFormat.Source != SourceScheme {
		t.Fatalf("expected scheme override (fastboot_script, scheme), got %+v", eff.OutputFormat)
	}
	// VerifyAfterRepack untouched -> global wins
	if !eff.VerifyAfterRepack.Value || eff.VerifyAfterRepack.Source != SourceGlobal {
		t.Fatalf("expected global default (true, global), got %+v", eff.VerifyAfterRepack)
	}
	// P5 overridden by scheme=false then project=true -> project wins
	if !eff.PrecheckRules["P5"].Value || eff.PrecheckRules["P5"].Source != SourceProject {
		t.Fatalf("expected P5 project=true, got %+v", eff.PrecheckRules["P5"])
	}
	// P1 untouched -> global wins
	if !eff.PrecheckRules["P1"].Value || eff.PrecheckRules["P1"].Source != SourceGlobal {
		t.Fatalf("expected P1 global=true, got %+v", eff.PrecheckRules["P1"])
	}
}

func TestFutureSchemaRejectedExplicitly(t *testing.T) {
	cfgPath := filepath.Join(t.TempDir(), "settings.yaml")
	if err := os.WriteFile(cfgPath, []byte("schema_version: 99\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	_, err := LoadOrCreate(cfgPath, t.TempDir())
	if err == nil {
		t.Fatal("expected schema_version 99 to be rejected, not silently ignored")
	}
	ae := apperr.AsError(err)
	if ae.Code != apperr.CodeSchemaIncompatible {
		t.Fatalf("expected code %s, got %s", apperr.CodeSchemaIncompatible, ae.Code)
	}
}
