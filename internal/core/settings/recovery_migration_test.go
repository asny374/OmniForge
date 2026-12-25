package settings

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"omniforge/internal/core/sysinfo"
)

func TestLoadOrRecoverHealsCorruptSettingsYAML(t *testing.T) {
	root := filepath.Join(t.TempDir(), "OmniForge_Data")
	cfgPath := filepath.Join(root, "config", "settings.yaml")
	if err := os.MkdirAll(filepath.Dir(cfgPath), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(cfgPath, []byte(":::broken_yaml: [unclosed\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	mgr, notice, err := LoadOrRecover(cfgPath, root)
	if err != nil {
		t.Fatalf("LoadOrRecover should heal corrupt settings, got err: %v", err)
	}
	if notice == nil || !notice.RecoveredFromCorrupt || notice.BackupPath == "" {
		t.Fatalf("expected corruption recovery notice, got %+v", notice)
	}
	if _, err := os.Stat(notice.BackupPath); err != nil {
		t.Fatalf("expected corrupt backup file to exist at %s: %v", notice.BackupPath, err)
	}
	if !strings.Contains(filepath.Base(notice.BackupPath), "settings.yaml.bak-") {
		t.Fatalf("unexpected backup filename: %s", notice.BackupPath)
	}
	if mgr.Get().SchemaVersion != CurrentSchemaVersion {
		t.Fatalf("expected default schema version restored, got %+v", mgr.Get())
	}
}

func TestRelocateMovedDataPathsOnlyMovesOldDataDirPaths(t *testing.T) {
	newRoot := sysinfo.ExpandLongPath(filepath.Join(t.TempDir(), "NewLocation", "OmniForge_Data"))
	externalDir := sysinfo.ExpandLongPath(filepath.Join(t.TempDir(), "UserCustomExternalProjects"))
	if err := os.MkdirAll(externalDir, 0o755); err != nil {
		t.Fatal(err)
	}

	// Simulate settings saved from an old moved OmniForge_Data that no longer exists
	cfgPath := filepath.Join(newRoot, "config", "settings.yaml")
	if err := os.MkdirAll(filepath.Dir(cfgPath), 0o755); err != nil {
		t.Fatal(err)
	}
	oldYAML := strings.Join([]string{
		"schema_version: 1",
		"logging:",
		"  level: INFO",
		"  log_dir: C:/NonExistentOldDir/OmniForge_Data/logs",
		"  max_size_mb: 10",
		"paths:",
		"  projects_dir: " + strings.ReplaceAll(externalDir, "\\", "/"),
		"  tools_work_dir: C:/NonExistentOldDir/OmniForge_Data/.internal/tools_runtime",
		"  output_name_template: \"{model}_{version}\"",
		"",
	}, "\n")
	if err := os.WriteFile(cfgPath, []byte(oldYAML), 0o644); err != nil {
		t.Fatal(err)
	}

	mgr, notice, err := LoadOrRecover(cfgPath, newRoot)
	if err != nil {
		t.Fatalf("LoadOrRecover failed: %v", err)
	}
	if notice == nil || len(notice.RelocatedFields) != 2 {
		t.Fatalf("expected 2 relocated fields (logDir + toolsWorkDir), got %+v", notice)
	}
	got := mgr.Get()
	if !strings.EqualFold(got.Logging.LogDir, filepath.Join(newRoot, "logs")) {
		t.Fatalf("expected relocated logDir, got %s", got.Logging.LogDir)
	}
	if !strings.EqualFold(got.Paths.ToolsWorkDir, filepath.Join(newRoot, ".internal", "tools_runtime")) {
		t.Fatalf("expected relocated toolsWorkDir, got %s", got.Paths.ToolsWorkDir)
	}
	// External custom ProjectsDir must remain untouched!
	if !strings.EqualFold(got.Paths.ProjectsDir, externalDir) {
		t.Fatalf("external custom ProjectsDir must not be moved! got %s want %s", got.Paths.ProjectsDir, externalDir)
	}
}

func TestExportAndImportMigrationPackRelocatesAndBacksUp(t *testing.T) {
	srcRoot := filepath.Join(t.TempDir(), "MachineA", "OmniForge_Data")
	srcSettingsPath := filepath.Join(srcRoot, "config", "settings.yaml")
	srcSchemesUser := filepath.Join(srcRoot, "schemes", "user")
	srcRecipes := filepath.Join(srcRoot, "recipes")

	mgrA, err := LoadOrCreate(srcSettingsPath, srcRoot)
	if err != nil {
		t.Fatal(err)
	}
	sA := mgrA.Get()
	sA.Appearance.ThemeMode = ThemeDark
	sA.RepackDefaults.CompressionLevel = 9
	if _, err := mgrA.Update(sA); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(srcSchemesUser, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(srcSchemesUser, "my_scheme.yaml"), []byte("schema_version: 1\nmeta:\n  name: A\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(srcRecipes, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(srcRecipes, "my_recipe.yaml"), []byte("schema_version: 1\nmeta:\n  name: R\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	zipPath := filepath.Join(t.TempDir(), "migration-pack.zip")
	expRes, err := ExportMigrationPack(zipPath, srcRoot, srcSettingsPath, srcSchemesUser, srcRecipes)
	if err != nil {
		t.Fatalf("ExportMigrationPack failed: %v", err)
	}
	if !expRes.SettingsIncluded || expRes.SchemeCount != 1 || expRes.RecipeCount != 1 {
		t.Fatalf("unexpected ExportMigrationPack result: %+v", expRes)
	}

	// Import onto MachineB with existing settings + colliding scheme
	dstRoot := sysinfo.ExpandLongPath(filepath.Join(t.TempDir(), "MachineB", "OmniForge_Data"))
	dstSettingsPath := filepath.Join(dstRoot, "config", "settings.yaml")
	dstSchemesUser := filepath.Join(dstRoot, "schemes", "user")
	dstRecipes := filepath.Join(dstRoot, "recipes")
	if _, err := LoadOrCreate(dstSettingsPath, dstRoot); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(dstSchemesUser, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dstSchemesUser, "my_scheme.yaml"), []byte("old-collision-scheme"), 0o644); err != nil {
		t.Fatal(err)
	}

	impRes, err := ImportMigrationPack(zipPath, dstRoot, dstSettingsPath, dstSchemesUser, dstRecipes, nil, nil)
	if err != nil {
		t.Fatalf("ImportMigrationPack failed: %v", err)
	}
	if !impRes.SettingsImported || impRes.SchemeCount != 1 || impRes.RecipeCount != 1 || impRes.BackupDir == "" || len(impRes.RelocatedFields) < 3 {
		t.Fatalf("unexpected ImportMigrationPack result: %+v", impRes)
	}

	// Verify overwritten scheme was backed up
	bakBytes, err := os.ReadFile(filepath.Join(impRes.BackupDir, "schemes", "user", "my_scheme.yaml"))
	if err != nil || string(bakBytes) != "old-collision-scheme" {
		t.Fatalf("expected overwritten scheme backed up, got %q err=%v", string(bakBytes), err)
	}

	// Verify imported settings loaded on MachineB have MachineB paths and MachineA preferences
	mgrB, err := LoadOrCreate(dstSettingsPath, dstRoot)
	if err != nil {
		t.Fatal(err)
	}
	gotB := mgrB.Get()
	if gotB.Appearance.ThemeMode != ThemeDark || gotB.RepackDefaults.CompressionLevel != 9 {
		t.Fatalf("expected preferences imported, got %+v", gotB)
	}
	if !strings.EqualFold(gotB.Paths.ProjectsDir, filepath.Join(dstRoot, "projects")) {
		t.Fatalf("expected ProjectsDir relocated to MachineB, got %s", gotB.Paths.ProjectsDir)
	}
}
