package app

import (
	"os"
	"path/filepath"
	"testing"

	"omniforge/internal/core/porting"
	"omniforge/internal/core/sysinfo"
)

func TestPortingAnalyzeRPCsWithDualUnpackedPackages(t *testing.T) {
	tmp := sysinfo.ExpandLongPath(t.TempDir())
	dataRoot := filepath.Join(tmp, "OmniForge_Data")
	svc, err := NewService(dataRoot)
	if err != nil {
		t.Fatalf("NewService failed: %v", err)
	}
	defer svc.Shutdown(nil)

	donor := filepath.Join(tmp, "donor_rom")
	base := filepath.Join(tmp, "base_rom")
	writeFile := func(p, content string) {
		t.Helper()
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	writeFile(filepath.Join(donor, "03-已解包分区", "system", "work", "system", "build.prop"), "ro.build.version.incremental=OS2.0\nro.product.model=Donor\n")
	writeFile(filepath.Join(donor, "03-已解包分区", "product", "work", "product", "etc", "permissions", "p.xml"), `<permissions><feature name="android.hardware.nfc"/></permissions>`)
	writeFile(filepath.Join(base, "03-已解包分区", "system", "work", "system", "build.prop"), "ro.build.version.incremental=V14.0\nro.product.model=Target\n")
	writeFile(filepath.Join(base, "03-已解包分区", "vendor", "work", "vendor", "build.prop"), "ro.product.vendor.device=target_dev\n")

	partResp := svc.AnalyzePortingPartitions(donor, base, "", string(porting.PortSameBrand))
	if !partResp.OK || len(partResp.Data.Rows) != 3 {
		t.Fatalf("AnalyzePortingPartitions unexpected: %+v", partResp)
	}

	propResp := svc.AnalyzePortingProps(donor, base)
	if !propResp.OK || propResp.Data.ConflictCount < 2 {
		t.Fatalf("AnalyzePortingProps unexpected: %+v", propResp)
	}

	featResp := svc.AnalyzePortingFeatures(donor, base)
	if !featResp.OK || featResp.Data.TotalItems != 1 {
		t.Fatalf("AnalyzePortingFeatures unexpected: %+v", featResp)
	}
}
