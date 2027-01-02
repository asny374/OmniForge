package fastboot

import (
	"archive/zip"
	"path/filepath"
	"strings"
	"testing"
)

func TestReq10FlashTemplatesAndTwrpSkeletonZip(t *testing.T) {
	bundle := GenerateFlashTemplates(FlashTemplateOptions{
		AB:                true,
		DynamicPartitions: true,
		Vendor:            "qualcomm",
		IncludeWipe:       true,
	})
	for _, want := range []string{"${super}", "${vbmeta_system}", "reboot fastboot", "flash dtbo", "set_active a", "-w"} {
		if !strings.Contains(bundle.FastbootBat, want) || !strings.Contains(bundle.FastbootSh, want) {
			t.Fatalf("expected %q in both .bat and .sh templates", want)
		}
	}
	if !strings.Contains(bundle.TwrpUpdateBinary, "${super}") || !strings.Contains(bundle.TwrpUpdaterScript, "${vbmeta_system}") {
		t.Fatalf("expected placeholders in TWRP scripts")
	}

	// MTK non-dynamic A-only template
	mtk := GenerateFlashTemplates(FlashTemplateOptions{
		AB:                false,
		DynamicPartitions: false,
		Vendor:            "mtk",
	})
	if !strings.Contains(mtk.FastbootSh, "flash preloader") || strings.Contains(mtk.FastbootSh, "reboot fastboot") {
		t.Fatalf("unexpected MTK A-only template:\n%s", mtk.FastbootSh)
	}

	// Export TWRP zip skeleton
	outZip := filepath.Join(t.TempDir(), "twrp-skeleton.zip")
	if _, err := ExportTwrpSkeletonZip(bundle.Options, outZip); err != nil {
		t.Fatalf("ExportTwrpSkeletonZip failed: %v", err)
	}
	zr, err := zip.OpenReader(outZip)
	if err != nil {
		t.Fatalf("open exported zip: %v", err)
	}
	defer zr.Close()
	names := map[string]bool{}
	for _, f := range zr.File {
		names[f.Name] = true
	}
	if !names["META-INF/com/google/android/update-binary"] || !names["META-INF/com/google/android/updater-script"] {
		t.Fatalf("missing META-INF files in zip: %+v", names)
	}
}
