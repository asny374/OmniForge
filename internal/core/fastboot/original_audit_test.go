package fastboot

import (
	"context"
	"os"
	"testing"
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
	var checked int
	for _, entry := range partitions {
		if entry.Filesystem == "" {
			t.Logf("unchecked slot=%v partition=%s: %s", entry.Slot, entry.Partition, entry.Issue)
			continue
		}
		checked++
		t.Logf("slot=%d partition=%s filesystem=%s",
			*entry.Slot, entry.Partition, entry.Filesystem)
	}
	if checked == 0 {
		t.Fatalf("no filesystem inventory: %+v", partitions)
	}
	t.Logf("checked=%d total=%d", checked, len(partitions))
}
