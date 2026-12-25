package semantic

import (
	"archive/zip"
	"bytes"
	"context"
	"image"
	"image/color"
	"image/png"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"omniforge/internal/core/apperr"
)

func makeSamplePNG(t *testing.T, w, h int, c color.RGBA) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			img.Set(x, y, c)
		}
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func makeSampleBootAnimZIP(t *testing.T, path string, method uint16, w, h, fps int) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	f, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	zw := zip.NewWriter(f)
	add := func(name string, body []byte) {
		hdr := &zip.FileHeader{Name: name, Method: method}
		wr, err := zw.CreateHeader(hdr)
		if err != nil {
			t.Fatal(err)
		}
		_, _ = wr.Write(body)
	}
	desc := "1080 2400 60\np 1 0 part0\n"
	if w > 0 {
		desc = strings.Replace(desc, "1080 2400 60", strings.TrimSpace(
			strings.Join([]string{itoa(w), itoa(h), itoa(fps)}, " "),
		), 1)
	}
	add("desc.txt", []byte(desc))
	add("part0/0001.png", makeSamplePNG(t, 200, 100, color.RGBA{R: 50, G: 120, B: 240, A: 255}))
	add("part0/0002.png", makeSamplePNG(t, 200, 100, color.RGBA{R: 20, G: 200, B: 100, A: 255}))
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
}

func itoa(n int) string {
	return strings.TrimSpace(string([]byte{
		byte('0' + (n/1000)%10),
		byte('0' + (n/100)%10),
		byte('0' + (n/10)%10),
		byte('0' + n%10),
	}))
}

func makeSampleAPK(t *testing.T, path string, withClassesDex bool) {
	t.Helper()
	_ = os.MkdirAll(filepath.Dir(path), 0o755)
	f, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	zw := zip.NewWriter(f)
	w, _ := zw.Create("AndroidManifest.xml")
	_, _ = w.Write([]byte("MANIFEST"))
	if withClassesDex {
		dw, _ := zw.Create("classes.dex")
		_, _ = dw.Write([]byte("dex\n035\x00FAKE_DEX"))
	}
	_ = zw.Close()
}

func TestScanBootAnimFontGAppsAndSafeOdexStrip(t *testing.T) {
	ctx := context.Background()
	root := t.TempDir()
	workTree := filepath.Join(root, "测试 分区 工作树")

	// 1. Seed bootanimation.zip, wallpaper PNG, TTF font, plus one safe odex (APK has classes.dex) and one unsafe odex (no classes.dex).
	makeSampleBootAnimZIP(t, filepath.Join(workTree, "media", "bootanimation.zip"), zip.Store, 1080, 2400, 60)
	_ = os.MkdirAll(filepath.Join(workTree, "media", "wallpaper"), 0o755)
	_ = os.WriteFile(filepath.Join(workTree, "media", "wallpaper", "default.png"), makeSamplePNG(t, 320, 180, color.RGBA{R: 255, G: 80, B: 40, A: 255}), 0o644)
	_ = os.MkdirAll(filepath.Join(workTree, "fonts"), 0o755)
	origFont := append([]byte{0x00, 0x01, 0x00, 0x00}, bytes.Repeat([]byte("TTF"), 64)...)
	_ = os.WriteFile(filepath.Join(workTree, "fonts", "Roboto-Regular.ttf"), origFont, 0o644)

	makeSampleAPK(t, filepath.Join(workTree, "priv-app", "SafeApp", "SafeApp.apk"), true)
	_ = os.MkdirAll(filepath.Join(workTree, "priv-app", "SafeApp", "oat", "arm64"), 0o755)
	_ = os.WriteFile(filepath.Join(workTree, "priv-app", "SafeApp", "oat", "arm64", "SafeApp.odex"), []byte("SAFE_ODEX_BYTES"), 0o644)

	makeSampleAPK(t, filepath.Join(workTree, "priv-app", "UnsafeApp", "UnsafeApp.apk"), false)
	_ = os.MkdirAll(filepath.Join(workTree, "priv-app", "UnsafeApp", "oat", "arm64"), 0o755)
	_ = os.WriteFile(filepath.Join(workTree, "priv-app", "UnsafeApp", "oat", "arm64", "UnsafeApp.odex"), []byte("UNSAFE_ODEX_BYTES"), 0o644)

	// 2. ScanWorkTreeResources
	scan, err := ScanWorkTreeResources(workTree)
	if err != nil {
		t.Fatalf("ScanWorkTreeResources failed: %v", err)
	}
	if len(scan.BootAnimations) != 1 || len(scan.BootAnimations[0].Desc.Thumbnails) != 2 {
		t.Fatalf("unexpected boot animations scan: %+v", scan.BootAnimations)
	}
	if len(scan.Images) != 1 || !strings.HasPrefix(scan.Images[0].ThumbnailURL, "data:image/png;base64,") || scan.Images[0].Width != 320 {
		t.Fatalf("unexpected image thumbnails: %+v", scan.Images)
	}
	if len(scan.Fonts) != 1 || scan.Fonts[0].Format != "TTF" {
		t.Fatalf("unexpected fonts: %+v", scan.Fonts)
	}
	if len(scan.OdexArtifacts) != 2 {
		t.Fatalf("expected 2 odex entries, got %+v", scan.OdexArtifacts)
	}

	// 3. ReplaceBootAnimation with a DEFLATE-compressed replacement -> must auto-repack to STORE-only!
	newBootAnim := filepath.Join(root, "外部 资源", "custom_bootanim.zip")
	makeSampleBootAnimZIP(t, newBootAnim, zip.Deflate, 1440, 3200, 30)
	repBoot, err := ReplaceBootAnimation(workTree, "media/bootanimation.zip", newBootAnim, true)
	if err != nil {
		t.Fatalf("ReplaceBootAnimation failed: %v", err)
	}
	if !repBoot.RepackedStore || repBoot.BootAnimDesc == nil || !repBoot.BootAnimDesc.StoreOnly || repBoot.BootAnimDesc.Width != 1440 {
		t.Fatalf("expected auto-repacked STORE bootanimation, got %+v", repBoot)
	}

	// 4. ReplaceFont valid OTF & reject invalid non-font
	newOTF := filepath.Join(root, "外部 资源", "MiSans.otf")
	_ = os.WriteFile(newOTF, append([]byte("OTTO"), bytes.Repeat([]byte("FONT"), 32)...), 0o644)
	repFont, err := ReplaceFont(workTree, "fonts/Roboto-Regular.ttf", newOTF)
	if err != nil || repFont.FontFormat != "OTF" {
		t.Fatalf("ReplaceFont failed: err=%v res=%+v", err, repFont)
	}
	badFont := filepath.Join(root, "not-a-font.ttf")
	_ = os.WriteFile(badFont, []byte("PLAIN_TEXT_NOT_FONT"), 0o644)
	if _, err := ReplaceFont(workTree, "fonts/Roboto-Regular.ttf", badFont); err == nil {
		t.Fatalf("expected invalid font header to be rejected")
	}

	// 5. Safe Odex strip: unsafe odex MUST be blocked with OF-4001; safe odex MUST succeed.
	if _, err := StripRedundantOdex(workTree, []string{"priv-app/UnsafeApp/oat/arm64/UnsafeApp.odex"}); err == nil {
		t.Fatalf("expected unsafe dex-less odex removal to be blocked")
	} else if pub := apperr.ToPublic(err); pub.Code != apperr.CodePrecheckBlocked {
		t.Fatalf("expected OF-4001 for unsafe odex, got %+v", pub)
	}
	stripRes, err := StripRedundantOdex(workTree, []string{"priv-app/SafeApp/oat/arm64/SafeApp.odex"})
	if err != nil || len(stripRes.RemovedPaths) != 1 {
		t.Fatalf("StripRedundantOdex safe failed: err=%v res=%+v", err, stripRes)
	}

	// 6. Offline GApps module ZIP & direct worktree injection
	gappsZip := filepath.Join(root, "外部 资源", "MindTheGapps-offline.zip")
	gf, err := os.Create(gappsZip)
	if err != nil {
		t.Fatal(err)
	}
	gw := zip.NewWriter(gf)
	for name, body := range map[string]string{
		"system/priv-app/GmsCore/GmsCore.apk":                   "FAKE-GMS-APK",
		"system/etc/permissions/privapp-permissions-google.xml": "<permissions/>",
	} {
		w, _ := gw.Create(name)
		_, _ = w.Write([]byte(body))
	}
	_ = gw.Close()
	_ = gf.Close()

	inspGApps, err := InspectGAppsArchive(gappsZip)
	if err != nil || inspGApps.APKCount != 1 || inspGApps.PermissionFiles != 1 {
		t.Fatalf("InspectGAppsArchive failed: err=%v res=%+v", err, inspGApps)
	}
	modRes, err := ApplyGApps(ctx, workTree, gappsZip, "module", filepath.Join(root, "GApps 模块"))
	if err != nil || modRes.FilesApplied != 2 {
		t.Fatalf("ApplyGApps module failed: err=%v res=%+v", err, modRes)
	}
	injRes, err := ApplyGApps(ctx, workTree, gappsZip, "inject", "")
	if err != nil || injRes.FilesApplied != 2 {
		t.Fatalf("ApplyGApps inject failed: err=%v res=%+v", err, injRes)
	}
	if _, err := os.Stat(filepath.Join(workTree, "priv-app", "GmsCore", "GmsCore.apk")); err != nil {
		t.Fatalf("expected GmsCore.apk injected into workTree: %v", err)
	}
}
