package app

import (
	"fmt"
	"strings"

	wailsruntime "github.com/wailsapp/wails/v2/pkg/runtime"
	"gopkg.in/yaml.v3"

	"omniforge/internal/core/apperr"
	"omniforge/internal/core/scheme"
)

// SchemeCatalogMeta exposes the backend's canonical Spec Section 4 step & variable dictionaries.
type SchemeCatalogMeta struct {
	SchemaVersion int                   `json:"schemaVersion"`
	Steps         []scheme.StepSpec     `json:"steps"`
	Variables     []scheme.VariableSpec `json:"variables"`
}

func (s *Service) GetSchemeCatalogMeta() Response[SchemeCatalogMeta] {
	return okResp(SchemeCatalogMeta{
		SchemaVersion: scheme.CurrentSchemaVersion,
		Steps:         scheme.BuiltinStepDictionary,
		Variables:     scheme.PipelineVariables,
	})
}

func (s *Service) ListSchemes() Response[[]scheme.Entry] {
	s.workspaceMu.RLock()
	defer s.workspaceMu.RUnlock()
	entries, err := s.schemeStore.List()
	if err != nil {
		return errResp[[]scheme.Entry](s.logger, "scheme", err)
	}
	return okResp(entries)
}

func (s *Service) ValidateSchemeYAML(rawYAML string) Response[scheme.Document] {
	doc, err := scheme.ParseYAML([]byte(rawYAML))
	if err != nil {
		return errResp[scheme.Document](s.logger, "scheme", err)
	}
	return okResp(doc)
}

// FormatSchemeDocumentYAML serializes a structured SchemeDocument back into clean YAML for Form -> YAML synchronization.
func (s *Service) FormatSchemeDocumentYAML(doc scheme.Document) Response[string] {
	if doc.SchemaVersion == 0 {
		doc.SchemaVersion = scheme.CurrentSchemaVersion
	}
	raw, err := yaml.Marshal(&doc)
	if err != nil {
		return errResp[string](s.logger, "scheme", apperr.Wrap(apperr.CodeConfigParseFailed, "无法将方案表单序列化为 YAML。", "", err))
	}
	return okResp(string(raw))
}

func (s *Service) SaveUserSchemeYAML(id, rawYAML string) Response[scheme.Entry] {
	s.workspaceMu.Lock()
	defer s.workspaceMu.Unlock()
	entry, err := s.schemeStore.SaveUserYAML(id, []byte(rawYAML))
	if err != nil {
		return errResp[scheme.Entry](s.logger, "scheme", err)
	}
	if entry.Active {
		s.settingsMgr.SetSchemeOverride(entry.Document.Overrides)
		s.emitEvent("settings:changed", s.buildBootstrapState())
	}
	s.logger.Info("scheme", "已保存用户方案 (YAML)", fmt.Sprintf("id=%s name=%s", entry.ID, entry.Document.Meta.Name))
	return okResp(entry)
}

func (s *Service) SaveUserSchemeDocument(id string, doc scheme.Document) Response[scheme.Entry] {
	s.workspaceMu.Lock()
	defer s.workspaceMu.Unlock()
	entry, err := s.schemeStore.SaveUserDocument(id, doc)
	if err != nil {
		return errResp[scheme.Entry](s.logger, "scheme", err)
	}
	if entry.Active {
		s.settingsMgr.SetSchemeOverride(entry.Document.Overrides)
		s.emitEvent("settings:changed", s.buildBootstrapState())
	}
	s.logger.Info("scheme", "已保存用户方案 (表单)", fmt.Sprintf("id=%s name=%s", entry.ID, entry.Document.Meta.Name))
	return okResp(entry)
}

func (s *Service) CloneBuiltinScheme(builtinID, customName string) Response[scheme.Entry] {
	s.workspaceMu.Lock()
	defer s.workspaceMu.Unlock()
	entry, err := s.schemeStore.CloneBuiltin(builtinID, customName)
	if err != nil {
		return errResp[scheme.Entry](s.logger, "scheme", err)
	}
	s.logger.Info("scheme", "已从内置方案复制为用户方案", fmt.Sprintf("from=%s id=%s name=%s", builtinID, entry.ID, entry.Document.Meta.Name))
	return okResp(entry)
}

func (s *Service) DeleteUserScheme(id string) Response[bool] {
	s.workspaceMu.Lock()
	defer s.workspaceMu.Unlock()
	active, _ := s.schemeStore.Active()
	wasActive := active != nil && active.ID == id
	if err := s.schemeStore.DeleteUser(id); err != nil {
		return errResp[bool](s.logger, "scheme", err)
	}
	if wasActive {
		s.settingsMgr.SetSchemeOverride(nil)
		s.emitEvent("settings:changed", s.buildBootstrapState())
	}
	s.logger.Info("scheme", "已删除用户方案", fmt.Sprintf("id=%s", id))
	return okResp(true)
}

func (s *Service) ActivateScheme(id string) Response[BootstrapState] {
	s.workspaceMu.Lock()
	defer s.workspaceMu.Unlock()
	entry, err := s.schemeStore.SetActive(id)
	if err != nil {
		return errResp[BootstrapState](s.logger, "scheme", err)
	}
	if entry == nil {
		s.settingsMgr.SetSchemeOverride(nil)
		s.logger.Info("scheme", "已取消激活方案，恢复全局设置", "")
	} else {
		s.settingsMgr.SetSchemeOverride(entry.Document.Overrides)
		s.logger.Info("scheme", "已激活方案", fmt.Sprintf("id=%s name=%s builtin=%v", entry.ID, entry.Document.Meta.Name, entry.Builtin))
	}
	state := s.buildBootstrapState()
	s.emitEvent("settings:changed", state)
	return okResp(state)
}

func (s *Service) ImportSchemeFile(sourcePath string) Response[scheme.Entry] {
	s.workspaceMu.Lock()
	defer s.workspaceMu.Unlock()
	entry, err := s.schemeStore.ImportFile(sourcePath)
	if err != nil {
		return errResp[scheme.Entry](s.logger, "scheme", err)
	}
	s.logger.Info("scheme", "已导入用户方案", fmt.Sprintf("source=%s id=%s name=%s", sourcePath, entry.ID, entry.Document.Meta.Name))
	return okResp(entry)
}

func (s *Service) ImportSchemeDialog() Response[*scheme.Entry] {
	ctx := s.wailsCtx()
	if ctx == nil {
		return errResp[*scheme.Entry](s.logger, "scheme", apperr.New(apperr.CodeInternalError, "桌面窗口尚未就绪。", ""))
	}
	path, err := wailsruntime.OpenFileDialog(ctx, wailsruntime.OpenDialogOptions{
		Title: "导入 OmniForge 方案文件 (YAML)",
		Filters: []wailsruntime.FileFilter{
			{DisplayName: "YAML 方案文件", Pattern: "*.yaml;*.yml"},
			{DisplayName: "全部文件", Pattern: "*.*"},
		},
	})
	if err != nil {
		return errResp[*scheme.Entry](s.logger, "scheme", apperr.Wrap(apperr.CodeInvalidPath, "无法打开方案选择对话框。", "", err))
	}
	if strings.TrimSpace(path) == "" {
		return okResp[*scheme.Entry](nil)
	}
	res := s.ImportSchemeFile(path)
	if !res.OK {
		return Response[*scheme.Entry]{OK: false, Error: res.Error}
	}
	entry := res.Data
	return okResp(&entry)
}

func (s *Service) ExportSchemeFile(id, destPath string) Response[string] {
	s.workspaceMu.RLock()
	defer s.workspaceMu.RUnlock()
	out, err := s.schemeStore.ExportFile(id, destPath)
	if err != nil {
		return errResp[string](s.logger, "scheme", err)
	}
	s.logger.Info("scheme", "已导出方案 YAML", fmt.Sprintf("id=%s dest=%s", id, out))
	return okResp(out)
}

func (s *Service) ExportSchemeDialog(id string) Response[string] {
	ctx := s.wailsCtx()
	if ctx == nil {
		return errResp[string](s.logger, "scheme", apperr.New(apperr.CodeInternalError, "桌面窗口尚未就绪。", ""))
	}
	s.workspaceMu.RLock()
	entry, err := s.schemeStore.Get(id)
	s.workspaceMu.RUnlock()
	if err != nil {
		return errResp[string](s.logger, "scheme", err)
	}
	defaultName := entry.ID + ".yaml"
	dest, err := wailsruntime.SaveFileDialog(ctx, wailsruntime.SaveDialogOptions{
		Title:           "导出方案 YAML 文件",
		DefaultFilename: defaultName,
		Filters: []wailsruntime.FileFilter{
			{DisplayName: "YAML 方案文件", Pattern: "*.yaml;*.yml"},
		},
	})
	if err != nil {
		return errResp[string](s.logger, "scheme", apperr.Wrap(apperr.CodeInvalidPath, "无法打开方案保存对话框。", "", err))
	}
	if strings.TrimSpace(dest) == "" {
		return okResp("")
	}
	return s.ExportSchemeFile(id, dest)
}

func (s *Service) DryRunScheme(rawYAML string, input scheme.DryRunInput) Response[scheme.DryRunReport] {
	doc, err := scheme.ParseYAML([]byte(rawYAML))
	if err != nil {
		return errResp[scheme.DryRunReport](s.logger, "scheme", err)
	}
	return okResp(scheme.DryRun(doc, input))
}

func (s *Service) MatchSchemes(input scheme.MatchInput) Response[scheme.MatchResult] {
	s.workspaceMu.RLock()
	defer s.workspaceMu.RUnlock()
	if len(input.PackageFeatures) == 0 && strings.TrimSpace(input.Model) == "" && strings.TrimSpace(input.Version) == "" {
		return errResp[scheme.MatchResult](s.logger, "scheme", apperr.New(apperr.CodeInvalidPath, "请至少输入机型代号、系统版本或勾选一项包体特征后再测试方案命中。", ""))
	}
	entries, err := s.schemeStore.List()
	if err != nil {
		return errResp[scheme.MatchResult](s.logger, "scheme", err)
	}
	return okResp(scheme.MatchSchemes(entries, input))
}
