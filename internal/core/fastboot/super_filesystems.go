package fastboot

import (
	"context"

	"omniforge/internal/core/precheck"
	"omniforge/internal/core/superimage"
)

type superFilesystemSnapshot struct {
	super      SuperInspection
	partitions []PartitionInspection
}

func compareSuperFilesystems(ctx context.Context, base FilesystemCheck, original, replacement superFilesystemSnapshot, rules FilesystemRules) ([]FilesystemCheck, error) {
	index := func(parts []PartitionInspection) map[uint32][]PartitionInspection {
		slots := make(map[uint32][]PartitionInspection)
		for _, part := range parts {
			if part.Slot != nil && part.Partition != "" {
				slots[*part.Slot] = append(slots[*part.Slot], part)
			}
		}
		return slots
	}
	oldBySlot, newBySlot := index(original.partitions), index(replacement.partitions)
	var checks []FilesystemCheck
	for i := 0; i < max(len(original.super.Slots), len(replacement.super.Slots)); i++ {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		slot := uint32(i)
		template := base
		template.Slot = &slot
		before := superSlotAt(original.super.Slots, i)
		after := superSlotAt(replacement.super.Slots, i)
		if after.Layout == nil {
			template.Issue = "替换镜像该槽位缺失或无法读取。" + after.Issue
			checks = append(checks, template)
			continue
		}

		oldParts, newParts := oldBySlot[slot], newBySlot[slot]
		oldByName := make(map[string]PartitionInspection, len(oldParts))
		for _, part := range oldParts {
			oldByName[part.Partition] = part
		}
		newNames := make(map[string]bool, len(newParts))
		for _, part := range newParts {
			if err := ctx.Err(); err != nil {
				return nil, err
			}
			newNames[part.Partition] = true
			row := template
			row.Partition, row.Filesystem, row.Issue = part.Partition, part.Filesystem, part.Issue
			prior, found := oldByName[part.Partition]
			if !found {
				if before.Layout != nil {
					// A readable slot establishes that there is no original file inventory.
					prior.Checks = &precheck.PartitionPrecheckReport{}
					row.NewPartition = true
				} else {
					prior.Issue = before.Issue + original.super.Issue
				}
			}
			if found && prior.Checks == nil && part.Checks == nil && prior.Filesystem == part.Filesystem {
				row.Issue = "原包与替换镜像的文件系统元数据均未能读取。" + part.Issue
			} else {
				compareFilesystem(&row, prior, part, rules)
			}
			checks = append(checks, row)
		}
		for _, part := range oldParts {
			if !newNames[part.Partition] {
				row := template
				row.Partition, row.Filesystem = part.Partition, part.Filesystem
				row.Issue = "替换镜像中的同名逻辑分区已移除或为空。"
				if part.Checks != nil {
					row.OriginalNodes = part.Checks.NodesScanned
				}
				checks = append(checks, row)
			}
		}
		if len(oldParts)+len(newParts) == 0 {
			template.Issue = "该槽位没有非空逻辑分区可供核对。"
			checks = append(checks, template)
		}
	}
	return checks, ctx.Err()
}

func superSlotAt(slots []superimage.SlotInspection, index int) superimage.SlotInspection {
	if index < len(slots) {
		return slots[index]
	}
	return superimage.SlotInspection{}
}
