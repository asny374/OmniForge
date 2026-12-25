package app

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"omniforge/internal/core/applog"
	"omniforge/internal/core/settings"
	"omniforge/internal/core/taskqueue"
)

func TestFactoryResetClearsOwnedProjectsAndRestoresDefaults(t *testing.T) {
	dataRoot := filepath.Join(t.TempDir(), "程序 数据")
	external := filepath.Join(t.TempDir(), "外部 工程")
	otherDefault := filepath.Join(t.TempDir(), "旧自选目录")
	svc, err := NewService(dataRoot)
	if err != nil {
		t.Fatal(err)
	}
	defer svc.Shutdown(context.Background())

	cfg := svc.settingsMgr.Get()
	cfg.Paths.ProjectsDir = external
	cfg.Appearance.ThemeMode = settings.ThemeDark
	if result := svc.UpdateSettings(cfg); !result.OK {
		t.Fatalf("update settings failed: %+v", result.Error)
	}
	project, err := svc.newPartitionProject(external)
	if err != nil {
		t.Fatal(err)
	}
	writeFactoryFixture(t, filepath.Join(project.WorkTree, "build.prop"), "ro.test=original")
	if err := project.register(); err != nil {
		t.Fatal(err)
	}

	legacy := filepath.Join(dataRoot, "projects", "分区解包-1234")
	writeFactoryFixture(t, filepath.Join(legacy, "work", "分区内容.ctx", "context.yaml"), "schema_version: 1")
	interrupted := filepath.Join(dataRoot, "projects", "ext4-opcust-2345")
	for _, dir := range []string{"opcust", "opcust.ctx"} {
		if err := os.MkdirAll(filepath.Join(interrupted, "work", dir), 0755); err != nil {
			t.Fatal(err)
		}
	}
	registered := filepath.Join(otherDefault, "super-重组-1234")
	writeFactoryFixture(t, filepath.Join(registered, "super.img"), "repacked image")
	if err := svc.recordProjectOutput(registered); err != nil {
		t.Fatal(err)
	}
	extraConfig := filepath.Join(dataRoot, "config", "overrides.yaml")
	imported := filepath.Join(dataRoot, "schemes", "third-party.yaml")
	builtin := filepath.Join(dataRoot, builtinSchemePath)
	writeFactoryFixture(t, extraConfig, "custom: true")
	writeFactoryFixture(t, imported, "custom: true")
	writeFactoryFixture(t, builtin, "schema_version: 1\noverrides:\n  layer_name: 自定义方案\n")
	source := filepath.Join(external, "source.img")
	unrelated := filepath.Join(external, "分区解包-1111", "user-notes.txt")
	writeFactoryFixture(t, source, "source image")
	writeFactoryFixture(t, unrelated, "user file")

	if result := svc.FactoryReset(""); result.OK {
		t.Fatal("unconfirmed factory reset succeeded")
	}
	if name := svc.GetBootstrapState().Data.BuiltinScheme.LayerName; name != "自定义方案" {
		t.Fatalf("modified scheme was not active: %q", name)
	}

	ready := make(chan struct{})
	taskID, err := svc.queue.Submit("test", "test active task", func(ctx context.Context, _ taskqueue.Reporter) (any, error) {
		close(ready)
		<-ctx.Done()
		return nil, ctx.Err()
	})
	if err != nil {
		t.Fatal(err)
	}
	select {
	case <-ready:
	case <-time.After(5 * time.Second):
		t.Fatal("task did not start")
	}
	if result := svc.FactoryReset(factoryResetConfirmation); result.OK {
		t.Fatal("factory reset succeeded during an active task")
	}
	if err := svc.queue.Cancel(taskID); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(5 * time.Second)
	for {
		task, _ := svc.queue.Get(taskID)
		if task.Status == taskqueue.StatusCancelled {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("task was not cancelled: %+v", task)
		}
		time.Sleep(10 * time.Millisecond)
	}
	for _, path := range []string{project.Dir, legacy, interrupted, registered, extraConfig, imported} {
		if _, err := os.Stat(path); err != nil {
			t.Fatal(err)
		}
	}

	result := svc.FactoryReset(factoryResetConfirmation)
	if !result.OK {
		t.Fatalf("factory reset failed: %+v", result.Error)
	}
	if result.Data.Settings.Appearance.ThemeMode != settings.ThemeSystem ||
		pathIdentity(result.Data.Settings.Paths.ProjectsDir) != pathIdentity(filepath.Join(dataRoot, "projects")) ||
		result.Data.BuiltinScheme.LayerName != "小米线刷包通用" || len(result.Data.Tasks) != 0 {
		t.Fatalf("defaults were not restored: %+v", result.Data)
	}
	for _, path := range []string{project.Dir, project.StateDir, legacy, interrupted, registered, extraConfig, imported} {
		if _, err := os.Lstat(path); !os.IsNotExist(err) {
			t.Fatalf("reset did not delete %s: %v", path, err)
		}
	}
	for path, want := range map[string]string{builtin: string(builtinSchemeYAML), source: "source image", unrelated: "user file"} {
		if got, err := os.ReadFile(path); err != nil || string(got) != want {
			t.Fatalf("unexpected contents for %s: %q, %v", path, got, err)
		}
	}
	mgr, err := settings.LoadOrCreate(result.Data.ConfigPath, dataRoot)
	if err != nil || mgr.Get().Appearance.ThemeMode != settings.ThemeSystem {
		t.Fatalf("factory settings did not persist: %v", err)
	}
	if retry := svc.FactoryReset(factoryResetConfirmation); !retry.OK {
		t.Fatalf("second reset failed: %+v", retry.Error)
	}
}

func writeFactoryFixture(t *testing.T, path, contents string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(contents), 0644); err != nil {
		t.Fatal(err)
	}
}

func TestFactoryResetWipesDataRootClutterAndResetsLogs(t *testing.T) {
	dataRoot := filepath.Join(t.TempDir(), "OmniForge_Data")
	extProjects := filepath.Join(t.TempDir(), "外部 工程根目录")
	extLogs := filepath.Join(t.TempDir(), "外部 日志目录")

	svc, err := NewService(dataRoot)
	if err != nil {
		t.Fatal(err)
	}
	defer svc.Shutdown(context.Background())

	// Write pre-reset logs in default logs/ dir (including a simulated rotated file).
	svc.logger.Info("pretest", "重置前默认日志条目", "should-be-wiped")
	oldRotated := filepath.Join(dataRoot, "logs", "omniforge-2026-01-01.001.log")
	writeFactoryFixture(t, oldRotated, "old rotated log\n")

	// Switch ProjectsDir and LogDir to external folders before reset.
	cfg := svc.settingsMgr.Get()
	cfg.Paths.ProjectsDir = extProjects
	cfg.Logging.LogDir = extLogs
	if res := svc.UpdateSettings(cfg); !res.OK {
		t.Fatalf("UpdateSettings failed: %+v", res.Error)
	}
	svc.logger.Info("pretest", "重置前外部日志条目", "external-log")

	// Create diverse clutter inside dataRoot that FactoryReset must wipe completely:
	unregisteredProj := filepath.Join(dataRoot, "projects", "任意旧工程文件夹", "payload.bin")
	legacyWebView := filepath.Join(dataRoot, "webview2", "Cache", "data.bin")
	legacyTools := filepath.Join(dataRoot, "tools_runtime", "tmp.bin")
	strayReport := filepath.Join(dataRoot, "custom-reports", "r.json")
	strayTmp := filepath.Join(dataRoot, ".avb-crash-1234.tmp")
	strayRandom := filepath.Join(dataRoot, "stray-cache", "foo.txt")
	internalExtra := filepath.Join(dataRoot, internalDataDir, "extra-cache", "bar.bin")
	emptyAVBDir := filepath.Join(dataRoot, avbKeyDir)
	for _, p := range []string{unregisteredProj, legacyWebView, legacyTools, strayReport, strayTmp, strayRandom, internalExtra} {
		writeFactoryFixture(t, p, "clutter")
	}
	if err := os.MkdirAll(emptyAVBDir, 0o700); err != nil {
		t.Fatal(err)
	}

	// Create preserved items: .internal/webview2, plugins/, and unrelated external files.
	preservedWV := filepath.Join(dataRoot, internalDataDir, "webview2", "lockfile")
	preservedPlugin := filepath.Join(dataRoot, "plugins", "vendor-demo", "plugin.exe")
	extSmartWS := filepath.Join(extProjects, "小米线刷包_dada_20261222-120000", workspaceGuideFile)
	extBootRepack := filepath.Join(extProjects, "Boot回打包_boot_20261222-120000", "boot-repacked.img")
	extUnrelated := filepath.Join(extProjects, "my-source-rom.tgz")
	writeFactoryFixture(t, preservedWV, "wv-lock")
	writeFactoryFixture(t, preservedPlugin, "plugin-bin")
	writeFactoryFixture(t, extSmartWS, "guide")
	writeFactoryFixture(t, extBootRepack, "boot-img")
	writeFactoryFixture(t, extUnrelated, "keep-me")

	res := svc.FactoryReset(factoryResetConfirmation)
	if !res.OK {
		t.Fatalf("FactoryReset failed: %+v", res.Error)
	}

	// Verify all dataRoot clutter and recognized external workspaces are deleted.
	for _, gone := range []string{
		filepath.Dir(unregisteredProj),
		filepath.Join(dataRoot, "webview2"),
		filepath.Join(dataRoot, "tools_runtime"),
		filepath.Join(dataRoot, "custom-reports"),
		strayTmp,
		filepath.Join(dataRoot, "stray-cache"),
		filepath.Join(dataRoot, internalDataDir, "extra-cache"),
		emptyAVBDir,
		oldRotated,
		filepath.Dir(extSmartWS),
		filepath.Dir(extBootRepack),
	} {
		if _, err := os.Lstat(gone); !os.IsNotExist(err) {
			t.Fatalf("expected %s to be deleted by FactoryReset, stat err=%v", gone, err)
		}
	}

	// Verify projects/ exists and is completely empty.
	projEntries, err := os.ReadDir(filepath.Join(dataRoot, "projects"))
	if err != nil || len(projEntries) != 0 {
		t.Fatalf("expected clean empty projects/ dir, got entries=%v err=%v", projEntries, err)
	}

	// Verify preserved items and rebuilt guide/builtin scheme exist.
	for _, kept := range []string{
		preservedWV,
		preservedPlugin,
		extUnrelated,
		filepath.Join(dataRoot, workspaceGuideFile),
		filepath.Join(dataRoot, builtinSchemePath),
		filepath.Join(dataRoot, "config", "settings.yaml"),
	} {
		if _, err := os.Stat(kept); err != nil {
			t.Fatalf("expected %s to be preserved/restored, err=%v", kept, err)
		}
	}

	// Verify logs switched back to <dataRoot>/logs, old .log files were wiped,
	// and only the single post-reset entry exists in both ring buffer and disk log!
	if gotLogDir := svc.logger.LogDir(); pathIdentity(gotLogDir) != pathIdentity(filepath.Join(dataRoot, "logs")) {
		t.Fatalf("expected logger switched back to default logs dir, got %s", gotLogDir)
	}
	ringEntries, err := svc.logger.Query(applog.Filter{MinLevel: applog.LevelDebug})
	if err != nil {
		t.Fatalf("Query logs after reset failed: %v", err)
	}
	if len(ringEntries) != 1 || ringEntries[0].Message != "已恢复出厂设置" {
		t.Fatalf("expected exactly 1 post-reset ring entry, got %+v", ringEntries)
	}
	logFiles := svc.logger.RecentLogFiles()
	if len(logFiles) != 1 {
		t.Fatalf("expected exactly 1 fresh log file after FactoryReset, got %v", logFiles)
	}
	rawLog, err := os.ReadFile(logFiles[0])
	if err != nil {
		t.Fatal(err)
	}
	logText := string(rawLog)
	if !strings.Contains(logText, "已恢复出厂设置") ||
		strings.Contains(logText, "重置前默认日志条目") ||
		strings.Contains(logText, "已恢复全局默认设置") {
		t.Fatalf("fresh log file should contain ONLY post-reset entry, got: %q", logText)
	}
}
