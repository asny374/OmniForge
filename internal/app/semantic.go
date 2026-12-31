package app

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	wailsruntime "github.com/wailsapp/wails/v2/pkg/runtime"

	"omniforge/internal/core/apperr"
	"omniforge/internal/core/semantic"
	"omniforge/internal/core/taskqueue"
)

const semanticReportsDir = "semantic-reports"

// GAppsExport wraps a completed async GApps offline module or injection task.
type GAppsExport struct {
	Result    *semantic.GAppsApplyResult `json:"result"`
	OutputDir string                     `json:"outputDir"`
	ReportDir string                     `json:"reportDir"`
}

// PickSemanticFile opens a native file dialog tailored to bootanimation ZIP, font file, or GApps ZIP.
func (s *Service) PickSemanticFile(kind string) Response[string] {
	ctx := s.wailsCtx()
	if ctx == nil {
		return errResp[string](s.logger, "semantic", apperr.New(apperr.CodeInternalError, "桌面窗口尚未就绪。", "nil wailsCtx"))
	}
	var title string
	var filters []wailsruntime.FileFilter
	switch strings.ToLower(strings.TrimSpace(kind)) {
	case "bootanim":
		title = "选择待替换的开机动画 ZIP (bootanimation.zip)"
		filters = []wailsruntime.FileFilter{
			{DisplayName: "开机动画 ZIP (*.zip)", Pattern: "*.zip"},
			{DisplayName: "所有文件 (*.*)", Pattern: "*.*"},
		}
	case "font":
		title = "选择待替换的字体文件 (.ttf / .otf / .ttc)"
		filters = []wailsruntime.FileFilter{
			{DisplayName: "字体文件 (*.ttf;*.otf;*.ttc)", Pattern: "*.ttf;*.otf;*.ttc"},
			{DisplayName: "所有文件 (*.*)", Pattern: "*.*"},
		}
	case "image":
		title = "选择待替换的壁纸或图片文件 (.png / .jpg)"
		filters = []wailsruntime.FileFilter{
			{DisplayName: "图片文件 (*.png;*.jpg;*.jpeg)", Pattern: "*.png;*.jpg;*.jpeg"},
			{DisplayName: "所有文件 (*.*)", Pattern: "*.*"},
		}
	case "gapps":
		title = "选择离线 GApps ZIP 压缩包"
		filters = []wailsruntime.FileFilter{
			{DisplayName: "GApps 离线包 (*.zip)", Pattern: "*.zip"},
			{DisplayName: "所有文件 (*.*)", Pattern: "*.*"},
		}
	default:
		title = "选择语义编辑资源文件"
		filters = []wailsruntime.FileFilter{{DisplayName: "所有文件 (*.*)", Pattern: "*.*"}}
	}
	picked, err := wailsruntime.OpenFileDialog(ctx, wailsruntime.OpenDialogOptions{
		Title:   title,
		Filters: filters,
	})
	if err != nil {
		return errResp[string](s.logger, "semantic", apperr.Wrap(apperr.CodeInvalidPath, "打开文件选择器失败。", kind, err))
	}
	return okResp(picked)
}

// ScanWorkTreeResources scans an unpacked partition worktree for boot animations, wallpapers/images
// (with real thumbnails), fonts, and ART Odex/VDex artifacts.
func (s *Service) ScanWorkTreeResources(workTree string) Response[semantic.WorkTreeResourceScan] {
	if strings.TrimSpace(workTree) == "" {
		return errResp[semantic.WorkTreeResourceScan](s.logger, "semantic", apperr.New(apperr.CodeInvalidPath, "请先选择已解包的分区工程目录。", ""))
	}
	res, err := semantic.ScanWorkTreeResources(workTree)
	if err != nil {
		return errResp[semantic.WorkTreeResourceScan](s.logger, "semantic", err)
	}
	return okResp(*res)
}

// ReplaceWorkTreeBootAnimation validates & replaces a bootanimation.zip inside workTree (optionally repacking STORE-only).
func (s *Service) ReplaceWorkTreeBootAnimation(workTree, targetRelPath, replacementZipPath string, enforceStore bool) Response[semantic.ReplaceResult] {
	if strings.TrimSpace(workTree) == "" {
		return errResp[semantic.ReplaceResult](s.logger, "semantic", apperr.New(apperr.CodeInvalidPath, "请先选择已解包的分区工程目录。", ""))
	}
	s.workspaceMu.RLock()
	defer s.workspaceMu.RUnlock()
	canonTree, err := canonicalDir(workTree)
	if err != nil {
		return errResp[semantic.ReplaceResult](s.logger, "semantic", err)
	}
	unlock, writeErr := s.lockProjectForWrite(canonTree)
	if writeErr != nil {
		return errResp[semantic.ReplaceResult](s.logger, "project", writeErr)
	}
	defer unlock()
	res, err := semantic.ReplaceBootAnimation(canonTree, targetRelPath, replacementZipPath, enforceStore)
	if err != nil {
		return errResp[semantic.ReplaceResult](s.logger, "semantic", err)
	}
	s.archiveSemanticReport("开机动画替换-", res)
	s.logger.Info("semantic", fmt.Sprintf("已替换开机动画 %s（STORE重压=%t）", res.TargetRelPath, res.RepackedStore), fmt.Sprintf("workTree=%s newSha=%s", res.WorkTree, res.NewSHA256))
	return okResp(*res)
}

// ReplaceWorkTreeFont validates & replaces a TTF/OTF/TTC font inside workTree.
func (s *Service) ReplaceWorkTreeFont(workTree, targetRelPath, replacementFontPath string) Response[semantic.ReplaceResult] {
	if strings.TrimSpace(workTree) == "" {
		return errResp[semantic.ReplaceResult](s.logger, "semantic", apperr.New(apperr.CodeInvalidPath, "请先选择已解包的分区工程目录。", ""))
	}
	s.workspaceMu.RLock()
	defer s.workspaceMu.RUnlock()
	canonTree, err := canonicalDir(workTree)
	if err != nil {
		return errResp[semantic.ReplaceResult](s.logger, "semantic", err)
	}
	unlock, writeErr := s.lockProjectForWrite(canonTree)
	if writeErr != nil {
		return errResp[semantic.ReplaceResult](s.logger, "project", writeErr)
	}
	defer unlock()
	res, err := semantic.ReplaceFont(canonTree, targetRelPath, replacementFontPath)
	if err != nil {
		return errResp[semantic.ReplaceResult](s.logger, "semantic", err)
	}
	s.archiveSemanticReport("字体替换-", res)
	s.logger.Info("semantic", fmt.Sprintf("已替换字体 %s (%s)", res.TargetRelPath, res.FontFormat), fmt.Sprintf("workTree=%s newSha=%s", res.WorkTree, res.NewSHA256))
	return okResp(*res)
}

// ReplaceWorkTreeImage validates & replaces a PNG/JPEG wallpaper or image asset inside workTree.
func (s *Service) ReplaceWorkTreeImage(workTree, targetRelPath, replacementImgPath string) Response[semantic.ReplaceResult] {
	if strings.TrimSpace(workTree) == "" {
		return errResp[semantic.ReplaceResult](s.logger, "semantic", apperr.New(apperr.CodeInvalidPath, "请先选择已解包的分区工程目录。", ""))
	}
	s.workspaceMu.RLock()
	defer s.workspaceMu.RUnlock()
	canonTree, err := canonicalDir(workTree)
	if err != nil {
		return errResp[semantic.ReplaceResult](s.logger, "semantic", err)
	}
	unlock, writeErr := s.lockProjectForWrite(canonTree)
	if writeErr != nil {
		return errResp[semantic.ReplaceResult](s.logger, "project", writeErr)
	}
	defer unlock()
	res, err := semantic.ReplaceImage(canonTree, targetRelPath, replacementImgPath)
	if err != nil {
		return errResp[semantic.ReplaceResult](s.logger, "semantic", err)
	}
	s.archiveSemanticReport("图片替换-", res)
	s.logger.Info("semantic", fmt.Sprintf("已替换图片资源 %s (%s)", res.TargetRelPath, res.FontFormat), fmt.Sprintf("workTree=%s newSha=%s", res.WorkTree, res.NewSHA256))
	return okResp(*res)
}

// InspectGAppsPackage inspects an offline GApps ZIP strictly read-only.
func (s *Service) InspectGAppsPackage(zipPath string) Response[semantic.GAppsInspectResult] {
	res, err := semantic.InspectGAppsArchive(zipPath)
	if err != nil {
		return errResp[semantic.GAppsInspectResult](s.logger, "semantic", err)
	}
	return okResp(*res)
}

// ApplyGAppsPackage asynchronously builds a lossless GApps Systemless module ZIP (`mode="module"`)
// or injects offline GApps files into an unpacked worktree (`mode="inject"`).
func (s *Service) ApplyGAppsPackage(workTree, zipPath, mode, outputRoot string) Response[string] {
	s.workspaceMu.RLock()
	defer s.workspaceMu.RUnlock()
	mode = strings.ToLower(strings.TrimSpace(mode))
	if mode != "module" && mode != "inject" {
		return errResp[string](s.logger, "semantic", apperr.New(apperr.CodeInvalidPath, "GApps 落盘方式仅支持 module 或 inject。", mode))
	}
	if strings.TrimSpace(zipPath) == "" {
		return errResp[string](s.logger, "semantic", apperr.New(apperr.CodeInvalidPath, "请先选择离线 GApps ZIP 文件。", ""))
	}
	var canonTree string
	if mode == "inject" {
		if strings.TrimSpace(workTree) == "" {
			return errResp[string](s.logger, "semantic", apperr.New(apperr.CodeInvalidPath, "写入工作树模式需要先选择已解包分区目录。", ""))
		}
		var cErr error
		canonTree, cErr = canonicalDir(workTree)
		if cErr != nil {
			return errResp[string](s.logger, "semantic", cErr)
		}
	}

	outRoot := strings.TrimSpace(outputRoot)
	if outRoot == "" {
		outRoot = s.settingsMgr.Get().Paths.ProjectsDir
	}

	taskID, err := s.queue.Submit("semantic_gapps", fmt.Sprintf("GApps 离线处理 (%s · %s)", mode, filepath.Base(zipPath)), func(ctx context.Context, rep taskqueue.Reporter) (any, error) {
		rep.Report(15, "正在校验离线 GApps ZIP 条目")
		var outDir string
		targetWorkTree := workTree
		if mode == "module" {
			if err := os.MkdirAll(outRoot, 0o755); err != nil {
				return nil, apperr.Wrap(apperr.CodeImageRepackFailed, "无法创建 GApps 模块父目录。", outRoot, err)
			}
			canonRoot, cErr := canonicalDir(outRoot)
			if cErr != nil {
				return nil, cErr
			}
			var mErr error
			outDir, mErr = createReadableDir(canonRoot, "GApps模块", inferPartitionLabelFromSource(zipPath))
			if mErr != nil {
				return nil, apperr.Wrap(apperr.CodeImageRepackFailed, "无法创建 GApps 模块受管目录。", canonRoot, mErr)
			}
		} else {
			unlock, lErr := s.lockProjectContext(ctx, canonTree)
			if lErr != nil {
				return nil, lErr
			}
			defer unlock()
			outDir = canonTree
			targetWorkTree = canonTree
		}

		rep.Report(45, "正在应用离线 GApps 载荷")
		res, err := semantic.ApplyGApps(ctx, targetWorkTree, zipPath, mode, outDir)
		if err != nil {
			if mode == "module" {
				_ = os.RemoveAll(outDir)
			}
			return nil, err
		}
		if mode == "module" {
			if rErr := s.recordProjectOutput(outDir); rErr != nil {
				s.logger.Warn("semantic", apperr.CodeStateSaveFailed, "登记 GApps 模块输出目录失败", rErr.Error())
			}
		}
		reportDir := s.archiveSemanticReport("GApps-", res)
		s.logger.Info("semantic", fmt.Sprintf("离线 GApps 处理完成 (%s · %d 文件)", mode, res.FilesApplied),
			fmt.Sprintf("zip=%s\nmode=%s\ntarget=%s\nreportDir=%s\nfilesApplied=%d", zipPath, mode, res.TargetPath, reportDir, res.FilesApplied))
		rep.Report(100, fmt.Sprintf("GApps 处理完成（共 %d 个文件）", res.FilesApplied))
		return GAppsExport{
			Result:    res,
			OutputDir: outDir,
			ReportDir: reportDir,
		}, nil
	})
	if err != nil {
		return errResp[string](s.logger, "semantic", err)
	}
	return okResp(taskID)
}

// StripRedundantOdex safely removes selected redundant Odex/VDex files whose paired APK/JAR verifiedly contains classes.dex.
func (s *Service) StripRedundantOdex(workTree string, relPaths []string) Response[semantic.OdexStripResult] {
	if strings.TrimSpace(workTree) == "" {
		return errResp[semantic.OdexStripResult](s.logger, "semantic", apperr.New(apperr.CodeInvalidPath, "请先选择已解包的分区工程目录。", ""))
	}
	if len(relPaths) == 0 {
		return errResp[semantic.OdexStripResult](s.logger, "semantic", apperr.New(apperr.CodeInvalidPath, "请先勾选至少一项待清理的 Odex/VDex 文件。", ""))
	}
	s.workspaceMu.RLock()
	defer s.workspaceMu.RUnlock()
	canonTree, err := canonicalDir(workTree)
	if err != nil {
		return errResp[semantic.OdexStripResult](s.logger, "semantic", err)
	}
	unlock, writeErr := s.lockProjectForWrite(canonTree)
	if writeErr != nil {
		return errResp[semantic.OdexStripResult](s.logger, "project", writeErr)
	}
	defer unlock()
	res, err := semantic.StripRedundantOdex(canonTree, relPaths)
	if err != nil {
		return errResp[semantic.OdexStripResult](s.logger, "semantic", err)
	}
	s.archiveSemanticReport("Odex清理-", res)
	s.logger.Info("semantic", fmt.Sprintf("已安全清理 %d 项冗余 Odex/VDex（释放 %d 字节）", len(res.RemovedPaths), res.FreedBytes), res.WorkTree)
	return okResp(*res)
}

func (s *Service) archiveSemanticReport(prefix string, payload any) string {
	root := filepath.Join(s.dataRoot, semanticReportsDir)
	_ = os.MkdirAll(root, 0o755)
	dir, err := os.MkdirTemp(root, prefix)
	if err != nil {
		return root
	}
	if raw, jErr := json.MarshalIndent(payload, "", "  "); jErr == nil {
		_ = os.WriteFile(filepath.Join(dir, "semantic-report.json"), raw, 0o644)
	}
	return dir
}
