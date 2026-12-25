package app

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	wailsruntime "github.com/wailsapp/wails/v2/pkg/runtime"

	"omniforge/internal/core/apperr"
	"omniforge/internal/core/pluginhost"
	"omniforge/internal/core/taskqueue"
)

const pluginReportsDir = "plugin-reports"

// PluginWorkspaceInfo exposes discovered JSON Lines plugins and search paths to the GUI.
type PluginWorkspaceInfo struct {
	ProtocolVersion int                     `json:"protocolVersion"`
	PluginDirs      []string                `json:"pluginDirs"`
	Plugins         []pluginhost.PluginInfo `json:"plugins"`
}

// PluginRunRequest specifies one plugin task execution request (paths only, never raw file bytes).
type PluginRunRequest struct {
	PluginID   string `json:"pluginId"`
	TaskType   string `json:"taskType"`
	InputPath  string `json:"inputPath"`
	OutputRoot string `json:"outputRoot,omitempty"`
	ParamsJSON string `json:"paramsJson,omitempty"`
	TimeoutSec int    `json:"timeoutSec,omitempty"`
}

// PluginRunExport wraps a completed plugin task result with its persisted JSON audit report.
type PluginRunExport struct {
	pluginhost.TaskRunResult
	ReportDir  string `json:"reportDir"`
	ReportPath string `json:"reportPath"`
}

// ListPlugins scans configured plugins/ directories and probes every executable's startup manifest.
func (s *Service) ListPlugins() Response[PluginWorkspaceInfo] {
	s.workspaceMu.RLock()
	defer s.workspaceMu.RUnlock()

	plugins, err := s.pluginHost.Discover(context.Background())
	if err != nil {
		return errResp[PluginWorkspaceInfo](s.logger, "plugin", err)
	}
	return okResp(PluginWorkspaceInfo{
		ProtocolVersion: pluginhost.ProtocolVersion,
		PluginDirs:      s.pluginHost.PluginDirs(),
		Plugins:         plugins,
	})
}

// OpenPluginsDirectory ensures the managed <dataRoot>/plugins directory exists and opens it in Explorer.
func (s *Service) OpenPluginsDirectory() Response[string] {
	dir := filepath.Join(s.dataRoot, "plugins")
	if err := os.MkdirAll(dir, 0755); err != nil {
		return errResp[string](s.logger, "plugin", apperr.Wrap(apperr.CodeStateSaveFailed, "无法创建插件目录。", dir, err))
	}
	return s.OpenDirectory(dir)
}

// PickPluginInputFile opens a native Windows file picker for any firmware/image input passed to a plugin.
func (s *Service) PickPluginInputFile() Response[string] {
	ctx := s.wailsCtx()
	if ctx == nil {
		return errResp[string](s.logger, "plugin", apperr.New(apperr.CodeInternalError, "桌面窗口尚未就绪。", ""))
	}
	picked, err := wailsruntime.OpenFileDialog(ctx, wailsruntime.OpenDialogOptions{
		Title: "选择要交由插件处理的固件或镜像文件",
		Filters: []wailsruntime.FileFilter{
			{DisplayName: "常见厂商包与镜像", Pattern: "*.tar.md5;*.tar;*.ofp;*.ops;*.ozip;*.app;*.zip;*.tgz;*.img;*.bin"},
			{DisplayName: "全部文件", Pattern: "*.*"},
		},
	})
	if err != nil {
		return errResp[string](s.logger, "plugin", apperr.Wrap(apperr.CodeInvalidPath, "无法打开插件输入文件选择框。", "", err))
	}
	return okResp(picked)
}

// RunPluginTask executes one out-of-process JSON Lines plugin task via the managed async task queue.
func (s *Service) RunPluginTask(req PluginRunRequest) Response[string] {
	s.workspaceMu.RLock()
	defer s.workspaceMu.RUnlock()

	pluginID := strings.TrimSpace(req.PluginID)
	taskType := strings.TrimSpace(req.TaskType)
	inputPath := strings.TrimSpace(req.InputPath)
	if pluginID == "" {
		return errResp[string](s.logger, "plugin", apperr.New(apperr.CodePluginStartFailed, "请先选择要运行的插件。", ""))
	}
	if taskType == "" {
		return errResp[string](s.logger, "plugin", apperr.New(apperr.CodeInvalidPath, "请填写要下发的插件任务类型（task_type）。", ""))
	}
	if inputPath == "" {
		return errResp[string](s.logger, "plugin", apperr.New(apperr.CodeInvalidPath, "请选择要传给插件的输入文件路径。", ""))
	}

	var params map[string]any
	if rawParams := strings.TrimSpace(req.ParamsJSON); rawParams != "" {
		if err := json.Unmarshal([]byte(rawParams), &params); err != nil {
			return errResp[string](s.logger, "plugin", apperr.Wrap(apperr.CodeConfigParseFailed, "插件附加参数必须是合法的 JSON 对象。", rawParams, err))
		}
	}

	discovered, err := s.pluginHost.Discover(context.Background())
	if err != nil {
		return errResp[string](s.logger, "plugin", err)
	}
	var target *pluginhost.PluginInfo
	for i := range discovered {
		if discovered[i].ID == pluginID {
			target = &discovered[i]
			break
		}
	}
	if target == nil {
		return errResp[string](s.logger, "plugin", apperr.New(apperr.CodePluginStartFailed, "未找到指定的插件（可能已被移出 plugins 目录，请刷新）。", pluginID))
	}
	if target.Status == pluginhost.StatusProtocolMismatch {
		return errResp[string](s.logger, "plugin", apperr.New(apperr.CodePluginProtocolMismatch, target.ErrorMessage, target.BinaryPath))
	}
	if target.Status != pluginhost.StatusReady || target.Manifest == nil {
		return errResp[string](s.logger, "plugin", apperr.New(apperr.CodePluginStartFailed, "该插件当前不可用，无法执行任务："+target.ErrorMessage, target.BinaryPath))
	}

	outputRoot := strings.TrimSpace(req.OutputRoot)
	if outputRoot == "" {
		outputRoot = s.settingsMgr.Get().Paths.ProjectsDir
	}
	timeout := time.Duration(req.TimeoutSec) * time.Second
	binPath := target.BinaryPath
	pluginName := target.Manifest.Name

	taskID, err := s.queue.Submit("plugin_task", fmt.Sprintf("插件任务 · %s (%s)", pluginName, taskType), func(ctx context.Context, rep taskqueue.Reporter) (any, error) {
		if err := os.MkdirAll(outputRoot, 0755); err != nil {
			return nil, apperr.Wrap(apperr.CodeInvalidPath, "无法创建插件产物根目录。", outputRoot, err)
		}
		rootDir, err := canonicalDir(outputRoot)
		if err != nil {
			return nil, err
		}
		outLabel := pluginID
		if taskType != "" {
			if outLabel != "" {
				outLabel += "_" + taskType
			} else {
				outLabel = taskType
			}
		}
		outDir, err := createReadableDir(rootDir, "插件产物", outLabel)
		if err != nil {
			return nil, apperr.Wrap(apperr.CodeStateSaveFailed, "无法创建插件产物目录。", rootDir, err)
		}
		var reportDir, reportPath string
		complete := false
		defer func() {
			if !complete {
				_ = os.RemoveAll(outDir)
				if reportDir != "" {
					_ = os.RemoveAll(reportDir)
				}
			}
		}()

		rep.Report(5, fmt.Sprintf("正在启动插件「%s」并执行协议握手", pluginName))
		res, err := s.pluginHost.RunTask(ctx, binPath, pluginhost.TaskMessage{
			TaskID:    fmt.Sprintf("plg-%d", time.Now().UnixNano()),
			TaskType:  taskType,
			InputPath: inputPath,
			OutputDir: outDir,
			Params:    params,
		}, timeout, func(p pluginhost.ProgressMessage) {
			msg := strings.TrimSpace(p.Message)
			if msg == "" {
				msg = fmt.Sprintf("插件「%s」处理中", pluginName)
			}
			rep.Report(p.Percent, msg)
		})
		if err != nil {
			return nil, err
		}

		reportsRoot := filepath.Join(s.dataRoot, pluginReportsDir)
		if err := os.MkdirAll(reportsRoot, 0755); err != nil {
			return nil, err
		}
		reportDir, err = os.MkdirTemp(reportsRoot, "插件-")
		if err != nil {
			return nil, err
		}
		reportPath = filepath.Join(reportDir, "plugin-task-report.json")
		export := PluginRunExport{
			TaskRunResult: res,
			ReportDir:     reportDir,
			ReportPath:    reportPath,
		}
		rawReport, err := json.MarshalIndent(export, "", "  ")
		if err != nil {
			return nil, err
		}
		if err := os.WriteFile(reportPath, rawReport, 0644); err != nil {
			return nil, apperr.Wrap(apperr.CodeStateSaveFailed, "无法保存插件执行报告。", reportPath, err)
		}
		if err := s.recordProjectOutput(outDir); err != nil {
			return nil, err
		}
		complete = true
		rep.Report(100, fmt.Sprintf("插件任务完成：返回 %d 个产物路径", len(res.Result.Artifacts)))
		return export, nil
	})
	if err != nil {
		return errResp[string](s.logger, "plugin", err)
	}
	return okResp(taskID)
}
