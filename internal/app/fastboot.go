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

	wailsruntime "github.com/wailsapp/wails/v2/pkg/runtime"

	"omniforge/internal/core/apperr"
	"omniforge/internal/core/avb"
	"omniforge/internal/core/fastboot"
	"omniforge/internal/core/imgengine"
	"omniforge/internal/core/rommeta"
	"omniforge/internal/core/sysinfo"
	"omniforge/internal/core/taskqueue"
)

func (s *Service) PickFastbootArchive() Response[string] {
	ctx := s.wailsCtx()
	if ctx == nil {
		return errResp[string](s.logger, "fastboot", apperr.New(apperr.CodeInternalError, "桌面窗口尚未就绪。", ""))
	}
	file, err := wailsruntime.OpenFileDialog(ctx, wailsruntime.OpenDialogOptions{
		Title: "选择小米线刷包",
		Filters: []wailsruntime.FileFilter{
			{DisplayName: "小米线刷包", Pattern: "*.tgz;*.tar.gz"},
		},
	})
	if err != nil {
		return errResp[string](s.logger, "fastboot", apperr.Wrap(apperr.CodeInvalidPath, "无法选择线刷包。", "", err))
	}
	return okResp(file)
}

type fastbootRepackExport struct {
	fastboot.RepackResult
	PreviewID   string `json:"previewId"`
	ArchivePath string `json:"archivePath,omitempty"`
	PackageDir  string `json:"packageDir,omitempty"`
	OutputDir   string `json:"outputDir"`
	ReportDir   string `json:"reportDir"`
	ReportPath  string `json:"reportPath"`
}

func (s *Service) RepackFastboot(previewID string, replacements []fastboot.Replacement, outputRoot string, confirmed bool) Response[string] {
	return s.repackFastboot(previewID, replacements, outputRoot, confirmed, nil, false)
}

func (s *Service) RepackFastbootWithTrust(previewID string, replacements []fastboot.Replacement, outputRoot string, confirmed bool, selected *avb.TrustAnchor) Response[string] {
	return s.repackFastboot(previewID, replacements, outputRoot, confirmed, selected, false)
}

// RepackFastbootForceP1 exports a repacked fastboot archive even when P1 AVB baseline
// regressions exist (e.g., after choosing the --flags strategy), recording every skipped
// P1 check in both the JSON report and the application audit log (Spec Section 6).
func (s *Service) RepackFastbootForceP1(previewID string, replacements []fastboot.Replacement, outputRoot string, confirmed bool, selected *avb.TrustAnchor) Response[string] {
	return s.repackFastboot(previewID, replacements, outputRoot, confirmed, selected, true)
}

// ExportFastbootScriptPackage exports an unpacked fastboot script package directory
// (images/ + flash_all*.bat/.sh + updated checksum manifests) verified by independent
// readback (Spec Section 3.4, 5, 11.9).
func (s *Service) ExportFastbootScriptPackage(previewID string, replacements []fastboot.Replacement, outputRoot string, confirmed bool, selected *avb.TrustAnchor, forceP1 bool) Response[string] {
	s.workspaceMu.RLock()
	defer s.workspaceMu.RUnlock()
	task, _ := s.queue.Get(previewID)
	preview, ok := task.ResultData.(fastboot.Preview)
	if !ok || task.Status != taskqueue.StatusSucceeded {
		return errResp[string](s.logger, "fastboot", apperr.New(apperr.CodeInvalidPath, "请先预览线刷包。", previewID))
	}
	if !confirmed {
		return errResp[string](s.logger, "fastboot", apperr.New(apperr.CodePrecheckBlocked, "请确认本次导出未验证设备信任链及设备回滚值。", ""))
	}
	if len(replacements) == 0 {
		return errResp[string](s.logger, "fastboot", apperr.New(apperr.CodeInvalidPath, "请至少选择一个替换镜像。", ""))
	}
	if strings.TrimSpace(outputRoot) == "" {
		outputRoot = s.settingsMgr.Get().Paths.ProjectsDir
	}
	rules := s.fastbootFilesystemRules()
	selections := slices.Clone(replacements)
	anchor, err := loadAVBTrustAnchor(selected)
	if err != nil {
		return errResp[string](s.logger, "avb", err)
	}
	id, err := s.queue.Submit("fastboot_repack", "导出 fastboot 脚本包 · "+filepath.Base(preview.Source), func(ctx context.Context, rep taskqueue.Reporter) (any, error) {
		if err := os.MkdirAll(outputRoot, 0755); err != nil {
			return nil, err
		}
		root, err := canonicalDir(outputRoot)
		if err != nil {
			return nil, err
		}
		dir, err := createReadableDir(root, "线刷包脚本包", romWorkspaceLabel(preview.Source))
		if err != nil {
			return nil, err
		}
		stage := filepath.Join(dir, ".stage-script")
		packageDir := filepath.Join(dir, s.renderFastbootOutputStem(preview, "script"))
		var reportDir, reportPath string
		complete := false
		defer func() {
			if !complete {
				_ = os.RemoveAll(stage)
				_ = os.RemoveAll(packageDir)
				if reportDir != "" {
					_ = os.Remove(reportPath)
					_ = os.Remove(reportDir)
				}
				_ = os.Remove(dir)
			}
		}()
		result, err := fastboot.ExportScriptPackage(ctx, preview, selections, stage, anchor, fastboot.RepackOptions{
			Rules:   rules,
			ForceP1: forceP1,
		}, rep.Report)
		if err != nil {
			return nil, err
		}
		if result.AVB.ForcedP1Export && len(result.AVB.SkippedP1Checks) > 0 {
			skipped := make([]string, 0, len(result.AVB.SkippedP1Checks))
			for _, item := range result.AVB.SkippedP1Checks {
				skipped = append(skipped, fmt.Sprintf("%s(%s:%s->%s)", item.Member, item.Kind, item.Before, item.After))
			}
			s.logger.Warn("fastboot", apperr.CodePrecheckBlocked, "用户已确认跳过 P1 拦截项并强制导出 fastboot 脚本包",
				fmt.Sprintf("source=%s output=%s skippedCount=%d skipped=%s", preview.Source, packageDir, len(skipped), strings.Join(skipped, "; ")))
		}
		reports := filepath.Join(s.dataRoot, "fastboot-reports")
		if err := os.MkdirAll(reports, 0755); err != nil {
			return nil, err
		}
		reportDir, err = os.MkdirTemp(reports, "fastboot-")
		if err != nil {
			return nil, err
		}
		reportPath = filepath.Join(reportDir, "fastboot-script-report.json")
		export := fastbootRepackExport{
			RepackResult: result, PreviewID: previewID, PackageDir: packageDir, OutputDir: packageDir,
			ReportDir: reportDir, ReportPath: reportPath,
		}
		data, err := json.MarshalIndent(export, "", "  ")
		if err != nil {
			return nil, err
		}
		if err := os.WriteFile(reportPath, data, 0644); err != nil {
			return nil, apperr.Wrap(apperr.CodeStateSaveFailed, "无法保存 fastboot 脚本包校验报告。", reportPath, err)
		}
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if err := os.Rename(stage, packageDir); err != nil {
			return nil, err
		}
		if err := s.recordProjectOutput(dir); err != nil {
			return nil, err
		}
		complete = true
		s.logger.Info("fastboot", "fastboot 脚本包导出已通过回读校验",
			fmt.Sprintf("source=%s packageDir=%s files=%d scripts=%d", preview.Source, packageDir, result.VerifiedMembers, result.PreservedScripts))
		return export, nil
	})
	if err != nil {
		return errResp[string](s.logger, "fastboot", err)
	}
	return okResp(id)
}

func (s *Service) repackFastboot(previewID string, replacements []fastboot.Replacement, outputRoot string, confirmed bool, selected *avb.TrustAnchor, forceP1 bool) Response[string] {
	s.workspaceMu.RLock()
	defer s.workspaceMu.RUnlock()
	task, _ := s.queue.Get(previewID)
	preview, ok := task.ResultData.(fastboot.Preview)
	if !ok || task.Status != taskqueue.StatusSucceeded {
		return errResp[string](s.logger, "fastboot", apperr.New(apperr.CodeInvalidPath, "请先预览线刷包。", previewID))
	}
	if !confirmed {
		return errResp[string](s.logger, "fastboot", apperr.New(apperr.CodePrecheckBlocked, "请确认本次导出未验证设备信任链及设备回滚值。", ""))
	}
	if len(replacements) == 0 {
		return errResp[string](s.logger, "fastboot", apperr.New(apperr.CodeInvalidPath, "请至少选择一个替换镜像。", ""))
	}
	if strings.TrimSpace(outputRoot) == "" {
		outputRoot = s.settingsMgr.Get().Paths.ProjectsDir
	}
	compression := s.settingsMgr.GetEffective().CompressionLevel.Value
	rules := s.fastbootFilesystemRules()
	selections := slices.Clone(replacements)
	anchor, err := loadAVBTrustAnchor(selected)
	if err != nil {
		return errResp[string](s.logger, "avb", err)
	}
	id, err := s.queue.Submit("fastboot_repack", "线刷包回打包 · "+filepath.Base(preview.Source), func(ctx context.Context, rep taskqueue.Reporter) (any, error) {
		if err := os.MkdirAll(outputRoot, 0755); err != nil {
			return nil, err
		}
		root, err := canonicalDir(outputRoot)
		if err != nil {
			return nil, err
		}
		dir, err := createReadableDir(root, "线刷包回打包", romWorkspaceLabel(preview.Source))
		if err != nil {
			return nil, err
		}
		stage := filepath.Join(dir, ".repack.tmp")
		output := filepath.Join(dir, s.renderFastbootOutputStem(preview, "tgz")+".tgz")
		var reportDir, reportPath string
		complete := false
		defer func() {
			if !complete {
				_ = os.Remove(stage)
				_ = os.Remove(output)
				if reportDir != "" {
					_ = os.Remove(reportPath)
					_ = os.Remove(reportDir)
				}
				_ = os.Remove(dir)
			}
		}()
		result, err := fastboot.RepackWithOptions(ctx, preview, selections, stage, compression, anchor, fastboot.RepackOptions{
			Rules:   rules,
			ForceP1: forceP1,
		}, rep.Report)
		if err != nil {
			return nil, err
		}
		if result.AVB.ForcedP1Export && len(result.AVB.SkippedP1Checks) > 0 {
			skipped := make([]string, 0, len(result.AVB.SkippedP1Checks))
			for _, item := range result.AVB.SkippedP1Checks {
				skipped = append(skipped, fmt.Sprintf("%s(%s:%s->%s)", item.Member, item.Kind, item.Before, item.After))
			}
			s.logger.Warn("fastboot", apperr.CodePrecheckBlocked, "用户已确认跳过 P1 拦截项并强制导出线刷包",
				fmt.Sprintf("source=%s output=%s skippedCount=%d skipped=%s", preview.Source, output, len(skipped), strings.Join(skipped, "; ")))
		}
		reports := filepath.Join(s.dataRoot, "fastboot-reports")
		if err := os.MkdirAll(reports, 0755); err != nil {
			return nil, err
		}
		reportDir, err = os.MkdirTemp(reports, "fastboot-")
		if err != nil {
			return nil, err
		}
		reportPath = filepath.Join(reportDir, "fastboot-repack-report.json")
		export := fastbootRepackExport{
			RepackResult: result, PreviewID: previewID, ArchivePath: output, OutputDir: dir,
			ReportDir: reportDir, ReportPath: reportPath,
		}
		data, err := json.MarshalIndent(export, "", "  ")
		if err != nil {
			return nil, err
		}
		if err := os.WriteFile(reportPath, data, 0644); err != nil {
			return nil, apperr.Wrap(apperr.CodeStateSaveFailed, "无法保存线刷包校验报告。", reportPath, err)
		}
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if err := os.Rename(stage, output); err != nil {
			return nil, err
		}
		if err := s.recordProjectOutput(dir); err != nil {
			return nil, err
		}
		complete = true
		return export, nil
	})
	if err != nil {
		return errResp[string](s.logger, "fastboot", err)
	}
	return okResp(id)
}

func (s *Service) PreviewFastboot(source string) Response[string] {
	s.workspaceMu.RLock()
	defer s.workspaceMu.RUnlock()
	if strings.TrimSpace(source) == "" {
		return errResp[string](s.logger, "fastboot", apperr.New(apperr.CodeInvalidPath, "请选择小米线刷包。", ""))
	}
	return s.submitFastbootPreview(source, "")
}

func (s *Service) submitFastbootPreview(source, expectedSHA string) Response[string] {
	id, err := s.queue.Submit("fastboot_preview", "预览线刷包 · "+filepath.Base(source), func(ctx context.Context, rep taskqueue.Reporter) (any, error) {
		rep.Report(0, "正在读取线刷包目录和校验原包")
		preview, err := fastboot.InspectWithScratch(ctx, source, s.dataRoot, func(percent int) {
			rep.Report(float64(percent), "正在读取线刷包目录、AVB 元数据和原包指纹")
		})
		if err != nil {
			return nil, err
		}
		if expectedSHA != "" && preview.SHA256 != expectedSHA {
			return nil, apperr.New(apperr.CodeCorruptedInput, "工程的原线刷包指纹已变化，请使用导入时的原包。", source)
		}
		return preview, nil
	})
	if err != nil {
		return errResp[string](s.logger, "fastboot", err)
	}
	return okResp(id)
}

type fastbootExport struct {
	PreviewID  string         `json:"previewId"`
	Image      fastboot.Image `json:"image"`
	ImagePath  string         `json:"imagePath"`
	OutputDir  string         `json:"outputDir"`
	Filesystem string         `json:"filesystem,omitempty"`
}

func (s *Service) ExtractFastbootImage(previewID, member, outputRoot string) Response[string] {
	s.workspaceMu.RLock()
	defer s.workspaceMu.RUnlock()
	task, _ := s.queue.Get(previewID)
	preview, ok := task.ResultData.(fastboot.Preview)
	if !ok || task.Status != taskqueue.StatusSucceeded {
		return errResp[string](s.logger, "fastboot", apperr.New(apperr.CodeInvalidPath, "请先预览线刷包。", previewID))
	}
	var image fastboot.Image
	for _, candidate := range preview.Images {
		if candidate.Member == member {
			image = candidate
			break
		}
	}
	if image.Member == "" {
		return errResp[string](s.logger, "fastboot", apperr.New(apperr.CodeInvalidPath, "请选择预览中的镜像。", member))
	}
	if strings.TrimSpace(outputRoot) == "" {
		outputRoot = s.settingsMgr.Get().Paths.ProjectsDir
	}
	id, err := s.queue.Submit("fastboot_extract", "提取线刷包镜像 · "+image.Name, func(ctx context.Context, rep taskqueue.Reporter) (any, error) {
		if err := os.MkdirAll(outputRoot, 0755); err != nil {
			return nil, err
		}
		root, err := canonicalDir(outputRoot)
		if err != nil {
			return nil, err
		}
		disk, err := sysinfo.QueryDiskSpace(root)
		if err != nil {
			return nil, err
		}
		if uint64(image.Bytes) > disk.FreeBytes {
			return nil, apperr.New(apperr.CodeInsufficientSpace, "所选目录的可用空间不足，无法提取镜像。", root)
		}
		dir, err := createReadableDir(root, "线刷包导入", romWorkspaceLabel(preview.Source))
		if err != nil {
			return nil, err
		}
		output := filepath.Join(dir, image.Name)
		complete := false
		defer func() {
			if !complete {
				_ = os.Remove(output)
				_ = os.Remove(dir)
			}
		}()
		stage, err := os.CreateTemp(dir, ".extract-*.tmp")
		if err != nil {
			return nil, err
		}
		defer os.Remove(stage.Name())
		rep.Report(0, "正在流式提取镜像并核对原包")
		err = fastboot.Extract(ctx, preview, image, stage, func(percent int) {
			rep.Report(float64(percent), "正在流式提取镜像并核对原包")
		})
		closeErr := stage.Close()
		if err != nil {
			return nil, err
		}
		if closeErr != nil {
			return nil, closeErr
		}
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if err := os.Rename(stage.Name(), output); err != nil {
			return nil, err
		}
		if err := s.recordProjectOutput(dir); err != nil {
			return nil, err
		}
		result := fastbootExport{PreviewID: previewID, Image: image, ImagePath: output, OutputDir: dir}
		if !strings.EqualFold(image.Name, "super.img") {
			if summary, err := imgengine.InspectImage(output); err == nil {
				result.Filesystem = summary.Filesystem
			}
		}
		complete = true
		return result, nil
	})
	if err != nil {
		return errResp[string](s.logger, "fastboot", err)
	}
	return okResp(id)
}

func (s *Service) renderFastbootOutputStem(preview fastboot.Preview, format string) string {
	info := rommeta.Inspect(preview.Source)
	if preview.ROMInfo != nil {
		info = *preview.ROMInfo
	}
	tpl := s.settingsMgr.Get().Paths.OutputNameTemplate
	return rommeta.RenderOutputName(tpl, rommeta.OutputNameVars{
		Model:        info.ModelCode,
		Version:      info.Version,
		Region:       info.RegionCode,
		Format:       format,
		FallbackStem: filepath.Base(preview.Source),
	}, time.Now())
}
