package avb

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	"encoding/binary"
	"encoding/pem"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestRebuildTreeFooterAndRejectUnsafeTemplates(t *testing.T) {
	dir := t.TempDir()
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	keyPath := filepath.Join(dir, "测试 密钥.pem")
	putSigningFixture(t, keyPath, pem.EncodeToMemory(&pem.Block{Type: "RSA PRIVATE KEY", Bytes: x509.MarshalPKCS1PrivateKey(key)}))
	info, err := InspectSigningKey(keyPath)
	if err != nil {
		t.Fatal(err)
	}
	const block = 4096
	data := bytes.Repeat([]byte{42}, block)
	root := sha256.Sum256(data)
	desc := testDescriptor(1, 164, 88, "system", root[:])
	put32, put64 := binary.BigEndian.PutUint32, binary.BigEndian.PutUint64
	put32(desc[16:], 1)
	put64(desc[20:], block)
	put64(desc[28:], block)
	put32(desc[44:], block)
	put32(desc[48:], block)
	copy(desc[72:], "sha256")
	put32(desc[108:], 0)
	put32(desc[112:], 32)
	image := make([]byte, 256*block)
	copy(image, data)
	meta := image[block:]
	copy(meta, "AVB0")
	put32(meta[4:], 1)
	aux := (len(desc) + 63) &^ 63
	put64(meta[20:], uint64(aux))
	put64(meta[104:], uint64(len(desc)))
	copy(meta[256:], desc)
	footer := encodeFooter(Footer{OriginalBytes: block, VBMetaOffset: block, VBMetaBytes: uint64(256 + aux)})
	copy(image[len(image)-footerSize:], footer[:])
	source := filepath.Join(dir, "原始 system.img")
	payload := filepath.Join(dir, "修改内容.raw")
	output := filepath.Join(dir, "签名 成品.img")
	putSigningFixture(t, source, image)
	edited := bytes.Repeat([]byte{73}, 130*block+17)
	putSigningFixture(t, payload, edited)
	ctx := context.Background()
	result, err := SignHashFooter(ctx, source, payload, keyPath, info.SHA256, output, nil)
	if err != nil {
		t.Fatal(err)
	}
	if result.Footer == nil || result.Footer.Hashtree == nil || result.Footer.Hashtree.TreeBytes != 3*block ||
		result.Footer.After.VBMetaOffset != 134*block || result.Footer.After.OriginalBytes != uint64(len(edited)) ||
		result.Footer.Content.Status != "match" || result.After.SignatureStatus != "valid" {
		t.Fatalf("wrong result: %+v", result.Footer)
	}
	signed, err := os.ReadFile(output)
	if err != nil || len(signed) != len(image) || !bytes.Equal(signed[:len(edited)], edited) {
		t.Fatal("payload or image size changed")
	}
	badTree := bytes.Clone(signed)
	cancelCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	cancelledOutput := filepath.Join(dir, "取消签名.img")
	_, err = SignHashFooter(cancelCtx, source, payload, keyPath, info.SHA256, cancelledOutput, func(percent float64, _ string) {
		if percent >= 56 {
			cancel()
		}
	})
	if err == nil {
		t.Fatal("signing completed after cancellation")
	}
	if _, err := os.Stat(cancelledOutput); !os.IsNotExist(err) {
		t.Fatal("canceled signing left an output")
	}
	badTree[132*block] ^= 1
	t.Run("上级只改目标树", func(t *testing.T) {
		work := t.TempDir()
		other := bytes.Replace(desc, []byte("system"), []byte("vendor"), 1)
		parent := make([]byte, 4096)
		copy(parent, meta[:256])
		put64(parent[20:], uint64((2*len(desc)+63)&^63))
		put64(parent[104:], uint64(2*len(desc)))
		copy(parent[256:], other)
		copy(parent[256+len(desc):], desc)
		parentPath := filepath.Join(work, "上级.img")
		dest := filepath.Join(work, "成品.img")
		putSigningFixture(t, parentPath, parent)
		sync, err := SignWithPartitionHash(ctx, parentPath, "system", output, keyPath, info.SHA256, dest, nil)
		if err != nil {
			t.Fatal(err)
		}
		if sync.HashUpdate == nil || sync.HashUpdate.Kind != "hashtree" || sync.HashUpdate.ReplacementDigest != result.Footer.Content.Actual ||
			sync.HashUpdate.ReplacementTreeBytes != 3*block || sync.HashUpdate.ReplacementBytes != 131*block {
			t.Fatalf("bad tree update: %+v", sync.HashUpdate)
		}
		actual, err := readStandalone(ctx, dest)
		if err != nil || !bytes.HasPrefix(actual.descriptors, other) {
			t.Fatal("unrelated tree modified")
		}
		damaged := filepath.Join(work, "损坏.img")
		putSigningFixture(t, damaged, badTree)
		for _, tc := range []struct {
			name, child string
			change      func([]byte)
		}{
			{"错误分区", output, func(b []byte) { copy(b[256+len(desc)+180:], "otherx") }},
			{"重复分区", output, func(b []byte) { copy(b[256:], desc) }},
			{"标志不同", output, func(b []byte) { put32(b[256+len(desc)+116:], 1) }},
			{"未签名分区", source, nil},
			{"树损坏", damaged, nil},
		} {
			t.Run(tc.name, func(t *testing.T) {
				path := filepath.Join(t.TempDir(), "parent.img")
				b := bytes.Clone(parent)
				if tc.change != nil {
					tc.change(b)
				}
				putSigningFixture(t, path, b)
				out := filepath.Join(t.TempDir(), "result.img")
				if _, err := SignWithPartitionHash(ctx, path, "system", tc.child, keyPath, info.SHA256, out, nil); err == nil {
					t.Fatal("invalid update accepted")
				}
				if _, err := os.Stat(out); !os.IsNotExist(err) {
					t.Fatal("output left after failure")
				}
			})
		}
	})
	fec := bytes.Clone(image)
	put32(fec[block+256+52:], 2)
	for _, tc := range []struct {
		name              string
		template, payload []byte
		reason            string
	}{
		{"FEC", fec, edited, "FEC"},
		{"损坏树", badTree, edited, "哈希树"},
		{"超出容量", image, make([]byte, 254*block), "容量"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			work := t.TempDir()
			tpl, raw, dest := filepath.Join(work, "template"), filepath.Join(work, "data"), filepath.Join(work, "result")
			putSigningFixture(t, tpl, tc.template)
			putSigningFixture(t, raw, tc.payload)
			if _, err := SignHashFooter(ctx, tpl, raw, keyPath, info.SHA256, dest, nil); err == nil || !strings.Contains(err.Error(), tc.reason) {
				t.Fatalf("unexpected rejection: %v", err)
			}
			if _, err := os.Stat(dest); !os.IsNotExist(err) {
				t.Fatal("failed signing left output")
			}
		})
	}
}
