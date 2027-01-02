package propedit

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestReq04OverrideChainLoadOrderAndSelectiveAlign(t *testing.T) {
	root := t.TempDir()
	write := func(rel, content string) {
		t.Helper()
		p := filepath.Join(root, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	// Define ro.product.model in 3 partitions (vendor -> system -> odm); odm must win in load order!
	write("vendor/build.prop", "ro.product.model=VendorModel\nro.product.brand=SameBrand\nro.product.mod_device=houji\n")
	write("system/build.prop", "ro.product.model=SystemModel\nro.product.brand=SameBrand\nro.build.version.sdk=35\n")
	write("odm/build.prop", "ro.product.model=OdmModel\nro.product.brand=SameBrand\nro.build.version.incremental=OS2.0.1\n")

	rep, err := AnalyzeOverrideChain(root)
	if err != nil {
		t.Fatalf("AnalyzeOverrideChain failed: %v", err)
	}
	if rep.ConsistentAll {
		t.Fatalf("expected ConsistentAll=false due to ro.product.model mismatch")
	}

	var modelItem *PropChainItem
	var brandItem *PropChainItem
	var modDevItem *PropChainItem
	for i := range rep.Items {
		switch rep.Items[i].Key {
		case "ro.product.model":
			modelItem = &rep.Items[i]
		case "ro.product.brand":
			brandItem = &rep.Items[i]
		case "ro.product.mod_device":
			modDevItem = &rep.Items[i]
		}
	}
	if modelItem == nil || len(modelItem.Sources) != 3 {
		t.Fatalf("expected 3 sources for ro.product.model, got %+v", modelItem)
	}
	if modelItem.EffectiveValue != "OdmModel" || modelItem.EffectivePartition != "odm" || !modelItem.HasConflict {
		t.Fatalf("unexpected effective winner/conflict for ro.product.model: %+v", modelItem)
	}
	if brandItem == nil || brandItem.HasConflict {
		t.Fatalf("identical values across partitions should not be marked HasConflict: %+v", brandItem)
	}
	if modDevItem == nil || modDevItem.RuleTag != "5G 开关" {
		t.Fatalf("expected rule tag '5G 开关' for ro.product.mod_device, got %+v", modDevItem)
	}

	// Dry-run manual alignment touches ONLY inconsistent key (ro.product.model), never ro.product.brand!
	preview, err := PlanOrApplyConsistencyAlign(PropAlignRequest{
		TargetRoot:   root,
		Mode:         "manual",
		ManualValues: map[string]string{"ro.product.model": "UnifiedPhone", "ro.product.brand": "ShouldNotTouchConsistent"},
		DryRun:       true,
	})
	if err != nil {
		t.Fatalf("preview align failed: %v", err)
	}
	if preview.TouchedFiles != 3 || preview.ChangedKeys != 3 {
		t.Fatalf("expected 3 files / 3 changes for ro.product.model, got %+v", preview)
	}
	for _, fd := range preview.Diffs {
		if strings.Contains(fd.UnifiedDiff, "ro.product.brand") {
			t.Fatalf("consistent key ro.product.brand should not appear in diff: %s", fd.UnifiedDiff)
		}
	}

	// Apply alignment and verify snapshot + full consistency afterward!
	applied, err := PlanOrApplyConsistencyAlign(PropAlignRequest{
		TargetRoot:   root,
		Mode:         "manual",
		ManualValues: map[string]string{"ro.product.model": "UnifiedPhone"},
		DryRun:       false,
	})
	if err != nil {
		t.Fatalf("apply align failed: %v", err)
	}
	if applied.SnapshotDir == "" {
		t.Fatal("expected SnapshotDir on non-dry-run align")
	}
	// Snapshot must live OUTSIDE TargetRoot so unpacked partition worktrees are never polluted!
	if rel, rErr := filepath.Rel(root, applied.SnapshotDir); rErr == nil && filepath.IsLocal(rel) {
		t.Fatalf("propedit snapshot must NEVER be stored inside TargetRoot: %s", applied.SnapshotDir)
	}
	after, err := AnalyzeOverrideChain(root)
	if err != nil {
		t.Fatalf("re-analyze failed: %v", err)
	}
	if !after.ConsistentAll || after.ConflictCount != 0 {
		t.Fatalf("expected 0 conflicts and ConsistentAll=true after alignment, got conflicts=%d consistent=%v", after.ConflictCount, after.ConsistentAll)
	}

	// Reject newline/NUL prop injection in ManualValues!
	if _, err := PlanOrApplyConsistencyAlign(PropAlignRequest{
		TargetRoot:   root,
		Mode:         "manual",
		ManualValues: map[string]string{"ro.product.model": "Evil\nro.debuggable=1"},
		DryRun:       true,
	}); err == nil {
		t.Fatal("expected newline injection in ManualValues to be rejected")
	}
}
