package app

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"omniforge/internal/core/apperr"
	"omniforge/internal/core/fsctx"
	"omniforge/internal/core/imgengine"
	"omniforge/internal/core/sysinfo"
	"omniforge/internal/core/taskqueue"
)

type ext4Export struct {
	imgengine.Ext4RepackResult
	OutputDir  string `json:"outputDir"`
	ReportDir  string `json:"reportDir"`
	ReportPath string `json:"reportPath"`
}

type Ext4RepackOptions struct {
	WorkTree         string `json:"workTree"`
	OutputSparseMode string `json:"outputSparseMode"` // "keep", "raw", "sparse"
	SizeMode         string `json:"sizeMode"`         // "keep", "auto", "custom"
	AutoMarginMiB    int64  `json:"autoMarginMiB"`
	CustomSizeMiB    int64  `json:"customSizeMiB"`
	OutputFileName   string `json:"outputFileName"` // Optional; defaults to <partition>.img
	AllowCrossFS     bool   `json:"allowCrossFs,omitempty"`
}

func (s *Service) RepackExt4(workTree string) Response[string] {
	return s.repackExt4Internal(Ext4RepackOptions{
		WorkTree:       workTree,
		OutputFileName: "partition.img",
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
	project, err := s.resolvePartitionProject(req.WorkTree)
	if err != nil {
		return errResp[string](s.logger, "ext4", err)
	}
	id, err := s.queue.Submit("ext4_repack", "回打包 ext4 · "+filepath.Base(project.Dir), func(ctx context.Context, rep taskqueue.Reporter) (any, error) {
		unlock := s.lockProject(project.WorkTree)
		defer unlock()
		rep.Report(2, "正在加载分区上下文")
		bundle, err := fsctx.Load(project.ContextDir)
		if err != nil {
			return nil, err
		}

		dir, reportDir, err := project.reserveRepackDirs("ext4")
		if err != nil {
			return nil, err
		}
		fileName := sanitizeOutputImgName(req.OutputFileName, bundle.Meta.PartitionName)
		output, _, uErr := sysinfo.ResolveUniqueOutputPath(filepath.Join(dir, fileName))
		if uErr != nil {
			return nil, uErr
		}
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
		if req.AllowCrossFS && !strings.EqualFold(bundle.Meta.FilesystemType, "ext4") {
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
		}
		data, err := json.MarshalIndent(export, "", "  ")
		if err != nil {
			return nil, err
		}
		if err := os.WriteFile(report, data, 0644); err != nil {
			return nil, apperr.Wrap(apperr.CodeStateSaveFailed, "无法保存 ext4 回打包报告。", report, err)
		}
		complete = true
		s.logger.Info("ext4", "ext4 回打包与解回对账通过", fmt.Sprintf("work=%s out=%s sparse=%t logical=%d sha256=%s", project.WorkTree, output, result.Sparse, result.LogicalBytes, result.SHA256))
		return export, nil
	})
	if err != nil {
		return errResp[string](s.logger, "ext4", err)
	}
	return okResp(id)
}
