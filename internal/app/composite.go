package app

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"omniforge/internal/core/apperr"
	"omniforge/internal/core/imgengine"
	"omniforge/internal/core/sysinfo"
	"omniforge/internal/core/taskqueue"
)

const compositeReportsDir = "composite-reports"

type compositeExportDetails struct {
	ScanID       string `json:"scanId"`
	SourcePath   string `json:"sourcePath"`
	SourceSHA256 string `json:"sourceSha256"`
	OutputDir    string `json:"outputDir"`
	ReportDir    string `json:"reportDir"`
	ReportPath   string `json:"reportPath"`
}

type compositeExport struct {
	imgengine.CompositeExtract
	compositeExportDetails
}

type compositeBatchExport struct {
	Images []imgengine.CompositeExtract `json:"images"`
	compositeExportDetails
}

func (s *Service) ScanCompositeImage(source string) Response[string] {
	s.workspaceMu.RLock()
	defer s.workspaceMu.RUnlock()
	if strings.TrimSpace(source) == "" {
		return errResp[string](s.logger, "composite", apperr.New(apperr.CodeInvalidPath, "请选择要扫描的 Raw 镜像。", ""))
	}
	id, err := s.queue.Submit("composite_scan", "扫描镜像分段 · "+filepath.Base(source), func(ctx context.Context, rep taskqueue.Reporter) (any, error) {
		rep.Report(2, "正在检查 Raw 镜像并定位分段")
		return imgengine.ScanComposite(ctx, source, compositeProgress(rep, "正在扫描分段并计算原图指纹"))
	})
	if err != nil {
		return errResp[string](s.logger, "composite", err)
	}
	return okResp(id)
}

func (s *Service) ExtractCompositeSegment(scanID string, index int, outputRoot string) Response[string] {
	return s.submitCompositeExtract(scanID, []int{index}, outputRoot, false)
}

func (s *Service) ExtractCompositeSegments(scanID string, indices []int, outputRoot string) Response[string] {
	return s.submitCompositeExtract(scanID, indices, outputRoot, true)
}

func (s *Service) submitCompositeExtract(scanID string, indices []int, outputRoot string, batch bool) Response[string] {
	s.workspaceMu.RLock()
	defer s.workspaceMu.RUnlock()
	task, _ := s.queue.Get(scanID)
	scan, ok := task.ResultData.(imgengine.CompositeScan)
	if !ok || task.Status != taskqueue.StatusSucceeded || len(indices) == 0 || len(indices) > len(scan.Segments) {
		return errResp[string](s.logger, "composite", apperr.New(apperr.CodeInvalidPath, "请选择已扫描镜像中的分段。", scanID))
	}
	selected := slices.Sorted(slices.Values(indices))
	for i, index := range selected {
		if index < 0 || index >= len(scan.Segments) || (i > 0 && selected[i-1] == index) {
			return errResp[string](s.logger, "composite", apperr.New(apperr.CodeInvalidPath, "所选分段重复或超出扫描结果。", scanID))
		}
	}
	if strings.TrimSpace(outputRoot) == "" {
		outputRoot = s.settingsMgr.Get().Paths.ProjectsDir
	}
	kind, title := "composite_extract", "提取镜像分段 · "+compositeSegmentName(scan.Segments[selected[0]])
	if batch {
		kind, title = "composite_extract_batch", fmt.Sprintf("批量提取镜像分段 · %d 段", len(selected))
	}
	id, err := s.queue.Submit(kind, title, func(ctx context.Context, rep taskqueue.Reporter) (any, error) {
		return s.extractComposite(ctx, rep, scan, scanID, selected, outputRoot, batch)
	})
	if err != nil {
		return errResp[string](s.logger, "composite", err)
	}
	return okResp(id)
}

func compositeSegmentName(segment imgengine.CompositeSegment) string {
	name := fmt.Sprintf("%s-0x%X", segment.Format, segment.OffsetBytes)
	if !segment.IsComplete() {
		name += ".partial"
	}
	return name
}

func (s *Service) extractComposite(ctx context.Context, rep taskqueue.Reporter, scan imgengine.CompositeScan, scanID string, selected []int, root string, batch bool) (any, error) {
	if err := os.MkdirAll(root, 0755); err != nil {
		return nil, err
	}
	root, err := canonicalDir(root)
	if err != nil {
		return nil, err
	}
	space, err := sysinfo.QueryDiskSpace(root)
	if err != nil {
		return nil, err
	}
	var need uint64
	for _, index := range selected {
		need += uint64(scan.Segments[index].AvailableBytes)
	}
	if need > space.FreeBytes {
		return nil, apperr.New(apperr.CodeImageUnpackFailed, "工程磁盘空间不足，无法提取所选分段。", fmt.Sprintf("need=%d available=%d", need, space.FreeBytes))
	}
	dir, err := createReadableDir(root, "镜像分段", inferPartitionLabelFromSource(scan.SourcePath))
	if err != nil {
		return nil, err
	}
	record := projectOutputRecordName(dir)
	stageDir, outputDir := dir, dir
	if batch {
		stageDir = filepath.Join(dir, ".extracting")
		outputDir = filepath.Join(dir, "images")
	}
	details := s.compositeReport(scan, scanID, outputDir, record, "composite-extract-report.json")
	targets := make([]imgengine.CompositeTarget, 0, len(selected))
	var commitFrom, commitTo string
	if batch {
		commitFrom, commitTo = stageDir, outputDir
	}
	for _, index := range selected {
		stagePath := filepath.Join(stageDir, compositeSegmentName(scan.Segments[index])+".img")
		if !batch {
			commitFrom, commitTo = filepath.Join(dir, ".extracting.tmp"), stagePath
			stagePath = commitFrom
		}
		targets = append(targets, imgengine.CompositeTarget{Index: index, OutputPath: stagePath})
	}
	published := false
	defer func() {
		if !published {
			for _, target := range targets {
				_ = os.Remove(target.OutputPath)
			}
			if batch {
				_ = os.Remove(stageDir)
			}
			if err := os.Remove(dir); err == nil || os.IsNotExist(err) {
				s.removeProjectOutputRecord(dir)
			}
			_ = os.Remove(details.ReportPath)
			_ = os.Remove(details.ReportDir)
		}
	}()
	if err := s.recordProjectOutput(dir); err != nil {
		return nil, err
	}
	if batch {
		if err := os.Mkdir(stageDir, 0700); err != nil {
			return nil, err
		}
	}
	rep.Report(2, "正在核对空间与分段来源")
	progress := compositeProgress(rep, "正在提取分段并核对原图指纹")
	var export any
	if batch {
		images, err := imgengine.ExtractCompositeBatch(ctx, scan, targets, progress)
		if err != nil {
			return nil, err
		}
		for i := range images {
			images[i].ImagePath = filepath.Join(outputDir, filepath.Base(images[i].ImagePath))
		}
		export = compositeBatchExport{Images: images, compositeExportDetails: details}
	} else {
		image, err := imgengine.ExtractComposite(ctx, scan, selected[0], commitFrom, progress)
		if err != nil {
			return nil, err
		}
		image.ImagePath = commitTo
		export = compositeExport{CompositeExtract: image, compositeExportDetails: details}
	}
	if err := writeCompositeReport(details, export); err != nil {
		return nil, err
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if err := os.Rename(commitFrom, commitTo); err != nil {
		return nil, err
	}
	published = true
	s.logger.Info("composite", "已提取镜像分段", fmt.Sprintf("source=%s segments=%d bytes=%d output=%s report=%s", scan.SourcePath, len(selected), need, outputDir, details.ReportPath))
	return export, nil
}

func (s *Service) compositeReport(scan imgengine.CompositeScan, scanID, outputDir, record, name string) compositeExportDetails {
	reportDir := filepath.Join(s.dataRoot, compositeReportsDir, strings.TrimSuffix(record, ".json"))
	return compositeExportDetails{ScanID: scanID, SourcePath: scan.SourcePath, SourceSHA256: scan.SourceSHA256,
		OutputDir: outputDir, ReportDir: reportDir, ReportPath: filepath.Join(reportDir, name)}
}

func writeCompositeReport(details compositeExportDetails, export any) error {
	data, err := json.MarshalIndent(export, "", "  ")
	if err != nil {
		return err
	}
	if err := os.MkdirAll(details.ReportDir, 0755); err != nil {
		return err
	}
	return os.WriteFile(details.ReportPath, data, 0644)
}

func compositeProgress(rep taskqueue.Reporter, message string) func(int64, int64) {
	last := 2
	return func(done, total int64) {
		percent := 2 + int(94*float64(done)/float64(total))
		if percent > last {
			rep.Report(float64(percent), message)
			last = percent
		}
	}
}
