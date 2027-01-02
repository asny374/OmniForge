package porting

import (
	"bufio"
	"fmt"
	"io"
	iofs "io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"omniforge/internal/core/safepath"
)

// ValidationIssue reports a pre-run configuration completeness problem (never flashability guesses).
type ValidationIssue struct {
	CardID   string `json:"cardId"`
	CardName string `json:"cardName"`
	Severity string `json:"severity"` // "error" | "warn"
	Message  string `json:"message"`
}

// ValidateBoardBeforeRun checks configuration completeness (missing inputs, empty rules, nonexistent files).
func ValidateBoardBeforeRun(b Board) []ValidationIssue {
	var issues []ValidationIssue
	ordered := b.ExecutionOrder()
	enabledCount := 0
	hasInput := false
	hasValidInputDir := false
	hasValidInputSource := false
	for _, c := range ordered {
		if !c.Enabled {
			continue
		}
		enabledCount++
		if strings.HasPrefix(string(c.Type), "input_") {
			hasInput = true
			if c.Type == CardInputExternal {
				files, _ := c.Config["files"].([]any)
				if len(files) == 0 {
					files, _ = c.Config["externalFiles"].([]any)
				}
				if len(files) == 0 {
					issues = append(issues, ValidationIssue{CardID: c.ID, CardName: c.Title, Severity: "error", Message: "尚未添加任何外部文件"})
				} else {
					for _, raw := range files {
						if m, ok := raw.(map[string]any); ok {
							p := strings.TrimSpace(stringFromMap(m, "path"))
							if p == "" {
								issues = append(issues, ValidationIssue{CardID: c.ID, CardName: c.Title, Severity: "error", Message: "存在未选择本地路径的外部文件条目"})
							} else if _, err := os.Stat(p); err != nil {
								issues = append(issues, ValidationIssue{CardID: c.ID, CardName: c.Title, Severity: "error", Message: fmt.Sprintf("外部文件不存在：%s", p)})
							}
						}
					}
				}
				continue
			}
			src := strings.TrimSpace(stringFromMap(c.Config, "sourcePath"))
			unpacked := strings.TrimSpace(stringFromMap(c.Config, "unpackedRoot"))
			if src == "" {
				issues = append(issues, ValidationIssue{CardID: c.ID, CardName: c.Title, Severity: "error", Message: "未选择输入文件或工程目录"})
			} else if st, err := os.Stat(src); err != nil {
				issues = append(issues, ValidationIssue{CardID: c.ID, CardName: c.Title, Severity: "error", Message: fmt.Sprintf("输入路径不存在：%s", src)})
			} else {
				hasValidInputSource = true
				if st.IsDir() {
					hasValidInputDir = true
				}
			}
			if unpacked != "" {
				if st, err := os.Stat(unpacked); err == nil && st.IsDir() {
					hasValidInputDir = true
				}
			}
		}

		switch c.Type {
		case CardDecisionPartitions:
			rows, _ := c.Config["rows"].([]any)
			if len(rows) == 0 && !hasValidInputSource {
				issues = append(issues, ValidationIssue{CardID: c.ID, CardName: c.Title, Severity: "error", Message: "缺少有效的供体/底包/GSI 输入，无法生成分区取舍方案"})
			}
		case CardDecisionProps:
			items, _ := c.Config["items"].([]any)
			presetRules, _ := c.Config["presetRules"].([]any)
			dr := strings.TrimSpace(stringFromMap(c.Config, "donorRoot"))
			br := strings.TrimSpace(stringFromMap(c.Config, "baseRoot"))
			if len(items) == 0 && len(presetRules) == 0 && dr == "" && br == "" && !hasValidInputDir {
				issues = append(issues, ValidationIssue{CardID: c.ID, CardName: c.Title, Severity: "error", Message: "缺少已解包工程目录，无法扫描或合并 Prop"})
			}
			for _, rawRule := range presetRules {
				if m, ok := rawRule.(map[string]any); ok {
					reqVal, _ := m["requireValue"].(bool)
					if reqVal && strings.TrimSpace(stringFromMap(m, "customValue")) == "" {
						issues = append(issues, ValidationIssue{CardID: c.ID, CardName: c.Title, Severity: "error", Message: fmt.Sprintf("Prop 预设键 %s 尚未填写目标值", stringFromMap(m, "key"))})
					}
				}
			}
		case CardDecisionFeatures:
			items, _ := c.Config["items"].([]any)
			dr := strings.TrimSpace(stringFromMap(c.Config, "donorRoot"))
			br := strings.TrimSpace(stringFromMap(c.Config, "baseRoot"))
			if len(items) == 0 && dr == "" && br == "" && !hasValidInputDir {
				issues = append(issues, ValidationIssue{CardID: c.ID, CardName: c.Title, Severity: "error", Message: "缺少已解包工程目录，无法扫描或应用特性开关"})
			}
		case CardModifyFilePatch:
			rules, _ := c.Config["rules"].([]any)
			if len(rules) == 0 {
				issues = append(issues, ValidationIssue{CardID: c.ID, CardName: c.Title, Severity: "error", Message: "尚未添加任何文件补丁规则"})
			}
			if strings.TrimSpace(stringFromMap(c.Config, "targetRoot")) == "" && !hasValidInputDir {
				issues = append(issues, ValidationIssue{CardID: c.ID, CardName: c.Title, Severity: "error", Message: "缺少目标已解包工作树目录"})
			}
		case CardModifyFstab:
			if strings.TrimSpace(stringFromMap(c.Config, "rootDir")) == "" && !hasValidInputDir {
				issues = append(issues, ValidationIssue{CardID: c.ID, CardName: c.Title, Severity: "error", Message: "缺少用于扫描 fstab 的已解包目录"})
			}
		case CardModifyVintf:
			if strings.TrimSpace(stringFromMap(c.Config, "targetRoot")) == "" && !hasValidInputDir {
				issues = append(issues, ValidationIssue{CardID: c.ID, CardName: c.Title, Severity: "error", Message: "缺少用于 VINTF 处理的目标已解包目录"})
			}
		case CardModifySELinux:
			permissive, _ := c.Config["permissive"].(bool)
			policyPath := strings.TrimSpace(stringFromMap(c.Config, "policyPatchPath"))
			verifySecilc, _ := c.Config["verifySecilc"].(bool)
			avcSel, _ := c.Config["avcSelectedIds"].([]any)
			if strings.TrimSpace(stringFromMap(c.Config, "targetRoot")) == "" && !hasValidInputDir {
				issues = append(issues, ValidationIssue{CardID: c.ID, CardName: c.Title, Severity: "error", Message: "缺少目标已解包工作树目录"})
			}
			if !permissive && policyPath == "" && len(avcSel) == 0 && !verifySecilc {
				issues = append(issues, ValidationIssue{CardID: c.ID, CardName: c.Title, Severity: "error", Message: "未开启 Permissive、未导入策略补丁、未勾选 avc 规则且未开启 secilc 验证"})
			}
		case CardModifyForceADB:
			preset := strings.TrimSpace(stringFromMap(c.Config, "presetId"))
			if preset == "" {
				preset = "coloros_15_16"
			}
			exportMod := preset != "ramdisk_rescue"
			if raw, exists := c.Config["exportAsModule"]; exists {
				if bVal, ok := raw.(bool); ok {
					exportMod = bVal && preset != "ramdisk_rescue"
				}
			}
			wt := strings.TrimSpace(stringFromMap(c.Config, "workTree"))
			if !exportMod && wt == "" && !hasValidInputDir {
				issues = append(issues, ValidationIssue{CardID: c.ID, CardName: c.Title, Severity: "error", Message: "未指定目标工作树 / ramdisk 目录"})
			}
		case CardModifyDebloat:
			wt := strings.TrimSpace(stringFromMap(c.Config, "workTree"))
			targets, _ := c.Config["targets"].([]any)
			if wt == "" && !hasValidInputDir {
				issues = append(issues, ValidationIssue{CardID: c.ID, CardName: c.Title, Severity: "error", Message: "未选择待精简的分区工作树目录"})
			}
			if len(targets) == 0 {
				issues = append(issues, ValidationIssue{CardID: c.ID, CardName: c.Title, Severity: "error", Message: "尚未填写或勾选任何待精简应用路径"})
			}
		case CardModifyRoot:
			bootP := strings.TrimSpace(stringFromMap(c.Config, "bootPath"))
			payloadP := strings.TrimSpace(stringFromMap(c.Config, "payloadPath"))
			if bootP == "" || payloadP == "" {
				issues = append(issues, ValidationIssue{CardID: c.ID, CardName: c.Title, Severity: "error", Message: "未选择 boot/init_boot 镜像或 Root 载荷包"})
			}
		case CardModifyScript:
			cmd := strings.TrimSpace(stringFromMap(c.Config, "command"))
			if cmd == "" {
				issues = append(issues, ValidationIssue{CardID: c.ID, CardName: c.Title, Severity: "error", Message: "自定义脚本/命令内容为空"})
			}
		case CardOutputSuper:
			if strings.TrimSpace(stringFromMap(c.Config, "superSourcePath")) == "" && !hasValidInputSource {
				issues = append(issues, ValidationIssue{CardID: c.ID, CardName: c.Title, Severity: "error", Message: "缺少源 super.img 或底包输入"})
			}
		case CardOutputAVB:
			if strings.TrimSpace(stringFromMap(c.Config, "sourcePath")) == "" && !hasValidInputSource {
				issues = append(issues, ValidationIssue{CardID: c.ID, CardName: c.Title, Severity: "error", Message: "缺少源 vbmeta.img 或底包输入"})
			}
		case CardOutputExportFastboot, CardOutputExportRecovery, CardOutputExportDSU, CardOutputExportImages:
			imgs, _ := c.Config["imagePaths"].([]any)
			if len(imgs) == 0 && !hasValidInputSource {
				issues = append(issues, ValidationIssue{CardID: c.ID, CardName: c.Title, Severity: "error", Message: "未指定导出分区镜像且前置列无有效输入"})
			}
		case CardOutputReleaseNotes:
			hasContent := strings.TrimSpace(stringFromMap(c.Config, "donorModel")) != "" ||
				strings.TrimSpace(b.DonorModel) != "" ||
				strings.TrimSpace(stringFromMap(c.Config, "targetModel")) != "" ||
				strings.TrimSpace(b.TargetModel) != "" ||
				strings.TrimSpace(stringFromMap(c.Config, "requiredBaseVersion")) != "" ||
				strings.TrimSpace(stringFromMap(c.Config, "selinuxMode")) != "" ||
				strings.TrimSpace(stringFromMap(c.Config, "knownIssues")) != "" ||
				strings.TrimSpace(stringFromMap(c.Config, "wontFix")) != "" ||
				strings.TrimSpace(stringFromMap(c.Config, "flashSteps")) != "" ||
				strings.TrimSpace(stringFromMap(c.Config, "rollbackNote")) != "" ||
				strings.TrimSpace(stringFromMap(c.Config, "extraNotes")) != ""
			if !hasContent {
				if rawCL, ok := c.Config["checklist"].([]any); ok {
					for _, rawItem := range rawCL {
						if m, ok := rawItem.(map[string]any); ok {
							st := strings.TrimSpace(stringFromMap(m, "status"))
							note := strings.TrimSpace(stringFromMap(m, "note"))
							if st == "ok" || st == "warn" || note != "" {
								hasContent = true
								break
							}
						}
					}
				}
			}
			if !hasContent {
				issues = append(issues, ValidationIssue{CardID: c.ID, CardName: c.Title, Severity: "error", Message: "未填写供体/目标机型、已知问题或勾选任何硬件测试项"})
			}
		}

		if strings.HasPrefix(string(c.Type), "output_") && c.Type != CardOutputReleaseNotes && !hasInput {
			issues = append(issues, ValidationIssue{CardID: c.ID, CardName: c.Title, Severity: "warn", Message: "前置列中未启用任何输入卡片（请确认已手动指定源路径）"})
		}
	}
	if enabledCount == 0 {
		issues = append(issues, ValidationIssue{CardID: b.ID, CardName: b.Name, Severity: "error", Message: "当前看板没有已启用的步骤卡片，请先添加或启用卡片"})
	}
	return issues
}

func stringFromMap(m map[string]any, key string) string {
	if m == nil {
		return ""
	}
	v, ok := m[key]
	if !ok || v == nil {
		return ""
	}
	if s, ok := v.(string); ok {
		return s
	}
	return fmt.Sprint(v)
}

// FilePatchRule describes one file- or directory-level modification rule in the modify_file_patch card.
// Supported ops: copy_from_donor | copy_external | text_replace | write_text | delete_file | delete_dir | copy_dir | move
type FilePatchRule struct {
	Op          string `json:"op"`
	SourcePath  string `json:"sourcePath,omitempty"`
	TargetRel   string `json:"targetRel"`
	FindText    string `json:"findText,omitempty"`
	ReplaceText string `json:"replaceText,omitempty"`
	Content     string `json:"content,omitempty"`
}

// ApplyFilePatches applies a list of FilePatchRules onto targetRoot with full snapshot tracking.
func copyFileIntoRoot(rootDir, src, dst string) error {
	if err := safepath.EnsureSafeTarget(rootDir, dst); err != nil {
		return err
	}
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := safepath.OpenWriteFileInRoot(rootDir, dst, 0o644)
	if err != nil {
		return err
	}
	_, cpErr := io.Copy(out, in)
	clErr := out.Close()
	if cpErr != nil {
		_ = os.Remove(dst)
		return cpErr
	}
	if clErr != nil {
		_ = os.Remove(dst)
		return clErr
	}
	return nil
}

func splitLines(s string) []string {
	var out []string
	sc := bufio.NewScanner(strings.NewReader(strings.ReplaceAll(s, "\r\n", "\n")))
	for sc.Scan() {
		out = append(out, sc.Text())
	}
	return out
}

// and returns slash-normalized relative paths without following symlinks outside rootDir.
func SearchWorkTreeFilesByName(rootDir, targetBaseName string) []string {
	cleanRoot := filepath.Clean(strings.TrimSpace(rootDir))
	needle := strings.ToLower(strings.TrimSpace(targetBaseName))
	if cleanRoot == "" || cleanRoot == "." || needle == "" {
		return []string{}
	}
	var hits []string
	_ = filepath.WalkDir(cleanRoot, func(p string, d iofs.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		if d.Type()&os.ModeSymlink != 0 {
			if d.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		if d.IsDir() {
			return nil
		}
		if strings.ToLower(d.Name()) == needle {
			if rel, rErr := filepath.Rel(cleanRoot, p); rErr == nil && filepath.IsLocal(rel) {
				hits = append(hits, filepath.ToSlash(rel))
			}
		}
		return nil
	})
	sort.Strings(hits)
	return hits
}

// InspectVintfHals compares donor and base VINTF HAL entries for all HALs matching any substring in filters
