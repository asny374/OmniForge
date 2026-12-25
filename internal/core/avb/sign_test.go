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
)

func TestSignStandalonePreservesDescriptorBytesAndPadding(t *testing.T) {
	dir := t.TempDir()
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	pkcs8, err := x509.MarshalPKCS8PrivateKey(key)
	if err != nil {
		t.Fatal(err)
	}
	keyPath := filepath.Join(dir, "签名 密钥.pem")
	putSigningFixture(t, keyPath, pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: pkcs8}))
	keyInfo, err := InspectSigningKey(keyPath)
	if err != nil || keyInfo.Bits != 2048 || keyInfo.KnownTestKey {
		t.Fatalf("unexpected signing key: %+v, %v", keyInfo, err)
	}
	const rollback uint64 = 1<<54 + 42
	raw := make([]byte, 4096)
	copy(raw, "AVB0")
	binary.BigEndian.PutUint32(raw[4:], 1)
	binary.BigEndian.PutUint64(raw[20:], 64)
	binary.BigEndian.PutUint64(raw[104:], 32)
	binary.BigEndian.PutUint64(raw[112:], rollback)
	binary.BigEndian.PutUint32(raw[124:], 7)
	binary.BigEndian.PutUint64(raw[256:], 42)
	binary.BigEndian.PutUint64(raw[264:], 16)
	copy(raw[272:], "opaque metadata")
	source := filepath.Join(dir, "原始 vbmeta.img")
	putSigningFixture(t, source, raw)
	out := filepath.Join(dir, "成品 vbmeta.img")
	res, err := SignStandalone(context.Background(), source, keyPath, keyInfo.SHA256, out, nil)
	if err != nil || res.Before.SignatureStatus != "unsigned" || res.After.SignatureStatus != "valid" ||
		res.After.Algorithm != "SHA256_RSA2048" || res.After.PublicKeySHA256 != keyInfo.SHA256 ||
		res.After.RollbackIndex != rollback || res.After.RollbackLocation != 7 || res.ImageBytes != int64(len(raw)) {
		t.Fatalf("unexpected signed result: %+v, %v", res, err)
	}
	verified, err := readStandalone(context.Background(), out)
	if err != nil || !bytes.Equal(verified.descriptors, raw[256:288]) {
		t.Fatalf("opaque descriptor changed: %v", err)
	}
	after, err := os.ReadFile(source)
	if err != nil || !bytes.Equal(raw, after) {
		t.Fatalf("source was changed: %v", err)
	}
	if _, err := SignStandalone(context.Background(), source, keyPath, "old fingerprint", out, nil); err == nil ||
		apperr.AsError(err).Code != apperr.CodeKeyInvalid {
		t.Fatalf("unexpected key was accepted: %v", err)
	}
	if _, err := SignStandalone(context.Background(), source, keyPath, keyInfo.SHA256, out, nil); err == nil {
		t.Fatal("existing output was overwritten")
	}
	after, err = os.ReadFile(out)
	if err != nil {
		t.Fatal(err)
	}
	after[len(after)-1] = 1
	putSigningFixture(t, source, after)
	rejected := filepath.Join(dir, "must-not-be-written.img")
	if _, err := SignStandalone(context.Background(), source, keyPath, keyInfo.SHA256, rejected, nil); err == nil ||
		apperr.AsError(err).Code != apperr.CodeAVBDescriptorFailed {
		t.Fatalf("nonzero appended data was accepted: %v", err)
	}
	if _, err := os.Stat(rejected); !os.IsNotExist(err) {
		t.Fatalf("invalid source left output: %v", err)
	}
}

func TestSignStandaloneAgainstAvbtool(t *testing.T) {
	fixtures := os.Getenv("OMNIFORGE_AVB_GOLDEN_DIR")
	if fixtures == "" {
		t.Skip("set OMNIFORGE_AVB_GOLDEN_DIR to the directory containing the avbtool comparison fixtures")
	}
	for _, alg := range []string{"SHA256_RSA2048", "SHA512_RSA4096", "SHA256_RSA8192"} {
		t.Run(alg, func(t *testing.T) {
			key := filepath.Join(fixtures, "testkey_rsa"+alg[len(alg)-4:]+".pem")
			info, err := InspectSigningKey(key)
			if err != nil || !info.KnownTestKey {
				t.Fatalf("AOSP test key not identified: %+v, %v", info, err)
			}
			goldenPath := filepath.Join(fixtures, alg+".img")
			want, err := os.ReadFile(goldenPath)
			if err != nil {
				t.Fatal(err)
			}
			result := filepath.Join(t.TempDir(), "signed.img")
			source := goldenPath
			if alg == "SHA256_RSA2048" {
				source = filepath.Join(fixtures, "unsigned.img")
			}
			if _, err := SignStandalone(context.Background(), source, key, info.SHA256, result, nil); err != nil {
				t.Fatal(err)
			}
			got, err := os.ReadFile(result)
			if err != nil || !bytes.Equal(got, want) {
				t.Fatalf("signed output differs from avbtool, got %d bytes and want %d bytes: %v", len(got), len(want), err)
			}
		})
	}
}

func putSigningFixture(t *testing.T, name string, content []byte) {
	t.Helper()
	if err := os.WriteFile(name, content, 0600); err != nil {
		t.Fatal(err)
	}
}
