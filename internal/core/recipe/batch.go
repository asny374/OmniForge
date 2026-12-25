package recipe

import (
	"context"
	"fmt"
	"strings"
	"time"

	"omniforge/internal/core/apperr"
)

const (
	BatchStatusSucceeded = "succeeded"
	BatchStatusBlocked   = "blocked"
	BatchStatusFailed    = "failed"
	BatchStatusSkipped   = "skipped"
)

// BatchTarget defines one unpacked partition target in a multi-package batch replay run.
type BatchTarget struct {
	WorkTree        string
	ContextDir      string
	StateDir        string
	Partition       string
	Filesystem      string
	ModuleOutputZip string
	ModuleOutputDir string
}

// BatchItemResult records the isolated per-target outcome of a batch recipe replay.
type BatchItemResult struct {
	WorkTree        string               `json:"workTree"`
	Partition       string               `json:"partition,omitempty"`
	Filesystem      string               `json:"filesystem,omitempty"`
	Status          string               `json:"status"` // succeeded | blocked | failed | skipped
	Compatibility   *CompatibilityReport `json:"compatibility,omitempty"`
	Result          *ReplayResult        `json:"result,omitempty"`
	ErrorCode       string               `json:"errorCode,omitempty"`
	ErrorMessage    string               `json:"errorMessage,omitempty"`
	ModuleOutputDir string               `json:"moduleOutputDir,omitempty"`
}

// BatchReplayReport aggregates the per-target outcomes of applying one recipe to many packages.
type BatchReplayReport struct {
	RecipeName     string            `json:"recipeName"`
	StartedAt      string            `json:"startedAt"`
	CompletedAt    string            `json:"completedAt"`
	Cancelled      bool              `json:"cancelled"`
	SkippedCount   int               `json:"skippedCount"`
	TotalTargets   int               `json:"totalTargets"`
	SucceededCount int               `json:"succeededCount"`
	BlockedCount   int               `json:"blockedCount"`
	FailedCount    int               `json:"failedCount"`
	Items          []BatchItemResult `json:"items"`
}

// ReplayBatch applies a validated recipe Document across multiple target worktrees.
// Each target is checked for layout compatibility independently: an incompatible target is
// recorded as "blocked" (OF-4001) with zero mutations and does not halt compatible targets.
func ReplayBatch(
	ctx context.Context,
	doc Document,
	targets []BatchTarget,
	onProgress func(done, total int, workTree string),
) (BatchReplayReport, error) {
	if err := Validate(&doc); err != nil {
		return BatchReplayReport{}, err
	}
	if len(targets) == 0 {
		return BatchReplayReport{}, apperr.New(apperr.CodeInvalidPath, "请至少选择一个目标解包分区执行批量改包。", "")
	}

	report := BatchReplayReport{
		RecipeName:   doc.Meta.Name,
		StartedAt:    time.Now().Format(time.RFC3339),
		TotalTargets: len(targets),
		Items:        make([]BatchItemResult, 0, len(targets)),
	}

	for idx, target := range targets {
		select {
		case <-ctx.Done():
			return report, apperr.Wrap(apperr.CodeTaskCancelled, "批量改包任务已取消。", target.WorkTree, ctx.Err())
		default:
		}
		if onProgress != nil {
			onProgress(idx, len(targets), target.WorkTree)
		}

		item := BatchItemResult{
			WorkTree:   target.WorkTree,
			Partition:  NormalizePartition(target.Partition),
			Filesystem: NormalizeFilesystem(target.Filesystem),
		}

		compat, err := CheckCompatibility(ctx, doc, target.WorkTree, target.Partition, target.Filesystem)
		if err != nil {
			pub := apperr.ToPublic(err)
			item.Status = BatchStatusFailed
			item.ErrorCode = pub.Code
			item.ErrorMessage = pub.UserMessage
			report.FailedCount++
			report.Items = append(report.Items, item)
			continue
		}
		compatCopy := compat
		item.Compatibility = &compatCopy

		if !compat.Compatible {
			reasons := make([]string, 0, len(compat.Issues))
			for _, issue := range compat.Issues {
				reasons = append(reasons, issue.Message)
			}
			item.Status = BatchStatusBlocked
			item.ErrorCode = apperr.CodePrecheckBlocked
			item.ErrorMessage = fmt.Sprintf("布局不兼容（%d 项）：%s", len(compat.Issues), strings.Join(reasons, "；"))
			report.BlockedCount++
			report.Items = append(report.Items, item)
			continue
		}

		res, err := Replay(
			ctx,
			doc,
			target.WorkTree,
			target.ContextDir,
			target.StateDir,
			target.Partition,
			target.Filesystem,
			target.ModuleOutputZip,
		)
		if err != nil {
			pub := apperr.ToPublic(err)
			item.Status = BatchStatusFailed
			item.ErrorCode = pub.Code
			item.ErrorMessage = pub.UserMessage
			report.FailedCount++
			report.Items = append(report.Items, item)
			continue
		}

		resCopy := res
		item.Status = BatchStatusSucceeded
		item.Result = &resCopy
		if res.DebloatModule != nil {
			item.ModuleOutputDir = target.ModuleOutputDir
		}
		report.SucceededCount++
		report.Items = append(report.Items, item)
	}

	if onProgress != nil {
		onProgress(len(targets), len(targets), "")
	}
	report.CompletedAt = time.Now().Format(time.RFC3339)
	return report, nil
}

// RenderBatchMarkdown generates a concise human-readable Markdown summary for a batch replay run.
func RenderBatchMarkdown(report BatchReplayReport, recipeID string) string {
	var b strings.Builder
	b.WriteString("# OmniForge 批量改包重放报告\n\n")
	fmt.Fprintf(&b, "- **配方名称**：%s (`%s`)\n", report.RecipeName, recipeID)
	fmt.Fprintf(&b, "- **开始时间**：%s\n", report.StartedAt)
	fmt.Fprintf(&b, "- **完成时间**：%s\n", report.CompletedAt)
	fmt.Fprintf(&b, "- **统计结果**：总计 %d 个目标 · 成功 %d · 不兼容拦截 %d · 失败 %d\n\n",
		report.TotalTargets, report.SucceededCount, report.BlockedCount, report.FailedCount)
	if report.Cancelled {
		fmt.Fprintf(&b, "**已取消** · 未执行 %d 个目标，已完成的修改保留。\n\n", report.SkippedCount)
	}
	b.WriteString("| # | 目标目录 | 分区 / 文件系统 | 状态 | 详情 |\n")
	b.WriteString("| --- | --- | --- | --- | --- |\n")
	for i, item := range report.Items {
		statusText := "成功"
		detail := ""
		switch item.Status {
		case BatchStatusSucceeded:
			if item.Result != nil {
				detail = fmt.Sprintf("应用 %d 条 Prop 修改（%d 个文件）", item.Result.PropEditsApplied, len(item.Result.PropFilesTouched))
				if item.Result.DebloatModule != nil {
					detail += fmt.Sprintf("；生成模块 ZIP（%d B）", item.Result.DebloatModule.ZipBytes)
				}
				if item.Result.DebloatRemove != nil {
					detail += fmt.Sprintf("；移出 %d 个应用", item.Result.DebloatRemove.RemovedCount)
				}
			}
		case BatchStatusSkipped:
			statusText = "未执行"
			detail = item.ErrorMessage
		case BatchStatusBlocked:
			statusText = "不兼容拦截"
			detail = fmt.Sprintf("[%s] %s", item.ErrorCode, item.ErrorMessage)
		default:
			statusText = "失败"
			detail = fmt.Sprintf("[%s] %s", item.ErrorCode, item.ErrorMessage)
		}
		partFS := item.Partition
		if item.Filesystem != "" {
			if partFS != "" {
				partFS += " / " + item.Filesystem
			} else {
				partFS = item.Filesystem
			}
		}
		if partFS == "" {
			partFS = "未读到"
		}
		fmt.Fprintf(&b, "| %d | `%s` | %s | %s | %s |\n",
			i+1, strings.ReplaceAll(item.WorkTree, "|", "\\|"), partFS, statusText, strings.ReplaceAll(detail, "|", "\\|"))
	}
	return b.String()
}
