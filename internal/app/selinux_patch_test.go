package app

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"omniforge/internal/core/devicelog"
	"omniforge/internal/core/porting"
)

func TestBatch2SELinuxDeniedLogSelectiveApplyAndSnapshotRollback(t *testing.T) {
	svc, err := NewService(t.TempDir())
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}
	defer svc.Shutdown(context.Background())

	rawLog := strings.Join([]string{
		`[   10.100] type=1400 audit(0.0:1): avc:  denied  { read } for comm="cam" scontext=u:r:hal_camera_default:s0 tcontext=u:object_r:vendor_camera_prop:s0 tclass=file permissive=0`,
		`[   10.105] type=1400 audit(0.0:2): avc:  denied  { open read } for comm="cam" scontext=u:r:hal_camera_default:s0 tcontext=u:object_r:vendor_camera_prop:s0 tclass=file permissive=0`,
		`12-31 12:00:11.000 500 500 W auditd: avc: denied { write } for scontext=u:r:hal_power_default:s0 tcontext=u:object_r:sysfs_devices_system_cpu:s0 tclass=file`,
		`12-31 12:00:12.000 600 600 W auditd: avc: denied { read } for scontext=u:r:untrusted_app:s0 tcontext=u:object_r:system_file:s0 tclass=file`,
	}, "\n")

	parsed := svc.ParseSELinuxDeniedLogText(rawLog)
	if !parsed.OK || parsed.Data.UniqueRules != 3 || parsed.Data.CameraCount != 1 || parsed.Data.PerfCount != 1 || parsed.Data.GeneralCount != 1 {
		t.Fatalf("unexpected ParseSELinuxDeniedLogText result: %+v", parsed)
	}

	workTree := filepath.Join(t.TempDir(), "system_work")
	cilPath := filepath.Join(workTree, "etc", "selinux", "plat_sepolicy.cil")
	if err := os.MkdirAll(filepath.Dir(cilPath), 0o755); err != nil {
		t.Fatal(err)
	}
	origBody := "(allow init rootfs (dir (read)))\n"
	if err := os.WriteFile(cilPath, []byte(origBody), 0o644); err != nil {
		t.Fatal(err)
	}

	// Discover finds plat_sepolicy.cil
	disc := svc.DiscoverSELinuxPolicyFiles(workTree)
	if !disc.OK || len(disc.Data) != 1 || disc.Data[0] != "etc/selinux/plat_sepolicy.cil" {
		t.Fatalf("unexpected DiscoverSELinuxPolicyFiles: %+v", disc)
	}

	// Select ONLY camera + perf rules; leave general untrusted_app rule unchecked.
	var selectedIDs []string
	for _, r := range parsed.Data.Rules {
		if r.Category == devicelog.SELinuxCategoryCamera || r.Category == devicelog.SELinuxCategoryPerf {
			selectedIDs = append(selectedIDs, r.ID)
		}
	}

	prev := svc.PreviewSELinuxPolicyPatch(SELinuxPatchRequest{
		WorkTreeRoot:  workTree,
		TargetRelPath: "etc/selinux/plat_sepolicy.cil",
		Rules:         parsed.Data.Rules,
		SelectedIDs:   selectedIDs,
	})
	if !prev.OK || prev.Data.AddedCount != 2 || prev.Data.Format != "cil" {
		t.Fatalf("unexpected PreviewSELinuxPolicyPatch: %+v", prev)
	}
	if strings.Contains(prev.Data.DiffText, "untrusted_app") {
		t.Fatalf("unchecked rule leaked into diff preview:\n%s", prev.Data.DiffText)
	}

	boardResp := svc.CreatePortingBoard("SELinux 补规则测试", "cross_brand")
	if !boardResp.OK || boardResp.Data.ID == "" {
		t.Fatalf("CreatePortingBoard failed: %+v", boardResp.Error)
	}
	board := boardResp.Data
	seCard := porting.NewCard(porting.CardModifySELinux, porting.ColModify)
	seCard.Config["targetRoot"] = workTree
	board.Cards = append(board.Cards, seCard)
	if saved := svc.SavePortingBoard(board); !saved.OK {
		t.Fatalf("SavePortingBoard failed: %+v", saved.Error)
	}

	applied := svc.ApplySELinuxPolicyPatch(SELinuxPatchRequest{
		BoardID:       board.ID,
		CardID:        seCard.ID,
		WorkTreeRoot:  workTree,
		TargetRelPath: "etc/selinux/plat_sepolicy.cil",
		Rules:         parsed.Data.Rules,
		SelectedIDs:   selectedIDs,
	})
	if !applied.OK || applied.Data.SnapshotID == "" || applied.Data.AddedCount != 2 {
		t.Fatalf("ApplySELinuxPolicyPatch failed: %+v", applied)
	}

	patchedBytes, err := os.ReadFile(cilPath)
	if err != nil {
		t.Fatal(err)
	}
	patchedText := string(patchedBytes)
	if !strings.Contains(patchedText, "(allow hal_camera_default vendor_camera_prop (file (open read)))") ||
		!strings.Contains(patchedText, "(allow hal_power_default sysfs_devices_system_cpu (file (write)))") {
		t.Fatalf("expected checked CIL rules in plat_sepolicy.cil:\n%s", patchedText)
	}
	if strings.Contains(patchedText, "untrusted_app") {
		t.Fatalf("unchecked rule was written to disk:\n%s", patchedText)
	}

	// Roll back via existing porting snapshot rollback!
	rb := svc.RollbackPortingSnapshot(applied.Data.BoardID, applied.Data.SnapshotID)
	if !rb.OK {
		t.Fatalf("RollbackPortingSnapshot failed: %+v", rb.Error)
	}
	restoredBytes, err := os.ReadFile(cilPath)
	if err != nil {
		t.Fatal(err)
	}
	if string(restoredBytes) != origBody {
		t.Fatalf("rollback did not restore original plat_sepolicy.cil:\ngot:  %q\nwant: %q", string(restoredBytes), origBody)
	}
}
