package porting

import (
	"context"
	"os"
	"path/filepath"
	"testing"
)

func TestAnalyzePartitionsPropsAndFeaturesEndToEnd(t *testing.T) {
	tmp := t.TempDir()
	donorRoot := filepath.Join(tmp, "donor")
	baseRoot := filepath.Join(tmp, "base")

	mustWrite := func(p, body string) {
		t.Helper()
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	// Build realistic donor & base unpacked partition worktrees
	mustWrite(filepath.Join(donorRoot, "03-已解包分区", "system", "work", "system", "build.prop"),
		"ro.build.version.incremental=OS2.0.10.0\nro.product.model=DonorModel\nro.mi.os.version.name=OS2.0\n")
	mustWrite(filepath.Join(donorRoot, "03-已解包分区", "product", "work", "product", "etc", "build.prop"),
		"ro.product.product.brand=Xiaomi\n")
	mustWrite(filepath.Join(donorRoot, "03-已解包分区", "product", "work", "product", "etc", "device_features", "feat.xml"),
		`<features><bool name="support_aod">true</bool><bool name="support_dolby">true</bool></features>`)
	mustWrite(filepath.Join(donorRoot, "03-已解包分区", "vendor", "work", "vendor", "build.prop"),
		"ro.product.vendor.device=donor_codename\nro.hardware=qcom_donor\n")

	mustWrite(filepath.Join(baseRoot, "03-已解包分区", "system", "work", "system", "build.prop"),
		"ro.build.version.incremental=V14.0.5.0\nro.product.model=TargetModel\n")
	mustWrite(filepath.Join(baseRoot, "03-已解包分区", "product", "work", "product", "etc", "device_features", "feat.xml"),
		`<features><bool name="support_aod">false</bool></features>`)
	mustWrite(filepath.Join(baseRoot, "03-已解包分区", "vendor", "work", "vendor", "build.prop"),
		"ro.product.vendor.device=target_codename\nro.hardware=qcom_target\n")
	mustWrite(filepath.Join(baseRoot, "03-已解包分区", "odm", "work", "odm", "etc", "build.prop"),
		"ro.product.odm.name=target_odm\n")

	ctx := context.Background()
	donorInsp, err := InspectInputSource(ctx, donorRoot, "donor")
	if err != nil {
		t.Fatalf("InspectInputSource(donor): %v", err)
	}
	baseInsp, err := InspectInputSource(ctx, baseRoot, "base")
	if err != nil {
		t.Fatalf("InspectInputSource(base): %v", err)
	}
	if donorInsp.PartitionCount != 3 || baseInsp.PartitionCount != 4 {
		t.Fatalf("unexpected partition counts: donor=%d base=%d", donorInsp.PartitionCount, baseInsp.PartitionCount)
	}

	// Simulate super budget smaller than total to verify OverBudget flag
	baseInsp.SuperBudgetBytes = 50
	plan := BuildPartitionDecisionPlan(&donorInsp, &baseInsp, nil, PortSameBrand)
	if len(plan.Rows) != 4 {
		t.Fatalf("expected 4 merged partition rows, got %d", len(plan.Rows))
	}
	actionByName := map[string]string{}
	for _, r := range plan.Rows {
		actionByName[r.Name] = r.Action
	}
	if actionByName["system"] != "donor" || actionByName["product"] != "donor" || actionByName["vendor"] != "base" || actionByName["odm"] != "base" {
		t.Fatalf("default same_brand strategy mismatch: %+v", actionByName)
	}
	if !plan.OverBudget {
		t.Fatalf("expected OverBudget=true when budget=50 and used=%d", plan.SuperUsedBytes)
	}

	// Prop comparison & default rule check
	propRep, err := CompareProps(donorRoot, baseRoot)
	if err != nil {
		t.Fatalf("CompareProps: %v", err)
	}
	if propRep.ConflictCount < 3 {
		t.Fatalf("expected >= 3 conflicting prop keys, got %+v", propRep)
	}
	choiceByKey := map[string]string{}
	for _, it := range propRep.Items {
		choiceByKey[it.Group+":"+it.Key] = it.SuggestedChoice
	}
	if choiceByKey["system/build.prop:ro.build.version.incremental"] != "donor" {
		t.Fatalf("expected system version key to default to donor, got %+v", choiceByKey)
	}
	if choiceByKey["system/build.prop:ro.product.model"] != "base" {
		t.Fatalf("expected ro.product.model to default to base, got %+v", choiceByKey)
	}
	if choiceByKey["vendor/build.prop:ro.product.vendor.device"] != "base" {
		t.Fatalf("expected vendor device prop to default to base, got %+v", choiceByKey)
	}

	// Feature XML comparison
	featRep, err := CompareFeatures(donorRoot, baseRoot)
	if err != nil {
		t.Fatalf("CompareFeatures: %v", err)
	}
	if featRep.ConflictCount != 1 || featRep.TotalItems != 2 {
		t.Fatalf("expected 1 feature conflict (support_aod) and 2 total diffs (+support_dolby), got %+v", featRep)
	}
}
