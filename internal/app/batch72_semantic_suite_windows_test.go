//go:build windows

package app

import (
	"archive/zip"
	"bytes"
	"context"
	"image"
	"image/color"
	"image/png"
	"os"
	"path/filepath"
	"testing"

	"omniforge/internal/core/taskqueue"
)

func makeAppTestPNG(t *testing.T, c color.RGBA) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, 64, 64))
	for y := 0; y < 64; y++ {
		for x := 0; x < 64; x++ {
			img.Set(x, y, c)
		}
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func TestBatch72SemanticSuiteGAppsAndFactoryReset(t *testing.T) {
	root := t.TempDir()
	dataRoot := filepath.Join(root, "程序 数据")
	outRoot := filepath.Join(root, "语义 成品 目录")
	workTree := filepath.Join(root, "解包 分区 目录")

	svc, err := NewService(dataRoot)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { svc.Shutdown(context.Background()) })

	// 1. Seed workTree with wallpaper + font + bootanimation.zip
	_ = os.MkdirAll(filepath.Join(workTree, "media"), 0o755)
	_ = os.MkdirAll(filepath.Join(workTree, "fonts"), 0o755)
	_ = os.WriteFile(filepath.Join(workTree, "media", "wall.png"), makeAppTestPNG(t, color.RGBA{R: 10, G: 140, B: 220, A: 255}), 0o644)
	_ = os.WriteFile(filepath.Join(workTree, "fonts", "Main.ttf"), append([]byte{0x00, 0x01, 0x00, 0x00}, bytes.Repeat([]byte{0x11}, 32)...), 0o644)

	bootZip := filepath.Join(workTree, "media", "bootanimation.zip")
	bf, err := os.Create(bootZip)
	if err != nil {
		t.Fatal(err)
	}
	bw := zip.NewWriter(bf)
	dw, _ := bw.CreateHeader(&zip.FileHeader{Name: "desc.txt", Method: zip.Store})
	_, _ = dw.Write([]byte("720 1280 30\np 1 0 part0\n"))
	fw, _ := bw.CreateHeader(&zip.FileHeader{Name: "part0/001.png", Method: zip.Store})
	_, _ = fw.Write(makeAppTestPNG(t, color.RGBA{R: 240, G: 60, B: 60, A: 255}))
	_ = bw.Close()
	_ = bf.Close()

	// 2. ScanWorkTreeResources via Service
	scan := svc.ScanWorkTreeResources(workTree)
	if !scan.OK || len(scan.Data.BootAnimations) != 1 || len(scan.Data.Images) != 1 || len(scan.Data.Fonts) != 1 {
		t.Fatalf("ScanWorkTreeResources failed: %+v", scan)
	}

	// 3. Replace font via Service
	newOTF := filepath.Join(root, "新字体.otf")
	_ = os.WriteFile(newOTF, append([]byte("OTTO"), bytes.Repeat([]byte{0x22}, 40)...), 0o644)
	repFont := svc.ReplaceWorkTreeFont(workTree, "fonts/Main.ttf", newOTF)
	if !repFont.OK || repFont.Data.FontFormat != "OTF" {
		t.Fatalf("ReplaceWorkTreeFont failed: %+v", repFont)
	}

	// 4. Offline GApps module ZIP via async ApplyGAppsPackage
	gappsZip := filepath.Join(root, "离线 GApps", "gapps-lite.zip")
	_ = os.MkdirAll(filepath.Dir(gappsZip), 0o755)
	gf, err := os.Create(gappsZip)
	if err != nil {
		t.Fatal(err)
	}
	gw := zip.NewWriter(gf)
	aw, _ := gw.Create("system/priv-app/Phonesky/Phonesky.apk")
	_, _ = aw.Write([]byte("PLAYSTORE-APK"))
	_ = gw.Close()
	_ = gf.Close()

	insp := svc.InspectGAppsPackage(gappsZip)
	if !insp.OK || insp.Data.APKCount != 1 {
		t.Fatalf("InspectGAppsPackage failed: %+v", insp)
	}
	task := waitImageTestTask(t, svc, svc.ApplyGAppsPackage(workTree, gappsZip, "module", outRoot))
	if task.Status != taskqueue.StatusSucceeded {
		t.Fatalf("ApplyGAppsPackage failed: %+v", task.PublicError)
	}
	exp := task.ResultData.(GAppsExport)
	if _, err := os.Stat(exp.Result.TargetPath); err != nil {
		t.Fatalf("missing generated GApps module ZIP: %v", err)
	}

	// 5. Verify ListWorkspaceStorage & FactoryReset cleans GApps模块-* and semantic-reports/
	storage := svc.ListWorkspaceStorage()
	if !storage.OK || storage.Data.ItemCount == 0 {
		t.Fatalf("expected GApps模块-* tracked in workspace storage: %+v", storage)
	}
	reset := svc.FactoryReset(factoryResetConfirmation)
	if !reset.OK {
		t.Fatalf("FactoryReset failed: %+v", reset.Error)
	}
	if _, err := os.Stat(exp.OutputDir); !os.IsNotExist(err) {
		t.Fatalf("expected GApps模块-* removed by FactoryReset")
	}
	if _, err := os.Stat(filepath.Join(dataRoot, semanticReportsDir)); !os.IsNotExist(err) {
		t.Fatalf("expected semantic-reports/ removed by FactoryReset")
	}
}
