package recipe

import (
	"archive/zip"
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"omniforge/internal/core/apperr"
	"omniforge/internal/core/debloat"
	"omniforge/internal/core/fsctx"
	"omniforge/internal/core/propedit"
)

func createTestAPK(t *testing.T, apkPath string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(apkPath), 0755); err != nil {
		t.Fatal(err)
	}
	f, err := os.Create(apkPath)
	if err != nil {
		t.Fatal(err)
	}
	zw := zip.NewWriter(f)
	w, err := zw.Create("classes.dex")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := w.Write([]byte("dex-recipe-test")); err != nil {
		t.Fatal(err)
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
}

func setupTestWorkTree(t *testing.T, root, name, partition, fsType, propText string, withApp bool) (workTree, ctxDir, stateDir string) {
	t.Helper()
	workTree = filepath.Join(root, name, "work", "分区内容")
	ctxDir = filepath.Join(root, name, "state", "分区内容.ctx")
	stateDir = filepath.Join(root, name, "state")
	if err := os.MkdirAll(workTree, 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(stateDir, 0755); err != nil {
		t.Fatal(err)
	}
	if propText != "" {
		if err := os.WriteFile(filepath.Join(workTree, "build.prop"), []byte(propText), 0644); err != nil {
			t.Fatal(err)
		}
	}
	if withApp {
		createTestAPK(t, filepath.Join(workTree, "data-app", "MiBrowser", "MiBrowser.apk"))
	}
	bundle := &fsctx.ContextBundle{
		Meta: fsctx.Metadata{
			PartitionName:  partition,
			FilesystemType: fsType,
		},
		FsConfig:     map[string]fsctx.FsConfigEntry{"": {RelPath: "", UID: 0, GID: 0, Mode: 0755}},
		FileContexts: map[string]string{"": "u:object_r:system_file:s0"},
		Symlinks:     map[string]string{},
	}
	if err := bundle.Save(ctxDir); err != nil {
		t.Fatal(err)
	}
	return workTree, ctxDir, stateDir
}

func TestParseYAMLValidation(t *testing.T) {
	validYAML := `schema_version: 1
meta:
  name: "小米 product 通用配方"
  description: "修改区域属性并模块精简浏览器"
target_layout:
  partition: product_a
  filesystem: EROFS
prop_edits:
  - file: build.prop
    key: ro.miui.region
    value: CN
  - file: build.prop
    key: ro.debuggable
    delete: true
debloat:
  mode: module
  paths:
    - data-app/MiBrowser
`
	doc, err := ParseYAML([]byte(validYAML))
	if err != nil {
		t.Fatalf("ParseYAML valid failed: %v", err)
	}
	if doc.TargetLayout.Partition != "product" || doc.TargetLayout.Filesystem != "erofs" {
		t.Fatalf("unexpected normalized layout: %+v", doc.TargetLayout)
	}
	if len(doc.TargetLayout.RequiredFiles) != 1 || doc.TargetLayout.RequiredFiles[0] != "build.prop" {
		t.Fatalf("expected auto-populated required_files: %+v", doc.TargetLayout.RequiredFiles)
	}
	if len(doc.TargetLayout.RequiredAppDirs) != 1 || doc.TargetLayout.RequiredAppDirs[0] != "data-app/MiBrowser" {
		t.Fatalf("expected auto-populated required_app_dirs: %+v", doc.TargetLayout.RequiredAppDirs)
	}

	rendered, err := RenderYAML(doc)
	if err != nil {
		t.Fatalf("RenderYAML failed: %v", err)
	}
	roundTrip, err := ParseYAML(rendered)
	if err != nil || roundTrip.Meta.Name != doc.Meta.Name {
		t.Fatalf("round-trip failed: %+v err=%v", roundTrip, err)
	}

	// Higher schema_version -> OF-1006
	_, err = ParseYAML([]byte("schema_version: 2\nmeta:\n  name: future\ntarget_layout:\n  partition: product\nprop_edits:\n  - file: build.prop\n    key: ro.test\n    value: 1\n"))
	if err == nil || apperr.ToPublic(err).Code != apperr.CodeSchemaIncompatible {
		t.Fatalf("expected OF-1006 for schema_version 2, got %v", err)
	}

	// Path traversal rejected
	_, err = ParseYAML([]byte("schema_version: 1\nmeta:\n  name: bad\ntarget_layout:\n  partition: product\nprop_edits:\n  - file: ../escape.prop\n    key: ro.test\n    value: 1\n"))
	if err == nil || apperr.ToPublic(err).Code != apperr.CodeInvalidPath {
		t.Fatalf("expected OF-1001 for path traversal, got %v", err)
	}

	// Non-prop file rejected
	_, err = ParseYAML([]byte("schema_version: 1\nmeta:\n  name: bad\ntarget_layout:\n  partition: product\nprop_edits:\n  - file: etc/hosts\n    key: ro.test\n    value: 1\n"))
	if err == nil || apperr.ToPublic(err).Code != apperr.CodeInvalidPath {
		t.Fatalf("expected OF-1001 for non-prop file, got %v", err)
	}

	// Invalid prop key rejected
	_, err = ParseYAML([]byte("schema_version: 1\nmeta:\n  name: bad\ntarget_layout:\n  partition: product\nprop_edits:\n  - file: build.prop\n    key: \"bad key!\"\n    value: 1\n"))
	if err == nil || apperr.ToPublic(err).Code != apperr.CodeConfigParseFailed {
		t.Fatalf("expected OF-1005 for invalid prop key, got %v", err)
	}

	// Empty actions rejected
	_, err = ParseYAML([]byte("schema_version: 1\nmeta:\n  name: empty\ntarget_layout:\n  partition: product\n"))
	if err == nil || apperr.ToPublic(err).Code != apperr.CodeConfigParseFailed {
		t.Fatalf("expected OF-1005 for empty recipe actions, got %v", err)
	}
}

func TestCheckCompatibilityAndReplay(t *testing.T) {
	root := t.TempDir()
	origProp := "\xef\xbb\xbf# header comment\r\nro.miui.region=GLOBAL\r\nro.remove.me=1\r\n"

	doc := Document{
		SchemaVersion: 1,
		Meta:          Meta{Name: "测试 配方"},
		TargetLayout:  TargetLayout{Partition: "product", Filesystem: "erofs"},
		PropEdits: []PropEditRule{
			{File: "build.prop", Key: "ro.miui.region", Value: "CN"},
			{File: "build.prop", Key: "ro.custom.added", Value: "yes"},
			{File: "build.prop", Key: "ro.remove.me", Delete: true},
		},
		Debloat: &DebloatPlan{
			Mode:  debloat.ModeModule,
			Paths: []string{"data-app/MiBrowser"},
		},
	}

	// 1. Incompatible target (wrong partition, wrong fs, missing app dir) must be blocked with zero mutations.
	badTree, badCtx, badState := setupTestWorkTree(t, root, "不兼容 分区", "system", "ext4", origProp, false)
	badCompat, err := CheckCompatibility(context.Background(), doc, badTree, "system", "ext4")
	if err != nil {
		t.Fatalf("CheckCompatibility returned error: %v", err)
	}
	if badCompat.Compatible || len(badCompat.Issues) != 3 {
		t.Fatalf("expected 3 compatibility issues, got %+v", badCompat)
	}
	_, err = Replay(context.Background(), doc, badTree, badCtx, badState, "system", "ext4", filepath.Join(root, "never.zip"))
	if err == nil || apperr.ToPublic(err).Code != apperr.CodePrecheckBlocked {
		t.Fatalf("expected OF-4001 on incompatible target, got %v", err)
	}
	afterBad, err := os.ReadFile(filepath.Join(badTree, "build.prop"))
	if err != nil || string(afterBad) != origProp {
		t.Fatalf("incompatible target build.prop was mutated! got %q", string(afterBad))
	}

	// 2. Compatible target (product_b matches product) succeeds, preserves BOM/CRLF, records propedit history, and builds module ZIP.
	goodTree, goodCtx, goodState := setupTestWorkTree(t, root, "兼容 分区", "product_b", "erofs", origProp, true)
	moduleZip := filepath.Join(root, "模块 输出", "debloat.zip")
	if err := os.MkdirAll(filepath.Dir(moduleZip), 0755); err != nil {
		t.Fatal(err)
	}
	res, err := Replay(context.Background(), doc, goodTree, goodCtx, goodState, "product_b", "erofs", moduleZip)
	if err != nil {
		t.Fatalf("Replay on compatible target failed: %v", err)
	}
	if !res.Compatibility.Compatible || res.PropEditsApplied != 3 || len(res.PropFilesTouched) != 1 {
		t.Fatalf("unexpected replay result: %+v", res)
	}
	if res.DebloatModule == nil || res.DebloatModule.ZipSHA256 == "" {
		t.Fatalf("expected verified module ZIP result, got %+v", res.DebloatModule)
	}
	updatedBytes, err := os.ReadFile(filepath.Join(goodTree, "build.prop"))
	if err != nil {
		t.Fatal(err)
	}
	updated := string(updatedBytes)
	if !strings.HasPrefix(updated, "\xef\xbb\xbf# header comment\r\n") {
		t.Fatalf("BOM/CRLF header not preserved: %q", updated)
	}
	if !strings.Contains(updated, "ro.miui.region=CN\r\n") || !strings.Contains(updated, "ro.custom.added=yes\r\n") || strings.Contains(updated, "ro.remove.me") {
		t.Fatalf("unexpected updated build.prop content: %q", updated)
	}
	// Verify propedit revision history was genuinely recorded and is readable.
	pf, err := propedit.Open(goodTree, goodCtx, goodState, filepath.Join(goodTree, "build.prop"))
	if err != nil {
		t.Fatalf("propedit.Open after replay failed: %v", err)
	}
	snap, err := pf.Snapshot()
	pf.Close()
	if err != nil || len(snap.History) != 3 {
		t.Fatalf("expected 3 propedit revisions after replay, got len=%d err=%v", len(snap.History), err)
	}

	// 3. Remove mode replay removes app directory in-place.
	removeDoc := doc
	removeDoc.Debloat = &DebloatPlan{Mode: debloat.ModeRemove, Paths: []string{"data-app/MiBrowser"}}
	rmTree, rmCtx, rmState := setupTestWorkTree(t, root, "删本体 分区", "product", "erofs", origProp, true)
	rmRes, err := Replay(context.Background(), removeDoc, rmTree, rmCtx, rmState, "product", "erofs", "")
	if err != nil {
		t.Fatalf("Replay remove mode failed: %v", err)
	}
	if rmRes.DebloatRemove == nil || rmRes.DebloatRemove.RemovedCount != 1 {
		t.Fatalf("unexpected remove replay result: %+v", rmRes.DebloatRemove)
	}
	if _, err := os.Stat(filepath.Join(rmTree, "data-app", "MiBrowser")); !os.IsNotExist(err) {
		t.Fatalf("expected MiBrowser directory to be removed, stat err=%v", err)
	}
}

func TestStoreChineseAndSpacePaths(t *testing.T) {
	root := t.TempDir()
	storeDir := filepath.Join(root, "配方 存储 目录")
	store, err := NewStore(storeDir)
	if err != nil {
		t.Fatal(err)
	}
	entry, err := store.SaveDocument("", Document{
		SchemaVersion: 1,
		Meta:          Meta{Name: "中文 配方 测试"},
		TargetLayout:  TargetLayout{Partition: "product", Filesystem: "erofs"},
		PropEdits:     []PropEditRule{{File: "build.prop", Key: "ro.test.key", Value: "ok"}},
	})
	if err != nil {
		t.Fatalf("SaveDocument failed: %v", err)
	}
	list, err := store.List()
	if err != nil || len(list) != 1 || list[0].ID != entry.ID {
		t.Fatalf("List failed: %+v err=%v", list, err)
	}
	exportPath := filepath.Join(root, "导出 目录", "我的 配方.yaml")
	if _, err := store.ExportFile(entry.ID, exportPath); err != nil {
		t.Fatalf("ExportFile failed: %v", err)
	}
	imported, err := store.ImportFile(exportPath)
	if err != nil || imported.ID == entry.ID {
		t.Fatalf("ImportFile failed or did not deduplicate ID: %+v err=%v", imported, err)
	}
	if err := store.Delete(entry.ID); err != nil {
		t.Fatalf("Delete failed: %v", err)
	}
	listAfter, err := store.List()
	if err != nil || len(listAfter) != 1 {
		t.Fatalf("expected 1 remaining recipe after delete, got %+v err=%v", listAfter, err)
	}
}
