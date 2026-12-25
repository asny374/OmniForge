package app

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"omniforge/internal/core/propedit"
	"omniforge/internal/core/taskqueue"
)

func TestCompositeReplaceNonzeroOffset(t *testing.T) {
	root := t.TempDir()
	program, projects := filepath.Join(root, "程序 数据"), filepath.Join(root, "自选 工程")
	svc, err := NewService(program)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { svc.Shutdown(context.Background()) })
	before, err := os.ReadFile(makeExt4LayoutTestImage(t, svc, "original"))
	if err != nil {
		t.Fatal(err)
	}
	replacement := makeExt4LayoutTestImage(t, svc, "replacement")
	after, err := os.ReadFile(replacement)
	if err != nil {
		t.Fatal(err)
	}
	prefix := bytes.Join([][]byte{before, bytes.Repeat([]byte{0x95}, 1536)}, nil)
	suffix := bytes.Repeat([]byte("extra bytes"), 3072)
	source := filepath.Join(root, "非零偏移的 混合镜像.img")
	sourceData := bytes.Join([][]byte{prefix, before, suffix}, nil)
	if err := os.WriteFile(source, sourceData, 0644); err != nil {
		t.Fatal(err)
	}
	id, scan := scanCompositeTest(t, svc, source)
	if len(scan.Segments) != 2 || scan.Segments[1].OffsetBytes != int64(len(prefix)) {
		t.Fatalf("unexpected segments: %+v", scan.Segments)
	}
	if svc.ReplaceCompositeSegment(id, 2, replacement, projects).OK {
		t.Fatal("accepted an invalid segment index")
	}
	for _, bad := range []struct {
		name string
		data []byte
	}{
		{name: "wrong-size", data: after[:len(after)-512]},
		{name: "same-size-garbage", data: make([]byte, len(after))},
	} {
		path := filepath.Join(root, bad.name+".img")
		if err := os.WriteFile(path, bad.data, 0644); err != nil {
			t.Fatal(err)
		}
		task := waitImageTestTask(t, svc, svc.ReplaceCompositeSegment(id, 1, path, projects))
		if task.Status != taskqueue.StatusFailed || !strings.Contains(task.PublicError.UserMessage, "Raw ext4") {
			t.Fatalf("accepted invalid replacement %s: %+v", bad.name, task)
		}
	}
	exported := replaceCompositeTest(t, svc, id, 1, replacement, projects)
	want := bytes.Join([][]byte{prefix, after, suffix}, nil)
	got, err := os.ReadFile(exported.ImagePath)
	if err != nil || !bytes.Equal(got, want) {
		t.Fatalf("nonzero-offset replacement differs: %v", err)
	}
	if exported.SourceSHA256 != scan.SourceSHA256 || exported.SHA256 != fmt.Sprintf("%x", sha256.Sum256(want)) ||
		exported.OriginalSegmentSHA256 != fmt.Sprintf("%x", sha256.Sum256(before)) ||
		exported.ReplacementSHA256 != fmt.Sprintf("%x", sha256.Sum256(after)) ||
		exported.OutsideSegmentSHA256 != fmt.Sprintf("%x", sha256.Sum256(bytes.Join([][]byte{prefix, suffix}, nil))) ||
		exported.OutsideSegmentBytes != int64(len(prefix)+len(suffix)) || exported.FilesystemWarning != "" {
		t.Fatalf("incorrect replacement hashes: %+v", exported)
	}
	if pathIdentity(filepath.Dir(exported.OutputDir)) != pathIdentity(projects) || pathIdentity(filepath.Dir(exported.ReportDir)) != pathIdentity(filepath.Join(program, compositeReportsDir)) {
		t.Fatalf("unexpected export locations: %+v", exported)
	}
	report, err := os.ReadFile(exported.ReportPath)
	if err != nil {
		t.Fatal(err)
	}
	var saved compositeReplaceExport
	if err := json.Unmarshal(report, &saved); err != nil || saved != exported {
		t.Fatalf("persisted replacement report differs: %+v, %v", saved, err)
	}
	if got, err := os.ReadFile(source); err != nil || !bytes.Equal(got, sourceData) {
		t.Fatalf("source was altered during replacement: %v", err)
	}
	if got, err := os.ReadFile(replacement); err != nil || !bytes.Equal(got, after) {
		t.Fatalf("replacement input was altered during export: %v", err)
	}
	sourceData[len(sourceData)-1] ^= 1
	if err := os.WriteFile(source, sourceData, 0644); err != nil {
		t.Fatal(err)
	}
	task := waitImageTestTask(t, svc, svc.ReplaceCompositeSegment(id, 1, replacement, projects))
	if task.Status != taskqueue.StatusFailed || !strings.Contains(task.PublicError.UserMessage, "重新扫描") {
		t.Fatalf("replacement accepted a modified source: %+v", task)
	}
	for _, dir := range []string{projects, filepath.Join(program, compositeReportsDir), filepath.Join(program, internalDataDir, "project-outputs")} {
		entries, err := os.ReadDir(dir)
		if err != nil || len(entries) != 1 {
			t.Fatalf("failed replacements left unexpected files under %s: %v %v", dir, entries, err)
		}
	}
	if res := svc.FactoryReset(factoryResetConfirmation); !res.OK {
		t.Fatalf("isolated factory reset failed: %+v", res.Error)
	}
	for _, path := range []string{exported.OutputDir, exported.ReportDir} {
		if _, err := os.Stat(path); !os.IsNotExist(err) {
			t.Fatalf("isolated factory reset left %s: %v", path, err)
		}
	}
	for _, path := range []string{source, replacement} {
		if _, err := os.Stat(path); err != nil {
			t.Fatalf("isolated factory reset touched input %s: %v", path, err)
		}
	}
}

func TestCompositeReplaceOpcustSample(t *testing.T) {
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
	if len(scan.Segments) != 6 || scan.Segments[0].AvailableBytes != 2<<20 {
		t.Fatalf("unexpected opcust segments: %+v", scan.Segments)
	}
	extracted := extractCompositeTest(t, svc, id, 0, projects)
	if svc.ReplaceCompositeSegment(id, 5, extracted.ImagePath, projects).OK {
		t.Fatal("accepted a truncated super segment for replacement")
	}
	project := unpackLayoutTestImage(t, svc, extracted.ImagePath, projects)
	propPath := filepath.Join(project.WorkTreeDir, "etc", "carrier.prop")
	current := svc.ReadProp(project.WorkTreeDir, propPath)
	if !current.OK {
		t.Fatal(current.Error)
	}
	const version = "3.33.374"
	changed := 0
	for _, row := range current.Data.Properties {
		if !strings.Contains(row.Value, ".0.VRFTWXM") {
			continue
		}
		current = svc.EditProp(project.WorkTreeDir, propPath, current.Data.SHA256,
			propedit.Edit{Line: row.Line, Key: row.Key, Value: strings.Replace(row.Value, "3.0.4", version, 1)})
		if !current.OK {
			t.Fatal(current.Error)
		}
		changed++
	}
	if changed != 3 {
		t.Fatalf("edited %d version fields, want 3", changed)
	}
	replacement := exportLayoutTestImage(t, svc, project, extracted.ImagePath, propPath, current.Data.SHA256)
	export := replaceCompositeTest(t, svc, id, 0, replacement.ImagePath, projects)
	const editedSHA = "8c07d19bd1a8f6ab424eb5bd14664c5ea0a6510a84b53aba2d3602225b43439f"
	const tailSHA = "1524c087609d7e54e7f3852176d356bda46301adbf70db3b3870ea5d1a437165"
	if export.ImageBytes != 400<<20 || export.OutsideSegmentBytes != 398<<20 || export.SHA256 != editedSHA ||
		export.ReplacementSHA256 != replacement.SHA256 || export.OriginalSegmentSHA256 != extracted.SHA256 ||
		export.OutsideSegmentSHA256 != tailSHA || export.FilesystemWarning == "" {
		t.Fatalf("factory image replacement differs from reference: %+v", export)
	}
	for _, path := range []string{export.ImagePath, filepath.Join(filepath.Dir(source), "opcust_"+version+".img")} {
		f, err := os.Open(path)
		if os.IsNotExist(err) && path != export.ImagePath {
			continue // The committed reference digest also covers machines without the reference file.
		}
		if err != nil {
			t.Fatal(err)
		}
		if got := compositeTestHash(t, f); got != editedSHA {
			t.Fatalf("%s has SHA-256 %s, want %s", path, got, editedSHA)
		}
		_ = f.Close()
	}
	t.Logf("returned %d-byte ext4 to offset %d, preserved %d bytes; SHA-256 %s", export.Segment.AvailableBytes, export.Segment.OffsetBytes, export.OutsideSegmentBytes, export.SHA256)
}

func replaceCompositeTest(t *testing.T, svc *Service, scanID string, index int, source, root string) compositeReplaceExport {
	t.Helper()
	task := waitImageTestTask(t, svc, svc.ReplaceCompositeSegment(scanID, index, source, root))
	if task.Status != taskqueue.StatusSucceeded {
		t.Fatalf("failed composite replacement: %+v", task.PublicError)
	}
	return task.ResultData.(compositeReplaceExport)
}
