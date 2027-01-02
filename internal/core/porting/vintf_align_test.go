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

func TestReq05VintfMultiInterfacePreservationCommentsAndHistoricalFCM(t *testing.T) {
	donorRoot := t.TempDir()
	baseRoot := t.TempDir()
	donorDir := filepath.Join(donorRoot, "vendor", "etc", "vintf")
	baseDir := filepath.Join(baseRoot, "vendor", "etc", "vintf")
	matDir := filepath.Join(donorRoot, "system", "etc", "vintf")
	for _, d := range []string{donorDir, baseDir, matDir} {
		_ = os.MkdirAll(d, 0o755)
	}

	// Commented HAL must be ignored; multi-interface <hal> has IAudio + IEffect.
	donorXML := `<manifest version="1.0" type="device">
    <!-- <hal format="aidl"><name>fake.commented.hal</name><version>9</version><interface><name>IFake</name><instance>default</instance></interface></hal> -->
    <hal format="aidl">
        <name>android.hardware.audio</name>
        <version>2</version>
        <interface><name>IAudio</name><instance>default</instance></interface>
        <interface><name>IEffect</name><instance>default</instance></interface>
    </hal>
</manifest>`
	baseXML := `<manifest version="1.0" type="device">
    <hal format="aidl">
        <name>android.hardware.audio</name>
        <version>1</version>
        <interface><name>IAudio</name><instance>default</instance></interface>
        <interface><name>IEffect</name><instance>default</instance></interface>
    </hal>
</manifest>`
	// Historical FCM level 3 requires IOldHal, but newer FCM level 8 does not -> IOldHal must NOT be flagged missing!
	_ = os.WriteFile(filepath.Join(matDir, "compatibility_matrix.3.xml"), []byte(`<compatibility-matrix version="1.0" type="framework" level="3"><hal format="hidl" optional="false"><name>android.hardware.old</name><version>1.0</version><interface><name>IOld</name><instance>default</instance></interface></hal></compatibility-matrix>`), 0o644)
	_ = os.WriteFile(filepath.Join(matDir, "compatibility_matrix.8.xml"), []byte(`<compatibility-matrix version="1.0" type="framework" level="8"></compatibility-matrix>`), 0o644)
	_ = os.WriteFile(filepath.Join(donorDir, "manifest.xml"), []byte(donorXML), 0o644)
	_ = os.WriteFile(filepath.Join(baseDir, "manifest.xml"), []byte(baseXML), 0o644)

	rep := AlignVintfDiff(donorRoot, baseRoot, "", "")
	for _, it := range rep.Items {
		if strings.Contains(it.Interface, "IFake") {
			t.Fatalf("XML comment HAL should have been stripped: %+v", it)
		}
		if strings.Contains(it.Interface, "IOld") {
			t.Fatalf("superseded historical FCM.3 HAL should not trigger missing: %+v", it)
		}
	}

	// Select ONLY IAudio for donor update -> sibling IEffect MUST remain intact in base manifest.xml!
	var audioKey string
	for _, it := range rep.Items {
		if it.Interface == "android.hardware.audio::IAudio" {
			audioKey = it.Key
		}
	}
	if audioKey == "" {
		t.Fatalf("missing IAudio item in %+v", rep.Items)
	}
	plan, err := BuildVintfAlignmentPatchPlan(donorRoot, baseRoot, []VintfAlignSelection{{Key: audioKey, Choice: "donor"}})
	if err != nil || len(plan.Files) != 1 {
		t.Fatalf("BuildVintfAlignmentPatchPlan failed: %+v err=%v", plan, err)
	}
	if !strings.Contains(plan.Files[0].PatchedXML, "IEffect") {
		t.Fatalf("sibling interface IEffect was wiped when patching IAudio:\n%s", plan.Files[0].PatchedXML)
	}
}
