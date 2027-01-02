package app

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	wailsruntime "github.com/wailsapp/wails/v2/pkg/runtime"

	"omniforge/internal/core/apktools"
	"omniforge/internal/core/apperr"
	"omniforge/internal/core/taskqueue"
	"omniforge/internal/core/toolset"
)

func (s *Service) externalToolPaths() toolset.ExternalToolPaths {
	cfg := s.settingsMgr.Get()
	return toolset.ExternalToolPaths{
		ToolsWorkDir:   cfg.Paths.ToolsWorkDir,
		MagiskbootPath: cfg.Paths.MagiskbootPath,
		Aapt2Path:      cfg.Paths.Aapt2Path,
		ApksignerPath:  cfg.Paths.ApksignerPath,
		ZipalignPath:   cfg.Paths.ZipalignPath,
		SecilcPath:     cfg.Paths.SecilcPath,
	}
}

func (s *Service) resolveExternalTool(name toolset.ExternalToolName) (toolset.ExternalToolStatus, error) {
	p := s.externalToolPaths()
	var cfgPath string
	switch name {
	case toolset.ToolMagiskboot:
		cfgPath = p.MagiskbootPath
	case toolset.ToolAapt2:
		cfgPath = p.Aapt2Path
	case toolset.ToolApksigner:
		cfgPath = p.ApksignerPath
	case toolset.ToolZipalign:
		cfgPath = p.ZipalignPath
	case toolset.ToolSecilc:
		cfgPath = p.SecilcPath
	}
	return toolset.ResolveExternalTool(name, cfgPath, p.ToolsWorkDir)
}

// InspectExternalTools returns discovery status for magiskboot, aapt2, apksigner, and zipalign.
func (s *Service) InspectExternalTools() Response[[]toolset.ExternalToolStatus] {
	return okResp(toolset.InspectExternalTools(s.externalToolPaths()))
}

// PickExternalToolBinary opens a native file picker to locate magiskboot / aapt2 / apksigner / zipalign.
func (s *Service) PickExternalToolBinary(toolName string) Response[string] {
	ctx := s.wailsCtx()
	if ctx == nil {
		return errResp[string](s.logger, "toolset", apperr.New(apperr.CodeInternalError, "桌面窗口尚未就绪。", "nil wailsCtx"))
	}
	title := fmt.Sprintf("选择外部工具 %s", strings.TrimSpace(toolName))
	picked, err := wailsruntime.OpenFileDialog(ctx, wailsruntime.OpenDialogOptions{
		Title: title,
		Filters: []wailsruntime.FileFilter{
			{DisplayName: "可执行文件与 JAR (*.exe;*.bat;*.cmd;*.jar)", Pattern: "*.exe;*.bat;*.cmd;*.jar"},
			{DisplayName: "所有文件 (*.*)", Pattern: "*.*"},
		},
	})
	if err != nil {
		return errResp[string](s.logger, "toolset", apperr.Wrap(apperr.CodeInvalidPath, "打开外部工具选择器失败。", toolName, err))
	}
	return okResp(strings.TrimSpace(picked))
}

// PickAPKFile opens a native file picker for APK or Android framework JAR files.
func (s *Service) PickAPKFile(kind string) Response[string] {
	ctx := s.wailsCtx()
	if ctx == nil {
		return errResp[string](s.logger, "apktools", apperr.New(apperr.CodeInternalError, "桌面窗口尚未就绪。", "nil wailsCtx"))
	}
	title := "选择 APK 文件"
	filters := []wailsruntime.FileFilter{
		{DisplayName: "Android 应用包 (*.apk)", Pattern: "*.apk"},
		{DisplayName: "所有文件 (*.*)", Pattern: "*.*"},
	}
	switch strings.ToLower(strings.TrimSpace(kind)) {
	case "framework":
		title = "选择平台框架包 (android.jar / framework-res.apk)"
		filters = []wailsruntime.FileFilter{
			{DisplayName: "框架包 (*.jar;*.apk)", Pattern: "*.jar;*.apk"},
			{DisplayName: "所有文件 (*.*)", Pattern: "*.*"},
		}
	case "manifest":
		title = "选择 AndroidManifest.xml"
		filters = []wailsruntime.FileFilter{
			{DisplayName: "XML 文件 (*.xml)", Pattern: "*.xml"},
			{DisplayName: "所有文件 (*.*)", Pattern: "*.*"},
		}
	case "keystore":
		title = "选择用户自备签名密钥库 (.jks / .keystore / .p12)"
		filters = []wailsruntime.FileFilter{
			{DisplayName: "密钥库 (*.jks;*.keystore;*.p12;*.bks)", Pattern: "*.jks;*.keystore;*.p12;*.bks"},
			{DisplayName: "所有文件 (*.*)", Pattern: "*.*"},
		}
	}
	picked, err := wailsruntime.OpenFileDialog(ctx, wailsruntime.OpenDialogOptions{
		Title:   title,
		Filters: filters,
	})
	if err != nil {
		return errResp[string](s.logger, "apktools", apperr.Wrap(apperr.CodeInvalidPath, "打开文件选择器失败。", kind, err))
	}
	return okResp(strings.TrimSpace(picked))
}

// CompileAndSignAPK asynchronously compiles resources (optional aapt2), aligns (optional zipalign),
// signs with the user's keystore via apksigner, and runs `apksigner verify`.
func (s *Service) CompileAndSignAPK(req apktools.APKProcessRequest) Response[string] {
	s.workspaceMu.RLock()
	defer s.workspaceMu.RUnlock()

	mode := strings.ToLower(strings.TrimSpace(req.Mode))
	if mode == "" {
		if strings.TrimSpace(req.ResDir) != "" {
			mode = "compile_and_sign"
		} else {
			mode = "sign_only"
		}
	}

	var resolved apktools.ResolvedTools
	if mode == "compile_and_sign" {
		st, err := s.resolveExternalTool(toolset.ToolAapt2)
		if err != nil {
			return errResp[string](s.logger, "apktools", err)
		}
		resolved.Aapt2Path = st.Path
	}
	if req.Align {
		st, err := s.resolveExternalTool(toolset.ToolZipalign)
		if err != nil {
			return errResp[string](s.logger, "apktools", err)
		}
		resolved.ZipalignPath = st.Path
	}
	signerSt, err := s.resolveExternalTool(toolset.ToolApksigner)
	if err != nil {
		return errResp[string](s.logger, "apktools", err)
	}
	resolved.ApksignerPath = signerSt.Path

	if strings.TrimSpace(req.KeystorePath) == "" {
		return errResp[string](s.logger, "apktools", apperr.New(apperr.CodeInvalidPath, "请提供用户自备的签名密钥库（.jks / .keystore / .p12）。OmniForge 不内置也不生成冒充原厂的签名密钥。", ""))
	}
	if strings.TrimSpace(req.KeystorePass) == "" {
		return errResp[string](s.logger, "apktools", apperr.New(apperr.CodeInvalidPath, "请填写签名密钥库密码。", ""))
	}

	outDir := strings.TrimSpace(req.OutputDir)
	if outDir == "" && strings.TrimSpace(req.OutputAPK) == "" {
		outDir = filepath.Join(s.settingsMgr.Get().Paths.ProjectsDir, "apk-signed")
	}
	runReq := req
	runReq.Mode = mode
	runReq.OutputDir = outDir

	label := filepath.Base(strings.TrimSpace(req.BaseAPK))
	if label == "" || label == "." {
		label = "资源编译 APK"
	}
	taskID, err := s.queue.Submit("apk_sign", "APK 编译与重签 · "+label, func(ctx context.Context, rep taskqueue.Reporter) (any, error) {
		rep.Report(15, "正在准备 APK 编译/对齐与签名流程")
		if runReq.OutputDir != "" {
			if err := os.MkdirAll(runReq.OutputDir, 0o755); err != nil {
				return nil, apperr.Wrap(apperr.CodeInvalidPath, "无法创建 APK 输出目录。", runReq.OutputDir, err)
			}
		}
		rep.Report(55, "正在调用外部工具链执行编译/对齐/签名与 apksigner verify")
		res, err := apktools.ProcessAndSign(ctx, resolved, runReq)
		if err != nil {
			return nil, err
		}
		rep.Report(100, "APK 处理与 apksigner verify 校验通过")
		s.logger.Info("apktools", fmt.Sprintf("APK 重签与校验通过: %s", filepath.Base(res.OutputAPK)),
			fmt.Sprintf("out=%s bytes=%d aapt2=%v aligned=%v verified=%v", res.OutputAPK, res.OutputBytes, res.Aapt2Used, res.Aligned, res.Verified))
		return res, nil
	})
	if err != nil {
		return errResp[string](s.logger, "apktools", err)
	}
	return okResp(taskID)
}

// VerifyAPKSignature verifies an APK using configured/discovered `apksigner verify`.
func (s *Service) VerifyAPKSignature(apkPath string) Response[apktools.APKVerifyResult] {
	st, err := s.resolveExternalTool(toolset.ToolApksigner)
	if err != nil {
		return errResp[apktools.APKVerifyResult](s.logger, "apktools", err)
	}
	res, err := apktools.VerifyAPK(context.Background(), st.Path, apkPath)
	if err != nil {
		return errResp[apktools.APKVerifyResult](s.logger, "apktools", err)
	}
	return okResp(res)
}
