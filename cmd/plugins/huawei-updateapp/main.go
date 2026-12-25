// Command huawei-updateapp is an independent OmniForge Spec Section 8 JSON Lines v1 plugin
// providing strictly read-only inspection and streaming extraction of Huawei UPDATE.APP archives
// (Spec Section 9: UPDATE.APP 只读提取).
package main

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"omniforge/internal/core/apperr"
	"omniforge/internal/core/huawei"
	"omniforge/internal/core/pluginhost"
)

func emit(v any) {
	b, _ := json.Marshal(v)
	_, _ = os.Stdout.Write(append(b, '\n'))
}

func emitError(err error) {
	pub := apperr.ToPublic(err)
	emit(pluginhost.ErrorMessage{
		Type:    pluginhost.TypeError,
		Code:    pub.Code,
		Message: pub.UserMessage,
		Detail:  err.Error(),
	})
}

func emitProgress(pct float64, msg string) {
	emit(pluginhost.ProgressMessage{
		Type:    pluginhost.TypeProgress,
		Percent: pct,
		Message: msg,
	})
}

func main() {
	manifest := pluginhost.ManifestMessage{
		Type:            pluginhost.TypeManifest,
		ProtocolVersion: pluginhost.ProtocolVersion,
		Name:            "华为 UPDATE.APP 只读提取插件",
		Version:         "1.0.0",
		Description:     "只读解析华为 UPDATE.APP（0x55AA5AA5），核对分块 CRC-16/X.25 并按需流式提取全部分区镜像（不修改原包）",
		FormatFeatures:  []string{"UPDATE.APP", "*.APP"},
		SupportedTasks:  []string{"inspect", "extract"},
	}
	emit(manifest)

	if os.Getenv("OMNIFORGE_PLUGIN_MODE") == "manifest" {
		return
	}

	br := bufio.NewReaderSize(os.Stdin, 128<<10)
	line, err := br.ReadBytes('\n')
	if len(strings.TrimSpace(string(line))) == 0 {
		if err != nil {
			return
		}
		return
	}

	var task pluginhost.TaskMessage
	if err := json.Unmarshal(line, &task); err != nil {
		emitError(apperr.Wrap(apperr.CodePluginProtocolMismatch, "无法解析宿主下发的任务 JSON。", "", err))
		os.Exit(1)
	}
	if task.ProtocolVersion != pluginhost.ProtocolVersion {
		emitError(apperr.New(apperr.CodePluginProtocolMismatch, "宿主协议版本与华为插件不匹配。", fmt.Sprintf("got=%d", task.ProtocolVersion)))
		os.Exit(1)
	}

	ctx := context.Background()
	switch strings.ToLower(strings.TrimSpace(task.TaskType)) {
	case "inspect":
		emitProgress(15, "正在只读解析华为 UPDATE.APP 头部与分块 CRC16")
		insp, err := huawei.InspectUpdateApp(ctx, task.InputPath)
		if err != nil {
			emitError(err)
			os.Exit(1)
		}
		if err := os.MkdirAll(task.OutputDir, 0755); err != nil {
			emitError(err)
			os.Exit(1)
		}
		outJSON := filepath.Join(task.OutputDir, "updateapp-inspect.json")
		raw, _ := json.MarshalIndent(insp, "", "  ")
		if err := os.WriteFile(outJSON, raw, 0644); err != nil {
			emitError(apperr.Wrap(apperr.CodeStateSaveFailed, "无法保存华为 UPDATE.APP 体检报告。", outJSON, err))
			os.Exit(1)
		}
		emitProgress(100, "华为 UPDATE.APP 只读体检完成")
		emit(pluginhost.ResultMessage{
			Type:      pluginhost.TypeResult,
			Artifacts: []string{outJSON},
			Summary:   fmt.Sprintf("共解析 %d 个条目，CRC 失败 %d 项", insp.TotalEntries, insp.CRCFailedCount),
			Metadata: map[string]any{
				"totalEntries":   insp.TotalEntries,
				"crcFailedCount": insp.CRCFailedCount,
				"fileSha256":     insp.FileSHA256,
			},
		})

	case "extract":
		verifyCRC := true
		var filter []string
		if task.Params != nil {
			if v, ok := task.Params["verify_crc"].(bool); ok {
				verifyCRC = v
			}
			if rawList, ok := task.Params["partitions"].([]any); ok {
				for _, elem := range rawList {
					if s, ok := elem.(string); ok && strings.TrimSpace(s) != "" {
						filter = append(filter, s)
					}
				}
			}
		}
		res, err := huawei.ExtractUpdateApp(ctx, task.InputPath, task.OutputDir, filter, verifyCRC, emitProgress)
		if err != nil {
			emitError(err)
			os.Exit(1)
		}
		artifacts := make([]string, 0, len(res.Extracted)+1)
		artifacts = append(artifacts, res.ManifestPath)
		for _, e := range res.Extracted {
			if e.ExtractedPath != "" {
				artifacts = append(artifacts, e.ExtractedPath)
			}
		}
		emit(pluginhost.ResultMessage{
			Type:      pluginhost.TypeResult,
			Artifacts: artifacts,
			Summary:   fmt.Sprintf("已只读提取 %d 个分区文件（目录：%s）", len(res.Extracted), res.ImagesDir),
			Metadata: map[string]any{
				"imagesDir":      res.ImagesDir,
				"manifestPath":   res.ManifestPath,
				"extractedCount": len(res.Extracted),
			},
		})

	default:
		emitError(apperr.New(apperr.CodeUnsupportedFormat, "华为 UPDATE.APP 插件按规格仅支持只读 inspect 与 extract 任务，不支持回打包。", task.TaskType))
		os.Exit(1)
	}
}
