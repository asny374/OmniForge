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
		PrecheckRules:     map[string]bool{"P2": false},
	}
	projComp := 9
	projOvr := &LayerOverrides{
		LayerName:        "proj-a",
		CompressionLevel: &projComp,
		PrecheckRules:    map[string]bool{"P4": false},
	}

	mgr.SetActiveOverrides(schemeOvr, projOvr)

	// Mutate caller's structs, pointers, and maps after passing them to Manager.
	comp = 1
	fmtVal = "fastboot_script"
	verify = true
	schemeOvr.PrecheckRules["P2"] = true
	schemeOvr.PrecheckRules["P3"] = false
	projComp = 0
	projOvr.PrecheckRules["P4"] = true

	eff := mgr.GetEffective()
	if eff.CompressionLevel.Value != 9 || eff.OutputFormat.Value != "single_img" || eff.VerifyAfterRepack.Value != false {
		t.Fatalf("external pointer mutation leaked into Manager: %+v", eff)
	}
	if eff.PrecheckRules["P2"].Value != false || eff.PrecheckRules["P3"].Value != true || eff.PrecheckRules["P4"].Value != false {
		t.Fatalf("external map mutation leaked into Manager: %+v", eff.PrecheckRules)
	}

	// Also verify SetSchemeOverride deep-copies.
	comp2 := 5
	scheme2 := &LayerOverrides{
		CompressionLevel: &comp2,
		PrecheckRules:    map[string]bool{"P1": false},
	}
	mgr.SetSchemeOverride(scheme2)
	comp2 = 2
	scheme2.PrecheckRules["P1"] = true
	eff2 := mgr.GetEffective()
	if eff2.PrecheckRules["P1"].Value != false {
		t.Fatalf("SetSchemeOverride did not deep-copy PrecheckRules: %+v", eff2.PrecheckRules)
	}
}
