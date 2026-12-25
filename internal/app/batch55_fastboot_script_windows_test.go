//go:build windows

package app

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"encoding/binary"
	"encoding/pem"
	"os"
	"path/filepath"
	"testing"

	"omniforge/internal/core/avb"
	"omniforge/internal/core/fastboot"
	"omniforge/internal/core/taskqueue"
)

func TestBatch55ExportFastbootScriptPackageAndFactoryResetCleanup(t *testing.T) {
	root := t.TempDir()
	dataRoot := filepath.Join(root, "程序 数据")
	output := filepath.Join(root, "自选 导出位置")
	svc, err := NewService(dataRoot)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { svc.Shutdown(context.Background()) })

	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	keyPath := filepath.Join(root, "签名 私钥.pem")
	writeP1Fixture(t, keyPath, pem.EncodeToMemory(&pem.Block{Type: "RSA PRIVATE KEY", Bytes: x509.MarshalPKCS1PrivateKey(key)}))
	keyInfo, err := avb.InspectSigningKey(keyPath)
	if err != nil {
		t.Fatal(err)
	}

	vendor, err := os.ReadFile(makePartitionTestImage(t))
	if err != nil {
		t.Fatal(err)
	}
	unsigned := filepath.Join(root, "unsigned.img")
	signed := filepath.Join(root, "signed.img")
	writeP1Fixture(t, unsigned, fixtureVBMeta(t, 4, vendor))
	if _, err := avb.SignStandalone(context.Background(), unsigned, keyPath, keyInfo.SHA256, signed, nil); err != nil {
		t.Fatal(err)
	}
	meta, err := os.ReadFile(signed)
	if err != nil {
		t.Fatal(err)
	}
	pubOff := 256 + binary.BigEndian.Uint64(meta[12:]) + binary.BigEndian.Uint64(meta[64:])
	pubLen := binary.BigEndian.Uint64(meta[72:])
	anchorPath := filepath.Join(root, "可信 公钥.avbpubkey")
	writeP1Fixture(t, anchorPath, meta[pubOff:pubOff+pubLen])
	anchor, err := avb.ReadTrustAnchor(anchorPath)
	if err != nil {
		t.Fatal(err)
	}

	const bootMember = "rom/images/boot.img"
	const custMember = "rom/images/cust.img"
	const vbmetaMember = "rom/images/vbmeta.img"
	const systemMember = "rom/images/system.img"
	systemData, _ := fixtureSystemHashtree()
	archivePath := filepath.Join(root, "测试 小米线刷包.tgz")
	writeP1Archive(t, archivePath, map[string][]byte{
		"rom/flash_all.bat":                []byte("@echo off\r\nfastboot flash cust images\\cust.img\r\n"),
		"rom/flash_all_except_storage.bat": []byte("@echo off\r\nfastboot flash cust images\\cust.img\r\n"),
		"rom/flash_all_lock.bat":           []byte("@echo off\r\nfastboot oem lock\r\n"),
		bootMember:                         []byte("old boot"),
		custMember:                         []byte("old cust"),
		vbmetaMember:                       meta,
		systemMember:                       systemData,
		"rom/images/vendor.img":            vendor,
	})

	previewTask := waitImageTestTask(t, svc, svc.PreviewFastboot(archivePath))
	if previewTask.Status != taskqueue.StatusSucceeded {
		t.Fatalf("PreviewFastboot failed: %+v", previewTask.PublicError)
	}

	newCust := []byte("modified cust image for fastboot script")
	newCustPath := filepath.Join(root, "修改 cust.img")
	writeP1Fixture(t, newCustPath, newCust)

	// 1. Export fastboot script package for cust.img.
	task := waitImageTestTask(t, svc, svc.ExportFastbootScriptPackage(previewTask.ID, []fastboot.Replacement{
		{Member: custMember, Source: newCustPath},
	}, output, &anchor))
	if task.Status != taskqueue.StatusSucceeded {
		t.Fatalf("ExportFastbootScriptPackage failed: %+v", task.PublicError)
	}
	exported := task.ResultData.(fastbootRepackExport)
	if exported.OutputFormat != "fastboot_script" || exported.PackageDir == "" || exported.PreservedScripts < 3 {
		t.Fatalf("unexpected script export: %+v", exported)
	}
	gotCust, err := os.ReadFile(filepath.Join(exported.PackageDir, "rom", "images", "cust.img"))
	if err != nil || !bytes.Equal(gotCust, newCust) {
		t.Fatalf("exported cust.img mismatch: %v", err)
	}
	for _, script := range []string{"flash_all.bat", "flash_all_except_storage.bat", "flash_all_lock.bat"} {
		if _, err := os.Stat(filepath.Join(exported.PackageDir, "rom", script)); err != nil {
			t.Fatalf("missing preserved script %s: %v", script, err)
		}
	}
	if _, err := os.Stat(exported.ReportPath); err != nil {
		t.Fatalf("missing script export report: %v", err)
	}

	// 2. Modifying boot.img also exports script package directly without blocking.
	newBootPath := filepath.Join(root, "修改 boot.img")
	writeP1Fixture(t, newBootPath, []byte("modified boot payload"))
	second := waitImageTestTask(t, svc, svc.ExportFastbootScriptPackage(previewTask.ID, []fastboot.Replacement{
		{Member: bootMember, Source: newBootPath},
	}, output, &anchor))
	if second.Status != taskqueue.StatusSucceeded {
		t.Fatalf("second script export failed: %+v", second.PublicError)
	}
	secondExport := second.ResultData.(fastbootRepackExport)

	// 3. FactoryReset must remove all exported script package directories cleanly.
	parentDir1 := filepath.Dir(exported.PackageDir)
	parentDir2 := filepath.Dir(secondExport.PackageDir)
	resetResp := svc.FactoryReset(factoryResetConfirmation)
	if !resetResp.OK {
		t.Fatalf("FactoryReset failed: %+v", resetResp.Error)
	}
	for _, dir := range []string{parentDir1, parentDir2} {
		if _, err := os.Stat(dir); !os.IsNotExist(err) {
			t.Fatalf("FactoryReset did not remove script package dir %s: %v", dir, err)
		}
	}
}
