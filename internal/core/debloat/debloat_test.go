package debloat

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/binary"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"unicode/utf16"

	"omniforge/internal/core/apperr"
)

// buildSyntheticAXML builds a valid Android binary XML document with a <manifest>
// root element containing package, versionName, and versionCode attributes.
func buildSyntheticAXML(pkg, verName string, verCode int32, utf8Pool bool) []byte {
	pool := []string{"manifest", "package", pkg, "versionName", verName, "versionCode"}

	// 1. Build string pool chunk (type=0x0001).
	var strData bytes.Buffer
	offsets := make([]uint32, len(pool))
	for i, s := range pool {
		offsets[i] = uint32(strData.Len())
		if utf8Pool {
			strData.WriteByte(byte(len(s)))
			strData.WriteByte(byte(len(s)))
			strData.WriteString(s)
			strData.WriteByte(0)
		} else {
			u16 := utf16.Encode([]rune(s))
			_ = binary.Write(&strData, binary.LittleEndian, uint16(len(u16)))
			for _, u := range u16 {
				_ = binary.Write(&strData, binary.LittleEndian, u)
			}
			_ = binary.Write(&strData, binary.LittleEndian, uint16(0))
		}
	}
	for strData.Len()%4 != 0 {
		strData.WriteByte(0)
	}
	spHeaderSize := uint16(28)
	stringsStart := uint32(spHeaderSize) + uint32(len(pool)*4)
	spChunkSize := stringsStart + uint32(strData.Len())
	var sp bytes.Buffer
	_ = binary.Write(&sp, binary.LittleEndian, uint16(resStringPoolType))
	_ = binary.Write(&sp, binary.LittleEndian, spHeaderSize)
	_ = binary.Write(&sp, binary.LittleEndian, spChunkSize)
	_ = binary.Write(&sp, binary.LittleEndian, uint32(len(pool))) // stringCount
	_ = binary.Write(&sp, binary.LittleEndian, uint32(0))         // styleCount
	var flags uint32
	if utf8Pool {
		flags = stringPoolUTF8Flag
	}
	_ = binary.Write(&sp, binary.LittleEndian, flags)
	_ = binary.Write(&sp, binary.LittleEndian, stringsStart)
	_ = binary.Write(&sp, binary.LittleEndian, uint32(0)) // stylesStart
	for _, off := range offsets {
		_ = binary.Write(&sp, binary.LittleEndian, off)
	}
	sp.Write(strData.Bytes())

	// 2. Build XML StartElement chunk (type=0x0102) for <manifest>.
	var el bytes.Buffer
	elHeaderSize := uint16(16)
	attrCount := uint16(3)
	elSize := uint32(elHeaderSize) + 20 + uint32(attrCount)*20
	_ = binary.Write(&el, binary.LittleEndian, uint16(resXMLStartElementType))
	_ = binary.Write(&el, binary.LittleEndian, elHeaderSize)
	_ = binary.Write(&el, binary.LittleEndian, elSize)
	_ = binary.Write(&el, binary.LittleEndian, uint32(1))          // lineNumber
	_ = binary.Write(&el, binary.LittleEndian, uint32(0xffffffff)) // comment
	// StartElement ext (20 bytes)
	_ = binary.Write(&el, binary.LittleEndian, uint32(0xffffffff)) // ns
	_ = binary.Write(&el, binary.LittleEndian, uint32(0))          // name = "manifest"
	_ = binary.Write(&el, binary.LittleEndian, uint16(20))         // attributeStart
	_ = binary.Write(&el, binary.LittleEndian, uint16(20))         // attributeSize
	_ = binary.Write(&el, binary.LittleEndian, attrCount)
	_ = binary.Write(&el, binary.LittleEndian, uint16(0)) // idIndex
	_ = binary.Write(&el, binary.LittleEndian, uint16(0)) // classIndex
	_ = binary.Write(&el, binary.LittleEndian, uint16(0)) // styleIndex
	writeAttr := func(nameIdx, rawVal uint32, valType byte, valData uint32) {
		_ = binary.Write(&el, binary.LittleEndian, uint32(0xffffffff)) // ns
		_ = binary.Write(&el, binary.LittleEndian, nameIdx)
		_ = binary.Write(&el, binary.LittleEndian, rawVal)
		_ = binary.Write(&el, binary.LittleEndian, uint16(8)) // typed value size
		el.WriteByte(0)
		el.WriteByte(valType)
		_ = binary.Write(&el, binary.LittleEndian, valData)
	}
	writeAttr(1, 2, resTypeString, 2) // package
	writeAttr(3, 4, resTypeString, 4) // versionName
	writeAttr(5, 0xffffffff, resTypeIntDec, uint32(verCode))

	// 3. Wrap with RES_XML_TYPE header.
	var doc bytes.Buffer
	totalSize := uint32(8 + sp.Len() + el.Len())
	_ = binary.Write(&doc, binary.LittleEndian, uint16(resXMLType))
	_ = binary.Write(&doc, binary.LittleEndian, uint16(8))
	_ = binary.Write(&doc, binary.LittleEndian, totalSize)
	doc.Write(sp.Bytes())
	doc.Write(el.Bytes())
	return doc.Bytes()
}

func writeTestAPK(t *testing.T, apkPath string, manifestBytes []byte) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(apkPath), 0755); err != nil {
		t.Fatal(err)
	}
	f, err := os.Create(apkPath)
	if err != nil {
		t.Fatal(err)
	}
	zw := zip.NewWriter(f)
	w, err := zw.Create("AndroidManifest.xml")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := w.Write(manifestBytes); err != nil {
		t.Fatal(err)
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
}

func TestScanWorkTreeParsesAXMLRiskAndBuildsModuleWithoutMutation(t *testing.T) {
	workTree := filepath.Join(t.TempDir(), "产品 分区解包", "work", "分区内容")

	writeTestAPK(t, filepath.Join(workTree, "priv-app", "SystemUI", "SystemUI.apk"),
		buildSyntheticAXML("com.android.systemui", "15.0", 35, true))
	writeTestAPK(t, filepath.Join(workTree, "data-app", "MiShop", "MiShop.apk"),
		buildSyntheticAXML("com.xiaomi.shop", "5.2.0", 520, false))
	odexPath := filepath.Join(workTree, "data-app", "MiShop", "oat", "arm64", "MiShop.odex")
	if err := os.MkdirAll(filepath.Dir(odexPath), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(odexPath, bytes.Repeat([]byte("O"), 4096), 0644); err != nil {
		t.Fatal(err)
	}
	corruptAPK := filepath.Join(workTree, "app", "CorruptDemo", "CorruptDemo.apk")
	if err := os.MkdirAll(filepath.Dir(corruptAPK), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(corruptAPK, []byte("not-a-zip"), 0644); err != nil {
		t.Fatal(err)
	}
	// Directory without APK must be ignored.
	noAPK := filepath.Join(workTree, "priv-app", "NotAnApp", "readme.txt")
	if err := os.MkdirAll(filepath.Dir(noAPK), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(noAPK, []byte("hello"), 0644); err != nil {
		t.Fatal(err)
	}

	ctx := context.Background()
	scan, err := ScanWorkTree(ctx, workTree, "product_a")
	if err != nil {
		t.Fatalf("ScanWorkTree failed: %v", err)
	}
	if scan.Partition != "product" || scan.TotalApps != 3 {
		t.Fatalf("unexpected scan summary: %+v", scan)
	}

	byRel := make(map[string]AppItem, len(scan.Apps))
	for _, a := range scan.Apps {
		byRel[a.RelPath] = a
	}

	sysUI := byRel["priv-app/SystemUI"]
	if sysUI.PackageName != "com.android.systemui" || sysUI.VersionName != "15.0" || sysUI.VersionCode != "35" ||
		sysUI.RiskLevel != "high" || sysUI.SystemMountPath != "/system/product/priv-app/SystemUI" {
		t.Fatalf("unexpected SystemUI item: %+v", sysUI)
	}
	miShop := byRel["data-app/MiShop"]
	if miShop.PackageName != "com.xiaomi.shop" || miShop.VersionName != "5.2.0" || miShop.VersionCode != "520" ||
		miShop.RiskLevel != "low" || miShop.FileCount != 2 || miShop.SizeBytes <= 4096 ||
		miShop.SystemMountPath != "/system/product/data-app/MiShop" {
		t.Fatalf("unexpected MiShop item: %+v", miShop)
	}
	corrupt := byRel["app/CorruptDemo"]
	if corrupt.PackageName != "" || corrupt.RiskLevel != "unknown" {
		t.Fatalf("corrupt APK should leave package empty without guessing: %+v", corrupt)
	}

	// Build Systemless Module ZIP for MiShop; worktree must stay untouched.
	_, selected, err := SelectApps(ctx, workTree, "product", []string{"data-app/MiShop"})
	if err != nil {
		t.Fatal(err)
	}
	checklist, err := BuildChecklist(scan, selected, ModeModule)
	if err != nil {
		t.Fatal(err)
	}
	yamlBytes, err := RenderChecklistYAML(checklist)
	if err != nil || !strings.Contains(string(yamlBytes), "com.xiaomi.shop") {
		t.Fatalf("unexpected YAML checklist: %v %s", err, string(yamlBytes))
	}

	zipOut := filepath.Join(t.TempDir(), "精简 模块.zip")
	mod, err := BuildModuleZIP(ctx, scan, selected, zipOut)
	if err != nil {
		t.Fatalf("BuildModuleZIP failed: %v", err)
	}
	if mod.ZipSHA256 == "" || mod.VerifiedFiles != 6 || len(mod.ReplacePaths) != 1 ||
		mod.ReplacePaths[0] != "/system/product/data-app/MiShop" {
		t.Fatalf("unexpected module result: %+v", mod)
	}
	// Verify ZIP contains .replace marker and customize.sh with REPLACE path.
	zr, err := zip.OpenReader(zipOut)
	if err != nil {
		t.Fatal(err)
	}
	defer zr.Close()
	hasReplace := false
	for _, f := range zr.File {
		if f.Name == "system/product/data-app/MiShop/.replace" {
			hasReplace = true
		}
	}
	if !hasReplace {
		t.Fatalf("module ZIP missing .replace whiteout marker")
	}
	// Worktree file must still exist untouched after module export.
	if _, err := os.Stat(odexPath); err != nil {
		t.Fatalf("module export modified worktree: %v", err)
	}

	// RemoveFromWorkTree rejects non-app paths and safely removes selected app only.
	if _, err := RemoveFromWorkTree(ctx, workTree, "product", []string{"priv-app/NotAnApp"}); err == nil ||
		apperr.AsError(err).Code != apperr.CodeInvalidPath {
		t.Fatalf("expected non-app dir rejection, got: %v", err)
	}
	if _, err := RemoveFromWorkTree(ctx, workTree, "product", []string{"../escape"}); err == nil {
		t.Fatal("expected traversal rejection")
	}
	removed, err := RemoveFromWorkTree(ctx, workTree, "product", []string{"data-app/MiShop"})
	if err != nil {
		t.Fatalf("RemoveFromWorkTree failed: %v", err)
	}
	if removed.RemovedCount != 1 || removed.FreedBytes != miShop.SizeBytes || removed.RemainingApps != 2 {
		t.Fatalf("unexpected RemoveResult: %+v", removed)
	}
	if _, err := os.Stat(filepath.Join(workTree, "data-app", "MiShop")); !os.IsNotExist(err) {
		t.Fatalf("MiShop dir was not removed: %v", err)
	}
	if _, err := os.Stat(filepath.Join(workTree, "priv-app", "SystemUI", "SystemUI.apk")); err != nil {
		t.Fatalf("unselected SystemUI was affected: %v", err)
	}
}

func TestKnowledgeBaseCoverageAndIntegrity(t *testing.T) {
	count := KnowledgeBaseCount()
	if count < 120 {
		t.Fatalf("expected >= 120 curated packages in knowledge base, got %d", count)
	}
	all := ListAllPackageKnowledge()
	if len(all) != count {
		t.Fatalf("duplicate package names detected in builtinPackageKnowledgeList: list=%d unique=%d", len(all), count)
	}

	validEcosystems := map[string]bool{
		"MIUI/HyperOS": true,
		"OPPO/ColorOS": true,
		"Samsung":      true,
		"Google":       true,
		"AOSP":         true,
		"Carrier":      true,
	}
	validSafety := map[string]bool{
		SafetyRecommended: true,
		SafetyAdvanced:    true,
		SafetyExpert:      true,
		SafetyUnsafe:      true,
	}
	ecoCounts := make(map[string]int)
	for _, entry := range all {
		if entry.PackageName == "" || entry.DisplayName == "" || entry.DescriptionZh == "" {
			t.Errorf("incomplete knowledge entry: %+v", entry)
		}
		if !validEcosystems[entry.Ecosystem] {
			t.Errorf("invalid ecosystem %q for %s", entry.Ecosystem, entry.PackageName)
		}
		if !validSafety[entry.RemovalSafety] {
			t.Errorf("invalid removalSafety %q for %s", entry.RemovalSafety, entry.PackageName)
		}
		ecoCounts[entry.Ecosystem]++
	}
	for _, eco := range []string{"MIUI/HyperOS", "OPPO/ColorOS", "Samsung", "Google", "AOSP"} {
		if ecoCounts[eco] < 15 {
			t.Errorf("expected >= 15 packages for ecosystem %s, got %d", eco, ecoCounts[eco])
		}
	}

	// Verify case-insensitive lookup & defensive copy of Dependencies.
	kb, ok := LookupPackageKnowledge("COM.MIUI.CLOUDService")
	if !ok || kb.Ecosystem != "MIUI/HyperOS" || kb.RemovalSafety != SafetyExpert || len(kb.Dependencies) == 0 {
		t.Fatalf("unexpected lookup for com.miui.cloudservice: ok=%v kb=%+v", ok, kb)
	}
	kb.Dependencies[0] = "mutated"
	kb2, _ := LookupPackageKnowledge("com.miui.cloudservice")
	if kb2.Dependencies[0] == "mutated" {
		t.Fatal("LookupPackageKnowledge leaked mutable Dependencies slice")
	}
}

func TestScanWorkTreeEnrichesKnowledgeBaseAndRiskUpgrade(t *testing.T) {
	workTree := filepath.Join(t.TempDir(), "product")
	writeTestAPK(t, filepath.Join(workTree, "app", "MSA", "MSA.apk"),
		buildSyntheticAXML("com.miui.msa.global", "1.0", 1, true))
	writeTestAPK(t, filepath.Join(workTree, "priv-app", "XiaomiAccount", "XiaomiAccount.apk"),
		buildSyntheticAXML("com.xiaomi.account", "2.0", 2, true))

	scan, err := ScanWorkTree(context.Background(), workTree, "product")
	if err != nil {
		t.Fatalf("ScanWorkTree failed: %v", err)
	}
	byPkg := make(map[string]AppItem, len(scan.Apps))
	for _, a := range scan.Apps {
		byPkg[a.PackageName] = a
	}

	msa := byPkg["com.miui.msa.global"]
	if msa.RiskLevel != "low" || msa.RemovalSafety != SafetyRecommended || msa.Ecosystem != "MIUI/HyperOS" || msa.DisplayName == "" {
		t.Fatalf("expected MSA upgraded to low/recommended with encyclopedia info, got %+v", msa)
	}
	acct := byPkg["com.xiaomi.account"]
	if acct.RiskLevel != "high" || acct.RemovalSafety != SafetyUnsafe || acct.ImpactWarningZh == "" {
		t.Fatalf("expected XiaomiAccount upgraded to high/unsafe with warning, got %+v", acct)
	}
}

func TestAuditDevicePackagesSummaryAndReplaceSuggestions(t *testing.T) {
	pkgs := []DeviceInstalledPkg{
		{PackageName: "com.miui.msa.global", APKPath: "/product/priv-app/MSA/MSA.apk", IsSystem: true},
		{PackageName: "com.miui.securitycenter", APKPath: "/system_ext/priv-app/SecurityCenter/SecurityCenter.apk", IsSystem: true},
		{PackageName: "com.xiaomi.joyose", APKPath: "/mi_ext/product/app/Joyose/Joyose.apk", IsSystem: true},
		{PackageName: "com.google.android.gms", APKPath: "/data/app/~~abc==/com.google.android.gms-xyz==/base.apk", IsSystem: true},
		{PackageName: "com.android.art", APKPath: "/apex/com.android.art/javalib/art.apk", IsSystem: true},
		{PackageName: "com.example.userapp", APKPath: "/data/app/~~def==/com.example.userapp-123==/base.apk", IsSystem: false},
	}

	report := AuditDevicePackages(pkgs)
	if report.TotalCount != 6 || report.SystemCount != 5 || report.UserCount != 1 ||
		report.KnownCount != 4 || report.RecommendedCount != 1 || report.AdvancedCount != 1 ||
		report.ExpertCount != 1 || report.UnsafeCount != 1 || report.UnknownCount != 2 {
		t.Fatalf("unexpected AuditDevicePackages counts: %+v", report)
	}
	// First item should be recommended (MSA).
	if report.Items[0].PackageName != "com.miui.msa.global" ||
		report.Items[0].SuggestedReplacePath != "/system/product/priv-app/MSA" {
		t.Fatalf("unexpected first audited item: %+v", report.Items[0])
	}

	byPkg := make(map[string]DevicePackageAuditItem, len(report.Items))
	for _, it := range report.Items {
		byPkg[it.PackageName] = it
	}
	if byPkg["com.xiaomi.joyose"].SuggestedReplacePath != "/system/mi_ext/product/app/Joyose" {
		t.Fatalf("unexpected mi_ext replace suggestion: %+v", byPkg["com.xiaomi.joyose"])
	}
	if byPkg["com.google.android.gms"].SuggestedReplacePath != "" {
		t.Fatalf("expected empty replace suggestion for /data/app updated system app, got %q", byPkg["com.google.android.gms"].SuggestedReplacePath)
	}
	if byPkg["com.android.art"].SuggestedReplacePath != "" {
		t.Fatalf("expected empty replace suggestion for /apex path, got %q", byPkg["com.android.art"].SuggestedReplacePath)
	}
	if byPkg["com.example.userapp"].SuggestedReplacePath != "" || byPkg["com.example.userapp"].Known {
		t.Fatalf("unexpected user app audit item: %+v", byPkg["com.example.userapp"])
	}
}
