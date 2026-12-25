package rommeta

import (
	"strings"
	"testing"
	"time"
)

func TestInspectXiaomiAndHyperOSIdentifiers(t *testing.T) {
	polaris := Inspect(`C:\ROM 样本\polaris_images_V12.5.1.0.QDGCNXM_20210707.0000.00_10.0_cn_fccb4b63b7.tgz`)
	if !polaris.Recognized || polaris.ModelCode != "polaris" || polaris.ModelName != "小米 MIX 2S" ||
		polaris.SystemFamily != "MIUI" || polaris.Version != "V12.5.1.0.QDGCNXM" ||
		polaris.VersionCode != "QDGCNXM" || polaris.AndroidVersion != "Android 10.0" ||
		polaris.RegionCode != "CN" || polaris.CarrierCode != "XM" || polaris.BuildDate != "20210707" {
		t.Fatalf("unexpected polaris parse: %+v", polaris)
	}

	dada := Inspect("dada_images_OS4.0.4.0.XOCCNXM_17.0.tgz")
	if !dada.Recognized || dada.ModelCode != "dada" || dada.ModelName != "小米 15" ||
		dada.SystemFamily != "HyperOS" || dada.Version != "OS4.0.4.0.XOCCNXM" ||
		dada.AndroidVersion != "Android 17.0" || dada.RegionCode != "CN" {
		t.Fatalf("unexpected dada parse: %+v", dada)
	}

	houji := Inspect("houji_global_images_OS1.0.5.0.UNCMIXM_20240220.0000.00_14.0_global_12345678.tgz")
	if !houji.Recognized || houji.ModelCode != "houji" || houji.RegionCode != "MI" ||
		!strings.Contains(houji.RegionLabel, "Global") {
		t.Fatalf("unexpected houji global parse: %+v", houji)
	}

	bareSuffix := Inspect("VNBEUXM")
	if !bareSuffix.Recognized || bareSuffix.ModelCode != "" || bareSuffix.AndroidVersion != "Android 15" ||
		bareSuffix.RegionCode != "EU" || bareSuffix.CarrierCode != "XM" {
		t.Fatalf("unexpected bare suffix parse: %+v", bareSuffix)
	}

	// Unknown input must remain unrecognized without fabricating values.
	unknown := Inspect("random_mystery_image_123.bin")
	if unknown.Recognized || unknown.ModelCode != "" || unknown.Version != "" {
		t.Fatalf("unknown input should not fabricate metadata: %+v", unknown)
	}
}

func TestRenderOutputNameSanitizesWindowsPaths(t *testing.T) {
	now := time.Date(2026, 12, 14, 15, 30, 45, 0, time.UTC)

	got := RenderOutputName("{model}_{version}_{date}", OutputNameVars{
		Model:   "polaris",
		Version: "V12.5.1.0.QDGCNXM",
	}, now)
	if got != "polaris_V12.5.1.0.QDGCNXM_20261214" {
		t.Fatalf("unexpected rendered name: %q", got)
	}

	// Illegal Windows characters and trailing dots/spaces must be sanitized.
	dirty := RenderOutputName("{model}:{version}/*?{format}.. ", OutputNameVars{
		Model:   "houji",
		Version: "OS1.0.5.0.UNCMIXM",
		Format:  "tgz",
	}, now)
	if strings.ContainsAny(dirty, `<>:"/\|?*`) || strings.HasSuffix(dirty, ".") || strings.HasSuffix(dirty, " ") {
		t.Fatalf("rendered name contains unsafe Windows characters: %q", dirty)
	}

	// Windows reserved device name guarded.
	reserved := RenderOutputName("CON", OutputNameVars{}, now)
	if strings.EqualFold(reserved, "CON") {
		t.Fatalf("reserved Windows name was not guarded: %q", reserved)
	}

	// Missing model/version falls back cleanly to Chinese+space source stem.
	fallback := RenderOutputName("{model}_{version}_{date}", OutputNameVars{
		FallbackStem: "测试 线刷包.tgz",
	}, now)
	if fallback != "测试 线刷包_20261214" {
		t.Fatalf("unexpected fallback rendered name: %q", fallback)
	}
}

func TestRenderPartitionOutputNamePreventsMultiPartitionCollisions(t *testing.T) {
	now := time.Date(2026, 12, 16, 10, 0, 0, 0, time.UTC)
	sys := RenderPartitionOutputName("{model}_{version}_{date}", OutputNameVars{
		Model:     "polaris",
		Version:   "V12.5",
		Partition: "system",
	}, now, true)
	ven := RenderPartitionOutputName("{model}_{version}_{date}", OutputNameVars{
		Model:     "polaris",
		Version:   "V12.5",
		Partition: "vendor",
	}, now, true)
	if sys == ven || !strings.HasSuffix(sys, "_system") || !strings.HasSuffix(ven, "_vendor") {
		t.Fatalf("expected distinct partition stems when template omits {partition}, got sys=%q ven=%q", sys, ven)
	}
	// When template already includes {partition}, do not duplicate the partition suffix.
	explicit := RenderPartitionOutputName("{model}_{partition}_{date}", OutputNameVars{
		Model:     "polaris",
		Partition: "cust",
	}, now, true)
	if explicit != "polaris_cust_20261216" {
		t.Fatalf("unexpected explicit partition stem: %q", explicit)
	}
}
