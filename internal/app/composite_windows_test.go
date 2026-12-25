package app

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"omniforge/internal/core/imgengine"
	"omniforge/internal/core/superimage"
	"omniforge/internal/core/taskqueue"
)

func TestCompositeImageScanAcrossWindowAndExtract(t *testing.T) {
	root := t.TempDir()
	program := filepath.Join(root, "程序 数据")
	projects := filepath.Join(root, "自选 工程")
	svc, err := NewService(program)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { svc.Shutdown(context.Background()) })
	raw := filepath.Join(filepath.Dir(makePartitionTestImage(t)), "raw.img")
	data, err := os.ReadFile(raw)
	if err != nil {
		t.Fatal(err)
	}
	// Place the second image's start just before the scanner's next window.
	const offset = (16 << 20) + (256 << 10) - 512
	composite := make([]byte, offset+len(data))
	copy(composite, data)
	copy(composite[offset:], data)
	const straySuperblock = (16 << 20) + 1024
	copy(composite[straySuperblock:], data[1024:2048])
	file := filepath.Join(root, "测试 混合镜像.img")
	if err := os.WriteFile(file, composite, 0644); err != nil {
		t.Fatal(err)
	}
	id, scan := scanCompositeTest(t, svc, file)
	if len(scan.Segments) != 2 || scan.Segments[0].OffsetBytes != 0 ||
		scan.Segments[1].OffsetBytes != offset || scan.Segments[1].AvailableBytes != int64(len(data)) {
		t.Fatalf("wrong segments or stray header accepted: %+v", scan.Segments)
	}
	if scan.SourceSHA256 != fmt.Sprintf("%x", sha256.Sum256(composite)) {
		t.Fatalf("wrong source fingerprint: %s", scan.SourceSHA256)
	}
	exported := extractCompositeTest(t, svc, id, 1, projects)
	if pathIdentity(filepath.Dir(exported.OutputDir)) != pathIdentity(projects) || pathIdentity(filepath.Dir(exported.ReportDir)) != pathIdentity(filepath.Join(program, compositeReportsDir)) {
		t.Fatalf("output/report escaped expected roots: %+v", exported)
	}
	got, err := os.ReadFile(exported.ImagePath)
	if err != nil || !bytes.Equal(got, data) {
		t.Fatalf("extracted image does not match source region: %v", err)
	}
	if _, err := os.Stat(exported.ReportPath); err != nil {
		t.Fatal(err)
	}
	if svc.ExtractCompositeSegment(id, 2, projects).OK {
		t.Fatal("accepted an out-of-range segment index")
	}
	for _, invalid := range [][]int{nil, {0, 0}, {0, 2}} {
		if svc.ExtractCompositeSegments(id, invalid, projects).OK {
			t.Fatalf("accepted invalid batch selection %v", invalid)
		}
	}
	batch := extractCompositeBatchTest(t, svc, id, []int{1, 0}, projects)
	if len(batch.Images) != 2 || batch.Images[0].Segment.OffsetBytes != 0 || batch.Images[1].Segment.OffsetBytes != offset ||
		pathIdentity(filepath.Dir(filepath.Dir(batch.OutputDir))) != pathIdentity(projects) || pathIdentity(filepath.Dir(batch.ReportDir)) != pathIdentity(filepath.Join(program, compositeReportsDir)) {
		t.Fatalf("unexpected batch order or output location: %+v", batch)
	}
	batchFiles, err := os.ReadDir(batch.OutputDir)
	if err != nil || len(batchFiles) != 2 {
		t.Fatalf("batch did not publish two final files: %v, %v", batchFiles, err)
	}
	serialized, err := os.ReadFile(batch.ReportPath)
	if err != nil {
		t.Fatal(err)
	}
	var saved compositeBatchExport
	if err := json.Unmarshal(serialized, &saved); err != nil || len(saved.Images) != 2 || saved.SourceSHA256 != scan.SourceSHA256 || saved.OutputDir != batch.OutputDir {
		t.Fatalf("batch report missing metadata: %+v, %v", saved, err)
	}
	// Change a gap without changing the image length or the selected region.
	composite[offset-1] ^= 1
	if err := os.WriteFile(file, composite, 0644); err != nil {
		t.Fatal(err)
	}
	task := waitImageTestTask(t, svc, svc.ExtractCompositeSegment(id, 1, projects))
	if task.Status != taskqueue.StatusFailed || !strings.Contains(task.PublicError.UserMessage, "重新扫描") {
		t.Fatalf("accepted changed source: %+v", task)
	}
	task = waitImageTestTask(t, svc, svc.ExtractCompositeSegments(id, []int{0, 1}, projects))
	if task.Status != taskqueue.StatusFailed || !strings.Contains(task.PublicError.UserMessage, "重新扫描") {
		t.Fatalf("batch accepted changed source: %+v", task)
	}
	for _, dir := range []string{projects, filepath.Join(program, compositeReportsDir), filepath.Join(program, internalDataDir, "project-outputs")} {
		entries, err := os.ReadDir(dir)
		if err != nil || len(entries) != 2 {
			t.Fatalf("failed extraction left unexpected files under %s: %v %v", dir, entries, err)
		}
	}
	if reset := svc.FactoryReset(factoryResetConfirmation); !reset.OK {
		t.Fatalf("test factory reset failed: %+v", reset.Error)
	}
	for _, dir := range []string{exported.OutputDir, exported.ReportDir, filepath.Dir(batch.OutputDir), batch.ReportDir} {
		if _, err := os.Stat(dir); !os.IsNotExist(err) {
			t.Fatalf("test factory reset left %s: %v", dir, err)
		}
	}
	if _, err := os.Stat(file); err != nil {
		t.Fatalf("test factory reset touched original input: %v", err)
	}
}

func TestCompositeOpcustSample(t *testing.T) {
	source := os.Getenv("OMNIFORGE_TEST_OPCUST")
	if source == "" {
		t.Skip("set OMNIFORGE_TEST_OPCUST to the factory opcust.img")
	}
	root := t.TempDir()
	projects := filepath.Join(root, "自选 工程")
	svc, err := NewService(filepath.Join(root, "程序 数据"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { svc.Shutdown(context.Background()) })
	id, scan := scanCompositeTest(t, svc, source)
	offsets := []int64{0, 56, 184, 204, 224, 328}
	lengths := []int64{2, 128, 20, 20, 99, 72}
	if len(scan.Segments) != len(offsets) || scan.SourceBytes != 400<<20 {
		t.Fatalf("unexpected opcust scan: %+v", scan)
	}
	batch := extractCompositeBatchTest(t, svc, id, []int{0, 1, 2, 3, 4, 5}, projects)
	if len(batch.Images) != len(offsets) || batch.SourceSHA256 != scan.SourceSHA256 {
		t.Fatalf("unexpected opcust batch: %+v", batch)
	}
	original, err := os.Open(source)
	if err != nil {
		t.Fatal(err)
	}
	defer original.Close()
	for index, segment := range scan.Segments {
		t.Run(fmt.Sprintf("offset-%dMiB", offsets[index]), func(t *testing.T) {
			if segment.OffsetBytes != offsets[index]<<20 || segment.AvailableBytes != lengths[index]<<20 {
				t.Fatalf("wrong offset or available bytes: %+v", segment)
			}
			export := batch.Images[index]
			if export.Segment != segment || filepath.Dir(export.ImagePath) != batch.OutputDir {
				t.Fatalf("batch result does not match scan: %+v", export)
			}
			region := io.NewSectionReader(original, segment.OffsetBytes, segment.AvailableBytes)
			if want := compositeTestHash(t, region); export.SHA256 != want {
				t.Fatalf("extracted SHA-256 = %s, want %s", export.SHA256, want)
			}
			f, err := os.Open(export.ImagePath)
			if err != nil {
				t.Fatal(err)
			}
			if got := compositeTestHash(t, f); got != export.SHA256 {
				t.Fatalf("saved SHA-256 = %s, want %s", got, export.SHA256)
			}
			_ = f.Close()
			if index == 5 {
				if segment.Format != "super" || segment.ExpectedBytes != 11<<30 || !strings.HasSuffix(export.ImagePath, ".partial.img") {
					t.Fatalf("truncated super incorrectly reported: %+v", export)
				}
				preview, err := superimage.Open(context.Background(), export.ImagePath, 0)
				if err != nil {
					t.Fatal(err)
				}
				defer preview.Close()
				if len(preview.Layout.Partitions) == 0 || segment.SuperPartitions != len(preview.Layout.Partitions) {
					t.Fatalf("missing metadata in extracted super fragment: %+v", preview.Layout)
				}
				t.Logf("super: %d / %d bytes, slot 0 %d/%d extractable", segment.AvailableBytes, segment.ExpectedBytes, segment.SuperReadable, segment.SuperPartitions)
				return
			}
			if segment.Format != "ext4" || !segment.IsComplete() {
				t.Fatalf("complete ext4 not detected: %+v", segment)
			}
			unpacked := unpackLayoutTestImage(t, svc, export.ImagePath, projects)
			if unpacked.Filesystem != "ext4" || (index != 1 && unpacked.FileCount == 0) {
				t.Fatalf("ext4 unpack failed or incomplete: %+v", unpacked)
			}
			t.Logf("%s: %d files, %d bytes", segment.Label, unpacked.FileCount, segment.AvailableBytes)
		})
	}
}

func scanCompositeTest(t *testing.T, svc *Service, source string) (string, imgengine.CompositeScan) {
	t.Helper()
	task := waitImageTestTask(t, svc, svc.ScanCompositeImage(source))
	if task.Status != taskqueue.StatusSucceeded {
		t.Fatalf("scan %s failed: %+v", source, task.PublicError)
	}
	return task.ID, task.ResultData.(imgengine.CompositeScan)
}

func extractCompositeTest(t *testing.T, svc *Service, id string, index int, root string) compositeExport {
	t.Helper()
	task := waitImageTestTask(t, svc, svc.ExtractCompositeSegment(id, index, root))
	if task.Status != taskqueue.StatusSucceeded {
		t.Fatalf("extract segment %d failed: %+v", index, task.PublicError)
	}
	return task.ResultData.(compositeExport)
}

func extractCompositeBatchTest(t *testing.T, svc *Service, id string, indices []int, root string) compositeBatchExport {
	t.Helper()
	task := waitImageTestTask(t, svc, svc.ExtractCompositeSegments(id, indices, root))
	if task.Status != taskqueue.StatusSucceeded {
		t.Fatalf("extract batch %v failed: %+v", indices, task.PublicError)
	}
	return task.ResultData.(compositeBatchExport)
}

func compositeTestHash(t *testing.T, source io.Reader) string {
	t.Helper()
	h := sha256.New()
	if _, err := io.Copy(h, source); err != nil {
		t.Fatal(err)
	}
	return fmt.Sprintf("%x", h.Sum(nil))
}
