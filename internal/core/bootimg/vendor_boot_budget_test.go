package bootimg

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestReq03FstabFallbackAndConsistencyAndReq07VendorBootBudgetBlock(t *testing.T) {
	// 1. REQ-03: Fstab cross-FS ext4 fallback insertion + consistency verification
	fdir := t.TempDir()
	origFstab := "system\t/system\text4\tro,barrier=1\twait,logical,avb=vbmeta_system\n"
	if err := os.WriteFile(filepath.Join(fdir, "fstab.qcom"), []byte(origFstab), 0o644); err != nil {
		t.Fatal(err)
	}
	pRes, err := PatchFstabFile(fdir, "fstab.qcom", FstabPatchOptions{
		ConvertFsFrom:      "ext4",
		ConvertFsTo:        "erofs",
		InsertExt4Fallback: true,
	})
	if err != nil {
		t.Fatalf("PatchFstabFile failed: %v", err)
	}
	rawAfter, _ := os.ReadFile(filepath.Join(fdir, "fstab.qcom"))
	if !strings.Contains(string(rawAfter), "\terofs\t") || !strings.Contains(string(rawAfter), "\text4\t") {
		t.Fatalf("expected both erofs line and ext4 fallback line, got:\n%s", string(rawAfter))
	}
	if len(pRes.DiffPreview) < 3 {
		t.Fatalf("expected diff preview with fallback line, got %+v", pRes.DiffPreview)
	}

	consOK, err := ValidateFstabAgainstPartitionFS(fdir, "fstab.qcom", map[string]string{"system": "ext4"})
	if err != nil || !consOK.Consistent {
		t.Fatalf("expected ext4 fallback to satisfy consistency check, got %+v err=%v", consOK, err)
	}
	consBad, err := ValidateFstabAgainstPartitionFS(fdir, "fstab.qcom", map[string]string{"system": "f2fs"})
	if err != nil || consBad.Consistent || len(consBad.Issues) != 1 {
		t.Fatalf("expected f2fs mismatch issue, got %+v err=%v", consBad, err)
	}

	// 2. REQ-07: vendor_boot budget inspection & blocking overflow on repack
	vbImg := filepath.Join(t.TempDir(), "vendor_boot.img")
	v3 := &ParsedVendorBoot{
		Info: VendorBootInfo{
			HeaderVersion: 3,
			PageSize:      4096,
			Name:          "test_vb",
			Cmdline:       "androidboot.hardware=qcom",
		},
		VendorRamdisk: []byte("070701" + strings.Repeat("A", 120)),
		DTB:           []byte("DTB-PAYLOAD"),
	}
	rawVB, err := v3.Build(0)
	if err != nil {
		t.Fatalf("build v3 vendor_boot failed: %v", err)
	}
	if err := os.WriteFile(vbImg, rawVB, 0o644); err != nil {
		t.Fatal(err)
	}
	workDir := filepath.Join(t.TempDir(), "vb_work")
	if _, err := UnpackVendorBootToDir(vbImg, workDir); err != nil {
		t.Fatalf("UnpackVendorBootToDir failed: %v", err)
	}

	// Budget check with tight override limit -> OverBudget=true with exact overflow bytes
	budget, err := InspectVendorBootBudget(workDir, 1024)
	if err != nil {
		t.Fatalf("InspectVendorBootBudget failed: %v", err)
	}
	if !budget.OverBudget || budget.OverflowBytes <= 0 || budget.PartitionLimit != 1024 {
		t.Fatalf("expected OverBudget=true with limit=1024, got %+v", budget)
	}

	// Repack with BlockOnOverflow=true & tight MaxPartitionBytes -> MUST refuse repack!
	_, repErr := RepackVendorBootFromDir(workDir, t.TempDir(), VendorBootRepackOptions{
		MaxPartitionBytes: 1024,
		BlockOnOverflow:   true,
	})
	if repErr == nil || !strings.Contains(repErr.Error(), "超出") {
		t.Fatalf("expected overflow block error, got %v", repErr)
	}
}
