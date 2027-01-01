package apktools

import (
	"archive/zip"
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"omniforge/internal/core/apperr"
	"omniforge/internal/core/toolset"
)

// TestAPKToolsHelperProcess simulates aapt2 / zipalign / apksigner for deterministic CI testing,
// while verifying env-var password passing (never on argv) and stripping/signing/verification flow.
func TestAPKToolsHelperProcess(t *testing.T) {
	role := os.Getenv("OMNIFORGE_APK_HELPER_ROLE")
	if role == "" {
		return
	}
	var args []string
	for i, a := range os.Args {
		if a == "--" {
			args = os.Args[i+1:]
			break
		}
	}
	switch role {
	case "aapt2":
		if len(args) >= 4 && args[0] == "compile" {
			var outZip string
			for i := 0; i < len(args)-1; i++ {
				if args[i] == "-o" {
					outZip = args[i+1]
				}
			}
			_ = writeMinimalZip(outZip, map[string][]byte{"values_strings.arsc.flat": []byte("FLAT")})
			os.Exit(0)
		}
		if len(args) >= 4 && args[0] == "link" {
			var outAPK string
			for i := 0; i < len(args)-1; i++ {
				if args[i] == "-o" {
					outAPK = args[i+1]
				}
			}
			_ = writeMinimalZip(outAPK, map[string][]byte{
				"AndroidManifest.xml": []byte("COMPILED_MANIFEST"),
				"resources.arsc":      []byte("COMPILED_ARSC_V2"),
				"res/values/ok.xml":   []byte("<ok/>"),
			})
			os.Exit(0)
		}
		os.Exit(2)
	case "zipalign":
		// zipalign -f -p 4 <in> <out>
		if len(args) < 2 {
			os.Exit(2)
		}
		in := args[len(args)-2]
		out := args[len(args)-1]
		raw, err := os.ReadFile(in)
		if err != nil {
			os.Exit(1)
		}
		_ = os.WriteFile(out, raw, 0o644)
		os.Exit(0)
	case "apksigner":
		if len(args) >= 1 && args[0] == "sign" {
			if os.Getenv("OMNIFORGE_KS_PASS") == "" {
				fmt.Fprintln(os.Stderr, "missing OMNIFORGE_KS_PASS env var")
				os.Exit(1)
			}
			for _, a := range args {
				if strings.Contains(a, os.Getenv("OMNIFORGE_KS_PASS")) {
					fmt.Fprintln(os.Stderr, "keystore password must not appear directly in argv")
					os.Exit(1)
				}
			}
			var outAPK string
			for i := 0; i < len(args)-1; i++ {
				if args[i] == "--out" {
					outAPK = args[i+1]
				}
			}
			inAPK := args[len(args)-1]
			if err := appendZipEntry(inAPK, outAPK, "META-INF/CERT.SF", []byte("SIGNED_BY_USER_KEYSTORE")); err != nil {
				fmt.Fprintln(os.Stderr, err)
				os.Exit(1)
			}
			os.Exit(0)
		}
		if len(args) >= 1 && args[0] == "verify" {
			apk := args[len(args)-1]
			zr, err := zip.OpenReader(apk)
			if err != nil {
				fmt.Fprintln(os.Stderr, err)
				os.Exit(1)
			}
			defer zr.Close()
			hasSig := false
			for _, f := range zr.File {
				if f.Name == "META-INF/CERT.SF" {
					hasSig = true
				}
			}
			if !hasSig {
				fmt.Fprintln(os.Stderr, "DOES NOT VERIFY: missing signature")
				os.Exit(1)
			}
			fmt.Println("Verifies")
			fmt.Println("Verified using v2 scheme (APK Signature Scheme v2): true")
			fmt.Println("Signer #1 certificate DN: CN=UserTestKey")
			os.Exit(0)
		}
		os.Exit(2)
	}
}

func writeMinimalZip(path string, entries map[string][]byte) error {
	f, err := os.Create(path)
	if err != nil {
		return err
	}
	defer f.Close()
	zw := zip.NewWriter(f)
	for k, v := range entries {
		w, err := zw.Create(k)
		if err != nil {
			return err
		}
		_, _ = w.Write(v)
	}
	return zw.Close()
}

func appendZipEntry(inPath, outPath, name string, data []byte) error {
	zr, err := zip.OpenReader(inPath)
	if err != nil {
		return err
	}
	defer zr.Close()
	out, err := os.Create(outPath)
	if err != nil {
		return err
	}
	defer out.Close()
	zw := zip.NewWriter(out)
	for _, f := range zr.File {
		hdr := f.FileHeader
		w, err := zw.CreateHeader(&hdr)
		if err != nil {
			return err
		}
		rc, err := f.Open()
		if err != nil {
			return err
		}
		_, _ = io.Copy(w, rc)
		_ = rc.Close()
	}
	w, err := zw.Create(name)
	if err != nil {
		return err
	}
	_, _ = w.Write(data)
	return zw.Close()
}

func createAPKHelperWrapper(t *testing.T, role string) string {
	t.Helper()
	dir := t.TempDir()
	testBin, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	if runtime.GOOS == "windows" {
		p := filepath.Join(dir, role+".cmd")
		body := fmt.Sprintf("@echo off\r\nset OMNIFORGE_APK_HELPER_ROLE=%s\r\n\"%s\" -test.run=^TestAPKToolsHelperProcess$ -- %%*\r\n", role, testBin)
		if err := os.WriteFile(p, []byte(body), 0o755); err != nil {
			t.Fatal(err)
		}
		return p
	}
	p := filepath.Join(dir, role)
	body := fmt.Sprintf("#!/bin/sh\nOMNIFORGE_APK_HELPER_ROLE=%s exec \"%s\" -test.run=^TestAPKToolsHelperProcess$ -- \"$@\"\n", role, testBin)
	if err := os.WriteFile(p, []byte(body), 0o755); err != nil {
		t.Fatal(err)
	}
	return p
}

func TestProcessAndSignRejectsMissingKeystoreAndCompilesMergesVerifies(t *testing.T) {
	root := t.TempDir()
	tools := ResolvedTools{
		Aapt2Path:     createAPKHelperWrapper(t, "aapt2"),
		ZipalignPath:  createAPKHelperWrapper(t, "zipalign"),
		ApksignerPath: createAPKHelperWrapper(t, "apksigner"),
	}

	// 1. Missing user keystore must be rejected (tool never generates fake OEM keys).
	_, err := ProcessAndSign(context.Background(), tools, APKProcessRequest{
		Mode:    "sign_only",
		BaseAPK: filepath.Join(root, "app.apk"),
	})
	if err == nil || apperr.ToPublic(err).Code != apperr.CodeInvalidPath {
		t.Fatalf("expected missing keystore rejection, got %v", err)
	}

	// 2. Full compile_and_sign + merge with base APK + strip old META-INF + zipalign + apksigner sign & verify.
	baseAPK := filepath.Join(root, "SystemUI.apk")
	if err := writeMinimalZip(baseAPK, map[string][]byte{
		"classes.dex":          []byte("DEX_CODE"),
		"AndroidManifest.xml":  []byte("OLD_MANIFEST"),
		"resources.arsc":       []byte("OLD_ARSC"),
		"META-INF/MANIFEST.MF": []byte("OLD_SIG_MANIFEST"),
		"META-INF/OEM.RSA":     []byte("OLD_OEM_SIG"),
	}); err != nil {
		t.Fatal(err)
	}
	resDir := filepath.Join(root, "res")
	if err := os.MkdirAll(filepath.Join(resDir, "values"), 0o755); err != nil {
		t.Fatal(err)
	}
	_ = os.WriteFile(filepath.Join(resDir, "values", "strings.xml"), []byte(`<resources><string name="app_name">Ported</string></resources>`), 0o644)
	manifestPath := filepath.Join(root, "AndroidManifest.xml")
	_ = os.WriteFile(manifestPath, []byte(`<manifest package="com.example.port"/>`), 0o644)
	frameworkAPK := filepath.Join(root, "android.jar")
	_ = writeMinimalZip(frameworkAPK, map[string][]byte{"resources.arsc": []byte("FW")})
	keystorePath := filepath.Join(root, "user-release.jks")
	_ = os.WriteFile(keystorePath, []byte("USER_KEYSTORE_BYTES"), 0o600)

	outAPK := filepath.Join(root, "out", "SystemUI-ported-signed.apk")
	res, err := ProcessAndSign(context.Background(), tools, APKProcessRequest{
		Mode:         "compile_and_sign",
		BaseAPK:      baseAPK,
		ResDir:       resDir,
		ManifestPath: manifestPath,
		FrameworkAPK: frameworkAPK,
		OutputAPK:    outAPK,
		Align:        true,
		KeystorePath: keystorePath,
		KeystorePass: "SuperSecretPass123!",
		KeyAlias:     "mykey",
	})
	if err != nil {
		t.Fatalf("ProcessAndSign failed: %v", err)
	}
	if !res.Aapt2Used || !res.Aligned || !res.Verified || !strings.Contains(res.CertSummary, "CN=UserTestKey") {
		t.Fatalf("unexpected APKProcessResult: %+v", res)
	}

	// Verify old OEM signature was stripped, classes.dex preserved, and resources.arsc updated & stored uncompressed.
	zr, err := zip.OpenReader(outAPK)
	if err != nil {
		t.Fatal(err)
	}
	defer zr.Close()
	foundDex, foundNewArsc, foundOldOemSig := false, false, false
	for _, f := range zr.File {
		switch f.Name {
		case "classes.dex":
			foundDex = true
		case "resources.arsc":
			if f.Method != zip.Store {
				t.Fatalf("expected resources.arsc to use STORE method, got %d", f.Method)
			}
			rc, _ := f.Open()
			b, _ := io.ReadAll(rc)
			_ = rc.Close()
			if string(b) == "COMPILED_ARSC_V2" {
				foundNewArsc = true
			}
		case "META-INF/OEM.RSA":
			foundOldOemSig = true
		}
	}
	if !foundDex || !foundNewArsc || foundOldOemSig {
		t.Fatalf("merged APK check failed: dex=%v newArsc=%v oldOemSig=%v", foundDex, foundNewArsc, foundOldOemSig)
	}
}

func TestRealAapt2CompileWhenAndroidSDKPresent(t *testing.T) {
	st, err := toolset.ResolveExternalTool(toolset.ToolAapt2, "", t.TempDir())
	if err != nil || !st.Found {
		t.Skip("real aapt2 not present on host")
	}
	root := t.TempDir()
	resDir := filepath.Join(root, "res")
	if err := os.MkdirAll(filepath.Join(resDir, "values"), 0o755); err != nil {
		t.Fatal(err)
	}
	xml := `<?xml version="1.0" encoding="utf-8"?><resources><string name="omniforge_test">HelloPort</string></resources>`
	if err := os.WriteFile(filepath.Join(resDir, "values", "strings.xml"), []byte(xml), 0o644); err != nil {
		t.Fatal(err)
	}
	outFlat := filepath.Join(root, "compiled.zip")
	if out, err := runTool(context.Background(), st.Path, root, nil, "compile", "--dir", resDir, "-o", outFlat); err != nil {
		t.Fatalf("real aapt2 compile failed: %v\n%s", err, out)
	}
	zr, err := zip.OpenReader(outFlat)
	if err != nil {
		t.Fatalf("real aapt2 output zip invalid: %v", err)
	}
	defer zr.Close()
	if len(zr.File) == 0 {
		t.Fatal("real aapt2 produced empty flat archive")
	}
}
