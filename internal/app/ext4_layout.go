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
	"omniforge/internal/core/propedit"
	"omniforge/internal/core/taskqueue"
)

type ext4LayoutExport struct {
	imgengine.Ext4LayoutResult
	OutputDir  string `json:"outputDir"`
	ReportDir  string `json:"reportDir"`
	ReportPath string `json:"reportPath"`
}

func (s *Service) ExportExt4Layout(workTree, filePath, expected, source string) Response[string] {
	s.workspaceMu.RLock()
	defer s.workspaceMu.RUnlock()
	const tag = "ext4_layout"
	project, err := s.resolvePartitionProject(workTree)
	if err != nil {
		return errResp[string](s.logger, tag, err)
	}
	if strings.TrimSpace(source) == "" {
		return errResp[string](s.logger, tag, apperr.New(apperr.CodeInvalidPath, "请选择解包时使用的原镜像。", ""))
	}
	source, err = filepath.Abs(source)
	if err != nil {
		return errResp[string](s.logger, tag, err)
	}
	unlock, writeErr := s.lockProjectForWrite(project.WorkTree)
	if writeErr != nil {
		return errResp[string](s.logger, "project", writeErr)
	}
	defer unlock()
	bundle, err := fsctx.Load(project.ContextDir)
	if err != nil {
		return errResp[string](s.logger, tag, err)
	}
	meta := bundle.Meta
	if meta.FilesystemType != "ext4" || meta.WasSparse || len(meta.SourceSHA256) != 64 {
		return errResp[string](s.logger, tag, apperr.New(apperr.CodeUnsupportedFormat, "保留布局导出需要 Raw ext4 解包工程和原镜像指纹。", meta.PartitionName))
	}
	if !filepath.IsAbs(filePath) {
		if !filepath.IsLocal(filePath) {
			return errResp[string](s.logger, tag, apperr.New(apperr.CodeInvalidPath, "请选择工程内的属性文件。", filePath))
		}
		filePath = filepath.Join(project.WorkTree, filePath)
	} else if relative, err := filepath.Rel(workTree, filePath); err == nil && filepath.IsLocal(relative) {
		filePath = filepath.Join(project.WorkTree, relative)
	}
	file, err := propedit.Open(project.WorkTree, project.ContextDir, project.StateDir, filePath)
	if err != nil {
		return errResp[string](s.logger, tag, err)
	}
	relative, content, err := file.ExportContent(expected)
	file.Close()
	if err != nil {
		return errResp[string](s.logger, tag, err)
	}
	toolsDir := s.settingsMgr.Get().Paths.ToolsWorkDir
	id, err := s.queue.Submit(tag, "保留原镜像布局 · "+filepath.Base(relative), func(ctx context.Context, rep taskqueue.Reporter) (any, error) {
		dir, reportDir, err := project.reserveRepackDirs("ext4-layout")
		if err != nil {
			return nil, err
		}
		output := filepath.Join(dir, "partition.img")
		report := filepath.Join(reportDir, "ext4-layout-report.json")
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
		result, err := s.images.ExportExt4PreservingLayout(ctx, imgengine.Ext4LayoutRequest{
			SourcePath: source, Metadata: meta, RelativePath: relative, Content: content, OutputPath: output, ToolsDir: toolsDir,
		}, rep.Report)
		if err != nil {
			return nil, err
		}
		export := ext4LayoutExport{Ext4LayoutResult: result, OutputDir: dir, ReportDir: reportDir, ReportPath: report}
		data, err := json.MarshalIndent(export, "", "  ")
		if err != nil {
			return nil, err
		}
		if err := os.WriteFile(report, data, 0644); err != nil {
			return nil, apperr.Wrap(apperr.CodeStateSaveFailed, "无法保存保留布局导出报告。", report, err)
		}
		complete = true
		s.logger.Info(tag, "保留原镜像布局导出完成", fmt.Sprintf("file=%s out=%s changedBytes=%d sha256=%s", relative, output, result.ChangedBytes, result.SHA256))
		return export, nil
	})
	if err != nil {
		return errResp[string](s.logger, tag, err)
	}
	return okResp(id)
}
