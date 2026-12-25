package app

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"omniforge/internal/core/sysinfo"
)

func TestServiceSelfHealsCorruptSettingsSchemeAndRecipeOnBoot(t *testing.T) {
	dataRoot := filepath.Join(t.TempDir(), "OmniForge_Data")
	if err := os.MkdirAll(filepath.Join(dataRoot, "config"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(dataRoot, "schemes", "user"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(dataRoot, "recipes"), 0o755); err != nil {
		t.Fatal(err)
	}

	// Corrupt settings.yaml, one user scheme, and one recipe
	if err := os.WriteFile(filepath.Join(dataRoot, "config", "settings.yaml"), []byte("bad: [yaml\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dataRoot, "schemes", "user", "broken_scheme.yaml"), []byte("not: [valid"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dataRoot, "recipes", "broken_recipe.yaml"), []byte("not: [valid"), 0o644); err != nil {
		t.Fatal(err)
	}

	svc, err := NewService(dataRoot)
	if err != nil {
		t.Fatalf("NewService must self-heal corrupt files and boot cleanly, got err: %v", err)
	}
	defer svc.Shutdown(nil)

	boot := svc.GetBootstrapState()
	if !boot.OK {
		t.Fatalf("GetBootstrapState failed: %+v", boot.Error)
	}
	joined := strings.Join(boot.Data.StartupNotices, " | ")
	if !strings.Contains(joined, "设置文件损坏") || !strings.Contains(joined, "broken_scheme.yaml") || !strings.Contains(joined, "broken_recipe.yaml") {
		t.Fatalf("expected all 3 self-healing notices in StartupNotices, got: %q", joined)
	}

	// Lists must still work cleanly despite corrupted siblings
	if sList := svc.ListSchemes(); !sList.OK || len(sList.Data) == 0 {
		t.Fatalf("ListSchemes failed after corrupt user scheme: %+v", sList)
	}
	if rList := svc.ListRecipes(); !rList.OK {
		t.Fatalf("ListRecipes failed after corrupt recipe: %+v", rList)
	}
}

func TestServiceMigrationPackExportImportRoundtrip(t *testing.T) {
	rootA := filepath.Join(t.TempDir(), "PC_A", "OmniForge_Data")
	svcA, err := NewService(rootA)
	if err != nil {
		t.Fatal(err)
	}
	defer svcA.Shutdown(nil)

	curA := svcA.GetBootstrapState().Data.Settings
	curA.Appearance.ThemeMode = "dark"
	curA.RepackDefaults.CompressionLevel = 8
	if upd := svcA.UpdateSettings(curA); !upd.OK {
		t.Fatalf("UpdateSettings failed: %+v", upd.Error)
	}

	packPath := filepath.Join(t.TempDir(), "omni-migrate.zip")
	exp := svcA.ExportSettingsMigrationPack(packPath)
	if !exp.OK || !exp.Data.SettingsIncluded {
		t.Fatalf("ExportSettingsMigrationPack failed: %+v", exp)
	}

	rootB := sysinfo.ExpandLongPath(filepath.Join(t.TempDir(), "PC_B", "OmniForge_Data"))
	svcB, err := NewService(rootB)
	if err != nil {
		t.Fatal(err)
	}
	defer svcB.Shutdown(nil)

	imp := svcB.ImportSettingsMigrationPack(packPath)
	if !imp.OK || !imp.Data.SettingsImported || imp.Data.BackupDir == "" || len(imp.Data.RelocatedFields) == 0 {
		t.Fatalf("ImportSettingsMigrationPack unexpected result: %+v", imp)
	}

	gotB := svcB.GetBootstrapState().Data.Settings
	if gotB.Appearance.ThemeMode != "dark" || gotB.RepackDefaults.CompressionLevel != 8 {
		t.Fatalf("expected settings transferred to svcB, got %+v", gotB)
	}
	if !strings.EqualFold(gotB.Paths.ProjectsDir, filepath.Join(rootB, "projects")) {
		t.Fatalf("expected ProjectsDir relocated to rootB, got %s", gotB.Paths.ProjectsDir)
	}
}
