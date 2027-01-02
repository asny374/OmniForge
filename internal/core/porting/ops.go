package porting

import (
	"archive/zip"
	"bufio"
	"context"
	"fmt"
	"io"
	iofs "io/fs"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"

	"omniforge/internal/core/apperr"
	"omniforge/internal/core/safepath"
	"omniforge/internal/core/sparse"
	"omniforge/internal/core/sysinfo"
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

// FilePatchOutcome records applied changes and any missed/nonexistent rules explicitly (never silent).
type FilePatchOutcome struct {
	ChangedFiles []string `json:"changedFiles"`
	MissedRules  []string `json:"missedRules"`
	AppliedCount int      `json:"appliedCount"`
}

// ApplyFilePatches applies a list of FilePatchRules onto targetRoot with full snapshot tracking.
func ApplyFilePatches(donorRoot, targetRoot string, rules []FilePatchRule, snaps *SnapshotStore, snap *SnapshotManifest) ([]string, error) {
	out, err := ApplyFilePatchesDetailed(donorRoot, targetRoot, rules, snaps, snap)
	return out.ChangedFiles, err
}

// ApplyFilePatchesDetailed applies FilePatchRules onto targetRoot with full snapshot tracking,
// recording every missed text_replace / nonexistent delete_file explicitly in MissedRules
// instead of counting them as changed.
func ApplyFilePatchesDetailed(donorRoot, targetRoot string, rules []FilePatchRule, snaps *SnapshotStore, snap *SnapshotManifest) (FilePatchOutcome, error) {
	if strings.TrimSpace(targetRoot) == "" {
		return FilePatchOutcome{}, apperr.New(apperr.CodeInvalidPath, "文件补丁未指定目标工作树目录。", "")
	}
	cleanTarget := filepath.Clean(targetRoot)
	var out FilePatchOutcome
	seenChanged := make(map[string]bool)
	recordChanged := func(p string) {
		if !seenChanged[p] {
			seenChanged[p] = true
			out.ChangedFiles = append(out.ChangedFiles, p)
		}
	}

	for idx, r := range rules {
		rel := strings.TrimLeft(strings.ReplaceAll(strings.TrimSpace(r.TargetRel), "\\", "/"), "/")
		relOS := filepath.FromSlash(rel)
		if rel == "" || strings.Contains(rel, "..") || strings.Contains(rel, ":") || !filepath.IsLocal(relOS) {
			return out, apperr.New(apperr.CodeInvalidPath, fmt.Sprintf("补丁规则 #%d 目标相对路径无效：%q", idx+1, r.TargetRel), r.TargetRel)
		}
		dst := filepath.Join(cleanTarget, relOS)
		if err := safepath.EnsureSafeTarget(cleanTarget, dst); err != nil {
			return out, apperr.Wrap(apperr.CodeInvalidPath, fmt.Sprintf("补丁规则 #%d 目标路径越界或命中符号链接/联接点。", idx+1), r.TargetRel, err)
		}

		switch strings.ToLower(strings.TrimSpace(r.Op)) {
		case "copy_from_donor":
			if strings.TrimSpace(donorRoot) == "" {
				return out, apperr.New(apperr.CodeInvalidPath, "从供体复制需要指定供体已解包目录。", "")
			}
			cleanDonor := filepath.Clean(donorRoot)
			srcRel := strings.TrimLeft(strings.ReplaceAll(strings.TrimSpace(r.SourcePath), "\\", "/"), "/")
			if srcRel == "" {
				srcRel = rel
			}
			srcRelOS := filepath.FromSlash(srcRel)
			if strings.Contains(srcRel, "..") || strings.Contains(srcRel, ":") || !filepath.IsLocal(srcRelOS) {
				return out, apperr.New(apperr.CodeInvalidPath, "供体源路径不允许路径穿越。", srcRel)
			}
			src := filepath.Join(cleanDonor, srcRelOS)
			if err := safepath.EnsureSafeTarget(cleanDonor, src); err != nil {
				return out, apperr.Wrap(apperr.CodeInvalidPath, "供体源路径越界或命中符号链接/联接点。", srcRel, err)
			}
			if _, stErr := os.Stat(src); os.IsNotExist(stErr) {
				out.MissedRules = append(out.MissedRules, fmt.Sprintf("规则 #%d (copy_from_donor): 供体源文件不存在 (%s)", idx+1, srcRel))
				continue
			}
			if err := snaps.RecordBeforeWrite(snap, dst); err != nil {
				return out, err
			}
			if err := copyFileIntoRoot(cleanTarget, src, dst); err != nil {
				return out, apperr.Wrap(apperr.CodeFileNotFound, fmt.Sprintf("从供体复制文件失败：%s", srcRel), src, err)
			}
			recordChanged(dst)
			out.AppliedCount++

		case "copy_external":
			src := filepath.Clean(strings.TrimSpace(r.SourcePath))
			if src == "" || src == "." {
				return out, apperr.New(apperr.CodeInvalidPath, fmt.Sprintf("补丁规则 #%d 缺少外部源文件路径。", idx+1), "")
			}
			if err := snaps.RecordBeforeWrite(snap, dst); err != nil {
				return out, err
			}
			if err := copyFileIntoRoot(cleanTarget, src, dst); err != nil {
				return out, apperr.Wrap(apperr.CodeFileNotFound, fmt.Sprintf("复制外部文件失败：%s", src), src, err)
			}
			recordChanged(dst)
			out.AppliedCount++

		case "text_replace":
			if r.FindText == "" {
				return out, apperr.New(apperr.CodeInvalidPath, fmt.Sprintf("补丁规则 #%d 查找内容不能为空。", idx+1), rel)
			}
			raw, err := os.ReadFile(dst)
			if err != nil {
				if os.IsNotExist(err) {
					out.MissedRules = append(out.MissedRules, fmt.Sprintf("规则 #%d (text_replace): 目标文件不存在 (%s)", idx+1, rel))
					continue
				}
				return out, apperr.Wrap(apperr.CodeFileNotFound, fmt.Sprintf("文本替换无法读取目标文件：%s", rel), dst, err)
			}
			origText := string(raw)
			if !strings.Contains(origText, r.FindText) {
				out.MissedRules = append(out.MissedRules, fmt.Sprintf("规则 #%d (text_replace): 在 %s 中未命中查找文本", idx+1, rel))
				continue
			}
			next := strings.ReplaceAll(origText, r.FindText, r.ReplaceText)
			if err := snaps.RecordBeforeWrite(snap, dst); err != nil {
				return out, err
			}
			if err := safepath.WriteFileInRoot(cleanTarget, dst, []byte(next), 0o644); err != nil {
				return out, apperr.Wrap(apperr.CodeStateSaveFailed, "写入文本替换结果失败。", dst, err)
			}
			recordChanged(dst)
			out.AppliedCount++

		case "write_text":
			if err := snaps.RecordBeforeWrite(snap, dst); err != nil {
				return out, err
			}
			if err := safepath.WriteFileInRoot(cleanTarget, dst, []byte(r.Content), 0o644); err != nil {
				return out, apperr.Wrap(apperr.CodeStateSaveFailed, "写入文件内容失败。", dst, err)
			}
			recordChanged(dst)
			out.AppliedCount++

		case "delete_file":
			st, stErr := os.Lstat(dst)
			if stErr != nil {
				if os.IsNotExist(stErr) {
					out.MissedRules = append(out.MissedRules, fmt.Sprintf("规则 #%d (delete_file): 目标文件不存在 (%s)", idx+1, rel))
					continue
				}
				return out, apperr.Wrap(apperr.CodeStateSaveFailed, "检查待删除文件状态失败。", dst, stErr)
			}
			if st.IsDir() {
				return out, apperr.New(apperr.CodeInvalidPath, fmt.Sprintf("补丁规则 #%d (delete_file) 目标是目录而非文件：%s（删除目录请改用 delete_dir）。", idx+1, rel), rel)
			}
			if err := snaps.RecordBeforeWrite(snap, dst); err != nil {
				return out, err
			}
			if err := os.Remove(dst); err != nil {
				return out, apperr.Wrap(apperr.CodeStateSaveFailed, "删除目标文件失败。", dst, err)
			}
			recordChanged(dst)
			out.AppliedCount++

		case "delete_dir":
			if filepath.Clean(dst) == cleanTarget {
				return out, apperr.New(apperr.CodeInvalidPath, fmt.Sprintf("补丁规则 #%d (delete_dir) 不允许删除整个工作树根目录。", idx+1), rel)
			}
			st, stErr := os.Lstat(dst)
			if stErr != nil {
				if os.IsNotExist(stErr) {
					out.MissedRules = append(out.MissedRules, fmt.Sprintf("规则 #%d (delete_dir): 目标目录不存在 (%s)", idx+1, rel))
					continue
				}
				return out, apperr.Wrap(apperr.CodeStateSaveFailed, "检查待删除目录状态失败。", dst, stErr)
			}
			if !st.IsDir() {
				return out, apperr.New(apperr.CodeInvalidPath, fmt.Sprintf("补丁规则 #%d (delete_dir) 目标不是目录：%s", idx+1, rel), rel)
			}
			// Snapshot every file under dst before deleting so rollback restores the full directory tree.
			if err := snaps.RecordBeforeWrite(snap, dst); err != nil {
				return out, err
			}
			var dirFiles []string
			_ = filepath.WalkDir(dst, func(p string, d iofs.DirEntry, wErr error) error {
				if wErr == nil && !d.IsDir() {
					dirFiles = append(dirFiles, p)
				}
				return nil
			})
			if err := os.RemoveAll(dst); err != nil {
				return out, apperr.Wrap(apperr.CodeStateSaveFailed, fmt.Sprintf("删除目录失败：%s", rel), dst, err)
			}
			if len(dirFiles) == 0 {
				recordChanged(dst)
			} else {
				for _, f := range dirFiles {
					recordChanged(f)
				}
			}
			out.AppliedCount++

		case "copy_dir":
			if strings.TrimSpace(donorRoot) == "" {
				return out, apperr.New(apperr.CodeInvalidPath, "复制目录（copy_dir）需要指定供体已解包目录。", "")
			}
			cleanDonor := filepath.Clean(donorRoot)
			srcRel := strings.TrimLeft(strings.ReplaceAll(strings.TrimSpace(r.SourcePath), "\\", "/"), "/")
			if srcRel == "" {
				srcRel = rel
			}
			srcRelOS := filepath.FromSlash(srcRel)
			if strings.Contains(srcRel, "..") || strings.Contains(srcRel, ":") || !filepath.IsLocal(srcRelOS) {
				return out, apperr.New(apperr.CodeInvalidPath, "供体源目录路径不允许路径穿越。", srcRel)
			}
			src := filepath.Join(cleanDonor, srcRelOS)
			if err := safepath.EnsureSafeTarget(cleanDonor, src); err != nil {
				return out, apperr.Wrap(apperr.CodeInvalidPath, "供体源目录越界或命中符号链接/联接点。", srcRel, err)
			}
			srcSt, stErr := os.Lstat(src)
			if stErr != nil {
				if os.IsNotExist(stErr) {
					out.MissedRules = append(out.MissedRules, fmt.Sprintf("规则 #%d (copy_dir): 供体源目录不存在 (%s)", idx+1, srcRel))
					continue
				}
				return out, apperr.Wrap(apperr.CodeFileNotFound, fmt.Sprintf("无法读取供体源目录：%s", srcRel), src, stErr)
			}
			if !srcSt.IsDir() {
				return out, apperr.New(apperr.CodeInvalidPath, fmt.Sprintf("补丁规则 #%d (copy_dir) 供体源路径不是目录：%s", idx+1, srcRel), srcRel)
			}
			copiedFiles, cpErr := copyDirWithSnapshots(cleanDonor, src, cleanTarget, dst, snaps, snap)
			if cpErr != nil {
				return out, cpErr
			}
			if len(copiedFiles) == 0 {
				if err := safepath.MkdirAllInRoot(cleanTarget, dst, 0o755); err != nil {
					return out, err
				}
				recordChanged(dst)
			} else {
				for _, f := range copiedFiles {
					recordChanged(f)
				}
			}
			out.AppliedCount++

		case "move":
			srcRel := strings.TrimLeft(strings.ReplaceAll(strings.TrimSpace(r.SourcePath), "\\", "/"), "/")
			if srcRel == "" {
				return out, apperr.New(apperr.CodeInvalidPath, fmt.Sprintf("补丁规则 #%d (move) 必须填写源路径（sourcePath）。", idx+1), "")
			}
			srcRelOS := filepath.FromSlash(srcRel)
			if strings.Contains(srcRel, "..") || strings.Contains(srcRel, ":") || !filepath.IsLocal(srcRelOS) {
				return out, apperr.New(apperr.CodeInvalidPath, fmt.Sprintf("补丁规则 #%d (move) 源相对路径非法：%q", idx+1, r.SourcePath), r.SourcePath)
			}
			src := filepath.Join(cleanTarget, srcRelOS)
			if err := safepath.EnsureSafeTarget(cleanTarget, src); err != nil {
				return out, apperr.Wrap(apperr.CodeInvalidPath, fmt.Sprintf("补丁规则 #%d (move) 源路径越界或命中符号链接/联接点。", idx+1), r.SourcePath, err)
			}
			if filepath.Clean(src) == filepath.Clean(dst) {
				out.MissedRules = append(out.MissedRules, fmt.Sprintf("规则 #%d (move): 源与目标路径相同，未执行移动 (%s)", idx+1, srcRel))
				continue
			}
			srcSt, stErr := os.Lstat(src)
			if stErr != nil {
				if os.IsNotExist(stErr) {
					out.MissedRules = append(out.MissedRules, fmt.Sprintf("规则 #%d (move): 源路径不存在 (%s)", idx+1, srcRel))
					continue
				}
				return out, apperr.Wrap(apperr.CodeFileNotFound, fmt.Sprintf("无法读取待移动源路径：%s", srcRel), src, stErr)
			}
			if srcSt.IsDir() {
				if relCheck, rErr := filepath.Rel(src, dst); rErr == nil && filepath.IsLocal(relCheck) {
					return out, apperr.New(apperr.CodeInvalidPath, fmt.Sprintf("补丁规则 #%d (move) 不能把目录移动到自身子目录内：%s -> %s", idx+1, srcRel, rel), rel)
				}
				if err := snaps.RecordBeforeWrite(snap, src); err != nil {
					return out, err
				}
				copiedFiles, cpErr := copyDirWithSnapshots(cleanTarget, src, cleanTarget, dst, snaps, snap)
				if cpErr != nil {
					return out, cpErr
				}
				if err := os.RemoveAll(src); err != nil {
					return out, apperr.Wrap(apperr.CodeStateSaveFailed, fmt.Sprintf("移动目录后清理源目录失败：%s", srcRel), src, err)
				}
				recordChanged(src)
				for _, f := range copiedFiles {
					recordChanged(f)
				}
				out.AppliedCount++
			} else {
				if err := snaps.RecordBeforeWrite(snap, src); err != nil {
					return out, err
				}
				if err := snaps.RecordBeforeWrite(snap, dst); err != nil {
					return out, err
				}
				if err := copyFileIntoRoot(cleanTarget, src, dst); err != nil {
					return out, apperr.Wrap(apperr.CodeStateSaveFailed, fmt.Sprintf("移动文件失败：%s -> %s", srcRel, rel), dst, err)
				}
				if err := os.Remove(src); err != nil {
					return out, apperr.Wrap(apperr.CodeStateSaveFailed, fmt.Sprintf("移动文件后删除源文件失败：%s", srcRel), src, err)
				}
				recordChanged(src)
				recordChanged(dst)
				out.AppliedCount++
			}

		default:
			return out, apperr.New(apperr.CodeUnsupportedFormat, fmt.Sprintf("不支持的补丁操作类型：%q", r.Op), r.Op)
		}
	}
	return out, nil
}

func copyDirWithSnapshots(srcRoot, srcDir, dstRoot, dstDir string, snaps *SnapshotStore, snap *SnapshotManifest) ([]string, error) {
	var copied []string
	err := filepath.WalkDir(srcDir, func(p string, d iofs.DirEntry, wErr error) error {
		if wErr != nil {
			return wErr
		}
		if err := safepath.CheckNoLinks(p); err != nil {
			return err
		}
		rel, rErr := filepath.Rel(srcDir, p)
		if rErr != nil {
			return rErr
		}
		if rel == "." {
			return nil
		}
		targetPath := filepath.Join(dstDir, rel)
		if err := safepath.EnsureSafeTarget(dstRoot, targetPath); err != nil {
			return err
		}
		if d.IsDir() {
			return safepath.MkdirAllInRoot(dstRoot, targetPath, 0o755)
		}
		if !d.Type().IsRegular() {
			return apperr.New(apperr.CodeInvalidPath, "目录复制仅支持普通文件。", p)
		}
		if err := snaps.RecordBeforeWrite(snap, targetPath); err != nil {
			return err
		}
		if err := copyFileIntoRoot(dstRoot, p, targetPath); err != nil {
			return err
		}
		copied = append(copied, targetPath)
		return nil
	})
	return copied, err
}

// PropPresetRule defines an explicit preset prop rule (N13) that can inject custom values or deletions
// across all matching build.prop / *.prop files in targetRoot, even when donor/base had identical values.
type PropPresetRule struct {
	Key           string `json:"key"`
	Choice        string `json:"choice"` // "custom" | "delete"
	CustomValue   string `json:"customValue"`
	RequireValue  bool   `json:"requireValue,omitempty"`
	ApplyAllFiles bool   `json:"applyAllFiles,omitempty"`
	Hint          string `json:"hint,omitempty"`
}

// ApplyPropPresetRules applies preset prop rules across all *.prop files in targetRoot with full snapshot tracking.
// Every occurrence of a matching key across all prop files is updated; missing keys are explicitly listed in MissedRules;
// required custom values that are left blank fail immediately without writing empty values.
func ApplyPropPresetRules(targetRoot string, rules []PropPresetRule, snaps *SnapshotStore, snap *SnapshotManifest) (FilePatchOutcome, error) {
	if strings.TrimSpace(targetRoot) == "" {
		return FilePatchOutcome{}, apperr.New(apperr.CodeInvalidPath, "Prop 预设规则未指定目标工作树目录。", "")
	}
	cleanTarget := filepath.Clean(targetRoot)

	// Validate all rules upfront before mutating any file.
	for idx, r := range rules {
		k := strings.TrimSpace(r.Key)
		if k == "" {
			return FilePatchOutcome{}, apperr.New(apperr.CodeInvalidPath, fmt.Sprintf("Prop 预设规则 #%d 键名不能为空。", idx+1), "")
		}
		choice := strings.ToLower(strings.TrimSpace(r.Choice))
		if choice == "" {
			choice = "custom"
		}
		if choice == "custom" && r.RequireValue && strings.TrimSpace(r.CustomValue) == "" {
			return FilePatchOutcome{}, apperr.New(apperr.CodeInvalidPath, fmt.Sprintf("Prop 预设规则「%s」尚未填写目标值（不允许写入空值，请填写后再执行）。", k), k)
		}
		if choice != "custom" && choice != "delete" {
			return FilePatchOutcome{}, apperr.New(apperr.CodeUnsupportedFormat, fmt.Sprintf("不支持的 Prop 预设规则操作：%q", r.Choice), k)
		}
	}

	var propFiles []string
	_ = filepath.WalkDir(cleanTarget, func(p string, d iofs.DirEntry, wErr error) error {
		if wErr != nil {
			return nil
		}
		if d.Type()&os.ModeSymlink != 0 {
			if d.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		if d.IsDir() {
			low := strings.ToLower(d.Name())
			if low == "out" || strings.HasPrefix(low, ".") || strings.HasSuffix(low, ".ctx") {
				return filepath.SkipDir
			}
			return nil
		}
		if strings.HasSuffix(strings.ToLower(d.Name()), ".prop") {
			propFiles = append(propFiles, p)
		}
		return nil
	})
	sort.Strings(propFiles)

	var out FilePatchOutcome
	if len(propFiles) == 0 {
		for _, r := range rules {
			out.MissedRules = append(out.MissedRules, fmt.Sprintf("Prop 键 %s：目标工作树下未找到任何 .prop 文件", strings.TrimSpace(r.Key)))
		}
		return out, nil
	}

	ruleHits := make(map[int]int, len(rules))
	for _, propFile := range propFiles {
		if err := safepath.EnsureSafeTarget(cleanTarget, propFile); err != nil {
			return out, err
		}
		raw, err := os.ReadFile(propFile)
		if err != nil {
			continue
		}
		lines := splitLines(string(raw))
		modified := false
		outLines := make([]string, 0, len(lines))
		for _, line := range lines {
			trim := strings.TrimSpace(line)
			if trim == "" || strings.HasPrefix(trim, "#") {
				outLines = append(outLines, line)
				continue
			}
			eq := strings.IndexByte(trim, '=')
			if eq <= 0 {
				outLines = append(outLines, line)
				continue
			}
			k := strings.TrimSpace(trim[:eq])
			matchedIdx := -1
			for idx, r := range rules {
				if strings.TrimSpace(r.Key) == k {
					matchedIdx = idx
					break
				}
			}
			if matchedIdx < 0 {
				outLines = append(outLines, line)
				continue
			}
			r := rules[matchedIdx]
			ruleHits[matchedIdx]++
			choice := strings.ToLower(strings.TrimSpace(r.Choice))
			if choice == "delete" {
				modified = true
				continue
			}
			newLine := k + "=" + strings.TrimSpace(r.CustomValue)
			if newLine != trim {
				modified = true
			}
			outLines = append(outLines, newLine)
		}
		if modified {
			if err := snaps.RecordBeforeWrite(snap, propFile); err != nil {
				return out, err
			}
			if err := safepath.WriteFileInRoot(cleanTarget, propFile, []byte(strings.Join(outLines, "\n")+"\n"), 0o644); err != nil {
				return out, apperr.Wrap(apperr.CodeStateSaveFailed, "写回 Prop 预设改动失败。", propFile, err)
			}
			out.ChangedFiles = append(out.ChangedFiles, propFile)
			out.AppliedCount++
		}
	}

	for idx, r := range rules {
		if ruleHits[idx] == 0 {
			out.MissedRules = append(out.MissedRules, fmt.Sprintf("Prop 键 %s：在已扫描的 %d 个 .prop 文件中均未找到定义（未改动）", strings.TrimSpace(r.Key), len(propFiles)))
		}
	}
	return out, nil
}

// VintfHALEntry represents one parsed <hal> block from Android VINTF XML.
type VintfHALEntry struct {
	Name       string `json:"name"`
	Format     string `json:"format,omitempty"`
	Version    string `json:"version,omitempty"`
	SourceFile string `json:"sourceFile,omitempty"`
	RawXML     string `json:"-"`
}

// VintfDiffItem compares one HAL between donor and base VINTF manifests/matrices.
type VintfDiffItem struct {
	Name         string `json:"name"`
	DonorVersion string `json:"donorVersion,omitempty"`
	BaseVersion  string `json:"baseVersion,omitempty"`
	Kind         string `json:"kind"` // conflict | donor_only | base_only
}

// VintfDiffReport summarizes VINTF XML files and HAL differences.
type VintfDiffReport struct {
	DonorFiles []string        `json:"donorFiles"`
	BaseFiles  []string        `json:"baseFiles"`
	Items      []VintfDiffItem `json:"items"`
}

var (
	vintfHalBlockRe = regexp.MustCompile(`(?s)<hal\b[^>]*>.*?</hal>`)
	vintfNameRe     = regexp.MustCompile(`<name>\s*([^<\s]+)\s*</name>`)
	vintfVerRe      = regexp.MustCompile(`<version>\s*([^<\s]+)\s*</version>`)
)

// ScanVintfDiff scans etc/vintf/*.xml in donorRoot and baseRoot and compares HAL entries.
func ScanVintfDiff(donorRoot, baseRoot string) VintfDiffReport {
	donorFiles, donorHals := scanVintfTree(donorRoot)
	baseFiles, baseHals := scanVintfTree(baseRoot)

	allNames := make(map[string]bool)
	for n := range donorHals {
		allNames[n] = true
	}
	for n := range baseHals {
		allNames[n] = true
	}
	names := make([]string, 0, len(allNames))
	for n := range allNames {
		names = append(names, n)
	}
	sort.Strings(names)

	items := make([]VintfDiffItem, 0, len(names))
	for _, n := range names {
		dh, hasD := donorHals[n]
		bh, hasB := baseHals[n]
		if hasD && hasB && dh.Version == bh.Version {
			continue
		}
		kind := "conflict"
		if hasD && !hasB {
			kind = "donor_only"
		} else if !hasD && hasB {
			kind = "base_only"
		}
		items = append(items, VintfDiffItem{
			Name:         n,
			DonorVersion: dh.Version,
			BaseVersion:  bh.Version,
			Kind:         kind,
		})
	}
	return VintfDiffReport{
		DonorFiles: donorFiles,
		BaseFiles:  baseFiles,
		Items:      items,
	}
}

func scanVintfTree(root string) ([]string, map[string]VintfHALEntry) {
	hals := make(map[string]VintfHALEntry)
	var files []string
	if strings.TrimSpace(root) == "" {
		return files, hals
	}
	_ = filepath.WalkDir(root, func(p string, d iofs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return nil
		}
		slash := strings.ToLower(filepath.ToSlash(p))
		if !strings.HasSuffix(slash, ".xml") || !strings.Contains(slash, "/vintf/") {
			return nil
		}
		raw, rErr := os.ReadFile(p)
		if rErr != nil {
			return nil
		}
		rel, _ := filepath.Rel(root, p)
		files = append(files, filepath.ToSlash(rel))
		for _, blk := range vintfHalBlockRe.FindAllString(string(raw), -1) {
			nm := vintfNameRe.FindStringSubmatch(blk)
			if len(nm) < 2 {
				continue
			}
			ver := ""
			if vm := vintfVerRe.FindStringSubmatch(blk); len(vm) >= 2 {
				ver = vm[1]
			}
			hals[nm[1]] = VintfHALEntry{
				Name:       nm[1],
				Version:    ver,
				SourceFile: filepath.ToSlash(rel),
				RawXML:     blk,
			}
		}
		return nil
	})
	sort.Strings(files)
	return files, hals
}

// ApplyVintfMerge applies VINTF merge/relaxation options onto targetRoot with snapshot protection.
func ApplyVintfMerge(donorRoot, targetRoot string, mergeMissingHals, relaxMatrix bool, snaps *SnapshotStore, snap *SnapshotManifest) ([]string, error) {
	if strings.TrimSpace(targetRoot) == "" {
		return nil, apperr.New(apperr.CodeInvalidPath, "VINTF 处理未指定目标工作树目录。", "")
	}
	var changed []string
	_, donorHals := scanVintfTree(donorRoot)
	targetFiles, targetHals := scanVintfTree(targetRoot)

	if mergeMissingHals && len(donorHals) > 0 {
		// Append missing donor HAL blocks into the first target manifest.xml (or create fragment)
		var missingBlocks []string
		for name, dh := range donorHals {
			if _, exists := targetHals[name]; !exists && dh.RawXML != "" {
				missingBlocks = append(missingBlocks, "    "+strings.TrimSpace(dh.RawXML))
			}
		}
		sort.Strings(missingBlocks)
		if len(missingBlocks) > 0 {
			manifestPath := ""
			for _, rel := range targetFiles {
				if strings.Contains(strings.ToLower(rel), "manifest") {
					manifestPath = filepath.Join(targetRoot, filepath.FromSlash(rel))
					break
				}
			}
			if manifestPath == "" {
				manifestPath = filepath.Join(targetRoot, "etc", "vintf", "manifest", "omniforge_porting_hals.xml")
			}
			if err := snaps.RecordBeforeWrite(snap, manifestPath); err != nil {
				return changed, err
			}
			raw, rErr := os.ReadFile(manifestPath)
			var nextText string
			if rErr == nil && strings.Contains(string(raw), "</manifest>") {
				nextText = strings.Replace(string(raw), "</manifest>", strings.Join(missingBlocks, "\n")+"\n</manifest>", 1)
			} else {
				nextText = "<manifest version=\"1.0\" type=\"framework\">\n" + strings.Join(missingBlocks, "\n") + "\n</manifest>\n"
			}
			if err := os.MkdirAll(filepath.Dir(manifestPath), 0o755); err != nil {
				return changed, err
			}
			if err := os.WriteFile(manifestPath, []byte(nextText), 0o644); err != nil {
				return changed, err
			}
			changed = append(changed, manifestPath)
		}
	}

	if relaxMatrix {
		for _, rel := range targetFiles {
			if !strings.Contains(strings.ToLower(rel), "matrix") {
				continue
			}
			full := filepath.Join(targetRoot, filepath.FromSlash(rel))
			raw, err := os.ReadFile(full)
			if err != nil {
				continue
			}
			text := string(raw)
			updated := regexp.MustCompile(`<hal\s+format="([^"]+)"(\s*)>`).ReplaceAllString(text, `<hal format="$1" optional="true">`)
			if updated != text {
				if err := snaps.RecordBeforeWrite(snap, full); err != nil {
					return changed, err
				}
				if err := os.WriteFile(full, []byte(updated), 0o644); err != nil {
					return changed, err
				}
				changed = append(changed, full)
			}
		}
	}
	return changed, nil
}

// ApplyPropDecisions writes user-selected PropDiffItem choices onto targetRoot's .prop files.
func ApplyPropDecisions(targetRoot string, items []PropDiffItem, snaps *SnapshotStore, snap *SnapshotManifest) ([]string, error) {
	if strings.TrimSpace(targetRoot) == "" {
		return nil, apperr.New(apperr.CodeInvalidPath, "Prop 合并未指定目标工作树目录。", "")
	}
	// Discover actual .prop file paths keyed by normalized group
	groupToFiles := make(map[string][]string)
	_ = filepath.WalkDir(targetRoot, func(p string, d iofs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return nil
		}
		if !strings.HasSuffix(strings.ToLower(d.Name()), ".prop") {
			return nil
		}
		rel, rErr := filepath.Rel(targetRoot, p)
		if rErr != nil {
			return nil
		}
		g := normalizePropGroup(filepath.ToSlash(rel))
		groupToFiles[g] = append(groupToFiles[g], p)
		return nil
	})

	byGroup := make(map[string][]PropDiffItem)
	for _, it := range items {
		byGroup[it.Group] = append(byGroup[it.Group], it)
	}

	var changed []string
	for group, groupItems := range byGroup {
		files := groupToFiles[group]
		if len(files) == 0 {
			continue
		}
		propFile := files[0]
		raw, err := os.ReadFile(propFile)
		if err != nil {
			continue
		}
		lines := splitLines(string(raw))
		desired := make(map[string]struct {
			delete bool
			val    string
		})
		for _, it := range groupItems {
			switch it.Choice {
			case "donor":
				if it.DonorValue != "" {
					desired[it.Key] = struct {
						delete bool
						val    string
					}{val: it.DonorValue}
				}
			case "base":
				if it.BaseValue != "" {
					desired[it.Key] = struct {
						delete bool
						val    string
					}{val: it.BaseValue}
				}
			case "custom":
				desired[it.Key] = struct {
					delete bool
					val    string
				}{val: it.CustomValue}
			case "delete":
				desired[it.Key] = struct {
					delete bool
					val    string
				}{delete: true}
			}
		}

		applied := make(map[string]bool)
		outLines := make([]string, 0, len(lines)+len(desired))
		modified := false
		for _, line := range lines {
			trim := strings.TrimSpace(line)
			if trim == "" || strings.HasPrefix(trim, "#") {
				outLines = append(outLines, line)
				continue
			}
			eq := strings.IndexByte(trim, '=')
			if eq <= 0 {
				outLines = append(outLines, line)
				continue
			}
			k := strings.TrimSpace(trim[:eq])
			if rule, ok := desired[k]; ok {
				applied[k] = true
				if rule.delete {
					modified = true
					continue
				}
				newLine := k + "=" + rule.val
				if newLine != trim {
					modified = true
				}
				outLines = append(outLines, newLine)
				continue
			}
			outLines = append(outLines, line)
		}
		// Append new keys that did not exist in the file yet
		var appendKeys []string
		for k, rule := range desired {
			if !applied[k] && !rule.delete {
				appendKeys = append(appendKeys, k)
			}
		}
		sort.Strings(appendKeys)
		for _, k := range appendKeys {
			outLines = append(outLines, k+"="+desired[k].val)
			modified = true
		}

		if modified {
			if err := snaps.RecordBeforeWrite(snap, propFile); err != nil {
				return changed, err
			}
			if err := os.WriteFile(propFile, []byte(strings.Join(outLines, "\n")+"\n"), 0o644); err != nil {
				return changed, apperr.Wrap(apperr.CodeStateSaveFailed, "写回 Prop 文件失败。", propFile, err)
			}
			changed = append(changed, propFile)
		}
	}
	return changed, nil
}

// ApplyFeatureDecisions applies user-selected FeatureDiffItem choices (donor / base / disable)
// onto XML files under targetRoot (etc/device_features, etc/permissions, etc/sysconfig) with snapshots.
func ApplyFeatureDecisions(donorRoot, targetRoot string, items []FeatureDiffItem, snaps *SnapshotStore, snap *SnapshotManifest) ([]string, error) {
	if strings.TrimSpace(targetRoot) == "" {
		return nil, apperr.New(apperr.CodeInvalidPath, "特性开关未指定目标工作树目录。", "")
	}
	// Map normalized XML basename/relpath to concrete paths in targetRoot
	targetXMLByRel := make(map[string]string)
	targetXMLByBase := make(map[string]string)
	_ = filepath.WalkDir(targetRoot, func(p string, d iofs.DirEntry, err error) error {
		if err != nil || d.IsDir() || !strings.HasSuffix(strings.ToLower(d.Name()), ".xml") {
			return nil
		}
		slash := strings.ToLower(filepath.ToSlash(p))
		if !strings.Contains(slash, "device_features") && !strings.Contains(slash, "/permissions/") && !strings.Contains(slash, "/sysconfig/") {
			return nil
		}
		if rel, rErr := filepath.Rel(targetRoot, p); rErr == nil {
			targetXMLByRel[filepath.ToSlash(rel)] = p
		}
		if _, exists := targetXMLByBase[d.Name()]; !exists {
			targetXMLByBase[d.Name()] = p
		}
		return nil
	})

	byFile := make(map[string][]FeatureDiffItem)
	for _, it := range items {
		byFile[it.File] = append(byFile[it.File], it)
	}

	var changed []string
	for relFile, fileItems := range byFile {
		dst := targetXMLByRel[relFile]
		if dst == "" {
			dst = targetXMLByBase[filepath.Base(relFile)]
		}
		if dst == "" {
			// Create new XML under etc/permissions/ if donor-only features are enabled
			hasDonorEnable := false
			for _, it := range fileItems {
				if it.Choice == "donor" && it.DonorValue != "" {
					hasDonorEnable = true
					break
				}
			}
			if !hasDonorEnable {
				continue
			}
			cleanRel := strings.TrimLeft(strings.ReplaceAll(relFile, "\\", "/"), "/")
			cleanRelOS := filepath.FromSlash(cleanRel)
			if cleanRel == "" || strings.Contains(cleanRel, "..") || strings.Contains(cleanRel, ":") || !filepath.IsLocal(cleanRelOS) {
				continue
			}
			dst = filepath.Join(targetRoot, cleanRelOS)
		}
		if err := safepath.EnsureSafeTarget(targetRoot, dst); err != nil {
			return changed, apperr.Wrap(apperr.CodeInvalidPath, "特性 XML 目标路径越界或为符号链接/联接点，已拒绝读写。", dst, err)
		}

		raw, rErr := os.ReadFile(dst)
		text := ""
		if rErr == nil {
			text = string(raw)
		} else {
			text = "<?xml version=\"1.0\" encoding=\"utf-8\"?>\n<permissions>\n</permissions>\n"
		}
		orig := text

		for _, it := range fileItems {
			quotedName := regexp.QuoteMeta(it.Name)
			// Match <bool|integer|string name="X">...</...> or <feature name="X" .../>
			valTagRe := regexp.MustCompile(`(?m)^[ \t]*<(bool|integer|string)\s+name="` + quotedName + `"[^>]*>[^<]*</(?:bool|integer|string)>\r?\n?`)
			featTagRe := regexp.MustCompile(`(?m)^[ \t]*<feature\s+name="` + quotedName + `"[^>]*/?>\r?\n?`)

			switch it.Choice {
			case "disable":
				text = valTagRe.ReplaceAllString(text, "")
				text = featTagRe.ReplaceAllString(text, "")
			case "donor":
				if it.DonorValue == "" {
					continue
				}
				if valTagRe.MatchString(text) {
					text = valTagRe.ReplaceAllStringFunc(text, func(line string) string {
						m := regexp.MustCompile(`^([ \t]*<(?:bool|integer|string)\s+name="` + quotedName + `"[^>]*>)[^<]*(</(?:bool|integer|string)>\r?\n?)$`).FindStringSubmatch(line)
						if len(m) == 3 {
							return m[1] + it.DonorValue + m[2]
						}
						return line
					})
				} else if !featTagRe.MatchString(text) {
					// Insert before closing tag
					var insertLine string
					if it.DonorValue == "enabled" || it.Category == "permissions" || it.Category == "sysconfig" {
						insertLine = fmt.Sprintf("    <feature name=%q />\n", it.Name)
					} else if it.DonorValue == "true" || it.DonorValue == "false" {
						insertLine = fmt.Sprintf("    <bool name=%q>%s</bool>\n", it.Name, it.DonorValue)
					} else {
						insertLine = fmt.Sprintf("    <string name=%q>%s</string>\n", it.Name, it.DonorValue)
					}
					for _, closeTag := range []string{"</features>", "</permissions>", "</config>"} {
						if idx := strings.LastIndex(text, closeTag); idx >= 0 {
							text = text[:idx] + insertLine + text[idx:]
							break
						}
					}
				}
			}
		}

		if text != orig {
			if err := safepath.EnsureSafeTarget(targetRoot, dst); err != nil {
				return changed, err
			}
			if err := snaps.RecordBeforeWrite(snap, dst); err != nil {
				return changed, err
			}
			if err := safepath.WriteFileInRoot(targetRoot, dst, []byte(text), 0o644); err != nil {
				return changed, apperr.Wrap(apperr.CodeStateSaveFailed, "写回特性 XML 文件失败。", dst, err)
			}
			changed = append(changed, dst)
		}
	}
	return changed, nil
}

func splitLines(s string) []string {
	var out []string
	sc := bufio.NewScanner(strings.NewReader(strings.ReplaceAll(s, "\r\n", "\n")))
	for sc.Scan() {
		out = append(out, sc.Text())
	}
	return out
}

// ExportDSUZip packages selected partition .img files into a DSU-compatible zip archive
// without ever overwriting existing output archives.
func ExportDSUZip(imagePaths []string, desiredZipPath string) (string, error) {
	if len(imagePaths) == 0 {
		return "", apperr.New(apperr.CodeInvalidPath, "导出 DSU 包至少需要一个分区镜像（如 system.img）。", "")
	}
	f, outPath, _, err := sysinfo.ReserveUniqueFile(desiredZipPath, 0o644)
	if err != nil {
		return "", apperr.Wrap(apperr.CodeStateSaveFailed, "创建 DSU 压缩包失败。", desiredZipPath, err)
	}
	zw := zip.NewWriter(f)
	for _, img := range imagePaths {
		if err := addFileToZip(zw, img, filepath.Base(img), zip.Store); err != nil {
			_ = zw.Close()
			_ = f.Close()
			_ = os.Remove(outPath)
			return "", err
		}
	}
	if err := zw.Close(); err != nil {
		_ = f.Close()
		_ = os.Remove(outPath)
		return "", err
	}
	if err := f.Close(); err != nil {
		_ = os.Remove(outPath)
		return "", err
	}
	return outPath, nil
}

type recoveryPartitionEntry struct {
	Part      string
	ImageName string
	SizeLabel string
}

func shellSingleQuote(s string) string {
	clean := strings.ReplaceAll(s, "\r", "")
	clean = strings.ReplaceAll(clean, "\n", " ")
	return "'" + strings.ReplaceAll(clean, "'", `'\''`) + "'"
}

func sanitizeBatchText(s string) string {
	r := strings.NewReplacer("\r", "", "\n", " ", `"`, "'", "%", "%%", "&", " ", "|", " ", "<", " ", ">", " ", "^", " ")
	return strings.TrimSpace(r.Replace(s))
}

func buildRecoveryUpdateBinary(boardName string, entries []recoveryPartitionEntry) string {
	var sb strings.Builder
	sb.WriteString("#!/sbin/sh\n")
	sb.WriteString("# OmniForge Recovery Flashable Installer (AnyKernel-style shell update-binary)\n")
	sb.WriteString("# Requires a custom recovery (TWRP / OrangeFox); stock recovery is NOT supported.\n\n")
	sb.WriteString("PATH=\"/sbin:/system/bin:/system/xbin:/vendor/bin:/usr/bin:/bin:$PATH\"\n")
	sb.WriteString("export PATH\n\n")
	sb.WriteString("OUTFD=\"$2\"\n")
	sb.WriteString("ZIPFILE=\"$3\"\n")
	sb.WriteString("WORKDIR=\"/tmp/omniforge\"\n")
	sb.WriteString("FLASHED=\"\"\n\n")

	sb.WriteString("ui_print() {\n")
	sb.WriteString("  if [ -n \"$OUTFD\" ] && [ -e \"/proc/self/fd/$OUTFD\" ]; then\n")
	sb.WriteString("    printf 'ui_print %s\\nui_print\\n' \"$1\" > \"/proc/self/fd/$OUTFD\"\n")
	sb.WriteString("  else\n")
	sb.WriteString("    printf '%s\\n' \"$1\"\n")
	sb.WriteString("  fi\n")
	sb.WriteString("}\n\n")

	sb.WriteString("cleanup() {\n")
	sb.WriteString("  if [ -d \"$WORKDIR\" ]; then\n")
	sb.WriteString("    rm -rf \"$WORKDIR\"\n")
	sb.WriteString("  fi\n")
	sb.WriteString("}\n\n")

	sb.WriteString("abort() {\n")
	sb.WriteString("  ui_print \"ERROR: $1\"\n")
	sb.WriteString("  if [ -n \"$FLASHED\" ]; then\n")
	sb.WriteString("    ui_print \"Already flashed partitions before failure: $FLASHED\"\n")
	sb.WriteString("  else\n")
	sb.WriteString("    ui_print \"No partitions were flashed before failure.\"\n")
	sb.WriteString("  fi\n")
	sb.WriteString("  cleanup\n")
	sb.WriteString("  exit 1\n")
	sb.WriteString("}\n\n")

	sb.WriteString("if [ -z \"$OUTFD\" ] || [ -z \"$ZIPFILE\" ]; then\n")
	sb.WriteString("  abort \"Invalid recovery arguments (expected: update-binary <ver> <fd> <zip>).\"\n")
	sb.WriteString("fi\n\n")
	sb.WriteString("if [ ! -f \"$ZIPFILE\" ]; then\n")
	sb.WriteString("  abort \"Zip package not found: $ZIPFILE\"\n")
	sb.WriteString("fi\n\n")

	sb.WriteString("ui_print \"========================================\"\n")
	fmt.Fprintf(&sb, "ui_print %s\n", shellSingleQuote("OmniForge Porting Package: "+strings.TrimSpace(boardName)))
	sb.WriteString("ui_print \"Custom Recovery Installer (TWRP / OrangeFox)\"\n")
	sb.WriteString("ui_print \"========================================\"\n\n")

	sb.WriteString("cleanup\n")
	sb.WriteString("mkdir -p \"$WORKDIR\"\n")
	sb.WriteString("if [ \"$?\" -ne 0 ]; then\n")
	sb.WriteString("  abort \"Failed to create temp directory: $WORKDIR\"\n")
	sb.WriteString("fi\n\n")

	sb.WriteString("ui_print \"Extracting images/ to $WORKDIR ...\"\n")
	sb.WriteString("unzip -o \"$ZIPFILE\" \"images/*\" -d \"$WORKDIR\"\n")
	sb.WriteString("RC=\"$?\"\n")
	sb.WriteString("if [ \"$RC\" -ne 0 ]; then\n")
	sb.WriteString("  abort \"Failed to extract images/ from zip (unzip exit $RC).\"\n")
	sb.WriteString("fi\n\n")

	sb.WriteString("# Detect current A/B slot suffix via getprop, falling back to /dev/block/by-name/*_a probe.\n")
	sb.WriteString("SLOT=\"$(getprop ro.boot.slot_suffix 2>/dev/null)\"\n")
	sb.WriteString("case \"$SLOT\" in\n")
	sb.WriteString("  a|b) SLOT=\"_$SLOT\" ;;\n")
	sb.WriteString("  _a|_b) ;;\n")
	sb.WriteString("  *) SLOT=\"\" ;;\n")
	sb.WriteString("esac\n")
	sb.WriteString("if [ -z \"$SLOT\" ]; then\n")
	sb.WriteString("  if [ -e \"/dev/block/by-name/boot_a\" ] || [ -e \"/dev/block/by-name/system_a\" ] || [ -e \"/dev/block/by-name/vbmeta_a\" ]; then\n")
	sb.WriteString("    SLOT=\"_a\"\n")
	sb.WriteString("  fi\n")
	sb.WriteString("fi\n\n")
	sb.WriteString("if [ -n \"$SLOT\" ]; then\n")
	sb.WriteString("  ui_print \"Detected A/B slot suffix: $SLOT\"\n")
	sb.WriteString("else\n")
	sb.WriteString("  ui_print \"Detected slot layout: A-only (no slot suffix)\"\n")
	sb.WriteString("fi\n\n")

	sb.WriteString("resolve_target() {\n")
	sb.WriteString("  PART=\"$1\"\n")
	sb.WriteString("  if [ \"$PART\" = \"super\" ]; then\n")
	sb.WriteString("    if [ -e \"/dev/block/by-name/super\" ]; then\n")
	sb.WriteString("      printf '%s' \"/dev/block/by-name/super\"\n")
	sb.WriteString("      return 0\n")
	sb.WriteString("    fi\n")
	sb.WriteString("    return 1\n")
	sb.WriteString("  fi\n\n")
	sb.WriteString("  EFF_SLOT=\"$SLOT\"\n")
	sb.WriteString("  if [ -z \"$EFF_SLOT\" ] && [ -e \"/dev/block/by-name/${PART}_a\" ]; then\n")
	sb.WriteString("    EFF_SLOT=\"_a\"\n")
	sb.WriteString("  fi\n\n")
	sb.WriteString("  if [ -n \"$EFF_SLOT\" ] && [ -e \"/dev/block/by-name/${PART}${EFF_SLOT}\" ]; then\n")
	sb.WriteString("    printf '%s' \"/dev/block/by-name/${PART}${EFF_SLOT}\"\n")
	sb.WriteString("    return 0\n")
	sb.WriteString("  fi\n")
	sb.WriteString("  if [ -e \"/dev/block/by-name/${PART}\" ]; then\n")
	sb.WriteString("    printf '%s' \"/dev/block/by-name/${PART}\"\n")
	sb.WriteString("    return 0\n")
	sb.WriteString("  fi\n")
	sb.WriteString("  if [ -n \"$EFF_SLOT\" ] && [ -e \"/dev/block/mapper/${PART}${EFF_SLOT}\" ]; then\n")
	sb.WriteString("    printf '%s' \"/dev/block/mapper/${PART}${EFF_SLOT}\"\n")
	sb.WriteString("    return 0\n")
	sb.WriteString("  fi\n")
	sb.WriteString("  if [ -e \"/dev/block/mapper/${PART}\" ]; then\n")
	sb.WriteString("    printf '%s' \"/dev/block/mapper/${PART}\"\n")
	sb.WriteString("    return 0\n")
	sb.WriteString("  fi\n")
	sb.WriteString("  return 1\n")
	sb.WriteString("}\n\n")

	sb.WriteString("flash_partition() {\n")
	sb.WriteString("  PART=\"$1\"\n")
	sb.WriteString("  IMG_NAME=\"$2\"\n")
	sb.WriteString("  SIZE_LABEL=\"$3\"\n")
	sb.WriteString("  IMG_PATH=\"$WORKDIR/images/$IMG_NAME\"\n\n")
	sb.WriteString("  if [ ! -f \"$IMG_PATH\" ]; then\n")
	sb.WriteString("    abort \"Extracted image missing for partition '$PART': $IMG_PATH\"\n")
	sb.WriteString("  fi\n\n")
	sb.WriteString("  TARGET=\"$(resolve_target \"$PART\")\"\n")
	sb.WriteString("  if [ \"$?\" -ne 0 ] || [ -z \"$TARGET\" ]; then\n")
	sb.WriteString("    abort \"Target block device not found for partition '$PART' (checked /dev/block/by-name/${PART}${SLOT} and /dev/block/by-name/${PART}).\"\n")
	sb.WriteString("  fi\n\n")
	sb.WriteString("  ui_print \"Flashing $PART ($SIZE_LABEL) -> $TARGET ...\"\n")
	sb.WriteString("  dd if=\"$IMG_PATH\" of=\"$TARGET\" bs=1048576\n")
	sb.WriteString("  RC=\"$?\"\n")
	sb.WriteString("  if [ \"$RC\" -ne 0 ]; then\n")
	sb.WriteString("    abort \"dd failed while flashing '$PART' to '$TARGET' (exit $RC).\"\n")
	sb.WriteString("  fi\n\n")
	sb.WriteString("  if [ -n \"$FLASHED\" ]; then\n")
	sb.WriteString("    FLASHED=\"$FLASHED, $PART\"\n")
	sb.WriteString("  else\n")
	sb.WriteString("    FLASHED=\"$PART\"\n")
	sb.WriteString("  fi\n")
	sb.WriteString("  ui_print \"OK: $PART flashed.\"\n")
	sb.WriteString("}\n\n")

	sb.WriteString("# Partition flash list\n")
	for _, ent := range entries {
		fmt.Fprintf(&sb, "flash_partition %s %s %s\n",
			shellSingleQuote(ent.Part),
			shellSingleQuote(ent.ImageName),
			shellSingleQuote(ent.SizeLabel),
		)
	}
	sb.WriteString("\nsync\n")
	sb.WriteString("cleanup\n")
	sb.WriteString("ui_print \"Done. Flashed partitions: $FLASHED\"\n")
	sb.WriteString("exit 0\n")
	return sb.String()
}

// ExportRecoveryZip packages selected partition images + an executable AnyKernel-style shell
// update-binary installer into a custom Recovery (TWRP / OrangeFox) flashable zip.
func ExportRecoveryZip(imagePaths []string, desiredZipPath, boardName string) (string, error) {
	if len(imagePaths) == 0 {
		return "", apperr.New(apperr.CodeInvalidPath, "导出卡刷包至少需要一个分区镜像。", "")
	}
	f, outPath, _, err := sysinfo.ReserveUniqueFile(desiredZipPath, 0o644)
	if err != nil {
		return "", apperr.Wrap(apperr.CodeStateSaveFailed, "创建卡刷包失败。", desiredZipPath, err)
	}
	zw := zip.NewWriter(f)

	entries := make([]recoveryPartitionEntry, 0, len(imagePaths))
	var tempRawDirs []string
	defer func() {
		for _, d := range tempRawDirs {
			_ = os.RemoveAll(d)
		}
	}()

	for _, img := range imagePaths {
		info, statErr := os.Stat(img)
		if statErr != nil {
			_ = zw.Close()
			_ = f.Close()
			_ = os.Remove(outPath)
			return "", apperr.Wrap(apperr.CodeFileNotFound, "打包卡刷包时无法读取镜像文件。", img, statErr)
		}
		base := filepath.Base(img)
		part := normalizePartName(base)
		packSrc := img
		packSize := info.Size()

		// Critical safety check: Recovery `dd` writes raw blocks directly and CANNOT unpack Android Sparse images.
		// Automatically convert sparse images to raw before embedding into images/ so flashing never bricks partitions.
		if _, isSparse, spErr := sparse.Inspect(img); spErr == nil && isSparse {
			tmpDir, tmpErr := os.MkdirTemp(filepath.Dir(outPath), ".omniforge-raw-*")
			if tmpErr != nil {
				_ = zw.Close()
				_ = f.Close()
				_ = os.Remove(outPath)
				return "", apperr.Wrap(apperr.CodeStateSaveFailed, "创建临时 Raw 转换目录失败（Sparse 转 Raw）。", img, tmpErr)
			}
			tempRawDirs = append(tempRawDirs, tmpDir)
			tmpPath := filepath.Join(tmpDir, base)
			if err := sparse.UnsparseToFile(context.Background(), img, tmpPath, nil); err != nil {
				_ = zw.Close()
				_ = f.Close()
				_ = os.Remove(outPath)
				return "", apperr.Wrap(apperr.CodeCorruptedInput, fmt.Sprintf("卡刷包打包前将 Sparse 镜像转为 Raw 失败：%s", base), img, err)
			}
			if rawInfo, rStatErr := os.Stat(tmpPath); rStatErr == nil {
				packSize = rawInfo.Size()
			}
			packSrc = tmpPath
		}

		if err := addFileToZip(zw, packSrc, "images/"+base, zip.Store); err != nil {
			_ = zw.Close()
			_ = f.Close()
			_ = os.Remove(outPath)
			return "", err
		}
		entries = append(entries, recoveryPartitionEntry{
			Part:      part,
			ImageName: base,
			SizeLabel: sysinfo.FormatBytesHuman(uint64(max(int64(0), packSize))),
		})
	}

	updateBinary := buildRecoveryUpdateBinary(boardName, entries)
	hdr := &zip.FileHeader{
		Name:   "META-INF/com/google/android/update-binary",
		Method: zip.Deflate,
	}
	hdr.SetMode(0o755)
	w, wErr := zw.CreateHeader(hdr)
	if wErr != nil {
		_ = zw.Close()
		_ = f.Close()
		_ = os.Remove(outPath)
		return "", apperr.Wrap(apperr.CodeStateSaveFailed, "写入卡刷包 update-binary 失败。", outPath, wErr)
	}
	if _, wErr = w.Write([]byte(updateBinary)); wErr != nil {
		_ = zw.Close()
		_ = f.Close()
		_ = os.Remove(outPath)
		return "", apperr.Wrap(apperr.CodeStateSaveFailed, "写入卡刷包 update-binary 内容失败。", outPath, wErr)
	}

	if err := zw.Close(); err != nil {
		_ = f.Close()
		_ = os.Remove(outPath)
		return "", err
	}
	if err := f.Close(); err != nil {
		_ = os.Remove(outPath)
		return "", err
	}
	return outPath, nil
}

// FastbootExportOptions controls additional safety scripts generated alongside flash_all.bat/.sh.
type FastbootExportOptions struct {
	InactiveSlotSafe bool `json:"inactiveSlotSafe"`
	IncludeWipeData  bool `json:"includeWipeData"`
}

// ExportFastbootFolder creates a fastboot-flashable directory containing images/ + flash_all.bat + flash_all.sh.
// Both scripts flash the current active slot by default and accept optional slot arguments (a / b / all),
// while keeping super partition un-suffixed.
func ExportFastbootFolder(imagePaths []string, desiredDir, boardName string) (string, error) {
	return ExportFastbootFolderWithOptions(imagePaths, desiredDir, boardName, FastbootExportOptions{})
}

// ExportFastbootFolderWithOptions exports a fastboot folder and optionally generates A/B inactive-slot
// safe-flashing scripts (flash_inactive_slot.bat/.sh) plus rollback templates (rollback_original.bat/.sh).
func ExportFastbootFolderWithOptions(imagePaths []string, desiredDir, boardName string, opts FastbootExportOptions) (string, error) {
	if len(imagePaths) == 0 {
		return "", apperr.New(apperr.CodeInvalidPath, "导出线刷包至少需要一个分区镜像。", "")
	}
	outDir, _, err := sysinfo.ReserveUniqueDir(desiredDir)
	if err != nil {
		return "", err
	}
	committed := false
	defer func() {
		if !committed {
			_ = os.RemoveAll(outDir)
		}
	}()
	imgDir := filepath.Join(outDir, "images")
	if err := os.MkdirAll(imgDir, 0o755); err != nil {
		return "", apperr.Wrap(apperr.CodeStateSaveFailed, "无法创建线刷包输出目录。", imgDir, err)
	}

	safeBatBoard := sanitizeBatchText(boardName)
	var bat, sh strings.Builder

	bat.WriteString("@echo off\r\n")
	bat.WriteString("setlocal\r\n")
	fmt.Fprintf(&bat, "rem OmniForge Porting Fastboot Package: %s\r\n", safeBatBoard)
	bat.WriteString("rem Slot usage (A/B & A-only):\r\n")
	bat.WriteString("rem   flash_all.bat          -> flash current active slot (default)\r\n")
	bat.WriteString("rem   flash_all.bat a        -> flash slot _a (fastboot flash <part>_a ...)\r\n")
	bat.WriteString("rem   flash_all.bat b        -> flash slot _b (fastboot flash <part>_b ...)\r\n")
	bat.WriteString("rem   flash_all.bat all      -> flash both slots (fastboot --slot=all flash <part> ...)\r\n")
	bat.WriteString("rem Note: super partition has no slot suffix and is always flashed as \"fastboot flash super\".\r\n\r\n")
	bat.WriteString("set \"SLOT_ARG=%~1\"\r\n")
	bat.WriteString("set \"SLOT_SUFFIX=\"\r\n")
	bat.WriteString("set \"SLOT_FLAG=\"\r\n")
	bat.WriteString("if /I \"%SLOT_ARG%\"==\"a\" set \"SLOT_SUFFIX=_a\"\r\n")
	bat.WriteString("if /I \"%SLOT_ARG%\"==\"_a\" set \"SLOT_SUFFIX=_a\"\r\n")
	bat.WriteString("if /I \"%SLOT_ARG%\"==\"b\" set \"SLOT_SUFFIX=_b\"\r\n")
	bat.WriteString("if /I \"%SLOT_ARG%\"==\"_b\" set \"SLOT_SUFFIX=_b\"\r\n")
	bat.WriteString("if /I \"%SLOT_ARG%\"==\"all\" set \"SLOT_FLAG=--slot=all \"\r\n")
	bat.WriteString("if not \"%SLOT_ARG%\"==\"\" if \"%SLOT_SUFFIX%\"==\"\" if \"%SLOT_FLAG%\"==\"\" (\r\n")
	bat.WriteString("  echo Unsupported slot argument: %SLOT_ARG% ^(use: a, b, all, or omit for current slot^)\r\n")
	bat.WriteString("  exit /b 1\r\n")
	bat.WriteString(")\r\n\r\n")
	fmt.Fprintf(&bat, "echo OmniForge Porting Fastboot Package: %s\r\n", safeBatBoard)
	bat.WriteString("if not \"%SLOT_SUFFIX%\"==\"\" echo Target slot: %SLOT_SUFFIX%\r\n")
	bat.WriteString("if not \"%SLOT_FLAG%\"==\"\" echo Target slot: all slots (--slot=all)\r\n")
	bat.WriteString("if \"%SLOT_ARG%\"==\"\" echo Target slot: current active slot (default)\r\n\r\n")

	sh.WriteString("#!/usr/bin/env sh\n")
	fmt.Fprintf(&sh, "# OmniForge Porting Fastboot Package: %s\n", strings.ReplaceAll(boardName, "\n", " "))
	sh.WriteString("# Slot usage (A/B & A-only):\n")
	sh.WriteString("#   ./flash_all.sh          -> flash current active slot (default)\n")
	sh.WriteString("#   ./flash_all.sh a        -> flash slot _a (fastboot flash <part>_a ...)\n")
	sh.WriteString("#   ./flash_all.sh b        -> flash slot _b (fastboot flash <part>_b ...)\n")
	sh.WriteString("#   ./flash_all.sh all      -> flash both slots (fastboot --slot=all flash <part> ...)\n")
	sh.WriteString("# Note: super partition has no slot suffix and is always flashed as \"fastboot flash super\".\n\n")
	sh.WriteString("SCRIPT_DIR=\"$(dirname \"$0\")\"\n")
	sh.WriteString("SLOT_ARG=\"$1\"\n")
	sh.WriteString("SLOT_SUFFIX=\"\"\n")
	sh.WriteString("SLOT_MODE=\"current\"\n\n")
	sh.WriteString("case \"$SLOT_ARG\" in\n")
	sh.WriteString("  \"\") ;;\n")
	sh.WriteString("  a|A|_a|_A) SLOT_SUFFIX=\"_a\"; SLOT_MODE=\"slot _a\" ;;\n")
	sh.WriteString("  b|B|_b|_B) SLOT_SUFFIX=\"_b\"; SLOT_MODE=\"slot _b\" ;;\n")
	sh.WriteString("  all|ALL) SLOT_MODE=\"all\" ;;\n")
	sh.WriteString("  *)\n")
	sh.WriteString("    echo \"Unsupported slot argument: $SLOT_ARG (use: a, b, all, or omit for current slot)\" >&2\n")
	sh.WriteString("    exit 1\n")
	sh.WriteString("    ;;\n")
	sh.WriteString("esac\n\n")
	sh.WriteString("flash_fb() {\n")
	sh.WriteString("  PART=\"$1\"\n")
	sh.WriteString("  IMG=\"$2\"\n")
	sh.WriteString("  if [ \"$PART\" = \"super\" ]; then\n")
	sh.WriteString("    echo \"Flashing super -> $IMG ...\"\n")
	sh.WriteString("    fastboot flash super \"$SCRIPT_DIR/images/$IMG\"\n")
	sh.WriteString("  elif [ \"$SLOT_MODE\" = \"all\" ]; then\n")
	sh.WriteString("    echo \"Flashing $PART (all slots) -> $IMG ...\"\n")
	sh.WriteString("    fastboot --slot=all flash \"$PART\" \"$SCRIPT_DIR/images/$IMG\"\n")
	sh.WriteString("  else\n")
	sh.WriteString("    echo \"Flashing ${PART}${SLOT_SUFFIX} -> $IMG ...\"\n")
	sh.WriteString("    fastboot flash \"${PART}${SLOT_SUFFIX}\" \"$SCRIPT_DIR/images/$IMG\"\n")
	sh.WriteString("  fi\n")
	sh.WriteString("  RC=\"$?\"\n")
	sh.WriteString("  if [ \"$RC\" -ne 0 ]; then\n")
	sh.WriteString("    echo \"ERROR: fastboot failed on $PART (exit $RC).\" >&2\n")
	sh.WriteString("    exit 1\n")
	sh.WriteString("  fi\n")
	sh.WriteString("}\n\n")
	fmt.Fprintf(&sh, "echo %s\n", shellSingleQuote("OmniForge Porting Fastboot Package: "+strings.TrimSpace(boardName)))
	sh.WriteString("echo \"Target slot: $SLOT_MODE\"\n")

	type partImg struct {
		part string
		base string
	}
	entries := make([]partImg, 0, len(imagePaths))
	escapeBatQuoted := func(s string) string {
		// Inside double-quoted Windows .bat arguments (with delayed expansion OFF), doubling '%'
		// prevents %VAR% expansion while double quotes neutralize spaces, ';', '&', '|', '<', '>', '^', '(', ')'.
		s = strings.ReplaceAll(s, "%", "%%")
		s = strings.ReplaceAll(s, "\r", "")
		s = strings.ReplaceAll(s, "\n", "")
		return s
	}
	isSimpleBatToken := func(s string) bool {
		if s == "" {
			return false
		}
		for _, r := range s {
			if !((r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '_' || r == '-') {
				return false
			}
		}
		return true
	}
	formatBatPartWithSuffix := func(part, suffix string) string {
		if isSimpleBatToken(part) {
			return part + suffix
		}
		return `"` + escapeBatQuoted(part) + suffix + `"`
	}
	hasSuper := false
	for _, img := range imagePaths {
		base := filepath.Base(img)
		if base == "" || base == "." || base == ".." || !filepath.IsLocal(base) || strings.ContainsAny(base, "\"\r\n\x00/\\") {
			return "", apperr.New(apperr.CodeInvalidPath, "导出镜像文件名包含非法控制字符或引号，已阻止生成脚本。", base)
		}
		part := normalizePartName(base)
		if strings.ContainsAny(part, "\"\r\n\x00/\\") {
			return "", apperr.New(apperr.CodeInvalidPath, "导出分区名称包含非法控制字符或引号，已阻止生成脚本。", part)
		}
		if err := copyFileSimple(img, filepath.Join(imgDir, base)); err != nil {
			return "", err
		}
		entries = append(entries, partImg{part: part, base: base})
		safeBase := escapeBatQuoted(base)
		if part == "super" {
			hasSuper = true
			fmt.Fprintf(&bat, "fastboot flash super \"%%~dp0images\\%s\" || exit /b 1\r\n", safeBase)
		} else {
			fmt.Fprintf(&bat, "fastboot %%SLOT_FLAG%%flash %s \"%%~dp0images\\%s\" || exit /b 1\r\n", formatBatPartWithSuffix(part, "%SLOT_SUFFIX%"), safeBase)
		}
		fmt.Fprintf(&sh, "flash_fb %s %s\n", shellSingleQuote(part), shellSingleQuote(base))
	}
	if opts.IncludeWipeData {
		bat.WriteString("fastboot -w || exit /b 1\r\n")
		sh.WriteString("fastboot -w || exit 1\n")
	}
	bat.WriteString("fastboot reboot\r\n")
	bat.WriteString("endlocal\r\n")
	sh.WriteString("fastboot reboot\n")

	if err := os.WriteFile(filepath.Join(outDir, "flash_all.bat"), []byte(bat.String()), 0o644); err != nil {
		return "", err
	}
	if err := os.WriteFile(filepath.Join(outDir, "flash_all.sh"), []byte(sh.String()), 0o755); err != nil {
		return "", err
	}

	if opts.InactiveSlotSafe {
		var inBat, inSh, rbBat, rbSh strings.Builder

		inBat.WriteString("@echo off\r\n")
		inBat.WriteString("setlocal\r\n")
		fmt.Fprintf(&inBat, "rem OmniForge A/B Inactive-Slot Safe Flasher: %s\r\n", safeBatBoard)
		inBat.WriteString("rem Detects current active slot and flashes ONLY the opposite slot so your working slot remains intact.\r\n")
		if hasSuper {
			inBat.WriteString("echo [WARNING] super.img is shared between A and B slots! Back up original super before flashing.\r\n")
		}
		inBat.WriteString("set \"CUR_SLOT=\"\r\n")
		inBat.WriteString("for /f \"tokens=2 delims=: \" %%A in ('fastboot getvar current-slot 2^>^&1 ^| findstr /I \"current-slot\"') do set \"CUR_SLOT=%%A\"\r\n")
		inBat.WriteString("set \"CUR_SLOT=%CUR_SLOT:_=%\"\r\n")
		inBat.WriteString("if /I \"%CUR_SLOT%\"==\"a\" (\r\n")
		inBat.WriteString("  set \"TARGET_SLOT=b\"\r\n")
		inBat.WriteString(") else if /I \"%CUR_SLOT%\"==\"b\" (\r\n")
		inBat.WriteString("  set \"TARGET_SLOT=a\"\r\n")
		inBat.WriteString(") else (\r\n")
		inBat.WriteString("  echo [ERROR] Unable to detect A/B current-slot via fastboot ^(got: %CUR_SLOT%^). Aborted safely.\r\n")
		inBat.WriteString("  exit /b 1\r\n")
		inBat.WriteString(")\r\n")
		inBat.WriteString("echo Current active slot: _%CUR_SLOT%  ^|  Safe target (inactive) slot: _%TARGET_SLOT%\r\n")
		for _, e := range entries {
			safeBase := escapeBatQuoted(e.base)
			if e.part == "super" {
				fmt.Fprintf(&inBat, "fastboot flash super \"%%~dp0images\\%s\" || exit /b 1\r\n", safeBase)
			} else {
				fmt.Fprintf(&inBat, "fastboot flash %s \"%%~dp0images\\%s\" || exit /b 1\r\n", formatBatPartWithSuffix(e.part, "_%TARGET_SLOT%"), safeBase)
			}
		}
		inBat.WriteString("fastboot set_active %TARGET_SLOT% || exit /b 1\r\n")
		inBat.WriteString("echo Done! If boot fails, enter fastboot and run: fastboot set_active %CUR_SLOT%\r\n")
		inBat.WriteString("fastboot reboot\r\n")
		inBat.WriteString("endlocal\r\n")

		inSh.WriteString("#!/usr/bin/env sh\n")
		fmt.Fprintf(&inSh, "# OmniForge A/B Inactive-Slot Safe Flasher: %s\n", strings.ReplaceAll(boardName, "\n", " "))
		inSh.WriteString("SCRIPT_DIR=\"$(dirname \"$0\")\"\n")
		if hasSuper {
			inSh.WriteString("echo \"[WARNING] super.img is shared across slots A/B! Back up original super before flashing.\"\n")
		}
		inSh.WriteString("CUR_SLOT=\"$(fastboot getvar current-slot 2>&1 | awk -F': ' '/current-slot/{print $2}' | tr -d '\\r\\n _')\"\n")
		inSh.WriteString("case \"$CUR_SLOT\" in\n")
		inSh.WriteString("  a|A) TARGET_SLOT=\"b\"; CUR_SLOT=\"a\" ;;\n")
		inSh.WriteString("  b|B) TARGET_SLOT=\"a\"; CUR_SLOT=\"b\" ;;\n")
		inSh.WriteString("  *)\n")
		inSh.WriteString("    echo \"[ERROR] Unable to detect A/B current-slot (got: '$CUR_SLOT'). Aborted safely.\" >&2\n")
		inSh.WriteString("    exit 1\n")
		inSh.WriteString("    ;;\n")
		inSh.WriteString("esac\n")
		inSh.WriteString("echo \"Current active slot: _${CUR_SLOT} | Safe target (inactive) slot: _${TARGET_SLOT}\"\n")
		for _, e := range entries {
			if e.part == "super" {
				fmt.Fprintf(&inSh, "fastboot flash super \"$SCRIPT_DIR/images/\"%s || exit 1\n", shellSingleQuote(e.base))
			} else {
				fmt.Fprintf(&inSh, "fastboot flash %s\"_${TARGET_SLOT}\" \"$SCRIPT_DIR/images/\"%s || exit 1\n", shellSingleQuote(e.part), shellSingleQuote(e.base))
			}
		}
		inSh.WriteString("fastboot set_active \"$TARGET_SLOT\" || exit 1\n")
		inSh.WriteString("echo \"Done! If boot fails, enter fastboot and run: fastboot set_active ${CUR_SLOT}\"\n")
		inSh.WriteString("fastboot reboot\n")

		rbBat.WriteString("@echo off\r\n")
		rbBat.WriteString("setlocal\r\n")
		fmt.Fprintf(&rbBat, "rem OmniForge Rollback Script: %s\r\n", safeBatBoard)
		rbBat.WriteString("rem Usage:\r\n")
		rbBat.WriteString("rem   1) Slot rollback only: rollback_original.bat a   (or b)\r\n")
		rbBat.WriteString("rem   2) Image rollback: put your stock backup .img files into backup_images\\ then run rollback_original.bat\r\n\r\n")
		rbBat.WriteString("set \"SWITCH_SLOT=%~1\"\r\n")
		rbBat.WriteString("if /I \"%SWITCH_SLOT%\"==\"a\" (\r\n")
		rbBat.WriteString("  fastboot set_active a || exit /b 1\r\n")
		rbBat.WriteString("  fastboot reboot\r\n")
		rbBat.WriteString("  exit /b 0\r\n")
		rbBat.WriteString(")\r\n")
		rbBat.WriteString("if /I \"%SWITCH_SLOT%\"==\"b\" (\r\n")
		rbBat.WriteString("  fastboot set_active b || exit /b 1\r\n")
		rbBat.WriteString("  fastboot reboot\r\n")
		rbBat.WriteString("  exit /b 0\r\n")
		rbBat.WriteString(")\r\n")
		rbBat.WriteString("if not exist \"%~dp0backup_images\\\" (\r\n")
		rbBat.WriteString("  echo [ERROR] backup_images\\ folder not found. Place stock backup .img files there or pass slot a/b.\r\n")
		rbBat.WriteString("  exit /b 1\r\n")
		rbBat.WriteString(")\r\n")
		for _, e := range entries {
			safeBase := escapeBatQuoted(e.base)
			fmt.Fprintf(&rbBat, "if exist \"%%~dp0backup_images\\%s\" fastboot flash %s \"%%~dp0backup_images\\%s\" || exit /b 1\r\n", safeBase, formatBatPartWithSuffix(e.part, ""), safeBase)
		}
		rbBat.WriteString("fastboot reboot\r\n")
		rbBat.WriteString("endlocal\r\n")

		rbSh.WriteString("#!/usr/bin/env sh\n")
		fmt.Fprintf(&rbSh, "# OmniForge Rollback Script: %s\n", strings.ReplaceAll(boardName, "\n", " "))
		rbSh.WriteString("SCRIPT_DIR=\"$(dirname \"$0\")\"\n")
		rbSh.WriteString("if [ \"$1\" = \"a\" ] || [ \"$1\" = \"b\" ]; then\n")
		rbSh.WriteString("  fastboot set_active \"$1\" || exit 1\n")
		rbSh.WriteString("  fastboot reboot\n")
		rbSh.WriteString("  exit 0\n")
		rbSh.WriteString("fi\n")
		rbSh.WriteString("if [ ! -d \"$SCRIPT_DIR/backup_images\" ]; then\n")
		rbSh.WriteString("  echo \"[ERROR] backup_images/ folder not found. Place stock backup .img files there or pass slot a/b.\" >&2\n")
		rbSh.WriteString("  exit 1\n")
		rbSh.WriteString("fi\n")
		for _, e := range entries {
			fmt.Fprintf(&rbSh, "if [ -f \"$SCRIPT_DIR/backup_images/\"%s ]; then fastboot flash %s \"$SCRIPT_DIR/backup_images/\"%s || exit 1; fi\n", shellSingleQuote(e.base), shellSingleQuote(e.part), shellSingleQuote(e.base))
		}
		rbSh.WriteString("fastboot reboot\n")

		if err := os.WriteFile(filepath.Join(outDir, "flash_inactive_slot.bat"), []byte(inBat.String()), 0o644); err != nil {
			return "", err
		}
		if err := os.WriteFile(filepath.Join(outDir, "flash_inactive_slot.sh"), []byte(inSh.String()), 0o755); err != nil {
			return "", err
		}
		if err := os.WriteFile(filepath.Join(outDir, "rollback_original.bat"), []byte(rbBat.String()), 0o644); err != nil {
			return "", err
		}
		if err := os.WriteFile(filepath.Join(outDir, "rollback_original.sh"), []byte(rbSh.String()), 0o755); err != nil {
			return "", err
		}
		_ = os.MkdirAll(filepath.Join(outDir, "backup_images"), 0o755)
	}

	committed = true
	return outDir, nil
}

func addFileToZip(zw *zip.Writer, srcPath, zipName string, method uint16) error {
	f, err := os.Open(srcPath)
	if err != nil {
		return apperr.Wrap(apperr.CodeFileNotFound, "打包时无法读取源文件。", srcPath, err)
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return err
	}
	hdr, err := zip.FileInfoHeader(info)
	if err != nil {
		return err
	}
	hdr.Name = zipName
	hdr.Method = method
	w, err := zw.CreateHeader(hdr)
	if err != nil {
		return err
	}
	_, err = io.Copy(w, f)
	return err
}

// SearchWorkTreeFilesByName searches rootDir for regular files matching targetBaseName (case-insensitive)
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
// (or all HALs when filters is empty), including same-version matches so read-only checks (C4) show both sides.
func InspectVintfHals(donorRoot, baseRoot string, filters []string) VintfDiffReport {
	donorFiles, donorHals := scanVintfTree(donorRoot)
	baseFiles, baseHals := scanVintfTree(baseRoot)

	allNames := make(map[string]bool)
	for n := range donorHals {
		allNames[n] = true
	}
	for n := range baseHals {
		allNames[n] = true
	}
	names := make([]string, 0, len(allNames))
	for n := range allNames {
		if len(filters) > 0 {
			matched := false
			low := strings.ToLower(n)
			for _, f := range filters {
				ft := strings.ToLower(strings.TrimSpace(f))
				if ft != "" && strings.Contains(low, ft) {
					matched = true
					break
				}
			}
			if !matched {
				continue
			}
		}
		names = append(names, n)
	}
	sort.Strings(names)

	items := make([]VintfDiffItem, 0, len(names))
	for _, n := range names {
		dh, hasD := donorHals[n]
		bh, hasB := baseHals[n]
		kind := "match"
		if hasD && !hasB {
			kind = "donor_only"
		} else if !hasD && hasB {
			kind = "base_only"
		} else if dh.Version != bh.Version {
			kind = "conflict"
		}
		items = append(items, VintfDiffItem{
			Name:         n,
			DonorVersion: dh.Version,
			BaseVersion:  bh.Version,
			Kind:         kind,
		})
	}
	return VintfDiffReport{
		DonorFiles: donorFiles,
		BaseFiles:  baseFiles,
		Items:      items,
	}
}
