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

	// Update settings
	modified := initial
	modified.Appearance.ThemeMode = ThemeDark
	modified.Appearance.SeedColorSource = SeedFromCustom
	modified.Appearance.CustomSeedHex = "#00897b"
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
	if reloaded.Appearance.ThemeMode != ThemeDark || reloaded.RepackDefaults.CompressionLevel != 9 {
		t.Fatalf("persisted values mismatch: %+v", reloaded)
	}

	// Reset defaults
	resetVal, err := mgr2.ResetDefaults()
	if err != nil {
		t.Fatalf("ResetDefaults failed: %v", err)
	}
	if resetVal.Appearance.ThemeMode != ThemeSystem || resetVal.RepackDefaults.CompressionLevel != 6 {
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
	}

	projLevel := 1
	project := &LayerOverrides{
		LayerName:        "测试工程A",
		CompressionLevel: &projLevel,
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
}

func TestLegacyUnknownFieldsIgnoredOnLoad(t *testing.T) {
	root := t.TempDir()
	cfgPath := filepath.Join(root, "settings.yaml")
	legacyYAML := "schema_version: 1\nlegacy_removed_flags:\n  P1: true\n  P8: false\nrepack_defaults:\n  compression_level: 7\n"
	if err := os.WriteFile(cfgPath, []byte(legacyYAML), 0o644); err != nil {
		t.Fatal(err)
	}
	mgr, err := LoadOrCreate(cfgPath, root)
	if err != nil {
		t.Fatalf("legacy settings with unknown keys should load cleanly, got: %v", err)
	}
	if got := mgr.Get().RepackDefaults.CompressionLevel; got != 7 {
		t.Fatalf("expected compression_level=7, got %d", got)
	}
	if !mgr.Get().Updates.CheckOnStartup {
		t.Fatal("legacy settings without updates block should default check_on_startup=true")
	}

	// Explicit false must persist across reloads.
	next := mgr.Get()
	next.Updates.CheckOnStartup = false
	if _, err := mgr.Update(next); err != nil {
		t.Fatalf("Update check_on_startup=false failed: %v", err)
	}
	mgr2, err := LoadOrCreate(cfgPath, root)
	if err != nil {
		t.Fatalf("Reload after check_on_startup=false failed: %v", err)
	}
	if mgr2.Get().Updates.CheckOnStartup {
		t.Fatal("expected check_on_startup=false to persist after reload")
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
