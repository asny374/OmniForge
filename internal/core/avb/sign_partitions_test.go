package avb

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

	"omniforge/internal/core/apperr"
	"omniforge/internal/core/sparse"
)

func TestSignWithPartitionHashTargetsOnlySelectedDescriptor(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	private, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	keyPath := filepath.Join(dir, "测试 密钥.pem")
	putSigningFixture(t, keyPath, pem.EncodeToMemory(&pem.Block{Type: "RSA PRIVATE KEY", Bytes: x509.MarshalPKCS1PrivateKey(private)}))
	key, err := loadSigningKey(keyPath)
	if err != nil {
		t.Fatal(err)
	}
	bootPath := filepath.Join(dir, "原始 boot.img")
	putSigningFixture(t, bootPath, hashFooterFixture(t, key, bytes.Repeat([]byte("original"), 521)))
	child, err := readHashFooter(ctx, bootPath, nil)
	if err != nil {
		t.Fatal(err)
	}
	other := bytes.Replace(child.descriptors, []byte("boot"), []byte("misc"), 1)
	template := standaloneImage{descriptors: append(bytes.Clone(other), child.descriptors...)}
	copy(template.blocks.header[:], "AVB0")
	binary.BigEndian.PutUint32(template.blocks.header[4:], 1)
	binary.BigEndian.PutUint64(template.blocks.header[112:], 4321)
	binary.BigEndian.PutUint32(template.blocks.header[124:], 9)
	blocks, err := signBlocks(template, key)
	if err != nil {
		t.Fatal(err)
	}
	sourcePath := filepath.Join(dir, "原版 vbmeta.img")
	source, err := os.Create(sourcePath)
	if err != nil {
		t.Fatal(err)
	}
	if err := writeSigned(source, blocks, 4096); err != nil {
		t.Fatal(err)
	}
	if err := source.Close(); err != nil {
		t.Fatal(err)
	}
	original, err := os.ReadFile(sourcePath)
	if err != nil {
		t.Fatal(err)
	}
	payload := bytes.Repeat([]byte("new contents"), 735)
	rawPath := filepath.Join(dir, "修改分区.raw")
	putSigningFixture(t, rawPath, payload)
	footerPath := filepath.Join(dir, "新签 boot.img")
	putSigningFixture(t, footerPath, hashFooterFixture(t, key, payload))
	sparsePath := filepath.Join(dir, "稀疏 boot.img")
	if err := sparse.SparseFromFile(ctx, footerPath, sparsePath, 4096, nil); err != nil {
		t.Fatal(err)
	}
	var digest string
	for _, name := range []string{rawPath, sparsePath} {
		output := filepath.Join(t.TempDir(), "vbmeta.img")
		result, err := SignWithPartitionHash(ctx, sourcePath, "boot", name, keyPath, key.info.SHA256, output, nil)
		if err != nil || result.HashUpdate == nil || result.HashUpdate.Sparse != (name == sparsePath) ||
			result.HashUpdate.FooterVerified != (name == sparsePath) || result.HashUpdate.ReplacementBytes != uint64(len(payload)) ||
			result.HashUpdate.OriginalDigest == result.HashUpdate.ReplacementDigest || result.After.SignatureStatus != "valid" ||
			result.After.RollbackIndex != 4321 || result.After.RollbackLocation != 9 {
			t.Fatalf("unexpected signed result: %+v (%v)", result, err)
		}
		actual, err := readStandalone(ctx, output)
		if err != nil || !bytes.HasPrefix(actual.descriptors, other) {
			t.Fatalf("unrelated descriptor changed: %v", err)
		}
		if name == rawPath {
			digest = result.HashUpdate.ReplacementDigest
		} else if result.HashUpdate.ReplacementDigest != digest {
			t.Fatal("Sparse and Raw paths hashed different logical payloads")
		}
	}
	after, err := os.ReadFile(sourcePath)
	if err != nil || !bytes.Equal(original, after) {
		t.Fatalf("original vbmeta changed: %v", err)
	}

	damaged := hashFooterFixture(t, key, payload)
	damaged[0] ^= 1
	badPath := filepath.Join(dir, "内容损坏.img")
	putSigningFixture(t, badPath, damaged)
	for _, item := range []struct{ partition, payload string }{{"boot", badPath}, {"missing", rawPath}, {"misc", footerPath}} {
		output := filepath.Join(t.TempDir(), "not-created.img")
		if _, err := SignWithPartitionHash(ctx, sourcePath, item.partition, item.payload, keyPath, key.info.SHA256, output, nil); err == nil ||
			apperr.AsError(err).Code != apperr.CodeAVBDescriptorFailed {
			t.Fatalf("invalid partition or Footer accepted: %v", err)
		}
		if _, err := os.Stat(output); !os.IsNotExist(err) {
			t.Fatalf("failure produced output: %v", err)
		}
	}
	ambiguous := child.info
	ambiguous.Descriptors = append(ambiguous.Descriptors, Descriptor{Kind: "chain", Partition: "boot"})
	if _, err := findPartitionHash(ambiguous, "boot"); err == nil {
		t.Fatal("ambiguous descriptor accepted")
	}
}

func TestSignWithPartitionHashAgainstAvbtool(t *testing.T) {
	fixtures := os.Getenv("OMNIFORGE_AVB_GOLDEN_DIR")
	if fixtures == "" {
		t.Skip("set OMNIFORGE_AVB_GOLDEN_DIR to the avbtool comparison fixtures")
	}
	keyPath := filepath.Join(fixtures, "testkey_rsa2048.pem")
	info, err := InspectSigningKey(keyPath)
	if err != nil {
		t.Fatal(err)
	}
	output := filepath.Join(t.TempDir(), "updated.img")
	report, err := SignWithPartitionHash(context.Background(), filepath.Join(fixtures, "vbmeta-parent-original.img"), "boot",
		filepath.Join(fixtures, "boot-expected.img"), keyPath, info.SHA256, output, nil)
	if err != nil || report.HashUpdate == nil || !report.HashUpdate.FooterVerified {
		t.Fatalf("avbtool fixture update failed: %+v (%v)", report, err)
	}
	got, err := os.ReadFile(output)
	if err != nil {
		t.Fatal(err)
	}
	want, err := os.ReadFile(filepath.Join(fixtures, "vbmeta-parent-expected.img"))
	if err != nil || !bytes.Equal(got, want) {
		t.Fatalf("updated vbmeta differs from avbtool, got %d bytes and want %d bytes: %v", len(got), len(want), err)
	}
}
