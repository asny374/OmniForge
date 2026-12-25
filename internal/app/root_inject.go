package app

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	wailsruntime "github.com/wailsapp/wails/v2/pkg/runtime"

	"omniforge/internal/core/apperr"
	"omniforge/internal/core/bootimg"
	"omniforge/internal/core/executil"
	"omniforge/internal/core/taskqueue"
)

const rootInjectReportsDir = "root-inject-reports"

func isWindowsReservedName(name string) bool {
	base := name
	if dot := strings.IndexByte(base, '.'); dot >= 0 {
		base = base[:dot]
	}
	base = strings.ToUpper(strings.TrimRight(base, " "))
	switch base {
	case "CON", "PRN", "AUX", "NUL",
		"COM1", "COM2", "COM3", "COM4", "COM5", "COM6", "COM7", "COM8", "COM9",
		"LPT1", "LPT2", "LPT3", "LPT4", "LPT5", "LPT6", "LPT7", "LPT8", "LPT9":
		return true
	}
	return false
}

func validateLocalFileName(name string) (string, error) {
	if strings.ContainsAny(name, `/\:*?"<>|`) || strings.Contains(name, "..") {
		return "", apperr.New(apperr.CodeInvalidPath, "输出文件名包含非法路径分隔符或保留字符。", name)
	}
	trimmed := strings.TrimSpace(name)
	if trimmed == "" {
		return "", apperr.New(apperr.CodeInvalidPath, "输出文件名不能为空。", name)
	}
	for _, r := range trimmed {
		if r < 0x20 {
			return "", apperr.New(apperr.CodeInvalidPath, "输出文件名包含非法控制字符。", name)
		}
	}
	if strings.HasSuffix(trimmed, ".") {
		return "", apperr.New(apperr.CodeInvalidPath, "输出文件名不能以点号结尾。", name)
	}
	if trimmed == "." || trimmed == ".." || !filepath.IsLocal(trimmed) || filepath.Base(trimmed) != trimmed {
		return "", apperr.New(apperr.CodeInvalidPath, "输出文件名必须是单个本地文件名，禁止包含子目录或路径穿越。", name)
	}
	if isWindowsReservedName(trimmed) {
		return "", apperr.New(apperr.CodeInvalidPath, "输出文件名不能使用 Windows 保留设备名。", name)
	}
	return trimmed, nil
}

// RootInjectAppRequest represents a user-initiated offline Root injection task from the GUI.
type RootInjectAppRequest struct {
	Provider         string `json:"provider"`                   // magisk | kernelsu | apatch
	InputImagePath   string `json:"inputImagePath"`             // boot.img / init_boot.img
	PayloadPath      string `json:"payloadPath"`                // Magisk APK/ZIP, KSU GKI Image/AnyKernel3 ZIP, or APatch patched kernel / kpimg
	AuxLKMPath       string `json:"auxLkmPath,omitempty"`       // Optional kernelsu.ko
	KPToolsPath      string `json:"kpToolsPath,omitempty"`      // Optional kptools.exe for APatch
	SuperKey         string `json:"superKey,omitempty"`         // Optional APatch SuperKey
	OutputRoot       string `json:"outputRoot,omitempty"`       // Optional custom parent output directory
	OutputName       string `json:"outputName,omitempty"`       // Optional custom output filename
	KeepVerity       bool   `json:"keepVerity"`                 // Magisk KEEPVERITY
	KeepForceEncrypt bool   `json:"keepForceEncrypt"`           // Magisk KEEPFORCEENCRYPT
	PatchVBMetaFlag  bool   `json:"patchVbmetaFlag"`            // Magisk PATCHVBMETAFLAG
	RecoveryMode     bool   `json:"recoveryMode"`               // Magisk RECOVERYMODE
	PreserveSize     bool   `json:"preserveSize"`               // Preserve original partition size padding
}

// RootInjectExport is returned upon completion of an async `root_inject` task.
type RootInjectExport struct {
	Result    *bootimg.RootInjectResult `json:"result"`
	OutputDir string                    `json:"outputDir"`
	ReportDir string                    `json:"reportDir"`
}

// PickBootImageFile opens a native file dialog to pick an Android boot.img or init_boot.img.
func (s *Service) PickBootImageFile() Response[string] {
	ctx := s.wailsCtx()
	if ctx == nil {
		return errResp[string](s.logger, "root", apperr.New(apperr.CodeInternalError, "桌面窗口上下文尚未就绪。", "nil wailsCtx"))
	}
	selected, err := wailsruntime.OpenFileDialog(ctx, wailsruntime.OpenDialogOptions{
		Title: "选择待注入 Root 的 boot.img 或 init_boot.img",
		Filters: []wailsruntime.FileFilter{
			{DisplayName: "Android Boot 镜像 (*.img)", Pattern: "*.img"},
			{DisplayName: "所有文件 (*.*)", Pattern: "*.*"},
		},
	})
	if err != nil {
		return errResp[string](s.logger, "root", apperr.Wrap(apperr.CodeInvalidPath, "打开镜像文件选择器失败。", "", err))
	}
	return okResp(selected)
}

// PickRootPayloadFile opens a native file dialog to pick a Magisk APK/ZIP, KernelSU kernel/AnyKernel3 ZIP, or APatch payload/kptools.
func (s *Service) PickRootPayloadFile(title string) Response[string] {
	ctx := s.wailsCtx()
	if ctx == nil {
		return errResp[string](s.logger, "root", apperr.New(apperr.CodeInternalError, "桌面窗口上下文尚未就绪。", "nil wailsCtx"))
	}
	if strings.TrimSpace(title) == "" {
		title = "选择离线 Root 载荷文件（Magisk APK/ZIP、KernelSU Image/ZIP 或 APatch 内核/kpimg）"
	}
	selected, err := wailsruntime.OpenFileDialog(ctx, wailsruntime.OpenDialogOptions{
		Title: title,
		Filters: []wailsruntime.FileFilter{
			{DisplayName: "Root 离线载荷 (*.apk;*.zip;*.img;*.gz;*.lz4;*.ko;*.exe)", Pattern: "*.apk;*.zip;*.img;*.gz;*.lz4;*.ko;*.exe"},
			{DisplayName: "所有文件 (*.*)", Pattern: "*.*"},
		},
	})
	if err != nil {
		return errResp[string](s.logger, "root", apperr.Wrap(apperr.CodeInvalidPath, "打开 Root 载荷文件选择器失败。", "", err))
	}
	return okResp(selected)
}

// InspectBootImage performs fast read-only inspection of a boot.img / init_boot.img (v0–v4).
func (s *Service) InspectBootImage(imagePath string) Response[bootimg.BootInfo] {
	parsed, err := bootimg.ParseFile(imagePath)
	if err != nil {
		return errResp[bootimg.BootInfo](s.logger, "root", err)
	}
	return okResp(parsed.Info)
}

// RunRootInjection submits an async offline Root injection task (Magisk / KernelSU / APatch).
func (s *Service) RunRootInjection(req RootInjectAppRequest) Response[string] {
	s.workspaceMu.RLock()
	defer s.workspaceMu.RUnlock()
	provider := strings.ToLower(strings.TrimSpace(req.Provider))
	if provider != bootimg.ProviderMagisk && provider != bootimg.ProviderKernelSU && provider != bootimg.ProviderAPatch {
		return errResp[string](s.logger, "root", apperr.New(apperr.CodeInvalidPath, "请选择有效的 Root 注入方案（magisk / kernelsu / apatch）。", req.Provider))
	}
	if strings.TrimSpace(req.InputImagePath) == "" {
		return errResp[string](s.logger, "root", apperr.New(apperr.CodeInvalidPath, "请先选择待修补的 boot.img 或 init_boot.img。", ""))
	}
	if strings.TrimSpace(req.PayloadPath) == "" {
		return errResp[string](s.logger, "root", apperr.New(apperr.CodeInvalidPath, "请提供对应的离线 Root 载荷文件。", provider))
	}
	cleanOutputName := ""
	if strings.TrimSpace(req.OutputName) != "" {
		validated, vErr := validateLocalFileName(req.OutputName)
		if vErr != nil {
			return errResp[string](s.logger, "root", vErr)
		}
		cleanOutputName = validated
	} else if req.OutputName != "" {
		return errResp[string](s.logger, "root", apperr.New(apperr.CodeInvalidPath, "输出文件名不能为空白字符。", req.OutputName))
	}

	cfg := s.settingsMgr.Get()
	outRoot := strings.TrimSpace(req.OutputRoot)
	if outRoot == "" {
		outRoot = cfg.Paths.ProjectsDir
	}

	taskName := fmt.Sprintf("离线 Root 注入 (%s · %s)", provider, filepath.Base(req.InputImagePath))
	s.logger.Info("root", fmt.Sprintf("提交离线 Root 注入任务 (%s)", provider),
		fmt.Sprintf("input=%s\npayload=%s\nauxLKM=%s\nkpTools=%s\noutRoot=%s\nkeepVerity=%t keepForceEncrypt=%t patchVBMeta=%t recoveryMode=%t preserveSize=%t",
			req.InputImagePath, req.PayloadPath, req.AuxLKMPath, req.KPToolsPath, outRoot,
			req.KeepVerity, req.KeepForceEncrypt, req.PatchVBMetaFlag, req.RecoveryMode, req.PreserveSize))
	taskID, err := s.queue.Submit("root_inject", taskName, func(ctx context.Context, rep taskqueue.Reporter) (any, error) {
		rep.Report(10, fmt.Sprintf("正在解析 %s 并准备 %s 离线注入", filepath.Base(req.InputImagePath), provider))
		if err := os.MkdirAll(outRoot, 0o755); err != nil {
			return nil, apperr.Wrap(apperr.CodeImageRepackFailed, "无法创建 Root 注入父目录。", outRoot, err)
		}
		canonRoot, err := canonicalDir(outRoot)
		if err != nil {
			return nil, err
		}
		imgLabel := inferPartitionLabelFromSource(req.InputImagePath)
		outLabel := provider
		if imgLabel != "" {
			if outLabel != "" {
				outLabel += "_" + imgLabel
			} else {
				outLabel = imgLabel
			}
		}
		outDir, err := createReadableDir(canonRoot, "Root注入", outLabel)
		if err != nil {
			return nil, apperr.Wrap(apperr.CodeImageRepackFailed, "无法创建 Root 注入受管输出目录。", canonRoot, err)
		}
		effectiveOutName := cleanOutputName
		if effectiveOutName == "" {
			stem := strings.TrimSuffix(filepath.Base(req.InputImagePath), filepath.Ext(req.InputImagePath))
			if stem == "" {
				stem = "boot"
			}
			effectiveOutName = fmt.Sprintf("%s_%s_patched.img", stem, provider)
		}
		if isSameFilePath(filepath.Join(outDir, effectiveOutName), req.InputImagePath) {
			_ = os.RemoveAll(outDir)
			return nil, apperr.New(apperr.CodeInvalidPath, "输出镜像路径不能与原输入镜像相同（禁止覆盖原文件）。", req.InputImagePath)
		}

		rep.Report(40, fmt.Sprintf("正在执行 %s 修补并重打包镜像", provider))
		runner := executil.NewRunner(s.logger)
		res, err := bootimg.InjectRoot(ctx, bootimg.RootInjectRequest{
			Provider:         provider,
			InputImagePath:   req.InputImagePath,
			PayloadPath:      req.PayloadPath,
			AuxLKMPath:       req.AuxLKMPath,
			KPToolsPath:      req.KPToolsPath,
			SuperKey:         req.SuperKey,
			OutputDir:        outDir,
			OutputName:       cleanOutputName,
			KeepVerity:       req.KeepVerity,
			KeepForceEncrypt: req.KeepForceEncrypt,
			PatchVBMetaFlag:  req.PatchVBMetaFlag,
			RecoveryMode:     req.RecoveryMode,
			PreserveSize:     req.PreserveSize,
		}, runner)
		if err != nil {
			_ = os.RemoveAll(outDir)
			return nil, err
		}
		if rErr := s.recordProjectOutput(outDir); rErr != nil {
			s.logger.Warn("root", apperr.CodeStateSaveFailed, "登记 Root 注入输出目录失败", rErr.Error())
		}

		// Mirror reports into OmniForge_Data/root-inject-reports/注入-*/ for FactoryReset & quick review.
		rep.Report(85, "正在归档 Root 注入审计报告")
		reportRoot := filepath.Join(s.dataRoot, rootInjectReportsDir)
		_ = os.MkdirAll(reportRoot, 0o755)
		reportDir, rErr := os.MkdirTemp(reportRoot, "注入-")
		if rErr == nil {
			if raw, err := os.ReadFile(res.ReportJSONPath); err == nil {
				_ = os.WriteFile(filepath.Join(reportDir, "root-inject-report.json"), raw, 0o644)
			}
			if raw, err := os.ReadFile(res.ReportMDPath); err == nil {
				_ = os.WriteFile(filepath.Join(reportDir, "root-inject-report.md"), raw, 0o644)
			}
		} else {
			reportDir = outDir
		}

		s.logger.Info("root", fmt.Sprintf("离线 Root 注入完成 (%s -> %s)", provider, filepath.Base(res.OutputImagePath)), fmt.Sprintf("out=%s sha256=%s avb=%t", res.OutputImagePath, res.OutputSHA256, res.HadAVBFooter))
		rep.Report(100, fmt.Sprintf("%s 注入并回读校验完成", provider))
		return RootInjectExport{
			Result:    res,
			OutputDir: outDir,
			ReportDir: reportDir,
		}, nil
	})
	if err != nil {
		return errResp[string](s.logger, "root", err)
	}
	return okResp(taskID)
}
