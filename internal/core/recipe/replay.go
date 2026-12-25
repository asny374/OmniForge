package recipe

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"omniforge/internal/core/apperr"
	"omniforge/internal/core/debloat"
	"omniforge/internal/core/propedit"
)

// CompatibilityIssue describes one blocking incompatibility between a recipe and a target worktree.
type CompatibilityIssue struct {
	Kind     string `json:"kind"` // partition_mismatch | filesystem_mismatch | missing_file | missing_app_dir
	Target   string `json:"target"`
	Expected string `json:"expected,omitempty"`
	Actual   string `json:"actual,omitempty"`
	Message  string `json:"message"`
}

// CompatibilityReport summarizes the pre-replay compatibility check result (Spec Section 5).
type CompatibilityReport struct {
	RecipeName       string               `json:"recipeName"`
	Compatible       bool                 `json:"compatible"`
	TargetWorkTree   string               `json:"targetWorkTree"`
	TargetPartition  string               `json:"targetPartition"`
	TargetFilesystem string               `json:"targetFilesystem"`
	CheckedFiles     int                  `json:"checkedFiles"`
	CheckedAppDirs   int                  `json:"checkedAppDirs"`
	Issues           []CompatibilityIssue `json:"issues"`
}

// PropReplayItem records the outcome of replaying one PropEditRule.
type PropReplayItem struct {
	File         string `json:"file"`
	Key          string `json:"key"`
	Action       string `json:"action"` // set | append | delete | unchanged
	AppliedCount int    `json:"appliedCount"`
}

// ReplayResult captures the complete outcome of replaying a recipe on a target worktree.
type ReplayResult struct {
	RecipeName       string                `json:"recipeName"`
	Compatibility    CompatibilityReport   `json:"compatibility"`
	PropEditsApplied int                   `json:"propEditsApplied"`
	PropFilesTouched []string              `json:"propFilesTouched"`
	PropItems        []PropReplayItem      `json:"propItems,omitempty"`
	DebloatModule    *debloat.ModuleResult `json:"debloatModule,omitempty"`
	DebloatRemove    *debloat.RemoveResult `json:"debloatRemove,omitempty"`
	ReplayedAt       string                `json:"replayedAt"`
}

// CheckCompatibility verifies that targetWorkTree matches the recipe's partition,
// filesystem, required prop files, and required preinstalled app directories without
// modifying any file.
func CheckCompatibility(
	ctx context.Context,
	doc Document,
	targetWorkTree string,
	targetPartition string,
	targetFilesystem string,
) (CompatibilityReport, error) {
	if err := Validate(&doc); err != nil {
		return CompatibilityReport{}, err
	}
	if strings.TrimSpace(targetWorkTree) == "" {
		return CompatibilityReport{}, apperr.New(apperr.CodeInvalidPath, "请选择目标解包分区目录。", "")
	}
	absTree, err := filepath.Abs(filepath.Clean(targetWorkTree))
	if err != nil {
		return CompatibilityReport{}, apperr.Wrap(apperr.CodeInvalidPath, "无法解析目标解包目录路径。", targetWorkTree, err)
	}
	info, err := os.Lstat(absTree)
	if err != nil {
		return CompatibilityReport{}, apperr.Wrap(apperr.CodeFileNotFound, "目标解包目录不存在。", absTree, err)
	}
	if !info.IsDir() {
		return CompatibilityReport{}, apperr.New(apperr.CodeInvalidPath, "目标路径不是普通目录。", absTree)
	}

	normPart := NormalizePartition(targetPartition)
	normFS := NormalizeFilesystem(targetFilesystem)
	report := CompatibilityReport{
		RecipeName:       doc.Meta.Name,
		TargetWorkTree:   absTree,
		TargetPartition:  normPart,
		TargetFilesystem: normFS,
		Issues:           make([]CompatibilityIssue, 0),
	}

	if normPart == "" {
		report.Issues = append(report.Issues, CompatibilityIssue{
			Kind:     "partition_mismatch",
			Target:   "partition",
			Expected: doc.TargetLayout.Partition,
			Actual:   "未读到",
			Message:  fmt.Sprintf("目标解包目录未读到分区名，无法匹配配方要求的分区 %s。", doc.TargetLayout.Partition),
		})
	} else if normPart != doc.TargetLayout.Partition {
		report.Issues = append(report.Issues, CompatibilityIssue{
			Kind:     "partition_mismatch",
			Target:   "partition",
			Expected: doc.TargetLayout.Partition,
			Actual:   normPart,
			Message:  fmt.Sprintf("目标分区不兼容：配方面向 %s，当前目标为 %s。", doc.TargetLayout.Partition, normPart),
		})
	}

	if doc.TargetLayout.Filesystem != "" {
		if normFS == "" {
			report.Issues = append(report.Issues, CompatibilityIssue{
				Kind:     "filesystem_mismatch",
				Target:   "filesystem",
				Expected: doc.TargetLayout.Filesystem,
				Actual:   "未读到",
				Message:  fmt.Sprintf("目标解包目录未读到文件系统类型，无法匹配配方要求的 %s。", doc.TargetLayout.Filesystem),
			})
		} else if normFS != doc.TargetLayout.Filesystem {
			report.Issues = append(report.Issues, CompatibilityIssue{
				Kind:     "filesystem_mismatch",
				Target:   "filesystem",
				Expected: doc.TargetLayout.Filesystem,
				Actual:   normFS,
				Message:  fmt.Sprintf("目标文件系统不兼容：配方面向 %s，当前目标为 %s。", doc.TargetLayout.Filesystem, normFS),
			})
		}
	}

	root, err := os.OpenRoot(absTree)
	if err != nil {
		return CompatibilityReport{}, apperr.Wrap(apperr.CodeInvalidPath, "无法打开目标解包目录。", absTree, err)
	}
	defer root.Close()

	for _, rel := range doc.TargetLayout.RequiredFiles {
		select {
		case <-ctx.Done():
			return CompatibilityReport{}, apperr.Wrap(apperr.CodeTaskCancelled, "兼容性校验已取消。", "", ctx.Err())
		default:
		}
		report.CheckedFiles++
		if err := verifyRegularFileInRoot(root, rel); err != nil {
			report.Issues = append(report.Issues, CompatibilityIssue{
				Kind:     "missing_file",
				Target:   rel,
				Expected: "regular file",
				Actual:   "missing_or_invalid",
				Message:  fmt.Sprintf("目标布局缺少所需普通文件或存在非普通文件：%s", rel),
			})
		}
	}

	if len(doc.TargetLayout.RequiredAppDirs) > 0 {
		scan, err := debloat.ScanWorkTree(ctx, absTree, targetPartition)
		if err != nil {
			return CompatibilityReport{}, err
		}
		foundApps := make(map[string]bool, len(scan.Apps))
		for _, app := range scan.Apps {
			foundApps[app.RelPath] = true
		}
		for _, appRel := range doc.TargetLayout.RequiredAppDirs {
			report.CheckedAppDirs++
			if !foundApps[appRel] {
				report.Issues = append(report.Issues, CompatibilityIssue{
					Kind:     "missing_app_dir",
					Target:   appRel,
					Expected: "preinstalled app directory",
					Actual:   "missing",
					Message:  fmt.Sprintf("目标分区中未找到配方要求精简的应用目录：%s", appRel),
				})
			}
		}
	}

	report.Compatible = len(report.Issues) == 0
	return report, nil
}

// Replay verifies compatibility and applies all prop edits (with propedit revision history)
// and optional debloat actions to targetWorkTree.
// When target layout is incompatible, Replay blocks with OF-4001 and mutates zero files.
func Replay(
	ctx context.Context,
	doc Document,
	targetWorkTree string,
	contextDir string,
	stateDir string,
	targetPartition string,
	targetFilesystem string,
	moduleOutputZip string,
) (ReplayResult, error) {
	if err := Validate(&doc); err != nil {
		return ReplayResult{}, err
	}
	compat, err := CheckCompatibility(ctx, doc, targetWorkTree, targetPartition, targetFilesystem)
	if err != nil {
		return ReplayResult{}, err
	}
	if !compat.Compatible {
		reasons := make([]string, 0, len(compat.Issues))
		for _, issue := range compat.Issues {
			reasons = append(reasons, issue.Message)
		}
		return ReplayResult{
				RecipeName:    doc.Meta.Name,
				Compatibility: compat,
			}, apperr.New(
				apperr.CodePrecheckBlocked,
				fmt.Sprintf("目标包布局与配方不兼容（共 %d 项不匹配），已拦截重放且未修改任何文件。", len(compat.Issues)),
				strings.Join(reasons, " | "),
			)
	}

	result := ReplayResult{
		RecipeName:       doc.Meta.Name,
		Compatibility:    compat,
		PropFilesTouched: make([]string, 0),
		PropItems:        make([]PropReplayItem, 0, len(doc.PropEdits)),
	}

	if len(doc.PropEdits) > 0 {
		touchedSet := make(map[string]bool)
		// Group rules by target file while preserving first-seen file order and rule order within each file.
		fileOrder := make([]string, 0)
		rulesByFile := make(map[string][]PropEditRule)
		for _, rule := range doc.PropEdits {
			if _, ok := rulesByFile[rule.File]; !ok {
				fileOrder = append(fileOrder, rule.File)
			}
			rulesByFile[rule.File] = append(rulesByFile[rule.File], rule)
		}

		for _, relFile := range fileOrder {
			select {
			case <-ctx.Done():
				return result, apperr.Wrap(apperr.CodeTaskCancelled, "配方重放已取消。", relFile, ctx.Err())
			default:
			}
			absFile := filepath.Join(compat.TargetWorkTree, filepath.FromSlash(relFile))
			pf, err := propedit.Open(compat.TargetWorkTree, contextDir, stateDir, absFile)
			if err != nil {
				return result, err
			}
			fileErr := func() error {
				defer pf.Close()
				for _, rule := range rulesByFile[relFile] {
					item, err := applyPropRule(pf, rule)
					if err != nil {
						return err
					}
					result.PropItems = append(result.PropItems, item)
					if item.AppliedCount > 0 {
						result.PropEditsApplied += item.AppliedCount
						if !touchedSet[relFile] {
							touchedSet[relFile] = true
							result.PropFilesTouched = append(result.PropFilesTouched, relFile)
						}
					}
				}
				return nil
			}()
			if fileErr != nil {
				return result, fileErr
			}
		}
		slices.Sort(result.PropFilesTouched)
	}

	if doc.Debloat != nil && len(doc.Debloat.Paths) > 0 {
		switch doc.Debloat.Mode {
		case debloat.ModeModule:
			if strings.TrimSpace(moduleOutputZip) == "" {
				return result, apperr.New(apperr.CodeInvalidPath, "精简模块重放缺少输出 ZIP 路径。", "")
			}
			scan, selected, err := debloat.SelectApps(ctx, compat.TargetWorkTree, targetPartition, doc.Debloat.Paths)
			if err != nil {
				return result, err
			}
			modRes, err := debloat.BuildModuleZIP(ctx, scan, selected, moduleOutputZip)
			if err != nil {
				return result, err
			}
			result.DebloatModule = &modRes
		case debloat.ModeRemove:
			remRes, err := debloat.RemoveFromWorkTree(ctx, compat.TargetWorkTree, targetPartition, doc.Debloat.Paths)
			if err != nil {
				return result, err
			}
			result.DebloatRemove = &remRes
		default:
			return result, apperr.New(apperr.CodeConfigParseFailed, "不支持的配方精简模式。", doc.Debloat.Mode)
		}
	}

	result.ReplayedAt = time.Now().Format(time.RFC3339)
	return result, nil
}

func applyPropRule(pf *propedit.File, rule PropEditRule) (PropReplayItem, error) {
	snap, err := pf.Snapshot()
	if err != nil {
		return PropReplayItem{}, err
	}
	matches := make([]propedit.Property, 0)
	for _, prop := range snap.Properties {
		if prop.Key == rule.Key {
			matches = append(matches, prop)
		}
	}

	if rule.Delete {
		if len(matches) == 0 {
			return PropReplayItem{File: rule.File, Key: rule.Key, Action: "unchanged", AppliedCount: 0}, nil
		}
		// Delete from bottom line upward so line numbers of earlier matches remain stable.
		slices.SortFunc(matches, func(a, b propedit.Property) int { return b.Line - a.Line })
		applied := 0
		curSHA := snap.SHA256
		for _, m := range matches {
			nextSnap, err := pf.Apply(curSHA, propedit.Edit{
				Line:   m.Line,
				Key:    rule.Key,
				Delete: true,
			})
			if err != nil {
				return PropReplayItem{}, err
			}
			if nextSnap.SHA256 != curSHA {
				applied++
				curSHA = nextSnap.SHA256
			}
		}
		return PropReplayItem{File: rule.File, Key: rule.Key, Action: "delete", AppliedCount: applied}, nil
	}

	if len(matches) == 0 {
		nextSnap, err := pf.Apply(snap.SHA256, propedit.Edit{
			Line:  0,
			Key:   rule.Key,
			Value: rule.Value,
		})
		if err != nil {
			return PropReplayItem{}, err
		}
		applied := 0
		if nextSnap.SHA256 != snap.SHA256 {
			applied = 1
		}
		return PropReplayItem{File: rule.File, Key: rule.Key, Action: "append", AppliedCount: applied}, nil
	}

	applied := 0
	curSHA := snap.SHA256
	for _, m := range matches {
		if m.Value == rule.Value {
			continue
		}
		nextSnap, err := pf.Apply(curSHA, propedit.Edit{
			Line:  m.Line,
			Key:   rule.Key,
			Value: rule.Value,
		})
		if err != nil {
			return PropReplayItem{}, err
		}
		if nextSnap.SHA256 != curSHA {
			applied++
			curSHA = nextSnap.SHA256
		}
	}
	action := "set"
	if applied == 0 {
		action = "unchanged"
	}
	return PropReplayItem{File: rule.File, Key: rule.Key, Action: action, AppliedCount: applied}, nil
}

func verifyRegularFileInRoot(root *os.Root, relPosix string) error {
	parts := strings.Split(relPosix, "/")
	cur := ""
	for i, seg := range parts {
		if cur == "" {
			cur = seg
		} else {
			cur = filepath.Join(cur, seg)
		}
		info, err := root.Lstat(cur)
		if err != nil {
			return err
		}
		isLast := i == len(parts)-1
		if isLast {
			if !info.Mode().IsRegular() {
				return fmt.Errorf("not a regular file: %s", relPosix)
			}
		} else if !info.IsDir() {
			return fmt.Errorf("non-directory path segment: %s", cur)
		}
	}
	return nil
}
