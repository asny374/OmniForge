package app

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"omniforge/internal/core/erofslab"
	"omniforge/internal/core/taskqueue"
)

func TestFactorySuperErofsThreeRoutes(t *testing.T) {
	source := os.Getenv("OMNIFORGE_TEST_FACTORY_SUPER")
	partition := os.Getenv("OMNIFORGE_TEST_FACTORY_EROFS_PARTITION")
	minGW := os.Getenv("OMNIFORGE_TEST_FACTORY_EROFS_MINGW")
	if source == "" || partition == "" || minGW == "" {
		t.Skip("set the factory super image, EROFS partition and MinGW mkfs.erofs paths")
	}
	root := t.TempDir()
	if parent := os.Getenv("OMNIFORGE_TEST_FACTORY_EROFS_OUTPUT"); parent != "" {
		if err := os.MkdirAll(parent, 0o755); err != nil {
			t.Fatal(err)
		}
		run, err := os.MkdirTemp(parent, "EROFS-原厂-")
		if err != nil {
			t.Fatal(err)
		}
		root = run
	}
	t.Logf("factory acceptance directory: %s", root)
	svc, err := NewService(filepath.Join(root, "程序数据"))
	if err != nil {
		t.Fatal(err)
	}
	defer svc.Shutdown(context.Background())

	preview := waitImageTestTask(t, svc, svc.PreviewSuper(source, 0))
	if preview.Status != taskqueue.StatusSucceeded {
		t.Fatalf("could not preview factory slot: %+v", preview.PublicError)
	}
	extracted := waitImageTestTask(t, svc, svc.ExtractSuperPartition(preview.ID, partition))
	if extracted.Status != taskqueue.StatusSucceeded {
		t.Fatalf("could not extract factory partition: %+v", extracted.PublicError)
	}
	input := extracted.ResultData.(superExport)
	t.Logf("input partition=%s bytes=%d sha256=%s", partition, input.Partition.SizeBytes, input.SHA256)

	queued := svc.RunErofsExperiment(input.ImagePath, minGW, false)
	if !queued.OK {
		t.Fatalf("could not queue factory experiment: %+v", queued.Error)
	}
	ticker := time.NewTicker(250 * time.Millisecond)
	defer ticker.Stop()
	timer := time.NewTimer(12 * time.Minute)
	defer timer.Stop()
	run, _ := svc.queue.Get(queued.Data)
	for run.Status == taskqueue.StatusQueued || run.Status == taskqueue.StatusRunning {
		select {
		case <-ticker.C:
			run, _ = svc.queue.Get(queued.Data)
		case <-timer.C:
			_ = svc.queue.Cancel(queued.Data)
			t.Fatalf("factory experiment timed out: %+v", run)
		}
	}
	if run.Status != taskqueue.StatusSucceeded {
		t.Fatalf("factory experiment did not complete: %+v", run.PublicError)
	}
	report := run.ResultData.(erofslab.ExperimentReport)
	t.Logf("report=%s compressor=%s files=%d dirs=%d symlinks=%d all_passed=%t",
		report.MarkdownReportPath, report.OriginalCompressor, report.BaselineFiles, report.BaselineDirs,
		report.BaselineSymlinks, report.AllRoutesPassed)
	for _, route := range report.Routes {
		t.Logf("route=%s comp=%s build=%t fsck=%t verified=%t elapsed_ms=%d mismatches=%d",
			route.Outcome.Route, route.Outcome.Compressor, route.BuildSucceeded, route.FsckPassed,
			route.OverallPassed, route.Outcome.ElapsedMs, len(route.Mismatches))
		if retry := route.CompressionRetry; retry != nil {
			t.Logf("compression attempt=%s mismatches=%d sha256=%s", retry.OriginalCompressor, len(retry.Mismatches), retry.OriginalSHA256)
			if retry.ReplacementTool != "embedded_cygwin" || !strings.Contains(retry.OriginalBinaryNote, "SHA-256") ||
				len(retry.Mismatches) == 0 || !strings.Contains(route.Outcome.BinaryNote, "内嵌 Cygwin") ||
				retry.OriginalCompressor != route.Outcome.Compressor || retry.OriginalSHA256 == route.Outcome.ImageSHA256 {
				t.Fatal("compression retry report did not identify the verified replacement")
			}
		}
		if route.Outcome.Route == erofslab.RouteTarStream {
			if route.Outcome.Compressor != report.OriginalCompressor || filepath.Dir(route.Outcome.ImagePath) != report.OutputDir {
				t.Fatalf("Tar route did not publish a verified image with the original compressor: %+v", route)
			}
			if info, err := os.Stat(route.Outcome.ImagePath); err != nil || info.Size() != route.Outcome.ImageBytes {
				t.Fatalf("Tar report points to a missing or incomplete image: %v", err)
			}
		}
	}
	if staged, err := filepath.Glob(filepath.Join(report.OutputDir, ".erofs-tar-*")); err != nil || len(staged) != 0 {
		t.Fatalf("Tar staging directories remain after the experiment: %v (%v)", staged, err)
	}
	if spools, err := filepath.Glob(filepath.Join(report.OutputDir, "erofs-mkfs-*")); err != nil || len(spools) != 0 {
		t.Fatalf("go-erofs temporary payload remains after the experiment: %v (%v)", spools, err)
	}
	if report.SourceSHA256 != input.SHA256 || len(report.Routes) != 3 || !report.AllRoutesPassed {
		t.Fatal("one or more factory verification checks failed")
	}
}
