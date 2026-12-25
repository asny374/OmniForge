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

func TestBatch54SignStandaloneWithFlagsRoundTripAndBounds(t *testing.T) {
	dir := t.TempDir()
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	pkcs8, err := x509.MarshalPKCS8PrivateKey(key)
	if err != nil {
		t.Fatal(err)
	}
	keyPath := filepath.Join(dir, "标志 签名密钥.pem")
	putSigningFixture(t, keyPath, pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: pkcs8}))
	keyInfo, err := InspectSigningKey(keyPath)
	if err != nil {
		t.Fatal(err)
	}

	const rollback uint64 = 1<<40 + 99
	raw := make([]byte, 4096)
	copy(raw, "AVB0")
	binary.BigEndian.PutUint32(raw[4:], 1)
	binary.BigEndian.PutUint64(raw[20:], 64)
	binary.BigEndian.PutUint64(raw[104:], 32)
	binary.BigEndian.PutUint64(raw[112:], rollback)
	binary.BigEndian.PutUint32(raw[120:], FlagNone)
	binary.BigEndian.PutUint32(raw[124:], 5)
	copy(raw[128:], "OmniForge flags test")
	binary.BigEndian.PutUint64(raw[256:], 42)
	binary.BigEndian.PutUint64(raw[264:], 16)
	copy(raw[272:], "opaque metadata")

	source := filepath.Join(dir, "原始 vbmeta.img")
	putSigningFixture(t, source, raw)

	// Invalid flags (> 3) must be rejected without creating any output file.
	for _, invalid := range []uint32{4, 8, 0xffffffff} {
		rejected := filepath.Join(dir, "invalid-flags.img")
		_, err := SignStandaloneWithFlags(context.Background(), source, keyPath, keyInfo.SHA256, invalid, rejected, nil)
		if err == nil || apperr.AsError(err).Code != apperr.CodeAVBDescriptorFailed {
			t.Fatalf("flags=%d unexpectedly accepted: %v", invalid, err)
		}
		if _, statErr := os.Stat(rejected); !os.IsNotExist(statErr) {
			t.Fatalf("invalid flags=%d left partial file: %v", invalid, statErr)
		}
	}

	// Cycle through flags 1 -> 2 -> 3 -> 0 verifying exact header bytes, descriptors, and signatures.
	prevPath := source
	prevFlags := FlagNone
	for _, tc := range []struct {
		name           string
		flags          uint32
		wantHashtree   bool
		wantVerif      bool
	}{
		{name: "flags1", flags: FlagHashtreeDisabled, wantHashtree: true, wantVerif: false},
		{name: "flags2", flags: FlagVerificationDisabled, wantHashtree: false, wantVerif: true},
		{name: "flags3", flags: FlagDisableAll, wantHashtree: true, wantVerif: true},
		{name: "flags0-restore", flags: FlagNone, wantHashtree: false, wantVerif: false},
	} {
		out := filepath.Join(dir, "成品 "+tc.name+".img")
		res, err := SignStandaloneWithFlags(context.Background(), prevPath, keyPath, keyInfo.SHA256, tc.flags, out, nil)
		if err != nil {
			t.Fatalf("%s failed: %v", tc.name, err)
		}
		if res.After.SignatureStatus != "valid" || res.After.PublicKeySHA256 != keyInfo.SHA256 {
			t.Fatalf("%s invalid signature/key: %+v", tc.name, res.After)
		}
		if res.After.Flags != tc.flags || res.After.RollbackIndex != rollback || res.After.RollbackLocation != 5 {
			t.Fatalf("%s unexpected header fields: %+v", tc.name, res.After)
		}
		if res.FlagsUpdate == nil || res.FlagsUpdate.Before != prevFlags || res.FlagsUpdate.After != tc.flags ||
			res.FlagsUpdate.HashtreeDisabled != tc.wantHashtree || res.FlagsUpdate.VerificationDisabled != tc.wantVerif ||
			!res.FlagsUpdate.FstabUntouched {
			t.Fatalf("%s unexpected FlagsUpdate: %+v", tc.name, res.FlagsUpdate)
		}
		got, err := readStandalone(context.Background(), out)
		if err != nil {
			t.Fatalf("%s readback failed: %v", tc.name, err)
		}
		if !bytes.Equal(got.descriptors, raw[256:288]) {
			t.Fatalf("%s altered descriptors", tc.name)
		}
		if !bytes.Equal(got.blocks.header[112:120], raw[112:120]) || !bytes.Equal(got.blocks.header[124:], raw[124:256]) {
			t.Fatalf("%s altered rollback/release header fields", tc.name)
		}
		if got.bytes != int64(len(raw)) {
			t.Fatalf("%s size mismatch: got %d want %d", tc.name, got.bytes, len(raw))
		}
		prevPath = out
		prevFlags = tc.flags
	}

	// Original source file must remain strictly untouched.
	afterSource, err := os.ReadFile(source)
	if err != nil || !bytes.Equal(afterSource, raw) {
		t.Fatalf("source modified: %v", err)
	}
}
