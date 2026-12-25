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
	"omniforge/internal/core/recipe"
	"omniforge/internal/core/taskqueue"
)

func TestBatch65BatchReplayInventoryReportsAndFactoryReset(t *testing.T) {
	root := t.TempDir()
	dataRoot := filepath.Join(root, "程序 数据")
	projectsRoot := filepath.Join(root, "批量 工程 目录")

	svc, err := NewService(dataRoot)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { svc.Shutdown(context.Background()) })

	origProp := "ro.miui.region=GLOBAL\nro.drop.me=1\n"
	srcProj := createManagedPartitionProject(t, svc, projectsRoot, "product", "erofs", origProp, true)
	targetA := createManagedPartitionProject(t, svc, projectsRoot, "product_a", "erofs", origProp, true)
	targetB := createManagedPartitionProject(t, svc, projectsRoot, "product_b", "erofs", origProp, true)
	mismatch := createManagedPartitionProject(t, svc, projectsRoot, "system", "ext4", origProp, false)

	// 1. ListPartitionWorkTrees discovers all 4 registered partition worktrees with real fsctx metadata.
	listResp := svc.ListPartitionWorkTrees()
	if !listResp.OK || len(listResp.Data) != 4 {
		t.Fatalf("expected 4 discovered worktrees, got %+v", listResp)
	}

	// 2. Capture reusable recipe from srcProj.
	capResp := svc.CaptureProjectRecipe(RecipeCaptureRequest{
		WorkTree: srcProj.WorkTree,
		Name:     "批量精简与区域属性配方",
		PropEdits: []recipe.PropEditRule{
			{File: "build.prop", Key: "ro.miui.region", Value: "CN"},
			{File: "build.prop", Key: "ro.drop.me", Delete: true},
		},
		DebloatMode:  debloat.ModeModule,
		DebloatPaths: []string{"data-app/MiBrowser"},
	})
	if !capResp.OK {
		t.Fatalf("CaptureProjectRecipe failed: %+v", capResp.Error)
	}
	recipeID := capResp.Data.ID

	// 3. Replay batch across 2 compatible targets + 1 incompatible target + 1 nonexistent path (with a duplicate to test dedup).
	missingPath := filepath.Join(root, "不存在的 目录", "work", "分区内容")
	batchTask := waitImageTestTask(t, svc, svc.ReplayRecipeBatch(
		recipeID,
		[]string{targetA.WorkTree, mismatch.WorkTree, targetB.WorkTree, targetA.WorkTree, missingPath},
		projectsRoot,
		false,
	))
	if batchTask.Status != taskqueue.StatusSucceeded {
		t.Fatalf("ReplayRecipeBatch failed: %+v", batchTask.PublicError)
	}
	exp := batchTask.ResultData.(BatchReplayExport)
	if exp.TotalTargets != 4 || exp.SucceededCount != 2 || exp.BlockedCount != 1 || exp.FailedCount != 1 {
		t.Fatalf("unexpected batch export summary: %+v", exp)
	}
	if _, err := os.Stat(exp.ReportPath); err != nil {
		t.Fatalf("missing batch JSON report: %v", err)
	}
	mdBytes, err := os.ReadFile(exp.MarkdownPath)
	if err != nil || !strings.Contains(string(mdBytes), "成功 2") || !strings.Contains(string(mdBytes), "不兼容拦截 1") {
		t.Fatalf("unexpected batch Markdown report: %q err=%v", string(mdBytes), err)
	}

	// Verify compatible targets updated with propedit history and module outputs created; incompatible target untouched.
	var modDirs []string
	for _, item := range exp.Items {
		if item.Status == recipe.BatchStatusSucceeded && item.ModuleOutputDir != "" {
			modDirs = append(modDirs, item.ModuleOutputDir)
		}
	}
	if len(modDirs) != 2 {
		t.Fatalf("expected 2 module output dirs, got %v", modDirs)
	}
	for _, wt := range []string{targetA.WorkTree, targetB.WorkTree} {
		snap := svc.ReadProp(wt, filepath.Join(wt, "build.prop"))
		if !snap.OK || len(snap.Data.History) != 2 {
			t.Fatalf("expected 2 propedit revisions on %s, got %+v", wt, snap)
		}
	}
	untouched, err := os.ReadFile(filepath.Join(mismatch.WorkTree, "build.prop"))
	if err != nil || string(untouched) != origProp {
		t.Fatalf("mismatched target was modified: %q", string(untouched))
	}

	// 4. Remove-mode batch replay enforces confirmRemove == true.
	rmCap := svc.CaptureProjectRecipe(RecipeCaptureRequest{
		WorkTree:     srcProj.WorkTree,
		Name:         "批量删本体配方",
		DebloatMode:  debloat.ModeRemove,
		DebloatPaths: []string{"data-app/MiBrowser"},
	})
	if !rmCap.OK {
		t.Fatalf("CaptureProjectRecipe remove failed: %+v", rmCap.Error)
	}
	unconfirmed := svc.ReplayRecipeBatch(rmCap.Data.ID, []string{targetA.WorkTree}, projectsRoot, false)
	if unconfirmed.OK || unconfirmed.Error == nil || unconfirmed.Error.Code != apperr.CodePrecheckBlocked {
		t.Fatalf("expected OF-4001 on unconfirmed batch remove, got %+v", unconfirmed)
	}

	// 5. FactoryReset cleans recipe-reports and generated module output directories.
	reset := svc.FactoryReset(factoryResetConfirmation)
	if !reset.OK {
		t.Fatalf("FactoryReset failed: %+v", reset.Error)
	}
	for _, gone := range append(modDirs, filepath.Join(dataRoot, recipeReportsDir)) {
		if _, err := os.Stat(gone); !os.IsNotExist(err) {
			t.Fatalf("FactoryReset did not remove %s (err=%v)", gone, err)
		}
	}
}
