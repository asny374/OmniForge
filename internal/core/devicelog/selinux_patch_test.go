package devicelog

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const realisticPortingAVCSample = `
[   14.210112] type=1400 audit(1735600014.210:41): avc:  denied  { read } for  pid=1120 comm="provider@2.7-se" name="u:object_r:vendor_camera_prop:s0" dev="tmpfs" ino=18312 scontext=u:r:hal_camera_default:s0 tcontext=u:object_r:vendor_camera_prop:s0 tclass=file permissive=0
[   14.215889] type=1400 audit(1735600014.215:42): avc:  denied  { open getattr } for  pid=1120 comm="provider@2.7-se" name="u:object_r:vendor_camera_prop:s0" dev="tmpfs" ino=18312 scontext=u:r:hal_camera_default:s0 tcontext=u:object_r:vendor_camera_prop:s0 tclass=file permissive=0
[   14.219002] type=1400 audit(1735600014.219:43): avc:  denied  { read open } for  pid=1120 comm="provider@2.7-se" scontext=u:r:hal_camera_default:s0 tcontext=u:object_r:vendor_camera_prop:s0 tclass=file permissive=0
12-31 12:00:15.300   890   890 W auditd  : type=1400 audit(0.0:44): avc: denied { write } for comm="power@1.3-servi" name="scaling_max_freq" dev="sysfs" ino=9911 scontext=u:r:hal_power_default:s0 tcontext=u:object_r:sysfs_devices_system_cpu:s0 tclass=file permissive=0
12-31 12:00:15.410   890   890 W auditd  : type=1400 audit(0.0:45): avc: denied { open write } for comm="power@1.3-servi" name="scaling_max_freq" dev="sysfs" ino=9911 scontext=u:r:hal_power_default:s0 tcontext=u:object_r:sysfs_devices_system_cpu:s0 tclass=file permissive=0
12-31 12:00:16.001  2100  2100 W auditd  : type=1400 audit(0.0:46): avc: denied { find } for service=oplus.hardware.orms.IOrmsService pid=2100 scontext=u:r:system_server:s0 tcontext=u:object_r:vendor_perf_service:s0 tclass=service_manager permissive=0
12-31 12:00:16.500  1500  1500 W auditd  : type=1400 audit(0.0:47): avc: denied { read } for name="build.prop" scontext=u:r:system_app:s0:c512,c768 tcontext=u:object_r:vendor_default_prop:s0 tclass=file permissive=0
12-31 12:00:16.600  1500  1500 W auditd  : Normal non-avc info line that must be ignored
`

func TestParseAVCDeniedTextDedupGroupingAndSelectiveCILPreview(t *testing.T) {
	ext := ParseAVCDeniedText(realisticPortingAVCSample)
	if ext.TotalDenials != 7 {
		t.Fatalf("expected 7 total avc denials, got %d", ext.TotalDenials)
	}
	if ext.UniqueRules != 4 {
		t.Fatalf("expected 4 deduplicated rules, got %d (%+v)", ext.UniqueRules, ext.Rules)
	}
	if ext.CameraCount != 1 || ext.PerfCount != 2 || ext.GeneralCount != 1 {
		t.Fatalf("unexpected category counts: cam=%d perf=%d general=%d", ext.CameraCount, ext.PerfCount, ext.GeneralCount)
	}
	if !strings.Contains(ext.Disclaimer, "不保证补完即可开机") {
		t.Fatalf("expected explicit disclaimer, got %q", ext.Disclaimer)
	}

	var camRule, generalRule SELinuxAllowRule
	for _, r := range ext.Rules {
		switch r.ID {
		case "hal_camera_default|vendor_camera_prop|file":
			camRule = r
		case "system_app|vendor_default_prop|file":
			generalRule = r
		}
	}
	if camRule.HitCount != 3 || camRule.Category != SELinuxCategoryCamera {
		t.Fatalf("camera rule aggregation mismatch: %+v", camRule)
	}
	wantCIL := "(allow hal_camera_default vendor_camera_prop (file (getattr open read)))"
	if camRule.CILRuleText != wantCIL {
		t.Fatalf("camera CIL mismatch:\ngot:  %s\nwant: %s", camRule.CILRuleText, wantCIL)
	}
	wantTE := "allow hal_camera_default vendor_camera_prop:file { getattr open read };"
	if camRule.RuleText != wantTE {
		t.Fatalf("camera TE mismatch:\ngot:  %s\nwant: %s", camRule.RuleText, wantTE)
	}
	if generalRule.Category != SELinuxCategoryGeneral {
		t.Fatalf("general rule category mismatch: %+v", generalRule)
	}

	// Empty selection must be rejected (no auto-select-all default).
	workTree := t.TempDir()
	cilPath := filepath.Join(workTree, "etc", "selinux", "plat_sepolicy.cil")
	if err := os.MkdirAll(filepath.Dir(cilPath), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(cilPath, []byte("(typeattributeset base_typeattr_1 (domain))\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	if _, err := BuildSELinuxPatchPreview(workTree, "etc/selinux/plat_sepolicy.cil", "", ext.Rules, nil); err == nil {
		t.Fatal("expected empty selectedIDs to be rejected")
	}

	// Check ONLY the camera rule; unchecked perf & general rules MUST NOT appear in preview/patched content.
	preview, err := BuildSELinuxPatchPreview(workTree, "etc/selinux/plat_sepolicy.cil", "", ext.Rules, []string{camRule.ID})
	if err != nil {
		t.Fatalf("BuildSELinuxPatchPreview failed: %v", err)
	}
	if preview.Format != "cil" || preview.AddedCount != 1 || !preview.FileExists {
		t.Fatalf("unexpected preview summary: %+v", preview)
	}
	if !strings.Contains(preview.PatchedContent, wantCIL) || !strings.Contains(preview.DiffText, "+"+wantCIL) {
		t.Fatalf("expected checked CIL rule in preview/diff:\n%s", preview.DiffText)
	}
	if strings.Contains(preview.PatchedContent, "hal_power_default") || strings.Contains(preview.PatchedContent, "system_app") {
		t.Fatalf("unchecked rules leaked into patched content:\n%s", preview.PatchedContent)
	}
}
