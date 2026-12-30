package app

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"omniforge/internal/core/apperr"
	"omniforge/internal/core/debloat"
	"omniforge/internal/core/fsctx"
	"omniforge/internal/core/recipe"
	"omniforge/internal/core/taskqueue"
)

// PartitionWorkTreeSummary describes one managed unpacked partition worktree ready for
// single or multi-package batch recipe replay and guided unpack/repack studio workflows.
type PartitionWorkTreeSummary struct {
	WorkTree          string `json:"workTree"`
	ProjectDir        string `json:"projectDir"`
	ProjectName       string `json:"projectName"`
	ContextDir        string `json:"contextDir"`
	Partition         string `json:"partition"`
	Filesystem        string `json:"filesystem"`
	WasSparse         bool   `json:"wasSparse"`
	LogicalBytes      int64  `json:"logicalBytes"`
	OriginalFileBytes int64  `json:"originalFileBytes"`
	BlockSize         uint32 `json:"blockSize"`
	Compressor        string `json:"compressor,omitempty"`
	PClusterBytes     uint32 `json:"pclusterBytes,omitempty"`
	MountPoint        string `json:"mountPoint,omitempty"`
	FileCount         int    `json:"fileCount"`
	SourceSHA256      string `json:"sourceSha256,omitempty"`
	ModTime           string `json:"modTime"`
}

// BatchReplayExport wraps a completed multi-package batch replay report with persisted JSON & Markdown paths.
type BatchReplayExport struct {
	recipe.BatchReplayReport
	RecipeID     string `json:"recipeId"`
	ReportDir    string `json:"reportDir"`
	ReportPath   string `json:"reportPath"`
	MarkdownPath string `json:"markdownPath"`
}

// CancellationReport publishes only the persisted partial summary on cancellation.
func (b BatchReplayExport) CancellationReport() any { return b }

// ListPartitionWorkTrees discovers all existing managed unpacked partition projects registered under
// <dataRoot>/.internal/project-state/ along with their verified fsctx partition and filesystem metadata.
func (s *Service) ListPartitionWorkTrees() Response[[]PartitionWorkTreeSummary] {
	s.workspaceMu.RLock()
	defer s.workspaceMu.RUnlock()

	stateRoot := s.projectStateRoot()
	entries, err := os.ReadDir(stateRoot)
	if err != nil {
		if os.IsNotExist(err) {
			return okResp([]PartitionWorkTreeSummary{})
		}
		return errResp[[]PartitionWorkTreeSummary](s.logger, "recipe", apperr.Wrap(apperr.CodeStateSaveFailed, "无法读取已解包分区登记目录。", stateRoot, err))
	}

	seen := make(map[string]bool)
	items := make([]PartitionWorkTreeSummary, 0, len(entries))
	for _, de := range entries {
		if !de.IsDir() {
			continue
		}
		raw, err := os.ReadFile(filepath.Join(stateRoot, de.Name(), partitionProjectFile))
		if err != nil {
			continue
		}
		var rec partitionProjectRecord
		if err := json.Unmarshal(raw, &rec); err != nil || rec.SchemaVersion != 1 || strings.TrimSpace(rec.WorkTree) == "" {
			continue
		}
		proj, err := s.resolvePartitionProject(rec.WorkTree)
		if err != nil {
			continue
		}
		idKey := pathIdentity(proj.WorkTree)
		if seen[idKey] {
			continue
		}
		seen[idKey] = true

		bundle, err := fsctx.Load(proj.ContextDir)
		if err != nil {
			continue
		}
		modTime := ""
		if st, statErr := os.Stat(proj.WorkTree); statErr == nil {
			modTime = st.ModTime().Format(time.RFC3339)
		}
		items = append(items, PartitionWorkTreeSummary{
			WorkTree:          proj.WorkTree,
			ProjectDir:        proj.Dir,
			ProjectName:       friendlyWorkspaceProjectName(proj.Dir),
			ContextDir:        proj.ContextDir,
			Partition:         bundle.Meta.PartitionName,
			Filesystem:        bundle.Meta.FilesystemType,
			WasSparse:         bundle.Meta.WasSparse,
			LogicalBytes:      bundle.Meta.LogicalImageBytes,
			OriginalFileBytes: bundle.Meta.OriginalFileBytes,
			BlockSize:         bundle.Meta.BlockSize,
			Compressor:        bundle.Meta.Compressor,
			PClusterBytes:     bundle.Meta.PClusterBytes,
			MountPoint:        bundle.Meta.MountPoint,
			FileCount:         len(bundle.FsConfig),
			SourceSHA256:      bundle.Meta.SourceSHA256,
			ModTime:           modTime,
		})
	}

	slices.SortFunc(items, func(a, b PartitionWorkTreeSummary) int {
		if a.ModTime != b.ModTime {
			return strings.Compare(b.ModTime, a.ModTime)
		}
		return strings.Compare(a.WorkTree, b.WorkTree)
	})
	return okResp(items)
}

// ReplayRecipeBatch applies one saved modification recipe across multiple target unpacked
// partition directories inside the managed task queue. Incompatible or missing targets are
// recorded individually without aborting compatible targets, and a full JSON + Markdown
// summary report is saved under <dataRoot>/recipe-reports/批量重放-*/.
func (s *Service) ReplayRecipeBatch(id string, targetWorkTrees []string, outputRoot string, confirmRemove bool) Response[string] {
	s.workspaceMu.RLock()
	defer s.workspaceMu.RUnlock()

	entry, err := s.recipeStore.Get(id)
	if err != nil {
		return errResp[string](s.logger, "recipe", err)
	}
	if entry.Document.Debloat != nil && entry.Document.Debloat.Mode == debloat.ModeRemove && !confirmRemove {
		return errResp[string](s.logger, "recipe", apperr.New(
			apperr.CodeBlocked,
			"该配方包含删本体精简（remove）步骤，批量重放前请勾选二次确认。",
			entry.ID,
		))
	}

	seen := make(map[string]bool, len(targetWorkTrees))
	targets := make([]string, 0, len(targetWorkTrees))
	for _, raw := range targetWorkTrees {
		clean := strings.TrimSpace(raw)
		if clean == "" {
			continue
		}
		key := pathIdentity(clean)
		if seen[key] {
			continue
		}
		seen[key] = true
		targets = append(targets, clean)
	}
	if len(targets) == 0 {
		return errResp[string](s.logger, "recipe", apperr.New(apperr.CodeInvalidPath, "请至少勾选或添加一个目标解包分区目录执行批量改包。", ""))
	}
	if strings.TrimSpace(outputRoot) == "" {
		outputRoot = s.settingsMgr.Get().Paths.ProjectsDir
	}

	recipeID := entry.ID
	doc := entry.Document
	taskTitle := fmt.Sprintf("批量改包重放 · %s（%d 个目标）", doc.Meta.Name, len(targets))

	taskID, err := s.queue.Submit("recipe_batch_replay", taskTitle, func(ctx context.Context, rep taskqueue.Reporter) (any, error) {
		agg := recipe.BatchReplayReport{
			RecipeName:   doc.Meta.Name,
			StartedAt:    time.Now().Format(time.RFC3339),
			TotalTargets: len(targets),
			Items:        make([]recipe.BatchItemResult, 0, len(targets)),
		}
		highRiskRemovals := 0

		for idx, rawTree := range targets {
			if ctx.Err() != nil {
				break
			}
			pct := 10 + (idx*80)/len(targets)
			rep.Report(float64(pct), fmt.Sprintf("正在处理第 %d/%d 个目标：%s", idx+1, len(targets), filepath.Base(rawTree)))

			if ctx.Err() != nil {
				break
			}
			proj, err := s.resolvePartitionProject(rawTree)
			if err != nil {
				pub := apperr.ToPublic(err)
				agg.FailedCount++
				agg.Items = append(agg.Items, recipe.BatchItemResult{
					WorkTree:     rawTree,
					Status:       recipe.BatchStatusFailed,
					ErrorCode:    pub.Code,
					ErrorMessage: pub.UserMessage,
				})
				continue
			}
			bundle, err := fsctx.Load(proj.ContextDir)
			if err != nil {
				pub := apperr.ToPublic(err)
				agg.FailedCount++
				agg.Items = append(agg.Items, recipe.BatchItemResult{
					WorkTree:     proj.WorkTree,
					Status:       recipe.BatchStatusFailed,
					ErrorCode:    pub.Code,
					ErrorMessage: pub.UserMessage,
				})
				continue
			}

			item, itemErr := func() (recipe.BatchItemResult, error) {
				unlock, lErr := s.lockProjectContext(ctx, proj.WorkTree)
				if lErr != nil {
					return recipe.BatchItemResult{}, lErr
				}
				defer unlock()
				if ctx.Err() != nil {
					return recipe.BatchItemResult{}, ctx.Err()
				}

				// Pre-check compatibility before creating any module output directory so blocked
				// targets never leave empty folders behind.
				compat, cErr := recipe.CheckCompatibility(ctx, doc, proj.WorkTree, bundle.Meta.PartitionName, bundle.Meta.FilesystemType)
				if ctx.Err() != nil {
					return recipe.BatchItemResult{}, ctx.Err()
				}
				if cErr != nil {
					pub := apperr.ToPublic(cErr)
					return recipe.BatchItemResult{
						WorkTree:     proj.WorkTree,
						Partition:    recipe.NormalizePartition(bundle.Meta.PartitionName),
						Filesystem:   recipe.NormalizeFilesystem(bundle.Meta.FilesystemType),
						Status:       recipe.BatchStatusFailed,
						ErrorCode:    pub.Code,
						ErrorMessage: pub.UserMessage,
					}, nil
				}
				if !compat.Compatible {
					reasons := make([]string, 0, len(compat.Issues))
					for _, issue := range compat.Issues {
						reasons = append(reasons, issue.Message)
					}
					compatCopy := compat
					return recipe.BatchItemResult{
						WorkTree:      proj.WorkTree,
						Partition:     recipe.NormalizePartition(bundle.Meta.PartitionName),
						Filesystem:    recipe.NormalizeFilesystem(bundle.Meta.FilesystemType),
						Status:        recipe.BatchStatusBlocked,
						Compatibility: &compatCopy,
						ErrorCode:     apperr.CodeBlocked,
						ErrorMessage:  fmt.Sprintf("布局不兼容（%d 项）：%s", len(compat.Issues), strings.Join(reasons, "；")),
					}, nil
				}

				var modOutDir, modZipPath string
				modCommitted := false
				defer func() {
					if !modCommitted && modOutDir != "" {
						_ = os.RemoveAll(modOutDir)
					}
				}()

				if doc.Debloat != nil && doc.Debloat.Mode == debloat.ModeModule {
					if mkErr := os.MkdirAll(outputRoot, 0755); mkErr != nil {
						pub := apperr.ToPublic(mkErr)
						return recipe.BatchItemResult{
							WorkTree:     proj.WorkTree,
							Partition:    recipe.NormalizePartition(bundle.Meta.PartitionName),
							Filesystem:   recipe.NormalizeFilesystem(bundle.Meta.FilesystemType),
							Status:       recipe.BatchStatusFailed,
							ErrorCode:    pub.Code,
							ErrorMessage: pub.UserMessage,
						}, nil
					}
					rootDir, canErr := canonicalDir(outputRoot)
					if canErr != nil {
						pub := apperr.ToPublic(canErr)
						return recipe.BatchItemResult{
							WorkTree:     proj.WorkTree,
							Partition:    recipe.NormalizePartition(bundle.Meta.PartitionName),
							Filesystem:   recipe.NormalizeFilesystem(bundle.Meta.FilesystemType),
							Status:       recipe.BatchStatusFailed,
							ErrorCode:    pub.Code,
							ErrorMessage: pub.UserMessage,
						}, nil
					}
					modLabel := bundle.Meta.PartitionName
					if strings.TrimSpace(modLabel) == "" {
						modLabel = doc.Meta.Name
					}
					tmpDir, tmpErr := createReadableDir(rootDir, "精简模块", modLabel)
					if tmpErr != nil {
						pub := apperr.ToPublic(tmpErr)
						return recipe.BatchItemResult{
							WorkTree:     proj.WorkTree,
							Partition:    recipe.NormalizePartition(bundle.Meta.PartitionName),
							Filesystem:   recipe.NormalizeFilesystem(bundle.Meta.FilesystemType),
							Status:       recipe.BatchStatusFailed,
							ErrorCode:    pub.Code,
							ErrorMessage: pub.UserMessage,
						}, nil
					}
					modOutDir = tmpDir
					modZipPath = filepath.Join(modOutDir, "omniforge-debloat-module.zip")
				}

				// Once writing starts, finish this target and account for it before stopping.
				if ctx.Err() != nil {
					return recipe.BatchItemResult{}, ctx.Err()
				}
				subReport, bErr := recipe.ReplayBatch(context.WithoutCancel(ctx), doc, []recipe.BatchTarget{{
					WorkTree:        proj.WorkTree,
					ContextDir:      proj.ContextDir,
					StateDir:        proj.StateDir,
					Partition:       bundle.Meta.PartitionName,
					Filesystem:      bundle.Meta.FilesystemType,
					ModuleOutputZip: modZipPath,
					ModuleOutputDir: modOutDir,
				}}, nil)
				if bErr != nil {
					return recipe.BatchItemResult{}, bErr
				}
				subItem := subReport.Items[0]
				if subItem.Status == recipe.BatchStatusSucceeded && modOutDir != "" {
					if recErr := s.recordProjectOutput(modOutDir); recErr != nil {
						pub := apperr.ToPublic(recErr)
						subItem.Status = recipe.BatchStatusFailed
						subItem.ErrorCode = pub.Code
						subItem.ErrorMessage = pub.UserMessage
						subItem.ModuleOutputDir = ""
						return subItem, nil
					}
					modCommitted = true
				}
				return subItem, nil
			}()
			if itemErr != nil {
				if ctx.Err() != nil {
					break
				}
				return nil, itemErr
			}

			switch item.Status {
			case recipe.BatchStatusSucceeded:
				agg.SucceededCount++
				if item.Result != nil && item.Result.DebloatRemove != nil {
					highRiskRemovals += item.Result.DebloatRemove.HighRiskCount
				}
			case recipe.BatchStatusBlocked:
				agg.BlockedCount++
			default:
				agg.FailedCount++
			}
			agg.Items = append(agg.Items, item)
		}

		if ctx.Err() != nil && len(agg.Items) < len(targets) {
			agg.Cancelled = true
			agg.SkippedCount = len(targets) - len(agg.Items)
			for _, tree := range targets[len(agg.Items):] {
				agg.Items = append(agg.Items, recipe.BatchItemResult{WorkTree: tree, Status: recipe.BatchStatusSkipped, ErrorCode: apperr.CodeTaskCancelled, ErrorMessage: "任务已取消，未执行该目标。"})
			}
		}
		agg.CompletedAt = time.Now().Format(time.RFC3339)

		reportsRoot := filepath.Join(s.dataRoot, recipeReportsDir)
		if err := os.MkdirAll(reportsRoot, 0755); err != nil {
			return nil, err
		}
		reportDir, err := os.MkdirTemp(reportsRoot, "批量重放-")
		if err != nil {
			return nil, err
		}
		reportPath := filepath.Join(reportDir, "batch-replay-report.json")
		mdPath := filepath.Join(reportDir, "batch-replay-report.md")
		export := BatchReplayExport{
			BatchReplayReport: agg,
			RecipeID:          recipeID,
			ReportDir:         reportDir,
			ReportPath:        reportPath,
			MarkdownPath:      mdPath,
		}
		rawJSON, err := json.MarshalIndent(export, "", "  ")
		if err != nil {
			_ = os.RemoveAll(reportDir)
			return nil, err
		}
		if err := os.WriteFile(reportPath, rawJSON, 0644); err != nil {
			_ = os.RemoveAll(reportDir)
			return nil, apperr.Wrap(apperr.CodeStateSaveFailed, "无法保存批量改包 JSON 报告。", reportPath, err)
		}
		mdText := recipe.RenderBatchMarkdown(agg, recipeID)
		if err := os.WriteFile(mdPath, []byte(mdText), 0644); err != nil {
			_ = os.RemoveAll(reportDir)
			return nil, apperr.Wrap(apperr.CodeStateSaveFailed, "无法保存批量改包 Markdown 报告。", mdPath, err)
		}

		detail := fmt.Sprintf("recipe=%s total=%d succeeded=%d blocked=%d failed=%d highRiskRemove=%d report=%s",
			recipeID, agg.TotalTargets, agg.SucceededCount, agg.BlockedCount, agg.FailedCount, highRiskRemovals, reportPath)
		if agg.Cancelled {
			s.logger.Warn("recipe", apperr.CodeTaskCancelled, "批量重放已取消，已保存部分结果", detail)
			return export, context.Canceled
		}
		if agg.BlockedCount > 0 || agg.FailedCount > 0 || highRiskRemovals > 0 {
			s.logger.Warn("recipe", apperr.CodeBlocked, "批量改包重放完成（含拦截/失败或高危删本体项）", detail)
		} else {
			s.logger.Info("recipe", "批量改包重放全部通过", detail)
		}
		rep.Report(100, fmt.Sprintf("批量改包完成：成功 %d / 不兼容拦截 %d / 失败 %d", agg.SucceededCount, agg.BlockedCount, agg.FailedCount))
		return export, nil
	})
	if err != nil {
		return errResp[string](s.logger, "recipe", err)
	}
	return okResp(taskID)
}
