package app

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"omniforge/internal/core/apperr"
	"omniforge/internal/core/precheck"
	"omniforge/internal/core/superimage"
	"omniforge/internal/core/sysinfo"
	"omniforge/internal/core/taskqueue"
)

func (s *Service) PreviewSuper(source string, slot uint32) Response[string] {
	s.workspaceMu.RLock()
	defer s.workspaceMu.RUnlock()
	if strings.TrimSpace(source) == "" {
		return errResp[string](s.logger, "super", apperr.New(apperr.CodeInvalidPath, "请选择 super 镜像。", ""))
	}
	id, err := s.queue.Submit("super_preview", "预览 super · "+filepath.Base(source), func(ctx context.Context, rep taskqueue.Reporter) (any, error) {
		rep.Report(10, "正在读取 super 布局和校验元数据")
		image, err := superimage.Open(ctx, source, slot)
		if err != nil {
			return nil, err
		}
		defer image.Close()
		return image.Layout, nil
	})
	if err != nil {
		return errResp[string](s.logger, "super", err)
	}
	return okResp(id)
}

type superExport struct {
	superimage.ExtractResult
	OutputDir string `json:"outputDir"`
}

func openPreviewedSuper(ctx context.Context, preview superimage.Layout) (*superimage.Image, error) {
	image, err := superimage.Open(ctx, preview.SourcePath, preview.Slot)
	if err != nil {
		return nil, err
	}
	l := image.Layout
	if l.MetadataSHA256 != preview.MetadataSHA256 || l.FileBytes != preview.FileBytes ||
		l.LogicalBytes != preview.LogicalBytes || l.Geometry != preview.Geometry || l.Sparse != preview.Sparse {
		_ = image.Close()
		return nil, apperr.New(apperr.CodeCorruptedInput, "镜像布局已变化，请重新预览 super。", preview.SourcePath)
	}
	return image, nil
}

func (s *Service) ExtractSuperPartition(previewID, name string) Response[string] {
	s.workspaceMu.RLock()
	defer s.workspaceMu.RUnlock()
	task, _ := s.queue.Get(previewID)
	preview, ok := task.ResultData.(superimage.Layout)
	if !ok || task.Status != taskqueue.StatusSucceeded {
		return errResp[string](s.logger, "super", apperr.New(apperr.CodeInvalidPath, "请先预览目标 super 镜像。", previewID))
	}
	outName := name + ".img"
	if !filepath.IsLocal(outName) || filepath.Base(outName) != outName {
		return errResp[string](s.logger, "super", apperr.New(apperr.CodeInvalidPath, "该分区名不能用作 Windows 文件名。", name))
	}
	root := s.settingsMgr.Get().Paths.ProjectsDir
	id, err := s.queue.Submit("super_extract", "提取逻辑分区 · "+name, func(ctx context.Context, rep taskqueue.Reporter) (any, error) {
		rep.Report(5, "正在重新读取槽位和检查可用空间")
		image, err := openPreviewedSuper(ctx, preview)
		if err != nil {
			return nil, err
		}
		defer image.Close()
		part, err := image.Partition(name)
		if err != nil {
			return nil, err
		}
		space, err := sysinfo.QueryDiskSpace(root)
		if err != nil {
			return nil, err
		}
		if uint64(part.SizeBytes) > space.FreeBytes {
			return nil, apperr.New(apperr.CodeImageUnpackFailed, "工程所在磁盘空间不足，无法提取所选分区。", fmt.Sprintf("need=%d available=%d", part.SizeBytes, space.FreeBytes))
		}
		if err := os.MkdirAll(root, 0755); err != nil {
			return nil, apperr.Wrap(apperr.CodeInvalidPath, "无法创建工程目录。", root, err)
		}
		canonRoot, err := canonicalDir(root)
		if err != nil {
			return nil, err
		}
		dir, err := createReadableDir(canonRoot, "super-提取", name)
		if err != nil {
			return nil, apperr.Wrap(apperr.CodeInvalidPath, "无法创建分区输出目录。", canonRoot, err)
		}
		canonDir, cErr := canonicalDir(dir)
		if cErr != nil {
			canonDir = dir
		}
		if err := s.recordProjectOutput(canonDir); err != nil {
			_ = os.RemoveAll(dir)
			return nil, err
		}
		result, err := image.Extract(ctx, name, filepath.Join(dir, outName), func(done, total int64) {
			pct := 100.0
			if total > 0 {
				pct = 8 + 92*float64(done)/float64(total)
			}
			rep.Report(pct, fmt.Sprintf("正在提取 %s（%d / %d MiB）", name, done/(1<<20), total/(1<<20)))
		})
		if err != nil {
			_ = os.RemoveAll(dir)
			s.removeProjectOutputRecord(canonDir)
			return nil, err
		}
		s.logger.Info("super", "已提取逻辑分区 "+name, fmt.Sprintf("source=%s slot=%d path=%s sha256=%s", preview.SourcePath, preview.Slot, result.ImagePath, result.SHA256))
		return superExport{ExtractResult: result, OutputDir: dir}, nil
	})
	if err != nil {
		return errResp[string](s.logger, "super", err)
	}
	return okResp(id)
}

type superRepack struct {
	superimage.RepackResult
	OutputDir string                       `json:"outputDir"`
	PreviewID string                       `json:"previewId"`
	Precheck  precheck.SuperPrecheckReport `json:"precheck"`
}

type superPrecheckResult struct {
	precheck.SuperPrecheckReport
	PreviewID string `json:"previewId"`
}

func (s *Service) PrecheckSuper(previewID, name, replacement string) Response[string] {
	s.workspaceMu.RLock()
	defer s.workspaceMu.RUnlock()
	task, _ := s.queue.Get(previewID)
	preview, ok := task.ResultData.(superimage.Layout)
	if !ok || task.Status != taskqueue.StatusSucceeded {
		return errResp[string](s.logger, "super", apperr.New(apperr.CodeInvalidPath, "请先预览目标 super 镜像。", previewID))
	}
	enabled := s.effectivePrecheckRule(precheck.RuleP4)
	id, err := s.queue.Submit("super_precheck", "P4 容量与对齐预检 · "+filepath.Base(preview.SourcePath), func(ctx context.Context, rep taskqueue.Reporter) (any, error) {
		rep.Report(5, "正在核对 super 槽位与替换镜像容量")
		image, err := openPreviewedSuper(ctx, preview)
		if err != nil {
			return nil, err
		}
		defer image.Close()
		report := precheck.InspectSuper(ctx, precheck.SuperRequest{
			Layout: image.Layout, ReplacementPartition: name, ReplacementPath: replacement, EnableP4: enabled,
		})
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		return superPrecheckResult{SuperPrecheckReport: report, PreviewID: previewID}, nil
	})
	if err != nil {
		return errResp[string](s.logger, "super", err)
	}
	return okResp(id)
}

func (s *Service) PrecheckSuperMulti(previewID string, replacements []superimage.Replacement, allowResize bool) Response[string] {
	s.workspaceMu.RLock()
	defer s.workspaceMu.RUnlock()
	task, _ := s.queue.Get(previewID)
	preview, ok := task.ResultData.(superimage.Layout)
	if !ok || task.Status != taskqueue.StatusSucceeded {
		return errResp[string](s.logger, "super", apperr.New(apperr.CodeInvalidPath, "请先预览目标 super 镜像。", previewID))
	}
	enabled := s.effectivePrecheckRule(precheck.RuleP4)
	replCopy := append([]superimage.Replacement(nil), replacements...)
	title := "P4 容量与对齐预检 · " + filepath.Base(preview.SourcePath)
	if len(replCopy) > 0 {
		title = fmt.Sprintf("P4 容量与对齐预检（%d 个替换分区）· %s", len(replCopy), filepath.Base(preview.SourcePath))
	}
	id, err := s.queue.Submit("super_precheck", title, func(ctx context.Context, rep taskqueue.Reporter) (any, error) {
		rep.Report(5, "正在核对 super 槽位与替换镜像容量")
		image, err := openPreviewedSuper(ctx, preview)
		if err != nil {
			return nil, err
		}
		defer image.Close()
		report := precheck.InspectSuper(ctx, precheck.SuperRequest{
			Layout:       image.Layout,
			Replacements: replCopy,
			AllowResize:  allowResize,
			EnableP4:     enabled,
		})
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		return superPrecheckResult{SuperPrecheckReport: report, PreviewID: previewID}, nil
	})
	if err != nil {
		return errResp[string](s.logger, "super", err)
	}
	return okResp(id)
}

type superBatchExport struct {
	OutputDir string                     `json:"outputDir"`
	PreviewID string                     `json:"previewId"`
	Items     []superimage.ExtractResult `json:"items"`
}

func (s *Service) ExtractSuperPartitionsBatch(previewID string, names []string, outputRoot string) Response[string] {
	s.workspaceMu.RLock()
	defer s.workspaceMu.RUnlock()
	task, _ := s.queue.Get(previewID)
	preview, ok := task.ResultData.(superimage.Layout)
	if !ok || task.Status != taskqueue.StatusSucceeded {
		return errResp[string](s.logger, "super", apperr.New(apperr.CodeInvalidPath, "请先预览目标 super 镜像。", previewID))
	}
	cleanNames := make([]string, 0, len(names))
	seen := make(map[string]bool)
	for _, raw := range names {
		n := strings.TrimSpace(raw)
		if n == "" || seen[n] {
			continue
		}
		outName := n + ".img"
		if !filepath.IsLocal(outName) || filepath.Base(outName) != outName {
			return errResp[string](s.logger, "super", apperr.New(apperr.CodeInvalidPath, "该分区名不能用作 Windows 文件名。", n))
		}
		seen[n] = true
		cleanNames = append(cleanNames, n)
	}
	if len(cleanNames) == 0 {
		return errResp[string](s.logger, "super", apperr.New(apperr.CodeInvalidPath, "请至少勾选一个逻辑分区。", ""))
	}
	root := strings.TrimSpace(outputRoot)
	if root == "" {
		root = s.settingsMgr.Get().Paths.ProjectsDir
	}
	id, err := s.queue.Submit("super_extract_batch", fmt.Sprintf("批量提取 super 分区（%d 个）", len(cleanNames)), func(ctx context.Context, rep taskqueue.Reporter) (any, error) {
		rep.Report(4, "正在核对 super 槽位与所需磁盘空间")
		image, err := openPreviewedSuper(ctx, preview)
		if err != nil {
			return nil, err
		}
		defer image.Close()
		var totalNeed uint64
		for _, n := range cleanNames {
			p, err := image.Partition(n)
			if err != nil {
				return nil, err
			}
			totalNeed += uint64(p.SizeBytes)
		}
		space, err := sysinfo.QueryDiskSpace(root)
		if err != nil {
			return nil, err
		}
		if totalNeed > space.FreeBytes {
			return nil, apperr.New(apperr.CodeImageUnpackFailed, "工程所在磁盘空间不足，无法批量提取所选逻辑分区。", fmt.Sprintf("need=%d available=%d", totalNeed, space.FreeBytes))
		}
		if err := os.MkdirAll(root, 0o755); err != nil {
			return nil, apperr.Wrap(apperr.CodeInvalidPath, "无法创建工程目录。", root, err)
		}
		canonRoot, err := canonicalDir(root)
		if err != nil {
			return nil, err
		}
		batchLabel := fmt.Sprintf("%d分区", len(cleanNames))
		if len(cleanNames) == 1 {
			batchLabel = cleanNames[0]
		}
		dir, err := createReadableDir(canonRoot, "super-批量提取", batchLabel)
		if err != nil {
			return nil, apperr.Wrap(apperr.CodeInvalidPath, "无法创建批量提取目录。", canonRoot, err)
		}
		canonDir, cErr := canonicalDir(dir)
		if cErr != nil {
			canonDir = dir
		}
		if err := s.recordProjectOutput(canonDir); err != nil {
			_ = os.RemoveAll(dir)
			return nil, err
		}
		complete := false
		defer func() {
			if !complete {
				_ = os.RemoveAll(dir)
				s.removeProjectOutputRecord(canonDir)
			}
		}()
		items := make([]superimage.ExtractResult, 0, len(cleanNames))
		var doneBytes int64
		totalBytes := int64(totalNeed)
		if totalBytes <= 0 {
			totalBytes = 1
		}
		for idx, n := range cleanNames {
			if err := ctx.Err(); err != nil {
				return nil, err
			}
			baseDone := doneBytes
			res, err := image.Extract(ctx, n, filepath.Join(dir, n+".img"), func(cur, _ int64) {
				pct := 8 + 90*float64(baseDone+cur)/float64(totalBytes)
				rep.Report(pct, fmt.Sprintf("[%d/%d] 正在提取 %s", idx+1, len(cleanNames), n))
			})
			if err != nil {
				return nil, err
			}
			doneBytes += res.Partition.SizeBytes
			items = append(items, res)
		}
		complete = true
		s.logger.Info("super", fmt.Sprintf("批量提取 super 分区完成（%d 个）", len(items)), fmt.Sprintf("source=%s dir=%s", preview.SourcePath, dir))
		rep.Report(100, fmt.Sprintf("已批量提取 %d 个逻辑分区", len(items)))
		return superBatchExport{OutputDir: dir, PreviewID: previewID, Items: items}, nil
	})
	if err != nil {
		return errResp[string](s.logger, "super", err)
	}
	return okResp(id)
}

func (s *Service) RepackSuper(previewID, name, replacement string) Response[string] {
	var list []superimage.Replacement
	if strings.TrimSpace(name) != "" || strings.TrimSpace(replacement) != "" {
		list = []superimage.Replacement{{Partition: name, Path: replacement}}
	}
	return s.RepackSuperWithOptions(previewID, list, "keep", false, "")
}

func (s *Service) RepackSuperWithOptions(previewID string, replacements []superimage.Replacement, sparseMode string, allowResize bool, outputRoot string) Response[string] {
	s.workspaceMu.RLock()
	defer s.workspaceMu.RUnlock()
	task, _ := s.queue.Get(previewID)
	preview, ok := task.ResultData.(superimage.Layout)
	if !ok || task.Status != taskqueue.StatusSucceeded {
		return errResp[string](s.logger, "super", apperr.New(apperr.CodeInvalidPath, "请先预览要重组的 super 镜像。", previewID))
	}
	paths := s.settingsMgr.Get().Paths
	outRoot := strings.TrimSpace(outputRoot)
	if outRoot == "" {
		outRoot = paths.ProjectsDir
	}
	enableP4 := s.effectivePrecheckRule(precheck.RuleP4)
	replCopy := append([]superimage.Replacement(nil), replacements...)
	title := "重组 super · " + filepath.Base(preview.SourcePath)
	if len(replCopy) > 0 {
		title = fmt.Sprintf("重组 super（替换 %d 个分区）· %s", len(replCopy), filepath.Base(preview.SourcePath))
	}
	id, err := s.queue.Submit("super_repack", title, func(ctx context.Context, rep taskqueue.Reporter) (any, error) {
		rep.Report(2, "正在核对源镜像并运行 P4 预检")
		image, err := openPreviewedSuper(ctx, preview)
		if err != nil {
			return nil, err
		}
		defer image.Close()
		l := image.Layout
		report := precheck.InspectSuper(ctx, precheck.SuperRequest{
			Layout:       l,
			Replacements: replCopy,
			AllowResize:  allowResize,
			EnableP4:     enableP4,
		})
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if err := report.BlockingError(); err != nil {
			return nil, err
		}
		tools, err := s.tools.EnsurePartitionTools(paths.ToolsWorkDir)
		if err != nil {
			return nil, err
		}
		if err := os.MkdirAll(outRoot, 0o755); err != nil {
			return nil, err
		}
		canonOutRoot, err := canonicalDir(outRoot)
		if err != nil {
			return nil, err
		}
		repackLabel := inferPartitionLabelFromSource(preview.SourcePath)
		if len(replCopy) == 1 && strings.TrimSpace(replCopy[0].Partition) != "" {
			repackLabel = replCopy[0].Partition
		} else if len(replCopy) > 1 {
			repackLabel = fmt.Sprintf("%d分区", len(replCopy))
		}
		dir, err := createReadableDir(canonOutRoot, "super-重组", repackLabel)
		if err != nil {
			return nil, err
		}
		canonDir, cErr := canonicalDir(dir)
		if cErr != nil {
			canonDir = dir
		}
		if err := s.recordProjectOutput(canonDir); err != nil {
			_ = os.RemoveAll(dir)
			return nil, err
		}
		output := filepath.Join(dir, "super.img")
		reportPath := filepath.Join(dir, "super-repack-report.json")
		complete := false
		defer func() {
			if !complete {
				_ = os.RemoveAll(dir)
				s.removeProjectOutputRecord(canonDir)
			}
		}()
		built, err := image.RepackWithOptions(ctx, tools, s.runner, output, superimage.RepackOptions{
			Replacements:     replCopy,
			OutputSparseMode: sparseMode,
			AllowResize:      allowResize,
		}, rep.Report)
		if err != nil {
			return nil, err
		}
		result := superRepack{RepackResult: built, OutputDir: dir, PreviewID: previewID, Precheck: report}
		data, err := json.MarshalIndent(result, "", "  ")
		if err != nil {
			return nil, err
		}
		if err := os.WriteFile(reportPath, data, 0o644); err != nil {
			return nil, apperr.Wrap(apperr.CodeStateSaveFailed, "无法保存 super 重组与校验报告。", reportPath, err)
		}
		complete = true
		s.logger.Info("super", "super 重组与回读验证通过", fmt.Sprintf("source=%s slot=%d replacements=%d sparse=%t allowResize=%t output=%s",
			l.SourcePath, l.Slot, len(replacements), built.Sparse, allowResize, output))
		return result, nil
	})
	if err != nil {
		return errResp[string](s.logger, "super", err)
	}
	return okResp(id)
}
