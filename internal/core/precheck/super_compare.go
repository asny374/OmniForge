package precheck

import (
	"context"
	"fmt"
	"slices"

	"omniforge/internal/core/superimage"
)

const (
	CodeSuperSlotCountChanged   = "slot_count_changed"
	CodeSuperSlotUnreadable     = "replacement_slot_unreadable"
	CodeSuperPayloadShort       = "physical_device_exceeds_image"
	CodeSuperPartitionDataShort = "logical_partition_data_unavailable"
)

type SuperLayoutComparison struct {
	Status      string               `json:"status"`
	Issue       string               `json:"issue,omitempty"`
	Original    *SuperPrecheckReport `json:"original,omitempty"`
	Replacement *SuperPrecheckReport `json:"replacement,omitempty"`
	Findings    []SuperFinding       `json:"findings"`
}

// CompareSuperLayouts runs the same P4 rules on both layouts and classifies
// new or worsened findings using the original slot as baseline.
func CompareSuperLayouts(ctx context.Context, original, replacement *superimage.Layout) SuperLayoutComparison {
	comparison := SuperLayoutComparison{Status: "passed", Findings: []SuperFinding{}}
	if original != nil {
		report := InspectSuper(ctx, SuperRequest{Layout: *original, EnableP4: true})
		comparison.Original = &report
	}
	if replacement == nil {
		comparison.Status = "unchecked"
		comparison.Issue = "无法读取替换镜像的槽位布局。"
		if original != nil {
			comparison.Status = "blocked"
			comparison.Findings = append(comparison.Findings, SuperFinding{RuleID: RuleP4, Target: "super",
				Category: CategoryNewIssue, Severity: SeverityBlocking, Code: CodeSuperSlotUnreadable, Message: comparison.Issue})
		}
		return comparison
	}
	report := InspectSuper(ctx, SuperRequest{Layout: *replacement, EnableP4: true})
	comparison.Replacement = &report
	if original == nil {
		comparison.Status = "unchecked"
		comparison.Issue = "原包槽位布局未能读取。"
	}
	type findingKey struct{ code, target string }
	previous := map[findingKey]bool{}
	if comparison.Original != nil {
		for _, finding := range superComparisonFindings(*original, *comparison.Original) {
			previous[findingKey{finding.Code, finding.Target}] = true
		}
	}
	for _, finding := range superComparisonFindings(*replacement, report) {
		switch {
		case original == nil:
			comparison.Status = "blocked"
			finding.Category, finding.Severity = CategoryUncomparable, SeverityBlocking
		case previous[findingKey{finding.Code, finding.Target}] &&
			!superFindingWorsened(finding, *original, *replacement, *comparison.Original, report):
			finding.Severity = SeverityWarning
			if finding.Code == CodeSuperMultiDevice {
				if comparison.Status != "blocked" {
					comparison.Status = "unchecked"
					comparison.Issue = "物理设备容量或对齐无法完整比较。"
				}
			} else {
				finding.Category = CategoryBaselineExisting
				if comparison.Status == "passed" {
					comparison.Status = "warning"
				}
			}
		default:
			comparison.Status = "blocked"
			finding.Category, finding.Severity = CategoryNewIssue, SeverityBlocking
		}
		comparison.Findings = append(comparison.Findings, finding)
	}
	return comparison
}

func superComparisonFindings(layout superimage.Layout, report SuperPrecheckReport) []SuperFinding {
	findings := slices.Clone(report.Findings)
	if report.DeviceSizeBytes > uint64(layout.LogicalBytes) {
		findings = append(findings, SuperFinding{RuleID: RuleP4, Target: "super", Code: CodeSuperPayloadShort,
			Message: fmt.Sprintf("镜像逻辑大小 %d 字节小于元数据声明的物理设备容量 %d 字节。", layout.LogicalBytes, report.DeviceSizeBytes)})
	}
	for _, partition := range layout.Partitions {
		if partition.DataMissing() {
			findings = append(findings, SuperFinding{RuleID: RuleP4, Target: partition.Name, Code: CodeSuperPartitionDataShort,
				Message: fmt.Sprintf("逻辑分区 %s 的区段数据不可用。%s", partition.Name, partition.Unavailable)})
		}
	}
	return findings
}

func superFindingWorsened(finding SuperFinding, oldLayout, newLayout superimage.Layout, old, new SuperPrecheckReport) bool {
	switch finding.Code {
	case CodeSuperAlignmentNot1MiB:
		return old.AlignmentBytes != new.AlignmentBytes
	case CodeSuperAlignmentOffset:
		return old.AlignmentOffset != new.AlignmentOffset
	case CodeSuperTotalOverflow:
		return new.TotalLogicalBytes-new.DeviceSizeBytes > old.TotalLogicalBytes-old.DeviceSizeBytes
	case CodeSuperABHalfOverflow:
		return new.TotalLogicalBytes-new.ABHalfLimitBytes > old.TotalLogicalBytes-old.ABHalfLimitBytes
	case CodeSuperGroupOverflow:
		return superGroupExcess(new.Groups, finding.Target) > superGroupExcess(old.Groups, finding.Target)
	case CodeSuperPartBlockMisalign:
		return oldLayout.Geometry.LogicalBlockSize != newLayout.Geometry.LogicalBlockSize ||
			superPartition(oldLayout, finding.Target).SizeBytes != superPartition(newLayout, finding.Target).SizeBytes
	case CodeSuperPayloadShort:
		return new.DeviceSizeBytes-uint64(newLayout.LogicalBytes) > old.DeviceSizeBytes-uint64(oldLayout.LogicalBytes)
	case CodeSuperPartitionDataShort:
		before, after := superPartition(oldLayout, finding.Target), superPartition(newLayout, finding.Target)
		return before.Unavailable != after.Unavailable || before.SizeBytes != after.SizeBytes
	default:
		return false
	}
}

func superGroupExcess(groups []SuperGroupUsage, name string) uint64 {
	for _, group := range groups {
		if group.Name == name && group.OverLimit {
			return group.UsedBytes - group.MaximumBytes
		}
	}
	return 0
}

func superPartition(layout superimage.Layout, name string) superimage.Partition {
	for _, part := range layout.Partitions {
		if part.Name == name {
			return part
		}
	}
	return superimage.Partition{}
}
