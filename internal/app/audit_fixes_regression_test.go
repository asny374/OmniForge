package app

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"omniforge/internal/core/settings"
	"omniforge/internal/core/sysinfo"
	"omniforge/internal/core/updater"
)

func TestPortableFolderMoveRelocatesPartitionAndFastbootProjects(t *testing.T) {
	tmp := sysinfo.ExpandLongPath(t.TempDir())
	oldRoot := filepath.Join(tmp, "old_location", "OmniForge_Data")
	newRoot := filepath.Join(tmp, "new_location", "OmniForge_Data")

	// 1. Create a partition project + fastboot project inside oldRoot/projects
	svcOld, err := NewService(oldRoot)
	if err != nil {
		t.Fatalf("NewService(oldRoot) failed: %v", err)
	}
	oldProjectsDir := filepath.Join(oldRoot, "projects")
	proj, err := svcOld.newPartitionProjectNamed(oldProjectsDir, "system")
	if err != nil {
		t.Fatalf("newPartitionProjectNamed failed: %v", err)
	}
	if err := os.MkdirAll(proj.WorkTree, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(proj.ContextDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(proj.ContextDir, "context.yaml"), []byte("schema_version: 1\npartition_name: system\nfilesystem_type: ext4\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := proj.register(); err != nil {
		t.Fatalf("proj.register failed: %v", err)
	}
	if err := svcOld.recordProjectOutput(proj.Dir); err != nil {
		t.Fatalf("recordProjectOutput failed: %v", err)
	}

	// Create a valid fastboot project record inside oldRoot/projects
	fbDir := filepath.Join(oldProjectsDir, "线刷包导入-sample")
	if err := os.MkdirAll(filepath.Join(fbDir, "partitions", "0001"), 0o755); err != nil {
		t.Fatal(err)
	}
	fbImgPath := filepath.Join(fbDir, "partitions", "0001", "boot.img")
	if err := os.WriteFile(fbImgPath, []byte("bootdata"), 0o644); err != nil {
		t.Fatal(err)
	}
	fbCanon, err := canonicalDir(fbDir)
	if err != nil {
		t.Fatal(err)
	}
	fbID := strings.TrimSuffix(projectOutputRecordName(fbCanon), ".json")
	fbRec := fastbootProjectRecord{
		SchemaVersion: 1,
		SourceSHA256:  strings.Repeat("a", 64),
		fastbootProjectSummary: fastbootProjectSummary{
			ID:         fbID,
			Directory:  fbCanon,
			Source:     filepath.Join(tmp, "external_rom.tgz"),
			CreatedAt:  time.Now().UTC().Format(time.RFC3339Nano),
			ImageCount: 1,
		},
		Images: []fastbootProjectImage{
			{
				RelativePath: "partitions/0001/boot.img",
				SHA256:       strings.Repeat("b", 64),
			},
		},
	}
	fbRec.Images[0].Image.Member = "images/boot.img"
	fbRec.Images[0].Image.Name = "boot.img"
	fbRec.Images[0].Image.Bytes = 8
	if err := svcOld.saveFastbootProject(fbRec); err != nil {
		t.Fatal(err)
	}
	if err := svcOld.recordProjectOutput(fbCanon); err != nil {
		t.Fatal(err)
	}
	svcOld.Shutdown(nil)

	// 2. Physically move the entire OmniForge_Data directory to newRoot
	if err := os.MkdirAll(filepath.Dir(newRoot), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(oldRoot, newRoot); err != nil {
		t.Fatalf("rename OmniForge_Data failed: %v", err)
	}

	// 3. Boot NewService at newRoot — all registries must relocate seamlessly!
	svcNew, err := NewService(newRoot)
	if err != nil {
		t.Fatalf("NewService(newRoot) failed: %v", err)
	}
	defer svcNew.Shutdown(nil)

	relProjDir, err := filepath.Rel(oldRoot, proj.WorkTree)
	if err != nil {
		t.Fatal(err)
	}
	newWorkTree := filepath.Join(newRoot, relProjDir)
	resolved, err := svcNew.resolvePartitionProject(newWorkTree)
	if err != nil {
		t.Fatalf("resolvePartitionProject failed after moving OmniForge_Data: %v", err)
	}
	if !resolved.Managed {
		t.Fatalf("expected managed relocated partition project")
	}

	fbList := svcNew.ListFastbootProjects()
	if !fbList.OK || len(fbList.Data) != 1 {
		t.Fatalf("expected 1 relocated fastboot project, got ok=%v len=%d", fbList.OK, len(fbList.Data))
	}
	if !strings.HasPrefix(strings.ToLower(fbList.Data[0].Directory), strings.ToLower(newRoot)) {
		t.Fatalf("fastboot project directory not relocated: %q", fbList.Data[0].Directory)
	}

	ws := svcNew.ListWorkspaceStorage()
	if !ws.OK || ws.Data.ItemCount < 2 {
		t.Fatalf("expected workspace storage to preserve relocated items, got ok=%v count=%d", ws.OK, ws.Data.ItemCount)
	}
}

func TestDataCleanupPreservesVerifiedStagedUpdateAndCleansOldBackups(t *testing.T) {
	tmp := t.TempDir()
	dataRoot := filepath.Join(tmp, "OmniForge_Data")
	svc, err := NewService(dataRoot)
	if err != nil {
		t.Fatal(err)
	}
	defer svc.Shutdown(nil)

	// Stage a verified update awaiting user install
	stageDir := filepath.Join(dataRoot, internalDataDir, "update_staging")
	extractDir := filepath.Join(stageDir, "extracted")
	if err := os.MkdirAll(extractDir, 0o755); err != nil {
		t.Fatal(err)
	}
	pkgPath := filepath.Join(stageDir, "package.zip")
	exePath := filepath.Join(extractDir, "OmniForge.exe")
	if err := os.WriteFile(pkgPath, []byte("zip-bytes"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(exePath, []byte("exe-bytes"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := updater.WriteUpdateState(updater.StateFilePath(stageDir), updater.UpdateState{
		Phase:         updater.PhaseVerified,
		TargetVersion: "1.5.2",
	}); err != nil {
		t.Fatal(err)
	}

	// Create 4 old migration-backup-* dirs (> 7 days old) so the oldest 1 is eligible for cleanup
	oldTime := time.Now().AddDate(0, 0, -20)
	for i := 1; i <= 4; i++ {
		bDir := filepath.Join(dataRoot, "migration-backup-20260101-00000"+string(rune('0'+i)))
		if err := os.MkdirAll(bDir, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(bDir, "settings.yaml"), []byte("x: 1\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		ts := oldTime.Add(time.Duration(i) * time.Hour)
		_ = os.Chtimes(bDir, ts, ts)
	}

	res := svc.RunDataCleanup(7, 10)
	if !res.OK {
		t.Fatalf("RunDataCleanup failed: %+v", res.Error)
	}
	if _, err := os.Stat(pkgPath); err != nil {
		t.Fatalf("verified update package.zip must NOT be deleted by cleanup: %v", err)
	}
	if _, err := os.Stat(exePath); err != nil {
		t.Fatalf("verified update extracted/OmniForge.exe must NOT be deleted by cleanup: %v", err)
	}
	if _, err := os.Stat(filepath.Join(dataRoot, "migration-backup-20260101-000001")); !os.IsNotExist(err) {
		t.Fatalf("oldest expired migration-backup should have been cleaned")
	}
	if _, err := os.Stat(filepath.Join(dataRoot, "migration-backup-20260101-000004")); err != nil {
		t.Fatalf("newest migration-backup should be retained")
	}
}

func TestMigrationImportReportsMissingExternalPaths(t *testing.T) {
	tmp := t.TempDir()
	srcRoot := filepath.Join(tmp, "pcA", "OmniForge_Data")
	dstRoot := filepath.Join(tmp, "pcB", "OmniForge_Data")

	svcA, err := NewService(srcRoot)
	if err != nil {
		t.Fatal(err)
	}
	missingExtDir := filepath.Join(tmp, "nonexistent_external_drive_projects")
	cfgA := svcA.settingsMgr.Get()
	cfgA.Paths.ProjectsDir = missingExtDir
	if _, err := svcA.settingsMgr.Update(cfgA); err != nil {
		t.Fatal(err)
	}
	zipPath := filepath.Join(tmp, "migration.zip")
	exp := svcA.ExportSettingsMigrationPack(zipPath)
	svcA.Shutdown(nil)
	if !exp.OK {
		t.Fatalf("ExportSettingsMigrationPack failed: %+v", exp.Error)
	}

	svcB, err := NewService(dstRoot)
	if err != nil {
		t.Fatal(err)
	}
	defer svcB.Shutdown(nil)
	imp := svcB.ImportSettingsMigrationPack(zipPath)
	if !imp.OK {
		t.Fatalf("ImportSettingsMigrationPack failed: %+v", imp.Error)
	}
	if len(imp.Data.MissingPaths) == 0 {
		raw, _ := json.Marshal(imp.Data)
		t.Fatalf("expected MissingPaths warning for nonexistent external ProjectsDir, got %s", string(raw))
	}
	if _, err := settings.LoadOrCreate(svcB.settingsMgr.ConfigPath(), dstRoot); err != nil {
		t.Fatal(err)
	}
}

func TestFactoryResetClearsStagedUpdateAndStartupNotices(t *testing.T) {
	tmp := t.TempDir()
	dataRoot := filepath.Join(tmp, "OmniForge_Data")
	svc, err := NewService(dataRoot)
	if err != nil {
		t.Fatal(err)
	}
	defer svc.Shutdown(nil)

	svc.updateMu.Lock()
	svc.stagedUpdate = &updater.StagedUpdate{Version: "1.5.2", ExtractDir: filepath.Join(tmp, "dummy")}
	svc.startupNotices = []string{"stale notice"}
	svc.updateMu.Unlock()

	res := svc.FactoryReset(factoryResetConfirmation)
	if !res.OK {
		t.Fatalf("FactoryReset failed: %+v", res.Error)
	}
	if got := svc.GetStagedUpdate(); !got.OK || got.Data != nil {
		t.Fatalf("expected stagedUpdate to be cleared after FactoryReset, got %+v", got)
	}
	if len(res.Data.StartupNotices) != 0 {
		t.Fatalf("expected StartupNotices to be cleared after FactoryReset, got %v", res.Data.StartupNotices)
	}
}
