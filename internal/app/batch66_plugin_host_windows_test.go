//go:build windows

package app

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"testing"

	"omniforge/internal/core/apperr"
	"omniforge/internal/core/pluginhost"
	"omniforge/internal/core/taskqueue"
)

const appMockPluginSource = `package main

import (
	"bufio"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

func emit(v any) {
	b, _ := json.Marshal(v)
	fmt.Println(string(b))
}

func main() {
	exe, _ := os.Executable()
	if strings.Contains(strings.ToLower(filepath.Base(exe)), "badproto") {
		emit(map[string]any{"type": "manifest", "protocol_version": 2, "name": "BadProto", "version": "2.0"})
		return
	}
	emit(map[string]any{
		"type":             "manifest",
		"protocol_version": 1,
		"name":             "Demo Unpacker",
		"version":          "1.0.0",
		"format_features":  []string{"*.demo"},
		"supported_tasks":  []string{"unpack"},
	})
	if os.Getenv("OMNIFORGE_PLUGIN_MODE") == "manifest" {
		return
	}
	sc := bufio.NewScanner(os.Stdin)
	if !sc.Scan() {
		return
	}
	var task struct {
		InputPath string ` + "`json:\"input_path\"`" + `
		OutputDir string ` + "`json:\"output_dir\"`" + `
	}
	_ = json.Unmarshal(sc.Bytes(), &task)
	emit(map[string]any{"type": "progress", "percent": 50, "message": "处理中"})
	data, _ := os.ReadFile(task.InputPath)
	outFile := filepath.Join(task.OutputDir, "out.bin")
	_ = os.WriteFile(outFile, data, 0644)
	emit(map[string]any{"type": "result", "artifacts": []string{outFile}, "summary": "done"})
}
`

func TestBatch66PluginHostDiscoverRunStorageAndFactoryReset(t *testing.T) {
	root := t.TempDir()
	dataRoot := filepath.Join(root, "程序 数据")
	outputRoot := filepath.Join(root, "插件 输出目录")

	svc, err := NewService(dataRoot)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { svc.Shutdown(context.Background()) })

	// Compile standalone mock plugin executables into <dataRoot>/plugins/.
	srcDir := filepath.Join(root, "plgsrc")
	if err := os.MkdirAll(srcDir, 0755); err != nil {
		t.Fatal(err)
	}
	srcFile := filepath.Join(srcDir, "main.go")
	if err := os.WriteFile(srcFile, []byte(appMockPluginSource), 0644); err != nil {
		t.Fatal(err)
	}
	pluginsDir := filepath.Join(dataRoot, "plugins")
	goodBin := filepath.Join(pluginsDir, "示例 解包插件.exe")
	badProtoBin := filepath.Join(pluginsDir, "badproto.exe")

	goBin := filepath.Join(runtime.GOROOT(), "bin", "go.exe")
	cmd := exec.Command(goBin, "build", "-o", goodBin, srcFile)
	cmd.Dir = srcDir
	cmd.Env = append(os.Environ(), "CGO_ENABLED=0")
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("compile mock plugin failed: %v\n%s", err, string(out))
	}
	rawBin, err := os.ReadFile(goodBin)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(badProtoBin, rawBin, 0755); err != nil {
		t.Fatal(err)
	}

	// 1. ListPlugins discovers both ready & protocol_mismatch plugins.
	listed := svc.ListPlugins()
	if !listed.OK || len(listed.Data.Plugins) != 2 {
		t.Fatalf("ListPlugins unexpected: %+v", listed)
	}
	var readyID, badID string
	for _, p := range listed.Data.Plugins {
		if p.Status == pluginhost.StatusReady {
			readyID = p.ID
		} else if p.Status == pluginhost.StatusProtocolMismatch {
			badID = p.ID
		}
	}
	if readyID == "" || badID == "" {
		t.Fatalf("expected 1 ready + 1 protocol_mismatch plugin, got %+v", listed.Data.Plugins)
	}

	// 2. Running protocol_mismatch plugin is blocked immediately with OF-6002.
	inputFile := filepath.Join(root, "测试 输入", "sample.demo")
	if err := os.MkdirAll(filepath.Dir(inputFile), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(inputFile, []byte("demo-content-123"), 0644); err != nil {
		t.Fatal(err)
	}
	badRun := svc.RunPluginTask(PluginRunRequest{
		PluginID:  badID,
		TaskType:  "unpack",
		InputPath: inputFile,
	})
	if badRun.OK || badRun.Error == nil || badRun.Error.Code != apperr.CodePluginProtocolMismatch {
		t.Fatalf("expected OF-6002 for badproto plugin, got %+v", badRun)
	}

	// 3. Running ready plugin succeeds, creates artifact, saves JSON report, and registers workspace storage.
	runTask := waitImageTestTask(t, svc, svc.RunPluginTask(PluginRunRequest{
		PluginID:   readyID,
		TaskType:   "unpack",
		InputPath:  inputFile,
		OutputRoot: outputRoot,
		TimeoutSec: 15,
	}))
	if runTask.Status != taskqueue.StatusSucceeded {
		t.Fatalf("RunPluginTask failed: %+v", runTask.PublicError)
	}
	exp := runTask.ResultData.(PluginRunExport)
	if len(exp.Result.Artifacts) != 1 {
		t.Fatalf("expected 1 artifact, got %+v", exp.Result)
	}
	if _, err := os.Stat(exp.Result.Artifacts[0]); err != nil {
		t.Fatalf("missing artifact: %v", err)
	}
	if _, err := os.Stat(exp.ReportPath); err != nil {
		t.Fatalf("missing plugin JSON report: %v", err)
	}
	storage := svc.ListWorkspaceStorage()
	if !storage.OK || storage.Data.ItemCount < 1 {
		t.Fatalf("plugin output missing from workspace storage: %+v", storage)
	}

	// 4. FactoryReset cleans plugin-reports/ and 插件产物-* output dir cleanly.
	reset := svc.FactoryReset(factoryResetConfirmation)
	if !reset.OK {
		t.Fatalf("FactoryReset failed: %+v", reset.Error)
	}
	for _, gone := range []string{exp.OutputDir, filepath.Join(dataRoot, pluginReportsDir)} {
		if _, err := os.Stat(gone); !os.IsNotExist(err) {
			t.Fatalf("FactoryReset did not remove %s (err=%v)", gone, err)
		}
	}
}
