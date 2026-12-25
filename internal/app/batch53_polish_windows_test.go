package app

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"omniforge/internal/core/imgengine"
	"omniforge/internal/core/precheck"
	"omniforge/internal/core/settings"
	"omniforge/internal/core/taskqueue"
)

func TestBatch53EffectivePrecheckOverridesAndFactoryResetScratchCleanup(t *testing.T) {
	dataRoot := filepath.Join(t.TempDir(), "三层 覆盖 与 清理")
	outputRoot := filepath.Join(t.TempDir(), "工程 位置")
	source := makePartitionTestImage(t)
	ctx := context.Background()

	svc, err := NewService(dataRoot)
	if err != nil {
		t.Fatal(err)
	}
	defer svc.Shutdown(ctx)

	unpackTask := partitionTestTask(t, svc, svc.UnpackPartitionTo(source, outputRoot))
	unpacked, ok := unpackTask.ResultData.(imgengine.UnpackResult)
	if unpackTask.Status != taskqueue.StatusSucceeded || !ok {
		t.Fatalf("unpack failed: %+v", unpackTask.PublicError)
	}
	if err := os.WriteFile(filepath.Join(unpacked.WorkTreeDir, "override_test.prop"), []byte("ro.ov=1\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	// Global P2/P3 are true, but disable P2 at Project override tier -> PrecheckPartition must respect it.
	projOverride := &settings.LayerOverrides{
		PrecheckRules: map[string]bool{precheck.RuleP2: false, precheck.RuleP4: false},
	}
	if res := svc.SetLayerOverrides(nil, projOverride); !res.OK {
		t.Fatalf("SetLayerOverrides failed: %+v", res.Error)
	}
	pc := svc.PrecheckPartition(unpacked.WorkTreeDir)
	if !pc.OK {
		t.Fatalf("PrecheckPartition failed: %+v", pc.Error)
	}
	if pc.Data.Rules[0].Status != precheck.RuleStatusDisabled {
		t.Fatalf("expected P2 disabled via project override, got %+v", pc.Data.Rules[0])
	}
	if rules := svc.fastbootFilesystemRules(); rules.P2 || rules.P4 || !rules.P3 {
		t.Fatalf("fastbootFilesystemRules did not respect effective overrides: %+v", rules)
	}

	// Plant crash-orphaned AVB scratch file and tools_runtime dir, then verify FactoryReset removes both.
	orphan := filepath.Join(dataRoot, ".avb-chain-orphan.tmp")
	if err := os.WriteFile(orphan, []byte("tmp"), 0o600); err != nil {
		t.Fatal(err)
	}
	toolsDir := filepath.Join(dataRoot, "tools_runtime")
	if err := os.MkdirAll(toolsDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(toolsDir, "dummy.bin"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	if res := svc.FactoryReset(factoryResetConfirmation); !res.OK {
		t.Fatalf("FactoryReset failed: %+v", res.Error)
	}
	if _, err := os.Stat(orphan); !os.IsNotExist(err) {
		t.Fatalf("FactoryReset did not remove orphaned AVB scratch file: %v", err)
	}
	if _, err := os.Stat(toolsDir); !os.IsNotExist(err) {
		t.Fatalf("FactoryReset did not remove tools_runtime: %v", err)
	}
}
