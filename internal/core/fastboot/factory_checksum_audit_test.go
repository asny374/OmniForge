package fastboot

import (
	"context"
	"crypto/md5"
	"fmt"
	"hash/crc32"
	"path/filepath"
	"slices"
	"testing"
)

func TestAuditFactoryChecksumsReadsMetadataAndRejectsChangedArchive(t *testing.T) {
	const boot, gpt = "boot bytes", "partition table"
	crcList := fmt.Sprintf("CRC-LIST\naop_a %#x\naop_ab 0x1234\naop_b 0x2222\n", crc32.ChecksumIEEE([]byte(boot)))
	md5List := fmt.Sprintf("<root><digests><digest name=\"gpt.bin\" hash=\"md5\">%x</digest>"+
		"<digest name=\"crclist.txt\" hash=\"md5\">%x</digest>"+
		"<digest name=\"same.txt\" hash=\"md5\">%x</digest></digests></root>", md5.Sum([]byte(gpt)), md5.Sum([]byte(crcList)), md5.Sum([]byte("same")))
	files := map[string]string{
		"rom/images/aop.img": boot, "rom/images/gpt.bin": gpt, "rom/flash_all.sh": "fixture",
		"rom/md5sum.xml": md5List, "rom/images/crclist.txt": crcList,
		"rom/flash_gen_crc_list.py": fixtureAliasProfile, "rom/same.txt": "same", "rom/images/same.txt": "same",
		"rogue/md5sum.xml": "this folder is outside the firmware root",
	}
	source := filepath.Join(t.TempDir(), "原厂测试.tgz")
	writeChecksumTestArchive(t, source, files)
	ctx := context.Background()
	preview, err := Inspect(ctx, source, nil)
	if err != nil {
		t.Fatal(err)
	}
	report, err := AuditFactoryChecksums(ctx, preview, nil)
	if err != nil {
		t.Fatal(err)
	}
	if report.SourceSHA256 != preview.SHA256 || report.Manifests != 2 || report.Matched != 3 ||
		report.Mismatched != 1 || report.Unchecked != 2 || len(report.Entries) != 6 {
		t.Fatalf("unexpected audit: %+v", report)
	}
	if !slices.ContainsFunc(report.Entries, func(entry FactoryChecksumAuditEntry) bool {
		return entry.Entry == "aop_a" && entry.Target == "rom/images/aop.img" && entry.Status == "match"
	}) || !slices.ContainsFunc(report.Entries, func(entry FactoryChecksumAuditEntry) bool {
		return entry.Entry == "same.txt" && entry.Status == "unchecked" && entry.Reason != ""
	}) {
		t.Fatalf("audit did not resolve the alias or flag the ambiguous leaf: %+v", report.Entries)
	}
	files["rom/flash_all.sh"] = "replaced fixture"
	writeChecksumTestArchive(t, source, files)
	if _, err := AuditFactoryChecksums(ctx, preview, nil); err == nil {
		t.Fatal("audit accepted a source changed since preview")
	}
}
