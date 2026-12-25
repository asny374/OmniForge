package fastboot

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/md5"
	"crypto/rand"
	"crypto/rsa"
	"encoding/hex"
	"fmt"
	"hash/crc32"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"omniforge/internal/core/apperr"
	"omniforge/internal/core/avb"
)

func buildScriptTestArchive(t *testing.T, entries []tarEntryFixture) []byte {
	t.Helper()
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gz)
	for _, e := range entries {
		hdr := &tar.Header{
			Name:     e.name,
			Mode:     0644,
			Typeflag: e.typeflag,
			Linkname: e.linkname,
			Size:     int64(len(e.body)),
		}
		if hdr.Typeflag == 0 {
			hdr.Typeflag = tar.TypeReg
		}
		if hdr.Typeflag == tar.TypeDir {
			hdr.Mode = 0755
			hdr.Size = 0
		}
		if err := tw.WriteHeader(hdr); err != nil {
			t.Fatal(err)
		}
		if len(e.body) > 0 {
			if _, err := tw.Write(e.body); err != nil {
				t.Fatal(err)
			}
		}
	}
	if err := tw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := gz.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

type tarEntryFixture struct {
	name     string
	typeflag byte
	linkname string
	body     []byte
}

func TestBatch55ExportScriptPackageSyncsChecksumsAndVerifiesReadback(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	rootKey, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}

	origBoot := []byte("original boot content for script package")
	origCust := []byte("original cust partition payload")
	newCust := []byte("updated cust partition payload v2!!")
	vbmetaBytes, rootPub := signedBaselineVBMeta(t, rootKey, origBoot, true)

	crcHex := func(data []byte) string {
		return fmt.Sprintf("0x%x", crc32.ChecksumIEEE(data))
	}
	md5Hex := func(data []byte) string {
		s := md5.Sum(data)
		return hex.EncodeToString(s[:])
	}
	crclist := fmt.Sprintf("CRC-LIST\nboot %s\ncust %s\n", crcHex(origBoot), crcHex(origCust))
	md5xml := fmt.Sprintf("<?xml version=\"1.0\" encoding=\"utf-8\"?>\n<root>\n  <digests>\n    <digest name=\"boot.img\" hash=\"md5\">%s</digest>\n    <digest name=\"cust.img\" hash=\"md5\">%s</digest>\n    <digest name=\"crclist.txt\" hash=\"md5\">%s</digest>\n  </digests>\n</root>\n",
		md5Hex(origBoot), md5Hex(origCust), md5Hex([]byte(crclist)))

	flashAllBat := []byte("@echo off\r\nfastboot flash boot images\\boot.img\r\nfastboot flash cust images\\cust.img\r\n")
	flashExceptBat := []byte("@echo off\r\nfastboot flash boot images\\boot.img\r\n")
	flashLockBat := []byte("@echo off\r\nfastboot oem lock\r\n")
	flashAllSh := []byte("#!/bin/sh\nfastboot flash boot images/boot.img\n")

	archiveBytes := buildScriptTestArchive(t, []tarEntryFixture{
		{name: "rom/", typeflag: tar.TypeDir},
		{name: "rom/images/", typeflag: tar.TypeDir},
		{name: "rom/flash_all.bat", body: flashAllBat},
		{name: "rom/flash_all_except_storage.bat", body: flashExceptBat},
		{name: "rom/flash_all_lock.bat", body: flashLockBat},
		{name: "rom/flash_all.sh", body: flashAllSh},
		{name: "rom/md5sum.xml", body: []byte(md5xml)},
		{name: "rom/images/crclist.txt", body: []byte(crclist)},
		{name: "rom/images/boot.img", body: origBoot},
		{name: "rom/images/cust.img", body: origCust},
		{name: "rom/images/vbmeta.img", body: vbmetaBytes},
	})

	archivePath := filepath.Join(dir, "原厂 线刷包.tgz")
	writeBaselineFixture(t, archivePath, archiveBytes)
	anchorPath := filepath.Join(dir, "信任 公钥.avbpubkey")
	writeBaselineFixture(t, anchorPath, rootPub)
	anchor, err := avb.ReadTrustAnchor(anchorPath)
	if err != nil {
		t.Fatal(err)
	}

	preview, err := Inspect(ctx, archivePath, nil)
	if err != nil {
		t.Fatal(err)
	}

	newCustPath := filepath.Join(dir, "新 cust.img")
	writeBaselineFixture(t, newCustPath, newCust)

	outDir := filepath.Join(dir, "导出 脚本包 目录")
	res, err := ExportScriptPackage(ctx, preview, []Replacement{
		{Member: "rom/images/cust.img", Source: newCustPath},
	}, outDir, &anchor, RepackOptions{Rules: FilesystemRules{P2: true, P3: true, P4: true}}, nil)
	if err != nil {
		t.Fatalf("ExportScriptPackage failed: %v", err)
	}
	if res.OutputFormat != "fastboot_script" || res.VerifiedMembers != 9 || res.PreservedScripts != 4 || res.SHA256 == "" {
		t.Fatalf("unexpected script export result: %+v", res)
	}
	wantScripts := []string{"rom/flash_all.bat", "rom/flash_all.sh", "rom/flash_all_except_storage.bat", "rom/flash_all_lock.bat"}
	if !slices.Equal(res.Scripts, wantScripts) {
		t.Fatalf("preserved scripts mismatch: got %v want %v", res.Scripts, wantScripts)
	}

	// Verify exported files directly on disk.
	gotCust, err := os.ReadFile(filepath.Join(outDir, "rom", "images", "cust.img"))
	if err != nil || !bytes.Equal(gotCust, newCust) {
		t.Fatalf("exported cust.img mismatch: %v", err)
	}
	gotBoot, err := os.ReadFile(filepath.Join(outDir, "rom", "images", "boot.img"))
	if err != nil || !bytes.Equal(gotBoot, origBoot) {
		t.Fatalf("exported boot.img mismatch: %v", err)
	}
	gotBat, err := os.ReadFile(filepath.Join(outDir, "rom", "flash_all.bat"))
	if err != nil || !bytes.Equal(gotBat, flashAllBat) {
		t.Fatalf("exported flash_all.bat mismatch: %v", err)
	}
	gotCrcList, err := os.ReadFile(filepath.Join(outDir, "rom", "images", "crclist.txt"))
	if err != nil || !strings.Contains(string(gotCrcList), "cust "+crcHex(newCust)) {
		t.Fatalf("crclist.txt not synchronized on disk: %v %q", err, string(gotCrcList))
	}
	gotMD5XML, err := os.ReadFile(filepath.Join(outDir, "rom", "md5sum.xml"))
	if err != nil || !strings.Contains(string(gotMD5XML), md5Hex(newCust)) || !strings.Contains(string(gotMD5XML), md5Hex(gotCrcList)) {
		t.Fatalf("md5sum.xml not synchronized on disk: %v %q", err, string(gotMD5XML))
	}

	// In-chain boot.img modification must block without ForceP1 and clean up outputDir.
	newBootPath := filepath.Join(dir, "新 boot.img")
	writeBaselineFixture(t, newBootPath, []byte("modified boot payload"))
	blockedDir := filepath.Join(dir, "应拦截 目录")
	_, err = ExportScriptPackage(ctx, preview, []Replacement{
		{Member: "rom/images/boot.img", Source: newBootPath},
	}, blockedDir, &anchor, RepackOptions{Rules: FilesystemRules{P2: true, P3: true, P4: true}}, nil)
	if err == nil || apperr.AsError(err).Code != apperr.CodePrecheckBlocked || apperr.AsError(err).RuleID != "P1" {
		t.Fatalf("expected P1 block on in-chain boot replacement, got: %v", err)
	}
	if _, statErr := os.Stat(blockedDir); !os.IsNotExist(statErr) {
		t.Fatalf("blocked export left output directory behind: %v", statErr)
	}

	// ForceP1 allows audited script export with skippedP1Checks populated.
	forcedDir := filepath.Join(dir, "强制 导出 目录")
	forced, err := ExportScriptPackage(ctx, preview, []Replacement{
		{Member: "rom/images/boot.img", Source: newBootPath},
	}, forcedDir, &anchor, RepackOptions{Rules: FilesystemRules{P2: true, P3: true, P4: true}, ForceP1: true}, nil)
	if err != nil {
		t.Fatalf("forced script export failed: %v", err)
	}
	if !forced.AVB.ForcedP1Export || len(forced.AVB.SkippedP1Checks) == 0 {
		t.Fatalf("expected ForcedP1Export and SkippedP1Checks: %+v", forced.AVB)
	}
}

func TestBatch55ExportScriptPackageRejectsSymlinksAndCaseCollisions(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()

	for _, tc := range []struct {
		name     string
		entries  []tarEntryFixture
		wantCode string
	}{
		{
			name: "symlink rejected",
			entries: []tarEntryFixture{
				{name: "rom/flash_all.sh", body: []byte("#!/bin/sh\n")},
				{name: "rom/images/cust.img", body: []byte("cust")},
				{name: "rom/images/link", typeflag: tar.TypeSymlink, linkname: "cust.img"},
			},
			wantCode: apperr.CodeUnsupportedFormat,
		},
		{
			name: "windows case collision rejected",
			entries: []tarEntryFixture{
				{name: "rom/flash_all.sh", body: []byte("#!/bin/sh\n")},
				{name: "rom/images/cust.img", body: []byte("cust")},
				{name: "rom/ReadMe.txt", body: []byte("a")},
				{name: "rom/readme.txt", body: []byte("b")},
			},
			wantCode: apperr.CodeInvalidPath,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			archivePath := filepath.Join(dir, tc.name+".tgz")
			writeBaselineFixture(t, archivePath, buildScriptTestArchive(t, tc.entries))
			preview, err := Inspect(ctx, archivePath, nil)
			if err != nil {
				t.Fatal(err)
			}
			repl := filepath.Join(dir, tc.name+"-cust.img")
			writeBaselineFixture(t, repl, []byte("updated cust"))
			outDir := filepath.Join(dir, tc.name+"-out")
			_, err = ExportScriptPackage(ctx, preview, []Replacement{
				{Member: "rom/images/cust.img", Source: repl},
			}, outDir, nil, RepackOptions{Rules: FilesystemRules{P2: true, P3: true, P4: true}}, nil)
			if err == nil || apperr.AsError(err).Code != tc.wantCode {
				t.Fatalf("got err=%v want code=%s", err, tc.wantCode)
			}
			if _, statErr := os.Stat(outDir); !os.IsNotExist(statErr) {
				t.Fatalf("failed export left output dir: %v", statErr)
			}
		})
	}
}
