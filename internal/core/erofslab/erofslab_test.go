package erofslab

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"omniforge/internal/core/apperr"
	"omniforge/internal/core/fsctx"
)

func TestThreeRouteErofsValidationExperimentWithChineseSpacePaths(t *testing.T) {
	baseDir := filepath.Join(t.TempDir(), "立项实验 测试目录", "EROFS Three Routes")
	toolsDir := filepath.Join(baseDir, "工具仓 自解压")
	sampleImg := filepath.Join(baseDir, "内置测试样本_erofs.img")
	expOutDir := filepath.Join(baseDir, "实验 产物报告")

	lab := New(nil, nil, nil)

	// 1. Generate realistic multi-feature sample EROFS image (with symlinks, Chinese filenames, capabilities, SELinux labels)
	createdImg, err := lab.GenerateSampleErofsImage(context.Background(), sampleImg, toolsDir)
	if err != nil {
		t.Fatalf("GenerateSampleErofsImage failed: %s", apperr.AsError(err).LogSummary())
	}

	// 2. Run the full 3-route validation experiment
	rep, err := lab.RunThreeRouteExperiment(context.Background(), ExperimentRequest{
		SourceImagePath: createdImg,
		OutputDir:       expOutDir,
		ToolsWorkDir:    toolsDir,
		MinGWMkfsBinary: os.Getenv("OMNIFORGE_TEST_MINGW_MKFS"),
	}, nil)
	if err != nil {
		t.Fatalf("RunThreeRouteExperiment failed: %s", apperr.AsError(err).LogSummary())
	}

	if len(rep.Routes) != 3 {
		t.Fatalf("expected 3 routes, got %d", len(rep.Routes))
	}

	for _, rv := range rep.Routes {
		if rv.FilesChecked != 4 || rv.SymlinksTotal != 2 || rv.FsConfigTotal != 10 || rv.SelinuxTotal != 10 {
			t.Errorf("incomplete fixture verification: %+v", rv)
		}
		if !rv.OverallPassed {
			t.Errorf("Route %s FAILED verification!\nBuildErr=%s\nFsckPassed=%v (%s)\nHashes=%v FsCfg=%d/%d SELinux=%d/%d Symlinks=%d/%d\nMismatches=%v",
				rv.Outcome.Route,
				rv.BuildError,
				rv.FsckPassed,
				rv.FsckOutput,
				rv.FileHashesMatched,
				rv.FsConfigMatched, rv.FsConfigTotal,
				rv.SelinuxMatched, rv.SelinuxTotal,
				rv.SymlinksMatched, rv.SymlinksTotal,
				rv.Mismatches,
			)
		}
	}

	if !rep.AllRoutesPassed {
		t.Fatalf("expected AllRoutesPassed=true")
	}

	spools, err := filepath.Glob(filepath.Join(expOutDir, "erofs-mkfs-*"))
	if err != nil || len(spools) != 0 {
		t.Fatalf("go-erofs temporary payload remains after repacking: %v (%v)", spools, err)
	}
	if _, err := os.Stat(rep.MarkdownReportPath); err != nil {
		t.Fatalf("expected Markdown report on disk at %s: %v", rep.MarkdownReportPath, err)
	}
	bundle, err := fsctx.Load(filepath.Join(expOutDir, "baseline.ctx"))
	if err != nil {
		t.Fatal(err)
	}
	daemon := bundle.FsConfig["bin/cust_daemon"]
	if daemon.GID != 2000 || daemon.Mode != 0755 || daemon.Capabilities != 0xc0 ||
		bundle.FileContexts["bin/cust_daemon"] != "u:object_r:vendor_toolbox_exec:s0" ||
		bundle.Symlinks["bin/sh_target"] != "/system/bin/sh" {
		t.Fatalf("source baseline differs from fixture: %+v", bundle)
	}
	if _, err := lab.RunThreeRouteExperiment(context.Background(), ExperimentRequest{SourceImagePath: createdImg, OutputDir: expOutDir}, nil); err == nil {
		t.Fatal("existing report directory was reused")
	}
	after, err := hashFileSHA256(context.Background(), createdImg)
	if err != nil || after != rep.SourceSHA256 {
		t.Fatalf("source image changed: %s %v", after, err)
	}
}
