package avb

import (
	"bytes"
	"context"
	"crypto/sha1"
	"crypto/sha256"
	"encoding/binary"
	"os"
	"path/filepath"
	"testing"
)

func TestHashtreeChecksDataStoredLevelsAndRoot(t *testing.T) {
	const block = 4096
	data := bytes.Repeat([]byte{0x61}, 130*block)
	salt := []byte("fixture")
	sum := func(p []byte) [32]byte {
		return sha256.Sum256(append(append([]byte(nil), salt...), p...))
	}
	// 130 data blocks require two leaf blocks and one root-most block.
	leaves, top := make([]byte, 2*block), make([]byte, block)
	for i := 0; i < 130; i++ {
		digest := sum(data[i*block : (i+1)*block])
		copy(leaves[i*32:], digest[:])
	}
	for i := 0; i < 2; i++ {
		digest := sum(leaves[i*block : (i+1)*block])
		copy(top[i*32:], digest[:])
	}
	root := sum(top)
	image := append(append(append([]byte(nil), data...), top...), leaves...)
	spec := HashtreeDescriptor{
		HashDescriptor: HashDescriptor{Algorithm: "sha256", ImageBytes: uint64(len(data)), Salt: salt, Digest: root[:]},
		Version:        1, TreeOffset: uint64(len(data)), TreeBytes: 3 * block, DataBlockSize: block, HashBlockSize: block,
	}
	check := func(image []byte, spec HashtreeDescriptor, want string) {
		t.Helper()
		got, err := CheckHashtree(context.Background(), bytes.NewReader(image), int64(len(image)), spec)
		if err != nil || got.Status != want {
			t.Fatalf("want %s: %+v (%v)", want, got, err)
		}
	}
	check(image, spec, "match")
	image[10] ^= 1
	check(image, spec, "mismatch")
	image[10] ^= 1
	image[len(image)-1] ^= 1
	check(image, spec, "mismatch")
	image[len(image)-1] ^= 1
	root[0] ^= 1
	check(image, spec, "mismatch")
	root[0] ^= 1
	bad := spec
	bad.TreeOffset = ^uint64(0)
	check(image, bad, "mismatch")
	bad = spec
	bad.TreeBytes = 0
	check(image, bad, "unchecked")
	copy(image[len(data):], "ZeRoHaSH")
	check(image, spec, "unchecked")

	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	copy(image[len(data):], top)
	if _, err := CheckHashtree(ctx, bytes.NewReader(image), int64(len(image)), spec); err != context.Canceled {
		t.Fatalf("canceled hashtree returned %v", err)
	}
}

func TestEmbeddedHashtreeChecksDataAndSHA1SlotPadding(t *testing.T) {
	const block = 4096
	data := bytes.Repeat([]byte{0x79}, 2*block)
	salt := []byte("salt")
	tree := make([]byte, block)
	for i := 0; i < 2; i++ {
		digest := sha1.Sum(append(append([]byte(nil), salt...), data[i*block:(i+1)*block]...))
		// SHA-1 digests occupy 32 bytes in a v1 tree.
		copy(tree[i*32:], digest[:])
	}
	root := sha1.Sum(append(append([]byte(nil), salt...), tree...))
	tailData := append(append([]byte(nil), salt...), root[:]...)
	desc := testDescriptor(1, 164, 88, "system", tailData)
	put32, put64 := binary.BigEndian.PutUint32, binary.BigEndian.PutUint64
	put32(desc[16:], 1)
	put64(desc[20:], uint64(len(data)))
	put64(desc[28:], uint64(len(data)))
	put64(desc[36:], uint64(len(tree)))
	put32(desc[44:], block)
	put32(desc[48:], block)
	copy(desc[72:], "sha1")
	put32(desc[108:], uint32(len(salt)))
	put32(desc[112:], uint32(len(root)))
	aux := (len(desc) + 63) &^ 63
	meta := make([]byte, 256+aux)
	copy(meta, "AVB0")
	put32(meta[4:], 1)
	put64(meta[20:], uint64(aux))
	put64(meta[104:], uint64(len(desc)))
	copy(meta[256:], desc)
	footer := make([]byte, 64)
	copy(footer, "AVBf")
	put32(footer[4:], 1)
	put64(footer[12:], uint64(len(data)))
	put64(footer[20:], uint64(len(data)+len(tree)))
	put64(footer[28:], uint64(len(meta)))
	image := append(append(append(append([]byte(nil), data...), tree...), meta...), footer...)
	file := filepath.Join(t.TempDir(), "单镜像.img")
	if err := os.WriteFile(file, image, 0644); err != nil {
		t.Fatal(err)
	}
	result, err := InspectImage(context.Background(), file)
	if err != nil || len(result.Checks) != 1 || result.Checks[0].Kind != "hashtree" || result.Checks[0].Status != "match" {
		t.Fatalf("embedded hashtree check failed: %+v (%v)", result, err)
	}
}

func TestOneBlockHashtreeNeedsNoStoredLevels(t *testing.T) {
	data := bytes.Repeat([]byte{7}, 4096)
	digest := sha256.Sum256(data)
	spec := HashtreeDescriptor{
		HashDescriptor: HashDescriptor{Algorithm: "sha256", ImageBytes: 4096, Digest: digest[:]},
		Version:        1, TreeOffset: 4096, HashBlockSize: 4096, DataBlockSize: 4096,
	}
	got, err := CheckHashtree(context.Background(), bytes.NewReader(data), 4096, spec)
	if err != nil || got.Status != "match" {
		t.Fatalf("one-block check failed: %+v (%v)", got, err)
	}
}
