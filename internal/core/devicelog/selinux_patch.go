package devicelog

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"omniforge/internal/core/apperr"
	"omniforge/internal/core/safepath"
	"omniforge/internal/core/toolset"
)

// SELinuxPatchPreview summarizes a dry-run diff preview before modifying a policy file.
type SELinuxPatchPreview struct {
	WorkTreeRoot          string   `json:"workTreeRoot"`
	TargetRelPath         string   `json:"targetRelPath"`
	TargetAbsPath         string   `json:"targetAbsPath"`
	Format                string   `json:"format"` // cil | te
	FileExists            bool     `json:"fileExists"`
	SelectedCount         int      `json:"selectedCount"`
	AddedCount            int      `json:"addedCount"`
	SkippedDuplicateCount int      `json:"skippedDuplicateCount"`
	AddedStatements       []string `json:"addedStatements"`
	DiffText              string   `json:"diffText"`
	PatchedContent        string   `json:"-"`
	Disclaimer            string   `json:"disclaimer"`
}

// DetectSELinuxPatchFormat chooses "cil" or "te" based on explicit override or target file extension.
func DetectSELinuxPatchFormat(targetPath, requestedFormat string) string {
	f := strings.ToLower(strings.TrimSpace(requestedFormat))
	if f == "cil" || f == "te" {
		return f
	}
	if strings.HasSuffix(strings.ToLower(strings.TrimSpace(targetPath)), ".te") {
		return "te"
	}
	return "cil"
}

// FormatSELinuxRuleStatement formats one SELinuxAllowRule in "cil" or "te" syntax and validates identifiers.
func FormatSELinuxRuleStatement(r SELinuxAllowRule, format string) (string, error) {
	src := strings.TrimSpace(r.SourceContext)
	tgt := strings.TrimSpace(r.TargetContext)
	cls := strings.TrimSpace(r.TClass)
	if !seIdentRe.MatchString(src) || !seIdentRe.MatchString(tgt) || !seIdentRe.MatchString(cls) {
		return "", apperr.New(apperr.CodeInvalidPath, fmt.Sprintf("SELinux 规则包含非法上下文或类型标识：%s -> %s:%s", src, tgt, cls), r.ID)
	}
	permSet := make(map[string]bool, len(r.Permissions))
	for _, p := range r.Permissions {
		tp := strings.TrimSpace(p)
		if tp == "" {
			continue
		}
		if !seIdentRe.MatchString(tp) {
			return "", apperr.New(apperr.CodeInvalidPath, fmt.Sprintf("SELinux 规则包含非法权限名：%s", tp), r.ID)
		}
		permSet[tp] = true
	}
	if len(permSet) == 0 {
		return "", apperr.New(apperr.CodeInvalidPath, "SELinux 规则缺少权限列表。", r.ID)
	}
	perms := make([]string, 0, len(permSet))
	for p := range permSet {
		perms = append(perms, p)
	}
	slices.Sort(perms)

	if format == "te" {
		permExpr := perms[0]
		if len(perms) > 1 {
			permExpr = "{ " + strings.Join(perms, " ") + " }"
		}
		return fmt.Sprintf("allow %s %s:%s %s;", src, tgt, cls, permExpr), nil
	}
	return fmt.Sprintf("(allow %s %s (%s (%s)))", src, tgt, cls, strings.Join(perms, " ")), nil
}

// BuildSELinuxPatchPreview resolves targetRelPath safely inside workTreeRoot, selects ONLY rules
// whose ID appears in selectedIDs (unchecked rules are never emitted), deduplicates against
// existing lines in the target file, and produces a unified diff preview without writing to disk.
func BuildSELinuxPatchPreview(workTreeRoot, targetRelPath, requestedFormat string, rules []SELinuxAllowRule, selectedIDs []string) (SELinuxPatchPreview, error) {
	cleanRoot := filepath.Clean(strings.TrimSpace(workTreeRoot))
	if cleanRoot == "" || cleanRoot == "." {
		return SELinuxPatchPreview{}, apperr.New(apperr.CodeInvalidPath, "请先选择目标已解包工作树目录。", "")
	}
	st, err := os.Stat(cleanRoot)
	if err != nil || !st.IsDir() {
		return SELinuxPatchPreview{}, apperr.New(apperr.CodeFileNotFound, fmt.Sprintf("目标工作树目录不存在：%s", cleanRoot), cleanRoot)
	}

	rel := strings.TrimSpace(targetRelPath)
	if rel == "" {
		rel = "etc/selinux/plat_sepolicy.cil"
	}
	var candidatePath string
	if filepath.IsAbs(rel) {
		candidatePath = filepath.Clean(rel)
	} else {
		candidatePath = filepath.Join(cleanRoot, filepath.FromSlash(rel))
	}
	if err := safepath.EnsureSafeTarget(cleanRoot, candidatePath); err != nil {
		return SELinuxPatchPreview{}, apperr.Wrap(apperr.CodeInvalidPath, "SELinux 补丁目标路径越出工作树根目录，已拦截。", rel, err)
	}
	targetAbs := candidatePath
	canonRel, rErr := filepath.Rel(cleanRoot, targetAbs)
	if rErr != nil {
		canonRel = rel
	}
	canonRel = filepath.ToSlash(canonRel)

	selectedSet := make(map[string]bool, len(selectedIDs))
	for _, id := range selectedIDs {
		if t := strings.TrimSpace(id); t != "" {
			selectedSet[t] = true
		}
	}
	if len(selectedSet) == 0 {
		return SELinuxPatchPreview{}, apperr.New(
			apperr.CodeInvalidPath,
			"请至少勾选一条要写入的 SELinux 规则（默认不自动全选，需由用户逐条确认）。",
			canonRel,
		)
	}

	format := DetectSELinuxPatchFormat(canonRel, requestedFormat)

	var origContent string
	fileExists := false
	if raw, readErr := os.ReadFile(targetAbs); readErr == nil {
		origContent = strings.ReplaceAll(string(raw), "\r\n", "\n")
		fileExists = true
	} else if !os.IsNotExist(readErr) {
		return SELinuxPatchPreview{}, apperr.Wrap(apperr.CodeFileNotFound, "读取目标 SELinux 策略文件失败。", targetAbs, readErr)
	}

	existingLines := make(map[string]bool)
	for _, line := range strings.Split(origContent, "\n") {
		trimmed := strings.TrimSpace(line)
		if trimmed != "" {
			existingLines[trimmed] = true
		}
	}

	var added []string
	skippedDup := 0
	matchedSelected := 0
	for _, r := range rules {
		rid := strings.TrimSpace(r.ID)
		if rid == "" {
			rid = fmt.Sprintf("%s|%s|%s", r.SourceContext, r.TargetContext, r.TClass)
		}
		if !selectedSet[rid] {
			continue
		}
		matchedSelected++
		stmt, sErr := FormatSELinuxRuleStatement(r, format)
		if sErr != nil {
			return SELinuxPatchPreview{}, sErr
		}
		if existingLines[stmt] {
			skippedDup++
			continue
		}
		existingLines[stmt] = true
		added = append(added, stmt)
	}
	if matchedSelected == 0 {
		return SELinuxPatchPreview{}, apperr.New(apperr.CodeInvalidPath, "未匹配到任何已勾选的候选规则，请重新解析日志并勾选。", canonRel)
	}

	var block strings.Builder
	if len(added) > 0 {
		if format == "cil" {
			block.WriteString("; --- OmniForge SELinux avc: denied 补丁（由用户勾选生成） ---\n")
		} else {
			block.WriteString("# --- OmniForge SELinux avc: denied 补丁（由用户勾选生成） ---\n")
		}
		for _, stmt := range added {
			block.WriteString(stmt)
			block.WriteByte('\n')
		}
	}

	patched := origContent
	if block.Len() > 0 {
		if patched != "" && !strings.HasSuffix(patched, "\n") {
			patched += "\n"
		}
		if patched != "" {
			patched += "\n"
		}
		patched += block.String()
	}

	diffText := buildAppendUnifiedDiff(canonRel, origContent, patched, fileExists)
	return SELinuxPatchPreview{
		WorkTreeRoot:          cleanRoot,
		TargetRelPath:         canonRel,
		TargetAbsPath:         targetAbs,
		Format:                format,
		FileExists:            fileExists,
		SelectedCount:         matchedSelected,
		AddedCount:            len(added),
		SkippedDuplicateCount: skippedDup,
		AddedStatements:       added,
		DiffText:              diffText,
		PatchedContent:        patched,
		Disclaimer:            SELinuxPatchDisclaimer,
	}, nil
}

// DiscoverSELinuxPolicyFiles lists common .cil and .te policy files inside a workTreeRoot.
func DiscoverSELinuxPolicyFiles(workTreeRoot string) []string {
	cleanRoot := filepath.Clean(strings.TrimSpace(workTreeRoot))
	if cleanRoot == "" || cleanRoot == "." {
		return nil
	}
	knownCandidates := []string{
		"etc/selinux/plat_sepolicy.cil",
		"system/etc/selinux/plat_sepolicy.cil",
		"system/system/etc/selinux/plat_sepolicy.cil",
		"system_ext/etc/selinux/system_ext_sepolicy.cil",
		"etc/selinux/system_ext_sepolicy.cil",
		"product/etc/selinux/product_sepolicy.cil",
		"etc/selinux/product_sepolicy.cil",
		"vendor/etc/selinux/vendor_sepolicy.cil",
		"etc/selinux/vendor_sepolicy.cil",
		"odm/etc/selinux/odm_sepolicy.cil",
		"etc/selinux/odm_sepolicy.cil",
	}
	seen := make(map[string]bool)
	var out []string
	for _, rel := range knownCandidates {
		abs := filepath.Join(cleanRoot, filepath.FromSlash(rel))
		if st, err := os.Stat(abs); err == nil && !st.IsDir() {
			if !seen[rel] {
				seen[rel] = true
				out = append(out, rel)
			}
		}
	}
	return out
}

func buildAppendUnifiedDiff(relPath, before, after string, existed bool) string {
	var sb strings.Builder
	if existed {
		sb.WriteString("--- a/" + relPath + "\n")
	} else {
		sb.WriteString("--- /dev/null\n")
	}
	sb.WriteString("+++ b/" + relPath + "\n")

	if before == after {
		sb.WriteString("@@ 无新增变更（所选规则已全部存在于目标文件中） @@\n")
		return sb.String()
	}

	beforeLines := splitNonEmptyTrailing(before)
	afterLines := splitNonEmptyTrailing(after)

	ctxStart := len(beforeLines) - 3
	if ctxStart < 0 {
		ctxStart = 0
	}
	oldCount := len(beforeLines) - ctxStart
	newCount := len(afterLines) - ctxStart
	sb.WriteString(fmt.Sprintf("@@ -%d,%d +%d,%d @@\n", ctxStart+1, oldCount, ctxStart+1, newCount))
	for i := ctxStart; i < len(beforeLines); i++ {
		sb.WriteString(" " + beforeLines[i] + "\n")
	}
	for i := len(beforeLines); i < len(afterLines); i++ {
		sb.WriteString("+" + afterLines[i] + "\n")
	}
	return sb.String()
}

func splitNonEmptyTrailing(s string) []string {
	if s == "" {
		return nil
	}
	s = strings.TrimSuffix(s, "\n")
	return strings.Split(s, "\n")
}

// SELinuxSecilcResult reports the outcome of running external `secilc` to compile-verify a .cil policy file.
// When `secilc` is missing, ToolFound=false and Verified=false (NEVER reports verified when unverified).
type SELinuxSecilcResult struct {
	ToolFound  bool   `json:"toolFound"`
	ToolPath   string `json:"toolPath,omitempty"`
	Verified   bool   `json:"verified"`
	PolicyPath string `json:"policyPath"`
	Message    string `json:"message"`
	Output     string `json:"output,omitempty"`
}

// VerifySELinuxWithSecilc compiles cilFilePath with external `secilc` into a temporary policy binary.
// If secilc is absent, it returns ToolFound=false, Verified=false with an explicit placement hint (never fake success).
// If secilc fails, it returns ToolFound=true, Verified=false with compiler stderr output identifying the failing rule/line.
func VerifySELinuxWithSecilc(ctx context.Context, configuredSecilcPath, toolsWorkDir, cilFilePath string) (SELinuxSecilcResult, error) {
	return VerifySELinuxWithSecilcFiles(ctx, configuredSecilcPath, toolsWorkDir, []string{cilFilePath})
}

// VerifySELinuxWithSecilcFiles compiles one or more Treble .cil files together via external `secilc`.
func VerifySELinuxWithSecilcFiles(ctx context.Context, configuredSecilcPath, toolsWorkDir string, cilFilePaths []string) (SELinuxSecilcResult, error) {
	cleanFiles := make([]string, 0, len(cilFilePaths))
	seen := map[string]bool{}
	for _, raw := range cilFilePaths {
		p := filepath.Clean(strings.TrimSpace(raw))
		if p == "" || p == "." {
			continue
		}
		if seen[p] {
			continue
		}
		st, err := os.Stat(p)
		if err != nil || st.IsDir() {
			if len(cleanFiles) == 0 {
				return SELinuxSecilcResult{}, apperr.Wrap(apperr.CodeFileNotFound, fmt.Sprintf("待验证的 SELinux 策略文件不存在：%s", p), p, err)
			}
			continue
		}
		seen[p] = true
		cleanFiles = append(cleanFiles, p)
	}
	if len(cleanFiles) == 0 {
		return SELinuxSecilcResult{}, apperr.New(apperr.CodeInvalidPath, "未指定待验证的 .cil 策略文件路径。", "")
	}
	primaryCIL := cleanFiles[0]
	status, resolveErr := toolset.ResolveExternalTool(toolset.ToolSecilc, configuredSecilcPath, toolsWorkDir)
	if resolveErr != nil || !status.Found {
		msg := "未找到外部 secilc 工具，未执行编译验证（不代表策略语法正确）。"
		if status.Hint != "" {
			msg += status.Hint
		}
		return SELinuxSecilcResult{
			ToolFound:  false,
			Verified:   false,
			PolicyPath: primaryCIL,
			Message:    msg,
		}, nil
	}

	tmpDir, err := os.MkdirTemp("", "omniforge-secilc-*")
	if err != nil {
		return SELinuxSecilcResult{}, apperr.Wrap(apperr.CodeStateSaveFailed, "创建 secilc 临时输出目录失败。", "", err)
	}
	defer os.RemoveAll(tmpDir)
	outPolicy := filepath.Join(tmpDir, "sepolicy.bin")

	args := make([]string, 0, 2+len(cleanFiles))
	args = append(args, "-o", outPolicy)
	args = append(args, cleanFiles...)
	cmd, err := toolset.BuildExternalToolCommand(ctx, status.Path, args...)
	if err != nil {
		return SELinuxSecilcResult{}, err
	}
	cmd.Dir = filepath.Dir(primaryCIL)
	var buf bytes.Buffer
	cmd.Stdout = &buf
	cmd.Stderr = &buf
	if runErr := cmd.Run(); runErr != nil {
		outStr := strings.TrimSpace(buf.String())
		if outStr == "" {
			outStr = runErr.Error()
		}
		return SELinuxSecilcResult{
			ToolFound:  true,
			ToolPath:   status.Path,
			Verified:   false,
			PolicyPath: primaryCIL,
			Message:    fmt.Sprintf("secilc 编译失败，请检查报错规则与行号：%s", outStr),
			Output:     outStr,
		}, nil
	}
	return SELinuxSecilcResult{
		ToolFound:  true,
		ToolPath:   status.Path,
		Verified:   true,
		PolicyPath: primaryCIL,
		Message:    fmt.Sprintf("secilc 编译验证通过：%s（共 %d 个 CIL）", filepath.Base(primaryCIL), len(cleanFiles)),
		Output:     strings.TrimSpace(buf.String()),
	}, nil
}
