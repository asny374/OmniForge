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

func main() {
	dataRoot := resolveDataRoot()
	absDataRoot, err := filepath.Abs(filepath.Clean(dataRoot))
	if err == nil {
		dataRoot = absDataRoot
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
		Title:     "OmniForge 安卓改包工作台",
		Width:     1240,
		Height:    780,
		MinWidth:  960,
		MinHeight: 620,
		AssetServer: &assetserver.Options{
			Assets: assets,
		},
		BackgroundColour: &options.RGBA{R: 18, G: 19, B: 22, A: 255},
		OnStartup:        svc.Startup,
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
