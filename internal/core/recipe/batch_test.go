package recipe

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"omniforge/internal/core/apperr"
	"omniforge/internal/core/debloat"
)

func TestReplayBatchMixedCompatibility(t *testing.T) {
	root := filepath.Join(t.TempDir(), "批量 重放 测试")
	origProp := "\xef\xbb\xbfro.miui.region=GLOBAL\r\nro.old.flag=1\r\n"

	doc := Document{
		SchemaVersion: 1,
		Meta:          Meta{Name: "多机型 批量配方"},
		TargetLayout:  TargetLayout{Partition: "product", Filesystem: "erofs"},
		PropEdits: []PropEditRule{
			{File: "build.prop", Key: "ro.miui.region", Value: "CN"},
			{File: "build.prop", Key: "ro.old.flag", Delete: true},
		},
		Debloat: &DebloatPlan{
			Mode:  debloat.ModeModule,
			Paths: []string{"data-app/MiBrowser"},
		},
	}

	// Empty targets must fail with OF-1001.
	if _, err := ReplayBatch(context.Background(), doc, nil, nil); err == nil || apperr.ToPublic(err).Code != apperr.CodeInvalidPath {
		t.Fatalf("expected OF-1001 for empty targets, got %v", err)
	}

	t1Tree, t1Ctx, t1State := setupTestWorkTree(t, root, "包1 product_a", "product_a", "erofs", origProp, true)
	t2Tree, t2Ctx, t2State := setupTestWorkTree(t, root, "包2 不兼容 system", "system", "ext4", origProp, false)
	t3Tree, t3Ctx, t3State := setupTestWorkTree(t, root, "包3 product_b", "product_b", "erofs", origProp, true)

	zip1 := filepath.Join(root, "mod1", "debloat.zip")
	zip3 := filepath.Join(root, "mod3", "debloat.zip")
	_ = os.MkdirAll(filepath.Dir(zip1), 0755)
	_ = os.MkdirAll(filepath.Dir(zip3), 0755)

	progressCalls := 0
	rep, err := ReplayBatch(context.Background(), doc, []BatchTarget{
		{WorkTree: t1Tree, ContextDir: t1Ctx, StateDir: t1State, Partition: "product_a", Filesystem: "erofs", ModuleOutputZip: zip1, ModuleOutputDir: filepath.Dir(zip1)},
		{WorkTree: t2Tree, ContextDir: t2Ctx, StateDir: t2State, Partition: "system", Filesystem: "ext4"},
		{WorkTree: t3Tree, ContextDir: t3Ctx, StateDir: t3State, Partition: "product_b", Filesystem: "erofs", ModuleOutputZip: zip3, ModuleOutputDir: filepath.Dir(zip3)},
	}, func(done, total int, workTree string) {
		progressCalls++
	})
	if err != nil {
		t.Fatalf("ReplayBatch failed: %v", err)
	}
	if progressCalls != 4 { // 3 pre-target ticks + 1 final completion tick
		t.Fatalf("expected 4 progress callbacks, got %d", progressCalls)
	}
	if rep.TotalTargets != 3 || rep.SucceededCount != 2 || rep.BlockedCount != 1 || rep.FailedCount != 0 {
		t.Fatalf("unexpected batch counts: %+v", rep)
	}
	if rep.Items[0].Status != BatchStatusSucceeded || rep.Items[1].Status != BatchStatusBlocked || rep.Items[2].Status != BatchStatusSucceeded {
		t.Fatalf("unexpected item statuses: %+v", rep.Items)
	}
	if rep.Items[1].ErrorCode != apperr.CodePrecheckBlocked {
		t.Fatalf("expected OF-4001 on blocked item, got %+v", rep.Items[1])
	}

	// Verify compatible targets were modified preserving BOM/CRLF, while blocked target stayed untouched.
	for _, tree := range []string{t1Tree, t3Tree} {
		raw, err := os.ReadFile(filepath.Join(tree, "build.prop"))
		if err != nil {
			t.Fatal(err)
		}
		txt := string(raw)
		if !strings.HasPrefix(txt, "\xef\xbb\xbfro.miui.region=CN\r\n") || strings.Contains(txt, "ro.old.flag") {
			t.Fatalf("compatible target %s unexpected prop: %q", tree, txt)
		}
	}
	badRaw, err := os.ReadFile(filepath.Join(t2Tree, "build.prop"))
	if err != nil || string(badRaw) != origProp {
		t.Fatalf("blocked target build.prop was mutated: %q", string(badRaw))
	}

	md := RenderBatchMarkdown(rep, "multi-recipe")
	if !strings.Contains(md, "成功 2") || !strings.Contains(md, "不兼容拦截 1") {
		t.Fatalf("unexpected batch markdown:\n%s", md)
	}
}
