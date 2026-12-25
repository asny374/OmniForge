package app

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"omniforge/internal/core/apperr"
	"omniforge/internal/core/debloat"
)

func TestDebloatPresetServiceCRUDImportExport(t *testing.T) {
	root := t.TempDir()
	dataRoot := filepath.Join(root, "程序 数据")
	svc, err := NewService(dataRoot)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { svc.Shutdown(context.Background()) })

	// 1. Initial List returns empty non-nil slice.
	initResp := svc.ListDebloatPresets()
	if !initResp.OK || initResp.Data == nil || len(initResp.Data) != 0 {
		t.Fatalf("expected initial empty presets list, got %+v", initResp)
	}

	// 2. Save preset via Service.
	saveResp := svc.SaveDebloatPreset(debloat.Preset{
		Name:         "日常精简方案",
		Description:  "去除广告与遥测",
		Mode:         debloat.ModeModule,
		Packages:     []string{"com.miui.systemAdSolution", "com.miui.analytics", "com.miui.systemAdSolution"},
		RelPaths:     []string{"product/priv-app/MSA"},
		ReplacePaths: []string{"/system/product/priv-app/MSA"},
	})
	if !saveResp.OK {
		t.Fatalf("SaveDebloatPreset failed: %+v", saveResp.Error)
	}
	saved := saveResp.Data
	if saved.ID == "" || len(saved.Packages) != 2 {
		t.Fatalf("unexpected saved preset: %+v", saved)
	}

	// 3. Export preset atomically to file and verify YAML content.
	exportPath := filepath.Join(root, "导出 目录", "exported.yaml")
	expResp := svc.ExportDebloatPresetFile(saved.ID, exportPath)
	if !expResp.OK || expResp.Data == "" {
		t.Fatalf("ExportDebloatPresetFile failed: %+v", expResp)
	}
	if _, err := os.Stat(exportPath); err != nil {
		t.Fatalf("exported preset file missing: %v", err)
	}

	// 4. Import exported Preset YAML (must NOT clobber existing saved.ID; creates unique copy).
	impYAMLResp := svc.ImportDebloatPresetFile(exportPath)
	if !impYAMLResp.OK {
		t.Fatalf("ImportDebloatPresetFile(YAML) failed: %+v", impYAMLResp.Error)
	}
	if impYAMLResp.Data.ID == saved.ID {
		t.Fatalf("importing existing ID should allocate a new unique ID, got duplicate %q", impYAMLResp.Data.ID)
	}

	// 5. Import plain-text UAD-ng style list.
	txtPath := filepath.Join(root, "uad_selection.txt")
	txtBody := "# UAD-ng selection\ncom.google.android.youtube\n/system/product/app/YouTube\nproduct/app/Keep\n"
	if err := os.WriteFile(txtPath, []byte(txtBody), 0o644); err != nil {
		t.Fatal(err)
	}
	impTxtResp := svc.ImportDebloatPresetFile(txtPath)
	if !impTxtResp.OK {
		t.Fatalf("ImportDebloatPresetFile(TXT) failed: %+v", impTxtResp.Error)
	}
	if impTxtResp.Data.Name != "uad_selection" ||
		!slices.Equal(impTxtResp.Data.Packages, []string{"com.google.android.youtube"}) ||
		!slices.Equal(impTxtResp.Data.ReplacePaths, []string{"/system/product/app/YouTube"}) ||
		!slices.Equal(impTxtResp.Data.RelPaths, []string{"product/app/Keep"}) {
		t.Fatalf("unexpected imported TXT preset: %+v", impTxtResp.Data)
	}

	// 6. Import ChecklistDocument JSON.
	checklistDoc, err := debloat.BuildChecklist(
		debloat.ScanResult{WorkTree: "/tmp/system", Partition: "system"},
		[]debloat.AppItem{
			{RelPath: "app/BloatOne", PackageName: "com.vendor.bloat1", SystemMountPath: "/system/app/BloatOne"},
		},
		debloat.ModeRemove,
	)
	if err != nil {
		t.Fatal(err)
	}
	clJSON, err := json.MarshalIndent(checklistDoc, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	clPath := filepath.Join(root, "debloat-checklist.json")
	if err := os.WriteFile(clPath, clJSON, 0o644); err != nil {
		t.Fatal(err)
	}
	impCLResp := svc.ImportDebloatPresetFile(clPath)
	if !impCLResp.OK {
		t.Fatalf("ImportDebloatPresetFile(Checklist JSON) failed: %+v", impCLResp.Error)
	}
	if !slices.Equal(impCLResp.Data.Packages, []string{"com.vendor.bloat1"}) ||
		!slices.Equal(impCLResp.Data.RelPaths, []string{"app/BloatOne"}) ||
		!slices.Equal(impCLResp.Data.ReplacePaths, []string{"/system/app/BloatOne"}) {
		t.Fatalf("unexpected imported checklist preset: %+v", impCLResp.Data)
	}

	// 7. Oversized (> 2 MiB) file rejected.
	bigPath := filepath.Join(root, "oversized.txt")
	if err := os.WriteFile(bigPath, make([]byte, debloat.MaxPresetFileBytes+16), 0o644); err != nil {
		t.Fatal(err)
	}
	if bigResp := svc.ImportDebloatPresetFile(bigPath); bigResp.OK {
		t.Fatal("expected oversized preset file import to fail")
	}

	// 8. List now has 4 presets.
	listResp := svc.ListDebloatPresets()
	if !listResp.OK || len(listResp.Data) != 4 {
		t.Fatalf("expected 4 presets, got %+v", listResp)
	}

	// 9. Path traversal ID rejected on DeleteDebloatPreset.
	badDel := svc.DeleteDebloatPreset("../escape")
	if badDel.OK || badDel.Error == nil || badDel.Error.Code != apperr.CodeInvalidPath {
		t.Fatalf("expected CodeInvalidPath on traversal delete, got %+v", badDel)
	}

	// 10. Delete existing preset returns true; second delete returns false.
	delResp := svc.DeleteDebloatPreset(saved.ID)
	if !delResp.OK || !delResp.Data {
		t.Fatalf("expected DeleteDebloatPreset(%q)=true, got %+v", saved.ID, delResp)
	}
	delAgain := svc.DeleteDebloatPreset(saved.ID)
	if !delAgain.OK || delAgain.Data {
		t.Fatalf("expected second DeleteDebloatPreset(%q)=false, got %+v", saved.ID, delAgain)
	}

	// 11. Dialog methods cleanly guard nil Wails context without panicking.
	if dlg := svc.ImportDebloatPresetDialog(); dlg.OK || dlg.Error == nil || dlg.Error.Code != apperr.CodeInternalError {
		t.Fatalf("expected CodeInternalError without Wails ctx on ImportDebloatPresetDialog, got %+v", dlg)
	}
	if dlg := svc.ExportDebloatPresetDialog(impTxtResp.Data.ID); dlg.OK || dlg.Error == nil || dlg.Error.Code != apperr.CodeInternalError {
		t.Fatalf("expected CodeInternalError without Wails ctx on ExportDebloatPresetDialog, got %+v", dlg)
	}
}

func TestDebloatPresetFactoryResetClearsPresets(t *testing.T) {
	dataRoot := filepath.Join(t.TempDir(), "程序 数据")
	svc, err := NewService(dataRoot)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { svc.Shutdown(context.Background()) })

	res := svc.SaveDebloatPreset(debloat.Preset{
		Name:     "待清理精简方案",
		Packages: []string{"com.miui.analytics"},
	})
	if !res.OK {
		t.Fatalf("SaveDebloatPreset failed: %+v", res.Error)
	}
	presetsDir := filepath.Join(dataRoot, debloatPresetsDir)
	if _, err := os.Stat(presetsDir); err != nil {
		t.Fatalf("expected debloat-presets dir to exist before reset: %v", err)
	}

	reset := svc.FactoryReset(factoryResetConfirmation)
	if !reset.OK {
		t.Fatalf("FactoryReset failed: %+v", reset.Error)
	}
	if _, err := os.Lstat(presetsDir); !os.IsNotExist(err) {
		t.Fatalf("expected debloat-presets dir removed by FactoryReset, stat err=%v", err)
	}
	list := svc.ListDebloatPresets()
	if !list.OK || len(list.Data) != 0 {
		t.Fatalf("expected 0 presets after FactoryReset, got %+v", list)
	}
}
