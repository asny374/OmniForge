package app

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"omniforge/internal/core/applog"
	"omniforge/internal/core/settings"
	"omniforge/internal/core/taskqueue"
)

func TestServiceEndToEndWithChineseSpaceDataRoot(t *testing.T) {
	dataRoot := filepath.Join(t.TempDir(), "测试 数据 根目录", "OmniForge 运行库")
	svc, err := NewService(dataRoot)
	if err != nil {
		t.Fatalf("NewService failed: %v", err)
	}
	defer svc.Shutdown(context.Background())

	boot := svc.GetBootstrapState()
	if !boot.OK {
		t.Fatalf("GetBootstrapState failed: %+v", boot.Error)
	}
	if boot.Data.Settings.Appearance.ThemeMode != settings.ThemeSystem {
		t.Fatalf("expected initial theme system, got %s", boot.Data.Settings.Appearance.ThemeMode)
	}

	// Update settings
	next := boot.Data.Settings
	next.Appearance.ThemeMode = settings.ThemeDark
	next.Appearance.SeedColorSource = settings.SeedFromCustom
	next.Appearance.CustomSeedHex = "#2E6C00"
	next.Logging.Level = "DEBUG"
	upd := svc.UpdateSettings(next)
	if !upd.OK {
		t.Fatalf("UpdateSettings failed: %+v", upd.Error)
	}

	// Verify 3-tier priority via SetLayerOverrides
	sLvl := 4
	pLvl := 2
	effResp := svc.SetLayerOverrides(
		&settings.LayerOverrides{CompressionLevel: &sLvl},
		&settings.LayerOverrides{CompressionLevel: &pLvl},
	)
	if !effResp.OK || effResp.Data.CompressionLevel.Value != 2 || effResp.Data.CompressionLevel.Source != settings.SourceProject {
		t.Fatalf("expected project override=2, got %+v", effResp.Data.CompressionLevel)
	}

	// Run async foundation self-check task
	scResp := svc.RunFoundationSelfCheck()
	if !scResp.OK || scResp.Data == "" {
		t.Fatalf("RunFoundationSelfCheck failed: %+v", scResp.Error)
	}
	taskID := scResp.Data

	deadline := time.Now().Add(5 * time.Second)
	var finished bool
	for time.Now().Before(deadline) {
		tasks := svc.GetTasks()
		for _, tk := range tasks.Data {
			if tk.ID == taskID && tk.Status == taskqueue.StatusSucceeded {
				finished = true
				break
			}
			if tk.ID == taskID && tk.Status == taskqueue.StatusFailed {
				t.Fatalf("self check task failed: %+v", tk.PublicError)
			}
		}
		if finished {
			break
		}
		time.Sleep(25 * time.Millisecond)
	}
	if !finished {
		t.Fatalf("timed out waiting for self-check task %s", taskID)
	}

	// Query logs
	logsResp := svc.QueryAppLogs(applog.Filter{MinLevel: applog.LevelDebug, Limit: 200})
	if !logsResp.OK || len(logsResp.Data) == 0 {
		t.Fatalf("expected non-empty application logs, got %+v", logsResp)
	}

	// Reset settings
	rst := svc.ResetSettings()
	if !rst.OK || rst.Data.Settings.Appearance.ThemeMode != settings.ThemeSystem {
		t.Fatalf("ResetSettings failed: %+v", rst)
	}
}
