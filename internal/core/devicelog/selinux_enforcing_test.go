package devicelog

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestReq01SELinuxEnforcingTwoRoundsNoDuplicatesNeverallowAndRollback(t *testing.T) {
	root := t.TempDir()
	cilPath := filepath.Join(root, "etc", "selinux", "plat_sepolicy.cil")
	if err := os.MkdirAll(filepath.Dir(cilPath), 0o755); err != nil {
		t.Fatal(err)
	}
	initialPolicy := strings.Join([]string{
		"(allow hal_camera_default sysfs (file (read)))",
		"(neverallow untrusted_app block_device (blk_file (write)))",
	}, "\n") + "\n"
	if err := os.WriteFile(cilPath, []byte(initialPolicy), 0o644); err != nil {
		t.Fatal(err)
	}

	// >=3 domains, >=10 AVC entries (including 1 neverallow conflict)
	rawAVC := strings.Join([]string{
		`avc: denied { open } for scontext=u:r:hal_camera_default:s0 tcontext=u:object_r:sysfs:s0 tclass=file permissive=1`,
		`avc: denied { getattr } for scontext=u:r:hal_camera_default:s0 tcontext=u:object_r:sysfs:s0 tclass=file permissive=1`,
		`avc: denied { ioctl } for scontext=u:r:hal_camera_default:s0 tcontext=u:object_r:video_device:s0 tclass=chr_file permissive=1`,
		`avc: denied { read } for scontext=u:r:hal_camera_default:s0 tcontext=u:object_r:video_device:s0 tclass=chr_file permissive=1`,
		`avc: denied { read } for scontext=u:r:hal_audio_default:s0 tcontext=u:object_r:audio_device:s0 tclass=chr_file permissive=1`,
		`avc: denied { write } for scontext=u:r:hal_audio_default:s0 tcontext=u:object_r:audio_device:s0 tclass=chr_file permissive=1`,
		`avc: denied { open } for scontext=u:r:hal_audio_default:s0 tcontext=u:object_r:audio_device:s0 tclass=chr_file permissive=1`,
		`avc: denied { call } for scontext=u:r:hal_power_default:s0 tcontext=u:r:servicemanager:s0 tclass=binder permissive=1`,
		`avc: denied { transfer } for scontext=u:r:hal_power_default:s0 tcontext=u:r:servicemanager:s0 tclass=binder permissive=1`,
		`avc: denied { write } for scontext=u:r:untrusted_app:s0 tcontext=u:object_r:block_device:s0 tclass=blk_file permissive=1`,
	}, "\n")

	extracted := ParseAVCDeniedText(rawAVC)
	if len(extracted.Rules) < 4 {
		t.Fatalf("expected >=4 aggregated rules, got %d", len(extracted.Rules))
	}

	cands, err := EvaluateSELinuxCandidates(root, "etc/selinux/plat_sepolicy.cil", "cil", extracted.Rules, nil)
	if err != nil {
		t.Fatalf("EvaluateSELinuxCandidates failed: %v", err)
	}

	var safeIDs []string
	var conflictID string
	for _, c := range cands {
		if c.Status == SELinuxCandidateNeverallowConflict {
			conflictID = c.ID
		} else {
			safeIDs = append(safeIDs, c.ID)
		}
	}
	if conflictID == "" {
		t.Fatalf("expected neverallow conflict detection for untrusted_app -> block_device, got %+v", cands)
	}

	// 1. Selecting a neverallow conflict MUST be refused before writing!
	if _, err := BuildEnforcingPatchPlan(root, "etc/selinux/plat_sepolicy.cil", "cil", extracted.Rules, []string{conflictID}, nil); err == nil {
		t.Fatal("expected neverallow conflict selection to be rejected")
	}

	// 2. Round 1 with failing validator -> MUST auto-rollback so file matches snapshot byte-for-byte!
	plan1, err := BuildEnforcingPatchPlan(root, "etc/selinux/plat_sepolicy.cil", "cil", extracted.Rules, safeIDs, nil)
	if err != nil {
		t.Fatalf("BuildEnforcingPatchPlan failed: %v", err)
	}
	if plan1.ReplacedCount != 1 {
		t.Fatalf("expected 1 in-place replacement for hal_camera_default sysfs:file, got replaced=%d", plan1.ReplacedCount)
	}
	sessFail, failErr := ApplyEnforcingPatchWithVerify(context.Background(), plan1, rawAVC, 0, "", "", func(context.Context, string) (string, bool, string) {
		return "checkpolicy", false, "syntax error line 3"
	})
	if failErr == nil || !sessFail.RolledBack {
		t.Fatalf("expected validation failure and rollback, got err=%v sess=%+v", failErr, sessFail)
	}
	afterRollback, _ := os.ReadFile(cilPath)
	if string(afterRollback) != initialPolicy {
		t.Fatalf("workTree policy mismatch after rollback:\ngot:\n%s\nwant:\n%s", string(afterRollback), initialPolicy)
	}

	// 3. Round 1 with passing validator -> succeeds and sets CanSwitchEnforcing=true when unresolved=0
	sessOK, err := ApplyEnforcingPatchWithVerify(context.Background(), plan1, rawAVC, 0, "", "", func(context.Context, string) (string, bool, string) {
		return "checkpolicy", true, "ok"
	})
	if err != nil || !sessOK.CanSwitchEnforcing {
		t.Fatalf("expected round 1 apply + CanSwitchEnforcing=true, got err=%v sess=%+v", err, sessOK)
	}

	// 4. Round 2 with the exact same rules -> MUST NOT generate duplicate rules (AddedCount=0, ReplacedCount=0)!
	plan2, err := BuildEnforcingPatchPlan(root, "etc/selinux/plat_sepolicy.cil", "cil", extracted.Rules, safeIDs, nil)
	if err != nil {
		t.Fatalf("Round 2 BuildEnforcingPatchPlan failed: %v", err)
	}
	if plan2.AddedCount != 0 || plan2.ReplacedCount != 0 || plan2.SkippedExistingCount != len(safeIDs) {
		t.Fatalf("Round 2 should produce 0 duplicates, got added=%d replaced=%d skipped=%d", plan2.AddedCount, plan2.ReplacedCount, plan2.SkippedExistingCount)
	}

	// 5. Enforcing switch diff preview
	if err := os.WriteFile(filepath.Join(root, "bootconfig.txt"), []byte("# androidboot.selinux=permissive\nandroidboot.selinux=permissive\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	sw, err := BuildEnforcingModeSwitchDiff(root)
	if err != nil || len(sw.Files) != 1 || !strings.Contains(sw.CombinedDiff, "+androidboot.selinux=enforcing") {
		t.Fatalf("unexpected Enforcing switch diff: %+v err=%v", sw, err)
	}
	if sw.Files[0].Line != 2 {
		t.Fatalf("expected commented line 1 skipped and line 2 matched, got %+v", sw.Files[0])
	}

	// 6. Verify snapshot was stored OUTSIDE WorkTreeRoot (worktree must NEVER contain .omniforge-selinux-snap-*!)
	if sessOK.SnapshotPath == "" {
		t.Fatal("expected non-empty SnapshotPath")
	}
	if rel, rErr := filepath.Rel(root, sessOK.SnapshotPath); rErr == nil && filepath.IsLocal(rel) {
		t.Fatalf("SELinux snapshot must NEVER be written inside WorkTreeRoot: %s", sessOK.SnapshotPath)
	}
	if sessOK.TotalAVCCount < 10 {
		t.Fatalf("expected TotalAVCCount >= 10 populated from rawAVCText, got %d", sessOK.TotalAVCCount)
	}

	// 7. Attribute-based CIL typeattributeset neverallow check
	attrRoot := t.TempDir()
	attrCil := filepath.Join(attrRoot, "etc", "selinux", "plat_sepolicy.cil")
	_ = os.MkdirAll(filepath.Dir(attrCil), 0o755)
	_ = os.WriteFile(attrCil, []byte("(typeattributeset appdomain (untrusted_app isolated_app))\n(neverallow appdomain system_data_file (file (write)))\n"), 0o644)
	attrCands, err := EvaluateSELinuxCandidates(attrRoot, "etc/selinux/plat_sepolicy.cil", "cil", []SELinuxAllowRule{
		{ID: "r-attr", SourceContext: "isolated_app", TargetContext: "system_data_file", TClass: "file", Permissions: []string{"write"}},
	}, nil)
	if err != nil || len(attrCands) != 1 || attrCands[0].Status != SELinuxCandidateNeverallowConflict {
		t.Fatalf("expected CIL typeattributeset neverallow conflict for isolated_app, got %+v err=%v", attrCands, err)
	}
}
