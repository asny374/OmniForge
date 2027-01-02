package bootimg

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestReq03FstabSARRootMappingAndDualEntryNoDuplicateErofs(t *testing.T) {
	dir := t.TempDir()
	fstabRel := "fstab.qcom"
	fstabContent := strings.Join([]string{
		"system / erofs ro wait,slotselect,avb=vbmeta_system,logical,first_stage_mount",
		"vendor /vendor erofs ro wait,slotselect,avb,logical,first_stage_mount",
		"vendor /vendor ext4 ro,barrier=1,inlinecrypt,discard wait,slotselect,avb,logical,first_stage_mount",
		"product /product ext4 ro,barrier=1,inlinecrypt wait,slotselect,avb,logical,first_stage_mount",
	}, "\n") + "\n"
	if err := os.WriteFile(filepath.Join(dir, fstabRel), []byte(fstabContent), 0o644); err != nil {
		t.Fatal(err)
	}

	// 1. System-as-Root "/" must match partition "system" in ValidateFstabAgainstPartitionFS!
	rep, err := ValidateFstabAgainstPartitionFS(dir, fstabRel, map[string]string{
		"system":  "ext4", // mismatch vs erofs at "/"
		"product": "ext4", // matches
	})
	if err != nil {
		t.Fatalf("ValidateFstabAgainstPartitionFS failed: %v", err)
	}
	if rep.Checked != 2 || rep.Consistent || len(rep.Issues) != 1 || rep.Issues[0].MountPoint != "/" {
		t.Fatalf("expected SAR '/' mismatch detected with checked=2, got %+v", rep)
	}

	// 2. Converting ext4 -> erofs on dual-entry /vendor must NOT create a duplicate erofs line,
	//    and on /product must strip ext4-only inlinecrypt flag!
	patched, err := PatchFstabFile(dir, fstabRel, FstabPatchOptions{
		ConvertFsFrom:      "ext4",
		ConvertFsTo:        "erofs",
		InsertExt4Fallback: true,
	})
	if err != nil {
		t.Fatalf("PatchFstabFile failed: %v", err)
	}
	rawAfter, _ := os.ReadFile(filepath.Join(dir, fstabRel))
	afterText := string(rawAfter)
	erofsVendorCount := 0
	for _, line := range strings.Split(afterText, "\n") {
		f := strings.Fields(line)
		if len(f) >= 4 && f[1] == "/vendor" && f[2] == "erofs" {
			erofsVendorCount++
		}
		if len(f) >= 4 && f[1] == "/product" && f[2] == "erofs" && strings.Contains(f[3], "inlinecrypt") {
			t.Fatalf("ext4-only mount flag inlinecrypt must be stripped when converting to erofs: %s", line)
		}
	}
	if erofsVendorCount != 1 {
		t.Fatalf("expected exactly 1 erofs line for /vendor (no duplicate!), got %d\n%s\npatch=%+v", erofsVendorCount, afterText, patched)
	}
}
