package app

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"omniforge/internal/core/apperr"
	"omniforge/internal/core/cygsymlink"
	"omniforge/internal/core/fsctx"
	"omniforge/internal/core/imgengine"
	"omniforge/internal/core/precheck"
	"omniforge/internal/core/sparse"
	"omniforge/internal/core/taskqueue"
)

func TestErofsProjectRepackEditedSparse(t *testing.T) {
	ctx := context.Background()
	dataRoot := filepath.Join(t.TempDir(), "程序 数据")
	projectRoot := filepath.Join(t.TempDir(), "自选 工程")
	images := filepath.Join(t.TempDir(), "样本 镜像")
	svc, err := NewService(dataRoot)
	if err != nil {
		t.Fatal(err)
	}
	defer svc.Shutdown(ctx)
	toolsDir := svc.settingsMgr.Get().Paths.ToolsWorkDir
	raw, err := svc.lab.GenerateSampleErofsImage(ctx, filepath.Join(images, "原始.raw"), toolsDir)
	if err != nil {
		t.Fatal(apperr.AsError(err).LogSummary())
	}
	source := filepath.Join(images, "opcust.img")
	if err := sparse.SparseFromFile(ctx, raw, source, 4096, nil); err != nil {
		t.Fatal(err)
	}
	original, err := os.ReadFile(source)
	if err != nil {
		t.Fatal(err)
	}
	unpack := partitionTestTask(t, svc, svc.UnpackPartitionTo(source, projectRoot))
	unpacked, ok := unpack.ResultData.(imgengine.UnpackResult)
	if !ok || unpack.Status != taskqueue.StatusSucceeded || !unpacked.WasSparse {
		t.Fatalf("unpack failed: %+v", unpack.PublicError)
	}
	work := unpacked.WorkTreeDir
	project := filepath.Dir(filepath.Dir(work))
	edits := map[string]string{"etc/prop.default": "ro.edited=yes\n", "etc/added.prop": "ro.added=yes\n"}
	for rel, contents := range edits {
		if err := os.WriteFile(filepath.Join(work, filepath.FromSlash(rel)), []byte(contents), 0644); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Remove(filepath.Join(work, "etc", "build.prop")); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(work, "bin", "sh_target")
	linkContents, err := os.ReadFile(link)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(link); err != nil {
		t.Fatal(err)
	}
	// A copied Cygwin cookie can lose the System attribute.
	if err := os.WriteFile(link, linkContents, 0644); err != nil {
		t.Fatal(err)
	}
	linkBefore, err := os.Stat(link)
	if err != nil {
		t.Fatal(err)
	}

	blocked := partitionTestTask(t, svc, svc.RepackErofs(work))
	if blocked.Status != taskqueue.StatusFailed || blocked.PublicError == nil ||
		blocked.PublicError.Code != apperr.CodePrecheckBlocked || blocked.PublicError.RuleID != precheck.RuleP2 {
		t.Fatalf("expected OF-4001/P2, got %+v", blocked)
	}
	if _, err := os.Stat(filepath.Join(project, "out")); !os.IsNotExist(err) {
		t.Fatalf("a blocked project created an output directory: %v", err)
	}
	fixes := svc.ApplyPartitionPrecheckFixes(work, true, true, false)
	if !fixes.OK || !fixes.Data.Report.Passed || fixes.Data.AppliedP2 != 1 || fixes.Data.AppliedP3 != 1 {
		t.Fatalf("could not apply confirmed context: %+v", fixes)
	}
	built := partitionTestTask(t, svc, svc.RepackErofs(work))
	export, ok := built.ResultData.(erofsExport)
	if !ok || built.Status != taskqueue.StatusSucceeded {
		t.Fatalf("repack failed: %+v", built.PublicError)
	}
	if !export.OverallPassed || !export.Sparse || export.FilesChecked != 5 ||
		export.SymlinksMatched != 1 || export.SelinuxMatched != 10 ||
		unpacked.DetectedOption != "lz4hc" || export.Outcome.Compressor != unpacked.DetectedOption {
		t.Fatalf("unexpected verification: %+v", export)
	}
	if filepath.Dir(export.OutputDir) != filepath.Join(project, "out") ||
		!strings.HasPrefix(pathIdentity(export.ReportDir), pathIdentity(filepath.Dir(unpacked.ContextDir))+string(filepath.Separator)) {
		t.Fatalf("outputs went to the wrong directories: %+v", export)
	}
	report, err := os.ReadFile(export.ReportPath)
	if err != nil {
		t.Fatal(err)
	}
	var saved erofsExport
	if err := json.Unmarshal(report, &saved); err != nil {
		t.Fatal(err)
	}
	if !saved.FsckPassed || !saved.Precheck.Passed || saved.Outcome.ImageSHA256 != export.Outcome.ImageSHA256 {
		t.Fatalf("incomplete verification report: %+v", saved)
	}

	roundtrip := t.TempDir()
	checked, err := svc.images.UnpackImage(ctx, imgengine.UnpackRequest{
		ImagePath: export.Outcome.ImagePath, WorkTreeDir: filepath.Join(roundtrip, "work"),
		ContextDir: filepath.Join(roundtrip, "ctx"), ToolsWorkDir: toolsDir,
	}, nil)
	if err != nil {
		t.Fatal(apperr.AsError(err).LogSummary())
	}
	for rel, want := range edits {
		data, err := os.ReadFile(filepath.Join(checked.WorkTreeDir, filepath.FromSlash(rel)))
		if err != nil || string(data) != want {
			t.Fatalf("wrong round-trip data for %s: %q, %v", rel, data, err)
		}
	}
	if _, err := os.Lstat(filepath.Join(checked.WorkTreeDir, "etc", "build.prop")); !os.IsNotExist(err) {
		t.Fatalf("removed link was restored: %v", err)
	}
	bundle, err := fsctx.Load(checked.ContextDir)
	if err != nil {
		t.Fatal(err)
	}
	if bundle.FsConfig["bin/cust_daemon"].Capabilities != 0xc0 || bundle.Symlinks["bin/sh_target"] != "/system/bin/sh" {
		t.Fatalf("capabilities or symlink missing: %+v", bundle)
	}
	linkAfter, err := os.Stat(link)
	if err != nil || !os.SameFile(linkBefore, linkAfter) {
		t.Fatalf("worktree link was replaced: %v", err)
	}
	target, isLink, err := cygsymlink.Read(link)
	if err != nil || !isLink || target != "/system/bin/sh" {
		t.Fatalf("worktree link changed: %q, %v", target, err)
	}
	after, err := os.ReadFile(source)
	if err != nil || sha256.Sum256(original) != sha256.Sum256(after) {
		t.Fatalf("source image changed: %v", err)
	}

	rawUnpack := partitionTestTask(t, svc, svc.UnpackPartitionTo(raw, projectRoot))
	rawProject, ok := rawUnpack.ResultData.(imgengine.UnpackResult)
	if !ok || rawUnpack.Status != taskqueue.StatusSucceeded || rawProject.WasSparse {
		t.Fatalf("Raw EROFS unpack failed: %+v", rawUnpack.PublicError)
	}
	rawRepack := partitionTestTask(t, svc, svc.RepackErofs(rawProject.WorkTreeDir))
	rawResult, ok := rawRepack.ResultData.(erofsExport)
	if !ok || rawRepack.Status != taskqueue.StatusSucceeded || rawResult.Sparse || !rawResult.OverallPassed {
		t.Fatalf("Raw EROFS repack failed: %+v", rawRepack.PublicError)
	}
}
