// Package settings implements the OmniForge global settings store and the
// three-tier parameter priority resolver specified in Section 5 & Section 12.
//
// Priority order (strictly locked by Spec Section 5):
//   Project Temporary Override (project) > Active Scheme (scheme) > Global Settings (global)
package settings

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"

	"gopkg.in/yaml.v3"

	"omniforge/internal/core/apperr"
	"omniforge/internal/core/sysinfo"
)

const CurrentSchemaVersion = 1

// DefaultFallbackSeedHex is used ONLY when SeedColorSource=="custom" without valid hex
// or when Windows system accent color cannot be read (with honest source labeling).
const DefaultFallbackSeedHex = "#3B68FF"

// ThemeMode represents the 3-way dark mode selector required by Spec Section 2.
type ThemeMode string

const (
	ThemeSystem ThemeMode = "system"
	ThemeLight  ThemeMode = "light"
	ThemeDark   ThemeMode = "dark"
)

// SeedSource indicates where the Monet seed color comes from.
type SeedSource string

const (
	SeedFromSystem SeedSource = "system"
	SeedFromCustom SeedSource = "custom"
)

// ValueSource identifies which configuration tier supplied an effective parameter value.
type ValueSource string

const (
	SourceGlobal  ValueSource = "global"
	SourceScheme  ValueSource = "scheme"
	SourceProject ValueSource = "project"
)

// SourceLabel returns the localized UI badge text for a ValueSource.
func SourceLabel(src ValueSource) string {
	switch src {
	case SourceProject:
		return "工程内临时改动"
	case SourceScheme:
		return "当前方案"
	default:
		return "全局设置"
	}
}

// AppearanceConfig stores Monet MD3 color & theme settings.
type AppearanceConfig struct {
	ThemeMode       ThemeMode  `yaml:"theme_mode" json:"themeMode"`
	SeedColorSource SeedSource `yaml:"seed_color_source" json:"seedColorSource"`
	CustomSeedHex   string     `yaml:"custom_seed_hex" json:"customSeedHex"`
}

// RepackDefaults stores default image/package repack parameters.
type RepackDefaults struct {
	CompressionLevel  int    `yaml:"compression_level" json:"compressionLevel"`
	OutputFormat      string `yaml:"output_format" json:"outputFormat"` // single_img | fastboot_tgz | fastboot_script
	VerifyAfterRepack bool   `yaml:"verify_after_repack" json:"verifyAfterRepack"`
}

// LoggingConfig stores application logging parameters.
type LoggingConfig struct {
	Level     string `yaml:"level" json:"level"`
	LogDir    string `yaml:"log_dir" json:"logDir"`
	MaxSizeMB int    `yaml:"max_size_mb" json:"maxSizeMB"`
}

// PathsConfig stores default workspace directories, naming template, and optional external tool binary paths.
type PathsConfig struct {
	ProjectsDir        string `yaml:"projects_dir" json:"projectsDir"`
	ToolsWorkDir       string `yaml:"tools_work_dir" json:"toolsWorkDir"`
	OutputNameTemplate string `yaml:"output_name_template" json:"outputNameTemplate"`
	MagiskbootPath     string `yaml:"magiskboot_path,omitempty" json:"magiskbootPath,omitempty"`
	Aapt2Path          string `yaml:"aapt2_path,omitempty" json:"aapt2Path,omitempty"`
	ApksignerPath      string `yaml:"apksigner_path,omitempty" json:"apksignerPath,omitempty"`
	ZipalignPath       string `yaml:"zipalign_path,omitempty" json:"zipalignPath,omitempty"`
	SecilcPath         string `yaml:"secilc_path,omitempty" json:"secilcPath,omitempty"`
}

// UpdatesConfig stores application update checking preferences.
type UpdatesConfig struct {
	CheckOnStartup         bool   `yaml:"check_on_startup" json:"checkOnStartup"`
	AutoPromptOnNewVersion bool   `yaml:"auto_prompt_on_new_version" json:"autoPromptOnNewVersion"`
	PeriodicCheckHours     int    `yaml:"periodic_check_hours" json:"periodicCheckHours"`
	SkippedVersion         string `yaml:"skipped_version,omitempty" json:"skippedVersion,omitempty"`
}

// OnboardingConfig stores first-run onboarding guide completion status.
type OnboardingConfig struct {
	Completed        bool   `yaml:"completed" json:"completed"`
	CompletedVersion string `yaml:"completed_version,omitempty" json:"completedVersion,omitempty"`
}

// CloseAction defines what happens when the user clicks the window close button (X).
type CloseAction string

const (
	CloseActionMinimizeToTray CloseAction = "minimize_to_tray"
	CloseActionAsk            CloseAction = "ask"
	CloseActionExit           CloseAction = "exit"
)

// BehaviorConfig stores window close, system tray, and background task notification behavior.
type BehaviorConfig struct {
	CloseAction            CloseAction `yaml:"close_action" json:"closeAction"`
	ConfirmExitWhenBusy    bool        `yaml:"confirm_exit_when_busy" json:"confirmExitWhenBusy"`
	NotifyOnBackgroundTask bool        `yaml:"notify_on_background_task" json:"notifyOnBackgroundTask"`
	ShowMinimizeTip        bool        `yaml:"show_minimize_tip" json:"showMinimizeTip"`
}

// DefaultBehaviorConfig returns the default window/tray behavior preferences.
func DefaultBehaviorConfig() BehaviorConfig {
	return BehaviorConfig{
		CloseAction:            CloseActionMinimizeToTray,
		ConfirmExitWhenBusy:    true,
		NotifyOnBackgroundTask: true,
		ShowMinimizeTip:        true,
	}
}

// GlobalSettings is persisted as human-readable YAML on disk.
type GlobalSettings struct {
	SchemaVersion  int              `yaml:"schema_version" json:"schemaVersion"`
	Appearance     AppearanceConfig `yaml:"appearance" json:"appearance"`
	RepackDefaults RepackDefaults   `yaml:"repack_defaults" json:"repackDefaults"`
	Logging        LoggingConfig    `yaml:"logging" json:"logging"`
	Paths          PathsConfig      `yaml:"paths" json:"paths"`
	Updates        UpdatesConfig    `yaml:"updates" json:"updates"`
	Behavior       BehaviorConfig   `yaml:"behavior" json:"behavior"`
	Onboarding     OnboardingConfig `yaml:"onboarding" json:"onboarding"`
}

var hexColorRegex = regexp.MustCompile(`^#[0-9A-Fa-f]{6}$`)

// DefaultSettings returns a clean default GlobalSettings anchored under baseDataDir.
func DefaultSettings(baseDataDir string) GlobalSettings {
	cleanBase := sysinfo.ExpandLongPath(baseDataDir)
	return GlobalSettings{
		SchemaVersion: CurrentSchemaVersion,
		Appearance: AppearanceConfig{
			ThemeMode:       ThemeSystem,
			SeedColorSource: SeedFromSystem,
			CustomSeedHex:   DefaultFallbackSeedHex,
		},
		RepackDefaults: RepackDefaults{
			CompressionLevel:  6,
			OutputFormat:      "fastboot_tgz",
			VerifyAfterRepack: true,
		},
		Logging: LoggingConfig{
			Level:     "INFO",
			LogDir:    filepath.Join(cleanBase, "logs"),
			MaxSizeMB: 10,
		},
		Paths: PathsConfig{
			ProjectsDir:        filepath.Join(cleanBase, "projects"),
			ToolsWorkDir:       filepath.Join(cleanBase, ".internal", "tools_runtime"),
			OutputNameTemplate: "{model}_{version}_{date}",
		},
		Updates: UpdatesConfig{
			CheckOnStartup:         true,
			AutoPromptOnNewVersion: true,
			PeriodicCheckHours:     6,
		},
		Behavior:   DefaultBehaviorConfig(),
		Onboarding: OnboardingConfig{},
	}
}

// ValidateAndNormalize checks field validity and fills missing map keys safely without masking schema mismatches.
func ValidateAndNormalize(s *GlobalSettings, baseDataDir string) error {
	if s.SchemaVersion == 0 {
		s.SchemaVersion = CurrentSchemaVersion
	}
	if s.SchemaVersion > CurrentSchemaVersion || s.SchemaVersion < 1 {
		return apperr.New(
			apperr.CodeSchemaIncompatible,
			fmt.Sprintf("设置文件版本 (schema_version=%d) 与当前程序支持的版本 (%d) 不兼容，请升级程序或迁移配置。", s.SchemaVersion, CurrentSchemaVersion),
			fmt.Sprintf("unsupported settings schema_version=%d", s.SchemaVersion),
		)
	}

	defaults := DefaultSettings(baseDataDir)

	switch s.Appearance.ThemeMode {
	case ThemeSystem, ThemeLight, ThemeDark:
	default:
		s.Appearance.ThemeMode = ThemeSystem
	}

	switch s.Appearance.SeedColorSource {
	case SeedFromSystem, SeedFromCustom:
	default:
		s.Appearance.SeedColorSource = SeedFromSystem
	}

	if !hexColorRegex.MatchString(strings.TrimSpace(s.Appearance.CustomSeedHex)) {
		s.Appearance.CustomSeedHex = DefaultFallbackSeedHex
	} else {
		s.Appearance.CustomSeedHex = strings.ToUpper(strings.TrimSpace(s.Appearance.CustomSeedHex))
	}

	if s.RepackDefaults.CompressionLevel < 0 || s.RepackDefaults.CompressionLevel > 9 {
		return apperr.New(apperr.CodeConfigParseFailed, "打包压缩等级必须在 0 到 9 之间。", fmt.Sprintf("compression_level=%d", s.RepackDefaults.CompressionLevel))
	}

	switch s.RepackDefaults.OutputFormat {
	case "single_img", "fastboot_tgz", "fastboot_script":
	case "":
		s.RepackDefaults.OutputFormat = defaults.RepackDefaults.OutputFormat
	default:
		return apperr.New(apperr.CodeConfigParseFailed, "不支持的默认输出形式。", fmt.Sprintf("output_format=%q", s.RepackDefaults.OutputFormat))
	}

	switch strings.ToUpper(strings.TrimSpace(s.Logging.Level)) {
	case "DEBUG", "INFO", "WARN", "ERROR":
		s.Logging.Level = strings.ToUpper(strings.TrimSpace(s.Logging.Level))
	case "":
		s.Logging.Level = defaults.Logging.Level
	default:
		return apperr.New(apperr.CodeConfigParseFailed, "不支持的日志级别（可选 DEBUG / INFO / WARN / ERROR）。", fmt.Sprintf("level=%q", s.Logging.Level))
	}

	if s.Logging.MaxSizeMB < 1 || s.Logging.MaxSizeMB > 1024 {
		s.Logging.MaxSizeMB = defaults.Logging.MaxSizeMB
	}
	if strings.TrimSpace(s.Logging.LogDir) == "" {
		s.Logging.LogDir = defaults.Logging.LogDir
	} else {
		s.Logging.LogDir = sysinfo.ExpandLongPath(s.Logging.LogDir)
	}

	if strings.TrimSpace(s.Paths.ProjectsDir) == "" {
		s.Paths.ProjectsDir = defaults.Paths.ProjectsDir
	} else {
		s.Paths.ProjectsDir = sysinfo.ExpandLongPath(s.Paths.ProjectsDir)
	}
	if strings.TrimSpace(s.Paths.ToolsWorkDir) == "" {
		s.Paths.ToolsWorkDir = defaults.Paths.ToolsWorkDir
	} else {
		s.Paths.ToolsWorkDir = sysinfo.ExpandLongPath(s.Paths.ToolsWorkDir)
	}
	if strings.TrimSpace(s.Paths.OutputNameTemplate) == "" {
		s.Paths.OutputNameTemplate = defaults.Paths.OutputNameTemplate
	}
	if strings.TrimSpace(s.Paths.MagiskbootPath) != "" {
		s.Paths.MagiskbootPath = sysinfo.ExpandLongPath(strings.TrimSpace(s.Paths.MagiskbootPath))
	} else {
		s.Paths.MagiskbootPath = ""
	}
	if strings.TrimSpace(s.Paths.Aapt2Path) != "" {
		s.Paths.Aapt2Path = sysinfo.ExpandLongPath(strings.TrimSpace(s.Paths.Aapt2Path))
	} else {
		s.Paths.Aapt2Path = ""
	}
	if strings.TrimSpace(s.Paths.ApksignerPath) != "" {
		s.Paths.ApksignerPath = sysinfo.ExpandLongPath(strings.TrimSpace(s.Paths.ApksignerPath))
	} else {
		s.Paths.ApksignerPath = ""
	}
	if strings.TrimSpace(s.Paths.ZipalignPath) != "" {
		s.Paths.ZipalignPath = sysinfo.ExpandLongPath(strings.TrimSpace(s.Paths.ZipalignPath))
	} else {
		s.Paths.ZipalignPath = ""
	}
	if strings.TrimSpace(s.Paths.SecilcPath) != "" {
		s.Paths.SecilcPath = sysinfo.ExpandLongPath(strings.TrimSpace(s.Paths.SecilcPath))
	} else {
		s.Paths.SecilcPath = ""
	}

	if s.Updates.PeriodicCheckHours < 0 {
		s.Updates.PeriodicCheckHours = 0
	} else if s.Updates.PeriodicCheckHours > 168 {
		s.Updates.PeriodicCheckHours = 168
	}
	s.Updates.SkippedVersion = strings.TrimSpace(s.Updates.SkippedVersion)
	s.Onboarding.CompletedVersion = strings.TrimSpace(s.Onboarding.CompletedVersion)

	switch s.Behavior.CloseAction {
	case CloseActionMinimizeToTray, CloseActionAsk, CloseActionExit:
	case "":
		s.Behavior.CloseAction = CloseActionMinimizeToTray
	default:
		return apperr.New(apperr.CodeConfigParseFailed, "不支持的关闭按钮行为（可选 minimize_to_tray / ask / exit）。", fmt.Sprintf("close_action=%q", s.Behavior.CloseAction))
	}

	return nil
}

// LayerOverrides represents optional parameter overrides from either a Scheme or a Project.
type LayerOverrides struct {
	LayerName         string  `json:"layerName,omitempty" yaml:"layer_name"`
	CompressionLevel  *int    `json:"compressionLevel,omitempty" yaml:"compression_level"`
	OutputFormat      *string `json:"outputFormat,omitempty" yaml:"output_format"`
	VerifyAfterRepack *bool   `json:"verifyAfterRepack,omitempty" yaml:"verify_after_repack"`
}

// SourcedInt pairs an int value with the configuration tier it came from.
type SourcedInt struct {
	Value       int         `json:"value"`
	Source      ValueSource `json:"source"`
	SourceLabel string      `json:"sourceLabel"`
}

// SourcedString pairs a string value with the configuration tier it came from.
type SourcedString struct {
	Value       string      `json:"value"`
	Source      ValueSource `json:"source"`
	SourceLabel string      `json:"sourceLabel"`
}

// SourcedBool pairs a bool value with the configuration tier it came from.
type SourcedBool struct {
	Value       bool        `json:"value"`
	Source      ValueSource `json:"source"`
	SourceLabel string      `json:"sourceLabel"`
}

// EffectiveConfig is the resolved configuration with explicit tier provenance on every item.
type EffectiveConfig struct {
	CompressionLevel  SourcedInt    `json:"compressionLevel"`
	OutputFormat      SourcedString `json:"outputFormat"`
	VerifyAfterRepack SourcedBool   `json:"verifyAfterRepack"`
}

// ResolveEffective evaluates Project Override > Active Scheme > Global Settings.
func ResolveEffective(global GlobalSettings, scheme *LayerOverrides, project *LayerOverrides) EffectiveConfig {
	eff := EffectiveConfig{
		CompressionLevel: SourcedInt{
			Value:       global.RepackDefaults.CompressionLevel,
			Source:      SourceGlobal,
			SourceLabel: SourceLabel(SourceGlobal),
		},
		OutputFormat: SourcedString{
			Value:       global.RepackDefaults.OutputFormat,
			Source:      SourceGlobal,
			SourceLabel: SourceLabel(SourceGlobal),
		},
		VerifyAfterRepack: SourcedBool{
			Value:       global.RepackDefaults.VerifyAfterRepack,
			Source:      SourceGlobal,
			SourceLabel: SourceLabel(SourceGlobal),
		},
	}

	if scheme != nil {
		if scheme.CompressionLevel != nil {
			eff.CompressionLevel = SourcedInt{Value: *scheme.CompressionLevel, Source: SourceScheme, SourceLabel: SourceLabel(SourceScheme)}
		}
		if scheme.OutputFormat != nil {
			eff.OutputFormat = SourcedString{Value: *scheme.OutputFormat, Source: SourceScheme, SourceLabel: SourceLabel(SourceScheme)}
		}
		if scheme.VerifyAfterRepack != nil {
			eff.VerifyAfterRepack = SourcedBool{Value: *scheme.VerifyAfterRepack, Source: SourceScheme, SourceLabel: SourceLabel(SourceScheme)}
		}
	}

	if project != nil {
		if project.CompressionLevel != nil {
			eff.CompressionLevel = SourcedInt{Value: *project.CompressionLevel, Source: SourceProject, SourceLabel: SourceLabel(SourceProject)}
		}
		if project.OutputFormat != nil {
			eff.OutputFormat = SourcedString{Value: *project.OutputFormat, Source: SourceProject, SourceLabel: SourceLabel(SourceProject)}
		}
		if project.VerifyAfterRepack != nil {
			eff.VerifyAfterRepack = SourcedBool{Value: *project.VerifyAfterRepack, Source: SourceProject, SourceLabel: SourceLabel(SourceProject)}
		}
	}

	return eff
}

// Manager provides thread-safe loading, updating, atomic YAML saving, and default reset.
type Manager struct {
	mu          sync.RWMutex
	configPath  string
	baseDataDir string
	current     GlobalSettings
	schemeOvr   *LayerOverrides
	projectOvr  *LayerOverrides
}

// LoadOrCreate loads settings from configPath if it exists, or initializes defaults and persists them.
func LoadOrCreate(configPath, baseDataDir string) (*Manager, error) {
	cleanedPath := filepath.Clean(strings.TrimSpace(configPath))
	if cleanedPath == "" || cleanedPath == "." {
		return nil, apperr.New(apperr.CodeInvalidPath, "配置文件路径不能为空。", "empty configPath")
	}
	m := &Manager{
		configPath:  cleanedPath,
		baseDataDir: filepath.Clean(baseDataDir),
	}

	data, err := os.ReadFile(cleanedPath)
	if err != nil {
		if os.IsNotExist(err) {
			m.current = DefaultSettings(m.baseDataDir)
			if saveErr := m.saveLocked(); saveErr != nil {
				return nil, saveErr
			}
			return m, nil
		}
		return nil, apperr.Wrap(apperr.CodeConfigParseFailed, "无法读取全局设置文件。", fmt.Sprintf("path=%s", cleanedPath), err)
	}

	parsed := GlobalSettings{
		Updates: UpdatesConfig{
			CheckOnStartup:         true,
			AutoPromptOnNewVersion: true,
			PeriodicCheckHours:     6,
		},
		Behavior: DefaultBehaviorConfig(),
	}
	if err := yaml.Unmarshal(data, &parsed); err != nil {
		return nil, apperr.Wrap(apperr.CodeConfigParseFailed, "全局设置文件 YAML 格式错误，请检查语法或恢复默认设置。", fmt.Sprintf("path=%s", cleanedPath), err)
	}
	if err := ValidateAndNormalize(&parsed, m.baseDataDir); err != nil {
		return nil, err
	}
	m.current = parsed
	return m, nil
}

// ConfigPath returns the absolute/cleaned YAML file path on disk.
func (m *Manager) ConfigPath() string {
	return m.configPath
}

// Get returns a deep copy of the current GlobalSettings.
func (m *Manager) Get() GlobalSettings {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return cloneSettings(m.current)
}

// Update validates, applies immediately in memory, and atomically writes the new settings to disk.
func (m *Manager) Update(next GlobalSettings) (GlobalSettings, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	if err := ValidateAndNormalize(&next, m.baseDataDir); err != nil {
		return cloneSettings(m.current), err
	}
	prev := m.current
	m.current = cloneSettings(next)
	if err := m.saveLocked(); err != nil {
		m.current = prev
		return cloneSettings(m.current), err
	}
	return cloneSettings(m.current), nil
}

// ResetDefaults restores all global settings to factory defaults and persists immediately.
func (m *Manager) ResetDefaults() (GlobalSettings, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	prev := m.current
	m.current = DefaultSettings(m.baseDataDir)
	if err := m.saveLocked(); err != nil {
		m.current = prev
		return cloneSettings(m.current), err
	}
	return cloneSettings(m.current), nil
}

// SetActiveOverrides sets the currently active Scheme and/or Project temporary overrides.
func (m *Manager) SetActiveOverrides(scheme, project *LayerOverrides) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.schemeOvr = cloneLayerOverrides(scheme)
	m.projectOvr = cloneLayerOverrides(project)
}

// SetSchemeOverride updates only the active Scheme override while preserving any
// active Project temporary override.
func (m *Manager) SetSchemeOverride(scheme *LayerOverrides) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.schemeOvr = cloneLayerOverrides(scheme)
}

// GetProjectOverride returns a clone of the currently active Project temporary override.
func (m *Manager) GetProjectOverride() *LayerOverrides {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return cloneLayerOverrides(m.projectOvr)
}

// GetEffective resolves current effective values across Project > Scheme > Global.
func (m *Manager) GetEffective() EffectiveConfig {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return ResolveEffective(m.current, m.schemeOvr, m.projectOvr)
}

func (m *Manager) saveLocked() error {
	dir := filepath.Dir(m.configPath)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return apperr.Wrap(apperr.CodeStateSaveFailed, "无法创建设置保存目录。", fmt.Sprintf("dir=%s", dir), err)
	}
	raw, err := yaml.Marshal(&m.current)
	if err != nil {
		return apperr.Wrap(apperr.CodeStateSaveFailed, "序列化设置文件失败。", "yaml.Marshal error", err)
	}
	header := "# OmniForge 全局设置文件 (人类可读 YAML，支持手动查看与备份)\n"
	content := append([]byte(header), raw...)

	tmpFile, err := os.CreateTemp(dir, ".settings-*.tmp")
	if err != nil {
		return apperr.Wrap(apperr.CodeStateSaveFailed, "创建临时设置文件失败。", fmt.Sprintf("dir=%s", dir), err)
	}
	tmpPath := tmpFile.Name()
	if _, err := tmpFile.Write(content); err != nil {
		_ = tmpFile.Close()
		_ = os.Remove(tmpPath)
		return apperr.Wrap(apperr.CodeStateSaveFailed, "写入临时设置文件失败。", fmt.Sprintf("tmp=%s", tmpPath), err)
	}
	if err := tmpFile.Sync(); err != nil {
		_ = tmpFile.Close()
		_ = os.Remove(tmpPath)
		return apperr.Wrap(apperr.CodeStateSaveFailed, "刷盘临时设置文件失败。", fmt.Sprintf("tmp=%s", tmpPath), err)
	}
	if err := tmpFile.Close(); err != nil {
		_ = os.Remove(tmpPath)
		return apperr.Wrap(apperr.CodeStateSaveFailed, "关闭临时设置文件失败。", fmt.Sprintf("tmp=%s", tmpPath), err)
	}
	if err := replaceFileAtomic(tmpPath, m.configPath); err != nil {
		return apperr.Wrap(apperr.CodeStateSaveFailed, "替换全局设置文件失败。", fmt.Sprintf("path=%s", m.configPath), err)
	}
	return nil
}

func cloneSettings(in GlobalSettings) GlobalSettings {
	return in
}

func cloneLayerOverrides(in *LayerOverrides) *LayerOverrides {
	if in == nil {
		return nil
	}
	out := &LayerOverrides{
		LayerName: in.LayerName,
	}
	if in.CompressionLevel != nil {
		v := *in.CompressionLevel
		out.CompressionLevel = &v
	}
	if in.OutputFormat != nil {
		v := *in.OutputFormat
		out.OutputFormat = &v
	}
	if in.VerifyAfterRepack != nil {
		v := *in.VerifyAfterRepack
		out.VerifyAfterRepack = &v
	}
	return out
}
