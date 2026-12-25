// Package pluginhost implements the Spec Section 8 JSON Lines plugin protocol host.
//
// Each plugin is an independent executable in plugins/, run one-process-per-task,
// communicating over stdin/stdout with one JSON object per line. Only file paths
// are exchanged — raw file bytes are never sent over the protocol pipe.
//
// This package is pure Go with zero GUI/Wails imports.
package pluginhost

import (
	"encoding/json"
	"fmt"
	"path/filepath"
	"strings"

	"omniforge/internal/core/apperr"
)

// ProtocolVersion is the current JSON Lines plugin protocol version enforced during handshake.
const ProtocolVersion = 1

const (
	TypeManifest = "manifest"
	TypeTask     = "task"
	TypeProgress = "progress"
	TypeResult   = "result"
	TypeError    = "error"
)

// MaxTaskPayloadBytes bounds serialized task JSON messages to enforce Spec Section 8's
// "paths only, never raw file content bytes" invariant.
const MaxTaskPayloadBytes = 64 << 10

// MaxLineBytes bounds any single JSON line emitted by a plugin on stdout.
const MaxLineBytes = 1 << 20

// ManifestMessage is emitted by a plugin on stdout immediately at startup.
type ManifestMessage struct {
	Type            string   `json:"type"`
	ProtocolVersion int      `json:"protocol_version"`
	Name            string   `json:"name"`
	Version         string   `json:"version"`
	Description     string   `json:"description,omitempty"`
	FormatFeatures  []string `json:"format_features,omitempty"`
	SupportedTasks  []string `json:"supported_tasks,omitempty"`
}

// TaskMessage is sent by the host on stdin after a successful manifest handshake.
type TaskMessage struct {
	Type            string         `json:"type"`
	ProtocolVersion int            `json:"protocol_version"`
	TaskID          string         `json:"task_id"`
	TaskType        string         `json:"task_type"`
	InputPath       string         `json:"input_path"`
	OutputDir       string         `json:"output_dir"`
	Params          map[string]any `json:"params,omitempty"`
}

// ProgressMessage is emitted by a plugin during execution to report task progress.
type ProgressMessage struct {
	Type    string  `json:"type"`
	Percent float64 `json:"percent"`
	Message string  `json:"message"`
}

// ResultMessage is emitted by a plugin upon successful completion with disk artifact paths.
type ResultMessage struct {
	Type      string         `json:"type"`
	Artifacts []string       `json:"artifacts"`
	Summary   string         `json:"summary,omitempty"`
	Metadata  map[string]any `json:"metadata,omitempty"`
}

// ErrorMessage is emitted by a plugin when a controlled error occurs.
type ErrorMessage struct {
	Type    string `json:"type"`
	Code    string `json:"code,omitempty"`
	Message string `json:"message"`
	Detail  string `json:"detail,omitempty"`
}

type envelopeHeader struct {
	Type string `json:"type"`
}

// ValidateManifest checks that a plugin manifest matches ProtocolVersion and required fields.
func ValidateManifest(m ManifestMessage) error {
	if m.Type != TypeManifest {
		return apperr.New(apperr.CodePluginProtocolMismatch, "插件首条消息不是有效的 manifest。", m.Type)
	}
	if m.ProtocolVersion != ProtocolVersion {
		return apperr.New(
			apperr.CodePluginProtocolMismatch,
			fmt.Sprintf("插件协议版本不匹配：宿主支持 v%d，插件回报 v%d，已拒绝运行。", ProtocolVersion, m.ProtocolVersion),
			fmt.Sprintf("plugin=%s host_proto=%d plugin_proto=%d", m.Name, ProtocolVersion, m.ProtocolVersion),
		)
	}
	if strings.TrimSpace(m.Name) == "" || strings.TrimSpace(m.Version) == "" {
		return apperr.New(apperr.CodePluginProtocolMismatch, "插件 manifest 缺少必填的 name 或 version 字段。", "")
	}
	return nil
}

// MarshalTask validates and encodes a TaskMessage into a single JSON line (without trailing newline).
func MarshalTask(task TaskMessage) ([]byte, error) {
	task.Type = TypeTask
	task.ProtocolVersion = ProtocolVersion
	task.TaskType = strings.TrimSpace(task.TaskType)
	task.InputPath = strings.TrimSpace(task.InputPath)
	task.OutputDir = strings.TrimSpace(task.OutputDir)

	if task.TaskType == "" {
		return nil, apperr.New(apperr.CodeInvalidPath, "插件任务类型（task_type）不能为空。", "")
	}
	if task.InputPath == "" {
		return nil, apperr.New(apperr.CodeInvalidPath, "插件输入路径（input_path）不能为空。", "")
	}
	if !filepath.IsAbs(task.InputPath) {
		absIn, err := filepath.Abs(filepath.Clean(task.InputPath))
		if err != nil {
			return nil, apperr.Wrap(apperr.CodeInvalidPath, "无法解析插件输入路径。", task.InputPath, err)
		}
		task.InputPath = absIn
	}
	if task.OutputDir != "" && !filepath.IsAbs(task.OutputDir) {
		absOut, err := filepath.Abs(filepath.Clean(task.OutputDir))
		if err != nil {
			return nil, apperr.Wrap(apperr.CodeInvalidPath, "无法解析插件输出目录。", task.OutputDir, err)
		}
		task.OutputDir = absOut
	}

	raw, err := json.Marshal(task)
	if err != nil {
		return nil, apperr.Wrap(apperr.CodePluginProtocolMismatch, "无法序列化插件任务消息。", task.TaskType, err)
	}
	if len(raw) > MaxTaskPayloadBytes {
		return nil, apperr.New(
			apperr.CodePluginProtocolMismatch,
			"插件任务参数过大（超过 64 KiB）：插件协议只允许传文件路径，禁止传递文件内容字节。",
			fmt.Sprintf("payload_bytes=%d limit=%d", len(raw), MaxTaskPayloadBytes),
		)
	}
	return raw, nil
}
