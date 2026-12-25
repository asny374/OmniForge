package precheck

import (
	"context"
	"slices"
	"testing"

	"omniforge/internal/core/superimage"
)

func TestCompareSuperLayoutsDistinguishesWorsenedCapacity(t *testing.T) {
	layout := func(alignment uint32, used int64) *superimage.Layout {
		return &superimage.Layout{
			LogicalBytes: 32 << 20,
			Geometry:     superimage.Geometry{SlotCount: 2, LogicalBlockSize: 4096},
			Devices:      []superimage.Device{{Name: "super", SizeBytes: 32 << 20, Alignment: alignment}},
			Groups:       []superimage.Group{{Name: "main_a", MaximumBytes: 16 << 20}},
			Partitions:   []superimage.Partition{{Name: "system_a", Group: "main_a", SizeBytes: used}},
		}
	}
	ctx := context.Background()
	original := layout(4096, 17<<20)
	for _, test := range []struct {
		name, status string
		next         *superimage.Layout
		blocked      []string
	}{
		{"既有超限", "warning", layout(4096, 17<<20), nil},
		{"缩小超限", "warning", layout(4096, (16<<20)+(512<<10)), nil},
		{"超限加剧", "blocked", layout(4096, 18<<20), []string{CodeSuperGroupOverflow, CodeSuperABHalfOverflow}},
		{"异常对齐值改变", "blocked", layout(8192, 17<<20), []string{CodeSuperAlignmentNot1MiB}},
		{"恢复合规", "passed", layout(1<<20, 16<<20), nil},
		{"替换槽位无法读取", "blocked", nil, []string{CodeSuperSlotUnreadable}},
	} {
		t.Run(test.name, func(t *testing.T) {
			comparison := CompareSuperLayouts(ctx, original, test.next)
			if comparison.Status != test.status {
				t.Fatalf("expected %s, got %+v", test.status, comparison)
			}
			var blocked []string
			for _, finding := range comparison.Findings {
				if finding.Severity == SeverityBlocking {
					blocked = append(blocked, finding.Code)
					if finding.Category != CategoryNewIssue {
						t.Fatalf("unexpected blocking category: %+v", finding)
					}
				}
			}
			slices.Sort(blocked)
			slices.Sort(test.blocked)
			if !slices.Equal(blocked, test.blocked) {
				t.Fatalf("expected %v, got %v", test.blocked, blocked)
			}
		})
	}
}
