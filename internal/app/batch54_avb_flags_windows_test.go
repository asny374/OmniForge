//go:build windows

package app

import (
	"context"
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"encoding/binary"
	"encoding/json"
	"encoding/pem"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"omniforge/internal/core/avb"
	"omniforge/internal/core/fastboot"
	"omniforge/internal/core/taskqueue"
)

func TestBatch54StandaloneVBMetaFlagsAndFastbootFlagsEndToEnd(t *testing.T) {
	root := t.TempDir()
	dataRoot := filepath.Join(root, "程序 数据")
	output := filepath.Join(root, "自选 工程目录")
	svc, err := NewService(dataRoot)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { svc.Shutdown(context.Background()) })

	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	keyPath := filepath.Join(root, "主签名 私钥.pem")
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

	// 1. Test standalone SignStandaloneVBMetaWithFlags (invalid rejected, valid flags=2 + restore flags=0 verified).
	if resp := svc.SignStandaloneVBMetaWithFlags(signed, keyPath, keyInfo.SHA256, 4, output); resp.OK {
		t.Fatal("SignStandaloneVBMetaWithFlags accepted invalid flags=4")
	}
	flagsTask := waitImageTestTask(t, svc, svc.SignStandaloneVBMetaWithFlags(signed, keyPath, keyInfo.SHA256, avb.FlagVerificationDisabled, output))
	if flagsTask.Status != taskqueue.StatusSucceeded {
		t.Fatalf("SignStandaloneVBMetaWithFlags failed: %+v", flagsTask.PublicError)
	}
	flagsExport := flagsTask.ResultData.(avbSignExport)
	if flagsExport.After.Flags != avb.FlagVerificationDisabled || flagsExport.FlagsUpdate == nil ||
		flagsExport.FlagsUpdate.Before != 0 || flagsExport.FlagsUpdate.After != 2 || !flagsExport.FlagsUpdate.FstabUntouched {
		t.Fatalf("unexpected standalone flags export: %+v", flagsExport)
	}
	reportBytes, err := os.ReadFile(flagsExport.ReportPath)
	if err != nil {
		t.Fatal(err)
	}
	var decodedReport map[string]any
	if err := json.Unmarshal(reportBytes, &decodedReport); err != nil || decodedReport["flagsUpdate"] == nil {
		t.Fatalf("missing flagsUpdate in JSON report: %v %s", err, string(reportBytes))
	}

	// Restore flags=0 via standalone API.
	restoreTask := waitImageTestTask(t, svc, svc.SignStandaloneVBMetaWithFlags(flagsExport.ImagePath, keyPath, keyInfo.SHA256, avb.FlagNone, output))
	if restoreTask.Status != taskqueue.StatusSucceeded {
		t.Fatalf("restore flags=0 failed: %+v", restoreTask.PublicError)
	}
	restoreExport := restoreTask.ResultData.(avbSignExport)
	if restoreExport.After.Flags != 0 || restoreExport.FlagsUpdate == nil || restoreExport.FlagsUpdate.Before != 2 || restoreExport.FlagsUpdate.After != 0 {
		t.Fatalf("unexpected restore flags export: %+v", restoreExport)
	}

	// 2. End-to-end Fastboot AVB --flags flow: unchained cust + in-chain boot -> SignFastbootFlagsRepair -> RepackFastbootWithTrust.
	meta, err := os.ReadFile(signed)
	if err != nil {
		t.Fatal(err)
	}
	pubOff := 256 + binary.BigEndian.Uint64(meta[12:]) + binary.BigEndian.Uint64(meta[64:])
	pubLen := binary.BigEndian.Uint64(meta[72:])
	anchorPath := filepath.Join(root, "可信公钥.avbpubkey")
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
	archivePath := filepath.Join(root, "小米 线刷包.tgz")
	writeP1Archive(t, archivePath, map[string][]byte{
		bootMember:            []byte("old boot"),
		custMember:            []byte("old cust"),
		vbmetaMember:          meta,
		systemMember:          systemData,
		"rom/images/vendor.img": vendor,
	})

	previewTask := waitImageTestTask(t, svc, svc.PreviewFastboot(archivePath))
	if previewTask.Status != taskqueue.StatusSucceeded {
		t.Fatalf("PreviewFastboot failed: %+v", previewTask.PublicError)
	}

	newBoot := filepath.Join(root, "修改 boot.img")
	newCust := filepath.Join(root, "修改 cust.img")
	writeP1Fixture(t, newBoot, []byte("new boot payload"))
	writeP1Fixture(t, newCust, []byte("new cust payload"))
	changes := []fastboot.Replacement{
		{Member: bootMember, Source: newBoot},
		{Member: custMember, Source: newCust},
	}

	// Sign --flags 2 via standalone fastboot flags repair endpoint.
	if resp := svc.SignFastbootFlagsRepair(previewTask.ID, changes, vbmetaMember, avb.FlagNone, keyPath, keyInfo.SHA256, output); resp.OK {
		t.Fatal("SignFastbootFlagsRepair accepted flags=0")
	}
	flagsSignTask := waitImageTestTask(t, svc, svc.SignFastbootFlagsRepair(previewTask.ID, changes, vbmetaMember, avb.FlagVerificationDisabled, keyPath, keyInfo.SHA256, output))
	if flagsSignTask.Status != taskqueue.StatusSucceeded {
		t.Fatalf("SignFastbootFlagsRepair failed: %+v", flagsSignTask.PublicError)
	}
	flagsSignExport := flagsSignTask.ResultData.(avbSignExport)
	if flagsSignExport.VBMeta != vbmetaMember || flagsSignExport.After.Flags != avb.FlagVerificationDisabled {
		t.Fatalf("unexpected fastboot flags export: %+v", flagsSignExport)
	}

	withFlags := append(slices.Clone(changes), fastboot.Replacement{Member: vbmetaMember, Source: flagsSignExport.ImagePath})

	// RepackFastbootWithTrust succeeds directly and records AVB baseline info.
	repackTask := waitImageTestTask(t, svc, svc.RepackFastbootWithTrust(previewTask.ID, withFlags, output, &anchor))
	if repackTask.Status != taskqueue.StatusSucceeded {
		t.Fatalf("RepackFastbootWithTrust failed: %+v", repackTask.PublicError)
	}
	repackExport := repackTask.ResultData.(fastbootRepackExport)
	if len(repackExport.AVB.Baseline) == 0 {
		t.Fatalf("expected AVB baseline report in repack result: %+v", repackExport.AVB)
	}
}
