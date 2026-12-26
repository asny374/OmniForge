package app

import (
	"fmt"
	"path/filepath"
	"strings"
	"time"

	wailsruntime "github.com/wailsapp/wails/v2/pkg/runtime"

	"omniforge/internal/core/apperr"
	"omniforge/internal/core/applog"
	"omniforge/internal/core/recipe"
	"omniforge/internal/core/scheme"
	"omniforge/internal/core/settings"
	"omniforge/internal/core/taskqueue"
)

// ExportSettingsMigrationPack packages settings.yaml, user schemes, and recipes into destZip.
func (s *Service) ExportSettingsMigrationPack(destZip string) Response[settings.MigrationExportResult] {
	s.workspaceMu.RLock()
	defer s.workspaceMu.RUnlock()

	res, err := settings.ExportMigrationPack(
		destZip,
		s.dataRoot,
		s.settingsMgr.ConfigPath(),
		filepath.Join(s.dataRoot, "schemes", "user"),
		s.recipeStore.RootDir(),
	)
	if err != nil {
		return errResp[settings.MigrationExportResult](s.logger, "migration", err)
	}
	s.logger.Info(
		"migration",
		fmt.Sprintf("已导出设置迁移包（方案 %d 份，配方 %d 份）", res.SchemeCount, res.RecipeCount),
		res.ZipPath,
	)
	return okResp(res)
}

// ExportSettingsMigrationPackDialog prompts the user for a destination .zip path and exports the migration pack.
func (s *Service) ExportSettingsMigrationPackDialog() Response[settings.MigrationExportResult] {
	ctx := s.wailsCtx()
	if ctx == nil {
		return errResp[settings.MigrationExportResult](s.logger, "migration", apperr.New(apperr.CodeInternalError, "桌面窗口上下文尚未就绪。", "nil wails context"))
	}
	defaultName := fmt.Sprintf("OmniForge-Migration-%s.zip", time.Now().Format("20060102-150405"))
	dest, err := wailsruntime.SaveFileDialog(ctx, wailsruntime.SaveDialogOptions{
		Title:           "导出 OmniForge 配置迁移包",
		DefaultFilename: defaultName,
		Filters: []wailsruntime.FileFilter{
			{DisplayName: "OmniForge 迁移包 (*.zip)", Pattern: "*.zip"},
		},
	})
	if err != nil {
		return errResp[settings.MigrationExportResult](s.logger, "migration", apperr.Wrap(apperr.CodeInvalidPath, "打开保存文件对话框失败。", "", err))
	}
	dest = strings.TrimSpace(dest)
	if dest == "" {
		return okResp(settings.MigrationExportResult{})
	}
	if !strings.HasSuffix(strings.ToLower(dest), ".zip") {
		dest += ".zip"
	}
	return s.ExportSettingsMigrationPack(dest)
}

// ImportSettingsMigrationPack validates, backs up existing files, imports settings/schemes/recipes,
// relocates OmniForge_Data paths onto this machine, and reloads runtime managers immediately.
func (s *Service) ImportSettingsMigrationPack(srcZip string) Response[settings.MigrationImportResult] {
	s.workspaceMu.Lock()
	defer s.workspaceMu.Unlock()

	for _, task := range s.queue.List() {
		if task.Status == taskqueue.StatusQueued || task.Status == taskqueue.StatusRunning {
			return errResp[settings.MigrationImportResult](
				s.logger,
				"migration",
				apperr.New(apperr.CodeBlocked, fmt.Sprintf("当前仍有后台任务「%s」在运行，请等待完成或取消后再导入配置迁移包。", task.Title), task.ID),
			)
		}
	}

	validateScheme := func(raw []byte) error {
		_, err := scheme.ParseYAML(raw)
		return err
	}
	validateRecipe := func(raw []byte) error {
		_, err := recipe.ParseYAML(raw)
		return err
	}

	res, err := settings.ImportMigrationPack(
		srcZip,
		s.dataRoot,
		s.settingsMgr.ConfigPath(),
		filepath.Join(s.dataRoot, "schemes", "user"),
		s.recipeStore.RootDir(),
		validateScheme,
		validateRecipe,
	)
	if err != nil {
		return errResp[settings.MigrationImportResult](s.logger, "migration", err)
	}

	// Reload settings manager cleanly from disk while preserving active project overrides
	if res.SettingsImported {
		prevProjectOvr := s.settingsMgr.GetProjectOverride()
		reloadedMgr, loadErr := settings.LoadOrCreate(s.settingsMgr.ConfigPath(), s.dataRoot)
		if loadErr != nil {
			return errResp[settings.MigrationImportResult](s.logger, "migration", loadErr)
		}
		var activeSchemeOvr *settings.LayerOverrides
		if active, aErr := s.schemeStore.Active(); aErr == nil && active != nil {
			activeSchemeOvr = active.Document.Overrides
		}
		reloadedMgr.SetActiveOverrides(activeSchemeOvr, prevProjectOvr)
		s.settingsMgr = reloadedMgr
		cur := reloadedMgr.Get()
		_ = s.logger.UpdateConfig(
			cur.Logging.LogDir,
			applog.ParseLevel(cur.Logging.Level),
			int64(cur.Logging.MaxSizeMB)*1024*1024,
		)
	}

	s.logger.Info(
		"migration",
		fmt.Sprintf("已导入设置迁移包（设置=%v，方案 %d 份，配方 %d 份，自动重定位 %d 项路径）", res.SettingsImported, res.SchemeCount, res.RecipeCount, len(res.RelocatedFields)),
		fmt.Sprintf("src=%s backup=%s", res.ZipPath, res.BackupDir),
	)
	s.emitEvent("settings:changed", s.buildBootstrapState())
	return okResp(res)
}

// ImportSettingsMigrationPackDialog prompts the user to select a migration .zip and imports it.
func (s *Service) ImportSettingsMigrationPackDialog() Response[settings.MigrationImportResult] {
	ctx := s.wailsCtx()
	if ctx == nil {
		return errResp[settings.MigrationImportResult](s.logger, "migration", apperr.New(apperr.CodeInternalError, "桌面窗口上下文尚未就绪。", "nil wails context"))
	}
	src, err := wailsruntime.OpenFileDialog(ctx, wailsruntime.OpenDialogOptions{
		Title: "选择要导入的 OmniForge 配置迁移包",
		Filters: []wailsruntime.FileFilter{
			{DisplayName: "OmniForge 迁移包 (*.zip)", Pattern: "*.zip"},
		},
	})
	if err != nil {
		return errResp[settings.MigrationImportResult](s.logger, "migration", apperr.Wrap(apperr.CodeInvalidPath, "打开选择文件对话框失败。", "", err))
	}
	src = strings.TrimSpace(src)
	if src == "" {
		return okResp(settings.MigrationImportResult{})
	}
	return s.ImportSettingsMigrationPack(src)
}
