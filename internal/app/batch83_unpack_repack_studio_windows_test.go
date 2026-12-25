//go:build windows

package app

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"omniforge/internal/core/bootimg"
	"omniforge/internal/core/taskqueue"
)

func waitTaskDone83(t *testing.T, svc *Service, id string) taskqueue.TaskSnapshot {
	t.Helper()
	deadline := time.Now().Add(90 * time.Second)
	for time.Now().Before(deadline) {
		snap, ok := svc.queue.Get(id)
		if ok && (snap.Status == taskqueue.StatusSucceeded || snap.Status == taskqueue.StatusFailed || snap.Status == taskqueue.StatusCancelled) {
			return snap
		}
		time.Sleep(50 * time.Millisecond)
	}
	t.Fatalf("task %s timed out", id)
	return taskqueue.TaskSnapshot{}
}

func TestBatch83UnpackRepackStudioBatchCustomOptionsAndBoot(t *testing.T) {
	root := t.TempDir()
	dataRoot := filepath.Join(root, "程序 数据 83")
	svc, err := NewService(dataRoot)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { svc.Shutdown(context.Background()) })

	// 1. Generate two synthetic EROFS images, quick-inspect one, batch-unpack both, and repack with custom compressor + Sparse + custom filename.
	imgDir := filepath.Join(root, "输入 镜像")
	if err := os.MkdirAll(imgDir, 0o755); err != nil {
		t.Fatal(err)
	}
	toolsDir := svc.settingsMgr.Get().Paths.ToolsWorkDir
	sample1, err := svc.lab.GenerateSampleErofsImage(context.Background(), filepath.Join(imgDir, "cust_a.img"), toolsDir)
	if err != nil {
		t.Fatalf("GenerateSampleErofsImage 1 failed: %v", err)
	}
	sample2, err := svc.lab.GenerateSampleErofsImage(context.Background(), filepath.Join(imgDir, "cust_b.img"), toolsDir)
	if err != nil {
		t.Fatalf("GenerateSampleErofsImage 2 failed: %v", err)
	}

	quick := svc.InspectPartitionImageQuick(sample1)
	if !quick.OK || quick.Data.Filesystem != "erofs" || quick.Data.LogicalBytes <= 0 {
		t.Fatalf("InspectPartitionImageQuick unexpected: %+v", quick)
	}

	batchResp := svc.UnpackPartitionsBatch([]string{sample1, sample2}, "")
	if !batchResp.OK {
		t.Fatalf("UnpackPartitionsBatch failed: %+v", batchResp)
	}
	batchSnap := waitTaskDone83(t, svc, batchResp.Data)
	if batchSnap.Status != taskqueue.StatusSucceeded {
		t.Fatalf("batch unpack task failed: %+v", batchSnap)
	}
	batchRes, ok := batchSnap.ResultData.(BatchUnpackResult)
	if !ok || batchRes.Total != 2 || batchRes.Succeeded != 2 || batchRes.Failed != 0 {
		t.Fatalf("unexpected BatchUnpackResult: %+v", batchSnap.ResultData)
	}

	wtResp := svc.ListPartitionWorkTrees()
	if !wtResp.OK || len(wtResp.Data) < 2 {
		t.Fatalf("ListPartitionWorkTrees expected >= 2, got %+v", wtResp)
	}
	firstWT := wtResp.Data[0]
	if firstWT.Filesystem != "erofs" || firstWT.FileCount <= 0 || firstWT.LogicalBytes <= 0 || firstWT.ContextDir == "" {
		t.Fatalf("enriched PartitionWorkTreeSummary missing fields: %+v", firstWT)
	}

	repackResp := svc.RepackErofsWithOptions(ErofsRepackOptions{
		WorkTree:         firstWT.WorkTree,
		OutputSparseMode: "sparse",
		Compressor:       "none",
		PClusterBytes:    4096,
		OutputFileName:   "custom_erofs_out.img",
	})
	if !repackResp.OK {
		t.Fatalf("RepackErofsWithOptions failed: %+v", repackResp)
	}
	repackSnap := waitTaskDone83(t, svc, repackResp.Data)
	if repackSnap.Status != taskqueue.StatusSucceeded {
		t.Fatalf("RepackErofsWithOptions task failed: %+v", repackSnap)
	}
	erofsOut, ok := repackSnap.ResultData.(erofsExport)
	if !ok || !erofsOut.Sparse || !strings.HasSuffix(erofsOut.Outcome.ImagePath, "custom_erofs_out.img") {
		t.Fatalf("unexpected erofsExport: %+v", repackSnap.ResultData)
	}

	// 2. Standalone Boot / Init_boot unpack -> edit -> repack -> ListBootWorkDirs
	ramdisk, err := bootimg.EncodeRamdiskEntries([]bootimg.CPIOEntry{
		{Name: "init", Mode: 0o100755, Data: []byte("#!/system/bin/sh\necho init\n")},
	}, "gzip")
	if err != nil {
		t.Fatal(err)
	}
	pb := &bootimg.ParsedBoot{
		Info: bootimg.BootInfo{
			HeaderVersion: 3,
			PageSize:      4096,
			Cmdline:       "androidboot.hardware=test",
		},
		Kernel:  []byte("Linux version 6.1.80-android14-test #1\x00"),
		Ramdisk: ramdisk,
	}
	rawBoot, err := pb.Build(256 << 10)
	if err != nil {
		t.Fatal(err)
	}
	bootSrc := filepath.Join(imgDir, "boot.img")
	if err := os.WriteFile(bootSrc, rawBoot, 0o644); err != nil {
		t.Fatal(err)
	}

	buResp := svc.UnpackBootImage(bootSrc, "")
	if !buResp.OK {
		t.Fatalf("UnpackBootImage failed: %+v", buResp)
	}
	buSnap := waitTaskDone83(t, svc, buResp.Data)
	if buSnap.Status != taskqueue.StatusSucceeded {
		t.Fatalf("boot unpack task failed: %+v", buSnap)
	}
	buRes := buSnap.ResultData.(bootimg.UnpackDirResult)

	bootDirs := svc.ListBootWorkDirs()
	if !bootDirs.OK || len(bootDirs.Data) != 1 || bootDirs.Data[0].WorkDir != buRes.WorkDir {
		t.Fatalf("ListBootWorkDirs unexpected: %+v", bootDirs)
	}

	brResp := svc.RepackBootImage(bootimg.RepackDirRequest{
		WorkDir:         buRes.WorkDir,
		CmdlineOverride: "androidboot.hardware=test androidboot.mode=studio",
		RamdiskFormat:   "lz4_legacy",
		PadToOriginal:   true,
	})
	if !brResp.OK {
		t.Fatalf("RepackBootImage failed: %+v", brResp)
	}
	brSnap := waitTaskDone83(t, svc, brResp.Data)
	if brSnap.Status != taskqueue.StatusSucceeded {
		t.Fatalf("boot repack task failed: %+v", brSnap)
	}
	brRes := brSnap.ResultData.(BootRepackExport)
	if brRes.RamdiskFormat != "lz4_legacy" || !strings.Contains(brRes.Cmdline, "mode=studio") || brRes.ImageBytes != 256<<10 {
		t.Fatalf("unexpected BootRepackExport: %+v", brRes)
	}
}
