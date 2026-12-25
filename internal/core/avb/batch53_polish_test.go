package avb

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/rsa"
	"os"
	"path/filepath"
	"testing"
)

func TestBatch53ReadTrustAnchorRejectsCorruptedMontgomeryParams(t *testing.T) {
	priv, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	pub := encodePublicKey(&priv.PublicKey)
	dir := t.TempDir()

	validPath := filepath.Join(dir, "valid.avbpubkey")
	if err := os.WriteFile(validPath, pub, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := ReadTrustAnchor(validPath); err != nil {
		t.Fatalf("expected valid AVB pubkey to pass, got %v", err)
	}

	// Corrupt n0inv (bytes 4..8).
	badN0 := append([]byte(nil), pub...)
	badN0[4] ^= 0xff
	badN0Path := filepath.Join(dir, "bad_n0inv.avbpubkey")
	if err := os.WriteFile(badN0Path, badN0, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := ReadTrustAnchor(badN0Path); err == nil {
		t.Fatalf("expected ReadTrustAnchor to reject corrupted n0inv")
	}

	// Corrupt rr (last byte).
	badRR := append([]byte(nil), pub...)
	badRR[len(badRR)-1] ^= 0x01
	badRRPath := filepath.Join(dir, "bad_rr.avbpubkey")
	if err := os.WriteFile(badRRPath, badRR, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := ReadTrustAnchor(badRRPath); err == nil {
		t.Fatalf("expected ReadTrustAnchor to reject corrupted rr")
	}
}

func TestBatch53CheckHashesInvalidDigestLengthIsMismatch(t *testing.T) {
	res, err := CheckHashes(context.Background(), bytes.NewReader([]byte("hello")), 5, []HashDescriptor{
		{Algorithm: "sha256", ImageBytes: 5, Digest: []byte{1, 2, 3}},
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(res) != 1 || res[0].Status != "mismatch" {
		t.Fatalf("expected mismatch for invalid non-empty digest length, got %+v", res)
	}
}
