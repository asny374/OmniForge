package avb

import (
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"encoding/pem"
	"math/big"
	"os"
	"path/filepath"
	"testing"

	"omniforge/internal/core/apperr"
)

func TestBatch52InspectSigningKeyRejectsEvenModulusAndInvalidPrimes(t *testing.T) {
	base, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(t.TempDir(), "畸形 密钥")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}

	writePEM := func(name string, key *rsa.PrivateKey) string {
		t.Helper()
		der := x509.MarshalPKCS1PrivateKey(key)
		raw := pem.EncodeToMemory(&pem.Block{Type: "RSA PRIVATE KEY", Bytes: der})
		p := filepath.Join(dir, name)
		if err := os.WriteFile(p, raw, 0o600); err != nil {
			t.Fatal(err)
		}
		return p
	}

	// 1. Even modulus N (previously panicked in ModInverse -> radix.Sub(radix, nil)).
	evenKey := *base
	evenKey.PublicKey.N = new(big.Int).Set(base.N)
	evenKey.PublicKey.N.SetBit(evenKey.PublicKey.N, 0, 0)
	evenPath := writePEM("even.pem", &evenKey)
	if _, err := InspectSigningKey(evenPath); err == nil || apperr.AsError(err).Code != apperr.CodeKeyInvalid {
		t.Fatalf("expected CodeKeyInvalid for even modulus key, got %v", err)
	}

	// 2. Odd modulus with corrupted private exponent D (fails Validate()).
	badD := *base
	badD.D = new(big.Int).Add(base.D, big.NewInt(2))
	badDPath := writePEM("bad_d.pem", &badD)
	if _, err := InspectSigningKey(badDPath); err == nil || apperr.AsError(err).Code != apperr.CodeKeyInvalid {
		t.Fatalf("expected CodeKeyInvalid for invalid RSA key, got %v", err)
	}
}
