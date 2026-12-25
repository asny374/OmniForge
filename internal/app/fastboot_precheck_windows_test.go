package app

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"encoding/binary"
	"encoding/pem"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"omniforge/internal/core/avb"
	"omniforge/internal/core/fastboot"
	"omniforge/internal/core/taskqueue"
)

func TestFastbootP1ReportSignsAndRechecksTrustedHash(t *testing.T) {
	root := t.TempDir()
	dataRoot, output := filepath.Join(root, "程序 数据"), filepath.Join(root, "自选 位置")
	svc, err := NewService(dataRoot)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { svc.Shutdown(context.Background()) })
	keyPath := filepath.Join(root, "私钥.pem")
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	writeP1Fixture(t, keyPath, pem.EncodeToMemory(&pem.Block{Type: "RSA PRIVATE KEY", Bytes: x509.MarshalPKCS1PrivateKey(key)}))
	info, err := avb.InspectSigningKey(keyPath)
	if err != nil {
		t.Fatal(err)
	}
	vendor, err := os.ReadFile(makePartitionTestImage(t))
	if err != nil {
		t.Fatal(err)
	}
	unsigned, signed := filepath.Join(root, "unsigned.img"), filepath.Join(root, "signed.img")
	writeP1Fixture(t, unsigned, fixtureVBMeta(t, 4, vendor))
	if _, err := avb.SignStandalone(context.Background(), unsigned, keyPath, info.SHA256, signed, nil); err != nil {
		t.Fatal(err)
	}
	meta, err := os.ReadFile(signed)
	if err != nil {
		t.Fatal(err)
	}
	public := 256 + binary.BigEndian.Uint64(meta[12:]) + binary.BigEndian.Uint64(meta[64:])
	publicBytes := binary.BigEndian.Uint64(meta[72:])
	anchorPath := filepath.Join(root, "公钥.avbpubkey")
	writeP1Fixture(t, anchorPath, meta[public:public+publicBytes])
	anchor, err := avb.ReadTrustAnchor(anchorPath)
	if err != nil || anchor.SHA256 != info.SHA256 {
		t.Fatalf("fixture anchor mismatch: %v, %+v", err, anchor)
	}
	const boot, vbmeta, system = "rom/images/boot.img", "rom/images/vbmeta.img", "rom/images/system.img"
	systemData, _ := fixtureSystemHashtree()
	source := filepath.Join(root, "签名 线刷包.tgz")
	writeP1Archive(t, source, map[string][]byte{boot: []byte("old boot"), vbmeta: meta, system: systemData, "rom/images/vendor.img": vendor})
	preview := waitImageTestTask(t, svc, svc.PreviewFastboot(source))
	if preview.Status != taskqueue.StatusSucceeded {
		t.Fatal(preview.PublicError)
	}
	newBoot := filepath.Join(root, "修改 boot.img")
	updated := []byte("updated boot data")
	writeP1Fixture(t, newBoot, updated)
	changes := []fastboot.Replacement{{Member: boot, Source: newBoot}}
	if svc.PrecheckFastbootReplacements(preview.ID, changes, output, nil).OK {
		t.Fatal("P1 precheck accepted no trusted key")
	}
	precheckID, checked := runP1Test(t, svc, preview.ID, changes, output, anchor)
	if !checked.Blocked || len(checked.HashRepairs) != 1 || checked.HashRepairs[0].Partition != "boot" || checked.HashRepairs[0].VBMeta != vbmeta ||
		pathIdentity(filepath.Dir(checked.ReportDir)) != pathIdentity(filepath.Join(dataRoot, "fastboot-reports")) {
		t.Fatalf("missing actionable P1 report: %+v", checked)
	}
	if entries, err := os.ReadDir(output); err != nil || len(entries) != 0 {
		t.Fatalf("precheck generated files in project directory: %v %v", entries, err)
	}
	if svc.SignFastbootHashRepair(precheckID, 0, keyPath, strings.Repeat("0", 64), output).OK {
		t.Fatal("P1 repair accepted the wrong key fingerprint")
	}
	writeP1Fixture(t, newBoot, bytes.Repeat([]byte{'x'}, len(updated)))
	stale := waitImageTestTask(t, svc, svc.SignFastbootHashRepair(precheckID, 0, keyPath, info.SHA256, output))
	if stale.Status != taskqueue.StatusFailed || !strings.Contains(stale.PublicError.UserMessage, "指纹不一致") {
		t.Fatalf("P1 repair accepted stale payload: %+v", stale)
	}
	writeP1Fixture(t, newBoot, updated)
	result := signP1Test(t, svc, precheckID, keyPath, info.SHA256, output)
	if result.VBMeta != vbmeta || result.HashUpdate == nil || result.HashUpdate.Partition != "boot" || result.After.PublicKeySHA256 != anchor.SHA256 {
		t.Fatalf("wrong signing output: %+v", result)
	}
	report, err := os.ReadFile(result.ReportPath)
	if err != nil || bytes.Contains(report, []byte(filepath.Base(keyPath))) {
		t.Fatalf("signing report contains private key filename: %v", err)
	}
	changes = append(changes, fastboot.Replacement{Member: vbmeta, Source: result.ImagePath})
	_, after := runP1Test(t, svc, preview.ID, changes, output, anchor)
	if after.Blocked || len(after.HashRepairs) != 0 {
		t.Fatalf("signed hash still fails P1: %+v", after)
	}
	writeP1Fixture(t, newBoot, []byte("second updated boot"))
	secondID, second := runP1Test(t, svc, preview.ID, changes, output, anchor)
	if !second.Blocked || len(second.HashRepairs) != 1 || second.HashRepairs[0].Template != result.ImagePath {
		t.Fatalf("precheck lost the currently selected vbmeta template: %+v", second)
	}
	saved := svc.SaveAVBKey(keyPath, info.SHA256)
	if !saved.OK {
		t.Fatal(saved.Error)
	}
	secondResult := signP1Test(t, svc, secondID, saved.Data.Path, info.SHA256, output)
	changes[1].Source = secondResult.ImagePath
	repacked := waitImageTestTask(t, svc, svc.RepackFastbootWithTrust(preview.ID, changes, output, true, &anchor))
	if repacked.Status != taskqueue.StatusSucceeded {
		t.Fatalf("signed replacements failed export validation: %+v", repacked.PublicError)
	}
	systemData[0] ^= 1
	newSystem := filepath.Join(root, "修改 system.img")
	writeP1Fixture(t, newSystem, systemData)
	_, tree := runP1Test(t, svc, preview.ID, []fastboot.Replacement{{Member: system, Source: newSystem}}, output, anchor)
	if !tree.Blocked || len(tree.HashRepairs) != 0 {
		t.Fatalf("hashtree regression was misclassified as a simple hash: %+v", tree)
	}
	if reply := svc.FactoryReset(factoryResetConfirmation); !reply.OK {
		t.Fatal(reply.Error)
	}
	for _, dir := range []string{checked.ReportDir, result.OutputDir, result.ReportDir, secondResult.OutputDir, saved.Data.Path} {
		if _, err := os.Stat(dir); !os.IsNotExist(err) {
			t.Fatalf("reset left generated P1 output %s: %v", dir, err)
		}
	}
	for _, path := range []string{source, newBoot, keyPath} {
		if _, err := os.Stat(path); err != nil {
			t.Fatalf("reset touched a signing input: %v", err)
		}
	}
}

func runP1Test(t *testing.T, svc *Service, preview string, selected []fastboot.Replacement, output string, anchor avb.TrustAnchor) (string, fastbootPrecheckExport) {
	t.Helper()
	task := waitImageTestTask(t, svc, svc.PrecheckFastbootReplacements(preview, selected, output, &anchor))
	if task.Status != taskqueue.StatusSucceeded {
		t.Fatalf("P1 test did not return a report: %+v", task.PublicError)
	}
	return task.ID, task.ResultData.(fastbootPrecheckExport)
}

func signP1Test(t *testing.T, svc *Service, precheck, keyPath, keySHA, output string) avbSignExport {
	t.Helper()
	task := waitImageTestTask(t, svc, svc.SignFastbootHashRepair(precheck, 0, keyPath, keySHA, output))
	if task.Status != taskqueue.StatusSucceeded {
		t.Fatalf("P1 test signing task failed: %+v", task.PublicError)
	}
	return task.ResultData.(avbSignExport)
}

func writeP1Fixture(t *testing.T, path string, data []byte) {
	t.Helper()
	if err := os.WriteFile(path, data, 0600); err != nil {
		t.Fatal(err)
	}
}

func writeP1Archive(t *testing.T, path string, members map[string][]byte) {
	t.Helper()
	var data bytes.Buffer
	gz := gzip.NewWriter(&data)
	archive := tar.NewWriter(gz)
	members["rom/flash_all.bat"] = []byte("rem synthetic fixture\n")
	for name, payload := range members {
		if err := archive.WriteHeader(&tar.Header{Name: name, Size: int64(len(payload)), Mode: 0644}); err != nil {
			t.Fatal(err)
		}
		if _, err := archive.Write(payload); err != nil {
			t.Fatal(err)
		}
	}
	if err := archive.Close(); err != nil {
		t.Fatal(err)
	}
	if err := gz.Close(); err != nil {
		t.Fatal(err)
	}
	writeP1Fixture(t, path, data.Bytes())
}
