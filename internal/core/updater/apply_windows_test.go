//go:build windows

package updater

import (
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

func TestInPlaceApplyPreservesDataAndProjects(t *testing.T) {
	// Use a Chinese + space path to verify UTF-8 BOM script + UTF-8 JSON manifest handling.
	root := filepath.Join(t.TempDir(), "桌面 测试", "OmniForge-Program")
	dataRoot := filepath.Join(root, "OmniForge_Data")
	stagingDir := filepath.Join(dataRoot, ".internal", "update_staging")
	extractDir := filepath.Join(stagingDir, "extracted")

	// Seed existing installation + user data/projects/custom plugins
	mustWrite := func(p, content string) {
		t.Helper()
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatalf("mkdir %s: %v", p, err)
		}
		if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
			t.Fatalf("write %s: %v", p, err)
		}
	}

	mustWrite(filepath.Join(root, "OmniForge.exe"), "OLD-EXE-V142")
	mustWrite(filepath.Join(root, "plugins", "samsung-odin.exe"), "OLD-SAMSUNG")
	mustWrite(filepath.Join(root, "plugins", "legacy-removed.exe"), "OLD-PLUGIN")
	mustWrite(filepath.Join(dataRoot, "config", "settings.yaml"), "schema_version: 1\nprojects_dir: keep-me\n")
	mustWrite(filepath.Join(dataRoot, "projects", "我的小米工程", "marker.txt"), "IMPORTANT-PROJECT-DATA")
	mustWrite(filepath.Join(dataRoot, "plugins", "user-custom-plugin.exe"), "USER-CUSTOM-PLUGIN")

	// Seed staged update (only OmniForge.exe + plugins/)
	mustWrite(filepath.Join(extractDir, "OmniForge.exe"), "NEW-EXE-V150")
	mustWrite(filepath.Join(extractDir, "plugins", "samsung-odin.exe"), "NEW-SAMSUNG-V150")
	mustWrite(filepath.Join(extractDir, "plugins", "oppo-ofp.exe"), "NEW-OPPO-V150")

	staged := &StagedUpdate{
		Version:    "1.5.0",
		Tag:        "v1.5.0",
		StagingDir: stagingDir,
		ExtractDir: extractDir,
	}

	plan, err := PrepareApplyPlan(root, dataRoot, staged, 0, true)
	if err != nil {
		t.Fatalf("PrepareApplyPlan failed: %v", err)
	}

	psExe, err := exec.LookPath("powershell.exe")
	if err != nil {
		psExe = `C:\Windows\System32\WindowsPowerShell\v1.0\powershell.exe`
	}
	cmd := exec.Command(psExe, "-NoProfile", "-NonInteractive", "-ExecutionPolicy", "Bypass", "-File", plan.ScriptPath, "-ManifestPath", plan.ManifestPath)
	out, err := cmd.CombinedOutput()
	if err != nil {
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
	assertFile(filepath.Join(root, "OmniForge.exe"), "NEW-EXE-V150")
	assertFile(filepath.Join(root, "plugins", "samsung-odin.exe"), "NEW-SAMSUNG-V150")
	assertFile(filepath.Join(root, "plugins", "oppo-ofp.exe"), "NEW-OPPO-V150")
	if _, err := os.Stat(filepath.Join(root, "plugins", "legacy-removed.exe")); !os.IsNotExist(err) {
		t.Fatalf("expected old bundled plugin to be replaced cleanly")
	}

	// Verify OmniForge_Data (settings, projects, user custom plugins) is 100% untouched!
	assertFile(filepath.Join(dataRoot, "config", "settings.yaml"), "schema_version: 1\nprojects_dir: keep-me\n")
	assertFile(filepath.Join(dataRoot, "projects", "我的小米工程", "marker.txt"), "IMPORTANT-PROJECT-DATA")
	assertFile(filepath.Join(dataRoot, "plugins", "user-custom-plugin.exe"), "USER-CUSTOM-PLUGIN")

	// Verify staging extracted/backup cleaned up while apply.log remains for auditability
	if _, err := os.Stat(extractDir); !os.IsNotExist(err) {
		t.Fatalf("expected extractDir cleaned up after successful apply")
	}
	if _, err := os.Stat(plan.LogPath); err != nil {
		t.Fatalf("expected apply.log to exist: %v", err)
	}
}
