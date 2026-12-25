package app

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"omniforge/internal/core/apperr"
	"omniforge/internal/core/imgengine"
	"omniforge/internal/core/taskqueue"
)

type compositeReplaceExport struct {
	imgengine.CompositeReplaceResult
	compositeExportDetails
}

func (s *Service) ReplaceCompositeSegment(scanID string, index int, replacement, outputRoot string) Response[string] {
	s.workspaceMu.RLock()
	defer s.workspaceMu.RUnlock()
	task, _ := s.queue.Get(scanID)
	scan, ok := task.ResultData.(imgengine.CompositeScan)
	if !ok || task.Status != taskqueue.StatusSucceeded || index < 0 || index >= len(scan.Segments) {
		return errResp[string](s.logger, "composite", apperr.New(apperr.CodeInvalidPath, "请选择已扫描镜像中的分段。", scanID))
	}
	segment := scan.Segments[index]
	if segment.Format != "ext4" || !segment.IsComplete() {
		return errResp[string](s.logger, "composite", apperr.New(apperr.CodeUnsupportedFormat, "当前只支持回写完整的 ext4 分段。", scanID))
	}
	if strings.TrimSpace(replacement) == "" {
		return errResp[string](s.logger, "composite", apperr.New(apperr.CodeInvalidPath, "请选择同尺寸的 Raw ext4 替换镜像。", scanID))
	}
	path, err := filepath.Abs(replacement)
	if err != nil {
		return errResp[string](s.logger, "composite", err)
	}
	paths := s.settingsMgr.Get().Paths
	if strings.TrimSpace(outputRoot) == "" {
		outputRoot = paths.ProjectsDir
	}
	request := imgengine.CompositeReplaceRequest{Scan: scan, Index: index, ReplacementPath: path, ToolsDir: paths.ToolsWorkDir}
	id, err := s.queue.Submit("composite_replace", "回写镜像分段 · "+compositeSegmentName(segment), func(ctx context.Context, rep taskqueue.Reporter) (any, error) {
		return s.replaceCompositeSegment(ctx, rep, scanID, outputRoot, request)
	})
	if err != nil {
		return errResp[string](s.logger, "composite", err)
	}
	return okResp(id)
}

func (s *Service) replaceCompositeSegment(ctx context.Context, rep taskqueue.Reporter, scanID, root string, req imgengine.CompositeReplaceRequest) (compositeReplaceExport, error) {
	if err := os.MkdirAll(root, 0755); err != nil {
		return compositeReplaceExport{}, err
	}
	root, err := canonicalDir(root)
	if err != nil {
		return compositeReplaceExport{}, err
	}
	dir, err := createReadableDir(root, "镜像分段", inferPartitionLabelFromSource(req.Scan.SourcePath))
	if err != nil {
		return compositeReplaceExport{}, err
	}
	record := projectOutputRecordName(dir)
	details := s.compositeReport(req.Scan, scanID, dir, record, "composite-replace-report.json")
	staged := filepath.Join(dir, ".replacing.tmp")
	output := filepath.Join(dir, "composite.img")
	complete := false
	defer func() {
		if !complete {
			_ = os.Remove(staged)
			if err := os.Remove(dir); err == nil || os.IsNotExist(err) {
				s.removeProjectOutputRecord(dir)
			}
			_ = os.Remove(details.ReportPath)
			_ = os.Remove(details.ReportDir)
		}
	}()
	if err := s.recordProjectOutput(dir); err != nil {
		return compositeReplaceExport{}, err
	}
	req.OutputPath = staged
	result, err := s.images.ReplaceCompositeExt4(ctx, req, rep.Report)
	if err != nil {
		return compositeReplaceExport{}, err
	}
	result.ImagePath = output
	export := compositeReplaceExport{CompositeReplaceResult: result, compositeExportDetails: details}
	if err := writeCompositeReport(details, export); err != nil {
		return compositeReplaceExport{}, err
	}
	if err := ctx.Err(); err != nil {
		return compositeReplaceExport{}, err
	}
	if err := os.Rename(staged, output); err != nil {
		return compositeReplaceExport{}, err
	}
	complete = true
	s.logger.Info("composite", "已回写镜像分段并通过对账", fmt.Sprintf("source=%s offset=%d output=%s sha256=%s", req.Scan.SourcePath, result.Segment.OffsetBytes, output, result.SHA256))
	return export, nil
}
