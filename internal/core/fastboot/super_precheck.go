package fastboot

import (
	"context"
	"fmt"
	"io"
	"os"
	"strings"

	"omniforge/internal/core/apperr"
	"omniforge/internal/core/precheck"
	"omniforge/internal/core/superimage"
)

type SuperReplacementCheck struct {
	Member         string                  `json:"member"`
	ReplacementSHA string                  `json:"replacementSha256,omitempty"`
	Shards         []string                `json:"shards,omitempty"`
	ReplacedShards []Change                `json:"replacedShards,omitempty"`
	Status         string                  `json:"status"`
	Issue          string                  `json:"issue,omitempty"`
	Slots          []SuperSlotCheck        `json:"slots"`
	Findings       []precheck.SuperFinding `json:"findings"`
}

type SuperSlotCheck struct {
	Slot uint32 `json:"slot"`
	precheck.SuperLayoutComparison
}

func isWholeSuper(image Image) bool {
	return strings.EqualFold(image.Name, "super.img")
}

func inspectReplacementSuper(ctx context.Context, update preparedReplacement, checkFilesystems bool) (SuperInspection, []PartitionInspection, error) {
	return inspectSuperSlots(ctx, update.change.Member, checkFilesystems, func(visit func(*superimage.Image) error) ([]superimage.SlotInspection, error) {
		return superimage.InspectLogicalSlots(ctx, update.logical, superimage.Layout{
			SourcePath: update.change.Member, FileBytes: update.change.NewBytes,
			LogicalBytes: update.change.LogicalBytes, Sparse: update.change.Sparse,
		}, visit)
	})
}

func inspectOriginalSuperReplacement(ctx context.Context, scratch string, image Image, body io.Reader, checkFilesystems bool) (SuperInspection, []PartitionInspection, error) {
	file, issue := openOriginalStage(scratch, image.Bytes)
	if issue != "" {
		return SuperInspection{Member: image.Member, Issue: issue}, nil, nil
	}
	defer os.Remove(file.Name())
	defer file.Close()
	written, err := io.Copy(file, body)
	if ctx.Err() != nil {
		return SuperInspection{}, nil, ctx.Err()
	}
	if err != nil || written != image.Bytes {
		return SuperInspection{}, nil, apperr.Wrap(apperr.CodeStateSaveFailed, "暂存原包 super 失败。", image.Member, err)
	}
	return inspectSuperOriginal(ctx, image.Member, file.Name(), checkFilesystems)
}

func compareSuperReplacement(ctx context.Context, check *SuperReplacementCheck, before, after []superimage.SlotInspection, issue string) error {
	check.Status = "passed"
	if len(before) == 0 {
		check.Status = "unchecked"
		check.Issue = "原包 super 布局未能读取。" + issue
	} else if len(before) != len(after) {
		check.Status = "blocked"
		check.Findings = append(check.Findings, precheck.SuperFinding{
			RuleID: precheck.RuleP4, Target: "super", Category: precheck.CategoryNewIssue, Severity: precheck.SeverityBlocking,
			Code: precheck.CodeSuperSlotCountChanged, Message: fmt.Sprintf("元数据槽位数由 %d 变为 %d。", len(before), len(after)),
		})
	}
	for i := 0; i < max(len(before), len(after)); i++ {
		if err := ctx.Err(); err != nil {
			return err
		}
		oldSlot, newSlot := superSlotAt(before, i), superSlotAt(after, i)
		slot := precheck.CompareSuperLayouts(ctx, oldSlot.Layout, newSlot.Layout)
		if oldSlot.Issue != "" {
			slot.Issue += " 原包槽位 · " + oldSlot.Issue
		}
		if newSlot.Issue != "" {
			slot.Issue += " 替换镜像槽位 · " + newSlot.Issue
		}
		check.Slots = append(check.Slots, SuperSlotCheck{Slot: uint32(i), SuperLayoutComparison: slot})
		switch slot.Status {
		case "blocked":
			check.Status = "blocked"
		case "unchecked":
			if check.Status != "blocked" {
				check.Status = "unchecked"
			}
		case "warning":
			if check.Status == "passed" {
				check.Status = "warning"
			}
		}
	}
	return nil
}

func (check SuperReplacementCheck) blockingError() error {
	failure := func(where string, findings []precheck.SuperFinding) error {
		for _, finding := range findings {
			if finding.Severity == precheck.SeverityBlocking {
				err := apperr.New(apperr.CodePrecheckBlocked,
					fmt.Sprintf("P4 预检拦截 %s%s。%s", check.Member, where, finding.Message), finding.Code)
				err.RuleID = precheck.RuleP4
				return err
			}
		}
		return nil
	}
	if err := failure("", check.Findings); err != nil {
		return err
	}
	for _, slot := range check.Slots {
		if err := failure(fmt.Sprintf(" 槽位 %d", slot.Slot), slot.Findings); err != nil {
			return err
		}
	}
	return nil
}
