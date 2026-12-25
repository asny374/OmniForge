package fastboot

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"crypto"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"encoding/binary"
	"os"
	"path/filepath"
	"testing"

	"omniforge/internal/core/apperr"
	"omniforge/internal/core/avb"
)

func TestRepackComparesTrustedAVBBaseline(t *testing.T) {
	signingKey, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	otherKey, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	const boot = "rom/images/boot.img"
	const vbmeta = "rom/images/vbmeta.img"
	for _, test := range []struct {
		name             string
		existingMismatch bool
		changeVBMeta     bool
		keepBoot         bool
		removeHash       bool
		changeKey        bool
		rejected         bool
		digestResult     string
	}{
		{name: "changed partition no longer matches", rejected: true},
		{name: "old mismatch remains advisory", existingMismatch: true, digestResult: "preexisting"},
		{name: "matching replacement metadata", changeVBMeta: true, digestResult: "retained"},
		{name: "metadata replacement keeps an unchanged boot", changeVBMeta: true, keepBoot: true, digestResult: "retained"},
		{name: "removal of previously verified descriptor", changeVBMeta: true, keepBoot: true, removeHash: true, rejected: true},
		{name: "replacement signed by a different root", changeVBMeta: true, changeKey: true, rejected: true},
	} {
		t.Run(test.name, func(t *testing.T) {
			dir := t.TempDir()
			source := filepath.Join(dir, "原包.tgz")
			output := filepath.Join(dir, "成品.tgz")
			original := []byte("original boot data")
			expected := original
			if test.existingMismatch {
				expected = []byte("altered boot data!")
			}
			meta, keyData := signedBaselineVBMeta(t, signingKey, expected, true)
			archive := baselineArchive(t, original, meta)
			writeBaselineFixture(t, source, archive)
			keyPath := filepath.Join(dir, "原厂公钥.avbpubkey")
			writeBaselineFixture(t, keyPath, keyData)
			anchor, err := avb.ReadTrustAnchor(keyPath)
			if err != nil {
				t.Fatal(err)
			}
			preview, err := Inspect(ctx, source, nil)
			if err != nil {
				t.Fatal(err)
			}
			replacement := original
			var changes []Replacement
			if !test.keepBoot {
				replacement = []byte("updated boot data!")
				bootPath := filepath.Join(dir, "替换 boot.img")
				writeBaselineFixture(t, bootPath, replacement)
				changes = append(changes, Replacement{Member: boot, Source: bootPath})
			}
			if test.changeVBMeta {
				key := signingKey
				if test.changeKey {
					key = otherKey
				}
				updated, _ := signedBaselineVBMeta(t, key, replacement, !test.removeHash)
				metaPath := filepath.Join(dir, "替换 vbmeta.img")
				writeBaselineFixture(t, metaPath, updated)
				changes = append(changes, Replacement{Member: vbmeta, Source: metaPath})
			}
			checked, err := PrecheckReplacements(ctx, preview, changes, anchor, dir, nil)
			if err != nil || checked.Blocked != test.rejected || checked.SourceSHA256 != preview.SHA256 {
				t.Fatalf("preview precheck differs from export expectation: %+v, %v", checked, err)
			}
			if got := len(checked.HashRepairs); (test.name == "changed partition no longer matches" && got != 1) ||
				(test.name != "changed partition no longer matches" && got != 0) {
				t.Fatalf("unexpected supported repair list: %+v", checked.HashRepairs)
			}
			if _, err := os.Stat(output); !os.IsNotExist(err) {
				t.Fatalf("precheck created an archive: %v", err)
			}
			result, err := Repack(ctx, preview, changes, output, 6, &anchor, nil)
			if test.rejected {
				if err == nil || apperr.AsError(err).Code != apperr.CodePrecheckBlocked {
					t.Fatalf("trusted baseline regression not blocked: %v", err)
				}
				if _, err := os.Stat(output); !os.IsNotExist(err) {
					t.Fatalf("rejected repack left an archive: %v", err)
				}
			} else {
				if err != nil {
					t.Fatal(err)
				}
				if result.AVB.SourceHashes == nil || result.AVB.SourceHashes.ArchiveSHA256 != preview.SHA256 ||
					len(result.AVB.Baseline) != 2 || result.AVB.Baseline[1].Result != test.digestResult ||
					result.AVB.Baseline[1].Member != boot {
					t.Fatalf("missing baseline comparison: %+v", result.AVB)
				}
			}
			if got, err := os.ReadFile(source); err != nil || !bytes.Equal(got, archive) {
				t.Fatalf("original archive was modified: %v", err)
			}
		})
	}
}

func TestCompareHashesKeepsExistingMismatchAcrossDuplicateDescriptors(t *testing.T) {
	entry := PartitionHashAudit{Member: "boot.img", VBMetaMember: "vbmeta.img", Kind: "hash"}
	entry.Status = "match"
	failed := entry
	failed.Status = "mismatch"
	before := HashAuditReport{Entries: []PartitionHashAudit{entry, failed}}
	after := HashAuditReport{Entries: []PartitionHashAudit{failed}}
	trust := TrustAudit{Entries: []TrustCheck{{Member: "vbmeta.img", Status: "verified"}}}
	result := compareHashes(before, after, trust)
	if len(result) != 1 || result[0].Result != "preexisting" || blockAVBRegressions(result) != nil {
		t.Fatalf("existing disagreement between descriptors treated as a regression: %+v", result)
	}
}

func TestRepackUsesUpdatedVBMetaPartitionHash(t *testing.T) {
	fixtures := os.Getenv("OMNIFORGE_AVB_GOLDEN_DIR")
	if fixtures == "" {
		t.Skip("set OMNIFORGE_AVB_GOLDEN_DIR to the avbtool comparison fixtures")
	}
	ctx := context.Background()
	dir := t.TempDir()
	oldBoot, err := os.ReadFile(filepath.Join(fixtures, "boot-source.img"))
	if err != nil {
		t.Fatal(err)
	}
	root := filepath.Join(fixtures, "vbmeta-parent-original.img")
	oldMeta, err := os.ReadFile(root)
	if err != nil {
		t.Fatal(err)
	}
	source := filepath.Join(dir, "原始 整包.tgz")
	writeBaselineFixture(t, source, baselineArchive(t, oldBoot, oldMeta))
	preview, err := Inspect(ctx, source, nil)
	if err != nil {
		t.Fatal(err)
	}
	anchor, err := avb.ReadTrustAnchor(filepath.Join(fixtures, "parent.avbpubkey"))
	if err != nil {
		t.Fatal(err)
	}
	replacement := filepath.Join(fixtures, "boot-expected.img")
	updates := []Replacement{{Member: "rom/images/boot.img", Source: replacement}}
	if _, err := Repack(ctx, preview, updates, filepath.Join(dir, "拦截 整包.tgz"), 1, &anchor, nil); err == nil ||
		apperr.AsError(err).RuleID != "P1" {
		t.Fatalf("stale top-level digest was not blocked: %v", err)
	}
	key := filepath.Join(fixtures, "testkey_rsa2048.pem")
	updatedRoot := filepath.Join(dir, "重签 vbmeta.img")
	if _, err := avb.SignWithPartitionHash(ctx, root, "boot", replacement, key, anchor.SHA256, updatedRoot, nil); err != nil {
		t.Fatal(err)
	}
	updates = append(updates, Replacement{Member: "rom/images/vbmeta.img", Source: updatedRoot})
	result, err := Repack(ctx, preview, updates, filepath.Join(dir, "验证 整包.tgz"), 1, &anchor, nil)
	if err != nil || len(result.Changes) != 2 || result.AVB.SourceHashes == nil {
		t.Fatalf("updated top-level digest did not pass: %+v, %v", result, err)
	}
}

func signedBaselineVBMeta(t *testing.T, key *rsa.PrivateKey, payload []byte, includeHash bool) ([]byte, []byte) {
	t.Helper()
	put32, put64 := binary.BigEndian.PutUint32, binary.BigEndian.PutUint64
	var desc []byte
	if includeHash {
		const partition = "boot"
		salt := []byte("fixture salt")
		hash := sha256.Sum256(append(append([]byte(nil), salt...), payload...))
		size := (116 + len(partition) + len(salt) + len(hash) + 7) &^ 7
		desc = make([]byte, 16+size)
		put64(desc, 2)
		put64(desc[8:], uint64(size))
		put64(desc[16:], uint64(len(payload)))
		copy(desc[24:56], "sha256")
		put32(desc[56:], uint32(len(partition)))
		put32(desc[60:], uint32(len(salt)))
		put32(desc[64:], uint32(len(hash)))
		offset := 132
		offset += copy(desc[offset:], partition)
		offset += copy(desc[offset:], salt)
		copy(desc[offset:], hash[:])
	}
	return signFixtureVBMeta(t, key, desc, 0)
}

func signFixtureVBMeta(t *testing.T, key *rsa.PrivateKey, desc []byte, rollback uint64) ([]byte, []byte) {
	t.Helper()
	put32, put64 := binary.BigEndian.PutUint32, binary.BigEndian.PutUint64
	pub := avb.EncodePublicKey(&key.PublicKey)
	aux := make([]byte, (len(desc)+len(pub)+63)&^63)
	copy(aux, desc)
	copy(aux[len(desc):], pub)
	header, auth := make([]byte, 256), make([]byte, 320)
	copy(header, "AVB0")
	put32(header[4:], 1)
	put64(header[12:], uint64(len(auth)))
	put64(header[20:], uint64(len(aux)))
	put32(header[28:], 1)
	put64(header[40:], 32)
	put64(header[48:], 32)
	put64(header[56:], 256)
	put64(header[64:], uint64(len(desc)))
	put64(header[72:], uint64(len(pub)))
	put64(header[104:], uint64(len(desc)))
	put64(header[112:], rollback)
	digest := sha256.Sum256(append(append([]byte(nil), header...), aux...))
	signature, err := rsa.SignPKCS1v15(nil, key, crypto.SHA256, digest[:])
	if err != nil {
		t.Fatal(err)
	}
	copy(auth, digest[:])
	copy(auth[32:], signature)
	return append(append(header, auth...), aux...), pub
}

func baselineArchive(t *testing.T, boot, vbmeta []byte) []byte {
	t.Helper()
	var buffer bytes.Buffer
	gz := gzip.NewWriter(&buffer)
	tw := tar.NewWriter(gz)
	for _, item := range []struct {
		name string
		data []byte
	}{
		{"rom/images/boot.img", boot}, {"rom/images/vbmeta.img", vbmeta}, {"rom/flash_all.bat", []byte("fixture")},
	} {
		if err := tw.WriteHeader(&tar.Header{Name: item.name, Mode: 0644, Size: int64(len(item.data))}); err != nil {
			t.Fatal(err)
		}
		if _, err := tw.Write(item.data); err != nil {
			t.Fatal(err)
		}
	}
	if err := tw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := gz.Close(); err != nil {
		t.Fatal(err)
	}
	return buffer.Bytes()
}

func writeBaselineFixture(t *testing.T, path string, contents []byte) {
	t.Helper()
	if err := os.WriteFile(path, contents, 0644); err != nil {
		t.Fatal(err)
	}
}
