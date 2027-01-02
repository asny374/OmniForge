package porting

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestReq05VintfAlignMinimalXMLDiffPreservesNamespacesAndReparses(t *testing.T) {
	donorRoot := t.TempDir()
	baseRoot := t.TempDir()

	donorVintf := filepath.Join(donorRoot, "vendor", "etc", "vintf", "manifest")
	baseVintf := filepath.Join(baseRoot, "vendor", "etc", "vintf", "manifest")
	donorMatDir := filepath.Join(donorRoot, "system", "etc", "vintf")
	for _, d := range []string{donorVintf, baseVintf, donorMatDir} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}

	donorAonXML := `<?xml version="1.0" encoding="utf-8"?>
<manifest version="1.0" type="device" xmlns:oplus="http://oplus.com/vintf">
    <hal format="aidl" override="true">
        <name>vendor.oplus.hardware.aon</name>
        <version>2</version>
        <interface>
            <name>IAonService</name>
            <instance>default</instance>
        </interface>
    </hal>
    <hal format="hidl">
        <name>vendor.oplus.hardware.unrelated</name>
        <version>1.0</version>
        <interface>
            <name>IUnrelated</name>
            <instance>default</instance>
        </interface>
    </hal>
</manifest>
`
	baseAonXML := `<?xml version="1.0" encoding="utf-8"?>
<manifest version="1.0" type="device" xmlns:oplus="http://oplus.com/vintf">
    <hal format="aidl" override="true">
        <name>vendor.oplus.hardware.aon</name>
        <version>1</version>
        <interface>
            <name>IAonService</name>
            <instance>default</instance>
        </interface>
    </hal>
    <hal format="hidl">
        <name>vendor.oplus.hardware.unrelated</name>
        <version>1.0</version>
        <interface>
            <name>IUnrelated</name>
            <instance>default</instance>
        </interface>
    </hal>
</manifest>
`
	frameworkMatrixXML := `<compatibility-matrix version="2.0" type="framework">
    <hal format="aidl" optional="false">
        <name>android.hardware.power</name>
        <version>4</version>
        <interface>
            <name>IPower</name>
            <instance>default</instance>
        </interface>
    </hal>
</compatibility-matrix>
`
	_ = os.WriteFile(filepath.Join(donorVintf, "manifest_oplus_aon.xml"), []byte(donorAonXML), 0o644)
	_ = os.WriteFile(filepath.Join(baseVintf, "manifest_oplus_aon.xml"), []byte(baseAonXML), 0o644)
	_ = os.WriteFile(filepath.Join(donorMatDir, "compatibility_matrix.xml"), []byte(frameworkMatrixXML), 0o644)

	rep := AlignVintfDiff(donorRoot, baseRoot, "", "")
	if rep.VersionDiffCount != 1 {
		t.Fatalf("expected 1 version_diff (IAonService 1 vs 2), got %+v", rep)
	}
	if rep.MatrixMissingCount != 1 {
		t.Fatalf("expected 1 matrix_required_missing (IPower), got %+v", rep)
	}

	// Filter by filename & interface
	filtered := AlignVintfDiff(donorRoot, baseRoot, "manifest_oplus_aon.xml", "IAonService")
	if len(filtered.Items) != 1 || filtered.Items[0].Status != "version_diff" {
		t.Fatalf("filter failed: %+v", filtered.Items)
	}
	targetKey := filtered.Items[0].Key

	// Apply selection ("donor") with snapshot
	snaps, err := NewSnapshotStore(filepath.Join(t.TempDir(), "snaps"))
	if err != nil {
		t.Fatalf("NewSnapshotStore failed: %v", err)
	}
	plan, err := ApplyVintfAlignmentPatch(donorRoot, baseRoot, []VintfAlignSelection{
		{Key: targetKey, Choice: "donor"},
	}, snaps, "b1", "c1")
	if err != nil {
		t.Fatalf("ApplyVintfAlignmentPatch failed: %v", err)
	}
	if !plan.Applied || len(plan.Files) != 1 || plan.SnapshotID == "" {
		t.Fatalf("unexpected apply plan: %+v", plan)
	}
	patchedRaw, _ := os.ReadFile(filepath.Join(baseVintf, "manifest_oplus_aon.xml"))
	patchedStr := string(patchedRaw)
	if !strings.Contains(patchedStr, `xmlns:oplus="http://oplus.com/vintf"`) {
		t.Fatalf("expected XML namespace preserved, got:\n%s", patchedStr)
	}
	if !strings.Contains(patchedStr, `vendor.oplus.hardware.unrelated`) {
		t.Fatalf("expected unrelated HAL untouched, got:\n%s", patchedStr)
	}
	if strings.Contains(plan.CombinedDiff, "IUnrelated") {
		t.Fatalf("diff must only touch target interface block, got:\n%s", plan.CombinedDiff)
	}

	// Re-parse after patch -> IAonService is now matched!
	afterRep := AlignVintfDiff(donorRoot, baseRoot, "manifest_oplus_aon.xml", "IAonService")
	if len(afterRep.Items) != 1 || afterRep.Items[0].Status != "matched" || afterRep.Items[0].BaseVersion != "2" {
		t.Fatalf("re-parse after patch mismatch: %+v", afterRep.Items)
	}
}
