package app

import (
	"context"
	"fmt"
	"strings"

	wailsruntime "github.com/wailsapp/wails/v2/pkg/runtime"

	"omniforge/internal/core/apperr"
	"omniforge/internal/core/settings"
	"omniforge/internal/core/sysinfo"
	"omniforge/internal/core/taskqueue"
)

// AppWindowTitle is the Win32 top-level window title shared by main.go and Service visibility helpers.
const AppWindowTitle = "OmniForge 安卓改包工作台"

// CloseRequestEvent is emitted to the frontend when clicking close (X) or Tray Exit requires user choice.
type CloseRequestEvent struct {
	Reason           string   `json:"reason"` // close_ask | busy_exit
	ActiveTasks      int      `json:"activeTasks"`
	ActiveTaskTitles []string `json:"activeTaskTitles,omitempty"`
	FromTray         bool     `json:"fromTray,omitempty"`
}

func (s *Service) activeTasksSummary() (int, []string) {
	if s.queue == nil {
		return 0, nil
	}
	var titles []string
	for _, t := range s.queue.List() {
		if t.Status == taskqueue.StatusRunning || t.Status == taskqueue.StatusQueued {
			titles = append(titles, t.Title)
		}
	}
	return len(titles), titles
}

func (s *Service) isWindowHidden() bool {
	if s.windowHidden.Load() {
		// Cross-check real Win32 visibility in case a second instance woke the window via FocusExistingWindow.
		if sysinfo.IsWindowVisibleByTitle(AppWindowTitle) {
			s.windowHidden.Store(false)
			return false
		}
		return true
	}
	return false
}

func (s *Service) initSystemTray() {
	s.trayMu.Lock()
	if s.tray != nil {
		s.trayMu.Unlock()
		return
	}
	s.trayMu.Unlock()

	tray := startSystemTray(fmt.Sprintf("OmniForge v%s", AppVersion), trayCallbacks{
		StatusLine: func() string {
			cnt, _ := s.activeTasksSummary()
			if cnt > 0 {
				return fmt.Sprintf("OmniForge v%s · 后台运行中 (%d 项任务)", AppVersion, cnt)
			}
			return fmt.Sprintf("OmniForge v%s · 空闲", AppVersion)
		},
		IsWindowHidden: func() bool {
			return s.isWindowHidden()
		},
		OnShowWindow: func() {
			s.ShowMainWindow()
		},
		OnHideWindow: func() {
			s.HideToTray()
		},
		OnCheckUpdates: func() {
			s.ShowMainWindow()
			s.emitEvent("tray:action", "check_updates")
		},
		OnOpenDataDir: func() {
			_ = s.OpenDirectory(s.dataRoot)
		},
		OnRequestExit: func() {
			s.requestExitFromTray()
		},
	})
	if tray == nil {
		return
	}
	s.trayMu.Lock()
	s.tray = tray
	s.trayMu.Unlock()
	s.logger.Info("gui", "系统托盘图标已就绪", "Windows Shell_NotifyIcon")
}

func (s *Service) closeSystemTray() {
	s.trayMu.Lock()
	tray := s.tray
	s.tray = nil
	s.trayMu.Unlock()
	if tray != nil {
		tray.Close()
	}
}

func (s *Service) updateTrayForTask(snap taskqueue.TaskSnapshot) {
	s.trayMu.Lock()
	tray := s.tray
	s.trayMu.Unlock()
	if tray == nil {
		return
	}

	cnt, _ := s.activeTasksSummary()
	if cnt > 0 {
		stage := strings.TrimSpace(snap.StageText)
		if stage == "" {
			stage = snap.Title
		}
		tray.SetTooltip(fmt.Sprintf("OmniForge · 运行中 (%d): %s %.0f%%", cnt, stage, snap.Percent))
	} else {
		tray.SetTooltip(fmt.Sprintf("OmniForge v%s · 就绪", AppVersion))
	}

	if snap.Status != taskqueue.StatusSucceeded && snap.Status != taskqueue.StatusFailed {
		return
	}
	cfg := s.settingsMgr.Get()
	if !cfg.Behavior.NotifyOnBackgroundTask || !s.isWindowHidden() {
		return
	}

	if snap.Status == taskqueue.StatusSucceeded {
		msg := strings.TrimSpace(snap.StageText)
		if msg == "" {
			msg = "任务已成功完成，点击此通知恢复窗口查看结果。"
		}
		tray.ShowBalloon("OmniForge 任务完成 · "+snap.Title, msg, false)
	} else {
		msg := "任务执行失败，点击此通知恢复窗口查看详情。"
		if snap.PublicError != nil && strings.TrimSpace(snap.PublicError.UserMessage) != "" {
			msg = snap.PublicError.UserMessage
		}
		tray.ShowBalloon("OmniForge 任务失败 · "+snap.Title, msg, true)
	}
}

func (s *Service) requestExitFromTray() {
	cfg := s.settingsMgr.Get()
	activeCnt, titles := s.activeTasksSummary()
	if cfg.Behavior.ConfirmExitWhenBusy && activeCnt > 0 {
		s.ShowMainWindow()
		s.emitEvent("app:close-requested", CloseRequestEvent{
			Reason:           "busy_exit",
			ActiveTasks:      activeCnt,
			ActiveTaskTitles: titles,
			FromTray:         true,
		})
		return
	}
	s.performQuit()
}

func (s *Service) performQuit() {
	s.forceQuit.Store(true)
	s.updateMu.Lock()
	quitFn := s.appQuitFn
	s.updateMu.Unlock()
	if quitFn != nil {
		quitFn()
		return
	}
	if ctx := s.wailsCtx(); ctx != nil {
		wailsruntime.Quit(ctx)
	}
}

// BeforeClose is wired to Wails options.App.OnBeforeClose.
// Returning true prevents closing the process (e.g., when hiding to system tray or asking user).
func (s *Service) BeforeClose(ctx context.Context) bool {
	if s.forceQuit.Load() {
		return false
	}
	cfg := s.settingsMgr.Get()
	activeCnt, titles := s.activeTasksSummary()

	switch cfg.Behavior.CloseAction {
	case settings.CloseActionMinimizeToTray:
		s.hideToTrayInternal(ctx)
		return true

	case settings.CloseActionAsk:
		s.emitEvent("app:close-requested", CloseRequestEvent{
			Reason:           "close_ask",
			ActiveTasks:      activeCnt,
			ActiveTaskTitles: titles,
		})
		return true

	case settings.CloseActionExit:
		if cfg.Behavior.ConfirmExitWhenBusy && activeCnt > 0 {
			s.emitEvent("app:close-requested", CloseRequestEvent{
				Reason:           "busy_exit",
				ActiveTasks:      activeCnt,
				ActiveTaskTitles: titles,
			})
			return true
		}
		return false

	default:
		s.hideToTrayInternal(ctx)
		return true
	}
}

func (s *Service) hideToTrayInternal(ctx context.Context) {
	s.windowHidden.Store(true)
	if ctx != nil {
		go wailsruntime.WindowHide(ctx)
	}
	s.logger.Info("gui", "窗口已最小化到系统托盘，后台服务与任务队列继续运行", "")

	cfg := s.settingsMgr.Get()
	if cfg.Behavior.ShowMinimizeTip && !s.minimizeTipShown.Swap(true) {
		s.trayMu.Lock()
		tray := s.tray
		s.trayMu.Unlock()
		if tray != nil {
			cnt, _ := s.activeTasksSummary()
			msg := "OmniForge 已最小化到系统托盘，单击托盘图标可恢复窗口，右键可完全退出。"
			if cnt > 0 {
				msg = fmt.Sprintf("OmniForge 已最小化到系统托盘，当前 %d 项后台任务将继续运行。单击托盘图标恢复窗口。", cnt)
			}
			tray.ShowBalloon("OmniForge 仍在后台运行", msg, false)
		}
	}
}

// HideToTray minimizes the main window into the system tray while keeping background tasks running.
func (s *Service) HideToTray() Response[bool] {
	ctx := s.wailsCtx()
	if ctx == nil {
		return errResp[bool](s.logger, "gui", apperr.New(apperr.CodeInternalError, "桌面窗口上下文尚未就绪。", ""))
	}
	s.hideToTrayInternal(ctx)
	return okResp(true)
}

// ShowMainWindow restores and brings the main OmniForge window to the foreground.
func (s *Service) ShowMainWindow() Response[bool] {
	s.windowHidden.Store(false)
	ctx := s.wailsCtx()
	if ctx != nil {
		wailsruntime.WindowShow(ctx)
		wailsruntime.WindowUnminimise(ctx)
	}
	sysinfo.FocusExistingWindow(AppWindowTitle)
	return okResp(true)
}

// QuitApp exits OmniForge cleanly (bypassing minimize-to-tray interception).
// When force is false and ConfirmExitWhenBusy is enabled with active tasks, it emits app:close-requested instead.
func (s *Service) QuitApp(force bool) Response[bool] {
	if !force {
		cfg := s.settingsMgr.Get()
		activeCnt, titles := s.activeTasksSummary()
		if cfg.Behavior.ConfirmExitWhenBusy && activeCnt > 0 {
			s.emitEvent("app:close-requested", CloseRequestEvent{
				Reason:           "busy_exit",
				ActiveTasks:      activeCnt,
				ActiveTaskTitles: titles,
			})
			return okResp(false)
		}
	}
	s.logger.Info("boot", "收到完全退出指令，正在停止服务并退出 OmniForge", fmt.Sprintf("force=%v", force))
	s.performQuit()
	return okResp(true)
}
