package avb

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha512"
	"crypto/x509"
	"encoding/binary"
	"encoding/pem"
	"os"
	"path/filepath"
	"testing"

	"omniforge/internal/core/apperr"
	"omniforge/internal/core/sparse"
)

func TestSignHashFooterReplacesDigestAndKeepsPartitionSize(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	private, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	keyPath := filepath.Join(dir, "仅用于测试.pem")
	putSigningFixture(t, keyPath, pem.EncodeToMemory(&pem.Block{Type: "RSA PRIVATE KEY", Bytes: x509.MarshalPKCS1PrivateKey(private)}))
	key, err := loadSigningKey(keyPath)
	if err != nil {
		t.Fatal(err)
	}
	original := bytes.Repeat([]byte("original seed"), 400)
	edited := bytes.Repeat([]byte("modified payload"), 800)
	templateBytes := hashFooterFixture(t, key, original)
	template := filepath.Join(dir, "原始 分区.img")
	payload := filepath.Join(dir, "修改 分区.raw")
	output := filepath.Join(dir, "签名 成品.img")
	putSigningFixture(t, template, templateBytes)
	putSigningFixture(t, payload, edited)

	result, err := SignHashFooter(ctx, template, payload, keyPath, key.info.SHA256, output, nil)
	if err != nil || result.Footer == nil || result.Footer.Partition != "boot" || result.Footer.Content.Status != "match" ||
		result.Footer.Before.OriginalBytes != uint64(len(original)) || result.Footer.After.OriginalBytes != uint64(len(edited)) ||
		result.Footer.Before.VBMetaOffset == result.Footer.After.VBMetaOffset ||
		result.ImageBytes != int64(len(templateBytes)) || result.After.SignatureStatus != "valid" ||
		result.After.RollbackIndex != 27 || result.After.RollbackLocation != 5 {
		t.Fatalf("unexpected Footer signing result: %+v (%v)", result, err)
	}
	out, err := os.ReadFile(output)
	if err != nil || !bytes.Equal(out[:len(edited)], edited) {
		t.Fatalf("modified payload not present in output: %v", err)
	}
	t.Run("Sparse", func(t *testing.T) {
		dir := t.TempDir()
		input := filepath.Join(dir, "分区.sparse")
		if err := sparse.SparseFromFile(ctx, payload, input, 4096, nil); err != nil {
			t.Fatal(err)
		}
		dest := filepath.Join(dir, "成品.img")
		res, err := SignSparseFooter(ctx, template, input, keyPath, key.info.SHA256, dest, nil)
		if err != nil || !res.Footer.PayloadSparse || res.Footer.After.OriginalBytes != uint64(roundAVBBlock(int64(len(edited)))) {
			t.Fatal(err)
		}
		part, err := readHashFooter(ctx, dest, nil)
		if err != nil || part.content.Status != "match" || part.logicalSHA != res.Footer.LogicalSHA256 {
			t.Fatal(err)
		}
		if _, err := SignSparseFooter(ctx, template, input, keyPath, key.info.SHA256, dest, nil); err == nil {
			t.Fatal("overwrote existing output")
		}
		cancelled, cancel := context.WithCancel(ctx)
		defer cancel()
		path := filepath.Join(dir, "cancel.img")
		if _, err := SignSparseFooter(cancelled, template, input, keyPath, key.info.SHA256, path, func(p float64, _ string) {
			if p >= 82 {
				cancel()
			}
		}); err == nil {
			t.Fatal("cancellation ignored")
		}
		files, _ := os.ReadDir(dir)
		if len(files) != 2 {
			t.Fatal("leaked partial output", files)
		}
	})
	keep, err := os.ReadFile(template)
	if err != nil || !bytes.Equal(keep, templateBytes) {
		t.Fatalf("original template changed: %v", err)
	}
	for _, item := range []struct {
		name   string
		fails  string
		mutate func() ([]byte, []byte)
	}{
		{"模板数据损坏", apperr.CodeAVBDescriptorFailed, func() ([]byte, []byte) {
			damaged := bytes.Clone(templateBytes)
			damaged[5] ^= 1
			return damaged, edited
		}},
		{"已有Footer", apperr.CodeInvalidPath, func() ([]byte, []byte) { return templateBytes, out }},
		{"超限", apperr.CodeAVBSignFailed, func() ([]byte, []byte) { return templateBytes, make([]byte, len(templateBytes)) }},
	} {
		t.Run(item.name, func(t *testing.T) {
			tpl, data := item.mutate()
			tplPath := filepath.Join(dir, item.name+".img")
			dataPath := filepath.Join(dir, item.name+".raw")
			dest := filepath.Join(dir, item.name+"成品.img")
			putSigningFixture(t, tplPath, tpl)
			putSigningFixture(t, dataPath, data)
			if _, err := SignHashFooter(ctx, tplPath, dataPath, keyPath, key.info.SHA256, dest, nil); err == nil ||
				apperr.AsError(err).Code != item.fails {
				t.Fatalf("incorrectly accepted input: %v", err)
			}
			if _, err := os.Stat(dest); !os.IsNotExist(err) {
				t.Fatalf("unexpected output on failure: %v", err)
			}
		})
	}
}

func TestSignHashFooterAgainstAvbtool(t *testing.T) {
	fixtures := os.Getenv("OMNIFORGE_AVB_GOLDEN_DIR")
	if fixtures == "" {
		t.Skip("set OMNIFORGE_AVB_GOLDEN_DIR to the avbtool comparison fixtures")
	}
	original := filepath.Join(fixtures, "boot-source.img")
	payload := filepath.Join(fixtures, "boot-edited.raw")
	key := filepath.Join(fixtures, "testkey_rsa4096.pem")
	want, err := os.ReadFile(filepath.Join(fixtures, "boot-expected.img"))
	if err != nil {
		t.Fatal(err)
	}
	info, err := InspectSigningKey(key)
	if err != nil {
		t.Fatal(err)
	}
	output := filepath.Join(t.TempDir(), "signed.img")
	if _, err := SignHashFooter(context.Background(), original, payload, key, info.SHA256, output, nil); err != nil {
		t.Fatalf("could not sign avbtool fixture: %s", apperr.AsError(err).LogSummary())
	}
	got, err := os.ReadFile(output)
	if err != nil || !bytes.Equal(got, want) {
		t.Fatalf("Footer image differs from avbtool, got %d bytes and want %d bytes: %v", len(got), len(want), err)
	}
}

func hashFooterFixture(t *testing.T, key signingKey, payload []byte) []byte {
	t.Helper()
	name, salt := []byte("boot"), []byte("simple fixture")
	digest := sha512.Sum512(append(bytes.Clone(salt), payload...))
	bodySize := (116 + len(name) + len(salt) + len(digest) + 7) &^ 7
	desc := make([]byte, bodySize+16)
	binary.BigEndian.PutUint64(desc, 2)
	binary.BigEndian.PutUint64(desc[8:], uint64(bodySize))
	binary.BigEndian.PutUint64(desc[16:], uint64(len(payload)))
	copy(desc[24:], "sha512")
	binary.BigEndian.PutUint32(desc[56:], uint32(len(name)))
	binary.BigEndian.PutUint32(desc[60:], uint32(len(salt)))
	binary.BigEndian.PutUint32(desc[64:], uint32(len(digest)))
	at := 132 + copy(desc[132:], name)
	at += copy(desc[at:], salt)
	copy(desc[at:], digest[:])

	seed := standaloneImage{descriptors: desc}
	copy(seed.blocks.header[:], "AVB0")
	binary.BigEndian.PutUint32(seed.blocks.header[4:], 1)
	binary.BigEndian.PutUint64(seed.blocks.header[112:], 27)
	binary.BigEndian.PutUint32(seed.blocks.header[124:], 5)
	blocks, err := signBlocks(seed, key)
	if err != nil {
		t.Fatal(err)
	}
	image := make([]byte, 16*4096)
	copy(image, payload)
	offset := roundAVBBlock(int64(len(payload)))
	end := offset + int64(copy(image[offset:], blocks.header[:]))
	end += int64(copy(image[end:], blocks.auth))
	end += int64(copy(image[end:], blocks.aux))
	footer := encodeFooter(Footer{
		OriginalBytes: uint64(len(payload)), VBMetaOffset: uint64(offset), VBMetaBytes: uint64(end - offset),
	})
	copy(image[len(image)-footerSize:], footer[:])
	return image
}
