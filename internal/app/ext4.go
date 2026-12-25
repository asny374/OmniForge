package app

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"omniforge/internal/core/apperr"
	"omniforge/internal/core/fsctx"
	"omniforge/internal/core/imgengine"
	"omniforge/internal/core/precheck"
	"omniforge/internal/core/taskqueue"
)

type ext4Export struct {
	imgengine.Ext4RepackResult
	OutputDir  string                            `json:"outputDir"`
	ReportDir  string                            `json:"reportDir"`
	ReportPath string                            `json:"reportPath"`
	Precheck   *precheck.PartitionPrecheckReport `json:"precheck,omitempty"`
}

type precheckAuditRecord struct {
	Timestamp       string             `json:"timestamp"`
	Action          string             `json:"action"`
	WorkTree        string             `json:"workTree"`
	Partition       string             `json:"partition"`
	AppliedP2       int                `json:"appliedP2,omitempty"`
	AppliedP3       int                `json:"appliedP3,omitempty"`
	ForcedExport    bool               `json:"forcedExport,omitempty"`
	SkippedBlocking []precheck.Finding `json:"skippedBlocking,omitempty"`
}

func (s *Service) effectivePrecheckRule(id string) bool {
	eff := s.settingsMgr.GetEffective().PrecheckRules
	if v, ok := eff[id]; ok {
		return v.Value
	}
	return true
}

func appendPartitionPrecheckAudit(project partitionProject, rec precheckAuditRecord) error {
	logRoot := filepath.Join(project.Dir, "logs")
	if project.Managed {
		logRoot = filepath.Join(project.StateDir, "logs")
	}
	if err := os.MkdirAll(logRoot, 0o755); err != nil {
		return err
	}
	line, err := json.Marshal(rec)
	if err != nil {
		return err
	}
	f, err := os.OpenFile(filepath.Join(logRoot, "precheck-audit.jsonl"), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o644)
	if err != nil {
		return err
	}
	_, wErr := f.Write(append(line, '\n'))
	cErr := f.Close()
	if wErr != nil {
		return wErr
	}
	return cErr
}

// PrecheckPartition runs P2 (SELinux) and P3 (fs_config) baseline precheck on an unpacked partition.
func (s *Service) PrecheckPartition(workTree string) Response[precheck.PartitionPrecheckReport] {
	s.workspaceMu.RLock()
	defer s.workspaceMu.RUnlock()
	project, err := s.resolvePartitionProject(workTree)
	if err != nil {
		return errResp[precheck.PartitionPrecheckReport](s.logger, "precheck", err)
	}
	report, err := precheck.InspectPartition(context.Background(), precheck.PartitionRequest{
		WorkTreeDir: project.WorkTree,
		ContextDir:  project.ContextDir,
		EnableP2:    s.effectivePrecheckRule(precheck.RuleP2),
		EnableP3:    s.effectivePrecheckRule(precheck.RuleP3),
	})
	if err != nil {
		return errResp[precheck.PartitionPrecheckReport](s.logger, "precheck", err)
	}
	s.logger.Info("precheck", "分区 P2/P3 预检完成", fmt.Sprintf("work=%s nodes=%d blocking=%d warning=%d uncomparable=%d",
		project.WorkTree, report.NodesScanned, report.BlockingCount, report.WarningCount, report.UncomparableCount))
	return okResp(report)
}

// ApplyPartitionPrecheckFixes writes user-confirmed inferred P2/P3 entries into the project's locked context.
func (s *Service) ApplyPartitionPrecheckFixes(workTree string, applyP2, applyP3, includeBaselineWarnings bool) Response[precheck.ApplyFixesResult] {
	s.workspaceMu.RLock()
	defer s.workspaceMu.RUnlock()
	project, err := s.resolvePartitionProject(workTree)
	if err != nil {
		return errResp[precheck.ApplyFixesResult](s.logger, "precheck", err)
	}
	unlock := s.lockProject(project.WorkTree)
	defer unlock()
	res, err := precheck.ApplyConfirmedFixes(context.Background(), precheck.ApplyFixesRequest{
		WorkTreeDir:             project.WorkTree,
		ContextDir:              project.ContextDir,
		ApplyP2:                 applyP2,
		ApplyP3:                 applyP3,
		IncludeBaselineWarnings: includeBaselineWarnings,
	})
	if err != nil {
		return errResp[precheck.ApplyFixesResult](s.logger, "precheck", err)
	}
	if res.AppliedP2 > 0 || res.AppliedP3 > 0 {
		if auditErr := appendPartitionPrecheckAudit(project, precheckAuditRecord{
			Timestamp: time.Now().Format(time.RFC3339),
			Action:    "apply_inferred_fixes",
			WorkTree:  project.WorkTree,
			Partition: res.Report.Partition,
			AppliedP2: res.AppliedP2,
			AppliedP3: res.AppliedP3,
		}); auditErr != nil {
			s.logger.Warn("precheck", apperr.CodeStateSaveFailed, "写入分区预检操作留痕失败", auditErr.Error())
		}
	}
	s.logger.Info("precheck", "已确认写入分区推断上下文", fmt.Sprintf("work=%s appliedP2=%d appliedP3=%d remainingBlocking=%d",
		project.WorkTree, res.AppliedP2, res.AppliedP3, res.Report.BlockingCount))
	return okResp(res)
}

type Ext4RepackOptions struct {
	WorkTree         string `json:"workTree"`
	OutputSparseMode string `json:"outputSparseMode"` // "keep", "raw", "sparse"
	SizeMode         string `json:"sizeMode"`         // "keep", "auto", "custom"
	AutoMarginMiB    int64  `json:"autoMarginMiB"`
	CustomSizeMiB    int64  `json:"customSizeMiB"`
	OutputFileName   string `json:"outputFileName"` // Optional; defaults to <partition>.img
	ForceExport      bool   `json:"forceExport"`
	AllowCrossFS     bool   `json:"allowCrossFs,omitempty"`
}

func (s *Service) RepackExt4(workTree string) Response[string] {
	return s.RepackExt4WithPrecheck(workTree, false)
}

func (s *Service) RepackExt4WithPrecheck(workTree string, forceExport bool) Response[string] {
	return s.repackExt4Internal(Ext4RepackOptions{
		WorkTree:       workTree,
		OutputFileName: "partition.img",
		ForceExport:    forceExport,
	})
}

func (s *Service) RepackExt4WithOptions(req Ext4RepackOptions) Response[string] {
	return s.repackExt4Internal(req)
}

func (s *Service) repackExt4Internal(req Ext4RepackOptions) Response[string] {
	s.workspaceMu.RLock()
	defer s.workspaceMu.RUnlock()
	cfg := s.settingsMgr.Get()
	paths := cfg.Paths
	enableP2 := s.effectivePrecheckRule(precheck.RuleP2)
	enableP3 := s.effectivePrecheckRule(precheck.RuleP3)
	project, err := s.resolvePartitionProject(req.WorkTree)
	if err != nil {
		return errResp[string](s.logger, "ext4", err)
	}
	id, err := s.queue.Submit("ext4_repack", "回打包 ext4 · "+filepath.Base(project.Dir), func(ctx context.Context, rep taskqueue.Reporter) (any, error) {
		unlock := s.lockProject(project.WorkTree)
		defer unlock()
		rep.Report(2, "正在执行 P2/P3 上下文基线预检")
		pcReport, err := precheck.InspectPartition(ctx, precheck.PartitionRequest{
			WorkTreeDir: project.WorkTree,
			ContextDir:  project.ContextDir,
			EnableP2:    enableP2,
			EnableP3:    enableP3,
		})
		if err != nil {
			return nil, err
		}
		if pcReport.BlockingCount > 0 {
			if !req.ForceExport {
				return nil, pcReport.BlockingError()
			}
			skipped := pcReport.BlockingFindings()
			pcReport.ForcedExport = true
			pcReport.SkippedBlocking = skipped
			var skippedSummary []string
			for _, item := range skipped {
				skippedSummary = append(skippedSummary, fmt.Sprintf("%s:%s(%s)", item.RuleID, item.DisplayPath, item.Code))
			}
			s.logger.Warn("precheck", apperr.CodePrecheckBlocked, "用户明确确认强制导出，已跳过 P2/P3 拦截项",
				fmt.Sprintf("work=%s skipped=%d items=%s", project.WorkTree, len(skipped), strings.Join(skippedSummary, "; ")))
			if auditErr := appendPartitionPrecheckAudit(project, precheckAuditRecord{
				Timestamp:       time.Now().Format(time.RFC3339),
				Action:          "forced_export",
				WorkTree:        project.WorkTree,
				Partition:       pcReport.Partition,
				ForcedExport:    true,
				SkippedBlocking: skipped,
			}); auditErr != nil {
				s.logger.Warn("precheck", apperr.CodeStateSaveFailed, "写入强制导出操作留痕失败", auditErr.Error())
			}
		}

		dir, reportDir, err := project.reserveRepackDirs("ext4")
		if err != nil {
			return nil, err
		}
		fileName := sanitizeOutputImgName(req.OutputFileName, pcReport.Partition)
		output := filepath.Join(dir, fileName)
		report := filepath.Join(reportDir, "ext4-repack-report.json")
		complete := false
		defer func() {
			if !complete {
				_ = os.Remove(output)
				_ = os.Remove(report)
				if reportDir != dir {
					_ = os.Remove(reportDir)
				}
				_ = os.Remove(dir)
			}
		}()
		effectiveCtxDir := project.ContextDir
		effectiveSizeMode := req.SizeMode
		if req.AllowCrossFS {
			bundle, bErr := fsctx.Load(project.ContextDir)
			if bErr != nil {
				return nil, bErr
			}
			if !strings.EqualFold(bundle.Meta.FilesystemType, "ext4") {
				origFS := bundle.Meta.FilesystemType
				tmpCtxDir, tErr := os.MkdirTemp("", "omniforge-crossfs-ext4-*")
				if tErr != nil {
					return nil, apperr.Wrap(apperr.CodeStateSaveFailed, "无法创建跨文件系统临时上下文目录。", project.ContextDir, tErr)
				}
				defer os.RemoveAll(tmpCtxDir)
				bundle.Meta.FilesystemType = "ext4"
				if bundle.Meta.BlockSize == 0 {
					bundle.Meta.BlockSize = 4096
				}
				bundle.Meta.Compressor = ""
				bundle.Meta.PClusterBytes = 0
				if strings.TrimSpace(effectiveSizeMode) == "" || strings.EqualFold(strings.TrimSpace(effectiveSizeMode), "keep") {
					effectiveSizeMode = "auto"
				}
				if sErr := bundle.Save(tmpCtxDir); sErr != nil {
					return nil, sErr
				}
				effectiveCtxDir = tmpCtxDir
				s.logger.Warn("crossfs", "", fmt.Sprintf("跨文件系统转换（%s -> ext4）：已自动适配 ext4 上下文并启用容量模式 %q，刷入前请务必同步修改 fstab 挂载类型。", origFS, effectiveSizeMode), project.WorkTree)
			}
		}

		result, err := s.images.RepackExt4(ctx, imgengine.Ext4RepackRequest{
			WorkTreeDir:      project.WorkTree,
			ContextDir:       effectiveCtxDir,
			OutputPath:       output,
			ToolsDir:         paths.ToolsWorkDir,
			OutputSparseMode: req.OutputSparseMode,
			SizeMode:         effectiveSizeMode,
			AutoMarginMiB:    req.AutoMarginMiB,
			CustomSizeMiB:    req.CustomSizeMiB,
		}, rep.Report)
		if err != nil {
			return nil, err
		}
		export := ext4Export{
			Ext4RepackResult: result,
			OutputDir:        dir,
			ReportDir:        reportDir,
			ReportPath:       report,
			Precheck:         &pcReport,
		}
		data, err := json.MarshalIndent(export, "", "  ")
		if err != nil {
			return nil, err
		}
		if err := os.WriteFile(report, data, 0644); err != nil {
			return nil, apperr.Wrap(apperr.CodeStateSaveFailed, "无法保存 ext4 回打包报告。", report, err)
		}
		complete = true
		s.logger.Info("ext4", "ext4 回打包与解回对账通过", fmt.Sprintf("work=%s out=%s sparse=%t logical=%d sha256=%s forced=%v", project.WorkTree, output, result.Sparse, result.LogicalBytes, result.SHA256, pcReport.ForcedExport))
		return export, nil
	})
	if err != nil {
		return errResp[string](s.logger, "ext4", err)
	}
	return okResp(id)
}
