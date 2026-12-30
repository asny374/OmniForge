// Command oppo-ofp is an independent OmniForge Spec Section 8 JSON Lines v1 plugin
// supporting OPPO / OnePlus / Realme firmware formats:
//   - OFP (Qualcomm QC & MediaTek MTK): inspect, unpack, repack (with readback verification)
//   - OPS (OnePlus MSM Download Tool): inspect, unpack, repack (MBOX decrypt & re-encrypt)
//   - OZIP (OPPO encrypted OTA ZIP): inspect, unpack (AES-128-ECB streaming decrypt + ZIP verification)
//   - super_map.csv.txt: same-carrier ordered Android Sparse super shard merging (`merge_super`)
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
	"omniforge/internal/core/oppo"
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

func parseKeyOptions(params map[string]any) oppo.KeyOptions {
	var opts oppo.KeyOptions
	if params == nil {
		return opts
	}
	if v, ok := params["key_profile"].(string); ok {
		opts.Profile = strings.TrimSpace(v)
	}
	if v, ok := params["aes_key_hex"].(string); ok {
		opts.AESKeyHex = strings.TrimSpace(v)
	}
	if v, ok := params["aes_iv_hex"].(string); ok {
		opts.AESIVHex = strings.TrimSpace(v)
	}
	if v, ok := params["mbox_index"].(float64); ok {
		opts.MBoxIndex = int(v)
	}
	return opts
}

func main() {
	manifest := pluginhost.ManifestMessage{
		Type:            pluginhost.TypeManifest,
		ProtocolVersion: pluginhost.ProtocolVersion,
		Name:            "OPPO / 一加 OFP·OPS·OZIP 插件",
		Version:         "1.0.0",
		Description:     "支持 OPPO 高通/联发科 OFP 解密解包与回打包、一加 OPS 解密与再加密、OZIP 解密提取，以及按 super_map.csv.txt 同运营商顺序合并 super 分片",
		FormatFeatures:  []string{"*.ofp", "*.ops", "*.ozip", "super_map.csv.txt"},
		SupportedTasks:  []string{"inspect", "unpack", "repack", "merge_super"},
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
		emitError(apperr.New(apperr.CodePluginProtocolMismatch, "宿主协议版本与 OPPO/一加插件不匹配。", fmt.Sprintf("got=%d", task.ProtocolVersion)))
		os.Exit(1)
	}

	ctx := context.Background()
	opts := parseKeyOptions(task.Params)

	switch strings.ToLower(strings.TrimSpace(task.TaskType)) {
	case "inspect":
		emitProgress(15, "正在只读体检 OPPO / 一加固件包格式与索引")
		insp, err := oppo.InspectPackage(ctx, task.InputPath, opts)
		if err != nil {
			emitError(err)
			os.Exit(1)
		}
		if err := os.MkdirAll(task.OutputDir, 0o755); err != nil {
			emitError(err)
			os.Exit(1)
		}
		outJSON := filepath.Join(task.OutputDir, "oppo-inspect.json")
		raw, _ := json.MarshalIndent(insp, "", "  ")
		if err := os.WriteFile(outJSON, raw, 0o644); err != nil {
			emitError(apperr.Wrap(apperr.CodeStateSaveFailed, "无法保存 OPPO/一加固件包体检报告。", outJSON, err))
			os.Exit(1)
		}
		emitProgress(100, "固件包只读体检完成")
		emit(pluginhost.ResultMessage{
			Type:      pluginhost.TypeResult,
			Artifacts: []string{outJSON},
			Summary:   fmt.Sprintf("格式 %s · 密钥 %s · %d 个条目%s", insp.Format, insp.KeyProfile, len(insp.Entries), superMapSuffix(insp.HasSuperMap)),
			Metadata: map[string]any{
				"format":      insp.Format,
				"keyProfile":  insp.KeyProfile,
				"projectName": insp.ProjectName,
				"entryCount":  len(insp.Entries),
				"hasSuperMap": insp.HasSuperMap,
			},
		})

	case "unpack":
		res, err := oppo.UnpackPackage(ctx, task.InputPath, task.OutputDir, opts, emitProgress)
		if err != nil {
			emitError(err)
			os.Exit(1)
		}
		artifacts := make([]string, 0, len(res.Entries)+2)
		artifacts = append(artifacts, res.ManifestPath)
		for _, e := range res.Entries {
			if e.ExtractedPath != "" {
				artifacts = append(artifacts, e.ExtractedPath)
			}
		}
		meta := map[string]any{
			"format":       res.Format,
			"keyProfile":   res.KeyProfile,
			"imagesDir":    res.ImagesDir,
			"manifestPath": res.ManifestPath,
			"entryCount":   len(res.Entries),
			"hasSuperMap":  res.HasSuperMap,
		}
		summary := fmt.Sprintf("已解包 %s（%d 项，目录：%s）", res.Format, len(res.Entries), res.ImagesDir)

		// Optional automatic same-carrier super shard merge when caller passes `merge_super_nv_id`.
		if task.Params != nil {
			if nvID, ok := task.Params["merge_super_nv_id"].(string); ok && strings.TrimSpace(nvID) != "" && res.HasSuperMap {
				mergeRes, mErr := oppo.MergeSuperFromMap(ctx, res.ImagesDir, task.OutputDir, nvID, emitProgress)
				if mErr != nil {
					emitError(mErr)
					os.Exit(1)
				}
				artifacts = append(artifacts, mergeRes.OutputPath, mergeRes.ReportPath)
				meta["mergedSuperPath"] = mergeRes.OutputPath
				meta["mergedSuperNvId"] = mergeRes.NVID
				summary += fmt.Sprintf(" · 已合并运营商 %s super (%d 分片)", mergeRes.NVID, len(mergeRes.OrderedShards))
			}
		}

		emit(pluginhost.ResultMessage{
			Type:      pluginhost.TypeResult,
			Artifacts: artifacts,
			Summary:   summary,
			Metadata:  meta,
		})

	case "repack":
		outName := ""
		if task.Params != nil {
			if v, ok := task.Params["output_name"].(string); ok {
				outName = v
			}
		}
		res, err := oppo.RepackPackage(ctx, task.InputPath, task.OutputDir, outName, emitProgress)
		if err != nil {
			emitError(err)
			os.Exit(1)
		}
		reportPath := filepath.Join(task.OutputDir, "oppo-repack-report.json")
		artifacts := []string{res.OutputPath}
		if raw, mErr := json.MarshalIndent(res, "", "  "); mErr == nil {
			if wErr := os.WriteFile(reportPath, raw, 0o644); wErr == nil {
				artifacts = append(artifacts, reportPath)
			}
		}
		emit(pluginhost.ResultMessage{
			Type:      pluginhost.TypeResult,
			Artifacts: artifacts,
			Summary:   fmt.Sprintf("已回打包 %s（%s，%d 项，回读校验通过）", filepath.Base(res.OutputPath), res.Format, res.EntriesWritten),
			Metadata: map[string]any{
				"format":         res.Format,
				"outputPath":     res.OutputPath,
				"outputSha256":   res.OutputSHA256,
				"entriesWritten": res.EntriesWritten,
				"verified":       res.Verified,
			},
		})

	case "merge_super":
		nvID := ""
		if task.Params != nil {
			if v, ok := task.Params["nv_id"].(string); ok {
				nvID = v
			}
		}
		res, err := oppo.MergeSuperFromMap(ctx, task.InputPath, task.OutputDir, nvID, emitProgress)
		if err != nil {
			emitError(err)
			os.Exit(1)
		}
		emit(pluginhost.ResultMessage{
			Type:      pluginhost.TypeResult,
			Artifacts: []string{res.OutputPath, res.ReportPath},
			Summary:   fmt.Sprintf("已按运营商 %s 顺序合并 %d 个 super 分片（%.2f MiB）", res.NVID, len(res.OrderedShards), float64(res.OutputSize)/(1024*1024)),
			Metadata: map[string]any{
				"nvId":          res.NVID,
				"carrier":       res.Carrier,
				"orderedShards": res.OrderedShards,
				"outputPath":    res.OutputPath,
				"outputSha256":  res.OutputSHA256,
			},
		})

	default:
		emitError(apperr.New(apperr.CodeUnsupportedFormat, "OPPO / 一加插件仅支持 inspect、unpack、repack、merge_super 四类任务。", task.TaskType))
		os.Exit(1)
	}
}

func superMapSuffix(has bool) string {
	if has {
		return " · 含 super_map.csv.txt"
	}
	return ""
}
