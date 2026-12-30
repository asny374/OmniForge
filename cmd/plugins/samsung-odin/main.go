// Command samsung-odin is an independent OmniForge Spec Section 8 JSON Lines v1 plugin
// providing read-only inspection, LZ4-aware unpacking, and verified Odin tar.md5 repacking
// (using pure-Go `lz4 -B6 --content-size` and standard Odin MD5 trailers).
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
	"omniforge/internal/core/pluginhost"
	"omniforge/internal/core/samsung"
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
		Name:            "三星 Odin tar.md5 插件",
		Version:         "1.0.0",
		Description:     "支持三星 .tar.md5 / .tar 只读体检、解包（自动解压 .lz4）与回打包（lz4 -B6 --content-size + Odin MD5 尾行 + 回读校验）",
		FormatFeatures:  []string{"*.tar.md5", "*.tar", "AP_*.tar.md5", "BL_*.tar.md5", "CP_*.tar.md5", "CSC_*.tar.md5"},
		SupportedTasks:  []string{"inspect", "unpack", "repack"},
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
		emitError(apperr.New(apperr.CodePluginProtocolMismatch, "宿主协议版本与三星插件不匹配。", fmt.Sprintf("got=%d", task.ProtocolVersion)))
		os.Exit(1)
	}

	ctx := context.Background()
	switch strings.ToLower(strings.TrimSpace(task.TaskType)) {
	case "inspect":
		emitProgress(15, "正在只读体检三星 Odin 固件包并核对 MD5 尾行")
		insp, err := samsung.InspectArchive(ctx, task.InputPath)
		if err != nil {
			emitError(err)
			os.Exit(1)
		}
		if err := os.MkdirAll(task.OutputDir, 0755); err != nil {
			emitError(err)
			os.Exit(1)
		}
		outJSON := filepath.Join(task.OutputDir, "odin-inspect.json")
		raw, _ := json.MarshalIndent(insp, "", "  ")
		if err := os.WriteFile(outJSON, raw, 0644); err != nil {
			emitError(apperr.Wrap(apperr.CodeStateSaveFailed, "无法保存三星固件包体检报告。", outJSON, err))
			os.Exit(1)
		}
		emitProgress(100, "三星固件包体检完成")
		md5Status := "无 MD5 尾行 (.tar)"
		if insp.HasMD5Trailer {
			if insp.MD5Matched {
				md5Status = "MD5 尾行校验通过"
			} else {
				md5Status = "MD5 尾行不匹配"
			}
		}
		emit(pluginhost.ResultMessage{
			Type:      pluginhost.TypeResult,
			Artifacts: []string{outJSON},
			Summary:   fmt.Sprintf("%s · %d 个成员", md5Status, len(insp.Members)),
			Metadata: map[string]any{
				"hasMd5Trailer": insp.HasMD5Trailer,
				"md5Matched":    insp.MD5Matched,
				"actualTarMd5":  insp.ActualTarMD5,
				"memberCount":   len(insp.Members),
			},
		})

	case "unpack":
		decompressLZ4 := true
		if task.Params != nil {
			if v, ok := task.Params["decompress_lz4"].(bool); ok {
				decompressLZ4 = v
			}
		}
		res, err := samsung.UnpackArchive(ctx, task.InputPath, task.OutputDir, decompressLZ4, emitProgress)
		if err != nil {
			emitError(err)
			os.Exit(1)
		}
		artifacts := make([]string, 0, len(res.Members)+1)
		artifacts = append(artifacts, res.ManifestPath)
		for _, m := range res.Members {
			if m.ExtractedPath != "" {
				artifacts = append(artifacts, m.ExtractedPath)
			}
		}
		emit(pluginhost.ResultMessage{
			Type:      pluginhost.TypeResult,
			Artifacts: artifacts,
			Summary:   fmt.Sprintf("已解包 %d 个成员（目录：%s）", len(res.Members), res.ImagesDir),
			Metadata: map[string]any{
				"imagesDir":    res.ImagesDir,
				"manifestPath": res.ManifestPath,
				"memberCount":  len(res.Members),
			},
		})

	case "repack":
		inDir := task.InputPath
		if st, sErr := os.Stat(inDir); sErr == nil && !st.IsDir() {
			inDir = filepath.Dir(inDir)
		}
		outName := ""
		if task.Params != nil {
			if v, ok := task.Params["output_name"].(string); ok {
				outName = v
			}
		}
		res, err := samsung.RepackFromUnpackedDir(ctx, inDir, task.OutputDir, outName, emitProgress)
		if err != nil {
			emitError(err)
			os.Exit(1)
		}
		reportPath := filepath.Join(task.OutputDir, "odin-repack-report.json")
		artifacts := []string{res.OutputPath}
		if raw, mErr := json.MarshalIndent(res, "", "  "); mErr == nil {
			if wErr := os.WriteFile(reportPath, raw, 0644); wErr == nil {
				artifacts = append(artifacts, reportPath)
			}
		}
		emit(pluginhost.ResultMessage{
			Type:      pluginhost.TypeResult,
			Artifacts: artifacts,
			Summary:   fmt.Sprintf("已回打包 %s（%d 成员，%d 项 LZ4 -B6 重压，MD5 校验通过）", filepath.Base(res.OutputPath), res.MembersWritten, res.LZ4Recompressed),
			Metadata: map[string]any{
				"outputPath":      res.OutputPath,
				"tarMd5":          res.TarMD5,
				"trailerLine":     res.TrailerLine,
				"lz4Recompressed": res.LZ4Recompressed,
			},
		})

	default:
		emitError(apperr.New(apperr.CodeUnsupportedFormat, "三星 Odin 插件仅支持 inspect、unpack、repack 三类任务。", task.TaskType))
		os.Exit(1)
	}
}
