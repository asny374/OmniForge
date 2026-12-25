package settings

import (
	"path/filepath"
	"testing"
)

func TestSetOverridesDeepCopiesMutations(t *testing.T) {
	baseDir := t.TempDir()
	mgr, err := LoadOrCreate(filepath.Join(baseDir, "settings.yaml"), baseDir)
	if err != nil {
		t.Fatal(err)
	}

	comp := 3
	fmtVal := "single_img"
	verify := false
	schemeOvr := &LayerOverrides{
		LayerName:         "scheme-a",
		CompressionLevel:  &comp,
		OutputFormat:      &fmtVal,
		VerifyAfterRepack: &verify,
	}
	projComp := 9
	projOvr := &LayerOverrides{
		LayerName:        "proj-a",
		CompressionLevel: &projComp,
	}

	mgr.SetActiveOverrides(schemeOvr, projOvr)

	// Mutate caller's structs and pointers after passing them to Manager.
	comp = 1
	fmtVal = "fastboot_script"
	verify = true
	projComp = 0

	eff := mgr.GetEffective()
	if eff.CompressionLevel.Value != 9 || eff.OutputFormat.Value != "single_img" || eff.VerifyAfterRepack.Value != false {
		t.Fatalf("external pointer mutation leaked into Manager: %+v", eff)
	}

	// Also verify SetSchemeOverride deep-copies.
	comp2 := 5
	scheme2 := &LayerOverrides{
		CompressionLevel: &comp2,
	}
	mgr.SetSchemeOverride(scheme2)
	comp2 = 2
	eff2 := mgr.GetEffective()
	if eff2.CompressionLevel.Value != 9 { // project override still wins
		t.Fatalf("unexpected CompressionLevel: %+v", eff2.CompressionLevel)
	}
	mgr.SetActiveOverrides(scheme2, nil)
	if eff3 := mgr.GetEffective(); eff3.CompressionLevel.Value != 2 {
		t.Fatalf("unexpected CompressionLevel after direct scheme2 update: %+v", eff3.CompressionLevel)
	}
}
