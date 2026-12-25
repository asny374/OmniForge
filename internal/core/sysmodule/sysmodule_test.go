package sysmodule

import (
	"archive/zip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"omniforge/internal/core/apperr"
	"omniforge/internal/core/fsctx"
	"omniforge/internal/core/propedit"
)

func TestMapModuleDestPathPartitions(t *testing.T) {
	cases := []struct {
		part string
		rel  string
		want string
	}{
		{"system", "media/bootanimation.zip", "system/media/bootanimation.zip"},
		{"system_a", "fonts/Custom.ttf", "system/fonts/Custom.ttf"},
		{"product", "media/bootanimation.zip", "system/product/media/bootanimation.zip"},
		{"product_b", "app/Custom/Custom.apk", "system/product/app/Custom/Custom.apk"},
		{"vendor", "etc/mixer_paths.xml", "system/vendor/etc/mixer_paths.xml"},
		{"system_ext", "priv-app/Mod/Mod.apk", "system/system_ext/priv-app/Mod/Mod.apk"},
		{"odm", "etc/custom.conf", "system/odm/etc/custom.conf"},
		{"mi_ext", "product/media/theme.mtz", "system/mi_ext/product/media/theme.mtz"},
		{"system", "product/overlay/Foo.apk", "system/product/overlay/Foo.apk"},
		{"system", "system/etc/hosts", "system/etc/hosts"},
	}
	for _, tc := range cases {
		if got := MapModuleDestPath(tc.part, tc.rel); got != tc.want {
			t.Errorf("MapModuleDestPath(%q, %q) = %q, want %q", tc.part, tc.rel, got, tc.want)
		}
	}
}

func TestDiffWorkTreeAddedModifiedAndPropHistory(t *testing.T) {
	root := t.TempDir()
	workTree := filepath.Join(root, "product")
	ctxDir := filepath.Join(root, "product.ctx")
	stateDir := filepath.Join(root, "state")

	// Create baseline files before saving context.yaml.
	mustWrite := func(rel, content string) string {
		t.Helper()
		full := filepath.Join(workTree, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
		return full
	}

	unchangedPath := mustWrite("etc/unchanged.txt", "original-unchanged")
	modifiedPath := mustWrite("etc/hosts", "127.0.0.1 localhost\n")
	propPath := mustWrite("etc/build.prop", "ro.product.model=Demo\nro.sf.lcd_density=440\n")

	// Save ContextBundle representing baseline unpack state.
	bundle := &fsctx.ContextBundle{
		Meta: fsctx.Metadata{
			PartitionName: "product_a",
			BaselineNodes: []string{"etc/unchanged.txt", "etc/hosts", "etc/build.prop"},
		},
		FsConfig: map[string]fsctx.FsConfigEntry{
			"":                  {RelPath: "", UID: 0, GID: 0, Mode: 0o755},
			"etc":               {RelPath: "etc", UID: 0, GID: 0, Mode: 0o755},
			"etc/unchanged.txt": {RelPath: "etc/unchanged.txt", UID: 0, GID: 0, Mode: 0o644},
			"etc/hosts":         {RelPath: "etc/hosts", UID: 0, GID: 0, Mode: 0o644},
			"etc/build.prop":    {RelPath: "etc/build.prop", UID: 0, GID: 0, Mode: 0o644},
		},
		FileContexts: map[string]string{
			"": "u:object_r:system_file:s0",
		},
		Symlinks: map[string]string{},
	}
	if err := bundle.Save(ctxDir); err != nil {
		t.Fatalf("bundle.Save failed: %v", err)
	}

	// Pin baseline timestamps 10 minutes in the past to make mtime diff deterministic.
	past := time.Now().Add(-10 * time.Minute)
	_ = os.Chtimes(unchangedPath, past, past)
	_ = os.Chtimes(modifiedPath, past, past)
	_ = os.Chtimes(propPath, past, past)
	_ = os.Chtimes(filepath.Join(ctxDir, "context.yaml"), past, past)

	// 1. Add a brand new file (not in baseline fs_config).
	mustWrite("media/bootanimation.zip", "PK-bootanim-bytes")

	// 2. Modify an existing baseline file with newer mtime.
	if err := os.WriteFile(modifiedPath, []byte("127.0.0.1 localhost\n0.0.0.0 ads.example.com\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	// 3. Edit build.prop via real propedit engine to generate stateDir/logs/prop/* journal.
	if err := os.MkdirAll(stateDir, 0o755); err != nil {
		t.Fatal(err)
	}
	pf, err := propedit.Open(workTree, ctxDir, stateDir, propPath)
	if err != nil {
		t.Fatalf("propedit.Open failed: %v", err)
	}
	snap, err := pf.Snapshot()
	if err != nil {
		pf.Close()
		t.Fatalf("propedit.Snapshot failed: %v", err)
	}
	// Modify ro.sf.lcd_density (line 2) -> 480, then add persist.sys.omniforge.boost=1.
	snap, err = pf.Apply(snap.SHA256, propedit.Edit{Line: 2, Key: "ro.sf.lcd_density", Value: "480"})
	if err != nil {
		pf.Close()
		t.Fatalf("propedit.Apply edit failed: %v", err)
	}
	_, err = pf.Apply(snap.SHA256, propedit.Edit{Line: 0, Key: "persist.sys.omniforge.boost", Value: "1"})
	pf.Close()
	if err != nil {
		t.Fatalf("propedit.Apply add failed: %v", err)
	}

	summary, err := DiffWorkTree(workTree, ctxDir, stateDir)
	if err != nil {
		t.Fatalf("DiffWorkTree failed: %v", err)
	}
	if summary.Partition != "product" {
		t.Fatalf("expected partition=product, got %q", summary.Partition)
	}
	if summary.AddedCount != 1 || summary.ModifiedCount != 2 || len(summary.Entries) != 3 {
		t.Fatalf("unexpected diff counts: added=%d modified=%d entries=%+v",
			summary.AddedCount, summary.ModifiedCount, summary.Entries)
	}

	byRel := make(map[string]WorkTreeDiffEntry, len(summary.Entries))
	for _, e := range summary.Entries {
		byRel[e.RelPath] = e
	}
	if _, leaked := byRel["etc/unchanged.txt"]; leaked {
		t.Fatalf("unchanged baseline file should not appear in diff")
	}
	if e := byRel["media/bootanimation.zip"]; e.Status != "added" || e.ModuleDestPath != "system/product/media/bootanimation.zip" {
		t.Fatalf("unexpected added entry: %+v", e)
	}
	if e := byRel["etc/hosts"]; e.Status != "modified" || e.ModuleDestPath != "system/product/etc/hosts" {
		t.Fatalf("unexpected modified hosts entry: %+v", e)
	}
	if e := byRel["etc/build.prop"]; e.Status != "modified" || e.ModuleDestPath != "system/product/etc/build.prop" {
		t.Fatalf("unexpected modified prop entry: %+v", e)
	}

	// Verify exact PropChanges extracted from propedit history.
	propMap := make(map[string]PropOverride, len(summary.PropChanges))
	for _, pc := range summary.PropChanges {
		propMap[pc.Key] = pc
	}
	if len(propMap) != 2 ||
		propMap["ro.sf.lcd_density"].Value != "480" ||
		propMap["persist.sys.omniforge.boost"].Value != "1" ||
		propMap["ro.sf.lcd_density"].SourceFile != "etc/build.prop" {
		t.Fatalf("unexpected PropChanges: %+v", summary.PropChanges)
	}
}

func TestBuildUniversalModuleZIPFullAndReadback(t *testing.T) {
	root := t.TempDir()
	workTree := filepath.Join(root, "work")
	outDir := filepath.Join(root, "输出 模块")

	animPayload := []byte("custom-bootanimation-zip-payload-123456")
	animFile := filepath.Join(workTree, "media", "bootanimation.zip")
	if err := os.MkdirAll(filepath.Dir(animFile), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(animFile, animPayload, 0o644); err != nil {
		t.Fatal(err)
	}

	res, err := BuildUniversalModuleZIP(context.Background(), UniversalModuleRequest{
		WorkTree:         workTree,
		Partition:        "product_a",
		SelectedRelPaths: []string{"media/bootanimation.zip"},
		PropOverrides: []PropOverride{
			{Key: "persist.sys.omniforge.demo", Value: "true", SourceFile: "etc/build.prop"},
			{Key: "ro.sf.lcd_density", Value: "480"},
		},
		ReplacePaths: []string{"/system/product/app/MSA", "/system/priv-app/BloatApp"},
		ModuleID:     "omniforge_custom_test",
		ModuleName:   "OmniForge 测试模块",
		Version:      "v2.1",
		VersionCode:  21,
		Author:       "Tester",
		Description:  "Unit test universal module",
		OutputDir:    outDir,
	})
	if err != nil {
		t.Fatalf("BuildUniversalModuleZIP failed: %v", err)
	}

	if res.ModuleID != "omniforge_custom_test" ||
		res.OverlayFiles != 1 ||
		res.PropCount != 2 ||
		res.ReplaceCount != 2 ||
		res.VerifiedEntries != 8 || // update-binary, updater-script, module.prop, customize.sh, system.prop, 2x .replace, 1 overlay
		res.ZipBytes <= 0 ||
		len(res.ZipSHA256) != 64 {
		t.Fatalf("unexpected UniversalModuleResult: %+v", res)
	}

	// Verify ZIP SHA-256 matches on-disk bytes and no temp files remain.
	rawZip, err := os.ReadFile(res.ZipPath)
	if err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(rawZip)
	if hex.EncodeToString(sum[:]) != res.ZipSHA256 {
		t.Fatalf("ZipSHA256 mismatch")
	}
	dirEntries, err := os.ReadDir(outDir)
	if err != nil || len(dirEntries) != 1 {
		t.Fatalf("expected exactly 1 file in outputDir (no temp leak), got %d err=%v", len(dirEntries), err)
	}

	// Inspect ZIP contents thoroughly.
	zr, err := zip.OpenReader(res.ZipPath)
	if err != nil {
		t.Fatal(err)
	}
	defer zr.Close()

	files := make(map[string]string, len(zr.File))
	for _, f := range zr.File {
		rc, err := f.Open()
		if err != nil {
			t.Fatal(err)
		}
		b, err := io.ReadAll(rc)
		_ = rc.Close()
		if err != nil {
			t.Fatal(err)
		}
		files[f.Name] = string(b)
	}

	if files["META-INF/com/google/android/updater-script"] != "#MAGISK\n" {
		t.Fatalf("unexpected updater-script: %q", files["META-INF/com/google/android/updater-script"])
	}
	if !strings.Contains(files["META-INF/com/google/android/update-binary"], "install_module") {
		t.Fatalf("update-binary missing Magisk installer stub")
	}
	if !strings.Contains(files["module.prop"], "id=omniforge_custom_test\n") ||
		!strings.Contains(files["module.prop"], "versionCode=21\n") {
		t.Fatalf("unexpected module.prop:\n%s", files["module.prop"])
	}
	if !strings.Contains(files["system.prop"], "persist.sys.omniforge.demo=true\n") ||
		!strings.Contains(files["system.prop"], "ro.sf.lcd_density=480\n") {
		t.Fatalf("unexpected system.prop:\n%s", files["system.prop"])
	}
	if !strings.Contains(files["customize.sh"], "REPLACE='\n/system/priv-app/BloatApp\n/system/product/app/MSA\n'") {
		t.Fatalf("unexpected customize.sh:\n%s", files["customize.sh"])
	}
	if files["system/product/media/bootanimation.zip"] != string(animPayload) {
		t.Fatalf("overlay file payload mismatch")
	}
	if _, ok := files["system/product/app/MSA/.replace"]; !ok {
		t.Fatalf("missing .replace marker for /system/product/app/MSA")
	}
}

func TestBuildUniversalModuleZIPPropsOnlyWithoutWorkTree(t *testing.T) {
	outDir := t.TempDir()
	res, err := BuildUniversalModuleZIP(context.Background(), UniversalModuleRequest{
		Partition: "vendor",
		PropOverrides: []PropOverride{
			{Key: "persist.vendor.camera.eis.enable", Value: "1"},
		},
		OutputDir: outDir,
	})
	if err != nil {
		t.Fatalf("props-only BuildUniversalModuleZIP failed: %v", err)
	}
	if res.ModuleID != "omniforge_mod_vendor" || res.PropCount != 1 || res.OverlayFiles != 0 || res.ReplaceCount != 0 {
		t.Fatalf("unexpected props-only result: %+v", res)
	}
}

func TestBuildUniversalModuleZIPRejectsTraversalAndInjection(t *testing.T) {
	workTree := t.TempDir()
	outDir := t.TempDir()
	outsideFile := filepath.Join(t.TempDir(), "secret.txt")
	_ = os.WriteFile(outsideFile, []byte("secret"), 0o644)

	// 1. Path traversal in SelectedRelPaths
	badRelPaths := []string{
		"../secret.txt",
		"sub/../../secret.txt",
		"/etc/passwd",
		`\windows\system32\cmd.exe`,
		"",
	}
	for _, rel := range badRelPaths {
		_, err := BuildUniversalModuleZIP(context.Background(), UniversalModuleRequest{
			WorkTree:         workTree,
			SelectedRelPaths: []string{rel},
			OutputDir:        outDir,
		})
		if err == nil || apperr.AsError(err).Code != apperr.CodeInvalidPath {
			t.Errorf("expected CodeInvalidPath for SelectedRelPaths=%q, got %v", rel, err)
		}
	}

	// 2. Shell injection & traversal in ReplacePaths
	badReplacePaths := []string{
		"system/app/NoLeadingSlash",
		"/",
		"/system/app/$(id)",
		"/system/app/`reboot`",
		"/system/app/foo'bar",
		"/system/app/foo\"bar",
		"/system/app/foo;id",
		"/system/app/foo|cat",
		"/system/app/foo\nrm -rf /",
		"/system/app/with space",
		"/system/app/../etc",
	}
	for _, rp := range badReplacePaths {
		_, err := BuildUniversalModuleZIP(context.Background(), UniversalModuleRequest{
			ReplacePaths: []string{rp},
			OutputDir:    outDir,
		})
		if err == nil || apperr.AsError(err).Code != apperr.CodeInvalidPath {
			t.Errorf("expected CodeInvalidPath for ReplacePaths=%q, got %v", rp, err)
		}
	}

	// 3. Invalid ModuleID
	for _, badID := range []string{"../evil", "bad id", "foo/bar", "id;reboot"} {
		_, err := BuildUniversalModuleZIP(context.Background(), UniversalModuleRequest{
			ModuleID:      badID,
			PropOverrides: []PropOverride{{Key: "ro.test", Value: "1"}},
			OutputDir:     outDir,
		})
		if err == nil || apperr.AsError(err).Code != apperr.CodeInvalidPath {
			t.Errorf("expected CodeInvalidPath for ModuleID=%q, got %v", badID, err)
		}
	}

	// 4. CR/LF injection in PropOverrides and module metadata
	if _, err := BuildUniversalModuleZIP(context.Background(), UniversalModuleRequest{
		PropOverrides: []PropOverride{{Key: "ro.test", Value: "1\nro.evil=1"}},
		OutputDir:     outDir,
	}); err == nil || apperr.AsError(err).Code != apperr.CodeInvalidPath {
		t.Errorf("expected CodeInvalidPath for newline in prop value, got %v", err)
	}
	if _, err := BuildUniversalModuleZIP(context.Background(), UniversalModuleRequest{
		PropOverrides: []PropOverride{{Key: "bad key=", Value: "1"}},
		OutputDir:     outDir,
	}); err == nil || apperr.AsError(err).Code != apperr.CodeInvalidPath {
		t.Errorf("expected CodeInvalidPath for invalid prop key, got %v", err)
	}
	if _, err := BuildUniversalModuleZIP(context.Background(), UniversalModuleRequest{
		ModuleName:    "Good\nid=hijack",
		PropOverrides: []PropOverride{{Key: "ro.test", Value: "1"}},
		OutputDir:     outDir,
	}); err == nil || apperr.AsError(err).Code != apperr.CodeInvalidPath {
		t.Errorf("expected CodeInvalidPath for newline in ModuleName, got %v", err)
	}
}
