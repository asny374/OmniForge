package app

import (
	"context"
	"path/filepath"
	"strings"
	"testing"

	"omniforge/internal/core/apktools"
	"omniforge/internal/core/apperr"
	"omniforge/internal/core/bootimg"
)

func TestBatch1ExternalToolConfigAndMissingToolGuards(t *testing.T) {
	svc, err := NewService(t.TempDir())
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}
	defer svc.Shutdown(context.Background())

	// 1. InspectExternalTools returns all 5 tools cleanly (magiskboot, aapt2, apksigner, zipalign, secilc).
	insp := svc.InspectExternalTools()
	if !insp.OK || len(insp.Data) != 5 {
		t.Fatalf("expected 5 external tools, got %+v", insp)
	}

	// 2. Explicit broken magiskboot path in Settings must cause UnpackBootImageWithEngine("magiskboot")
	// to fail explicitly with CodeToolNotFound (never silently fall back to builtin).
	cfg := svc.settingsMgr.Get()
	cfg.Paths.MagiskbootPath = filepath.Join(t.TempDir(), "nonexistent-magiskboot.exe")
	cfg.Paths.ApksignerPath = filepath.Join(t.TempDir(), "nonexistent-apksigner.bat")
	if upd := svc.UpdateSettings(cfg); !upd.OK {
		t.Fatalf("UpdateSettings failed: %+v", upd.Error)
	}

	mbResp := svc.UnpackBootImageWithEngine(filepath.Join(t.TempDir(), "boot.img"), "", bootimg.EngineMagiskboot)
	if mbResp.OK || mbResp.Error == nil || mbResp.Error.Code != apperr.CodeToolNotFound {
		t.Fatalf("expected CodeToolNotFound for broken magiskboot path, got %+v", mbResp)
	}
	if !strings.Contains(mbResp.Error.UserMessage, "magiskboot") {
		t.Fatalf("error message should name missing tool magiskboot: %s", mbResp.Error.UserMessage)
	}

	// 3. Broken apksigner path must cause CompileAndSignAPK to fail with CodeToolNotFound naming apksigner.
	apkResp := svc.CompileAndSignAPK(apktools.APKProcessRequest{
		Mode:         "sign_only",
		BaseAPK:      filepath.Join(t.TempDir(), "app.apk"),
		KeystorePath: filepath.Join(t.TempDir(), "user.jks"),
		KeystorePass: "pass123",
	})
	if apkResp.OK || apkResp.Error == nil || apkResp.Error.Code != apperr.CodeToolNotFound {
		t.Fatalf("expected CodeToolNotFound for broken apksigner path, got %+v", apkResp)
	}
	if !strings.Contains(apkResp.Error.UserMessage, "apksigner") {
		t.Fatalf("error message should name missing tool apksigner: %s", apkResp.Error.UserMessage)
	}
}
