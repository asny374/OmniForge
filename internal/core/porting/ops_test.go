package porting

import (
	"archive/zip"
	"context"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"omniforge/internal/core/sparse"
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

func findPOSIXShell() string {
	if p, err := exec.LookPath("sh"); err == nil {
		return p
	}
	for _, cand := range []string{
		`C:\Program Files\Git\bin\sh.exe`,
		`C:\Program Files\Git\usr\bin\sh.exe`,
		`/bin/sh`,
	} {
		if _, err := os.Stat(cand); err == nil {
			return cand
		}
	}
	return ""
}

func TestExportRecoveryZipExecutableInstallerAndFastbootSlots(t *testing.T) {
	tmp := t.TempDir()
	imgs := []string{
		filepath.Join(tmp, "super.img"),
		filepath.Join(tmp, "boot.img"),
		filepath.Join(tmp, "vendor_boot_a.img"),
		filepath.Join(tmp, "system.img"),
	}
	for _, p := range imgs {
		if err := os.WriteFile(p, []byte("dummy-payload-"+filepath.Base(p)), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	recZip, err := ExportRecoveryZip(imgs, filepath.Join(tmp, "port-recovery.zip"), "Redmi K70 移植包")
	if err != nil {
		t.Fatalf("ExportRecoveryZip: %v", err)
	}

	zr, err := zip.OpenReader(recZip)
	if err != nil {
		t.Fatalf("zip.OpenReader: %v", err)
	}
	defer zr.Close()

	entries := make(map[string]*zip.File, len(zr.File))
	for _, f := range zr.File {
		entries[f.Name] = f
	}
	if _, bad := entries["META-INF/com/google/android/updater-script"]; bad {
		t.Fatalf("recovery zip must NOT contain updater-script")
	}
	expectedCount := len(imgs) + 1
	if len(entries) != expectedCount {
		t.Fatalf("expected exactly %d zip entries (images/* + update-binary), got %d", expectedCount, len(entries))
	}
	for _, p := range imgs {
		if _, ok := entries["images/"+filepath.Base(p)]; !ok {
			t.Fatalf("missing image entry images/%s in recovery zip", filepath.Base(p))
		}
	}

	ubFile, ok := entries["META-INF/com/google/android/update-binary"]
	if !ok {
		t.Fatalf("missing META-INF/com/google/android/update-binary")
	}
	rc, err := ubFile.Open()
	if err != nil {
		t.Fatal(err)
	}
	rawUB, err := io.ReadAll(rc)
	_ = rc.Close()
	if err != nil {
		t.Fatal(err)
	}
	script := string(rawUB)

	if !strings.HasPrefix(script, "#!/sbin/sh\n") {
		t.Fatalf("update-binary must start with #!/sbin/sh\\n")
	}
	if strings.Contains(script, "set -e") {
		t.Fatalf("update-binary must NOT use set -e")
	}
	if strings.Contains(script, "\r\n") {
		t.Fatalf("update-binary must use LF line endings")
	}
	for _, mustContain := range []string{
		`OUTFD="$2"`,
		`ZIPFILE="$3"`,
		`/proc/self/fd/$OUTFD`,
		`ui_print %s\nui_print\n`,
		`unzip -o "$ZIPFILE" "images/*" -d "$WORKDIR"`,
		`getprop ro.boot.slot_suffix`,
		`/dev/block/by-name/super`,
		`/dev/block/by-name/${PART}${EFF_SLOT}`,
		`/dev/block/by-name/${PART}`,
		`dd if="$IMG_PATH" of="$TARGET"`,
		`Already flashed partitions before failure`,
		`exit 1`,
		`flash_partition 'super' 'super.img'`,
		`flash_partition 'boot' 'boot.img'`,
		`flash_partition 'vendor_boot' 'vendor_boot_a.img'`,
		`flash_partition 'system' 'system.img'`,
		`Done. Flashed partitions:`,
	} {
		if !strings.Contains(script, mustContain) {
			t.Fatalf("update-binary missing required fragment %q", mustContain)
		}
	}

	// Verify ExportFastbootFolder A/B slot handling
	fbDir, err := ExportFastbootFolder(imgs, filepath.Join(tmp, "port-fastboot"), "Redmi K70 线刷包")
	if err != nil {
		t.Fatalf("ExportFastbootFolder: %v", err)
	}
	batRaw, err := os.ReadFile(filepath.Join(fbDir, "flash_all.bat"))
	if err != nil {
		t.Fatal(err)
	}
	bat := string(batRaw)
	for _, must := range []string{
		`SLOT_SUFFIX=_a`,
		`SLOT_SUFFIX=_b`,
		`--slot=all`,
		`fastboot flash super "%~dp0images\super.img"`,
		`fastboot %SLOT_FLAG%flash boot%SLOT_SUFFIX% "%~dp0images\boot.img"`,
		`fastboot %SLOT_FLAG%flash vendor_boot%SLOT_SUFFIX% "%~dp0images\vendor_boot_a.img"`,
	} {
		if !strings.Contains(bat, must) {
			t.Fatalf("flash_all.bat missing expected fragment %q:\n%s", must, bat)
		}
	}
	shRaw, err := os.ReadFile(filepath.Join(fbDir, "flash_all.sh"))
	if err != nil {
		t.Fatal(err)
	}
	shText := string(shRaw)
	if strings.Contains(shText, "\r\n") {
		t.Fatalf("flash_all.sh must use LF line endings")
	}
	for _, must := range []string{
		`fastboot flash super`,
		`fastboot --slot=all flash`,
		`flash_fb 'super' 'super.img'`,
		`flash_fb 'boot' 'boot.img'`,
		`flash_fb 'vendor_boot' 'vendor_boot_a.img'`,
	} {
		if !strings.Contains(shText, must) {
			t.Fatalf("flash_all.sh missing expected fragment %q", must)
		}
	}

	// Run POSIX sh -n syntax verification on both generated shell scripts when sh is available.
	if shBin := findPOSIXShell(); shBin != "" {
		ubPath := filepath.Join(tmp, "update-binary.sh")
		if err := os.WriteFile(ubPath, rawUB, 0o644); err != nil {
			t.Fatal(err)
		}
		if out, err := exec.Command(shBin, "-n", ubPath).CombinedOutput(); err != nil {
			t.Fatalf("sh -n failed on generated update-binary: %v\n%s", err, string(out))
		}
		if out, err := exec.Command(shBin, "-n", filepath.Join(fbDir, "flash_all.sh")).CombinedOutput(); err != nil {
			t.Fatalf("sh -n failed on generated flash_all.sh: %v\n%s", err, string(out))
		}
	} else {
		t.Log("POSIX sh not found on host; skipped sh -n syntax check (content assertions passed)")
	}
}

func TestPortingAuditRegressionFixes(t *testing.T) {
	tmp := t.TempDir()

	// 1. Sparse image passed to ExportRecoveryZip must be auto-unsparsed to Raw before packaging!
	rawImg := filepath.Join(tmp, "raw_system.img")
	rawPayload := make([]byte, 4096*2)
	copy(rawPayload, []byte("RAW-EXT4-BLOCK-DATA"))
	if err := os.WriteFile(rawImg, rawPayload, 0o644); err != nil {
		t.Fatal(err)
	}
	sparseImg := filepath.Join(tmp, "system.img")
	if err := sparse.SparseFromFile(context.Background(), rawImg, sparseImg, 4096, nil); err != nil {
		t.Fatalf("SparseFromFile: %v", err)
	}
	recZip, err := ExportRecoveryZip([]string{sparseImg}, filepath.Join(tmp, "sparse-rec.zip"), "Sparse Test")
	if err != nil {
		t.Fatalf("ExportRecoveryZip sparse: %v", err)
	}
	zr, err := zip.OpenReader(recZip)
	if err != nil {
		t.Fatal(err)
	}
	defer zr.Close()
	for _, f := range zr.File {
		if f.Name == "images/system.img" {
			rc, err := f.Open()
			if err != nil {
				t.Fatal(err)
			}
			got, _ := io.ReadAll(rc)
			_ = rc.Close()
			if _, isSp, _ := sparse.InspectReader(strings.NewReader(string(got))); isSp {
				t.Fatalf("ExportRecoveryZip must unsparse images before packing for dd")
			}
			if len(got) != len(rawPayload) || !strings.HasPrefix(string(got), "RAW-EXT4-BLOCK-DATA") {
				t.Fatalf("unsparsed payload mismatch: len=%d", len(got))
			}
		}
	}

	// 2. normalizePropGroup must NOT collide product/work/etc/build.prop with vendor/work/etc/build.prop
	g1 := normalizePropGroup("03-已解包分区/product/work/etc/build.prop")
	g2 := normalizePropGroup("03-已解包分区/vendor/work/etc/build.prop")
	if g1 != "product/build.prop" || g2 != "vendor/build.prop" {
		t.Fatalf("normalizePropGroup collision: g1=%q g2=%q", g1, g2)
	}

	// 3. SnapshotStore directory backup & restore
	snaps, err := NewSnapshotStore(filepath.Join(tmp, "snaps"))
	if err != nil {
		t.Fatal(err)
	}
	appDir := filepath.Join(tmp, "work", "app", "MiBrowser")
	if err := os.MkdirAll(appDir, 0o755); err != nil {
		t.Fatal(err)
	}
	apkFile := filepath.Join(appDir, "MiBrowser.apk")
	if err := os.WriteFile(apkFile, []byte("apk-bytes"), 0o644); err != nil {
		t.Fatal(err)
	}
	snap := snaps.Begin("b1", "c-debloat", "Debloat")
	if err := snaps.RecordBeforeWrite(snap, appDir); err != nil {
		t.Fatalf("RecordBeforeWrite dir: %v", err)
	}
	if err := snaps.Commit(snap); err != nil {
		t.Fatal(err)
	}
	_ = os.RemoveAll(appDir)
	if _, err := snaps.Restore("b1", snap.ID); err != nil {
		t.Fatalf("Restore dir snapshot: %v", err)
	}
	restored, err := os.ReadFile(apkFile)
	if err != nil || string(restored) != "apk-bytes" {
		t.Fatalf("expected deleted app directory to be restored, err=%v got=%q", err, string(restored))
	}

	// 4. Recipe sanitization strips UI "files" paths AND Root/AVB secrets (superKey / keyPath)
	extCard := NewCard(CardInputExternal, ColInput)
	extCard.Config["files"] = []any{
		map[string]any{"path": `C:\Secret\overlay.apk`, "target": "product/overlay/"},
	}
	rootCard := NewCard(CardModifyRoot, ColModify)
	rootCard.Config["superKey"] = "TopSecretSuperKey"
	rootCard.Config["kpToolsPath"] = `C:\Tools\kptools.exe`
	sanExt := SanitizeCardForRecipe(extCard)
	sanRoot := SanitizeCardForRecipe(rootCard)
	if files, _ := sanExt.Config["files"].([]any); len(files) != 1 || files[0].(map[string]any)["path"] != "" {
		t.Fatalf("expected files[0].path to be stripped: %+v", sanExt.Config)
	}
	if _, has := sanRoot.Config["superKey"]; has {
		t.Fatalf("superKey must be stripped from sanitized recipe")
	}

	// 5. ApplyFeatureDecisions updates and disables XML feature entries
	featDir := filepath.Join(tmp, "wt", "etc", "device_features")
	if err := os.MkdirAll(featDir, 0o755); err != nil {
		t.Fatal(err)
	}
	featXML := filepath.Join(featDir, "device.xml")
	if err := os.WriteFile(featXML, []byte("<features>\n    <bool name=\"support_aod\">false</bool>\n    <bool name=\"remove_me\">true</bool>\n</features>\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	snapFeat := snaps.Begin("b1", "c-feat", "特性开关")
	changed, err := ApplyFeatureDecisions("", filepath.Join(tmp, "wt"), []FeatureDiffItem{
		{Category: "device_features", File: "etc/device_features/device.xml", Name: "support_aod", DonorValue: "true", Choice: "donor"},
		{Category: "device_features", File: "etc/device_features/device.xml", Name: "remove_me", BaseValue: "true", Choice: "disable"},
	}, snaps, snapFeat)
	if err != nil || len(changed) != 1 {
		t.Fatalf("ApplyFeatureDecisions err=%v changed=%v", err, changed)
	}
	afterFeat, _ := os.ReadFile(featXML)
	if !strings.Contains(string(afterFeat), `<bool name="support_aod">true</bool>`) || strings.Contains(string(afterFeat), "remove_me") {
		t.Fatalf("unexpected feature XML after apply:\n%s", string(afterFeat))
	}
}
