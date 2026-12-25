//go:build windows

package app

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"omniforge/internal/core/apperr"
	"omniforge/internal/core/debloat"
	"omniforge/internal/core/fsctx"
	"omniforge/internal/core/recipe"
	"omniforge/internal/core/taskqueue"
)

func createManagedPartitionProject(t *testing.T, svc *Service, outputRoot, partition, fsType, propText string, withApp bool) partitionProject {
	t.Helper()
	proj, err := svc.newPartitionProject(outputRoot)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(proj.WorkTree, 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(proj.WorkTree, "build.prop"), []byte(propText), 0644); err != nil {
		t.Fatal(err)
	}
	if withApp {
		createMinimalAPK(t, filepath.Join(proj.WorkTree, "data-app", "MiBrowser", "MiBrowser.apk"))
	}
	bundle := &fsctx.ContextBundle{
		Meta: fsctx.Metadata{
			PartitionName:  partition,
			FilesystemType: fsType,
		},
		FsConfig:     map[string]fsctx.FsConfigEntry{"": {RelPath: "", UID: 0, GID: 0, Mode: 0755}},
		FileContexts: map[string]string{"": "u:object_r:system_file:s0"},
		Symlinks:     map[string]string{},
	}
	if err := bundle.Save(proj.ContextDir); err != nil {
		t.Fatal(err)
	}
	if err := proj.register(); err != nil {
		t.Fatal(err)
	}
	return proj
}

func TestBatch63RecipeCaptureCompatibilityReplayAndFactoryReset(t *testing.T) {
	root := t.TempDir()
	dataRoot := filepath.Join(root, "程序 数据")
	projectsRoot := filepath.Join(root, "工程 目录")

	svc, err := NewService(dataRoot)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { svc.Shutdown(context.Background()) })

	origProp := "ro.miui.region=GLOBAL\nro.legacy.flag=1\n"
	srcProj := createManagedPartitionProject(t, svc, projectsRoot, "product", "erofs", origProp, true)
	matchProj := createManagedPartitionProject(t, svc, projectsRoot, "product_b", "erofs", origProp, true)
	mismatchProj := createManagedPartitionProject(t, svc, projectsRoot, "system", "ext4", origProp, false)

	// 1. Capture recipe from srcProj (writes to both <dataRoot>/recipes/ and <projectDir>/recipes/).
	capResp := svc.CaptureProjectRecipe(RecipeCaptureRequest{
		WorkTree:    srcProj.WorkTree,
		Name:        "小米 product 标准精简与属性",
		Description: "切换国行区域并生成无损精简模块",
		PropEdits: []recipe.PropEditRule{
			{File: filepath.Join(srcProj.WorkTree, "build.prop"), Key: "ro.miui.region", Value: "CN"},
			{File: "build.prop", Key: "ro.legacy.flag", Delete: true},
		},
		DebloatMode:  debloat.ModeModule,
		DebloatPaths: []string{"data-app/MiBrowser"},
	})
	if !capResp.OK {
		t.Fatalf("CaptureProjectRecipe failed: %+v", capResp.Error)
	}
	entry := capResp.Data
	if entry.ProjectMirrorPath == "" {
		t.Fatalf("expected project recipes/ mirror path")
	}
	if _, err := os.Stat(entry.Path); err != nil {
		t.Fatalf("global recipe file missing: %v", err)
	}
	if _, err := os.Stat(entry.ProjectMirrorPath); err != nil {
		t.Fatalf("project mirror recipe file missing: %v", err)
	}

	// 2. Check compatibility: mismatch blocked, match passes.
	badCompat := svc.CheckRecipeCompatibility(entry.ID, mismatchProj.WorkTree)
	if !badCompat.OK || badCompat.Data.Compatible || len(badCompat.Data.Issues) < 3 {
		t.Fatalf("expected mismatch compatibility report with >=3 issues, got %+v", badCompat)
	}
	goodCompat := svc.CheckRecipeCompatibility(entry.ID, matchProj.WorkTree)
	if !goodCompat.OK || !goodCompat.Data.Compatible {
		t.Fatalf("expected compatible report for product_b, got %+v", goodCompat)
	}

	// 3. Replay on mismatched target is strictly blocked (OF-4001) and does not modify build.prop.
	badReplayTask := waitImageTestTask(t, svc, svc.ReplayRecipe(entry.ID, mismatchProj.WorkTree, projectsRoot, false))
	if badReplayTask.Status != taskqueue.StatusFailed || badReplayTask.PublicError == nil || badReplayTask.PublicError.Code != apperr.CodePrecheckBlocked {
		t.Fatalf("expected OF-4001 failure on mismatched target, got %+v", badReplayTask)
	}
	untouched, err := os.ReadFile(filepath.Join(mismatchProj.WorkTree, "build.prop"))
	if err != nil || string(untouched) != origProp {
		t.Fatalf("mismatched target build.prop modified: %q", string(untouched))
	}

	// 4. Replay on compatible target succeeds, updates build.prop with propedit history, builds module ZIP, and writes JSON report.
	goodReplayTask := waitImageTestTask(t, svc, svc.ReplayRecipe(entry.ID, matchProj.WorkTree, projectsRoot, false))
	if goodReplayTask.Status != taskqueue.StatusSucceeded {
		t.Fatalf("ReplayRecipe on compatible target failed: %+v", goodReplayTask.PublicError)
	}
	replayExport := goodReplayTask.ResultData.(RecipeReplayExport)
	if replayExport.PropEditsApplied != 2 || replayExport.DebloatModule == nil || replayExport.ModuleOutputDir == "" {
		t.Fatalf("unexpected replay export: %+v", replayExport)
	}
	if _, err := os.Stat(replayExport.ReportPath); err != nil {
		t.Fatalf("replay report missing: %v", err)
	}
	propSnap := svc.ReadProp(matchProj.WorkTree, filepath.Join(matchProj.WorkTree, "build.prop"))
	if !propSnap.OK || len(propSnap.Data.History) != 2 {
		t.Fatalf("expected 2 propedit revisions after replay, got %+v", propSnap)
	}
	updatedProp, err := os.ReadFile(filepath.Join(matchProj.WorkTree, "build.prop"))
	if err != nil || !strings.Contains(string(updatedProp), "ro.miui.region=CN") || strings.Contains(string(updatedProp), "ro.legacy.flag") {
		t.Fatalf("unexpected replayed build.prop: %q", string(updatedProp))
	}

	// 5. Remove-mode recipe requires confirmRemove == true.
	rmCap := svc.CaptureProjectRecipe(RecipeCaptureRequest{
		WorkTree:     srcProj.WorkTree,
		Name:         "删本体配方",
		DebloatMode:  debloat.ModeRemove,
		DebloatPaths: []string{"data-app/MiBrowser"},
	})
	if !rmCap.OK {
		t.Fatalf("CaptureProjectRecipe remove mode failed: %+v", rmCap.Error)
	}
	blockedRemove := svc.ReplayRecipe(rmCap.Data.ID, matchProj.WorkTree, projectsRoot, false)
	if blockedRemove.OK || blockedRemove.Error == nil || blockedRemove.Error.Code != apperr.CodePrecheckBlocked {
		t.Fatalf("expected OF-4001 when confirmRemove is false, got %+v", blockedRemove)
	}
	okRemoveTask := waitImageTestTask(t, svc, svc.ReplayRecipe(rmCap.Data.ID, matchProj.WorkTree, projectsRoot, true))
	if okRemoveTask.Status != taskqueue.StatusSucceeded {
		t.Fatalf("ReplayRecipe remove mode with confirmation failed: %+v", okRemoveTask.PublicError)
	}
	if _, err := os.Stat(filepath.Join(matchProj.WorkTree, "data-app", "MiBrowser")); !os.IsNotExist(err) {
		t.Fatalf("expected MiBrowser to be removed after confirmed remove replay")
	}

	// 6. Export + Import round-trip with Chinese + space path.
	exportDest := filepath.Join(root, "导出 配方", "分享 配方.yaml")
	expRes := svc.ExportRecipeFile(entry.ID, exportDest)
	if !expRes.OK {
		t.Fatalf("ExportRecipeFile failed: %+v", expRes.Error)
	}
	impRes := svc.ImportRecipeFile(exportDest)
	if !impRes.OK || impRes.Data.ID == entry.ID {
		t.Fatalf("ImportRecipeFile failed: %+v", impRes)
	}

	// 7. FactoryReset removes recipes/, recipe-reports/, and generated module output dir.
	reset := svc.FactoryReset(factoryResetConfirmation)
	if !reset.OK {
		t.Fatalf("FactoryReset failed: %+v", reset.Error)
	}
	for _, shouldBeGone := range []string{
		filepath.Join(dataRoot, "recipes"),
		filepath.Join(dataRoot, recipeReportsDir),
		replayExport.ModuleOutputDir,
	} {
		if _, err := os.Stat(shouldBeGone); !os.IsNotExist(err) {
			t.Fatalf("FactoryReset did not remove %s (err=%v)", shouldBeGone, err)
		}
	}
}
