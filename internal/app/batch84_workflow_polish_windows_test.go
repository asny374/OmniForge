//go:build windows

package app

import (
	"bytes"
	"context"
	"image"
	"image/color"
	"image/png"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"omniforge/internal/core/scheme"
	"omniforge/internal/core/taskqueue"
)

func TestBatch84PropAutoListImageReplaceAndSchemeYAMLFormat(t *testing.T) {
	root := t.TempDir()
	dataRoot := filepath.Join(root, "程序 数据 84")
	svc, err := NewService(dataRoot)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { svc.Shutdown(context.Background()) })

	// 1. FormatSchemeDocumentYAML -> ValidateSchemeYAML round-trip with P1-P8 overrides & pipeline steps
	doc := scheme.Document{
		SchemaVersion: scheme.CurrentSchemaVersion,
		Meta:          scheme.Meta{Name: "测试同步方案", Author: "tester", Description: "表单同步测试"},
		AppliesTo:     scheme.AppliesTo{PackageFeatures: []string{"images/"}, Models: []string{"polaris"}},
		Pipeline: []scheme.PipelineStep{
			{Step: "unpack_package", Params: map[string]any{"format": "auto"}},
			{Step: "precheck", Params: map[string]any{"rules": []string{"P1", "P2", "P3"}}},
		},
	}
	fmtRes := svc.FormatSchemeDocumentYAML(doc)
	if !fmtRes.OK || !strings.Contains(fmtRes.Data, "测试同步方案") || !strings.Contains(fmtRes.Data, "unpack_package") {
		t.Fatalf("FormatSchemeDocumentYAML unexpected: %+v", fmtRes)
	}
	valRes := svc.ValidateSchemeYAML(fmtRes.Data)
	if !valRes.OK || valRes.Data.Meta.Name != "测试同步方案" || len(valRes.Data.Pipeline) != 2 {
		t.Fatalf("ValidateSchemeYAML round-trip failed: %+v", valRes)
	}

	// 2. Unpack sample EROFS image, verify ListPropFiles & ReplaceWorkTreeImage
	toolsDir := svc.settingsMgr.Get().Paths.ToolsWorkDir
	sampleImg, err := svc.lab.GenerateSampleErofsImage(context.Background(), filepath.Join(root, "sample_erofs.img"), toolsDir)
	if err != nil {
		t.Fatalf("GenerateSampleErofsImage failed: %v", err)
	}
	uResp := svc.UnpackPartitionTo(sampleImg, "")
	if !uResp.OK {
		t.Fatalf("UnpackPartitionTo failed: %+v", uResp)
	}
	uSnap := waitTaskDone83(t, svc, uResp.Data)
	if uSnap.Status != taskqueue.StatusSucceeded {
		t.Fatalf("unpack task failed: %+v", uSnap)
	}
	wtList := svc.ListPartitionWorkTrees()
	if !wtList.OK || len(wtList.Data) == 0 {
		t.Fatalf("ListPartitionWorkTrees failed: %+v", wtList)
	}
	workTree := wtList.Data[0].WorkTree

	// Seed a build.prop + etc/prop.default + media/wallpaper.png inside workTree
	if err := os.WriteFile(filepath.Join(workTree, "build.prop"), []byte("ro.test.key=1\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(workTree, "etc"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(workTree, "etc", "prop.default"), []byte("ro.default.key=2\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	props := svc.ListPropFiles(workTree)
	if !props.OK || len(props.Data) < 2 || props.Data[0] != "build.prop" {
		t.Fatalf("ListPropFiles unexpected ordering/content: %+v", props)
	}

	makePNG := func(c color.RGBA) []byte {
		img := image.NewRGBA(image.Rect(0, 0, 4, 4))
		img.SetRGBA(0, 0, c)
		var buf bytes.Buffer
		_ = png.Encode(&buf, img)
		return buf.Bytes()
	}
	origPNG := makePNG(color.RGBA{255, 0, 0, 255})
	newPNG := makePNG(color.RGBA{0, 255, 0, 255})
	if err := os.MkdirAll(filepath.Join(workTree, "media"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(workTree, "media", "wallpaper.png"), origPNG, 0o644); err != nil {
		t.Fatal(err)
	}
	newSrc := filepath.Join(root, "new_wallpaper.png")
	if err := os.WriteFile(newSrc, newPNG, 0o644); err != nil {
		t.Fatal(err)
	}

	repRes := svc.ReplaceWorkTreeImage(workTree, "media/wallpaper.png", newSrc)
	if !repRes.OK || repRes.Data.Kind != "image" || repRes.Data.FontFormat != "PNG" || repRes.Data.OldSHA256 == repRes.Data.NewSHA256 {
		t.Fatalf("ReplaceWorkTreeImage failed: %+v", repRes)
	}
	gotBytes, err := os.ReadFile(filepath.Join(workTree, "media", "wallpaper.png"))
	if err != nil || !bytes.Equal(gotBytes, newPNG) {
		t.Fatalf("replaced image bytes mismatch")
	}
}
