package porting

import (
	"archive/zip"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestFilePatchPropVintfAndSnapshotRollback(t *testing.T) {
	tmp := t.TempDir()
	donor := filepath.Join(tmp, "donor")
	target := filepath.Join(tmp, "target")
	snapDir := filepath.Join(tmp, "snaps")

	mustWrite := func(p, body string) {
		t.Helper()
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	mustWrite(filepath.Join(donor, "etc", "overlay.conf"), "donor-overlay=1\n")
	mustWrite(filepath.Join(donor, "etc", "vintf", "manifest.xml"), `<manifest version="1.0"><hal format="aidl"><name>vendor.xiaomi.extra</name><version>1</version></hal></manifest>`)
	mustWrite(filepath.Join(target, "system", "build.prop"), "ro.build.version.incremental=V14\nro.product.model=Target\n")
	mustWrite(filepath.Join(target, "etc", "vintf", "manifest.xml"), `<manifest version="1.0"><hal format="aidl"><name>android.hardware.audio</name><version>1</version></hal></manifest>`)
	mustWrite(filepath.Join(target, "etc", "vintf", "compatibility_matrix.xml"), `<compatibility-matrix><hal format="aidl"><name>android.hardware.audio</name></hal></compatibility-matrix>`)
	externalFile := filepath.Join(tmp, "external_user_file.txt")
	mustWrite(externalFile, "user-untouched\n")

	snaps, err := NewSnapshotStore(snapDir)
	if err != nil {
		t.Fatal(err)
	}

	// 1. Apply Prop Decisions with snapshot
	snap1 := snaps.Begin("board-1", "card-prop", "Prop 合并")
	propChanged, err := ApplyPropDecisions(target, []PropDiffItem{
		{Group: "system/build.prop", Key: "ro.build.version.incremental", DonorValue: "OS2.0", Choice: "donor"},
		{Group: "system/build.prop", Key: "ro.custom.port", Choice: "custom", CustomValue: "omniforge"},
	}, snaps, snap1)
	if err != nil || len(propChanged) != 1 {
		t.Fatalf("ApplyPropDecisions err=%v changed=%v", err, propChanged)
	}
	if err := snaps.Commit(snap1); err != nil {
		t.Fatal(err)
	}
	rawProp, _ := os.ReadFile(filepath.Join(target, "system", "build.prop"))
	if !strings.Contains(string(rawProp), "ro.build.version.incremental=OS2.0") || !strings.Contains(string(rawProp), "ro.custom.port=omniforge") {
		t.Fatalf("prop file not updated as expected:\n%s", string(rawProp))
	}

	// 2. Apply File Patch + VINTF merge with snapshot
	snap2 := snaps.Begin("board-1", "card-patch", "文件补丁")
	patchChanged, err := ApplyFilePatches(donor, target, []FilePatchRule{
		{Op: "copy_from_donor", SourcePath: "etc/overlay.conf", TargetRel: "etc/overlay.conf"},
		{Op: "copy_external", SourcePath: externalFile, TargetRel: "etc/ext.txt"},
	}, snaps, snap2)
	if err != nil || len(patchChanged) != 2 {
		t.Fatalf("ApplyFilePatches err=%v changed=%v", err, patchChanged)
	}
	vintfChanged, err := ApplyVintfMerge(donor, target, true, true, snaps, snap2)
	if err != nil || len(vintfChanged) != 2 {
		t.Fatalf("ApplyVintfMerge err=%v changed=%v", err, vintfChanged)
	}
	if err := snaps.Commit(snap2); err != nil {
		t.Fatal(err)
	}
	manifestRaw, _ := os.ReadFile(filepath.Join(target, "etc", "vintf", "manifest.xml"))
	if !strings.Contains(string(manifestRaw), "vendor.xiaomi.extra") {
		t.Fatalf("expected missing donor HAL merged into manifest:\n%s", string(manifestRaw))
	}
	matrixRaw, _ := os.ReadFile(filepath.Join(target, "etc", "vintf", "compatibility_matrix.xml"))
	if !strings.Contains(string(matrixRaw), `optional="true"`) {
		t.Fatalf("expected relaxed matrix optional=true:\n%s", string(matrixRaw))
	}

	// 3. Rollback snap2: newly created files removed, manifest restored, external user file UNTOUCHED!
	if _, err := snaps.Restore("board-1", snap2.ID); err != nil {
		t.Fatalf("Restore snap2 failed: %v", err)
	}
	if _, err := os.Stat(filepath.Join(target, "etc", "overlay.conf")); !os.IsNotExist(err) {
		t.Fatalf("expected etc/overlay.conf to be removed on rollback")
	}
	if _, err := os.Stat(externalFile); err != nil {
		t.Fatalf("external user file MUST NOT be deleted on rollback: %v", err)
	}
	manifestAfter, _ := os.ReadFile(filepath.Join(target, "etc", "vintf", "manifest.xml"))
	if strings.Contains(string(manifestAfter), "vendor.xiaomi.extra") {
		t.Fatalf("manifest should be restored to pre-snap2 content")
	}

	// 4. Test Fastboot, Recovery, and DSU export helpers
	img := filepath.Join(tmp, "system.img")
	mustWrite(img, "dummy-system-img-bytes")
	fbDir, err := ExportFastbootFolder([]string{img}, filepath.Join(tmp, "out_fastboot"), "测试看板")
	if err != nil {
		t.Fatalf("ExportFastbootFolder: %v", err)
	}
	if _, err := os.Stat(filepath.Join(fbDir, "flash_all.bat")); err != nil {
		t.Fatalf("missing flash_all.bat: %v", err)
	}
	recZip, err := ExportRecoveryZip([]string{img}, filepath.Join(tmp, "out_recovery.zip"), "测试看板")
	if err != nil {
		t.Fatalf("ExportRecoveryZip: %v", err)
	}
	if zr, err := zip.OpenReader(recZip); err != nil {
		t.Fatalf("open recovery zip: %v", err)
	} else {
		_ = zr.Close()
	}
	dsuZip, err := ExportDSUZip([]string{img}, filepath.Join(tmp, "out_dsu.zip"))
	if err != nil {
		t.Fatalf("ExportDSUZip: %v", err)
	}
	if zr, err := zip.OpenReader(dsuZip); err != nil {
		t.Fatalf("open dsu zip: %v", err)
	} else {
		_ = zr.Close()
	}
}
