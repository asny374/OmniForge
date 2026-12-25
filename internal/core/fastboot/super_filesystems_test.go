package fastboot

import (
	"context"
	"testing"

	"omniforge/internal/core/precheck"
	"omniforge/internal/core/superimage"
)

func TestCompareSuperFilesystemsKeepsSlotAndPartitionBaselinesSeparate(t *testing.T) {
	partition := func(slot uint32, name string, missingLabel bool) PartitionInspection {
		rule := precheck.RuleReport{RuleID: precheck.RuleP2}
		if missingLabel {
			rule.Findings = []precheck.Finding{{RuleID: precheck.RuleP2, Code: precheck.CodeMissingSELinuxLabel,
				RelPath: "build.prop", DisplayPath: "/build.prop", NodeType: "file",
				Category: precheck.CategoryBaselineExisting, Severity: precheck.SeverityWarning}}
		}
		return PartitionInspection{Partition: name, Filesystem: "erofs", Slot: &slot,
			Checks: &precheck.PartitionPrecheckReport{NodesScanned: 2, Rules: []precheck.RuleReport{rule}}}
	}
	readable := func(slot uint32) superimage.SlotInspection {
		return superimage.SlotInspection{Slot: slot, Layout: &superimage.Layout{Slot: slot}}
	}
	unknownSlot := uint32(1)
	unreadable := PartitionInspection{Partition: "product_a", Filesystem: "erofs", Slot: &unknownSlot, Issue: "无法读取目录元数据"}
	before := superFilesystemSnapshot{
		super: SuperInspection{Slots: []superimage.SlotInspection{readable(0), readable(1), readable(2)}},
		partitions: []PartitionInspection{partition(0, "system_a", true), partition(1, "system_a", false),
			partition(1, "vendor_a", false), unreadable, partition(2, "system_a", false)},
	}
	after := superFilesystemSnapshot{
		super: SuperInspection{Slots: []superimage.SlotInspection{readable(0), readable(1), {Slot: 2, Issue: "槽位未读到"}}},
		partitions: []PartitionInspection{partition(0, "system_a", true), partition(0, "new_a", true),
			partition(1, "system_a", true), unreadable},
	}
	base := FilesystemCheck{Member: "images/super.img", Status: "unchecked"}
	checks, err := compareSuperFilesystems(context.Background(), base, before, after, FilesystemRules{P2: true})
	if err != nil || len(checks) != 6 {
		t.Fatalf("expected records for both readable and unreadable slots: %+v, %v", checks, err)
	}
	for i, want := range []struct {
		slot         uint32
		name, status string
		newPartition bool
	}{
		{0, "system_a", "warning", false},
		{0, "new_a", "blocked", true},
		{1, "system_a", "blocked", false},
		{1, "product_a", "unchecked", false},
		{1, "vendor_a", "unchecked", false},
		{2, "", "unchecked", false},
	} {
		got := checks[i]
		if got.Slot == nil || *got.Slot != want.slot || got.Partition != want.name || got.Status != want.status ||
			got.NewPartition != want.newPartition || got.Member != base.Member {
			t.Fatalf("incorrect comparison at index %d: %+v", i, got)
		}
		if want.status == "blocked" && (len(got.Findings) != 1 || got.Findings[0].Category != precheck.CategoryNewIssue) {
			t.Fatalf("blocked finding lost its baseline category: %+v", got)
		}
	}
}
