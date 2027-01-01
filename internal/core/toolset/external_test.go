package toolset

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"omniforge/internal/core/apperr"
)

func TestResolveExternalToolMissingAndConfigured(t *testing.T) {
	workDir := t.TempDir()

	// 1. Missing magiskboot (not in workDir and not configured) reports explicit tool name & drop dir.
	st, err := ResolveExternalTool(ToolMagiskboot, "", workDir)
	if err == nil {
		// Only possible if host actually has magiskboot in PATH.
		if !st.Found || st.Path == "" {
			t.Fatalf("expected valid path when err==nil, got %+v", st)
		}
	} else {
		pub := apperr.ToPublic(err)
		if pub.Code != apperr.CodeToolNotFound {
			t.Fatalf("expected CodeToolNotFound, got %+v", pub)
		}
		if !strings.Contains(pub.UserMessage, "magiskboot") || !strings.Contains(pub.UserMessage, "external") {
			t.Fatalf("missing tool error should mention tool name and external drop dir, got: %s", pub.UserMessage)
		}
	}

	// 2. Broken explicit configured path must fail immediately even if another copy exists in external/.
	extDir := filepath.Join(workDir, "external")
	if err := os.MkdirAll(extDir, 0o755); err != nil {
		t.Fatal(err)
	}
	exeName := "magiskboot"
	if runtime.GOOS == "windows" {
		exeName = "magiskboot.exe"
	}
	dropBin := filepath.Join(extDir, exeName)
	if err := os.WriteFile(dropBin, []byte("stub"), 0o755); err != nil {
		t.Fatal(err)
	}

	badCfg := filepath.Join(workDir, "does-not-exist", exeName)
	if _, err := ResolveExternalTool(ToolMagiskboot, badCfg, workDir); err == nil {
		t.Fatal("expected broken explicit configured path to fail instead of falling back silently")
	}

	// 3. Empty configured path resolves dropBin in <toolsWorkDir>/external/.
	got, err := ResolveExternalTool(ToolMagiskboot, "", workDir)
	if err != nil {
		t.Fatalf("expected drop-in binary to resolve: %v", err)
	}
	if !got.Found || got.Source != "external_dir" || filepath.Clean(got.Path) != filepath.Clean(dropBin) {
		t.Fatalf("unexpected resolved external tool: %+v", got)
	}

	// 4. Explicit valid configured file wins over external_dir.
	customBin := filepath.Join(workDir, "custom-"+exeName)
	if err := os.WriteFile(customBin, []byte("custom"), 0o755); err != nil {
		t.Fatal(err)
	}
	gotCfg, err := ResolveExternalTool(ToolMagiskboot, customBin, workDir)
	if err != nil {
		t.Fatalf("expected explicit configured path to resolve: %v", err)
	}
	if !gotCfg.Found || gotCfg.Source != "configured" || filepath.Clean(gotCfg.Path) != filepath.Clean(customBin) {
		t.Fatalf("unexpected configured resolution: %+v", gotCfg)
	}
}

func TestResolveExternalToolAndroidSDKDiscovery(t *testing.T) {
	sdk := t.TempDir()
	btOld := filepath.Join(sdk, "build-tools", "33.0.1")
	btNew := filepath.Join(sdk, "build-tools", "35.0.0")
	if err := os.MkdirAll(btOld, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(btNew, 0o755); err != nil {
		t.Fatal(err)
	}
	exe := "aapt2"
	if runtime.GOOS == "windows" {
		exe = "aapt2.exe"
	}
	_ = os.WriteFile(filepath.Join(btOld, exe), []byte("old"), 0o755)
	newest := filepath.Join(btNew, exe)
	_ = os.WriteFile(newest, []byte("new"), 0o755)

	t.Setenv("ANDROID_HOME", sdk)
	t.Setenv("ANDROID_SDK_ROOT", "")
	t.Setenv("PATH", t.TempDir()) // isolate from host PATH

	st, err := ResolveExternalTool(ToolAapt2, "", t.TempDir())
	if err != nil {
		t.Fatalf("expected Android SDK build-tools discovery to succeed: %v", err)
	}
	if !st.Found || st.Source != "android_sdk" || filepath.Clean(st.Path) != filepath.Clean(newest) {
		t.Fatalf("expected newest build-tools 35.0.0, got %+v", st)
	}
}
