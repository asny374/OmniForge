//go:build windows

package app

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"omniforge/internal/core/imgengine"
	"omniforge/internal/core/taskqueue"
)

func TestBatch69UserSchemeImportAndEndToEndPipelineRun(t *testing.T) {
	root := t.TempDir()
	dataRoot := filepath.Join(root, "程序 数据")
	outputRoot := filepath.Join(root, "方案 输出")

	svc, err := NewService(dataRoot)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { svc.Shutdown(context.Background()) })

	// 1. Write a real user-authored YAML scheme file under a Chinese+space path and import it.
	schemeYAML := `schema_version: 1
meta:
  name: "用户自建单分区端到端方案"
  author: "OmniForge Tester"
  description: "自动解包 Sparse ext4 -> 修改 build.prop -> 条件命令 -> 回打包 -> 解回校验 -> 模板导出"
  version: "1.0.0"
applies_to:
  package_features: ["*.img"]
  models: ["polaris"]
  version_range: "V12.*"
pipeline:
  - step: unpack_image
  - step: extract_context
  - step: edit_prop
    params:
      file: build.prop
      set:
        ro.test: "${model}-${version}"
        ro.omniforge.scheme: "passed"
  - step: run_command
    when:
      var: model
      equals: polaris
    params:
      cmd: cmd.exe
      args: ["/c", "echo", "scheme-ok-${model}"]
  - step: run_command
    when:
      var: model
      equals: never_match_model
    params:
      cmd: nonexistent_tool_never_called.exe
  - step: repack_image
  - step: verify_by_reunpack
  - step: export
    params:
      name_template: "${model}_${version}_patched"
`
	schemeFile := filepath.Join(root, "用户 方案", "自建 端到端方案.yaml")
	if err := os.MkdirAll(filepath.Dir(schemeFile), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(schemeFile, []byte(schemeYAML), 0644); err != nil {
		t.Fatal(err)
	}

	imported := svc.ImportSchemeFile(schemeFile)
	if !imported.OK {
		t.Fatalf("ImportSchemeFile failed: %+v", imported.Error)
	}

	// 2. Verify unconfirmed run_command scheme is blocked before execution (BUG-002).
	sparseImg := makePartitionTestImage(t)
	blocked := svc.RunSchemePipeline(SchemeRunRequest{
		SchemeID:    imported.Data.ID,
		PackagePath: sparseImg,
		Model:       "polaris",
		Version:     "V12.5.1.0",
		OutputRoot:  outputRoot,
	})
	if blocked.OK || blocked.Error == nil {
		t.Fatalf("expected unconfirmed run_command scheme to be blocked, got: %+v", blocked)
	}

	// 3. Run the imported user scheme with explicit confirmation against a real Android Sparse ext4 image.
	runTask := waitImageTestTask(t, svc, svc.RunSchemePipeline(SchemeRunRequest{
		SchemeID:              imported.Data.ID,
		PackagePath:           sparseImg,
		Model:                 "polaris",
		Version:               "V12.5.1.0",
		OutputRoot:            outputRoot,
		ConfirmRunCommand:     true,
		ApprovedCommandHashes: inspectApprovedCmdHashes(t, svc, imported.Data.ID, ""),
	}))
	if runTask.Status != taskqueue.StatusSucceeded {
		t.Fatalf("RunSchemePipeline failed: %+v", runTask.PublicError)
	}
	exp := runTask.ResultData.(SchemeRunExport)
	if !exp.Passed || exp.SucceededCount != 7 || exp.SkippedCount != 1 || exp.FailedCount != 0 {
		t.Fatalf("unexpected scheme run counts: %+v", exp.RunReport)
	}
	if _, err := os.Stat(exp.ReportPath); err != nil {
		t.Fatalf("missing scheme JSON report: %v", err)
	}
	mdBytes, err := os.ReadFile(exp.MarkdownPath)
	if err != nil || !strings.Contains(string(mdBytes), "用户自建单分区端到端方案") {
		t.Fatalf("unexpected scheme Markdown report: %q err=%v", string(mdBytes), err)
	}

	// 3. Verify the exported templated image genuinely contains the modified build.prop!
	exportedImg := filepath.Join(exp.OutputDir, "export", "polaris_V12.5.1.0_patched.img")
	if _, err := os.Stat(exportedImg); err != nil {
		t.Fatalf("templated exported image missing (%s): %v", exportedImg, err)
	}
	verifyDir := filepath.Join(root, "独立 核验")
	unpackRes, err := svc.images.UnpackImage(context.Background(), imgengine.UnpackRequest{
		ImagePath:    exportedImg,
		WorkTreeDir:  filepath.Join(verifyDir, "tree"),
		ContextDir:   filepath.Join(verifyDir, "ctx"),
		ToolsWorkDir: svc.settingsMgr.Get().Paths.ToolsWorkDir,
		TempDir:      filepath.Join(verifyDir, "tmp"),
	}, nil)
	if err != nil {
		t.Fatalf("independent unpack of exported image failed: %v", err)
	}
	propBytes, err := os.ReadFile(filepath.Join(unpackRes.WorkTreeDir, "build.prop"))
	if err != nil {
		t.Fatal(err)
	}
	propText := string(propBytes)
	if !strings.Contains(propText, "ro.test=polaris-V12.5.1.0") || !strings.Contains(propText, "ro.omniforge.scheme=passed") {
		t.Fatalf("exported build.prop missing scheme edits: %q", propText)
	}

	// 4. Verify workspace storage tracks 方案执行-* and FactoryReset cleans both output & scheme-reports/.
	storage := svc.ListWorkspaceStorage()
	if !storage.OK || storage.Data.ItemCount < 1 {
		t.Fatalf("scheme run output missing from workspace storage: %+v", storage)
	}
	reset := svc.FactoryReset(factoryResetConfirmation)
	if !reset.OK {
		t.Fatalf("FactoryReset failed: %+v", reset.Error)
	}
	for _, gone := range []string{exp.OutputDir, filepath.Join(dataRoot, schemeReportsDir)} {
		if _, err := os.Stat(gone); !os.IsNotExist(err) {
			t.Fatalf("FactoryReset did not remove %s (err=%v)", gone, err)
		}
	}
}
