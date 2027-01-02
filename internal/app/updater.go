package app

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	wailsruntime "github.com/wailsapp/wails/v2/pkg/runtime"

	"omniforge/internal/core/apperr"
	"omniforge/internal/core/sysinfo"
	"omniforge/internal/core/taskqueue"
	"omniforge/internal/core/updater"
)

func (s *Service) resolveInstallDir() string {
	exePath, err := os.Executable()
	if err != nil || exePath == "" {
		return filepath.Dir(s.dataRoot)
	}
	return sysinfo.ExpandLongPath(filepath.Dir(exePath))
}

// CheckForUpdates queries GitHub Releases for the latest OmniForge release and compares
// it with the running AppVersion.
func (s *Service) CheckForUpdates() Response[updater.CheckResult] {
	ctx, cancel := context.WithTimeout(context.Background(), updater.DefaultCheckTimeout)
	defer cancel()

	opts := updater.CheckOptions{
		CurrentVersion: AppVersion,
	}
	s.updateMu.Lock()
	if s.updateCheckOpts != nil {
		opts = *s.updateCheckOpts
		if opts.CurrentVersion == "" {
			opts.CurrentVersion = AppVersion
		}
	}
	s.updateMu.Unlock()

	res, err := updater.CheckLatest(ctx, opts)
	if err != nil {
		return errResp[updater.CheckResult](s.logger, "updater", err)
	}
	s.logger.Info(
		"updater",
		fmt.Sprintf("检查更新完成：当前 v%s，最新 %s（可更新=%v）", res.CurrentVersion, res.LatestTag, res.UpdateAvailable),
		fmt.Sprintf("asset=%s size=%d releaseUrl=%s", res.AssetName, res.AssetSizeBytes, res.ReleaseURL),
	)
	return okResp(res)
}

// DownloadUpdate submits an asynchronous task that downloads the release zip and SHA256SUMS.txt,
// verifies SHA-256 integrity, and stages OmniForge.exe + plugins/ into OmniForge_Data/.internal/update_staging.
func (s *Service) DownloadUpdate(req updater.DownloadRequest) Response[string] {
	s.workspaceMu.RLock()
	defer s.workspaceMu.RUnlock()

	if strings.TrimSpace(req.AssetDownloadURL) == "" || strings.TrimSpace(req.ChecksumsURL) == "" || strings.TrimSpace(req.AssetName) == "" {
		return errResp[string](s.logger, "updater", apperr.New(apperr.CodeInvalidPath, "更新下载参数不完整（缺少更新包或校验文件地址），请先执行检查更新。", ""))
	}

	s.updateMu.Lock()
	defer s.updateMu.Unlock()

	for _, t := range s.queue.List() {
		if t.Kind == "app_update" && (t.Status == taskqueue.StatusRunning || t.Status == taskqueue.StatusQueued) {
			return errResp[string](
				s.logger,
				"updater",
				apperr.New(apperr.CodeBlocked, "已有更新下载任务正在进行，请等待完成或取消后再试。", t.ID),
			)
		}
	}

	stagingDir, err := s.ensureInternalDir("update_staging")
	if err != nil {
		return errResp[string](s.logger, "updater", apperr.Wrap(apperr.CodeInvalidPath, "无法初始化更新暂存目录。", "update_staging", err))
	}

	installDir := s.resolveInstallDir()
	// Precheck target write permission and 3x disk space synchronously BEFORE submitting download task.
	if preErr := updater.PrecheckInstallTarget(installDir, stagingDir, req.ExpectedSize); preErr != nil {
		return errResp[string](s.logger, "updater", preErr)
	}

	// Clear any previously staged update in memory and remove stale update_state.json so a failed
	// download does not leave an old phase=verified marker blocking staging cleanup (BUG-022).
	s.stagedUpdate = nil
	_ = os.Remove(updater.StateFilePath(stagingDir))

	title := "下载并校验 OmniForge 更新包"
	if req.Tag != "" {
		title = fmt.Sprintf("下载并校验 OmniForge %s 更新包", req.Tag)
	}

	taskID, err := s.queue.Submit("app_update", title, func(ctx context.Context, rep taskqueue.Reporter) (any, error) {
		opts := updater.DownloadOptions{
			InstallDir:     installDir,
			DataRoot:       s.dataRoot,
			StagingRoot:    stagingDir,
			CurrentVersion: AppVersion,
		}
		s.updateMu.Lock()
		if s.updateDownloadOpts != nil {
			opts = *s.updateDownloadOpts
			if opts.InstallDir == "" {
				opts.InstallDir = installDir
			}
			if opts.DataRoot == "" {
				opts.DataRoot = s.dataRoot
			}
			if opts.StagingRoot == "" {
				opts.StagingRoot = stagingDir
			}
			if opts.CurrentVersion == "" {
				opts.CurrentVersion = AppVersion
			}
		}
		s.updateMu.Unlock()

		staged, err := updater.DownloadAndStage(ctx, req, opts, func(p updater.DownloadProgress) {
			rep.Report(p.Percent, p.StageText)
		})
		if err != nil {
			return nil, err
		}

		s.updateMu.Lock()
		s.stagedUpdate = staged
		s.updateMu.Unlock()

		s.logger.Info(
			"updater",
			fmt.Sprintf("更新包 %s 已下载并通过 SHA-256 校验", staged.Tag),
			fmt.Sprintf("sha256=%s files=%d plugins=%v extractDir=%s", staged.ActualSHA256, staged.FileCount, staged.PluginFiles, staged.ExtractDir),
		)
		return staged, nil
	})
	if err != nil {
		return errResp[string](s.logger, "updater", err)
	}
	return okResp(taskID)
}

// GetStagedUpdate returns the currently staged and verified update, if any.
func (s *Service) GetStagedUpdate() Response[*updater.StagedUpdate] {
	s.updateMu.Lock()
	staged := s.stagedUpdate
	s.updateMu.Unlock()
	if staged == nil {
		return okResp[*updater.StagedUpdate](nil)
	}
	if _, err := os.Stat(filepath.Join(staged.ExtractDir, "OmniForge.exe")); err != nil {
		s.updateMu.Lock()
		s.stagedUpdate = nil
		s.updateMu.Unlock()
		return okResp[*updater.StagedUpdate](nil)
	}
	cp := *staged
	cp.PluginFiles = append([]string(nil), staged.PluginFiles...)
	return okResp(&cp)
}

// updatePostQuitResetDelay controls how long ApplyStagedUpdate waits after requesting app quit
// before resetting updateApplying if the process is still alive (overridable in tests).
var updatePostQuitResetDelay = 5 * time.Second

// ApplyStagedUpdate launches the detached in-place update script (which replaces ONLY OmniForge.exe
// and bundled plugins/, leaving OmniForge_Data and all projects intact) and quits the current app.
func (s *Service) ApplyStagedUpdate() Response[bool] {
	if !s.updateApplying.CompareAndSwap(false, true) {
		return errResp[bool](s.logger, "updater", apperr.New(apperr.CodeBlocked, "更新安装脚本正在启动，请勿重复点击。", ""))
	}
	started := false
	defer func() {
		if !started {
			s.updateApplying.Store(false)
		}
	}()

	s.workspaceMu.Lock()
	defer s.workspaceMu.Unlock()

	for _, t := range s.queue.List() {
		if t.Status == taskqueue.StatusRunning || t.Status == taskqueue.StatusQueued {
			return errResp[bool](
				s.logger,
				"updater",
				apperr.New(apperr.CodeBlocked, fmt.Sprintf("当前仍有后台任务「%s」在运行，请等待完成或取消后再安装更新。", t.Title), t.ID),
			)
		}
	}

	s.updateMu.Lock()
	staged := s.stagedUpdate
	launcher := s.updateLauncher
	quitFn := s.appQuitFn
	s.updateMu.Unlock()

	if staged == nil {
		return errResp[bool](s.logger, "updater", apperr.New(apperr.CodeContextMissing, "尚未下载并校验更新包，请先点击下载更新。", "stagedUpdate is nil"))
	}

	installDir := s.resolveInstallDir()
	plan, err := updater.PrepareApplyPlan(installDir, s.dataRoot, staged, AppVersion, os.Getpid(), false)
	if err != nil {
		return errResp[bool](s.logger, "updater", err)
	}

	if launcher == nil {
		launcher = updater.LaunchInPlaceApply
	}
	if err := launcher(plan); err != nil {
		return errResp[bool](s.logger, "updater", err)
	}
	started = true

	s.logger.Info(
		"updater",
		fmt.Sprintf("已启动原地更新脚本（目标版本 %s），即将退出程序并自动重启", staged.Tag),
		fmt.Sprintf("installDir=%s dataRoot=%s script=%s", plan.InstallDir, plan.DataRoot, plan.ScriptPath),
	)

	go func() {
		time.Sleep(250 * time.Millisecond)
		s.forceQuit.Store(true)
		if quitFn != nil {
			quitFn()
		} else if ctx := s.wailsCtx(); ctx != nil {
			wailsruntime.Quit(ctx)
		}
		// If the process is still alive after the quit attempt (e.g. Wails quit failed or was vetoed),
		// reset updateApplying & forceQuit so the user can retry applying the update.
		resetDelay := updatePostQuitResetDelay
		if resetDelay <= 0 {
			resetDelay = 5 * time.Second
		}
		time.Sleep(resetDelay)
		s.forceQuit.Store(false)
		s.updateApplying.Store(false)
		s.logger.Warn("updater", apperr.CodeBlocked, "原地更新触发退出后主进程仍在运行，已复位更新状态以便重试。", "")
	}()

	return okResp(true)
}

// OpenExternalURL validates an HTTPS URL and opens it in the user's default system browser.
func (s *Service) OpenExternalURL(rawURL string) Response[string] {
	validURL, err := updater.ValidateExternalURL(rawURL)
	if err != nil {
		return errResp[string](s.logger, "updater", err)
	}
	s.updateMu.Lock()
	opener := s.urlOpener
	s.updateMu.Unlock()

	if opener != nil {
		if err := opener(validURL); err != nil {
			return errResp[string](s.logger, "updater", err)
		}
		return okResp(validURL)
	}

	ctx := s.wailsCtx()
	if ctx == nil {
		return errResp[string](s.logger, "updater", apperr.New(apperr.CodeInternalError, "桌面窗口上下文尚未就绪，无法打开浏览器链接。", validURL))
	}
	wailsruntime.BrowserOpenURL(ctx, validURL)
	s.logger.Info("updater", "已在默认浏览器中打开外部链接", validURL)
	return okResp(validURL)
}

// OpenAppDirectory opens the folder containing OmniForge.exe in Windows File Explorer.
func (s *Service) OpenAppDirectory() Response[string] {
	dir := s.resolveInstallDir()
	return s.requestOpenDirectory(dir, sysinfo.OpenFolderInExplorer)
}
