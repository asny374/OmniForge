package app

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"

	wailsruntime "github.com/wailsapp/wails/v2/pkg/runtime"

	"omniforge/internal/core/apperr"
	"omniforge/internal/core/debloat"
	"omniforge/internal/core/fsctx"
	"omniforge/internal/core/taskqueue"
)

const (
	debloatReportsDir = "debloat-reports"
	debloatPresetsDir = "debloat-presets"
)

// DebloatChecklistExport summarizes an exported YAML/JSON debloat checklist.
type DebloatChecklistExport struct {
	debloat.ChecklistDocument
	ReportDir string `json:"reportDir"`
	YAMLPath  string `json:"yamlPath"`
	JSONPath  string `json:"jsonPath"`
}

// DebloatModuleExport summarizes a built Systemless Debloat Module ZIP.
type DebloatModuleExport struct {
	debloat.ModuleResult
	OutputDir  string `json:"outputDir"`
	ReportDir  string `json:"reportDir"`
	ReportPath string `json:"reportPath"`
}

// DebloatRemoveExport summarizes an executed in-place worktree debloat removal.
type DebloatRemoveExport struct {
	debloat.RemoveResult
	ReportDir  string `json:"reportDir"`
	ReportPath string `json:"reportPath"`
}

// ScanDebloatApps scans an unpacked partition directory read-only and lists all
// discovered preinstalled Android apps with APK package names, sizes, and risk hints.
func (s *Service) ScanDebloatApps(workTree string) Response[string] {
	s.workspaceMu.RLock()
	defer s.workspaceMu.RUnlock()
	if strings.TrimSpace(workTree) == "" {
		return errResp[string](s.logger, "debloat", apperr.New(apperr.CodeInvalidPath, "请选择已解包的分区目录进行预装应用扫描。", ""))
	}
	cleanTree := filepath.Clean(workTree)
	partition := s.inferWorkTreePartition(cleanTree)
	id, err := s.queue.Submit("debloat_scan", "扫描预装应用 · "+filepath.Base(cleanTree), func(ctx context.Context, rep taskqueue.Reporter) (any, error) {
		rep.Report(15, "正在只读扫描应用目录并解析 APK 清单")
		result, err := debloat.ScanWorkTree(ctx, cleanTree, partition)
		if err != nil {
			return nil, err
		}
		rep.Report(100, fmt.Sprintf("扫描完成，共发现 %d 个预装应用", result.TotalApps))
		s.logger.Info("debloat", "预装应用只读扫描完成",
			fmt.Sprintf("workTree=%s partition=%s apps=%d totalBytes=%d", result.WorkTree, result.Partition, result.TotalApps, result.TotalBytes))
		return result, nil
	})
	if err != nil {
		return errResp[string](s.logger, "debloat", err)
	}
	return okResp(id)
}

// ExportDebloatChecklist writes the selected debloat checklist as human-readable YAML and JSON.
func (s *Service) ExportDebloatChecklist(workTree, mode string, relPaths []string) Response[DebloatChecklistExport] {
	s.workspaceMu.RLock()
	defer s.workspaceMu.RUnlock()
	trimmedTree := strings.TrimSpace(workTree)
	if trimmedTree == "" {
		return errResp[DebloatChecklistExport](s.logger, "debloat", apperr.New(apperr.CodeInvalidPath, "请先选择已解包的分区工作树目录。", ""))
	}
	cleanTree := filepath.Clean(trimmedTree)
	partition := s.inferWorkTreePartition(cleanTree)
	scan, selected, err := debloat.SelectApps(context.Background(), cleanTree, partition, relPaths)
	if err != nil {
		return errResp[DebloatChecklistExport](s.logger, "debloat", err)
	}
	doc, err := debloat.BuildChecklist(scan, selected, mode)
	if err != nil {
		return errResp[DebloatChecklistExport](s.logger, "debloat", err)
	}
	yamlBytes, err := debloat.RenderChecklistYAML(doc)
	if err != nil {
		return errResp[DebloatChecklistExport](s.logger, "debloat", err)
	}
	jsonBytes, err := json.MarshalIndent(doc, "", "  ")
	if err != nil {
		return errResp[DebloatChecklistExport](s.logger, "debloat", err)
	}
	reportsRoot := filepath.Join(s.dataRoot, debloatReportsDir)
	if err := os.MkdirAll(reportsRoot, 0755); err != nil {
		return errResp[DebloatChecklistExport](s.logger, "debloat", apperr.Wrap(apperr.CodeStateSaveFailed, "无法创建精简清单目录。", reportsRoot, err))
	}
	reportDir, err := os.MkdirTemp(reportsRoot, "清单-")
	if err != nil {
		return errResp[DebloatChecklistExport](s.logger, "debloat", apperr.Wrap(apperr.CodeStateSaveFailed, "无法创建精简清单输出目录。", reportsRoot, err))
	}
	yamlPath := filepath.Join(reportDir, "debloat-checklist.yaml")
	jsonPath := filepath.Join(reportDir, "debloat-checklist.json")
	if err := os.WriteFile(yamlPath, yamlBytes, 0644); err != nil {
		_ = os.RemoveAll(reportDir)
		return errResp[DebloatChecklistExport](s.logger, "debloat", apperr.Wrap(apperr.CodeStateSaveFailed, "无法写入 YAML 精简清单。", yamlPath, err))
	}
	if err := os.WriteFile(jsonPath, jsonBytes, 0644); err != nil {
		_ = os.RemoveAll(reportDir)
		return errResp[DebloatChecklistExport](s.logger, "debloat", apperr.Wrap(apperr.CodeStateSaveFailed, "无法写入 JSON 精简清单。", jsonPath, err))
	}
	s.logger.Info("debloat", "已导出预装应用精简清单",
		fmt.Sprintf("mode=%s apps=%d totalBytes=%d dir=%s", doc.Mode, doc.TotalApps, doc.TotalBytes, reportDir))
	return okResp(DebloatChecklistExport{
		ChecklistDocument: doc,
		ReportDir:         reportDir,
		YAMLPath:          yamlPath,
		JSONPath:          jsonPath,
	})
}

// BuildDebloatModule generates a verified Systemless Magisk/KernelSU/APatch module ZIP
// without modifying the source unpacked worktree (mode: "module").
func (s *Service) BuildDebloatModule(workTree string, relPaths []string, outputRoot string) Response[string] {
	s.workspaceMu.RLock()
	defer s.workspaceMu.RUnlock()
	if strings.TrimSpace(workTree) == "" || len(relPaths) == 0 {
		return errResp[string](s.logger, "debloat", apperr.New(apperr.CodeInvalidPath, "请先扫描分区并勾选至少一个预装应用。", ""))
	}
	cleanTree := filepath.Clean(workTree)
	partition := s.inferWorkTreePartition(cleanTree)
	if strings.TrimSpace(outputRoot) == "" {
		outputRoot = s.settingsMgr.Get().Paths.ProjectsDir
	}
	targets := slices.Clone(relPaths)
	id, err := s.queue.Submit("debloat_module", "生成精简模块 ZIP · "+filepath.Base(cleanTree), func(ctx context.Context, rep taskqueue.Reporter) (any, error) {
		rep.Report(15, "正在核对勾选的预装应用目录")
		scan, selected, err := debloat.SelectApps(ctx, cleanTree, partition, targets)
		if err != nil {
			return nil, err
		}
		if err := os.MkdirAll(outputRoot, 0755); err != nil {
			return nil, err
		}
		root, err := canonicalDir(outputRoot)
		if err != nil {
			return nil, err
		}
		outLabel := partition
		if strings.TrimSpace(outLabel) == "" {
			outLabel = filepath.Base(cleanTree)
		}
		outDir, err := createReadableDir(root, "精简模块", outLabel)
		if err != nil {
			return nil, err
		}
		zipPath := filepath.Join(outDir, "omniforge-debloat-module.zip")
		var reportDir, reportPath string
		complete := false
		defer func() {
			if !complete {
				_ = os.RemoveAll(outDir)
				if reportDir != "" {
					_ = os.RemoveAll(reportDir)
				}
			}
		}()

		rep.Report(55, "正在打包并回读校验 Systemless 精简模块 ZIP")
		res, err := debloat.BuildModuleZIP(ctx, scan, selected, zipPath)
		if err != nil {
			return nil, err
		}
		reportsRoot := filepath.Join(s.dataRoot, debloatReportsDir)
		if err := os.MkdirAll(reportsRoot, 0755); err != nil {
			return nil, err
		}
		reportDir, err = os.MkdirTemp(reportsRoot, "模块-")
		if err != nil {
			return nil, err
		}
		reportPath = filepath.Join(reportDir, "debloat-module-report.json")
		export := DebloatModuleExport{
			ModuleResult: res,
			OutputDir:    outDir,
			ReportDir:    reportDir,
			ReportPath:   reportPath,
		}
		data, err := json.MarshalIndent(export, "", "  ")
		if err != nil {
			return nil, err
		}
		if err := os.WriteFile(reportPath, data, 0644); err != nil {
			return nil, apperr.Wrap(apperr.CodeStateSaveFailed, "无法保存精简模块校验报告。", reportPath, err)
		}
		if err := s.recordProjectOutput(outDir); err != nil {
			return nil, err
		}
		complete = true
		rep.Report(100, "精简模块 ZIP 生成并通过回读校验")
		s.logger.Info("debloat", "已生成 Systemless 精简模块 ZIP",
			fmt.Sprintf("zip=%s sha256=%s apps=%d", zipPath, res.ZipSHA256, len(res.Apps)))
		return export, nil
	})
	if err != nil {
		return errResp[string](s.logger, "debloat", err)
	}
	return okResp(id)
}

// ApplyDebloatRemove deletes selected preinstalled app directories directly from the
// unpacked worktree after explicit user confirmation (mode: "remove").
func (s *Service) ApplyDebloatRemove(workTree string, relPaths []string, confirmed bool) Response[string] {
	s.workspaceMu.RLock()
	defer s.workspaceMu.RUnlock()
	if !confirmed {
		return errResp[string](s.logger, "debloat", apperr.New(apperr.CodeBlocked, "删除本体前请勾选二次确认（该操作将直接移出解包工作树中的应用目录）。", ""))
	}
	if strings.TrimSpace(workTree) == "" || len(relPaths) == 0 {
		return errResp[string](s.logger, "debloat", apperr.New(apperr.CodeInvalidPath, "请先扫描分区并勾选至少一个要删除的预装应用。", ""))
	}
	cleanTree, err := canonicalDir(workTree)
	if err != nil {
		return errResp[string](s.logger, "debloat", err)
	}
	partition := s.inferWorkTreePartition(cleanTree)
	targets := slices.Clone(relPaths)
	id, err := s.queue.Submit("debloat_remove", "删本体精简 · "+filepath.Base(cleanTree), func(ctx context.Context, rep taskqueue.Reporter) (any, error) {
		unlock, lErr := s.lockProjectContext(ctx, cleanTree)
		if lErr != nil {
			return nil, lErr
		}
		defer unlock()
		rep.Report(25, "正在校验路径并从解包工作树移出所选应用")
		res, err := debloat.RemoveFromWorkTree(ctx, cleanTree, partition, targets)
		if err != nil {
			return nil, err
		}
		reportsRoot := filepath.Join(s.dataRoot, debloatReportsDir)
		if err := os.MkdirAll(reportsRoot, 0755); err != nil {
			return nil, err
		}
		reportDir, err := os.MkdirTemp(reportsRoot, "删本体-")
		if err != nil {
			return nil, err
		}
		reportPath := filepath.Join(reportDir, "debloat-remove-report.json")
		export := DebloatRemoveExport{
			RemoveResult: res,
			ReportDir:    reportDir,
			ReportPath:   reportPath,
		}
		data, err := json.MarshalIndent(export, "", "  ")
		if err != nil {
			return nil, err
		}
		if err := os.WriteFile(reportPath, data, 0644); err != nil {
			return nil, apperr.Wrap(apperr.CodeStateSaveFailed, "无法保存删本体精简报告。", reportPath, err)
		}
		removedList := make([]string, 0, len(res.RemovedApps))
		for _, a := range res.RemovedApps {
			removedList = append(removedList, a.RelPath)
		}
		detail := fmt.Sprintf("workTree=%s count=%d freedBytes=%d highRisk=%d paths=%s",
			res.WorkTree, res.RemovedCount, res.FreedBytes, res.HighRiskCount, strings.Join(removedList, ";"))
		if res.HighRiskCount > 0 {
			s.logger.Warn("debloat", apperr.CodeBlocked, "删本体精简包含高危核心组件（用户已确认）", detail)
		} else {
			s.logger.Info("debloat", "删本体精简已完成", detail)
		}
		rep.Report(100, fmt.Sprintf("已移除 %d 个预装应用目录", res.RemovedCount))
		return export, nil
	})
	if err != nil {
		return errResp[string](s.logger, "debloat", err)
	}
	return okResp(id)
}

func (s *Service) inferWorkTreePartition(workTree string) string {
	if proj, err := s.resolvePartitionProject(workTree); err == nil {
		if bundle, err := fsctx.Load(proj.ContextDir); err == nil && bundle.Meta.PartitionName != "" {
			return bundle.Meta.PartitionName
		}
	}
	base := strings.ToLower(filepath.Base(workTree))
	for _, known := range []string{"system_ext", "product", "vendor", "mi_ext", "system", "odm", "cust"} {
		if strings.Contains(base, known) {
			return known
		}
	}
	return ""
}

func (s *Service) debloatPresetStore() *debloat.PresetStore {
	return debloat.NewPresetStore(filepath.Join(s.dataRoot, debloatPresetsDir))
}

// ListDebloatPresets returns all saved custom debloat presets from <dataRoot>/debloat-presets/.
func (s *Service) ListDebloatPresets() Response[[]debloat.Preset] {
	s.workspaceMu.RLock()
	defer s.workspaceMu.RUnlock()
	presets, err := s.debloatPresetStore().List()
	if err != nil {
		return errResp[[]debloat.Preset](s.logger, "debloat", err)
	}
	return okResp(presets)
}

// SaveDebloatPreset validates and atomically persists a custom debloat preset.
func (s *Service) SaveDebloatPreset(preset debloat.Preset) Response[debloat.Preset] {
	s.workspaceMu.Lock()
	defer s.workspaceMu.Unlock()
	saved, err := s.debloatPresetStore().Save(preset)
	if err != nil {
		return errResp[debloat.Preset](s.logger, "debloat", err)
	}
	s.logger.Info("debloat", "已保存自定义应用精简方案",
		fmt.Sprintf("id=%s name=%s packages=%d relPaths=%d replacePaths=%d",
			saved.ID, saved.Name, len(saved.Packages), len(saved.RelPaths), len(saved.ReplacePaths)))
	return okResp(saved)
}

// DeleteDebloatPreset removes a saved custom debloat preset by ID.
func (s *Service) DeleteDebloatPreset(id string) Response[bool] {
	s.workspaceMu.Lock()
	defer s.workspaceMu.Unlock()
	deleted, err := s.debloatPresetStore().Delete(id)
	if err != nil {
		return errResp[bool](s.logger, "debloat", err)
	}
	if deleted {
		s.logger.Info("debloat", "已删除自定义应用精简方案", fmt.Sprintf("id=%s", id))
	}
	return okResp(deleted)
}

// ImportDebloatPresetFile reads a preset file (YAML/JSON/Checklist/TXT, up to 2 MiB),
// parses it, and persists a managed copy under <dataRoot>/debloat-presets/.
func (s *Service) ImportDebloatPresetFile(sourcePath string) Response[debloat.Preset] {
	s.workspaceMu.Lock()
	defer s.workspaceMu.Unlock()
	if strings.TrimSpace(sourcePath) == "" {
		return errResp[debloat.Preset](s.logger, "debloat", apperr.New(apperr.CodeInvalidPath, "请选择要导入的自定义精简方案文件。", ""))
	}
	abs, err := filepath.Abs(filepath.Clean(sourcePath))
	if err != nil {
		return errResp[debloat.Preset](s.logger, "debloat", apperr.Wrap(apperr.CodeInvalidPath, "无法解析导入文件路径。", sourcePath, err))
	}
	raw, err := readBoundedDebloatFile(abs, debloat.MaxPresetFileBytes)
	if err != nil {
		if os.IsNotExist(err) {
			return errResp[debloat.Preset](s.logger, "debloat", apperr.New(apperr.CodeFileNotFound, "指定的精简方案文件不存在。", abs))
		}
		return errResp[debloat.Preset](s.logger, "debloat", apperr.Wrap(apperr.CodeInvalidPath, "无法读取精简方案文件（请确认文件为普通文件且不超过 2 MiB）。", abs, err))
	}
	fallbackName := strings.TrimSuffix(filepath.Base(abs), filepath.Ext(abs))
	store := s.debloatPresetStore()
	parsed, err := store.ImportBytes(raw, fallbackName)
	if err != nil {
		return errResp[debloat.Preset](s.logger, "debloat", err)
	}
	if parsed.ID != "" {
		if _, err := store.Get(parsed.ID); err == nil {
			parsed.ID = ""
		}
	}
	saved, err := store.Save(parsed)
	if err != nil {
		return errResp[debloat.Preset](s.logger, "debloat", err)
	}
	s.logger.Info("debloat", "已导入自定义应用精简方案",
		fmt.Sprintf("source=%s id=%s name=%s packages=%d relPaths=%d replacePaths=%d",
			abs, saved.ID, saved.Name, len(saved.Packages), len(saved.RelPaths), len(saved.ReplacePaths)))
	return okResp(saved)
}

// ImportDebloatPresetDialog opens a native file picker to import a debloat preset
// from YAML, JSON, exported ChecklistDocument, or plain-text list (.txt).
func (s *Service) ImportDebloatPresetDialog() Response[*debloat.Preset] {
	ctx := s.wailsCtx()
	if ctx == nil {
		return errResp[*debloat.Preset](s.logger, "debloat", apperr.New(apperr.CodeInternalError, "桌面窗口尚未就绪。", ""))
	}
	picked, err := wailsruntime.OpenFileDialog(ctx, wailsruntime.OpenDialogOptions{
		Title: "导入自定义应用精简方案",
		Filters: []wailsruntime.FileFilter{
			{DisplayName: "精简方案文件 (*.yaml;*.yml;*.json;*.txt)", Pattern: "*.yaml;*.yml;*.json;*.txt"},
			{DisplayName: "全部文件", Pattern: "*.*"},
		},
	})
	if err != nil {
		return errResp[*debloat.Preset](s.logger, "debloat", apperr.Wrap(apperr.CodeInvalidPath, "无法打开精简方案选择对话框。", "", err))
	}
	if strings.TrimSpace(picked) == "" {
		return okResp[*debloat.Preset](nil)
	}
	res := s.ImportDebloatPresetFile(picked)
	if !res.OK {
		return Response[*debloat.Preset]{OK: false, Error: res.Error}
	}
	preset := res.Data
	return okResp(&preset)
}

// ExportDebloatPresetFile writes a stored preset as YAML atomically to destPath.
func (s *Service) ExportDebloatPresetFile(id, destPath string) Response[string] {
	s.workspaceMu.RLock()
	defer s.workspaceMu.RUnlock()
	out, err := s.debloatPresetStore().ExportFile(id, destPath)
	if err != nil {
		return errResp[string](s.logger, "debloat", err)
	}
	s.logger.Info("debloat", "已导出自定义应用精简方案", fmt.Sprintf("id=%s dest=%s", id, out))
	return okResp(out)
}

// ExportDebloatPresetDialog opens a native save dialog and writes the preset YAML atomically.
func (s *Service) ExportDebloatPresetDialog(id string) Response[string] {
	ctx := s.wailsCtx()
	if ctx == nil {
		return errResp[string](s.logger, "debloat", apperr.New(apperr.CodeInternalError, "桌面窗口尚未就绪。", ""))
	}
	s.workspaceMu.RLock()
	preset, err := s.debloatPresetStore().Get(id)
	s.workspaceMu.RUnlock()
	if err != nil {
		return errResp[string](s.logger, "debloat", err)
	}
	dest, err := wailsruntime.SaveFileDialog(ctx, wailsruntime.SaveDialogOptions{
		Title:           "导出自定义应用精简方案 (YAML)",
		DefaultFilename: preset.ID + ".yaml",
		Filters: []wailsruntime.FileFilter{
			{DisplayName: "YAML 精简方案 (*.yaml;*.yml)", Pattern: "*.yaml;*.yml"},
		},
	})
	if err != nil {
		return errResp[string](s.logger, "debloat", apperr.Wrap(apperr.CodeInvalidPath, "无法打开精简方案保存对话框。", "", err))
	}
	if strings.TrimSpace(dest) == "" {
		return okResp("")
	}
	return s.ExportDebloatPresetFile(id, dest)
}

func readBoundedDebloatFile(filePath string, maxBytes int64) ([]byte, error) {
	info, err := os.Lstat(filePath)
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() {
		return nil, fmt.Errorf("not a regular file: %s", filePath)
	}
	if info.Size() > maxBytes {
		return nil, fmt.Errorf("file size %d exceeds %d bytes", info.Size(), maxBytes)
	}
	f, err := os.Open(filePath)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, maxBytes+1))
	if err != nil {
		return nil, err
	}
	if int64(len(data)) > maxBytes {
		return nil, fmt.Errorf("file exceeds %d bytes", maxBytes)
	}
	return data, nil
}
