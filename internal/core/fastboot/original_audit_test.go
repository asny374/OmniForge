package fastboot

import (
	"context"
	"os"
	"testing"

	"omniforge/internal/core/precheck"
)

func TestOriginalFactorySuperMetadata(t *testing.T) {
	source := os.Getenv("OMNIFORGE_TEST_FACTORY_SUPER")
	if source == "" {
		t.Skip("没有指定原厂 super.img")
	}
	layout, partitions, err := inspectSuperOriginal(context.Background(), "images/super.img", source, true)
	if err != nil || len(layout.Slots) == 0 {
		t.Fatalf("no readable super metadata: %+v, %v", layout, err)
	}
	for _, slot := range layout.Slots {
		if slot.Layout == nil {
			continue
		}
		comparison := precheck.CompareSuperLayouts(context.Background(), slot.Layout, slot.Layout)
		if comparison.Status == "blocked" {
			t.Fatalf("unchanged factory slot %d failed P4: %+v", slot.Slot, comparison)
		}
		t.Logf("slot=%d p4=%s alignment=%d total=%d", slot.Slot, comparison.Status,
			comparison.Replacement.AlignmentBytes, comparison.Replacement.TotalLogicalBytes)
	}
	var checked, nodes int
	for _, entry := range partitions {
		if entry.Checks == nil {
			t.Logf("unchecked slot=%v partition=%s: %s", entry.Slot, entry.Partition, entry.Issue)
			continue
		}
		checked++
		nodes += entry.Checks.NodesScanned
		t.Logf("slot=%d partition=%s filesystem=%s nodes=%d p2=%d p3=%d",
			*entry.Slot, entry.Partition, entry.Filesystem, entry.Checks.NodesScanned,
			entry.Checks.Rules[0].WarningCount, entry.Checks.Rules[1].WarningCount)
	}
	if checked == 0 || nodes == 0 {
		t.Fatalf("no filesystem inventory: %+v", partitions)
	}
	t.Logf("checked=%d total=%d nodes=%d", checked, len(partitions), nodes)
}
