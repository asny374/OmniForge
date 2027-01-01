package app

import (
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	wailsruntime "github.com/wailsapp/wails/v2/pkg/runtime"

	"omniforge/internal/core/apperr"
	"omniforge/internal/core/fastboot"
	"omniforge/internal/core/porting"
	"omniforge/internal/core/sysinfo"
	"omniforge/internal/core/taskqueue"
)

// PickPortingInputFile opens a native file chooser tailored to a porting input card kind.
func (s *Service) PickPortingInputFile(kind string) Response[string] {
	ctx := s.wailsCtx()
	if ctx == nil {
		return errResp[string](s.logger, "porting", apperr.New(apperr.CodeInternalError, "桌面窗口上下文尚未就绪。", ""))
	}
	title := "选择固件包或镜像文件"
	filters := []wailsruntime.FileFilter{
		{DisplayName: "固件与镜像 (*.tgz;*.tar.gz;*.zip;*.bin;*.img)", Pattern: "*.tgz;*.tar.gz;*.zip;*.bin;*.img"},
		{DisplayName: "全部文件", Pattern: "*.*"},
	}
	switch strings.ToLower(strings.TrimSpace(kind)) {
	case "gsi":
		title = "选择 GSI system.img 镜像"
		filters = []wailsruntime.FileFilter{
			{DisplayName: "GSI 镜像 (*.img;*.raw)", Pattern: "*.img;*.raw"},
			{DisplayName: "全部文件", Pattern: "*.*"},
		}
	case "external":
		title = "选择外部补丁/Overlay/配置文件"
		filters = []wailsruntime.FileFilter{
			{DisplayName: "补丁与配置文件 (*.zip;*.img;*.prop;*.xml;*.conf;*.apk;*.so)", Pattern: "*.zip;*.img;*.prop;*.xml;*.conf;*.apk;*.so"},
			{DisplayName: "全部文件", Pattern: "*.*"},
		}
	}
	chosen, err := wailsruntime.OpenFileDialog(ctx, wailsruntime.OpenDialogOptions{
		Title:   title,
		Filters: filters,
	})
	if err != nil {
		return errResp[string](s.logger, "porting", apperr.Wrap(apperr.CodeInvalidPath, "打开文件选择对话框失败。", "", err))
	}
	return okResp(strings.TrimSpace(chosen))
}

// InspectPortingInput inspects a donor/base/GSI/project file or folder read-only for the Kanban board.
func (s *Service) InspectPortingInput(sourcePath, role string) Response[porting.InputInspection] {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	insp, err := porting.InspectInputSource(ctx, sourcePath, role)
	if err != nil {
		return errResp[porting.InputInspection](s.logger, "porting", err)
	}
	s.logger.Info("porting", fmt.Sprintf("已探测移植输入（%s）：%s（%d 个分区）", role, insp.PackageName, insp.PartitionCount), insp.SourcePath)
	return okResp(insp)
}

// UnpackPortingInput routes a firmware package or image to OmniForge's existing unpack pipelines
// (fastboot / payload / sdat / super / single partition) and returns the submitted task ID.
func (s *Service) UnpackPortingInput(sourcePath, role string) Response[string] {
	return s.UnpackPortingInputAllowIncremental(sourcePath, role, false)
}

// UnpackPortingInputAllowIncremental routes a porting input package to its unpack pipeline,
// optionally continuing when the user explicitly confirms an incremental/delta payload.bin.
func (s *Service) UnpackPortingInputAllowIncremental(sourcePath, role string, allowIncremental bool) Response[string] {
	cleaned := strings.TrimSpace(sourcePath)
	if cleaned == "" {
		return errResp[string](s.logger, "porting", apperr.New(apperr.CodeInvalidPath, "请先选择要解包的固件包或镜像。", ""))
	}
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()
	insp, err := porting.InspectInputSource(ctx, cleaned, role)
	if err != nil {
		return errResp[string](s.logger, "porting", err)
	}
	outRoot := s.settingsMgr.Get().Paths.ProjectsDir

	switch insp.Kind {
	case "directory":
		return okResp("")
	case "payload_bin", "payload_zip":
		return s.ExtractAndUnpackPayloadAllowIncremental(cleaned, nil, outRoot, "", true, allowIncremental)
	case "sdat_zip":
		var parts []string
		for _, p := range insp.Partitions {
			if p.Filesystem == "sdat" {
				parts = append(parts, p.Name)
			}
		}
		if len(parts) == 0 {
			for _, p := range insp.Partitions {
				parts = append(parts, p.Name)
			}
		}
		return s.RunSdatZipBatch(cleaned, parts, "", true, outRoot)
	case "super_img", "partition_img":
		return s.SmartUnpackImages([]string{cleaned}, true, outRoot)
	case "fastboot_tgz", "fastboot_zip":
		return s.unpackFastbootArchiveDirect(cleaned, outRoot)
	default:
		return errResp[string](s.logger, "porting", apperr.New(apperr.CodeUnsupportedFormat, fmt.Sprintf("当前输入文件类型（%s）不支持自动解包，可直接作为外部文件使用。", filepath.Base(cleaned)), cleaned))
	}
}

// unpackFastbootArchiveDirect extracts unpackable images from a fastboot archive (tgz/zip)
// and runs smart penetrating unpack into outRoot in one background task (so the porting
// input card "解包建工程" actually unpacks files on disk rather than only previewing).
func (s *Service) unpackFastbootArchiveDirect(archivePath, outputRoot string) Response[string] {
	s.workspaceMu.RLock()
	defer s.workspaceMu.RUnlock()
	title := fmt.Sprintf("移植线刷包解包 · %s", filepath.Base(archivePath))
	id, err := s.queue.Submit("smart_unpack", title, func(ctx context.Context, rep taskqueue.Reporter) (any, error) {
		rep.Report(2, "正在扫描线刷包镜像列表…")
		preview, err := fastboot.Inspect(ctx, archivePath, func(p int) {
			rep.Report(2+float64(p)*0.18, "正在扫描线刷包镜像列表…")
		})
		if err != nil {
			return nil, err
		}
		var selected []fastboot.Image
		for _, img := range preview.Images {
			if isSmartUnpackableFastbootMember(img) && img.Bytes > 0 && validFastbootProjectImageName(img) {
				selected = append(selected, img)
			}
		}
		if len(selected) == 0 {
			for _, img := range preview.Images {
				if img.Bytes > 0 && validFastbootProjectImageName(img) {
					selected = append(selected, img)
				}
			}
		}
		if len(selected) == 0 {
			return nil, apperr.New(apperr.CodeFileNotFound, "线刷包中未找到可提取的有效镜像。", archivePath)
		}
		if err := os.MkdirAll(outputRoot, 0o755); err != nil {
			return nil, apperr.Wrap(apperr.CodeInvalidPath, "无法创建线刷包解包输出根目录。", outputRoot, err)
		}
		canonRoot, err := canonicalDir(outputRoot)
		if err != nil {
			return nil, err
		}
		outDir, err := createReadableDir(canonRoot, "线刷包解包", inferPartitionLabelFromSource(archivePath))
		if err != nil {
			return nil, err
		}
		complete := false
		defer func() {
			if !complete {
				_ = os.RemoveAll(outDir)
				s.removeProjectOutputRecord(outDir)
			}
		}()
		extractDir := filepath.Join(outDir, wsDirRawImages)
		if err := os.MkdirAll(extractDir, 0o755); err != nil {
			return nil, err
		}
		_ = s.recordProjectOutput(outDir)

		extractedPaths := make([]string, 0, len(selected))
		exErr := fastboot.ExtractSelection(ctx, preview, selected, func(p int) {
			rep.Report(20+float64(p)*0.30, "正在提取线刷包镜像…")
		}, func(img fastboot.Image, r io.Reader) error {
			outFile, dst, _, fErr := sysinfo.ReserveUniqueFile(filepath.Join(extractDir, img.Name), 0o644)
			if fErr != nil {
				return fErr
			}
			_, cpErr := io.Copy(outFile, r)
			clErr := outFile.Close()
			if cpErr != nil {
				_ = os.Remove(dst)
				return cpErr
			}
			if clErr != nil {
				_ = os.Remove(dst)
				return clErr
			}
			extractedPaths = append(extractedPaths, dst)
			return nil
		})
		if exErr != nil {
			return nil, exErr
		}
		res, uErr := s.smartUnpackFileList(ctx, rep, "fastboot_archive", filepath.Base(archivePath), outDir, extractedPaths, true, canonRoot, 50, 50)
		if uErr != nil {
			return nil, uErr
		}
		complete = true
		return res, nil
	})
	if err != nil {
		return errResp[string](s.logger, "porting", err)
	}
	return okResp(id)
}

// AnalyzePortingPartitions compares donor, base, and optional GSI inputs to produce a dual-column
// partition decision plan and live super capacity budget.
func (s *Service) AnalyzePortingPartitions(donorPath, basePath, gsiPath, portType string) Response[porting.PartitionDecisionPlan] {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	var donorPtr, basePtr, gsiPtr *porting.InputInspection
	if p := strings.TrimSpace(donorPath); p != "" {
		insp, err := porting.InspectInputSource(ctx, p, "donor")
		if err != nil {
			return errResp[porting.PartitionDecisionPlan](s.logger, "porting", err)
		}
		donorPtr = &insp
	}
	if p := strings.TrimSpace(basePath); p != "" {
		insp, err := porting.InspectInputSource(ctx, p, "base")
		if err != nil {
			return errResp[porting.PartitionDecisionPlan](s.logger, "porting", err)
		}
		basePtr = &insp
	}
	if p := strings.TrimSpace(gsiPath); p != "" {
		insp, err := porting.InspectInputSource(ctx, p, "gsi")
		if err != nil {
			return errResp[porting.PartitionDecisionPlan](s.logger, "porting", err)
		}
		gsiPtr = &insp
	}
	plan := porting.BuildPartitionDecisionPlan(donorPtr, basePtr, gsiPtr, porting.PortType(portType))
	s.logger.Info("porting", fmt.Sprintf("分区取舍分析完成：%d 个分区（super 占用 %d / %d B）", len(plan.Rows), plan.SuperUsedBytes, plan.SuperBudgetBytes), "")
	return okResp(plan)
}

// AnalyzePortingProps scans donor and base worktrees to compute grouped .prop conflicts and defaults.
func (s *Service) AnalyzePortingProps(donorRoot, baseRoot string) Response[porting.PropMergeReport] {
	if strings.TrimSpace(donorRoot) == "" && strings.TrimSpace(baseRoot) == "" {
		return errResp[porting.PropMergeReport](s.logger, "porting", apperr.New(apperr.CodeInvalidPath, "请先指定供体或目标已解包工程目录。", ""))
	}
	rep, err := porting.CompareProps(donorRoot, baseRoot)
	if err != nil {
		return errResp[porting.PropMergeReport](s.logger, "porting", err)
	}
	s.logger.Info("porting", fmt.Sprintf("Prop 冲突分析完成：%d 个文件组，%d 个冲突键", len(rep.Groups), rep.ConflictCount), "")
	return okResp(rep)
}

// AnalyzePortingFeatures scans donor and base worktrees for XML feature/permission/sysconfig diffs.
func (s *Service) AnalyzePortingFeatures(donorRoot, baseRoot string) Response[porting.FeatureDiffReport] {
	if strings.TrimSpace(donorRoot) == "" && strings.TrimSpace(baseRoot) == "" {
		return errResp[porting.FeatureDiffReport](s.logger, "porting", apperr.New(apperr.CodeInvalidPath, "请先指定供体或目标已解包工程目录。", ""))
	}
	rep, err := porting.CompareFeatures(donorRoot, baseRoot)
	if err != nil {
		return errResp[porting.FeatureDiffReport](s.logger, "porting", err)
	}
	s.logger.Info("porting", fmt.Sprintf("特性差异分析完成：%d 项差异（%d 项冲突）", rep.TotalItems, rep.ConflictCount), "")
	return okResp(rep)
}
