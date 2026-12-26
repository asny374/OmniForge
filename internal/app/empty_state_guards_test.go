package app

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"omniforge/internal/core/applog"
	"omniforge/internal/core/bootimg"
	"omniforge/internal/core/scheme"
	"omniforge/internal/core/sysinfo"
	"omniforge/internal/core/updater"
)

func TestEmptyStateCoreActionsRejectNoOpAndEmptyPaths(t *testing.T) {
	tmp := sysinfo.ExpandLongPath(t.TempDir())
	dataRoot := filepath.Join(tmp, "OmniForge_Data")
	svc, err := NewService(dataRoot)
	if err != nil {
		t.Fatal(err)
	}
	defer svc.Shutdown(nil)

	// 1. Semantic resource & odex tools must reject empty workTree / empty relPaths (must not scan CWD).
	if res := svc.ScanWorkTreeResources(""); res.OK {
		t.Errorf("ScanWorkTreeResources(\"\") unexpectedly succeeded")
	}
	if res := svc.ReplaceWorkTreeBootAnimation("", "", "", false); res.OK {
		t.Errorf("ReplaceWorkTreeBootAnimation empty args unexpectedly succeeded")
	}
	if res := svc.ReplaceWorkTreeFont("", "", ""); res.OK {
		t.Errorf("ReplaceWorkTreeFont empty args unexpectedly succeeded")
	}
	if res := svc.ReplaceWorkTreeImage("", "", ""); res.OK {
		t.Errorf("ReplaceWorkTreeImage empty args unexpectedly succeeded")
	}
	if res := svc.StripRedundantOdex("", nil); res.OK {
		t.Errorf("StripRedundantOdex empty args unexpectedly succeeded")
	}
	if res := svc.StripRedundantOdex(tmp, []string{}); res.OK {
		t.Errorf("StripRedundantOdex empty relPaths unexpectedly succeeded")
	}

	// 2. Debloat checklist export must reject empty workTree.
	if res := svc.ExportDebloatChecklist("", filepath.Join(tmp, "checklist.md"), nil); res.OK {
		t.Errorf("ExportDebloatChecklist(\"\") unexpectedly succeeded")
	}

	// 3. Disk space query must reject empty dirPath.
	if res := svc.QueryDiskSpace(""); res.OK {
		t.Errorf("QueryDiskSpace(\"\") unexpectedly succeeded")
	}

	// 4. Device log analysis & filtered export must reject when 0 log lines exist.
	if res := svc.AnalyzeCurrentDeviceLogs(); res.OK {
		t.Errorf("AnalyzeCurrentDeviceLogs with 0 logs unexpectedly succeeded")
	}
	if res := svc.ExportFilteredDeviceLogs(filepath.Join(tmp, "empty-logs.txt"), applog.Filter{}); res.OK {
		t.Errorf("ExportFilteredDeviceLogs with 0 logs unexpectedly succeeded")
	}

	// 5. Project audit export must reject empty destination or empty workspace with 0 audit entries.
	if res := svc.ExportProjectAuditToFile("", applog.Filter{}); res.OK {
		t.Errorf("ExportProjectAuditToFile empty dst unexpectedly succeeded")
	}
	if res := svc.ExportProjectAuditToFile(filepath.Join(tmp, "audit.log"), applog.Filter{}); res.OK {
		t.Errorf("ExportProjectAuditToFile on empty workspace unexpectedly succeeded")
	}

	// 6. PatchFstabInDir must reject no-op call where all options are disabled.
	fstabDir := filepath.Join(tmp, "fstab-test")
	if err := os.MkdirAll(fstabDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(fstabDir, "fstab.qcom"), []byte("/dev/block/system /system ext4 ro,avb wait\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if res := svc.PatchFstabInDir(fstabDir, "fstab.qcom", bootimg.FstabPatchOptions{}); res.OK {
		t.Errorf("PatchFstabInDir with all options disabled unexpectedly succeeded")
	}

	// 7. BrowsePartition & ExtractSuperPartition must reject empty required arguments upfront.
	if res := svc.BrowsePartition("", "", "", 1); res.OK {
		t.Errorf("BrowsePartition empty source unexpectedly succeeded")
	}
	if res := svc.ExtractSuperPartition(filepath.Join(tmp, "super.img"), ""); res.OK {
		t.Errorf("ExtractSuperPartition empty partition name unexpectedly succeeded")
	}

	// 8. Payload structure generation must reject blank paths.
	if res := svc.GeneratePayloadStructure([]string{"", "   "}, tmp); res.OK {
		t.Errorf("GeneratePayloadStructure blank paths unexpectedly succeeded")
	}

	// 9. Updater DownloadUpdate must reject empty release fields.
	if res := svc.DownloadUpdate(updater.DownloadRequest{}); res.OK {
		t.Errorf("DownloadUpdate empty request unexpectedly succeeded")
	}

	// 10. MatchSchemes must reject all-empty match criteria.
	if res := svc.MatchSchemes(scheme.MatchInput{}); res.OK {
		t.Errorf("MatchSchemes empty input unexpectedly succeeded")
	}

	// 11. RunSchemePipeline with unpack step and empty packagePath must reject synchronously.
	rawYAML := `schema_version: 1
meta:
  id: test-empty-input
  name: Test Empty Input
pipeline:
  - step: unpack_package
`
	if res := svc.RunSchemePipeline(SchemeRunRequest{RawYAML: rawYAML, PackagePath: ""}); res.OK {
		t.Errorf("RunSchemePipeline with unpack_package and empty packagePath unexpectedly succeeded")
	}

	// 12. RemoveAVBKey for a non-existent key fingerprint must reject with not-found error.
	if res := svc.RemoveAVBKey(strings.Repeat("a", 64)); res.OK {
		t.Errorf("RemoveAVBKey for missing key unexpectedly succeeded")
	}
}
