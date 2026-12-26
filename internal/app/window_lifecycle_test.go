package app

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"omniforge/internal/core/settings"
	"omniforge/internal/core/sysinfo"
	"omniforge/internal/core/taskqueue"
)

func TestBehaviorSettingsBackwardCompatAndValidation(t *testing.T) {
	tmp := sysinfo.ExpandLongPath(t.TempDir())
	cfgPath := filepath.Join(tmp, "config", "settings.yaml")
	if err := os.MkdirAll(filepath.Dir(cfgPath), 0o755); err != nil {
		t.Fatal(err)
	}
	// Legacy settings.yaml without a behavior section must inherit safe defaults.
	legacyYAML := `schema_version: 1
appearance:
  theme_mode: dark
  seed_color_source: system
  custom_seed_hex: "#3B68FF"
repack_defaults:
  compression_level: 6
  output_format: fastboot_tgz
  verify_after_repack: true
logging:
  level: INFO
  max_size_mb: 10
`
	if err := os.WriteFile(cfgPath, []byte(legacyYAML), 0o644); err != nil {
		t.Fatal(err)
	}
	mgr, err := settings.LoadOrCreate(cfgPath, tmp)
	if err != nil {
		t.Fatalf("LoadOrCreate legacy settings: %v", err)
	}
	cur := mgr.Get()
	if cur.Behavior.CloseAction != settings.CloseActionMinimizeToTray {
		t.Fatalf("expected default CloseAction=minimize_to_tray, got %q", cur.Behavior.CloseAction)
	}
	if !cur.Behavior.ConfirmExitWhenBusy || !cur.Behavior.NotifyOnBackgroundTask || !cur.Behavior.ShowMinimizeTip {
		t.Fatalf("expected all legacy behavior booleans to default true, got %+v", cur.Behavior)
	}

	// Invalid close_action must be rejected.
	bad := cur
	bad.Behavior.CloseAction = "invalid_mode"
	if _, err := mgr.Update(bad); err == nil {
		t.Fatalf("expected invalid close_action to fail validation")
	}

	// Valid update must persist across reload.
	cur.Behavior.CloseAction = settings.CloseActionAsk
	cur.Behavior.ConfirmExitWhenBusy = false
	cur.Behavior.NotifyOnBackgroundTask = false
	cur.Behavior.ShowMinimizeTip = false
	if _, err := mgr.Update(cur); err != nil {
		t.Fatalf("Update behavior settings: %v", err)
	}
	reloaded, err := settings.LoadOrCreate(cfgPath, tmp)
	if err != nil {
		t.Fatalf("reload settings: %v", err)
	}
	got := reloaded.Get().Behavior
	if got.CloseAction != settings.CloseActionAsk || got.ConfirmExitWhenBusy || got.NotifyOnBackgroundTask || got.ShowMinimizeTip {
		t.Fatalf("reloaded behavior mismatch: %+v", got)
	}
}

func TestWindowLifecycleBeforeCloseAndQuitGuards(t *testing.T) {
	tmp := sysinfo.ExpandLongPath(t.TempDir())
	dataRoot := filepath.Join(tmp, "OmniForge_Data")
	svc, err := NewService(dataRoot)
	if err != nil {
		t.Fatal(err)
	}
	defer svc.Shutdown(nil)

	quitCalled := 0
	svc.appQuitFn = func() {
		quitCalled++
	}

	// 1. Default CloseAction=minimize_to_tray prevents close and marks windowHidden=true.
	if prevent := svc.BeforeClose(nil); !prevent {
		t.Fatalf("expected BeforeClose to prevent exit in minimize_to_tray mode")
	}
	if !svc.windowHidden.Load() {
		t.Fatalf("expected windowHidden=true after minimize_to_tray")
	}

	// ShowMainWindow clears windowHidden.
	if res := svc.ShowMainWindow(); !res.OK {
		t.Fatalf("ShowMainWindow failed: %+v", res.Error)
	}
	if svc.windowHidden.Load() {
		t.Fatalf("expected windowHidden=false after ShowMainWindow")
	}

	// 2. CloseAction=ask prevents close without hiding window.
	cfg := svc.settingsMgr.Get()
	cfg.Behavior.CloseAction = settings.CloseActionAsk
	if res := svc.UpdateSettings(cfg); !res.OK {
		t.Fatalf("UpdateSettings(ask): %+v", res.Error)
	}
	if prevent := svc.BeforeClose(nil); !prevent {
		t.Fatalf("expected BeforeClose to prevent exit in ask mode")
	}
	if svc.windowHidden.Load() {
		t.Fatalf("expected windowHidden=false in ask mode")
	}

	// 3. CloseAction=exit allows close when idle.
	cfg.Behavior.CloseAction = settings.CloseActionExit
	cfg.Behavior.ConfirmExitWhenBusy = true
	if res := svc.UpdateSettings(cfg); !res.OK {
		t.Fatalf("UpdateSettings(exit): %+v", res.Error)
	}
	if prevent := svc.BeforeClose(nil); prevent {
		t.Fatalf("expected BeforeClose to allow exit when idle in exit mode")
	}

	// 4. CloseAction=exit with ConfirmExitWhenBusy=true prevents close while a task is running,
	//    and QuitApp(false) also refuses without forcing; QuitApp(true) sets forceQuit and exits.
	blockCh := make(chan struct{})
	startedCh := make(chan struct{})
	_, subErr := svc.queue.Submit("test_long", "模拟后台回打包", func(ctx context.Context, _ taskqueue.Reporter) (any, error) {
		close(startedCh)
		select {
		case <-blockCh:
			return "ok", nil
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	})
	if subErr != nil {
		t.Fatalf("submit task: %v", subErr)
	}
	select {
	case <-startedCh:
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for background task to start")
	}
	defer close(blockCh)

	if prevent := svc.BeforeClose(nil); !prevent {
		t.Fatalf("expected BeforeClose to block exit when task is active and ConfirmExitWhenBusy=true")
	}
	if res := svc.QuitApp(false); !res.OK || res.Data {
		t.Fatalf("expected QuitApp(false) to defer to confirmation modal when busy, got %+v", res)
	}
	if quitCalled != 0 {
		t.Fatalf("expected appQuitFn not called yet, got %d", quitCalled)
	}

	// Force quit bypasses busy guard AND sets forceQuit so BeforeClose allows closing.
	if res := svc.QuitApp(true); !res.OK || !res.Data {
		t.Fatalf("expected QuitApp(true) to proceed, got %+v", res)
	}
	if quitCalled != 1 {
		t.Fatalf("expected appQuitFn called once, got %d", quitCalled)
	}
	if prevent := svc.BeforeClose(nil); prevent {
		t.Fatalf("expected BeforeClose to allow exit once forceQuit is set")
	}
}
