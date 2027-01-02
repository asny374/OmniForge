package porting

import (
	"fmt"
	iofs "io/fs"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"

	"omniforge/internal/core/apperr"
	"omniforge/internal/core/safepath"
)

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

// ApplyPropDecisions writes user-selected PropDiffItem choices onto targetRoot's .prop files.
func ApplyPropDecisions(targetRoot string, items []PropDiffItem, snaps *SnapshotStore, snap *SnapshotManifest) ([]string, error) {
	cleanTarget := filepath.Clean(strings.TrimSpace(targetRoot))
	if cleanTarget == "" || cleanTarget == "." {
		return nil, apperr.New(apperr.CodeInvalidPath, "Prop 合并未指定目标工作树目录。", "")
	}
	// Discover actual .prop file paths keyed by normalized group (skipping symlinks/junctions)
	groupToFiles := make(map[string][]string)
	_ = filepath.WalkDir(cleanTarget, func(p string, d iofs.DirEntry, err error) error {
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
		if !strings.HasSuffix(strings.ToLower(d.Name()), ".prop") {
			return nil
		}
		if safepath.EnsureSafeTarget(cleanTarget, p) != nil {
			return nil
		}
		rel, rErr := filepath.Rel(cleanTarget, p)
		if rErr != nil {
			return nil
		}
		g := normalizePropGroup(filepath.ToSlash(rel))
		groupToFiles[g] = append(groupToFiles[g], p)
		return nil
	})
	for g := range groupToFiles {
		sort.Strings(groupToFiles[g])
	}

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
			if err := safepath.EnsureSafeTarget(cleanTarget, propFile); err != nil {
				return changed, apperr.Wrap(apperr.CodeInvalidPath, "Prop 目标路径越界或为符号链接/联接点，已拒绝写入。", propFile, err)
			}
			if err := snaps.RecordBeforeWrite(snap, propFile); err != nil {
				return changed, err
			}
			if err := safepath.WriteFileInRoot(cleanTarget, propFile, []byte(strings.Join(outLines, "\n")+"\n"), 0o644); err != nil {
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
