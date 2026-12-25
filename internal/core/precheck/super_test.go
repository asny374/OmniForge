package precheck

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"omniforge/internal/core/apperr"
	"omniforge/internal/core/sparse"
	"omniforge/internal/core/superimage"
)

func sampleSuperLayout() superimage.Layout {
	return superimage.Layout{
		SourcePath: `C:\测试 目录\super.img`,
		Slot:       0,
		Geometry: superimage.Geometry{
			MetadataMaxBytes: 65536,
			SlotCount:        2,
			LogicalBlockSize: 4096,
		},
		Devices: []superimage.Device{
			{
				Name:            "super",
				SizeBytes:       16 << 20, // 16 MiB, A/B half = 8 MiB
				Alignment:       SuperAlignmentBytes,
				AlignmentOffset: 0,
			},
		},
		Groups: []superimage.Group{
			{Name: "default", MaximumBytes: 0},
			{Name: "qti_dynamic_partitions_a", MaximumBytes: 7 << 20},
		},
		Partitions: []superimage.Partition{
			{Name: "system_a", Group: "qti_dynamic_partitions_a", SizeBytes: 4 << 20},
			{Name: "vendor_a", Group: "qti_dynamic_partitions_a", SizeBytes: 2 << 20},
			{Name: "system_b", Group: "default", SizeBytes: 0},
		},
	}
}

func TestInspectSuper_CleanPasses(t *testing.T) {
	rep := InspectSuper(context.Background(), SuperRequest{
		Layout:   sampleSuperLayout(),
		EnableP4: true,
	})
	if !rep.Passed || rep.Status != RuleStatusPassed || rep.BlockingCount != 0 || rep.WarningCount != 0 {
		t.Fatalf("expected clean P4 pass, got %+v", rep)
	}
	if !rep.IsAB || rep.ABHalfLimitBytes != 8<<20 || rep.TotalLogicalBytes != 6<<20 {
		t.Fatalf("unexpected capacity summary: %+v", rep)
	}
	if rep.BlockingError() != nil {
		t.Fatalf("expected nil BlockingError, got %v", rep.BlockingError())
	}
}

func TestInspectSuper_BaselineWarningsAreNonBlocking(t *testing.T) {
	l := sampleSuperLayout()
	l.Devices[0].Alignment = 512 * 1024 // not 1 MiB
	l.Devices[0].AlignmentOffset = 4096 // non-zero
	l.Groups[1].MaximumBytes = 5 << 20  // 6 MiB used > 5 MiB limit
	l.Partitions[0].SizeBytes = 7 << 20 // total 9 MiB > 8 MiB A/B half

	rep := InspectSuper(context.Background(), SuperRequest{
		Layout:   l,
		EnableP4: true,
	})
	if !rep.Passed || rep.Status != RuleStatusWarning || rep.BlockingCount != 0 || rep.WarningCount != 4 {
		t.Fatalf("expected 4 baseline warnings and 0 blocking, got %+v", rep)
	}
	for _, f := range rep.Findings {
		if f.Category != CategoryBaselineExisting || f.Severity != SeverityWarning {
			t.Fatalf("expected baseline_existing warning, got %+v", f)
		}
	}
}

func TestInspectSuper_ReplacementCapacityAndFormat(t *testing.T) {
	l := sampleSuperLayout()
	dir := filepath.Join(t.TempDir(), "替换 镜像 路径")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}

	// 1. Valid sparse replacement (1 MiB <= 2 MiB vendor_a).
	rawOk := filepath.Join(dir, "ok.raw")
	if err := os.WriteFile(rawOk, make([]byte, 1<<20), 0o644); err != nil {
		t.Fatal(err)
	}
	sparseOk := filepath.Join(dir, "合法 稀疏.img")
	if err := sparse.SparseFromFile(context.Background(), rawOk, sparseOk, 4096, nil); err != nil {
		t.Fatal(err)
	}
	okRep := InspectSuper(context.Background(), SuperRequest{
		Layout:               l,
		ReplacementPartition: "vendor_a",
		ReplacementPath:      sparseOk,
		EnableP4:             true,
	})
	if !okRep.Passed || !okRep.ReplacementSparse || okRep.ReplacementBytes != 1<<20 {
		t.Fatalf("expected valid sparse replacement to pass, got %+v", okRep)
	}

	// 2. Oversize raw replacement (5 MiB > 2 MiB vendor_a -> projected group 9 MiB > 7 MiB, projected A/B 9 MiB > 8 MiB).
	bigImg := filepath.Join(dir, "超大 分区.img")
	if err := os.WriteFile(bigImg, make([]byte, 5<<20), 0o644); err != nil {
		t.Fatal(err)
	}
	bigRep := InspectSuper(context.Background(), SuperRequest{
		Layout:               l,
		ReplacementPartition: "vendor_a",
		ReplacementPath:      bigImg,
		EnableP4:             true,
	})
	if bigRep.Passed || bigRep.BlockingCount != 3 {
		t.Fatalf("expected 3 blocking findings (partition, group, A/B half), got %+v", bigRep)
	}
	ae := apperr.AsError(bigRep.BlockingError())
	if ae.Code != apperr.CodePrecheckBlocked || ae.RuleID != RuleP4 {
		t.Fatalf("expected OF-4001/P4 error, got %+v", ae)
	}

	// Short raw replacements are padded to the original allocation.
	shortRaw := filepath.Join(dir, "短原始镜像.img")
	if err := os.WriteFile(shortRaw, make([]byte, 5000), 0o644); err != nil {
		t.Fatal(err)
	}
	shortRep := InspectSuper(context.Background(), SuperRequest{
		Layout:               l,
		ReplacementPartition: "vendor_a",
		ReplacementPath:      shortRaw,
		EnableP4:             true,
	})
	if !shortRep.Passed || shortRep.ReplacementSparse || shortRep.ReplacementBytes != 5000 ||
		shortRep.ReplacementCapacity != 2<<20 || shortRep.ProjectedLogicalBytes != 6<<20 {
		t.Fatalf("expected short raw replacement to keep the original allocation, got %+v", shortRep)
	}

	data, err := os.ReadFile(sparseOk)
	if err != nil {
		t.Fatal(err)
	}
	truncated := filepath.Join(dir, "截断 稀疏.img")
	if err := os.WriteFile(truncated, data[:len(data)-1], 0o644); err != nil {
		t.Fatal(err)
	}
	badRep := InspectSuper(context.Background(), SuperRequest{
		Layout:               l,
		ReplacementPartition: "vendor_a",
		ReplacementPath:      truncated,
		EnableP4:             true,
	})
	if badRep.Passed || badRep.BlockingCount != 1 {
		t.Fatalf("expected truncated sparse replacement to be blocked, got %+v", badRep)
	}
}

func TestInspectSuper_UncomparableMultiDeviceAndDisabled(t *testing.T) {
	l := sampleSuperLayout()
	l.Devices = append(l.Devices, superimage.Device{Name: "super2", SizeBytes: 16 << 20, Alignment: SuperAlignmentBytes})

	rep := InspectSuper(context.Background(), SuperRequest{
		Layout:   l,
		EnableP4: true,
	})
	if rep.Passed || rep.UncomparableCount != 1 || rep.BlockingCount != 1 {
		t.Fatalf("expected uncomparable multi-device block, got %+v", rep)
	}

	disabled := InspectSuper(context.Background(), SuperRequest{
		Layout:   l,
		EnableP4: false,
	})
	if disabled.Status != RuleStatusDisabled || !disabled.Passed || len(disabled.Findings) != 0 {
		t.Fatalf("expected disabled P4 report, got %+v", disabled)
	}
}
