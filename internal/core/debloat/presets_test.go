package debloat

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"omniforge/internal/core/apperr"
)

func TestPresetStoreSaveListGetDelete(t *testing.T) {
	storeDir := filepath.Join(t.TempDir(), "精简 方案目录", "debloat-presets")
	store := NewPresetStore(storeDir)

	// Listing before directory exists returns empty non-nil slice.
	initial, err := store.List()
	if err != nil {
		t.Fatalf("List on missing dir failed: %v", err)
	}
	if initial == nil || len(initial) != 0 {
		t.Fatalf("expected non-nil empty slice, got %#v", initial)
	}

	// Reject empty entries and empty name.
	if _, err := store.Save(Preset{Name: "空方案"}); err == nil {
		t.Fatal("expected Save to fail with 0 entries")
	}
	if _, err := store.Save(Preset{Name: "   ", Packages: []string{"com.foo.bar"}}); err == nil {
		t.Fatal("expected Save to fail with empty name")
	}
	if _, err := store.Save(Preset{Name: "非法模式", Mode: "invalid", Packages: []string{"com.foo.bar"}}); err == nil {
		t.Fatal("expected Save to fail with invalid mode")
	}

	// Save with auto-generated ID, duplicates, whitespace, mixed slashes.
	p1, err := store.Save(Preset{
		Name:        "Zeta Clean",
		Description: "  去除广告组件  ",
		Mode:        "MODULE",
		Packages:    []string{" com.miui.systemAdSolution ", "com.miui.analytics", "com.miui.systemAdSolution", ""},
		RelPaths:    []string{"/product/priv-app/MSA/", `product\priv-app\MSA`, "product/app/Youpin", "../escape"},
		ReplacePaths: []string{
			"/system/product/priv-app/MSA/",
			"/system/product/priv-app/MSA",
			"/system/product/app/Youpin",
			"/system/../etc",
		},
	})
	if err != nil {
		t.Fatalf("Save p1 failed: %v", err)
	}
	if p1.ID != "zeta-clean" {
		t.Fatalf("expected auto-generated ID 'zeta-clean', got %q", p1.ID)
	}
	if p1.Mode != ModeModule {
		t.Fatalf("expected normalized mode %q, got %q", ModeModule, p1.Mode)
	}
	if _, err := time.Parse(time.RFC3339, p1.UpdatedAt); err != nil {
		t.Fatalf("expected valid RFC3339 UpdatedAt, got %q: %v", p1.UpdatedAt, err)
	}
	if !slices.Equal(p1.Packages, []string{"com.miui.systemAdSolution", "com.miui.analytics"}) {
		t.Fatalf("unexpected deduped packages: %#v", p1.Packages)
	}
	if !slices.Equal(p1.RelPaths, []string{"product/priv-app/MSA", "product/app/Youpin"}) {
		t.Fatalf("unexpected deduped relPaths: %#v", p1.RelPaths)
	}
	if !slices.Equal(p1.ReplacePaths, []string{"/system/product/priv-app/MSA", "/system/product/app/Youpin"}) {
		t.Fatalf("unexpected deduped replacePaths: %#v", p1.ReplacePaths)
	}

	// Save duplicate name without ID -> generates unique suffixed ID.
	p1Dup, err := store.Save(Preset{
		Name:     "Zeta Clean",
		Packages: []string{"com.xiaomi.joyose"},
	})
	if err != nil {
		t.Fatalf("Save p1Dup failed: %v", err)
	}
	if p1Dup.ID == p1.ID || !strings.HasPrefix(p1Dup.ID, "zeta-clean-") {
		t.Fatalf("expected unique suffixed ID for duplicate name, got %q", p1Dup.ID)
	}

	// Save pure-Chinese name without ID -> falls back to ASCII timestamp ID.
	pZh, err := store.Save(Preset{
		Name:     "Alpha 小米广告精简",
		Packages: []string{"com.miui.hybrid"},
	})
	if err != nil {
		t.Fatalf("Save pZh failed: %v", err)
	}
	if !presetIDRegexp.MatchString(pZh.ID) {
		t.Fatalf("generated ID %q does not match strict regex", pZh.ID)
	}

	// Verify List ordering (Alpha ... before Zeta Clean) and no stray temp files.
	list, err := store.List()
	if err != nil {
		t.Fatalf("List failed: %v", err)
	}
	if len(list) != 3 {
		t.Fatalf("expected 3 presets, got %d", len(list))
	}
	if list[0].ID != pZh.ID {
		t.Fatalf("expected Alpha preset first, got %q (%q)", list[0].Name, list[0].ID)
	}
	entries, err := os.ReadDir(storeDir)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		if strings.HasSuffix(e.Name(), ".tmp") {
			t.Fatalf("leftover atomic temp file found: %s", e.Name())
		}
	}

	// Get and update existing preset by explicit ID.
	got, err := store.Get(p1.ID)
	if err != nil {
		t.Fatalf("Get(%q) failed: %v", p1.ID, err)
	}
	if got.Description != "去除广告组件" || len(got.Packages) != 2 {
		t.Fatalf("Get mismatch: %+v", got)
	}

	updated, err := store.Save(Preset{
		ID:       p1.ID,
		Name:     "Zeta Clean v2",
		Mode:     ModeRemove,
		Packages: []string{"com.miui.analytics"},
	})
	if err != nil {
		t.Fatalf("Save update failed: %v", err)
	}
	if updated.ID != p1.ID || updated.Name != "Zeta Clean v2" || len(updated.Packages) != 1 {
		t.Fatalf("unexpected updated preset: %+v", updated)
	}

	// Delete existing returns true; deleting again returns false.
	deleted, err := store.Delete(p1.ID)
	if err != nil || !deleted {
		t.Fatalf("expected Delete(%q) = (true, nil), got (%v, %v)", p1.ID, deleted, err)
	}
	deletedAgain, err := store.Delete(p1.ID)
	if err != nil || deletedAgain {
		t.Fatalf("expected second Delete(%q) = (false, nil), got (%v, %v)", p1.ID, deletedAgain, err)
	}
	if _, err := store.Get(p1.ID); err == nil {
		t.Fatalf("expected Get after Delete to fail")
	} else if ae := apperr.AsError(err); ae.Code != apperr.CodeFileNotFound {
		t.Fatalf("expected CodeFileNotFound, got %s", ae.Code)
	}
}

func TestPresetStorePathTraversalIDRejection(t *testing.T) {
	base := t.TempDir()
	store := NewPresetStore(filepath.Join(base, "debloat-presets"))

	// Plant a decoy YAML file outside the preset directory.
	outsideFile := filepath.Join(base, "secret.yaml")
	if err := os.WriteFile(outsideFile, []byte("name: secret\npackages:\n  - com.secret.app\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	badIDs := []string{
		"../secret",
		`..\secret`,
		"..",
		".",
		".hidden",
		"sub/preset",
		`sub\preset`,
		"a..b",
		"preset with space",
		"中文方案",
		"C:evil",
		"bad\x00id",
		"bad\nid",
	}
	for _, id := range badIDs {
		if _, err := store.Get(id); err == nil {
			t.Errorf("Get(%q) unexpectedly succeeded", id)
		}
		if _, err := store.Save(Preset{ID: id, Name: "Evil", Packages: []string{"com.evil.pkg"}}); err == nil {
			t.Errorf("Save(ID=%q) unexpectedly succeeded", id)
		}
		if removed, err := store.Delete(id); err == nil || removed {
			t.Errorf("Delete(%q) unexpectedly succeeded (removed=%v, err=%v)", id, removed, err)
		}
	}

	// Confirm decoy file was never touched.
	if _, err := os.Stat(outsideFile); err != nil {
		t.Fatalf("outside decoy file missing or damaged: %v", err)
	}
}

func TestPresetImportBytesPresetYAMLAndJSON(t *testing.T) {
	orig := Preset{
		ID:           "miui.ad-clean_1",
		Name:         "小米广告精简",
		Description:  "移除系统广告与统计组件",
		Mode:         ModeModule,
		Packages:     []string{"com.miui.systemAdSolution", "com.miui.analytics"},
		RelPaths:     []string{"product/priv-app/MSA"},
		ReplacePaths: []string{"/system/product/priv-app/MSA"},
		UpdatedAt:    "2026-01-01T00:00:00Z",
	}
	yamlBytes, err := ExportYAML(orig)
	if err != nil {
		t.Fatalf("ExportYAML failed: %v", err)
	}
	parsedYAML, err := ImportBytes(yamlBytes, "fallback")
	if err != nil {
		t.Fatalf("ImportBytes(YAML) failed: %v", err)
	}
	if parsedYAML.ID != orig.ID || parsedYAML.Name != orig.Name || parsedYAML.Mode != orig.Mode {
		t.Fatalf("YAML round-trip metadata mismatch: got %+v", parsedYAML)
	}
	if !slices.Equal(parsedYAML.Packages, orig.Packages) ||
		!slices.Equal(parsedYAML.RelPaths, orig.RelPaths) ||
		!slices.Equal(parsedYAML.ReplacePaths, orig.ReplacePaths) {
		t.Fatalf("YAML round-trip entries mismatch: got %+v", parsedYAML)
	}

	// JSON preset import (with snake_case alias tolerance too)
	jsonRaw := []byte(`{
		"name": "JSON Preset",
		"description": "from json",
		"mode": "remove",
		"packages": ["com.google.android.youtube", "com.google.android.youtube"],
		"relPaths": ["product/app/YouTube"],
		"replacePaths": ["/system/product/app/YouTube"]
	}`)
	parsedJSON, err := ImportBytes(jsonRaw, "fallback")
	if err != nil {
		t.Fatalf("ImportBytes(JSON) failed: %v", err)
	}
	if parsedJSON.Name != "JSON Preset" || parsedJSON.Mode != ModeRemove ||
		!slices.Equal(parsedJSON.Packages, []string{"com.google.android.youtube"}) ||
		!slices.Equal(parsedJSON.RelPaths, []string{"product/app/YouTube"}) ||
		!slices.Equal(parsedJSON.ReplacePaths, []string{"/system/product/app/YouTube"}) {
		t.Fatalf("JSON preset mismatch: %+v", parsedJSON)
	}

	// Malformed JSON must fail cleanly.
	if _, err := ImportBytes([]byte(`{"name": "broken"`), "broken"); err == nil {
		t.Fatal("expected broken JSON to fail")
	}
	// Empty YAML mapping must fail cleanly (not fall through to plain text!).
	if _, err := ImportBytes([]byte("name: empty\npackages: []\n"), "empty"); err == nil {
		t.Fatal("expected empty YAML preset to fail")
	}
}

func TestPresetImportBytesChecklistDocumentYAMLAndJSON(t *testing.T) {
	scan := ScanResult{
		WorkTree:  "/tmp/product",
		Partition: "product",
	}
	selected := []AppItem{
		{
			RelPath:         "priv-app/MSA",
			PackageName:     "com.miui.systemAdSolution",
			SystemMountPath: "/system/product/priv-app/MSA",
			SizeBytes:       2048,
		},
		{
			RelPath:         "app/MiBrowser",
			PackageName:     "com.android.browser",
			SystemMountPath: "/system/product/app/MiBrowser",
			SizeBytes:       4096,
		},
	}
	doc, err := BuildChecklist(scan, selected, ModeModule)
	if err != nil {
		t.Fatalf("BuildChecklist failed: %v", err)
	}

	// 1. Exported ChecklistDocument YAML
	yamlBytes, err := RenderChecklistYAML(doc)
	if err != nil {
		t.Fatalf("RenderChecklistYAML failed: %v", err)
	}
	fromYAML, err := ImportBytes(yamlBytes, "导出清单YAML")
	if err != nil {
		t.Fatalf("ImportBytes(Checklist YAML) failed: %v", err)
	}
	if fromYAML.Name != "导出清单YAML" || fromYAML.Mode != ModeModule {
		t.Fatalf("unexpected metadata from checklist YAML: %+v", fromYAML)
	}
	if !slices.Equal(fromYAML.Packages, []string{"com.miui.systemAdSolution", "com.android.browser"}) {
		t.Fatalf("unexpected packages from checklist YAML: %#v", fromYAML.Packages)
	}
	if !slices.Equal(fromYAML.RelPaths, []string{"priv-app/MSA", "app/MiBrowser"}) {
		t.Fatalf("unexpected relPaths from checklist YAML: %#v", fromYAML.RelPaths)
	}
	if !slices.Equal(fromYAML.ReplacePaths, []string{"/system/product/priv-app/MSA", "/system/product/app/MiBrowser"}) {
		t.Fatalf("unexpected replacePaths from checklist YAML: %#v", fromYAML.ReplacePaths)
	}

	// 2. Exported ChecklistDocument JSON
	jsonBytes, err := json.MarshalIndent(doc, "", "  ")
	if err != nil {
		t.Fatalf("json.MarshalIndent failed: %v", err)
	}
	fromJSON, err := ImportBytes(jsonBytes, "导出清单JSON")
	if err != nil {
		t.Fatalf("ImportBytes(Checklist JSON) failed: %v", err)
	}
	if fromJSON.Name != "导出清单JSON" || fromJSON.Mode != ModeModule {
		t.Fatalf("unexpected metadata from checklist JSON: %+v", fromJSON)
	}
	if !slices.Equal(fromJSON.Packages, []string{"com.miui.systemAdSolution", "com.android.browser"}) ||
		!slices.Equal(fromJSON.RelPaths, []string{"priv-app/MSA", "app/MiBrowser"}) ||
		!slices.Equal(fromJSON.ReplacePaths, []string{"/system/product/priv-app/MSA", "/system/product/app/MiBrowser"}) {
		t.Fatalf("unexpected entries from checklist JSON: %+v", fromJSON)
	}
}

func TestPresetImportBytesPlainText(t *testing.T) {
	// Simulate UAD-ng selection_export.txt with BOM, CRLF, comments, inline comments, duplicates.
	txt := "\xef\xbb\xbf# Universal Android Debloater NG export\r\n" +
		"\r\n" +
		"  # Indented comment\r\n" +
		"com.miui.systemAdSolution\r\n" +
		"com.miui.analytics # telemetry\r\n" +
		"com.miui.systemAdSolution\r\n" +
		"/system/product/priv-app/MSA\r\n" +
		"/system/product/app/Youpin/\r\n" +
		"product/app/MiShop\r\n" +
		"data-app/TikTok\r\n"

	store := NewPresetStore(t.TempDir())
	got, err := store.ImportBytes([]byte(txt), "selection_export")
	if err != nil {
		t.Fatalf("ImportBytes(plain text) failed: %v", err)
	}
	if got.Name != "selection_export" {
		t.Fatalf("expected fallback name 'selection_export', got %q", got.Name)
	}
	if !slices.Equal(got.Packages, []string{"com.miui.systemAdSolution", "com.miui.analytics"}) {
		t.Fatalf("unexpected plain-text packages: %#v", got.Packages)
	}
	if !slices.Equal(got.ReplacePaths, []string{"/system/product/priv-app/MSA", "/system/product/app/Youpin"}) {
		t.Fatalf("unexpected plain-text replacePaths: %#v", got.ReplacePaths)
	}
	if !slices.Equal(got.RelPaths, []string{"product/app/MiShop", "data-app/TikTok"}) {
		t.Fatalf("unexpected plain-text relPaths: %#v", got.RelPaths)
	}

	// Only comments & whitespace -> rejected.
	if _, err := store.ImportBytes([]byte("# just a comment\n   \n# another"), "empty"); err == nil {
		t.Fatal("expected comments-only text to fail")
	}

	// Raw `adb shell pm list packages` / `pm list packages -f` output with colons must fall back to lines cleanly.
	adbOut := "package:com.xiaomi.joyose\npackage:/system/product/priv-app/MSA/MSA.apk=com.miui.systemAdSolution\n"
	adbPreset, err := store.ImportBytes([]byte(adbOut), "adb-dump")
	if err != nil {
		t.Fatalf("ImportBytes(adb pm list packages) failed: %v", err)
	}
	if !slices.Equal(adbPreset.Packages, []string{"com.xiaomi.joyose", "com.miui.systemAdSolution"}) {
		t.Fatalf("unexpected packages from adb dump: %#v", adbPreset.Packages)
	}
}
