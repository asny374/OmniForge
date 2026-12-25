package app

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	"encoding/binary"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"omniforge/internal/core/sparse"
	"os"
	"path/filepath"
	"testing"

	"omniforge/internal/core/avb"
	"omniforge/internal/core/taskqueue"
)

func TestHashtreeFooterExportAgainstAvbtool(t *testing.T) {
	fixtures := os.Getenv("OMNIFORGE_AVB_TREE_GOLDEN_DIR")
	if fixtures == "" {
		t.Skip("set OMNIFORGE_AVB_TREE_GOLDEN_DIR to the avbtool hashtree fixtures")
	}
	svc, err := NewService(filepath.Join(t.TempDir(), "隔离 数据"))
	if err != nil {
		t.Fatal(err)
	}
	defer svc.Shutdown(context.Background())
	keyPath := filepath.Join(fixtures, "qa.pem")
	info, err := avb.InspectSigningKey(keyPath)
	if err != nil {
		t.Fatal(err)
	}
	saved := svc.SaveAVBKey(keyPath, info.SHA256)
	if !saved.OK {
		t.Fatal(saved.Error)
	}
	for _, algorithm := range []string{"sha1", "sha256", "sha512"} {
		variants := []string{"expected", "single"}
		if algorithm == "sha512" {
			variants = append(variants, "large")
		}
		for _, variant := range variants {
			t.Run(algorithm+"/"+variant, func(t *testing.T) {
				template := filepath.Join(fixtures, algorithm+"-source.img")
				if variant == "large" {
					template = filepath.Join(fixtures, algorithm+"-large-source.img")
				}
				payload := filepath.Join(fixtures, variant+".raw")
				want, err := os.ReadFile(filepath.Join(fixtures, algorithm+"-"+variant+".img"))
				if err != nil {
					t.Fatal(err)
				}
				task := partitionTestTask(t, svc, svc.SignPartitionAVBHashFooter(template, payload, saved.Data.Path, info.SHA256, t.TempDir()))
				if task.Status != taskqueue.StatusSucceeded {
					t.Fatalf("signing failed: %+v", task.PublicError)
				}
				result := task.ResultData.(avbSignExport)
				got, err := os.ReadFile(result.ImagePath)
				if err != nil || !bytes.Equal(got, want) {
					t.Fatalf("signed image differs from avbtool: %v", err)
				}
				report, err := os.ReadFile(result.ReportPath)
				if err != nil {
					t.Fatal(err)
				}
				var decoded avbSignExport
				if err := json.Unmarshal(report, &decoded); err != nil || decoded.Footer == nil || decoded.Footer.Hashtree == nil ||
					decoded.Footer.Hashtree.Algorithm != algorithm || decoded.Footer.Content.Status != "match" ||
					decoded.After.SignatureStatus != "valid" {
					t.Fatalf("incomplete report: %v", err)
				}
				sparseTask := partitionTestTask(t, svc, svc.SignPartitionAVBSparseFooter(template, payload, saved.Data.Path, info.SHA256, t.TempDir()))
				if sparseTask.Status != taskqueue.StatusSucceeded {
					t.Fatal(sparseTask.PublicError)
				}
				encoded := sparseTask.ResultData.(avbSignExport)
				raw := filepath.Join(t.TempDir(), "展开.raw")
				if err := sparse.UnsparseToFile(context.Background(), encoded.ImagePath, raw, nil); err != nil {
					t.Fatal(err)
				}
				expanded, err := os.ReadFile(raw)
				if err != nil || !bytes.Equal(expanded, want) {
					t.Fatalf("expanded sparse differs from avbtool: %v", err)
				}
				data, err := os.ReadFile(encoded.ImagePath)
				if err != nil || !encoded.Footer.Sparse || encoded.Footer.LogicalSHA256 != result.ImageSHA256 || encoded.ImageSHA256 != fmt.Sprintf("%x", sha256.Sum256(data)) || encoded.ImageBytes != int64(len(data)) {
					t.Fatal("incorrect sparse result")
				}
				for offset := 28; offset < len(data); {
					if binary.LittleEndian.Uint16(data[offset:]) == sparse.ChunkTypeDontCare {
						t.Fatal("skipped signed bytes")
					}
					offset += int(binary.LittleEndian.Uint32(data[offset+8:]))
				}
			})
		}
	}
}

func TestPartitionHashFooterSigningExport(t *testing.T) {
	fixtures := os.Getenv("OMNIFORGE_AVB_GOLDEN_DIR")
	if fixtures == "" {
		t.Skip("set OMNIFORGE_AVB_GOLDEN_DIR to the avbtool comparison fixtures")
	}
	ctx := context.Background()
	svc, err := NewService(filepath.Join(t.TempDir(), "程序 数据"))
	if err != nil {
		t.Fatal(err)
	}
	defer svc.Shutdown(ctx)
	source := filepath.Join(fixtures, "boot-source.img")
	payload := filepath.Join(fixtures, "boot-edited.raw")
	keyPath := filepath.Join(fixtures, "testkey_rsa4096.pem")
	info, err := avb.InspectSigningKey(keyPath)
	if err != nil {
		t.Fatal(err)
	}
	outputRoot := filepath.Join(t.TempDir(), "自选 输出")
	task := partitionTestTask(t, svc, svc.SignPartitionAVBHashFooter(source, payload, keyPath, info.SHA256, outputRoot))
	result, ok := task.ResultData.(avbSignExport)
	if !ok || task.Status != taskqueue.StatusSucceeded || result.Footer == nil || result.Footer.Content.Status != "match" ||
		result.PayloadPath != payload || !result.Key.KnownTestKey || pathIdentity(filepath.Dir(result.OutputDir)) != pathIdentity(outputRoot) {
		t.Fatalf("Footer signing task failed: %+v, %+v", task.PublicError, result)
	}
	report, err := os.ReadFile(result.ReportPath)
	if err != nil {
		t.Fatal(err)
	}
	var saved avbSignExport
	if err := json.Unmarshal(report, &saved); err != nil || saved.Footer == nil || saved.Footer.Partition != "boot" ||
		saved.Footer.PayloadSHA256 == "" || saved.Key.SHA256 != info.SHA256 || bytes.Contains(report, []byte(filepath.Base(keyPath))) {
		t.Fatalf("incomplete signing report: %+v, %v", saved, err)
	}
	reset := svc.FactoryReset(factoryResetConfirmation)
	if !reset.OK {
		t.Fatalf("factory reset failed: %+v", reset.Error)
	}
	for _, removed := range []string{result.OutputDir, result.ReportDir} {
		if _, err := os.Stat(removed); !os.IsNotExist(err) {
			t.Fatalf("factory reset left %q: %v", removed, err)
		}
	}
}

func TestVBMetaPartitionHashUpdateExport(t *testing.T) {
	fixtures := os.Getenv("OMNIFORGE_AVB_GOLDEN_DIR")
	if fixtures == "" {
		t.Skip("set OMNIFORGE_AVB_GOLDEN_DIR to the avbtool comparison fixtures")
	}
	ctx := context.Background()
	svc, err := NewService(filepath.Join(t.TempDir(), "程序 数据"))
	if err != nil {
		t.Fatal(err)
	}
	defer svc.Shutdown(ctx)
	source := filepath.Join(fixtures, "vbmeta-parent-original.img")
	preview := partitionTestTask(t, svc, svc.InspectVBMetaForSigning(source))
	metadata, ok := preview.ResultData.(avb.ImageInspection)
	if !ok || preview.Status != taskqueue.StatusSucceeded || preview.Kind != "avb_sign_preview" ||
		metadata.Metadata == nil || len(metadata.Metadata.Descriptors) < 2 {
		t.Fatalf("unexpected signing preview: %+v", preview)
	}
	key := filepath.Join(fixtures, "testkey_rsa2048.pem")
	info, err := avb.InspectSigningKey(key)
	if err != nil {
		t.Fatal(err)
	}
	replacement := filepath.Join(fixtures, "boot-expected.img")
	output := filepath.Join(t.TempDir(), "自选 导出")
	task := partitionTestTask(t, svc, svc.UpdateVBMetaPartitionHash(source, "boot", replacement, key, info.SHA256, output))
	result, ok := task.ResultData.(avbSignExport)
	if !ok || task.Status != taskqueue.StatusSucceeded || result.HashUpdate == nil ||
		result.HashUpdate.Partition != "boot" || !result.HashUpdate.FooterVerified || result.After.SignatureStatus != "valid" ||
		pathIdentity(filepath.Dir(result.OutputDir)) != pathIdentity(output) {
		t.Fatalf("vbmeta update failed: %+v, %+v", task.PublicError, result)
	}
	data, err := os.ReadFile(result.ReportPath)
	if err != nil {
		t.Fatal(err)
	}
	var saved avbSignExport
	if err := json.Unmarshal(data, &saved); err != nil || saved.HashUpdate == nil ||
		saved.HashUpdate.ReplacementDigest != result.HashUpdate.ReplacementDigest || saved.PayloadPath != replacement {
		t.Fatalf("unexpected saved report: %+v, %v", saved, err)
	}
}

func TestStandaloneVBMetaSigningReportAndFactoryReset(t *testing.T) {
	ctx := context.Background()
	svc, err := NewService(filepath.Join(t.TempDir(), "程序 数据"))
	if err != nil {
		t.Fatal(err)
	}
	defer svc.Shutdown(ctx)
	dir := filepath.Join(t.TempDir(), "文件 中文")
	if err := os.Mkdir(dir, 0755); err != nil {
		t.Fatal(err)
	}
	source := filepath.Join(dir, "原版 vbmeta.img")
	image := make([]byte, 256)
	copy(image, "AVB0")
	binary.BigEndian.PutUint32(image[4:], 1)
	if err := os.WriteFile(source, image, 0644); err != nil {
		t.Fatal(err)
	}
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	keyPath := filepath.Join(dir, "测试夹具 私钥.pem")
	private := pem.EncodeToMemory(&pem.Block{Type: "RSA PRIVATE KEY", Bytes: x509.MarshalPKCS1PrivateKey(key)})
	if err := os.WriteFile(keyPath, private, 0600); err != nil {
		t.Fatal(err)
	}
	info, err := avb.InspectSigningKey(keyPath)
	if err != nil {
		t.Fatal(err)
	}
	output := filepath.Join(dir, "自选 成品")
	signed := partitionTestTask(t, svc, svc.SignStandaloneVBMeta(source, keyPath, info.SHA256, output))
	result, ok := signed.ResultData.(avbSignExport)
	if !ok || signed.Status != taskqueue.StatusSucceeded || result.After.SignatureStatus != "valid" ||
		result.After.PublicKeySHA256 != info.SHA256 || pathIdentity(filepath.Dir(result.OutputDir)) != pathIdentity(output) {
		t.Fatalf("signing task failed: %+v, %+v", signed.PublicError, result)
	}
	report, err := os.ReadFile(result.ReportPath)
	if err != nil || bytes.Contains(report, []byte(filepath.Base(keyPath))) || bytes.Contains(report, []byte("PRIVATE KEY")) ||
		!bytes.Contains(report, []byte(info.SHA256)) {
		t.Fatalf("unexpected signing report at %q: %v", result.ReportPath, err)
	}
	if pathIdentity(filepath.Dir(result.ReportDir)) != pathIdentity(filepath.Join(svc.dataRoot, "avb-signing-reports")) {
		t.Fatalf("report did not stay in program data: %q", result.ReportDir)
	}
	reset := svc.FactoryReset(factoryResetConfirmation)
	if !reset.OK {
		t.Fatalf("factory reset failed: %+v", reset.Error)
	}
	for _, generated := range []string{result.OutputDir, result.ReportDir} {
		if _, err := os.Stat(generated); !os.IsNotExist(err) {
			t.Fatalf("factory reset left %q: %v", generated, err)
		}
	}
	for path, want := range map[string][]byte{source: image, keyPath: private} {
		got, err := os.ReadFile(path)
		if err != nil || !bytes.Equal(got, want) {
			t.Fatalf("input changed: %q (%v)", path, err)
		}
	}
}
