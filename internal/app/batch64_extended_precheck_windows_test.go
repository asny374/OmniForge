//go:build windows

package app

import (
	"archive/zip"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/asn1"
	"encoding/binary"
	"encoding/pem"
	"math/big"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"omniforge/internal/core/applog"
	"omniforge/internal/core/fsctx"
	"omniforge/internal/core/precheck"
)

func createTestVBMetaForApp(t *testing.T, dest string, rollback uint64) {
	t.Helper()
	var hdr [256]byte
	copy(hdr[0:4], "AVB0")
	binary.BigEndian.PutUint32(hdr[4:8], 1)
	binary.BigEndian.PutUint64(hdr[112:120], rollback)
	if err := os.MkdirAll(filepath.Dir(dest), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(dest, hdr[:], 0644); err != nil {
		t.Fatal(err)
	}
}

func createTestKeyOTAZipForApp(t *testing.T, dest string) {
	t.Helper()
	priv, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	tmpl := &x509.Certificate{
		SerialNumber: big.NewInt(1),
		Subject: pkix.Name{
			Organization:       []string{"Android"},
			OrganizationalUnit: []string{"Android"},
			CommonName:         "Android",
			ExtraNames: []pkix.AttributeTypeAndValue{{
				Type:  asn1.ObjectIdentifier{1, 2, 840, 113549, 1, 9, 1},
				Value: "android@android.com",
			}},
		},
		NotBefore: time.Now().Add(-time.Hour),
		NotAfter:  time.Now().Add(24 * time.Hour),
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &priv.PublicKey, priv)
	if err != nil {
		t.Fatal(err)
	}
	certPEM := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})
	if err := os.MkdirAll(filepath.Dir(dest), 0755); err != nil {
		t.Fatal(err)
	}
	f, err := os.Create(dest)
	if err != nil {
		t.Fatal(err)
	}
	zw := zip.NewWriter(f)
	for name, body := range map[string][]byte{
		"META-INF/com/google/android/updater-script": []byte("ui_print(\"test\");\n"),
		"META-INF/com/android/otacert":               certPEM,
	} {
		w, err := zw.Create(name)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := w.Write(body); err != nil {
			t.Fatal(err)
		}
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
}

func TestBatch64ExtendedPrecheckP5ToP8AndFactoryReset(t *testing.T) {
	root := t.TempDir()
	dataRoot := filepath.Join(root, "程序 数据")
	projectsRoot := filepath.Join(root, "工程 目录")

	svc, err := NewService(dataRoot)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { svc.Shutdown(context.Background()) })

	// Create managed EROFS project with big pcluster (65536) and lz4hc,9.
	proj, err := svc.newPartitionProject(projectsRoot)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(proj.WorkTree, 0755); err != nil {
		t.Fatal(err)
	}
	bundle := &fsctx.ContextBundle{
		Meta: fsctx.Metadata{
			PartitionName:  "product",
			FilesystemType: "erofs",
			Compressor:     "lz4hc,9",
			PClusterBytes:  65536,
		},
		FsConfig:     map[string]fsctx.FsConfigEntry{"": {RelPath: "", UID: 0, GID: 0, Mode: 0755}},
		FileContexts: map[string]string{"": "u:object_r:system_file:s0"},
		Symlinks:     map[string]string{},
	}
	if err := bundle.Save(proj.ContextDir); err != nil {
		t.Fatal(err)
	}
	if err := proj.register(); err != nil {
		t.Fatal(err)
	}

	// Gzipped boot image with Linux 5.10.168 (< 5.13).
	var bootBuf bytes.Buffer
	bootBuf.WriteString("ANDROID!test")
	gz := gzip.NewWriter(&bootBuf)
	_, _ = gz.Write([]byte("Linux version 5.10.168-android12-9\x00"))
	_ = gz.Close()
	bootImg := filepath.Join(root, "输入 样本", "boot_510.img")
	if err := os.MkdirAll(filepath.Dir(bootImg), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(bootImg, bootBuf.Bytes(), 0644); err != nil {
		t.Fatal(err)
	}

	baseAVB := filepath.Join(root, "输入 样本", "base_vbmeta.img")
	candAVB := filepath.Join(root, "输入 样本", "cand_vbmeta.img")
	createTestVBMetaForApp(t, baseAVB, 5)
	createTestVBMetaForApp(t, candAVB, 4)

	otaZip := filepath.Join(root, "输入 样本", "ota_testkey.zip")
	createTestKeyOTAZipForApp(t, otaZip)

	// 1. Run full P5-P8 check -> P5 warning, P6 blocked + device unchecked, P7 blocked (binary + Knox), P8 testkey warning.
	resp := svc.RunExtendedPrecheck(ExtendedPrecheckRequest{
		WorkTree:                proj.WorkTree,
		BootImagePath:           bootImg,
		BaselineAVBImagePath:    baseAVB,
		CandidateAVBImagePath:   candAVB,
		SamsungActive:           true,
		SamsungBaselineVersion:  "AP_G998BXXS9EWH1.tar.md5",
		SamsungCandidateVersion: "AP_G998BXXU8EWA1.tar.md5",
		OTAZipPath:              otaZip,
	})
	if !resp.OK {
		t.Fatalf("RunExtendedPrecheck failed: %+v", resp.Error)
	}
	got := resp.Data
	if got.Passed || got.BlockingCount != 3 || got.WarningCount != 3 {
		t.Fatalf("expected 3 blocking (P6 + P7 binary + P7 Knox) & 3 warnings (P5 + P6 device unchecked + P8 testkey), got %+v", got)
	}
	if got.P5 == nil || got.P5.Kernel.VersionString != "5.10.168" {
		t.Fatalf("expected P5 kernel 5.10.168, got %+v", got.P5)
	}
	if got.P6 == nil || got.P6.DeviceRollback != "未检" {
		t.Fatalf("expected P6 device rollback 未检, got %+v", got.P6)
	}
	if got.P8 == nil || !got.P8.TestKeyDetected {
		t.Fatalf("expected P8 testkey detection, got %+v", got.P8)
	}
	if _, err := os.Stat(got.ReportPath); err != nil {
		t.Fatalf("extended precheck JSON report missing: %v", err)
	}

	// 2. Respect Settings P6/P7 switches: disabling P6 & P7 marks them disabled and allows Passed == true.
	cfg := svc.settingsMgr.Get()
	cfg.PrecheckRules[precheck.RuleP6] = false
	cfg.PrecheckRules[precheck.RuleP7] = false
	if upd := svc.UpdateSettings(cfg); !upd.OK {
		t.Fatalf("UpdateSettings failed: %+v", upd.Error)
	}
	disabledResp := svc.RunExtendedPrecheck(ExtendedPrecheckRequest{
		WorkTree:                proj.WorkTree,
		BootImagePath:           bootImg,
		BaselineAVBImagePath:    baseAVB,
		CandidateAVBImagePath:   candAVB,
		SamsungActive:           true,
		SamsungBaselineVersion:  "AP_G998BXXS9EWH1.tar.md5",
		SamsungCandidateVersion: "AP_G998BXXU8EWA1.tar.md5",
		OTAZipPath:              otaZip,
	})
	if !disabledResp.OK || !disabledResp.Data.Passed || disabledResp.Data.BlockingCount != 0 {
		t.Fatalf("expected P6/P7 disabled => passed, got %+v", disabledResp)
	}

	// 3. Re-enable P7 with exact Knox confirmation & matching binary -> passes and logs Knox confirmation.
	cfg.PrecheckRules[precheck.RuleP7] = true
	if upd := svc.UpdateSettings(cfg); !upd.OK {
		t.Fatalf("UpdateSettings re-enable P7 failed: %+v", upd.Error)
	}
	knoxResp := svc.RunExtendedPrecheck(ExtendedPrecheckRequest{
		SamsungActive:           true,
		SamsungBaselineVersion:  "G998BXXS9EWH1",
		SamsungCandidateVersion: "G998BXXU9EWJ2",
		SamsungKnoxConfirmation: precheck.SamsungKnoxConfirmPhrase,
	})
	if !knoxResp.OK || !knoxResp.Data.Passed || knoxResp.Data.P7 == nil || !knoxResp.Data.P7.KnoxConfirmed {
		t.Fatalf("expected P7 Knox confirmed pass, got %+v", knoxResp)
	}
	logs := svc.QueryAppLogs(applog.Filter{Keyword: "Knox 熔断风险", Limit: 10})
	if !logs.OK || len(logs.Data) == 0 || !strings.Contains(logs.Data[0].Message, "Knox 熔断风险") {
		t.Fatalf("expected Knox confirmation audit log, got %+v", logs)
	}

	// 4. FactoryReset removes extended-precheck-reports/.
	reset := svc.FactoryReset(factoryResetConfirmation)
	if !reset.OK {
		t.Fatalf("FactoryReset failed: %+v", reset.Error)
	}
	if _, err := os.Stat(filepath.Join(dataRoot, extendedPrecheckReportsDir)); !os.IsNotExist(err) {
		t.Fatalf("FactoryReset did not remove extended-precheck-reports: %v", err)
	}
}
