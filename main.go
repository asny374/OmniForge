package main

import (
	"embed"
	"fmt"
	"os"
	"path/filepath"

	"github.com/wailsapp/wails/v2"
	"github.com/wailsapp/wails/v2/pkg/options"
	"github.com/wailsapp/wails/v2/pkg/options/assetserver"
	"github.com/wailsapp/wails/v2/pkg/options/windows"

	"omniforge/internal/app"
	"omniforge/internal/core/sysinfo"
)

//go:embed all:frontend/dist
var assets embed.FS

func resolveDataRoot() string {
	if custom := os.Getenv("OMNIFORGE_DATA_DIR"); custom != "" {
		return custom
	}
	exePath, err := os.Executable()
	if err == nil {
		// Store default runtime data next to the portable single binary under OmniForge_Data/
		return filepath.Join(filepath.Dir(exePath), "OmniForge_Data")
	}
	wd, _ := os.Getwd()
	return filepath.Join(wd, "OmniForge_Data")
}

const appWindowTitle = app.AppWindowTitle

func main() {
	dataRoot := resolveDataRoot()
	absDataRoot, err := filepath.Abs(filepath.Clean(dataRoot))
	if err == nil {
		dataRoot = absDataRoot
	}

	instLock, alreadyRunning, lockErr := sysinfo.AcquireSingleInstance(dataRoot)
	if lockErr == nil && alreadyRunning {
		if !sysinfo.FocusExistingWindow(appWindowTitle) {
			sysinfo.ShowInfoMessageBox("OmniForge", "OmniForge 已在后台运行，请从任务栏或系统托盘恢复已有窗口。")
		}
		os.Exit(0)
	}
	if instLock != nil {
		defer instLock.Release()
	}

	if wv := sysinfo.DetectWebView2Runtime(); !wv.Installed {
		_, _ = fmt.Fprintf(os.Stderr, "OmniForge 启动中止：未检测到 Microsoft Edge WebView2 运行时，请从 %s 安装。\n", wv.DownloadURL)
		sysinfo.PromptWebView2Missing()
		os.Exit(1)
	}

	webviewDataDir, err := app.EnsureInternalDataDir(dataRoot, "webview2")
	if err != nil {
		webviewDataDir = filepath.Join(dataRoot, ".internal", "webview2")
		_ = os.MkdirAll(webviewDataDir, 0o755)
	}

	svc, err := app.NewService(dataRoot)
	if err != nil {
		_, _ = fmt.Fprintf(os.Stderr, "OmniForge 启动初始化失败: %v\n", err)
		os.Exit(1)
	}

	err = wails.Run(&options.App{
		Title:     appWindowTitle,
		Width:     1180,
		Height:    680,
		MinWidth:  860,
		MinHeight: 560,
		AssetServer: &assetserver.Options{
			Assets: assets,
		},
		BackgroundColour: &options.RGBA{R: 18, G: 19, B: 22, A: 255},
		OnStartup:        svc.Startup,
		OnBeforeClose:    svc.BeforeClose,
		OnShutdown:       svc.Shutdown,
		DragAndDrop: &options.DragAndDrop{
			EnableFileDrop:     true,
			DisableWebViewDrop: true,
		},
		Bind: []interface{}{
			svc,
		},
		Windows: &windows.Options{
			WebviewIsTransparent: false,
			WindowIsTranslucent:  false,
			DisableWindowIcon:    false,
			WebviewUserDataPath:  webviewDataDir,
		},
	})
	if err != nil {
		_, _ = fmt.Fprintf(os.Stderr, "OmniForge 窗口运行错误: %v\n", err)
		os.Exit(1)
	}
}
