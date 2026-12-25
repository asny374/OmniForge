package app

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"omniforge/internal/core/settings"
)

func TestBatch53EffectiveOverridesAndFactoryResetScratchCleanup(t *testing.T) {
	dataRoot := filepath.Join(t.TempDir(), "三层 覆盖 与 清理")
	ctx := context.Background()

	svc, err := NewService(dataRoot)
	if err != nil {
		t.Fatal(err)
	}
	defer svc.Shutdown(ctx)

	comp := 2
	projOverride := &settings.LayerOverrides{
		LayerName:        "测试工程覆盖",
		CompressionLevel: &comp,
	}
	res := svc.SetLayerOverrides(nil, projOverride)
	if !res.OK || res.Data.CompressionLevel.Value != 2 {
		t.Fatalf("SetLayerOverrides failed: %+v", res)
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
