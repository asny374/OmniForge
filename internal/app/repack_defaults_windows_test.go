//go:build windows

package app

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"omniforge/internal/core/apperr"
	"omniforge/internal/core/fsctx"
	"omniforge/internal/core/imgengine"
	"omniforge/internal/core/taskqueue"
)

func TestRepackAutoFillsMissingSELinuxAndFsConfigDefaults(t *testing.T) {
	ctx := context.Background()
	dataRoot := filepath.Join(t.TempDir(), "程序 数据")
	projectRoot := filepath.Join(t.TempDir(), "自选 工程")
	svc, err := NewService(dataRoot)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { svc.Shutdown(ctx) })
	toolsDir := svc.settingsMgr.Get().Paths.ToolsWorkDir

	addUnregisteredNodes := func(t *testing.T, workTree string) {
		t.Helper()
		if err := os.MkdirAll(filepath.Join(workTree, "etc", "extra_dir"), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(workTree, "etc", "extra_dir", "added.prop"), []byte("ro.autofill=ok\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.MkdirAll(filepath.Join(workTree, "bin"), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(workTree, "bin", "added_tool"), []byte("#!/system/bin/sh\necho ok\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	verifyRoundTrip := func(t *testing.T, imagePath string) {
		t.Helper()
		rtDir := t.TempDir()
		rt, err := svc.images.UnpackImage(ctx, imgengine.UnpackRequest{
			ImagePath:    imagePath,
			WorkTreeDir:  filepath.Join(rtDir, "work"),
			ContextDir:   filepath.Join(rtDir, "ctx"),
			ToolsWorkDir: toolsDir,
		}, nil)
		if err != nil {
			t.Fatalf("round-trip unpack failed: %s", apperr.AsError(err).LogSummary())
		}
		if got, err := os.ReadFile(filepath.Join(rt.WorkTreeDir, "etc", "extra_dir", "added.prop")); err != nil || string(got) != "ro.autofill=ok\n" {
			t.Fatalf("round-trip added.prop mismatch: %q err=%v", string(got), err)
		}
		if got, err := os.ReadFile(filepath.Join(rt.WorkTreeDir, "bin", "added_tool")); err != nil || string(got) != "#!/system/bin/sh\necho ok\n" {
			t.Fatalf("round-trip added_tool mismatch: %q err=%v", string(got), err)
		}
		bundle, err := fsctx.Load(rt.ContextDir)
		if err != nil {
			t.Fatalf("fsctx.Load failed: %v", err)
		}
		checks := []struct {
			rel      string
			wantMode uint32
		}{
			{rel: "etc/extra_dir", wantMode: 0o755},
			{rel: "etc/extra_dir/added.prop", wantMode: 0o644},
			{rel: "bin/added_tool", wantMode: 0o755},
		}
		for _, tc := range checks {
			fc, ok := bundle.FsConfig[tc.rel]
			if !ok {
				t.Fatalf("missing fs_config entry after round-trip for %s", tc.rel)
			}
			if fc.UID != 0 || fc.GID != 0 || fc.Mode != tc.wantMode {
				t.Fatalf("unexpected default fs_config for %s: got %d:%d %#o want 0:0 %#o", tc.rel, fc.UID, fc.GID, fc.Mode, tc.wantMode)
			}
			if lbl := bundle.FileContexts[tc.rel]; lbl == "" {
				t.Fatalf("missing default SELinux label after round-trip for %s", tc.rel)
			}
		}
	}

	t.Run("ext4", func(t *testing.T) {
		source := makePartitionTestImage(t)
		unpack := partitionTestTask(t, svc, svc.UnpackPartitionTo(source, projectRoot))
		unpacked, ok := unpack.ResultData.(imgengine.UnpackResult)
		if !ok || unpack.Status != taskqueue.StatusSucceeded {
			t.Fatalf("ext4 unpack failed: %+v", unpack.PublicError)
		}
		addUnregisteredNodes(t, unpacked.WorkTreeDir)

		repack := partitionTestTask(t, svc, svc.RepackExt4(unpacked.WorkTreeDir))
		exported, ok := repack.ResultData.(ext4Export)
		if !ok || repack.Status != taskqueue.StatusSucceeded {
			t.Fatalf("ext4 repack with missing fs_config/SELinux failed: %+v", repack.PublicError)
		}
		verifyRoundTrip(t, exported.ImagePath)
	})

	t.Run("erofs", func(t *testing.T) {
		sample := filepath.Join(t.TempDir(), "sample_erofs.img")
		raw, err := svc.lab.GenerateSampleErofsImage(ctx, sample, toolsDir)
		if err != nil {
			t.Fatalf("GenerateSampleErofsImage failed: %s", apperr.AsError(err).LogSummary())
		}
		unpack := partitionTestTask(t, svc, svc.UnpackPartitionTo(raw, projectRoot))
		unpacked, ok := unpack.ResultData.(imgengine.UnpackResult)
		if !ok || unpack.Status != taskqueue.StatusSucceeded {
			t.Fatalf("erofs unpack failed: %+v", unpack.PublicError)
		}
		addUnregisteredNodes(t, unpacked.WorkTreeDir)

		repack := partitionTestTask(t, svc, svc.RepackErofs(unpacked.WorkTreeDir))
		exported, ok := repack.ResultData.(erofsExport)
		if !ok || repack.Status != taskqueue.StatusSucceeded {
			t.Fatalf("erofs repack with missing fs_config/SELinux failed: %+v", repack.PublicError)
		}
		verifyRoundTrip(t, exported.Outcome.ImagePath)
	})
}
