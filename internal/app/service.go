// Package app implements the OmniForge application orchestration layer (Spec Section 2),
// connecting pure-Go core engines (apperr, applog, settings, taskqueue, executil, sysinfo)
// to the Wails v2 desktop WebView2 shell.
package app

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	wailsruntime "github.com/wailsapp/wails/v2/pkg/runtime"

	"omniforge/internal/core/apperr"
	"omniforge/internal/core/applog"
	"omniforge/internal/core/checkpoint"
	"omniforge/internal/core/erofslab"
	"omniforge/internal/core/executil"
	"omniforge/internal/core/imgengine"
	"omniforge/internal/core/pluginhost"
	"omniforge/internal/core/porting"
	"omniforge/internal/core/recipe"
	"omniforge/internal/core/safepath"
	"omniforge/internal/core/scheme"
	"omniforge/internal/core/settings"
	"omniforge/internal/core/sysinfo"
	"omniforge/internal/core/taskqueue"
	"omniforge/internal/core/toolset"
	"omniforge/internal/core/updater"
	"omniforge/internal/core/writelock"
)

// AppVersion is the application version shown in the UI, logs, and diagnostic bundles.
// Official builds inject the release version via -ldflags "-X omniforge/internal/app.AppVersion=<version>".
var AppVersion = "0.0.0-dev"

// Response wraps every frontend-callable API result so errors are always delivered as
// sanitized OF-xxxx PublicError objects without raw Go stack traces (Spec Section 13).
type Response[T any] struct {
	OK    bool                `json:"ok"`
	Data  T                   `json:"data,omitempty"`
	Error *apperr.PublicError `json:"error,omitempty"`
}

func okResp[T any](data T) Response[T] {
	return Response[T]{OK: true, Data: data}
}

func errResp[T any](logger *applog.Logger, tag string, err error) Response[T] {
	if logger != nil {
		ae := logger.LogError(tag, err)
		pub := ae.Public()
		return Response[T]{OK: false, Error: &pub}
	}
	return Response[T]{OK: false, Error: apperr.ToPublic(err)}
}

// BootstrapState is the complete initial state hydrated by the MD3 GUI upon startup.
type BootstrapState struct {
	AppVersion     string                   `json:"appVersion"`
	InstallDir     string                   `json:"installDir"`
	DataRoot       string                   `json:"dataRoot"`
	ConfigPath     string                   `json:"configPath"`
	ActiveLogDir   string                   `json:"activeLogDir"`
	Settings       settings.GlobalSettings  `json:"settings"`
	Effective      settings.EffectiveConfig `json:"effective"`
	BuiltinScheme  settings.LayerOverrides  `json:"builtinScheme"`
	ActiveSchemeID string                   `json:"activeSchemeId,omitempty"`
	SystemTheme    sysinfo.SystemThemeInfo  `json:"systemTheme"`
	ProjectsDisk   *sysinfo.DiskSpaceInfo   `json:"projectsDisk,omitempty"`
	GoVersion      string                   `json:"goVersion"`
	Tasks          []taskqueue.TaskSnapshot `json:"tasks"`
	StartupNotices []string                 `json:"startupNotices,omitempty"`
}

// SelfCheckReport summarizes the results of an asynchronous workspace & core engine diagnostic run.
type SelfCheckReport struct {
	CheckedAt          string `json:"checkedAt"`
	UnicodePathPassed  bool   `json:"unicodePathPassed"`
	UnicodeProbeSHA256 string `json:"unicodeProbeSha256"`
	ProjectsFreeBytes  uint64 `json:"projectsFreeBytes"`
	ProjectsTotalBytes uint64 `json:"projectsTotalBytes"`
	AccentDetected     bool   `json:"accentDetected"`
	AccentSource       string `json:"accentSource"`
	ActiveLogDir       string `json:"activeLogDir"`
}

// projectLockEntry is a reference-counted, context-cancellable per-worktree mutex.
// Keeping refs > 0 while any holder or waiter exists guarantees the entry is never evicted
// while still referenced, eliminating eviction races while still freeing idle keys immediately.
type projectLockEntry struct {
	sem  chan struct{} // buffered cap 1: send = lock, recv = unlock
	refs int           // active holders + waiters; guarded by Service.projectMu
}

// Service is bound to the Wails frontend as window.go.app.Service.
//
// Global lock ordering (MUST be respected everywhere to prevent deadlocks):
//
//	workspaceMu -> { hashMu, wirelessADBMu, recentFilesMu, updateMu, projectMu -> projectLockEntry,
//	                 portingRunMu, batchRunMu, slimRunMu, cpMu, devLog.opMu -> devLog.mu }
//
// Rules:
//  1. Never acquire workspaceMu (RLock or Lock) while holding any inner lock.
//  2. Never hold portingRunMu / batchRunMu / slimRunMu across s.queue.Submit/Cancel calls.
type Service struct {
	workspaceMu       sync.RWMutex
	hashMu            sync.Mutex
	wirelessADBMu     sync.Mutex
	recentFilesMu     sync.Mutex
	projectMu         sync.Mutex
	projectLocks      map[string]*projectLockEntry
	cpMu              sync.Mutex
	cpSeq             uint64
	activeCheckpoints map[string]*activeCheckpointClaim
	taskCheckpoints   map[string]string
	ctxMu             sync.RWMutex
	ctx               context.Context
	cancel            context.CancelFunc

	dataRoot     string
	settingsMgr  *settings.Manager
	schemeStore  *scheme.Store
	recipeStore  *recipe.Store
	portingStore *porting.Store
	portingSnaps *porting.SnapshotStore
	pluginHost   *pluginhost.Host
	logger       *applog.Logger
	queue        *taskqueue.Queue
	runner       *executil.Runner
	tools        *toolset.Manager
	lab          *erofslab.Lab
	images       *imgengine.Engine
	devLog       *deviceLogManager
	checkpoints  *checkpoint.Store

	updateMu           sync.Mutex
	updateApplying     atomic.Bool
	stagedUpdate       *updater.StagedUpdate
	startupNotices     []string
	updateCheckOpts    *updater.CheckOptions
	updateDownloadOpts *updater.DownloadOptions
	updateLauncher     func(updater.ApplyPlan) error
	urlOpener          func(string) error
	mailtoOpener       func(string) error
	fileRevealer       func(string) error
	feedbackAPIBase    string
	feedbackHTTPClient *http.Client
	feedbackSMTPSender func(cfg FeedbackSMTPConfig, to string, rawMsg []byte) error
	appQuitFn          func()
	devLogStreamFn     func(ctx context.Context, serial, filterSpec string, onLine func(string)) error

	portingRunMu         sync.Mutex
	portingActiveBoards  map[string]string // boardID -> taskID ("" while pre-submit reserved)
	portingTaskBoards    map[string]string // taskID -> boardID
	portingCancelPending map[string]bool   // boardID -> cancel requested during pre-submit window

	batchRunMu          sync.Mutex
	activeSchemeBatches map[string]string // batchKey -> taskID

	slimRunMu           sync.Mutex
	activeSlimWorkTrees map[string]string // projectLockKey -> taskID

	trayMu           sync.Mutex
	tray             *systemTray
	windowHidden     atomic.Bool
	windowHiddenAt   atomic.Int64
	hideGen          atomic.Uint64
	forceQuit        atomic.Bool
	minimizeTipShown atomic.Bool
}

// NewService initializes core engines anchored at dataRoot.
func NewService(dataRoot string) (*Service, error) {
	absRoot, err := filepath.Abs(filepath.Clean(dataRoot))
	if err != nil {
		return nil, apperr.Wrap(apperr.CodeInvalidPath, "无法解析程序数据目录路径。", dataRoot, err)
	}
	// Check the complete storage path before updater recovery, logging or config initialization.
	if err := safepath.CheckNoLinks(filepath.Join(absRoot, internalDataDir, "porting-snapshots")); err != nil {
		return nil, apperr.Wrap(apperr.CodeInvalidPath, "数据目录或快照目录包含链接或无法访问，请将 OMNIFORGE_DATA_DIR 设置为可写的真实目录。", absRoot, err)
	}
	if err := os.MkdirAll(absRoot, 0o755); err != nil {
		return nil, apperr.Wrap(apperr.CodeInvalidPath, "无法初始化程序数据目录。", absRoot, err)
	}
	absRoot = sysinfo.ExpandLongPath(absRoot)

	// Run updater crash/interruption recovery BEFORE loading settings.yaml so any rolled-back
	// settings.yaml & schemes/ are loaded immediately. Successful update confirmation & cleanup
	// are deferred to Startup() so backups remain intact if WebView2/GUI fails to initialize.
	var startupNotices []string
	installDirForRecovery := filepath.Dir(absRoot)
	if exePath, exeErr := os.Executable(); exeErr == nil && exePath != "" {
		installDirForRecovery = sysinfo.ExpandLongPath(filepath.Dir(exePath))
	}
	recoveryRep, _ := updater.RecoverInterruptedOnStartup(installDirForRecovery, absRoot, AppVersion)
	if recoveryRep.Notice != "" {
		startupNotices = append(startupNotices, recoveryRep.Notice)
	}

	cfgPath := filepath.Join(absRoot, "config", "settings.yaml")
	mgr, settingsRecovery, err := settings.LoadOrRecover(cfgPath, absRoot)
	if err != nil {
		return nil, err
	}
	if settingsRecovery != nil && settingsRecovery.Message != "" {
		startupNotices = append(startupNotices, settingsRecovery.Message)
	}
	if err := installBuiltinScheme(absRoot); err != nil {
		return nil, err
	}
	schemeStore, err := scheme.NewStore(filepath.Join(absRoot, "schemes"), builtinSchemeDefinitions())
	if err != nil {
		return nil, err
	}
	if badSchemes := schemeStore.ListCorruptedFiles(); len(badSchemes) > 0 {
		startupNotices = append(startupNotices, fmt.Sprintf("已跳过损坏的用户方案文件（%s），其余方案正常加载。", strings.Join(badSchemes, "、")))
	}
	recipeStore, err := recipe.NewStore(filepath.Join(absRoot, "recipes"))
	if err != nil {
		return nil, err
	}
	if badRecipes := recipeStore.ListCorruptedFiles(); len(badRecipes) > 0 {
		startupNotices = append(startupNotices, fmt.Sprintf("已跳过损坏的修改配方文件（%s），其余配方正常加载。", strings.Join(badRecipes, "、")))
	}
	portingStore, err := porting.NewStore(filepath.Join(absRoot, "porting-boards"))
	if err != nil {
		return nil, err
	}
	portingSnaps, err := porting.NewSnapshotStore(filepath.Join(absRoot, internalDataDir, "porting-snapshots"))
	if err != nil {
		return nil, err
	}
	if badBoards := portingStore.ListCorruptedFiles(); len(badBoards) > 0 {
		startupNotices = append(startupNotices, fmt.Sprintf("已跳过损坏的移植看板文件（%s），其余看板正常加载。", strings.Join(badBoards, "、")))
	}
	if active, err := schemeStore.Active(); err == nil && active != nil {
		mgr.SetSchemeOverride(active.Document.Overrides)
	}
	cur := mgr.Get()

	logger, err := applog.New(applog.Config{
		LogDir:       cur.Logging.LogDir,
		MinLevel:     applog.ParseLevel(cur.Logging.Level),
		MaxSizeBytes: int64(cur.Logging.MaxSizeMB) * 1024 * 1024,
		RingCapacity: 6000,
	})
	if err != nil {
		return nil, err
	}

	managedPluginsDir := filepath.Join(absRoot, "plugins")
	_ = os.MkdirAll(managedPluginsDir, 0o755)
	pluginDirs := []string{managedPluginsDir}
	if exePath, exeErr := os.Executable(); exeErr == nil {
		exePlugins := filepath.Join(filepath.Dir(exePath), "plugins")
		pluginDirs = append(pluginDirs, exePlugins)
	}

	svc := &Service{
		dataRoot:             absRoot,
		settingsMgr:          mgr,
		schemeStore:          schemeStore,
		recipeStore:          recipeStore,
		portingStore:         portingStore,
		portingSnaps:         portingSnaps,
		pluginHost:           pluginhost.NewHost(pluginDirs, logger),
		logger:               logger,
		runner:               executil.NewRunner(logger),
		projectLocks:         make(map[string]*projectLockEntry),
		portingActiveBoards:  make(map[string]string),
		portingTaskBoards:    make(map[string]string),
		portingCancelPending: make(map[string]bool),
		activeSchemeBatches:  make(map[string]string),
		activeSlimWorkTrees:  make(map[string]string),
		activeCheckpoints:    make(map[string]*activeCheckpointClaim),
		taskCheckpoints:      make(map[string]string),
		startupNotices:       startupNotices,
	}
	if recoveryRep.LogNote != "" {
		logger.Info("updater", recoveryRep.Notice, recoveryRep.LogNote)
	}
	if settingsRecovery != nil && settingsRecovery.Message != "" {
		logger.Warn("settings", "", settingsRecovery.Message, fmt.Sprintf("backup=%s relocated=%v", settingsRecovery.BackupPath, settingsRecovery.RelocatedFields))
	}
	if badSchemes := schemeStore.ListCorruptedFiles(); len(badSchemes) > 0 {
		logger.Warn("scheme", "", "跳过损坏的用户方案文件", strings.Join(badSchemes, ","))
	}
	if badRecipes := recipeStore.ListCorruptedFiles(); len(badRecipes) > 0 {
		logger.Warn("recipe", "", "跳过损坏的修改配方文件", strings.Join(badRecipes, ","))
	}
	if badBoards := portingStore.ListCorruptedFiles(); len(badBoards) > 0 {
		logger.Warn("porting", "", "跳过损坏的移植看板文件", strings.Join(badBoards, ","))
	}

	svc.tools = toolset.NewManager(logger)
	svc.lab = erofslab.New(logger, svc.tools, svc.runner)
	svc.images = imgengine.New(logger, svc.tools, svc.runner)
	svc.devLog = newDeviceLogManager()
	svc.migrateLegacyInternalDirs()
	if relocatedProjects := svc.relocateMovedProjectRegistries(); relocatedProjects > 0 {
		msg := formatProjectRelocationNotice(relocatedProjects)
		svc.startupNotices = append(svc.startupNotices, msg)
		logger.Info("workspace", msg, fmt.Sprintf("relocated=%d dataRoot=%s", relocatedProjects, absRoot))
	}
	svc.checkpoints = checkpoint.NewStore(filepath.Join(absRoot, checkpointsDir))
	if recovered, rErr := svc.checkpoints.MarkOrphanedInProgressAsInterrupted(); rErr == nil && recovered > 0 {
		logger.Warn("checkpoint", "", fmt.Sprintf("检测到 %d 个上次未完成的断点任务，已标记为可续做状态", recovered), svc.checkpoints.Dir())
	}
	svc.queue = taskqueue.New(2, logger, func(snap taskqueue.TaskSnapshot) {
		svc.onTaskSnapshot(snap)
		svc.emitEvent("task:updated", snap)
	})

	bootCfg := mgr.Get()
	logger.Info(
		"boot",
		fmt.Sprintf("OmniForge 核心服务已启动 (v%s)", AppVersion),
		fmt.Sprintf("os=%s/%s cpus=%d go=%s\ndataRoot=%s\nconfig=%s\nprojectsDir=%s\nlogDir=%s level=%s maxSizeMB=%d\npluginDirs=%v",
			runtime.GOOS, runtime.GOARCH, runtime.NumCPU(), runtime.Version(),
			absRoot, cfgPath, bootCfg.Paths.ProjectsDir, bootCfg.Logging.LogDir, bootCfg.Logging.Level, bootCfg.Logging.MaxSizeMB, pluginDirs),
	)
	return svc, nil
}

// Startup is invoked by Wails when the WebView2 runtime context is ready.
func (s *Service) Startup(ctx context.Context) {
	subCtx, cancel := context.WithCancel(ctx)
	s.ctxMu.Lock()
	s.ctx = ctx
	s.cancel = cancel
	s.ctxMu.Unlock()

	// Forward live application log entries in throttled batches (every 120ms) per Spec Section 7
	// so bursts of logs never cause per-line DOM redraws or UI jank.
	logCh, unsub := s.logger.Subscribe(1024)
	go func() {
		defer unsub()
		ticker := time.NewTicker(120 * time.Millisecond)
		defer ticker.Stop()

		batch := make([]applog.Entry, 0, 128)
		flush := func() {
			if len(batch) == 0 {
				return
			}
			out := make([]applog.Entry, len(batch))
			copy(out, batch)
			batch = batch[:0]
			s.emitEvent("applog:batch", out)
		}

		for {
			select {
			case <-subCtx.Done():
				return
			case entry, ok := <-logCh:
				if !ok {
					flush()
					return
				}
				batch = append(batch, entry)
				if len(batch) >= 200 {
					flush()
				}
			case <-ticker.C:
				flush()
			}
		}
	}()

	wailsruntime.OnFileDrop(ctx, func(x, y int, paths []string) {
		s.handleDroppedFiles(paths)
	})

	// Confirm pending update ONLY once Wails WebView2 desktop shell is up and running.
	if confirmRep, _ := updater.ConfirmUpdateIfReady(s.resolveInstallDir(), s.dataRoot, AppVersion); confirmRep.Action != "" {
		if confirmRep.LogNote != "" {
			s.logger.Info("updater", confirmRep.Notice, confirmRep.LogNote)
		}
		if confirmRep.Notice != "" {
			s.updateMu.Lock()
			s.startupNotices = append(s.startupNotices, confirmRep.Notice)
			s.updateMu.Unlock()
		}
	}

	s.initSystemTray()
	s.logger.Info("gui", "Wails WebView2 桌面视图已就绪", "MD3 Monet shell connected")
}

// Shutdown gracefully stops background workers and flushes application logs on exit.
func (s *Service) Shutdown(_ context.Context) {
	s.closeSystemTray()
	if s.logger != nil {
		s.logger.Info("boot", "正在关闭 OmniForge 后台任务队列与日志服务", "")
	}
	s.ctxMu.RLock()
	cancel := s.cancel
	s.ctxMu.RUnlock()
	if cancel != nil {
		cancel()
	}
	if s.devLog != nil {
		s.devLog.stop()
	}
	// Release/avoid holding workspaceMu across queue.Shutdown() so in-flight porting_run /
	// scheme_run workers that lock workspaceMu on exit never AB-BA deadlock with Shutdown.
	if s.queue != nil {
		s.queue.Shutdown()
	}
	s.workspaceMu.Lock()
	defer s.workspaceMu.Unlock()
	if s.logger != nil {
		_ = s.logger.Close()
	}
}

// GetBootstrapState returns the initial state snapshot for the frontend.
func (s *Service) GetBootstrapState() Response[BootstrapState] {
	s.workspaceMu.RLock()
	defer s.workspaceMu.RUnlock()
	return okResp(s.buildBootstrapState())
}

// RefreshSystemTheme re-queries Windows 11 DWM accent color & dark/light theme status live.
func (s *Service) RefreshSystemTheme() Response[sysinfo.SystemThemeInfo] {
	th := sysinfo.ReadSystemTheme()
	s.logger.Debug("sysinfo", "已刷新系统主题与强调色状态", fmt.Sprintf("accentAvailable=%v hex=%s dark=%v", th.AccentAvailable, th.AccentHex, th.SystemIsDark))
	return okResp(th)
}

// projectLockKey normalizes relative, absolute, short-name, case-variant, and symlink/junction
// paths (including non-existent leaves whose parent is a symlink) into one canonical lock key.
func projectLockKey(workTree string) string {
	key, err := checkedProjectKey(workTree)
	if err != nil {
		// Non-writing callers also use this key for display and deduplication.
		return pathIdentity(strings.TrimSpace(workTree))
	}
	return key
}

func checkedProjectKey(workTree string) (string, error) {
	path := strings.TrimSpace(workTree)
	if path == "" {
		return "", nil
	}
	physical, err := safepath.ResolveForLock(path)
	if err != nil {
		return "", apperr.Wrap(apperr.CodeInvalidPath, "无法确认项目的实际路径，已停止写入。", path, err)
	}
	return pathIdentity(physical), nil
}

func (s *Service) releaseProjectLockRef(key string, entry *projectLockEntry) {
	s.projectMu.Lock()
	entry.refs--
	if entry.refs <= 0 && s.projectLocks[key] == entry {
		delete(s.projectLocks, key)
	}
	s.projectMu.Unlock()
}

// lockProject serializes mutating operations and repacks targeting the same unpacked partition worktree.
func (s *Service) lockProjectForWrite(workTree string) (func(), error) {
	return s.lockProjectContext(context.Background(), workTree)
}

func (s *Service) lockProjectContext(ctx context.Context, workTree string) (func(), error) {
	key, err := checkedProjectKey(workTree)
	if err != nil {
		return func() {}, err
	}
	return s.lockProjectKey(ctx, key)
}

func (s *Service) lockProjectKey(ctx context.Context, key string) (func(), error) {
	s.projectMu.Lock()
	if s.projectLocks == nil {
		s.projectLocks = make(map[string]*projectLockEntry)
	}
	entry, ok := s.projectLocks[key]
	if !ok {
		entry = &projectLockEntry{sem: make(chan struct{}, 1)}
		s.projectLocks[key] = entry
	}
	entry.refs++
	s.projectMu.Unlock()

	if ctx == nil {
		entry.sem <- struct{}{}
	} else {
		if err := ctx.Err(); err != nil {
			s.releaseProjectLockRef(key, entry)
			return func() {}, err
		}
		select {
		case entry.sem <- struct{}{}:
		case <-ctx.Done():
			s.releaseProjectLockRef(key, entry)
			return func() {}, ctx.Err()
		}
	}

	// Keep the local queue (and context cancellation), then exclude other
	// instances for this user, regardless of their configured data directory.
	releaseFile := func() {}
	if key != "" {
		dir, err := os.UserCacheDir()
		if err == nil {
			name := fmt.Sprintf("%x.lock", sha256.Sum256([]byte(key)))
			releaseFile, err = writelock.Acquire(filepath.Join(dir, "OmniForge", "project-locks", name), key)
		}
		if err != nil {
			<-entry.sem
			s.releaseProjectLockRef(key, entry)
			return func() {}, err
		}
	}
	var once sync.Once
	return func() {
		once.Do(func() {
			releaseFile()
			<-entry.sem
			s.releaseProjectLockRef(key, entry)
		})
	}, nil
}

// lockProjectContexts acquires project locks for multiple worktree/output roots in canonical sorted
// key order (deduplicating aliases) to prevent AB-BA deadlocks when an operation touches multiple roots.
func (s *Service) lockProjectContexts(ctx context.Context, targets []string) (func(), error) {
	seen := make(map[string]bool, len(targets))
	keys := make([]string, 0, len(targets))
	for _, raw := range targets {
		if strings.TrimSpace(raw) == "" {
			continue
		}
		k, err := checkedProjectKey(raw)
		if err != nil {
			return func() {}, err
		}
		if !seen[k] {
			seen[k] = true
			keys = append(keys, k)
		}
	}
	if len(keys) == 0 {
		return func() {}, nil
	}
	sort.Strings(keys)
	unlocks := make([]func(), 0, len(keys))
	releaseAll := func() {
		for i := len(unlocks) - 1; i >= 0; i-- {
			unlocks[i]()
		}
	}
	for _, k := range keys {
		u, err := s.lockProjectKey(ctx, k)
		if err != nil {
			releaseAll()
			return func() {}, err
		}
		unlocks = append(unlocks, u)
	}
	var once sync.Once
	return func() { once.Do(releaseAll) }, nil
}

// UpdateSettings validates, persists, and immediately applies new GlobalSettings without restart.
func (s *Service) UpdateSettings(next settings.GlobalSettings) Response[BootstrapState] {
	s.workspaceMu.Lock()
	defer s.workspaceMu.Unlock()
	prev := s.settingsMgr.Get()
	saved, err := s.settingsMgr.Update(next)
	if err != nil {
		return errResp[BootstrapState](s.logger, "settings", err)
	}
	if logErr := s.logger.UpdateConfig(
		saved.Logging.LogDir,
		applog.ParseLevel(saved.Logging.Level),
		int64(saved.Logging.MaxSizeMB)*1024*1024,
	); logErr != nil {
		_, _ = s.settingsMgr.Update(prev)
		return errResp[BootstrapState](s.logger, "settings", logErr)
	}
	s.logger.Info("settings", "全局设置已更新并即时生效", fmt.Sprintf("theme=%s seedSrc=%s logLevel=%s", saved.Appearance.ThemeMode, saved.Appearance.SeedColorSource, saved.Logging.Level))
	state := s.buildBootstrapState()
	s.emitEvent("settings:changed", state)
	return okResp(state)
}

// ResetSettings restores factory defaults, updates runtime services immediately, and returns the new state.
func (s *Service) ResetSettings() Response[BootstrapState] {
	s.workspaceMu.Lock()
	defer s.workspaceMu.Unlock()
	return s.resetSettings()
}

func (s *Service) resetSettings() Response[BootstrapState] {
	prev := s.settingsMgr.Get()
	saved, err := s.settingsMgr.ResetDefaults()
	if err != nil {
		return errResp[BootstrapState](s.logger, "settings", err)
	}
	logErr := s.logger.UpdateConfig(
		saved.Logging.LogDir,
		applog.ParseLevel(saved.Logging.Level),
		int64(saved.Logging.MaxSizeMB)*1024*1024,
	)
	if logErr != nil {
		_, _ = s.settingsMgr.Update(prev)
		return errResp[BootstrapState](s.logger, "settings", logErr)
	}
	s.settingsMgr.SetActiveOverrides(nil, nil)
	s.logger.Info("settings", "已恢复全局默认设置", fmt.Sprintf("configPath=%s", s.settingsMgr.ConfigPath()))
	state := s.buildBootstrapState()
	s.emitEvent("settings:changed", state)
	return okResp(state)
}

// SetLayerOverrides updates active Scheme / Project overrides to demonstrate & inspect 3-tier priority resolution.
func (s *Service) SetLayerOverrides(scheme *settings.LayerOverrides, project *settings.LayerOverrides) Response[settings.EffectiveConfig] {
	s.workspaceMu.RLock()
	defer s.workspaceMu.RUnlock()
	s.settingsMgr.SetActiveOverrides(scheme, project)
	eff := s.settingsMgr.GetEffective()
	s.logger.Debug("settings", "参数覆盖层已重算（工程内临时改动 > 当前方案 > 全局设置）", fmt.Sprintf("compression=%d(%s) format=%s(%s)", eff.CompressionLevel.Value, eff.CompressionLevel.Source, eff.OutputFormat.Value, eff.OutputFormat.Source))
	return okResp(eff)
}

// QueryAppLogs filters entries in the application log service.
func (s *Service) QueryAppLogs(filter applog.Filter) Response[[]applog.Entry] {
	entries, err := s.logger.Query(filter)
	if err != nil {
		return errResp[[]applog.Entry](s.logger, "applog", err)
	}
	return okResp(entries)
}

// ExportAppLogsDialog prompts the user with a native Windows Save File dialog and exports matching logs.
func (s *Service) ExportAppLogsDialog(filter applog.Filter) Response[string] {
	ctx := s.wailsCtx()
	if ctx == nil {
		return errResp[string](s.logger, "applog", apperr.New(apperr.CodeInternalError, "桌面窗口上下文尚未就绪。", "nil wails context"))
	}
	probeFilter := filter
	probeFilter.Limit = 1
	if matched, qErr := s.logger.Query(probeFilter); qErr != nil {
		return errResp[string](s.logger, "applog", qErr)
	} else if len(matched) == 0 {
		return errResp[string](s.logger, "applog", apperr.New(apperr.CodeFileNotFound, "当前筛选条件下没有可导出的程序运行日志。", ""))
	}
	defaultName := fmt.Sprintf("omniforge-logs-%s.log", time.Now().Format("20060102-150405"))
	chosen, err := wailsruntime.SaveFileDialog(ctx, wailsruntime.SaveDialogOptions{
		Title:           "导出程序运行日志",
		DefaultFilename: defaultName,
		Filters: []wailsruntime.FileFilter{
			{DisplayName: "日志文件 (*.log; *.txt)", Pattern: "*.log;*.txt"},
		},
	})
	if err != nil {
		return errResp[string](s.logger, "applog", apperr.Wrap(apperr.CodeLogPersistFailed, "打开保存文件对话框失败。", "", err))
	}
	if strings.TrimSpace(chosen) == "" {
		return okResp("") // User cancelled dialog cleanly
	}
	count, expErr := s.logger.ExportToFile(chosen, filter)
	if expErr != nil {
		return errResp[string](s.logger, "applog", expErr)
	}
	s.logger.Info("applog", fmt.Sprintf("已导出 %d 条程序运行日志", count), fmt.Sprintf("dest=%s", chosen))
	return okResp(chosen)
}

// PickDirectoryDialog opens a native folder picker (supporting Chinese & space paths).
func (s *Service) PickDirectoryDialog(title, currentPath string) Response[string] {
	ctx := s.wailsCtx()
	if ctx == nil {
		return errResp[string](s.logger, "gui", apperr.New(apperr.CodeInternalError, "桌面窗口上下文尚未就绪。", "nil wails context"))
	}
	defaultDir := strings.TrimSpace(currentPath)
	if st, err := os.Stat(defaultDir); err != nil || !st.IsDir() {
		defaultDir = ""
	}
	chosen, err := wailsruntime.OpenDirectoryDialog(ctx, wailsruntime.OpenDialogOptions{
		Title:            title,
		DefaultDirectory: defaultDir,
	})
	if err != nil {
		return errResp[string](s.logger, "gui", apperr.Wrap(apperr.CodeInvalidPath, "打开目录选择对话框失败。", "", err))
	}
	return okResp(strings.TrimSpace(chosen))
}

// OpenLogDirectory opens the current application log directory in Windows Explorer.
func (s *Service) OpenLogDirectory() Response[string] {
	dir := s.logger.LogDir()
	if err := sysinfo.OpenFolderInExplorer(dir); err != nil {
		return errResp[string](s.logger, "sysinfo", err)
	}
	s.logger.Info("sysinfo", "资源管理器已接受打开程序日志目录的请求", fmt.Sprintf("dir=%s", dir))
	return okResp(dir)
}

// OpenDirectory opens an arbitrary configured directory (e.g. projects or tools runtime dir) in Windows Explorer.
func (s *Service) OpenDirectory(dirPath string) Response[string] {
	return s.requestOpenDirectory(dirPath, sysinfo.OpenFolderInExplorer)
}

func (s *Service) OpenExistingDirectory(dirPath string) Response[string] {
	return s.requestOpenDirectory(dirPath, sysinfo.OpenExistingFolderInExplorer)
}

func (s *Service) requestOpenDirectory(dirPath string, open func(string) error) Response[string] {
	if err := open(dirPath); err != nil {
		return errResp[string](s.logger, "sysinfo", err)
	}
	s.logger.Info("sysinfo", "资源管理器已接受打开目录的请求", fmt.Sprintf("dir=%s", dirPath))
	return okResp(dirPath)
}

// QueryDiskSpace inspects free and total disk capacity for any target directory.
func (s *Service) QueryDiskSpace(dirPath string) Response[sysinfo.DiskSpaceInfo] {
	if strings.TrimSpace(dirPath) == "" {
		return errResp[sysinfo.DiskSpaceInfo](s.logger, "sysinfo", apperr.New(apperr.CodeInvalidPath, "目标目录路径不能为空。", ""))
	}
	ds, err := sysinfo.QueryDiskSpace(dirPath)
	if err != nil {
		return errResp[sysinfo.DiskSpaceInfo](s.logger, "sysinfo", err)
	}
	return okResp(ds)
}

// GetTasks returns snapshots of all background tasks (newest first).
func (s *Service) GetTasks() Response[[]taskqueue.TaskSnapshot] {
	return okResp(s.queue.List())
}

// CancelTask cancels a queued or running background task by ID.
func (s *Service) CancelTask(taskID string) Response[bool] {
	if err := s.queue.Cancel(taskID); err != nil {
		return errResp[bool](s.logger, "taskqueue", err)
	}
	s.handleQueuedCheckpointCancel(taskID)
	return okResp(true)
}

// RunFoundationSelfCheck submits a real asynchronous diagnostic job into the task queue
// to verify Unicode+space I/O, disk space inspection, system theme status, and progress event streaming.
func (s *Service) RunFoundationSelfCheck() Response[string] {
	s.workspaceMu.RLock()
	defer s.workspaceMu.RUnlock()
	cur := s.settingsMgr.Get()
	taskID, err := s.queue.Submit("self_check", "基础环境与中文空格路径自检", func(ctx context.Context, rep taskqueue.Reporter) (any, error) {
		rep.Report(15, "正在校验中文与空格路径流式读写...")
		probeRoot, err := s.ensureInternalDir("temp_probe")
		if err != nil {
			return nil, apperr.Wrap(apperr.CodeInvalidPath, "创建中文空格自检根目录失败。", filepath.Join(s.dataRoot, internalDataDir, "temp_probe"), err)
		}
		runDir, err := os.MkdirTemp(probeRoot, "自检-*")
		if err != nil {
			return nil, apperr.Wrap(apperr.CodeInvalidPath, "创建独立自检目录失败。", probeRoot, err)
		}
		defer os.RemoveAll(runDir)
		probeDir := filepath.Join(runDir, "中文 空格 路径校验 目录")
		if err := os.MkdirAll(probeDir, 0o755); err != nil {
			return nil, apperr.Wrap(apperr.CodeInvalidPath, "创建中文空格自检目录失败。", probeDir, err)
		}

		probeFile := filepath.Join(probeDir, "只读封存 样本_v1.bin")
		payload := []byte("OmniForge Unicode & Space Path Integrity Probe - 2026\n")
		if err := os.WriteFile(probeFile, payload, 0o644); err != nil {
			return nil, apperr.Wrap(apperr.CodeStateSaveFailed, "写入中文空格自检文件失败。", probeFile, err)
		}

		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(140 * time.Millisecond):
		}

		rep.Report(50, "正在校验流式 SHA-256 与工程目录磁盘空间...")
		f, err := os.Open(probeFile)
		if err != nil {
			return nil, apperr.Wrap(apperr.CodeFileNotFound, "重新打开中文空格自检文件失败。", probeFile, err)
		}
		hasher := sha256.New()
		buf := make([]byte, 32*1024)
		for {
			n, rErr := f.Read(buf)
			if n > 0 {
				hasher.Write(buf[:n])
			}
			if rErr != nil {
				if errors.Is(rErr, io.EOF) {
					break
				}
				_ = f.Close()
				return nil, apperr.Wrap(apperr.CodeCorruptedInput, "读取中文空格自检文件失败。", probeFile, rErr)
			}
		}
		_ = f.Close()
		digest := hex.EncodeToString(hasher.Sum(nil))

		ds, err := sysinfo.QueryDiskSpace(cur.Paths.ProjectsDir)
		if err != nil {
			return nil, err
		}

		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(140 * time.Millisecond):
		}

		rep.Report(85, "正在读取系统强调色与核对日志服务状态...")
		theme := sysinfo.ReadSystemTheme()

		report := SelfCheckReport{
			CheckedAt:          time.Now().Format("2006-01-02 15:04:05"),
			UnicodePathPassed:  true,
			UnicodeProbeSHA256: digest[:16],
			ProjectsFreeBytes:  ds.FreeBytes,
			ProjectsTotalBytes: ds.TotalBytes,
			AccentDetected:     theme.AccentAvailable,
			AccentSource:       theme.AccentSource,
			ActiveLogDir:       s.logger.LogDir(),
		}
		s.logger.Info("selfcheck", "基础环境自检通过", fmt.Sprintf("sha256_prefix=%s freeGiB=%.2f accent=%s", report.UnicodeProbeSHA256, float64(ds.FreeBytes)/(1024*1024*1024), theme.AccentSource))
		return report, nil
	})
	if err != nil {
		return errResp[string](s.logger, "selfcheck", err)
	}
	return okResp(taskID)
}

func (s *Service) buildBootstrapState() BootstrapState {
	cur := s.settingsMgr.Get()
	eff := s.settingsMgr.GetEffective()
	theme := sysinfo.ReadSystemTheme()
	var diskPtr *sysinfo.DiskSpaceInfo
	if ds, err := sysinfo.QueryDiskSpace(cur.Paths.ProjectsDir); err == nil {
		diskPtr = &ds
	}
	var activeSchemeID string
	if s.schemeStore != nil {
		if active, err := s.schemeStore.Active(); err == nil && active != nil {
			activeSchemeID = active.ID
		}
	}
	s.updateMu.Lock()
	notices := append([]string(nil), s.startupNotices...)
	s.updateMu.Unlock()
	return BootstrapState{
		AppVersion:     AppVersion,
		InstallDir:     s.resolveInstallDir(),
		DataRoot:       s.dataRoot,
		ConfigPath:     s.settingsMgr.ConfigPath(),
		ActiveLogDir:   s.logger.LogDir(),
		Settings:       cur,
		Effective:      eff,
		BuiltinScheme:  readBuiltinScheme(s.dataRoot),
		ActiveSchemeID: activeSchemeID,
		SystemTheme:    theme,
		ProjectsDisk:   diskPtr,
		GoVersion:      runtime.Version(),
		Tasks:          s.queue.List(),
		StartupNotices: notices,
	}
}

func (s *Service) wailsCtx() context.Context {
	s.ctxMu.RLock()
	defer s.ctxMu.RUnlock()
	return s.ctx
}

func (s *Service) emitEvent(name string, payload any) {
	ctx := s.wailsCtx()
	if ctx != nil {
		wailsruntime.EventsEmit(ctx, name, payload)
	}
}
