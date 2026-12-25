package precheck

import (
	"context"
	"fmt"
	"math"
	"path/filepath"
	"strings"
	"time"

	"omniforge/internal/core/apperr"
	"omniforge/internal/core/superimage"
)

const (
	RuleP4              = "P4"
	SuperAlignmentBytes = uint32(1 << 20) // 1 MiB (Spec Section 6 & Section 11.3)
)

const (
	CodeSuperMultiDevice       = "uncomparable_multi_device"
	CodeSuperAlignmentNot1MiB  = "alignment_not_1mib"
	CodeSuperAlignmentOffset   = "alignment_offset_nonzero"
	CodeSuperGroupOverflow     = "group_capacity_exceeded"
	CodeSuperTotalOverflow     = "total_capacity_exceeded"
	CodeSuperABHalfOverflow    = "ab_half_capacity_exceeded"
	CodeSuperPartBlockMisalign = "partition_block_misaligned"
	CodeSuperReplaceInvalid    = "replacement_invalid"
	CodeSuperReplaceOversize   = "replacement_exceeds_partition"
	CodeSuperReplaceGroupOver  = "replacement_exceeds_group"
	CodeSuperReplaceABHalfOver = "replacement_exceeds_ab_half"
	CodeSuperReplaceTotalOver  = "replacement_exceeds_super"
)

// SuperRequest configures a P4 capacity & 1 MiB alignment preflight inspection.
type SuperRequest struct {
	Layout               superimage.Layout
	ReplacementPartition string
	ReplacementPath      string
	Replacements         []superimage.Replacement
	AllowResize          bool
	EnableP4             bool
}

// SuperGroupUsage reports baseline and projected capacity usage for one super group.
type SuperGroupUsage struct {
	Name               string `json:"name"`
	UsedBytes          uint64 `json:"usedBytes"`
	ProjectedUsedBytes uint64 `json:"projectedUsedBytes"`
	MaximumBytes       uint64 `json:"maximumBytes"`
	OverLimit          bool   `json:"overLimit"`
}

// SuperFinding represents a single P4 finding categorized by baseline comparison.
type SuperFinding struct {
	RuleID   string `json:"ruleId"`
	Target   string `json:"target"`
	Category string `json:"category"` // "new_issue" | "baseline_existing" | "uncomparable"
	Severity string `json:"severity"` // "blocking" | "warning"
	Code     string `json:"code"`
	Message  string `json:"message"`
}

// SuperPrecheckReport is the structured P4 preflight report for a super image.
type SuperPrecheckReport struct {
	RuleID                string            `json:"ruleId"`
	Enabled               bool              `json:"enabled"`
	Status                string            `json:"status"` // "passed" | "warning" | "blocked" | "disabled"
	SourcePath            string            `json:"sourcePath"`
	Slot                  uint32            `json:"slot"`
	SlotCount             uint32            `json:"slotCount"`
	IsAB                  bool              `json:"isAB"`
	DeviceCount           int               `json:"deviceCount"`
	DeviceSizeBytes       uint64            `json:"deviceSizeBytes"`
	AlignmentBytes        uint32            `json:"alignmentBytes"`
	AlignmentOffset       uint32            `json:"alignmentOffset"`
	TotalLogicalBytes     uint64            `json:"totalLogicalBytes"`
	ProjectedLogicalBytes uint64            `json:"projectedLogicalBytes"`
	ABHalfLimitBytes      uint64            `json:"abHalfLimitBytes"`
	ReplacementPartition  string            `json:"replacementPartition,omitempty"`
	ReplacementPath       string            `json:"replacementPath,omitempty"`
	ReplacementBytes      uint64            `json:"replacementBytes,omitempty"`
	ReplacementCapacity   uint64            `json:"replacementCapacity,omitempty"`
	ReplacementSparse     bool              `json:"replacementSparse,omitempty"`
	Groups                []SuperGroupUsage `json:"groups"`
	BlockingCount         int               `json:"blockingCount"`
	WarningCount          int               `json:"warningCount"`
	UncomparableCount     int               `json:"uncomparableCount"`
	Passed                bool              `json:"passed"`
	CheckedAt             string            `json:"checkedAt"`
	Findings              []SuperFinding    `json:"findings"`
}

// InspectSuper evaluates P4 (super group capacity, A/B half-super limit, 1 MiB alignment,
// and optional replacement logical partition compatibility) with baseline comparison.
func InspectSuper(ctx context.Context, req SuperRequest) SuperPrecheckReport {
	l := req.Layout
	report := SuperPrecheckReport{
		RuleID:               RuleP4,
		Enabled:              req.EnableP4,
		Status:               RuleStatusDisabled,
		SourcePath:           l.SourcePath,
		Slot:                 l.Slot,
		SlotCount:            l.Geometry.SlotCount,
		IsAB:                 l.Geometry.SlotCount > 1,
		DeviceCount:          len(l.Devices),
		ReplacementPartition: req.ReplacementPartition,
		ReplacementPath:      req.ReplacementPath,
		Groups:               []SuperGroupUsage{},
		CheckedAt:            time.Now().Format(time.RFC3339),
		Findings:             []SuperFinding{},
	}

	if len(l.Devices) == 1 {
		report.DeviceSizeBytes = l.Devices[0].SizeBytes
		report.AlignmentBytes = l.Devices[0].Alignment
		report.AlignmentOffset = l.Devices[0].AlignmentOffset
		if report.IsAB {
			report.ABHalfLimitBytes = report.DeviceSizeBytes / 2
		}
	}

	groupLimits := make(map[string]uint64, len(l.Groups))
	groupUsed := make(map[string]uint64, len(l.Groups))
	for _, g := range l.Groups {
		groupLimits[g.Name] = g.MaximumBytes
	}

	var totalUsed uint64
	for _, p := range l.Partitions {
		if p.SizeBytes > 0 {
			sz := uint64(p.SizeBytes)
			totalUsed = addSuperCapacity(totalUsed, sz)
			groupUsed[p.Group] = addSuperCapacity(groupUsed[p.Group], sz)
		}
	}
	report.TotalLogicalBytes = totalUsed
	report.ProjectedLogicalBytes = totalUsed

	// Populate baseline group usage first.
	projectedGroupUsed := make(map[string]uint64, len(l.Groups))
	for k, v := range groupUsed {
		projectedGroupUsed[k] = v
	}

	if !req.EnableP4 {
		report.Groups = buildSuperGroupUsage(l.Groups, groupUsed, projectedGroupUsed)
		report.Passed = true
		return report
	}

	add := func(f SuperFinding) {
		report.Findings = append(report.Findings, f)
		if f.Severity == SeverityBlocking {
			report.BlockingCount++
		} else {
			report.WarningCount++
		}
		if f.Category == CategoryUncomparable {
			report.UncomparableCount++
		}
	}

	// 1. Device geometry & alignment checks.
	if len(l.Devices) != 1 || l.Devices[0].SizeBytes == 0 {
		add(SuperFinding{
			RuleID:   RuleP4,
			Target:   "super",
			Category: CategoryUncomparable,
			Severity: SeverityBlocking,
			Code:     CodeSuperMultiDevice,
			Message:  "容量与对齐对比需要单个具有有效容量的物理设备。",
		})
	} else {
		dev := l.Devices[0]
		if dev.Alignment != SuperAlignmentBytes {
			add(SuperFinding{
				RuleID:   RuleP4,
				Target:   dev.Name,
				Category: CategoryBaselineExisting,
				Severity: SeverityWarning,
				Code:     CodeSuperAlignmentNot1MiB,
				Message:  fmt.Sprintf("物理设备 %s 对齐为 %d 字节，要求为 1 MiB。", dev.Name, dev.Alignment),
			})
		}
		if dev.AlignmentOffset != 0 {
			add(SuperFinding{
				RuleID:   RuleP4,
				Target:   dev.Name,
				Category: CategoryBaselineExisting,
				Severity: SeverityWarning,
				Code:     CodeSuperAlignmentOffset,
				Message:  fmt.Sprintf("物理设备 %s 对齐偏移为 %d 字节，要求为 0。", dev.Name, dev.AlignmentOffset),
			})
		}
		if totalUsed > dev.SizeBytes {
			add(SuperFinding{
				RuleID:   RuleP4,
				Target:   dev.Name,
				Category: CategoryBaselineExisting,
				Severity: SeverityWarning,
				Code:     CodeSuperTotalOverflow,
				Message:  fmt.Sprintf("逻辑分区总大小 %d 字节超过 super 容量 %d 字节。", totalUsed, dev.SizeBytes),
			})
		}
		if report.IsAB && totalUsed > dev.SizeBytes/2 {
			add(SuperFinding{
				RuleID:   RuleP4,
				Target:   dev.Name,
				Category: CategoryBaselineExisting,
				Severity: SeverityWarning,
				Code:     CodeSuperABHalfOverflow,
				Message:  fmt.Sprintf("多槽位的逻辑分区总大小 %d 字节超过 super 容量一半（%d 字节）。", totalUsed, dev.SizeBytes/2),
			})
		}
	}

	// 2. Baseline group capacity & partition block alignment checks.
	for _, g := range l.Groups {
		used := groupUsed[g.Name]
		if g.MaximumBytes > 0 && used > g.MaximumBytes {
			add(SuperFinding{
				RuleID:   RuleP4,
				Target:   g.Name,
				Category: CategoryBaselineExisting,
				Severity: SeverityWarning,
				Code:     CodeSuperGroupOverflow,
				Message:  fmt.Sprintf("分组 %s 已用 %d 字节超过上限 %d 字节。", g.Name, used, g.MaximumBytes),
			})
		}
	}
	if l.Geometry.LogicalBlockSize > 0 {
		blk := int64(l.Geometry.LogicalBlockSize)
		for _, p := range l.Partitions {
			if p.SizeBytes > 0 && p.SizeBytes%blk != 0 {
				add(SuperFinding{
					RuleID:   RuleP4,
					Target:   p.Name,
					Category: CategoryBaselineExisting,
					Severity: SeverityWarning,
					Code:     CodeSuperPartBlockMisalign,
					Message:  fmt.Sprintf("逻辑分区 %s 的大小为 %d 字节，需按 %d 字节的逻辑块对齐。", p.Name, p.SizeBytes, blk),
				})
			}
		}
	}

	// 3. Optional replacement partition checks (single or multi-partition; new issues block export).
	replacements := req.Replacements
	if len(replacements) == 0 && (strings.TrimSpace(req.ReplacementPartition) != "" || strings.TrimSpace(req.ReplacementPath) != "") {
		replacements = []superimage.Replacement{{
			Partition: req.ReplacementPartition,
			Path:      req.ReplacementPath,
		}}
	}
	if len(replacements) > 0 {
		if report.ReplacementPartition == "" && len(replacements) == 1 {
			report.ReplacementPartition = replacements[0].Partition
			report.ReplacementPath = replacements[0].Path
		}
		blockSize := uint64(l.Geometry.LogicalBlockSize)
		if blockSize == 0 {
			blockSize = 4096
		}
		partByName := make(map[string]*superimage.Partition, len(l.Partitions))
		for idx := range l.Partitions {
			partByName[l.Partitions[idx].Name] = &l.Partitions[idx]
		}
		seenPart := make(map[string]bool, len(replacements))
		projectedPartSizes := make(map[string]uint64, len(replacements))

		for idx, rep := range replacements {
			partName := strings.TrimSpace(rep.Partition)
			repPath := strings.TrimSpace(rep.Path)
			if partName == "" || repPath == "" {
				add(SuperFinding{
					RuleID:   RuleP4,
					Target:   "replacement",
					Category: CategoryNewIssue,
					Severity: SeverityBlocking,
					Code:     CodeSuperReplaceInvalid,
					Message:  "替换逻辑分区时必须同时指定目标分区名和替换镜像路径。",
				})
				continue
			}
			if seenPart[partName] {
				add(SuperFinding{
					RuleID:   RuleP4,
					Target:   partName,
					Category: CategoryNewIssue,
					Severity: SeverityBlocking,
					Code:     CodeSuperReplaceInvalid,
					Message:  fmt.Sprintf("逻辑分区 %s 被重复指定了多个替换镜像。", partName),
				})
				continue
			}
			seenPart[partName] = true

			targetPart := partByName[partName]
			if targetPart == nil || targetPart.SizeBytes <= 0 || targetPart.Unavailable != "" {
				add(SuperFinding{
					RuleID:   RuleP4,
					Target:   partName,
					Category: CategoryNewIssue,
					Severity: SeverityBlocking,
					Code:     CodeSuperReplaceInvalid,
					Message:  fmt.Sprintf("目标逻辑分区 %s 不存在或无法替换。", partName),
				})
				continue
			}

			origSize := uint64(targetPart.SizeBytes)
			if idx == 0 {
				report.ReplacementCapacity = origSize
			}
			size, isSparse, err := superimage.InspectReplacement(ctx, repPath)
			if err != nil || size <= 0 {
				add(SuperFinding{
					RuleID:   RuleP4,
					Target:   partName,
					Category: CategoryNewIssue,
					Severity: SeverityBlocking,
					Code:     CodeSuperReplaceInvalid,
					Message:  fmt.Sprintf("替换镜像 %s 必须可读取且逻辑大小大于零。", filepath.Base(repPath)),
				})
				continue
			}

			repBytes := uint64(size)
			if idx == 0 {
				report.ReplacementBytes = repBytes
				report.ReplacementSparse = isSparse
			}

			if req.AllowResize {
				// Resized partitions are rounded up to the logical block size (4 KiB) by superimage repack.
				aligned := ((repBytes + blockSize - 1) / blockSize) * blockSize
				if aligned < repBytes {
					aligned = math.MaxUint64
				}
				projectedPartSizes[targetPart.Name] = aligned
			} else {
				if repBytes > origSize {
					add(SuperFinding{
						RuleID:   RuleP4,
						Target:   targetPart.Name,
						Category: CategoryNewIssue,
						Severity: SeverityBlocking,
						Code:     CodeSuperReplaceOversize,
						Message:  fmt.Sprintf("替换镜像逻辑大小 %d 字节超过原分区 %s 容量 %d 字节。", repBytes, targetPart.Name, origSize),
					})
					projectedPartSizes[targetPart.Name] = repBytes
				} else {
					// A shorter payload without AllowResize is zero-padded to the original allocation.
					projectedPartSizes[targetPart.Name] = origSize
				}
			}
		}

		// Recompute cumulative projected group and total logical usage across ALL replacements combined.
		for k := range projectedGroupUsed {
			projectedGroupUsed[k] = 0
		}
		var projTotal uint64
		for _, p := range l.Partitions {
			var sz uint64
			if override, ok := projectedPartSizes[p.Name]; ok {
				sz = override
			} else if p.SizeBytes > 0 {
				sz = uint64(p.SizeBytes)
			}
			if sz > 0 {
				projTotal = addSuperCapacity(projTotal, sz)
				projectedGroupUsed[p.Group] = addSuperCapacity(projectedGroupUsed[p.Group], sz)
			}
		}
		report.ProjectedLogicalBytes = projTotal

		for _, g := range l.Groups {
			projGroup := projectedGroupUsed[g.Name]
			if g.MaximumBytes > 0 && projGroup > g.MaximumBytes && (groupUsed[g.Name] <= g.MaximumBytes || projGroup > groupUsed[g.Name]) {
				add(SuperFinding{
					RuleID:   RuleP4,
					Target:   g.Name,
					Category: CategoryNewIssue,
					Severity: SeverityBlocking,
					Code:     CodeSuperReplaceGroupOver,
					Message:  fmt.Sprintf("替换后分组 %s 总大小 %d 字节超过上限 %d 字节。", g.Name, projGroup, g.MaximumBytes),
				})
			}
		}
		if report.DeviceSizeBytes > 0 && projTotal > report.DeviceSizeBytes && (totalUsed <= report.DeviceSizeBytes || projTotal > totalUsed) {
			add(SuperFinding{
				RuleID: RuleP4, Target: "super", Category: CategoryNewIssue,
				Severity: SeverityBlocking, Code: CodeSuperReplaceTotalOver,
				Message: fmt.Sprintf("替换后总大小 %d 字节超过 super 容量 %d 字节。", projTotal, report.DeviceSizeBytes),
			})
		}
		if report.ABHalfLimitBytes > 0 && projTotal > report.ABHalfLimitBytes && (totalUsed <= report.ABHalfLimitBytes || projTotal > totalUsed) {
			add(SuperFinding{
				RuleID:   RuleP4,
				Target:   "super",
				Category: CategoryNewIssue,
				Severity: SeverityBlocking,
				Code:     CodeSuperReplaceABHalfOver,
				Message:  fmt.Sprintf("替换后逻辑分区总大小 %d 字节超过多槽位上限 %d 字节。", projTotal, report.ABHalfLimitBytes),
			})
		}
	}

	report.Groups = buildSuperGroupUsage(l.Groups, groupUsed, projectedGroupUsed)
	if report.BlockingCount > 0 {
		report.Status = RuleStatusBlocked
		report.Passed = false
	} else if report.WarningCount > 0 {
		report.Status = RuleStatusWarning
		report.Passed = true
	} else {
		report.Status = RuleStatusPassed
		report.Passed = true
	}
	return report
}

// BlockingError converts any P4 blocking findings into an OF-4001/P4 precheck error.
func (r SuperPrecheckReport) BlockingError() error {
	if r.BlockingCount == 0 {
		return nil
	}
	var samples []string
	for _, f := range r.Findings {
		if f.Severity == SeverityBlocking && len(samples) < 3 {
			samples = append(samples, f.Message)
		}
	}
	userMsg := fmt.Sprintf("P4 super 容量与对齐预检拦截了 %d 项。%s", r.BlockingCount, strings.Join(samples, " "))
	techDetail := fmt.Sprintf("blocking=%d warning=%d uncomparable=%d source=%s", r.BlockingCount, r.WarningCount, r.UncomparableCount, r.SourcePath)
	return apperr.NewPrecheckError(RuleP4, userMsg, techDetail)
}

func buildSuperGroupUsage(groups []superimage.Group, used, projected map[string]uint64) []SuperGroupUsage {
	out := make([]SuperGroupUsage, 0, len(groups))
	for _, g := range groups {
		u := used[g.Name]
		p := projected[g.Name]
		over := g.MaximumBytes > 0 && (u > g.MaximumBytes || p > g.MaximumBytes)
		out = append(out, SuperGroupUsage{
			Name:               g.Name,
			UsedBytes:          u,
			ProjectedUsedBytes: p,
			MaximumBytes:       g.MaximumBytes,
			OverLimit:          over,
		})
	}
	return out
}

func addSuperCapacity(used, growth uint64) uint64 {
	if growth > math.MaxUint64-used {
		return math.MaxUint64
	}
	return used + growth
}
