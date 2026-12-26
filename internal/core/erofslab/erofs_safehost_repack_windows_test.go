//go:build windows

package erofslab

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	erofs "github.com/erofs/go-erofs"

	"omniforge/internal/core/applog"
	"omniforge/internal/core/executil"
	"omniforge/internal/core/imgengine"
	"omniforge/internal/core/toolset"
)

// TestErofsSafeHostUnpackAndRepackProject verifies that an EROFS image containing Windows-hostile
// filenames (reserved CON, illegal ':', case-only siblings, and escaped subdirectory) unpacks
// safely via HostPathMap and round-trips through RepackProject and RouteGoErofsPlain cleanly.
func TestErofsSafeHostUnpackAndRepackProject(t *testing.T) {
	tmp := t.TempDir()
	srcImg := filepath.Join(tmp, "hostile.erofs.img")
	f, err := os.Create(srcImg)
	if err != nil {
		t.Fatal(err)
	}
	w := erofs.Create(f, erofs.WithBlockSize(4096), erofs.WithBuildTime(1730000000, 0), erofs.WithTempDir(tmp))
	for _, dir := range []string{"/", "/etc", "/etc/CON", "/lib"} {
		if err := w.Mkdir(dir, 0o755); err != nil {
			t.Fatalf("mkdir %s: %v", dir, err)
		}
		_ = w.Setxattr(dir, "security.selinux", "u:object_r:system_file:s0\x00")
	}
	files := map[string]string{
		"/etc/CON/cfg.txt":  "reserved-dir-content\n",
		"/etc/foo:bar.conf": "colon-filename-content\n",
		"/lib/Test.so":      "UPPERCASE-LIB\n",
		"/lib/test.so":      "lowercase-lib\n",
	}
	for p, body := range files {
		ef, err := w.Create(p)
		if err != nil {
			t.Fatalf("create %s: %v", p, err)
		}
		if _, err := ef.Write([]byte(body)); err != nil {
			t.Fatalf("write %s: %v", p, err)
		}
		if err := ef.Close(); err != nil {
			t.Fatalf("close %s: %v", p, err)
		}
		_ = w.Chmod(p, 0o644)
		_ = w.Setxattr(p, "security.selinux", "u:object_r:system_file:s0\x00")
	}
	if err := w.Close(); err != nil {
		t.Fatalf("close erofs: %v", err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}

	logger, err := applog.New(applog.Config{LogDir: filepath.Join(tmp, "logs")})
	if err != nil {
		t.Fatal(err)
	}
	defer logger.Close()
	tools := toolset.NewManager(logger)
	runner := executil.NewRunner(logger)
	eng := imgengine.New(logger, tools, runner)
	lab := New(logger, tools, runner)
	toolsDir := filepath.Join(tmp, "tools")

	workTree := filepath.Join(tmp, "work", "hostile")
	ctxDir := filepath.Join(tmp, "work", "hostile.ctx")
	ctx := context.Background()

	unpacked, err := eng.UnpackImage(ctx, imgengine.UnpackRequest{
		ImagePath:    srcImg,
		WorkTreeDir:  workTree,
		ContextDir:   ctxDir,
		ToolsWorkDir: toolsDir,
		TempDir:      tmp,
	}, nil)
	if err != nil {
		t.Fatalf("UnpackImage failed: %v", err)
	}
	if unpacked.FileCount != len(files) {
		t.Fatalf("unpacked FileCount = %d, want %d", unpacked.FileCount, len(files))
	}

	// 1. RepackProject (RouteTarStream + fsck + full readback comparison) must succeed.
	repackOut := filepath.Join(tmp, "repacked_project.img")
	rep, err := lab.RepackProject(ctx, ProjectRequest{
		WorkTreeDir:     workTree,
		ContextDir:      ctxDir,
		OutputImagePath: repackOut,
		ToolsWorkDir:    toolsDir,
	}, nil)
	if err != nil {
		t.Fatalf("RepackProject failed on Windows-escaped EROFS: %v", err)
	}
	if !rep.OverallPassed || !rep.FileHashesMatched || rep.FilesChecked != len(files) {
		t.Fatalf("RepackProject verification unexpected: %+v", rep)
	}

	// 2. RouteGoErofsPlain must also restore original POSIX names (not __of_ escaped host names).
	plainOut := filepath.Join(tmp, "repacked_plain.img")
	if _, err := lab.Repack(ctx, RepackRequest{
		Route:           RouteGoErofsPlain,
		WorkTreeDir:     workTree,
		ContextDir:      ctxDir,
		OutputImagePath: plainOut,
		ToolsWorkDir:    toolsDir,
	}); err != nil {
		t.Fatalf("RouteGoErofsPlain failed on Windows-escaped EROFS: %v", err)
	}
	pf, err := os.Open(plainOut)
	if err != nil {
		t.Fatal(err)
	}
	defer pf.Close()
	efs, err := erofs.EroFS(pf)
	if err != nil {
		t.Fatal(err)
	}
	for p := range files {
		rel := p[1:]
		if _, err := efs.Open(rel); err != nil {
			t.Fatalf("expected original POSIX path %q in plain repacked EROFS, got err: %v", rel, err)
		}
	}
}
