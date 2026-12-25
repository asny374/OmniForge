package avb

import (
	"bytes"
	"crypto"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"encoding/binary"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
)

func TestVBMetaChecksEmbeddedSignatureAndReadsDescriptors(t *testing.T) {
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	put32, put64 := binary.BigEndian.PutUint32, binary.BigEndian.PutUint64
	var header [256]byte
	copy(header[:], "AVB0")
	put32(header[4:], 1)
	put32(header[28:], 1)
	put64(header[40:], 32)
	put64(header[48:], 32)
	put64(header[56:], 256)
	put64(header[112:], 1<<63+5)
	put32(header[124:], 3)

	hash := testDescriptor(2, 116, 40, "boot", nil)
	hashtree := testDescriptor(1, 164, 88, "system", nil)
	linkedKey := []byte("fixture linked key")
	chain := testDescriptor(4, 76, 4, "vbmeta_system", linkedKey)
	put32(chain[16:], 5)
	put32(chain[16+12:], 1)
	descriptors := append(append(hash, hashtree...), chain...)
	put64(header[104:], uint64(len(descriptors)))
	pub := encodePublicKey(&key.PublicKey)
	put64(header[64:], uint64(len(descriptors)))
	put64(header[72:], uint64(len(pub)))
	aux := make([]byte, (len(descriptors)+len(pub)+63)&^63)
	copy(aux, descriptors)
	copy(aux[len(descriptors):], pub)
	put64(header[20:], uint64(len(aux)))
	auth := make([]byte, 320)
	put64(header[12:], uint64(len(auth)))
	sum := sha256.Sum256(append(header[:], aux...))
	signature, err := rsa.SignPKCS1v15(nil, key, crypto.SHA256, sum[:])
	if err != nil {
		t.Fatal(err)
	}
	copy(auth, sum[:])
	copy(auth[32:], signature)
	encoded := append(append(header[:], auth...), aux...)
	result, err := ReadVBMeta(bytes.NewReader(encoded))
	if err != nil || result.SignatureStatus != "valid" || result.Algorithm != "SHA256_RSA2048" ||
		result.RollbackIndex != 1<<63+5 || result.RollbackLocation != 3 || len(result.Descriptors) != 3 {
		t.Fatalf("signed vbmeta not read: %+v, %v", result, err)
	}
	anchorFile := filepath.Join(t.TempDir(), "公钥.avbpubkey")
	if err := os.WriteFile(anchorFile, pub, 0644); err != nil {
		t.Fatal(err)
	}
	anchor, err := ReadTrustAnchor(anchorFile)
	if err != nil || anchor.Bits != 2048 || anchor.SHA256 != result.PublicKeySHA256 {
		t.Fatalf("independent AVB public key did not match signed metadata: %+v (%v)", anchor, err)
	}
	if err := os.WriteFile(anchorFile, append(pub, 0), 0644); err != nil {
		t.Fatal(err)
	}
	if _, err := ReadTrustAnchor(anchorFile); err == nil {
		t.Fatal("wrong AVB key length accepted")
	}
	ref := result.Descriptors[2]
	if result.Descriptors[0].Partition != "boot" || result.Descriptors[1].Partition != "system" ||
		ref.Kind != "chain" || ref.Partition != "vbmeta_system" || ref.RollbackLocation == nil ||
		*ref.RollbackLocation != 5 || ref.UsesAB || ref.PublicKeySHA256 == "" {
		t.Fatalf("unexpected partition declarations: %+v", result.Descriptors)
	}
	data, err := json.Marshal(result)
	if err != nil || !bytes.Contains(data, []byte(`"rollbackIndex":"9223372036854775813"`)) {
		t.Fatalf("rollback index was not encoded without precision loss: %s (%v)", data, err)
	}

	encoded[256+32] ^= 1
	tampered, err := ReadVBMeta(bytes.NewReader(encoded))
	if err != nil || tampered.SignatureStatus != "invalid" {
		t.Fatalf("tampered signature accepted: %+v, %v", tampered, err)
	}
	put64(encoded[96:], ^uint64(0))
	if _, err := ReadVBMeta(bytes.NewReader(encoded)); err == nil {
		t.Fatal("overflowing descriptor offset accepted")
	}
	if _, err := ReadVBMeta(bytes.NewReader(encoded[:255])); err == nil {
		t.Fatal("short header accepted")
	}
}

func testDescriptor(tag uint64, fixed, nameAt int, partition string, tail []byte) []byte {
	size := (fixed + len(partition) + len(tail) + 7) &^ 7
	data := make([]byte, 16+size)
	binary.BigEndian.PutUint64(data, tag)
	binary.BigEndian.PutUint64(data[8:], uint64(size))
	binary.BigEndian.PutUint32(data[16+nameAt:], uint32(len(partition)))
	binary.BigEndian.PutUint32(data[16+nameAt+4:], uint32(len(tail)))
	copy(data[16+fixed:], partition)
	copy(data[16+fixed+len(partition):], tail)
	return data
}
