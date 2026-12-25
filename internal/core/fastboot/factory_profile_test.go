package fastboot

import (
	"archive/tar"
	"context"
	"crypto/md5"
	"fmt"
	"hash/crc32"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

const fixtureAliasProfile = `sparse_file_list = {"vendor": "vendor.img"}
unsparse_file_list = {
    "aop_a": "aop.img",
    "aop_ab": "aop.img",
    "aop_b": "other.img",
}
file_list = dict(unsparse_file_list, **sparse_file_list)
max_download_size = 256 * 1024 * 1024;
cmdarg = './flash_gen_resparsecount' + ' -S ' + str(max_download_size)
`

func TestReadFactoryChecksumProfile(t *testing.T) {
	profile := readFactoryChecksumProfile([]byte(fixtureAliasProfile))
	if profile.downloadLimit != 256<<20 || profile.aliases["aop_a"] != (factoryImageMapping{"aop.img", true}) ||
		profile.aliases["vendor"] != (factoryImageMapping{"vendor.img", false}) {
		t.Fatalf("unexpected factory profile: %+v", profile)
	}
	for _, script := range []string{
		fixtureAliasProfile + "file_list['aop_a'] = 'other.img'\n",
		fixtureAliasProfile + "if flag:\n    unsparse_file_list = {}\n",
		strings.Replace(fixtureAliasProfile, `"aop_a": "aop.img"`, `"aop_a": "../aop.img"`, 1),
	} {
		if readFactoryChecksumProfile([]byte(script)).aliases != nil {
			t.Fatal("unrecognized mapping was accepted")
		}
	}
	for _, script := range []string{
		fixtureAliasProfile + "if flag:\n    max_download_size *= 2\n",
		strings.Replace(fixtureAliasProfile, "256 * 1024 * 1024", "99999 * 1024 * 1024", 1),
	} {
		if readFactoryChecksumProfile([]byte(script)).downloadLimit != 0 {
			t.Fatal("ambiguous or out-of-range limit was accepted")
		}
	}
}

func TestFactoryChecksumProfilePolarisOriginal(t *testing.T) {
	root := os.Getenv("OMNIFORGE_TEST_FACTORY_FASTBOOT_EXPANDED")
	if root == "" {
		t.Skip("set the expanded polaris original archive directory")
	}
	read := func(name string) []byte {
		t.Helper()
		data, err := os.ReadFile(filepath.Join(root, name))
		if err != nil {
			t.Fatal(err)
		}
		return data
	}
	profile := readFactoryChecksumProfile(read("flash_gen_crc_list.py"))
	entries := readFactoryCRC(read("images/crclist.txt"), false)
	keys, unmapped := profile.crcKeys("xbl.img", "xbl", entries)
	if profile.downloadLimit != 512<<20 || !slices.Equal(keys, []string{"xbl_a", "xbl_ab", "xbl_b"}) || len(unmapped) != 0 {
		t.Fatalf("unexpected original profile: limit=%d keys=%v unmapped=%v", profile.downloadLimit, keys, unmapped)
	}
	want := fmt.Sprintf("%#x", crc32.ChecksumIEEE(read("images/xbl.img")))
	for _, key := range keys {
		if entries[key].value != want || !profile.aliases[key].rawCRC {
			t.Fatalf("original %s mapped to the wrong checksum: %s, want %s", key, entries[key].value, want)
		}
	}
	t.Logf("polaris original: %v map to xbl.img (CRC32 %s), download limit %d", keys, want, profile.downloadLimit)
}

func TestFactoryChecksumSyncUsesDeclaredAliases(t *testing.T) {
	const image, other = "rom/images/aop.img", "rom/images/other.img"
	const crcPath, md5Path = "rom/images/crclist.txt", "rom/md5sum.xml"
	old, next := []byte("vendor test bytes"), []byte("edited test bytes")
	oldCRC, nextCRC := crc32.ChecksumIEEE(old), crc32.ChecksumIEEE(next)
	originalList := fmt.Sprintf("CRC-LIST\r\naop_a %#x\r\naop_ab 0x1234\r\naop_b %#x\r\n", oldCRC, oldCRC)
	outputList := fmt.Sprintf("CRC-LIST\r\naop_a %#x\r\naop_ab 0x1234\r\naop_b %#x\r\n", nextCRC, oldCRC)
	md5List := func(image, crc string) string {
		return fmt.Sprintf("<root><digests><digest name=\"aop.img\" hash=\"md5\">%x</digest>"+
			"<digest name=\"crclist.txt\" hash=\"md5\">%x</digest></digests></root>", md5.Sum([]byte(image)), md5.Sum([]byte(crc)))
	}
	dir := t.TempDir()
	source, replacement, output := filepath.Join(dir, "source.tgz"), filepath.Join(dir, "payload.img"), filepath.Join(dir, "out.tgz")
	files := map[string]string{image: string(old), other: string(old), crcPath: originalList, md5Path: md5List(string(old), originalList),
		"rom/flash_all.sh": "fixture", "rom/flash_gen_crc_list.py": fixtureAliasProfile}
	writeChecksumTestArchive(t, source, files)
	if err := os.WriteFile(replacement, next, 0600); err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	preview, err := Inspect(ctx, source, nil)
	if err != nil {
		t.Fatal(err)
	}
	report, err := Repack(ctx, preview, []Replacement{{Member: image, Source: replacement}}, output, 1, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(report.ChecksumUpdates) != 3 || !slices.ContainsFunc(report.ChecksumUpdates, func(update FactoryChecksumUpdate) bool {
		return update.Entry == "aop_a" && update.Target == image
	}) || len(report.ChecksumIssues) != 1 {
		t.Fatalf("unexpected alias results: %+v %+v", report.ChecksumUpdates, report.ChecksumIssues)
	}
	issue := report.ChecksumIssues[0]
	if issue.Entry != "aop_ab" || issue.Code != "original_mismatch" || issue.Expected != "0x1234" || issue.Actual != fmt.Sprintf("%#x", oldCRC) {
		t.Fatalf("wrong diagnostic for stale alias: %+v", issue)
	}
	files[crcPath], files[md5Path], files[image] = outputList, md5List(string(next), outputList), string(next)
	_, err = scan(ctx, output, nil, func(header *tar.Header, input io.Reader) error {
		data, err := io.ReadAll(input)
		if err != nil {
			return err
		}
		if string(data) != files[header.Name] {
			t.Errorf("unexpected %s body: %q", header.Name, data)
		}
		delete(files, header.Name)
		return nil
	})
	if err != nil || len(files) != 0 {
		t.Fatalf("output did not include all expected files: %v %v", err, files)
	}
}
