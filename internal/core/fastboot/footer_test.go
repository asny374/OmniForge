package fastboot

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/rsa"
	"encoding/binary"
	"os"
	"path/filepath"
	"testing"

	"omniforge/internal/core/avb"
	"omniforge/internal/core/sparse"
)

func TestChainedFooterInArchiveAndP1(t *testing.T) {
	ctx := context.Background()
	rootKey, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	childKey, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	const member = "rom/images/boot.img"
	const root = "rom/images/vbmeta.img"
	original := []byte("original content")
	edited := []byte("modified content")
	originalMeta, childPub := signedBaselineVBMeta(t, childKey, original, true)
	signedEditMeta, _ := signedBaselineVBMeta(t, childKey, edited, true)
	otherKeyMeta, _ := signedBaselineVBMeta(t, rootKey, edited, true)
	rootMeta, rootPub := signFixtureVBMeta(t, rootKey, chainDescriptorFixture("boot", childPub), 0)

	dir := t.TempDir()
	keyPath := filepath.Join(dir, "独立 公钥.avbpubkey")
	writeBaselineFixture(t, keyPath, rootPub)
	anchor, err := avb.ReadTrustAnchor(keyPath)
	if err != nil {
		t.Fatal(err)
	}
	for _, mode := range []string{"Raw", "Sparse"} {
		t.Run(mode, func(t *testing.T) {
			dir := t.TempDir()
			encode := func(raw []byte, stem string) string {
				t.Helper()
				file := filepath.Join(dir, stem+".img")
				if mode == "Raw" {
					writeBaselineFixture(t, file, raw)
					return file
				}
				rawPath := filepath.Join(dir, stem+".raw")
				writeBaselineFixture(t, rawPath, raw)
				if err := sparse.SparseFromFile(ctx, rawPath, file, 4096, nil); err != nil {
					t.Fatal(err)
				}
				return file
			}
			boot, err := os.ReadFile(encode(footerFixture(original, originalMeta), "原始 镜像"))
			if err != nil {
				t.Fatal(err)
			}
			source := filepath.Join(dir, "原厂 风格.tgz")
			archive := baselineArchive(t, boot, rootMeta)
			writeBaselineFixture(t, source, archive)
			preview, err := InspectWithScratch(ctx, source, dir, nil)
			if err != nil {
				t.Fatal(err)
			}
			if entries := preview.AVB.VBMeta; len(entries) != 2 || entries[0].Member != member ||
				entries[0].Kind != "footer" || entries[0].Footer == nil || entries[0].Metadata == nil {
				t.Fatalf("archive footer not recognized: %+v", entries)
			}
			trust := AuditTrust(preview.AVB, anchor)
			if len(trust.Entries) != 2 || trust.Entries[1].Status != "verified" ||
				trust.Entries[1].Parent != root || trust.Entries[1].Member != member {
				t.Fatalf("chained boot was not verified: %+v", trust)
			}
			hashes, err := AuditHashes(ctx, preview, dir, nil)
			if err != nil || len(hashes.Entries) != 1 || hashes.Entries[0].Status != "match" ||
				hashes.Entries[0].VBMetaMember != member {
				t.Fatalf("original boot hash audit failed: %+v (%v)", hashes, err)
			}

			malformed := footerFixture(edited, signedEditMeta)
			binary.BigEndian.PutUint64(malformed[len(malformed)-44:], ^uint64(0))
			for _, item := range []struct {
				name       string
				img        []byte
				regression bool
			}{
				{"内容被改", footerFixture(edited, originalMeta), true},
				{"尾部移除", make([]byte, 4*4096), true},
				{"尾部越界", malformed, true},
				{"签名换钥", footerFixture(edited, otherKeyMeta), true},
				{"原子钥签名更新", footerFixture(edited, signedEditMeta), false},
			} {
				t.Run(item.name, func(t *testing.T) {
					replacement := encode(item.img, item.name)
					out := filepath.Join(dir, item.name+".tgz")
					report, err := Repack(ctx, preview, []Replacement{{Member: member, Source: replacement}}, out, 1, &anchor, nil)
					if err != nil {
						t.Fatalf("Repack failed: %v", err)
					}
					hasRegression := false
					for _, b := range report.AVB.Baseline {
						if b.Result == "regression" {
							hasRegression = true
							break
						}
					}
					if item.regression {
						if !hasRegression {
							t.Fatalf("expected AVB baseline regression to be reported, got %+v", report.AVB.Baseline)
						}
						return
					}
					if hasRegression || report.AVB.SourceHashes == nil || len(report.AVB.Hashes.Entries) != 1 ||
						report.AVB.Hashes.Entries[0].Status != "match" || report.AVB.AfterTrust == nil ||
						report.AVB.AfterTrust.Entries[1].Status != "verified" {
						t.Fatalf("correctly signed replacement did not verify: %+v", report)
					}
				})
			}
			if got, err := os.ReadFile(source); err != nil || !bytes.Equal(got, archive) {
				t.Fatalf("archive changed: %v", err)
			}
			if got, err := filepath.Glob(filepath.Join(dir, ".avb-*.tmp")); err != nil || len(got) != 0 {
				t.Fatalf("AVB temporary data not cleaned: %v (%v)", got, err)
			}
		})
	}
}

func chainDescriptorFixture(partition string, key []byte) []byte {
	size := (76 + len(partition) + len(key) + 7) &^ 7
	desc := make([]byte, 16+size)
	binary.BigEndian.PutUint64(desc, 4)
	binary.BigEndian.PutUint64(desc[8:], uint64(size))
	binary.BigEndian.PutUint32(desc[16:], 7)
	binary.BigEndian.PutUint32(desc[20:], uint32(len(partition)))
	binary.BigEndian.PutUint32(desc[24:], uint32(len(key)))
	n := copy(desc[92:], partition)
	copy(desc[92+n:], key)
	return desc
}

func TestRepackFindsNewlyReferencedUnchangedFooter(t *testing.T) {
	ctx := context.Background()
	rootKey, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	childKey, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	const root = "rom/images/vbmeta.img"
	payload := []byte("original content")
	bootMeta, childPub := signedBaselineVBMeta(t, childKey, payload, true)
	oldRoot, rootPub := signFixtureVBMeta(t, rootKey, nil, 0)
	newRoot, _ := signFixtureVBMeta(t, rootKey, chainDescriptorFixture("boot", childPub), 0)
	for _, item := range []struct {
		name string
		data []byte
	}{
		{"match", payload}, {"mismatch", []byte("different data")},
	} {
		t.Run(item.name, func(t *testing.T) {
			dir := t.TempDir()
			source := filepath.Join(dir, "original.tgz")
			writeBaselineFixture(t, source, baselineArchive(t, footerFixture(item.data, bootMeta), oldRoot))
			preview, err := Inspect(ctx, source, nil)
			if err != nil || len(preview.AVB.VBMeta) != 1 {
				t.Fatalf("unreferenced footer was not skipped: %+v (%v)", preview, err)
			}
			rootPath := filepath.Join(dir, "updated.img")
			writeBaselineFixture(t, rootPath, newRoot)
			keyPath := filepath.Join(dir, "trusted.avbpubkey")
			writeBaselineFixture(t, keyPath, rootPub)
			anchor, err := avb.ReadTrustAnchor(keyPath)
			if err != nil {
				t.Fatal(err)
			}
			out := filepath.Join(dir, "repacked.tgz")
			report, err := Repack(ctx, preview, []Replacement{{Member: root, Source: rootPath}}, out, 1, &anchor, nil)
			if err != nil {
				t.Fatalf("Repack failed: %v", err)
			}
			if item.name == "mismatch" {
				if len(report.AVB.Hashes.Entries) != 1 || report.AVB.Hashes.Entries[0].Status != "mismatch" {
					t.Fatalf("expected mismatch in AVB hash audit: %+v", report.AVB.Hashes)
				}
				return
			}
			if len(report.AVB.After.VBMeta) != 2 || report.AVB.After.VBMeta[0].Footer == nil ||
				len(report.AVB.Hashes.Entries) != 1 || report.AVB.Hashes.Entries[0].Status != "match" {
				t.Fatalf("unchanged footer was not checked: %+v", report)
			}
		})
	}
}

func footerFixture(contents, metadata []byte) []byte {
	img := make([]byte, 4*4096)
	copy(img, contents)
	copy(img[4096:], metadata)
	footer := img[len(img)-64:]
	copy(footer, "AVBf")
	binary.BigEndian.PutUint32(footer[4:], 1)
	binary.BigEndian.PutUint64(footer[12:], uint64(len(contents)))
	binary.BigEndian.PutUint64(footer[20:], 4096)
	binary.BigEndian.PutUint64(footer[28:], uint64(len(metadata)))
	return img
}
