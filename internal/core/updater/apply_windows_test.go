//go:build windows

package updater

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"omniforge/internal/core/apperr"
)

func runApplyScript(t *testing.T, plan ApplyPlan) ([]byte, error) {
	t.Helper()
	psExe, err := exec.LookPath("powershell.exe")
	if err != nil {
		psExe = `C:\Windows\System32\WindowsPowerShell\v1.0\powershell.exe`
	}
	cmd := exec.Command(psExe, "-NoProfile", "-NonInteractive", "-ExecutionPolicy", "Bypass", "-File", plan.ScriptPath, "-ManifestPath", plan.ManifestPath)
	return cmd.CombinedOutput()
}

func TestInPlaceApplyPreservesDataAndProjects(t *testing.T) {
	root := filepath.Join(t.TempDir(), "桌面 测试", "OmniForge-Program")
	dataRoot := filepath.Join(root, "OmniForge_Data")
	stagingDir := filepath.Join(dataRoot, ".internal", "update_staging")
	extractDir := filepath.Join(stagingDir, "extracted")

	mustWrite := func(p, content string) {
		t.Helper()
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatalf("mkdir %s: %v", p, err)
		}
		if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
			t.Fatalf("write %s: %v", p, err)
		}
	}

	mustWrite(filepath.Join(root, "OmniForge.exe"), "OLD-EXE-V150")
	mustWrite(filepath.Join(root, "plugins", "samsung-odin.exe"), "OLD-SAMSUNG")
	mustWrite(filepath.Join(root, "plugins", "legacy-removed.exe"), "OLD-PLUGIN")
	mustWrite(filepath.Join(dataRoot, "config", "settings.yaml"), "schema_version: 1\nprojects_dir: keep-me\n")
	mustWrite(filepath.Join(dataRoot, "schemes", "my_scheme.yaml"), "name: user-scheme\n")
	mustWrite(filepath.Join(dataRoot, "projects", "我的小米工程", "marker.txt"), "IMPORTANT-PROJECT-DATA")
	mustWrite(filepath.Join(dataRoot, "plugins", "user-custom-plugin.exe"), "USER-CUSTOM-PLUGIN")

	mustWrite(filepath.Join(extractDir, "OmniForge.exe"), "NEW-EXE-V151")
	mustWrite(filepath.Join(extractDir, "plugins", "samsung-odin.exe"), "NEW-SAMSUNG-V151")
	mustWrite(filepath.Join(extractDir, "plugins", "oppo-ofp.exe"), "NEW-OPPO-V151")

	staged := &StagedUpdate{
		Version:    "1.5.1",
		Tag:        "v1.5.1",
		StagingDir: stagingDir,
		ExtractDir: extractDir,
	}

	plan, err := PrepareApplyPlan(root, dataRoot, staged, "1.5.0", 0, true)
	if err != nil {
		t.Fatalf("PrepareApplyPlan failed: %v", err)
	}
	if out, err := runApplyScript(t, plan); err != nil {
		t.Fatalf("apply script failed: %v\noutput:\n%s", err, string(out))
	}

	assertFile := func(p, want string) {
		t.Helper()
		b, err := os.ReadFile(p)
		if err != nil {
			t.Fatalf("read %s failed: %v", p, err)
		}
		if string(b) != want {
			t.Fatalf("%s content = %q, want %q", p, string(b), want)
		}
	}

	// Verify updated binaries
	assertFile(filepath.Join(root, "OmniForge.exe"), "NEW-EXE-V151")
	assertFile(filepath.Join(root, "plugins", "samsung-odin.exe"), "NEW-SAMSUNG-V151")
	assertFile(filepath.Join(root, "plugins", "oppo-ofp.exe"), "NEW-OPPO-V151")

	// Backups & .old MUST still exist until new version confirms startup!
	assertFile(filepath.Join(root, "OmniForge.exe.old"), "OLD-EXE-V150")
	assertFile(filepath.Join(root, "plugins.old", "samsung-odin.exe"), "OLD-SAMSUNG")
	assertFile(filepath.Join(dataRoot, "update-backup", "config", "settings.yaml"), "schema_version: 1\nprojects_dir: keep-me\n")

	st, err := ReadUpdateState(plan.StatePath)
	if err != nil || st == nil || st.Phase != PhasePendingConfirm {
		t.Fatalf("expected phase=pending_confirm before new version boots, got %+v err=%v", st, err)
	}

	// Simulate new version v1.5.1 booting successfully -> confirms & cleans .old + backups
	rep, err := ReconcileOnStartup(root, dataRoot, "1.5.1")
	if err != nil || rep.Action != "confirmed" {
		t.Fatalf("ReconcileOnStartup confirm failed: %+v err=%v", rep, err)
	}
	if _, err := os.Stat(filepath.Join(root, "OmniForge.exe.old")); !os.IsNotExist(err) {
		t.Fatal("expected OmniForge.exe.old deleted after confirmation")
	}
	if _, err := os.Stat(filepath.Join(root, "plugins.old")); !os.IsNotExist(err) {
		t.Fatal("expected plugins.old deleted after confirmation")
	}

	// Verify OmniForge_Data (settings, schemes, projects, user custom plugins) is 100% untouched!
	assertFile(filepath.Join(dataRoot, "config", "settings.yaml"), "schema_version: 1\nprojects_dir: keep-me\n")
	assertFile(filepath.Join(dataRoot, "schemes", "my_scheme.yaml"), "name: user-scheme\n")
	assertFile(filepath.Join(dataRoot, "projects", "我的小米工程", "marker.txt"), "IMPORTANT-PROJECT-DATA")
	assertFile(filepath.Join(dataRoot, "plugins", "user-custom-plugin.exe"), "USER-CUSTOM-PLUGIN")
}

func TestInPlaceApplyCrashRollbackRestoresOldExeAndConfig(t *testing.T) {
	// Use a real Windows exe (whoami.exe) as the "crashing new exe": it exits immediately without
	// writing phase=confirmed to update_state.json, so apply_update.ps1 must auto-rollback!
	whoamiPath, err := exec.LookPath("whoami.exe")
	if err != nil {
		t.Skip("whoami.exe not available")
	}
	whoamiBytes, err := os.ReadFile(whoamiPath)
	if err != nil {
		t.Fatalf("read whoami.exe: %v", err)
	}

	root := filepath.Join(t.TempDir(), "crash-rollback-app")
	dataRoot := filepath.Join(root, "OmniForge_Data")
	stagingDir := filepath.Join(dataRoot, ".internal", "update_staging")
	extractDir := filepath.Join(stagingDir, "extracted")

	mustWriteBytes := func(p string, b []byte) {
		t.Helper()
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, b, 0o644); err != nil {
			t.Fatal(err)
		}
	}

	oldExeContent := []byte("OLD-STABLE-EXE-V150")
	mustWriteBytes(filepath.Join(root, "OmniForge.exe"), oldExeContent)
	mustWriteBytes(filepath.Join(root, "plugins", "samsung-odin.exe"), []byte("OLD-PLUGIN"))
	mustWriteBytes(filepath.Join(dataRoot, "config", "settings.yaml"), []byte("schema_version: 1\ntheme: old-good\n"))
	mustWriteBytes(filepath.Join(dataRoot, "schemes", "custom.yaml"), []byte("scheme: old-good\n"))

	// New exe is whoami.exe (exits immediately without confirming startup)
	mustWriteBytes(filepath.Join(extractDir, "OmniForge.exe"), whoamiBytes)
	mustWriteBytes(filepath.Join(extractDir, "plugins", "samsung-odin.exe"), []byte("NEW-PLUGIN"))

	staged := &StagedUpdate{
		Version:    "1.5.1",
		Tag:        "v1.5.1",
		StagingDir: stagingDir,
		ExtractDir: extractDir,
	}

	plan, err := PrepareApplyPlan(root, dataRoot, staged, "1.5.0", 0, false)
	if err != nil {
		t.Fatalf("PrepareApplyPlan failed: %v", err)
	}
	// Mutate settings.yaml after PrepareApplyPlan (simulating new version writing incompatible settings before crashing)
	mustWriteBytes(filepath.Join(dataRoot, "config", "settings.yaml"), []byte("schema_version: 99\nbroken\n"))

	// Adjust confirmWaitSec to 3s for fast test & prevent relaunching non-executable fake old exe from failing script
	rawMan, err := os.ReadFile(plan.ManifestPath)
	if err != nil {
		t.Fatal(err)
	}
	var m applyManifest
	if err := json.Unmarshal(rawMan, &m); err != nil {
		t.Fatal(err)
	}
	m.ConfirmWaitSec = 3
	// Note: Start-Process on fake text old exe after rollback fails gracefully inside PowerShell, or exits non-zero;
	// what matters is that old exe, old plugins, old settings.yaml, old schemes/, and phase=rolled_back are ALL restored!
	patchedMan, _ := json.MarshalIndent(m, "", "  ")
	if err := os.WriteFile(plan.ManifestPath, patchedMan, 0o644); err != nil {
		t.Fatal(err)
	}

	out, _ := runApplyScript(t, plan)

	// Verify old exe, old plugins, and old settings/schemes were ALL restored!
	if b, err := os.ReadFile(filepath.Join(root, "OmniForge.exe")); err != nil || string(b) != string(oldExeContent) {
		t.Fatalf("expected OLD-STABLE-EXE restored after crash rollback, got %q err=%v\nscript output:\n%s", string(b), err, string(out))
	}
	if b, err := os.ReadFile(filepath.Join(root, "plugins", "samsung-odin.exe")); err != nil || string(b) != "OLD-PLUGIN" {
		t.Fatalf("expected OLD-PLUGIN restored, got %q err=%v", string(b), err)
	}
	if b, err := os.ReadFile(filepath.Join(dataRoot, "config", "settings.yaml")); err != nil || string(b) != "schema_version: 1\ntheme: old-good\n" {
		t.Fatalf("expected old settings.yaml restored, got %q err=%v", string(b), err)
	}
	if b, err := os.ReadFile(filepath.Join(dataRoot, "schemes", "custom.yaml")); err != nil || string(b) != "scheme: old-good\n" {
		t.Fatalf("expected old scheme restored, got %q err=%v", string(b), err)
	}

	st, err := ReadUpdateState(plan.StatePath)
	if err != nil || st == nil || st.Phase != PhaseRolledBack {
		t.Fatalf("expected phase=rolled_back, got %+v err=%v", st, err)
	}
	// When old version next starts, ReconcileOnStartup must surface the rollback notice once
	rep, err := ReconcileOnStartup(root, dataRoot, "1.5.0")
	if err != nil || rep.Action != "rollback_noticed" || !strings.Contains(rep.Notice, "回滚") {
		t.Fatalf("expected rollback_noticed report, got %+v err=%v", rep, err)
	}
}

func TestPrecheckBlocksReadOnlyInstallDirBeforeDownload(t *testing.T) {
	roDir := filepath.Join(t.TempDir(), "readonly-install")
	if err := os.MkdirAll(roDir, 0o755); err != nil {
		t.Fatal(err)
	}
	// Deny write via Windows icacls and restore in Cleanup
	icacls, err := exec.LookPath("icacls.exe")
	if err != nil {
		t.Skip("icacls.exe not available")
	}
	if out, err := exec.Command(icacls, roDir, "/deny", "*S-1-1-0:(W)").CombinedOutput(); err != nil {
		t.Skipf("cannot set deny ACL in this environment: %v (%s)", err, string(out))
	}
	t.Cleanup(func() {
		_ = exec.Command(icacls, roDir, "/remove:d", "*S-1-1-0").Run()
	})

	err = PrecheckInstallTarget(roDir, t.TempDir(), 20<<20)
	if err == nil {
		t.Fatal("expected read-only install directory to be rejected before download")
	}
	ae := apperr.AsError(err)
	if ae.Code != apperr.CodeBlocked || !strings.Contains(ae.UserMessage, "手动更新") {
		t.Fatalf("expected CodeBlocked with manual update guidance, got code=%s msg=%q", ae.Code, ae.UserMessage)
	}
}

func TestInPlaceApplyLockedPluginRollsBackWithAntivirusHint(t *testing.T) {
	root := filepath.Join(t.TempDir(), "locked-plugin-app")
	dataRoot := filepath.Join(root, "OmniForge_Data")
	stagingDir := filepath.Join(dataRoot, ".internal", "update_staging")
	extractDir := filepath.Join(stagingDir, "extracted")

	mustWrite := func(p, body string) {
		t.Helper()
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	mustWrite(filepath.Join(root, "OmniForge.exe"), "OLD-EXE")
	lockedPlugin := filepath.Join(root, "plugins", "samsung-odin.exe")
	mustWrite(lockedPlugin, "OLD-SAMSUNG")
	mustWrite(filepath.Join(dataRoot, "config", "settings.yaml"), "schema_version: 1\n")
	mustWrite(filepath.Join(extractDir, "OmniForge.exe"), "NEW-EXE")
	mustWrite(filepath.Join(extractDir, "plugins", "samsung-odin.exe"), "NEW-SAMSUNG")

	plan, err := PrepareApplyPlan(root, dataRoot, &StagedUpdate{
		Version:    "1.5.1",
		Tag:        "v1.5.1",
		StagingDir: stagingDir,
		ExtractDir: extractDir,
	}, "1.5.0", 0, true)
	if err != nil {
		t.Fatalf("PrepareApplyPlan failed: %v", err)
	}

	// Hold an open file handle inside plugins/ so Move-Item plugins -> plugins.old fails on Windows!
	fh, err := os.OpenFile(lockedPlugin, os.O_RDWR, 0)
	if err != nil {
		t.Fatalf("open lock file: %v", err)
	}
	defer fh.Close()

	_, scriptErr := runApplyScript(t, plan)
	if scriptErr == nil {
		t.Fatal("expected apply script to fail cleanly when plugin file is locked")
	}

	// Verify old OmniForge.exe & plugins/ remain intact (rolled back cleanly)
	if b, _ := os.ReadFile(filepath.Join(root, "OmniForge.exe")); string(b) != "OLD-EXE" {
		t.Fatalf("expected OLD-EXE restored after locked plugin failure, got %q", string(b))
	}
	st, err := ReadUpdateState(plan.StatePath)
	if err != nil || st == nil || st.Phase != PhaseRolledBack {
		t.Fatalf("expected phase=rolled_back, got %+v err=%v", st, err)
	}
	if !strings.Contains(st.LastError, "杀毒软件") {
		t.Fatalf("expected antivirus hint in LastError, got %q", st.LastError)
	}
}
