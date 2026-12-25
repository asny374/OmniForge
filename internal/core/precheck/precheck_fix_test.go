package precheck

import (
	"context"
	"encoding/base64"
	"encoding/binary"
	"os"
	"path/filepath"
	"testing"

	"omniforge/internal/core/superimage"
)

func TestInspectSuper_MultiReplacementAllowResizeAndDuplicate(t *testing.T) {
	l := sampleSuperLayout() // group limit 7 MiB, AB half 8 MiB, system_a=4 MiB, vendor_a=2 MiB
	dir := t.TempDir()

	img3M := filepath.Join(dir, "3m.img")
	img5M := filepath.Join(dir, "5m.img")
	if err := os.WriteFile(img3M, make([]byte, 3<<20), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(img5M, make([]byte, 5<<20), 0o644); err != nil {
		t.Fatal(err)
	}

	// 1. Single oversized vendor_a (3 MiB > 2 MiB) with AllowResize=true fits within group (4+3=7 MiB) and AB half (8 MiB) -> PASS.
	resOK := InspectSuper(context.Background(), SuperRequest{
		Layout: l,
		Replacements: []superimage.Replacement{
			{Partition: "vendor_a", Path: img3M},
		},
		AllowResize: true,
		EnableP4:    true,
	})
	if !resOK.Passed || resOK.ProjectedLogicalBytes != 7<<20 {
		t.Fatalf("expected AllowResize single replacement to pass at 7 MiB, got %+v", resOK)
	}

	// 2. Two replacements (system_a -> 5 MiB, vendor_a -> 3 MiB) with AllowResize=true:
	//    Each individually would fit 7 MiB group if checked alone, but combined = 8 MiB > 7 MiB group limit -> BLOCKED.
	resCum := InspectSuper(context.Background(), SuperRequest{
		Layout: l,
		Replacements: []superimage.Replacement{
			{Partition: "system_a", Path: img5M},
			{Partition: "vendor_a", Path: img3M},
		},
		AllowResize: true,
		EnableP4:    true,
	})
	if resCum.Passed || resCum.ProjectedLogicalBytes != 8<<20 {
		t.Fatalf("expected cumulative multi-replacement to block at 8 MiB > 7 MiB group, got %+v", resCum)
	}
	foundGroupOver := false
	for _, f := range resCum.Findings {
		if f.Code == CodeSuperReplaceGroupOver {
			foundGroupOver = true
		}
		if f.Code == CodeSuperReplaceOversize {
			t.Fatalf("AllowResize=true must skip CodeSuperReplaceOversize, got %+v", f)
		}
	}
	if !foundGroupOver {
		t.Fatalf("expected CodeSuperReplaceGroupOver finding, got %+v", resCum.Findings)
	}

	// 3. Duplicate partition replacement -> BLOCKED with CodeSuperReplaceInvalid.
	resDup := InspectSuper(context.Background(), SuperRequest{
		Layout: l,
		Replacements: []superimage.Replacement{
			{Partition: "vendor_a", Path: img3M},
			{Partition: "vendor_a", Path: img3M},
		},
		AllowResize: true,
		EnableP4:    true,
	})
	if resDup.Passed {
		t.Fatalf("expected duplicate partition replacement to block")
	}
}

func TestExtendedFixes_MicroLZMAAndP6DeviceUnchecked(t *testing.T) {
	maj, min, lbl := requiredKernelForCompressor("microlzma")
	if maj != 5 || min != 16 || lbl != "lzma" {
		t.Fatalf("expected microlzma -> 5.16 lzma, got %d.%d %q", maj, min, lbl)
	}

	devRB := uint64(5)
	rule, details, err := CheckP6ARBRollback(context.Background(), P6Request{
		DeviceRollback: &devRB,
	})
	if err != nil {
		t.Fatalf("CheckP6ARBRollback failed: %v", err)
	}
	if details.DeviceStatus != "unchecked" {
		t.Fatalf("expected DeviceStatus='unchecked' when candidate rollback is nil, got %q", details.DeviceStatus)
	}
	if rule.WarningCount == 0 {
		t.Fatalf("expected warning finding when candidate rollback is unreadable against device rollback")
	}
}

func TestDecodeVfsCapStrictLengthsAndUnknownRevision(t *testing.T) {
	// V1 valid (12 bytes)
	v1 := make([]byte, 12)
	binary.LittleEndian.PutUint32(v1[0:4], 0x01000001)
	binary.LittleEndian.PutUint32(v1[4:8], 0x00000020)
	if caps, ok := decodeVfsCap(v1); !ok || caps != 0x20 {
		t.Fatalf("expected valid V1 cap, got %x %v", caps, ok)
	}
	// V1 wrong length (16 bytes) -> false
	if _, ok := decodeVfsCap(append(v1, 0, 0, 0, 0)); ok {
		t.Fatal("expected V1 with wrong length to fail")
	}
	// V2 valid (20 bytes)
	v2 := make([]byte, 20)
	binary.LittleEndian.PutUint32(v2[0:4], 0x02000001)
	binary.LittleEndian.PutUint32(v2[4:8], 0x11)
	binary.LittleEndian.PutUint32(v2[12:16], 0x22)
	if caps, ok := decodeVfsCap(v2); !ok || caps != ((uint64(0x22)<<32)|0x11) {
		t.Fatalf("expected valid V2 cap, got %x %v", caps, ok)
	}
	// V3 requires 24 bytes (20 bytes must fail!)
	v3Short := make([]byte, 20)
	binary.LittleEndian.PutUint32(v3Short[0:4], 0x03000001)
	if _, ok := decodeVfsCap(v3Short); ok {
		t.Fatal("expected 20-byte V3 cap to fail")
	}
	v3 := make([]byte, 24)
	binary.LittleEndian.PutUint32(v3[0:4], 0x03000001)
	binary.LittleEndian.PutUint32(v3[4:8], 0x05)
	if caps, ok := decodeVfsCap(v3); !ok || caps != 0x05 {
		t.Fatalf("expected valid 24-byte V3 cap, got %x %v", caps, ok)
	}
	// Unknown revision (0x04000000) -> false
	unk := make([]byte, 20)
	binary.LittleEndian.PutUint32(unk[0:4], 0x04000001)
	if _, ok := decodeVfsCap(unk); ok {
		t.Fatal("expected unknown revision to fail")
	}
}

func TestP2MissingFileContextWithValidSELinuxXattrIsFixable(t *testing.T) {
	work, ctxDir, bundle := setupFixture(t)
	target := "etc/载体 配置.prop"
	delete(bundle.FileContexts, target)
	bundle.SecurityXattrs = map[string]map[string]string{
		target: {
			"security.selinux": base64.StdEncoding.EncodeToString([]byte("u:object_r:vendor_configs_file:s0\x00")),
		},
	}
	if err := bundle.Save(ctxDir); err != nil {
		t.Fatal(err)
	}

	rep, err := InspectPartition(context.Background(), PartitionRequest{
		WorkTreeDir: work,
		ContextDir:  ctxDir,
		EnableP2:    true,
		EnableP3:    true,
	})
	if err != nil {
		t.Fatal(err)
	}
	if rep.Passed || rep.FixableBlocking != 1 {
		t.Fatalf("expected 1 fixable blocking P2 mismatch, got passed=%v fixableBlocking=%d findings=%+v", rep.Passed, rep.FixableBlocking, rep.Rules[0].Findings)
	}

	applied, err := ApplyConfirmedFixes(context.Background(), ApplyFixesRequest{
		WorkTreeDir: work,
		ContextDir:  ctxDir,
		ApplyP2:     true,
	})
	if err != nil {
		t.Fatal(err)
	}
	if applied.AppliedP2 != 1 || !applied.Report.Passed {
		t.Fatalf("expected ApplyConfirmedFixes to resolve missing label from valid xattr, got %+v", applied)
	}
}
