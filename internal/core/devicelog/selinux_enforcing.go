package devicelog

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"sort"
	"strings"
	"time"

	"omniforge/internal/core/apperr"
	"omniforge/internal/core/safepath"
	"omniforge/internal/core/toolset"
)

const (
	SELinuxCandidateNew                = "new"
	SELinuxCandidateExisting           = "existing"
	SELinuxCandidateNeverallowConflict = "neverallow_conflict"
	SELinuxCandidateIndeterminate      = "indeterminate"
)

// SELinuxEvaluatedCandidate enriches a candidate AVC rule with policy status, neverallow check,
// action choice (allow/dontaudit), and target-file coverage details (REQ-01).
type SELinuxEvaluatedCandidate struct {
	SELinuxAllowRule
	Action         string `json:"action"` // allow | dontaudit
	Status         string `json:"status"` // new | existing | neverallow_conflict | indeterminate
	StatusReason   string `json:"statusReason,omitempty"`
	ConflictLine   string `json:"conflictLine,omitempty"`
	ConflictFile   string `json:"conflictFile,omitempty"`
	ExistingLineNo int    `json:"existingLineNo,omitempty"`
	Statement      string `json:"statement,omitempty"`
}

// SELinuxEnforcingPatchPlan holds the diff preview and classification summary before writing (REQ-01).
type SELinuxEnforcingPatchPlan struct {
	WorkTreeRoot           string                      `json:"workTreeRoot"`
	TargetRelPath          string                      `json:"targetRelPath"`
	TargetAbsPath          string                      `json:"targetAbsPath"`
	Format                 string                      `json:"format"`
	Candidates             []SELinuxEvaluatedCandidate `json:"candidates"`
	SelectedCount          int                         `json:"selectedCount"`
	AddedCount             int                         `json:"addedCount"`
	ReplacedCount          int                         `json:"replacedCount"`
	SkippedExistingCount   int                         `json:"skippedExistingCount"`
	BlockedNeverallowCount int                         `json:"blockedNeverallowCount"`
	DiffText               string                      `json:"diffText"`
	PatchedContent         string                      `json:"-"`
}

// SELinuxEnforcingSession tracks one Enforcing-iteration round and its gate basis (REQ-01).
type SELinuxEnforcingSession struct {
	AVCSnapshotHash         string   `json:"avcSnapshotHash"`
	TotalAVCCount           int      `json:"totalAvcCount"`
	GeneratedCount          int      `json:"generatedCount"`
	ReplacedCount           int      `json:"replacedCount"`
	UnresolvedCount         int      `json:"unresolvedCount"`
	NeverallowConflictCount int      `json:"neverallowConflictCount"`
	ValidationTool          string   `json:"validationTool,omitempty"`
	ValidationPassed        bool     `json:"validationPassed"`
	ValidationOutput        string   `json:"validationOutput,omitempty"`
	RolledBack              bool     `json:"rolledBack"`
	SnapshotPath            string   `json:"snapshotPath,omitempty"`
	CanSwitchEnforcing      bool     `json:"canSwitchEnforcing"`
	GateBasis               []string `json:"gateBasis"`
}

// EnforcingSwitchDiffFile represents one file diff for switching permissive -> enforcing.
type EnforcingSwitchDiffFile struct {
	RelFile     string `json:"relFile"`
	Line        int    `json:"line"`
	OldLine     string `json:"oldLine"`
	NewLine     string `json:"newLine"`
	UnifiedDiff string `json:"unifiedDiff"`
}

// EnforcingSwitchDiffPlan lists prop / bootconfig changes needed to switch to Enforcing without silently writing.
type EnforcingSwitchDiffPlan struct {
	WorkTreeRoot string                    `json:"workTreeRoot"`
	CurrentMode  string                    `json:"currentMode"` // permissive | enforcing | unknown
	Files        []EnforcingSwitchDiffFile `json:"files"`
	CombinedDiff string                    `json:"combinedDiff"`
}

type parsedPolicyRule struct {
	kind   string // allow | dontaudit | neverallow
	src    string
	tgt    string
	cls    string
	perms  map[string]bool
	file   string
	lineNo int
	raw    string
}

var (
	reCILPolicyRule = regexp.MustCompile(`^\(\s*(allow|dontaudit|neverallow)\s+([^\s()]+)\s+([^\s()]+)\s+\(\s*([^\s()]+)\s+\(([^()]+)\)\s*\)\s*\)`)
	reTEPolicyRule  = regexp.MustCompile(`^\s*(allow|dontaudit|neverallow)\s+([^\s:;]+)\s+([^\s:;]+)\s*:\s*([^\s:;]+)\s+(\{[^}]+\}|[^\s;]+)\s*;`)
)

func parsePolicyRuleLine(line, relFile string, lineNo int) (parsedPolicyRule, bool) {
	trimmed := strings.TrimSpace(line)
	if trimmed == "" || strings.HasPrefix(trimmed, ";") || strings.HasPrefix(trimmed, "#") {
		return parsedPolicyRule{}, false
	}
	if m := reCILPolicyRule.FindStringSubmatch(trimmed); len(m) == 6 {
		perms := map[string]bool{}
		for _, p := range strings.Fields(m[5]) {
			perms[p] = true
		}
		return parsedPolicyRule{
			kind: m[1], src: m[2], tgt: m[3], cls: m[4], perms: perms,
			file: relFile, lineNo: lineNo, raw: trimmed,
		}, true
	}
	if m := reTEPolicyRule.FindStringSubmatch(trimmed); len(m) == 6 {
		rawPerms := strings.TrimSpace(strings.TrimSuffix(strings.TrimPrefix(m[5], "{"), "}"))
		perms := map[string]bool{}
		for _, p := range strings.Fields(rawPerms) {
			perms[p] = true
		}
		return parsedPolicyRule{
			kind: m[1], src: m[2], tgt: m[3], cls: m[4], perms: perms,
			file: relFile, lineNo: lineNo, raw: trimmed,
		}, true
	}
	return parsedPolicyRule{}, false
}

func formatRuleWithAction(r SELinuxAllowRule, action, format string) (string, error) {
	act := strings.ToLower(strings.TrimSpace(action))
	if act != "dontaudit" {
		act = "allow"
	}
	stmt, err := FormatSELinuxRuleStatement(r, format)
	if err != nil {
		return "", err
	}
	if act == "dontaudit" {
		if format == "te" {
			stmt = strings.Replace(stmt, "allow ", "dontaudit ", 1)
		} else {
			stmt = strings.Replace(stmt, "(allow ", "(dontaudit ", 1)
		}
	}
	return stmt, nil
}

func scanNeverallowRules(workTreeRoot string) []parsedPolicyRule {
	var out []parsedPolicyRule
	_ = filepath.WalkDir(workTreeRoot, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		rel, rErr := filepath.Rel(workTreeRoot, p)
		if rErr != nil {
			return nil
		}
		slash := filepath.ToSlash(rel)
		if d.IsDir() {
			if strings.Count(slash, "/") > 5 {
				return filepath.SkipDir
			}
			return nil
		}
		lower := strings.ToLower(d.Name())
		if !strings.HasSuffix(lower, ".cil") && !strings.HasSuffix(lower, ".te") {
			return nil
		}
		raw, readErr := os.ReadFile(p)
		if readErr != nil || len(raw) > 16<<20 {
			return nil
		}
		for idx, line := range strings.Split(strings.ReplaceAll(string(raw), "\r\n", "\n"), "\n") {
			if !strings.Contains(line, "neverallow") {
				continue
			}
			if pr, ok := parsePolicyRuleLine(line, slash, idx+1); ok && pr.kind == "neverallow" {
				out = append(out, pr)
			}
		}
		return nil
	})
	return out
}

func matchesNeverallow(cand SELinuxAllowRule, na parsedPolicyRule) (bool, []string) {
	if na.src != cand.SourceContext && na.src != "*" {
		return false, nil
	}
	if na.tgt != cand.TargetContext && na.tgt != "*" && !(na.tgt == "self" && cand.SourceContext == cand.TargetContext) {
		return false, nil
	}
	if na.cls != cand.TClass && na.cls != "*" {
		return false, nil
	}
	var overlap []string
	for _, p := range cand.Permissions {
		if na.perms["*"] || na.perms[p] {
			overlap = append(overlap, p)
		}
	}
	if len(overlap) == 0 {
		return false, nil
	}
	sort.Strings(overlap)
	return true, overlap
}

// EvaluateSELinuxCandidates evaluates each candidate rule against the target policy file and
// any neverallow statements inside workTreeRoot (REQ-01).
func EvaluateSELinuxCandidates(
	workTreeRoot, targetRelPath, requestedFormat string,
	rules []SELinuxAllowRule,
	actionOverrides map[string]string,
) ([]SELinuxEvaluatedCandidate, error) {
	cleanRoot := filepath.Clean(strings.TrimSpace(workTreeRoot))
	if cleanRoot == "" || cleanRoot == "." {
		return nil, apperr.New(apperr.CodeInvalidPath, "目标工作树目录不能为空。", "")
	}
	if st, err := os.Stat(cleanRoot); err != nil || !st.IsDir() {
		return nil, apperr.New(apperr.CodeFileNotFound, "目标工作树目录不存在。", cleanRoot)
	}
	rel := strings.TrimSpace(targetRelPath)
	if rel == "" {
		rel = "etc/selinux/plat_sepolicy.cil"
	}
	targetAbs := rel
	if !filepath.IsAbs(targetAbs) {
		targetAbs = filepath.Join(cleanRoot, filepath.FromSlash(rel))
	}
	if err := safepath.EnsureSafeTarget(cleanRoot, targetAbs); err != nil {
		return nil, apperr.Wrap(apperr.CodeInvalidPath, "策略文件路径越出工作树目录。", rel, err)
	}
	format := DetectSELinuxPatchFormat(rel, requestedFormat)

	// Parse existing rules in target file keyed by "kind|src|tgt|cls"
	existingByTriple := map[string]parsedPolicyRule{}
	if raw, rErr := os.ReadFile(targetAbs); rErr == nil {
		for idx, line := range strings.Split(strings.ReplaceAll(string(raw), "\r\n", "\n"), "\n") {
			if pr, ok := parsePolicyRuleLine(line, rel, idx+1); ok && (pr.kind == "allow" || pr.kind == "dontaudit") {
				key := fmt.Sprintf("%s|%s|%s|%s", pr.kind, pr.src, pr.tgt, pr.cls)
				if prev, exists := existingByTriple[key]; exists {
					for perm := range pr.perms {
						prev.perms[perm] = true
					}
					existingByTriple[key] = prev
				} else {
					existingByTriple[key] = pr
				}
			}
		}
	}

	neverallows := scanNeverallowRules(cleanRoot)

	out := make([]SELinuxEvaluatedCandidate, 0, len(rules))
	for _, r := range rules {
		rid := strings.TrimSpace(r.ID)
		if rid == "" {
			rid = fmt.Sprintf("%s|%s|%s", r.SourceContext, r.TargetContext, r.TClass)
		}
		act := "allow"
		if actionOverrides != nil {
			if ov := strings.ToLower(strings.TrimSpace(actionOverrides[rid])); ov == "dontaudit" || ov == "allow" {
				act = ov
			}
		}
		ev := SELinuxEvaluatedCandidate{
			SELinuxAllowRule: r,
			Action:           act,
		}
		if !seIdentRe.MatchString(strings.TrimSpace(r.SourceContext)) ||
			!seIdentRe.MatchString(strings.TrimSpace(r.TargetContext)) ||
			!seIdentRe.MatchString(strings.TrimSpace(r.TClass)) ||
			len(r.Permissions) == 0 {
			ev.Status = SELinuxCandidateIndeterminate
			ev.StatusReason = "上下文、tclass 或权限字段为空/格式无效，无法生成有效规则"
			out = append(out, ev)
			continue
		}

		stmt, sErr := formatRuleWithAction(r, act, format)
		if sErr != nil {
			ev.Status = SELinuxCandidateIndeterminate
			ev.StatusReason = sErr.Error()
			out = append(out, ev)
			continue
		}
		ev.Statement = stmt

		// Check neverallow conflict for allow rules
		if act == "allow" {
			conflictFound := false
			for _, na := range neverallows {
				if hit, perms := matchesNeverallow(r, na); hit {
					ev.Status = SELinuxCandidateNeverallowConflict
					ev.ConflictFile = fmt.Sprintf("%s:%d", na.file, na.lineNo)
					ev.ConflictLine = na.raw
					ev.StatusReason = fmt.Sprintf("与 %s:%d 的 neverallow 冲突（权限：%s），拒绝写入", na.file, na.lineNo, strings.Join(perms, ","))
					conflictFound = true
					break
				}
			}
			if conflictFound {
				out = append(out, ev)
				continue
			}
		}

		// Check existing rule coverage in target file
		key := fmt.Sprintf("%s|%s|%s|%s", act, r.SourceContext, r.TargetContext, r.TClass)
		if ex, ok := existingByTriple[key]; ok {
			allCovered := true
			for _, p := range r.Permissions {
				if !ex.perms[p] {
					allCovered = false
					break
				}
			}
			ev.ExistingLineNo = ex.lineNo
			if allCovered {
				ev.Status = SELinuxCandidateExisting
				ev.StatusReason = fmt.Sprintf("目标文件第 %d 行已覆盖全部权限，无需修改", ex.lineNo)
			} else {
				ev.Status = SELinuxCandidateNew
				ev.StatusReason = fmt.Sprintf("将替换第 %d 行旧规则并合并新增权限（不叠加重复行）", ex.lineNo)
			}
		} else {
			ev.Status = SELinuxCandidateNew
		}
		out = append(out, ev)
	}
	return out, nil
}

// BuildEnforcingPatchPlan generates a replacement-aware unified diff for selected candidates,
// refusing any selection that conflicts with neverallow (REQ-01).
func BuildEnforcingPatchPlan(
	workTreeRoot, targetRelPath, requestedFormat string,
	rules []SELinuxAllowRule,
	selectedIDs []string,
	actionOverrides map[string]string,
) (SELinuxEnforcingPatchPlan, error) {
	candidates, err := EvaluateSELinuxCandidates(workTreeRoot, targetRelPath, requestedFormat, rules, actionOverrides)
	if err != nil {
		return SELinuxEnforcingPatchPlan{}, err
	}
	cleanRoot := filepath.Clean(strings.TrimSpace(workTreeRoot))
	rel := strings.TrimSpace(targetRelPath)
	if rel == "" {
		rel = "etc/selinux/plat_sepolicy.cil"
	}
	targetAbs := rel
	if !filepath.IsAbs(targetAbs) {
		targetAbs = filepath.Join(cleanRoot, filepath.FromSlash(rel))
	}
	format := DetectSELinuxPatchFormat(rel, requestedFormat)

	selSet := map[string]bool{}
	for _, id := range selectedIDs {
		if t := strings.TrimSpace(id); t != "" {
			selSet[t] = true
		}
	}
	if len(selSet) == 0 {
		return SELinuxEnforcingPatchPlan{}, apperr.New(apperr.CodeInvalidPath, "请至少勾选一条 SELinux 候选规则。", rel)
	}

	var origContent string
	if raw, rErr := os.ReadFile(targetAbs); rErr == nil {
		origContent = strings.ReplaceAll(string(raw), "\r\n", "\n")
	} else if !os.IsNotExist(rErr) {
		return SELinuxEnforcingPatchPlan{}, apperr.Wrap(apperr.CodeFileNotFound, "读取策略文件失败。", targetAbs, rErr)
	}

	lines := strings.Split(origContent, "\n")
	// Index last line number per (kind|src|tgt|cls) in target file for in-place replacement instead of stacking!
	tripleLineIdx := map[string]int{}
	tripleExistingPerms := map[string]map[string]bool{}
	for idx, l := range lines {
		if pr, ok := parsePolicyRuleLine(l, rel, idx+1); ok && (pr.kind == "allow" || pr.kind == "dontaudit") {
			key := fmt.Sprintf("%s|%s|%s|%s", pr.kind, pr.src, pr.tgt, pr.cls)
			tripleLineIdx[key] = idx
			if tripleExistingPerms[key] == nil {
				tripleExistingPerms[key] = map[string]bool{}
			}
			for perm := range pr.perms {
				tripleExistingPerms[key][perm] = true
			}
		}
	}

	var conflicts []string
	var appended []string
	plan := SELinuxEnforcingPatchPlan{
		WorkTreeRoot:  cleanRoot,
		TargetRelPath: filepath.ToSlash(rel),
		TargetAbsPath: targetAbs,
		Format:        format,
		Candidates:    candidates,
	}

	for _, c := range candidates {
		rid := strings.TrimSpace(c.ID)
		if rid == "" {
			rid = fmt.Sprintf("%s|%s|%s", c.SourceContext, c.TargetContext, c.TClass)
		}
		if !selSet[rid] {
			continue
		}
		plan.SelectedCount++
		if c.Status == SELinuxCandidateNeverallowConflict {
			plan.BlockedNeverallowCount++
			conflicts = append(conflicts, fmt.Sprintf("%s (%s)", c.Statement, c.ConflictFile))
			continue
		}
		if c.Status == SELinuxCandidateIndeterminate {
			return SELinuxEnforcingPatchPlan{}, apperr.New(apperr.CodeInvalidPath, "所选规则无法判定："+c.StatusReason, rid)
		}
		if c.Status == SELinuxCandidateExisting {
			plan.SkippedExistingCount++
			continue
		}

		key := fmt.Sprintf("%s|%s|%s|%s", c.Action, c.SourceContext, c.TargetContext, c.TClass)
		if idx, exists := tripleLineIdx[key]; exists {
			// Replace existing rule line with merged permission union (no duplicate stacking!).
			mergedSet := map[string]bool{}
			for p := range tripleExistingPerms[key] {
				mergedSet[p] = true
			}
			for _, p := range c.Permissions {
				mergedSet[p] = true
			}
			mergedPerms := make([]string, 0, len(mergedSet))
			for p := range mergedSet {
				mergedPerms = append(mergedPerms, p)
			}
			slices.Sort(mergedPerms)
			mergedRule := c.SELinuxAllowRule
			mergedRule.Permissions = mergedPerms
			stmt, fErr := formatRuleWithAction(mergedRule, c.Action, format)
			if fErr != nil {
				return SELinuxEnforcingPatchPlan{}, fErr
			}
			lines[idx] = stmt
			tripleExistingPerms[key] = mergedSet
			plan.ReplacedCount++
		} else {
			appended = append(appended, c.Statement)
			tripleExistingPerms[key] = map[string]bool{}
			for _, p := range c.Permissions {
				tripleExistingPerms[key][p] = true
			}
			plan.AddedCount++
		}
	}

	if len(conflicts) > 0 {
		return plan, apperr.New(
			apperr.CodeBlocked,
			fmt.Sprintf("已拒绝写入：选中项存在 %d 处 neverallow 冲突：%s", len(conflicts), strings.Join(conflicts, " ; ")),
			rel,
		)
	}

	patched := strings.Join(lines, "\n")
	if len(appended) > 0 {
		if patched != "" && !strings.HasSuffix(patched, "\n") {
			patched += "\n"
		}
		for _, stmt := range appended {
			patched += stmt + "\n"
		}
	}
	plan.PatchedContent = patched
	plan.DiffText = buildLineUnifiedDiff(plan.TargetRelPath, origContent, patched)
	return plan, nil
}

// ApplyEnforcingPatchWithVerify atomically writes plan with a byte-for-byte snapshot, then runs
// checkpolicy / sepolicy-analyze / secilc if available; any verification failure triggers automatic rollback (REQ-01).
func ApplyEnforcingPatchWithVerify(
	ctx context.Context,
	plan SELinuxEnforcingPatchPlan,
	rawAVCText string,
	totalUnresolvedAfter int,
	toolsWorkDir string,
	configuredSecilcPath string,
	validatorOverride func(ctx context.Context, policyFile string) (toolName string, passed bool, output string),
) (SELinuxEnforcingSession, error) {
	sum := sha256.Sum256([]byte(rawAVCText))
	sess := SELinuxEnforcingSession{
		AVCSnapshotHash:         hex.EncodeToString(sum[:8]),
		GeneratedCount:          plan.AddedCount,
		ReplacedCount:           plan.ReplacedCount,
		UnresolvedCount:         totalUnresolvedAfter,
		NeverallowConflictCount: plan.BlockedNeverallowCount,
	}
	if plan.BlockedNeverallowCount > 0 {
		return sess, apperr.New(apperr.CodeBlocked, "存在 neverallow 冲突，拒绝写入。", plan.TargetRelPath)
	}
	if err := safepath.EnsureSafeTarget(plan.WorkTreeRoot, plan.TargetAbsPath); err != nil {
		return sess, err
	}

	// Backup snapshot before writing
	origBytes, origErr := os.ReadFile(plan.TargetAbsPath)
	existed := origErr == nil
	snapPath := filepath.Join(
		plan.WorkTreeRoot,
		".omniforge-selinux-snap-"+time.Now().Format("20060102-150405"),
		filepath.FromSlash(plan.TargetRelPath),
	)
	if existed {
		if err := os.MkdirAll(filepath.Dir(snapPath), 0o755); err != nil {
			return sess, err
		}
		if err := os.WriteFile(snapPath, origBytes, 0o644); err != nil {
			return sess, err
		}
		sess.SnapshotPath = snapPath
	}

	rollback := func() {
		if existed {
			_ = os.WriteFile(plan.TargetAbsPath, origBytes, 0o644)
		} else {
			_ = os.Remove(plan.TargetAbsPath)
		}
		sess.RolledBack = true
	}

	if err := os.MkdirAll(filepath.Dir(plan.TargetAbsPath), 0o755); err != nil {
		return sess, err
	}
	if err := os.WriteFile(plan.TargetAbsPath, []byte(plan.PatchedContent), 0o644); err != nil {
		rollback()
		return sess, apperr.Wrap(apperr.CodeStateSaveFailed, "写入 SELinux 策略补丁失败。", plan.TargetRelPath, err)
	}

	// Run policy validator (override for tests, else secilc / checkpolicy / sepolicy-analyze)
	if validatorOverride != nil {
		toolName, passed, out := validatorOverride(ctx, plan.TargetAbsPath)
		sess.ValidationTool = toolName
		sess.ValidationPassed = passed
		sess.ValidationOutput = out
		if !passed {
			rollback()
			return sess, apperr.New(apperr.CodeBlocked, fmt.Sprintf("策略校验（%s）未通过，已自动回滚快照：%s", toolName, strings.TrimSpace(out)), plan.TargetRelPath)
		}
	} else if toolName, found, passed, out := runAvailableSELinuxValidator(ctx, plan.TargetAbsPath, toolsWorkDir, configuredSecilcPath); found {
		sess.ValidationTool = toolName
		sess.ValidationPassed = passed
		sess.ValidationOutput = out
		if !passed {
			rollback()
			return sess, apperr.New(apperr.CodeBlocked, fmt.Sprintf("策略校验（%s）未通过，已自动回滚快照：%s", toolName, strings.TrimSpace(out)), plan.TargetRelPath)
		}
	} else {
		sess.ValidationTool = "none"
		sess.ValidationPassed = false
		sess.ValidationOutput = "未检测到 secilc / checkpolicy / sepolicy-analyze，仅完成语法格式与 neverallow 静态检查"
	}

	sess.GateBasis = []string{
		fmt.Sprintf("avc 快照哈希：%s", sess.AVCSnapshotHash),
		fmt.Sprintf("本轮新增 %d 条 · 替换合并 %d 条 · 未处理 avc %d 条", sess.GeneratedCount, sess.ReplacedCount, sess.UnresolvedCount),
		fmt.Sprintf("外部策略编译器校验：%s（passed=%v）", sess.ValidationTool, sess.ValidationPassed),
	}
	sess.CanSwitchEnforcing = sess.UnresolvedCount == 0 && sess.NeverallowConflictCount == 0 && sess.ValidationPassed
	return sess, nil
}

func runAvailableSELinuxValidator(ctx context.Context, policyFile, toolsWorkDir, configuredSecilcPath string) (toolName string, found bool, passed bool, output string) {
	if strings.HasSuffix(strings.ToLower(policyFile), ".cil") {
		res, _ := VerifySELinuxWithSecilc(ctx, configuredSecilcPath, toolsWorkDir, policyFile)
		if res.ToolFound {
			return "secilc", true, res.Verified, res.Output
		}
	}
	for _, candidate := range []string{"checkpolicy", "sepolicy-analyze"} {
		binPath := locateAuxiliarySELinuxTool(candidate, toolsWorkDir)
		if binPath == "" {
			continue
		}
		var args []string
		if candidate == "checkpolicy" {
			args = []string{"-M", "-C", policyFile}
		} else {
			args = []string{policyFile, "neverallow"}
		}
		cmd, err := toolset.BuildExternalToolCommand(ctx, binPath, args...)
		if err != nil {
			continue
		}
		var buf bytes.Buffer
		cmd.Stdout = &buf
		cmd.Stderr = &buf
		runErr := cmd.Run()
		return candidate, true, runErr == nil, strings.TrimSpace(buf.String())
	}
	return "", false, false, ""
}

func locateAuxiliarySELinuxTool(name, toolsWorkDir string) string {
	candidates := []string{name}
	if runtime.GOOS == "windows" {
		candidates = []string{name + ".exe", name}
	}
	if strings.TrimSpace(toolsWorkDir) != "" {
		dirs := []string{
			filepath.Join(filepath.Clean(toolsWorkDir), "external"),
			filepath.Clean(toolsWorkDir),
		}
		for _, dir := range dirs {
			for _, cand := range candidates {
				p := filepath.Join(dir, cand)
				if st, err := os.Stat(p); err == nil && !st.IsDir() {
					return p
				}
			}
		}
	}
	for _, cand := range candidates {
		if found, err := exec.LookPath(cand); err == nil && strings.TrimSpace(found) != "" {
			return filepath.Clean(found)
		}
	}
	return ""
}

// BuildEnforcingModeSwitchDiff produces a read-only diff for switching permissive -> enforcing
// across bootconfig / prop files in workTreeRoot (never silently writes).
func BuildEnforcingModeSwitchDiff(workTreeRoot string) (EnforcingSwitchDiffPlan, error) {
	cleanRoot := filepath.Clean(strings.TrimSpace(workTreeRoot))
	if cleanRoot == "" || cleanRoot == "." {
		return EnforcingSwitchDiffPlan{}, apperr.New(apperr.CodeInvalidPath, "工作树目录不能为空。", "")
	}
	plan := EnforcingSwitchDiffPlan{
		WorkTreeRoot: cleanRoot,
		CurrentMode:  "unknown",
		Files:        []EnforcingSwitchDiffFile{},
	}
	candidates := []string{
		"bootconfig.txt",
		"default.prop",
		"vendor/build.prop",
		"system/build.prop",
		"product/build.prop",
	}
	var allDiffs strings.Builder
	for _, rel := range candidates {
		abs := filepath.Join(cleanRoot, filepath.FromSlash(rel))
		raw, err := os.ReadFile(abs)
		if err != nil {
			continue
		}
		lines := strings.Split(strings.ReplaceAll(string(raw), "\r\n", "\n"), "\n")
		for idx, line := range lines {
			lower := strings.ToLower(strings.TrimSpace(line))
			if strings.Contains(lower, "androidboot.selinux=permissive") {
				plan.CurrentMode = "permissive"
				next := strings.Replace(line, "permissive", "enforcing", 1)
				ud := fmt.Sprintf("--- a/%s\n+++ b/%s\n@@ -%d,1 +%d,1 @@\n-%s\n+%s\n", rel, rel, idx+1, idx+1, line, next)
				plan.Files = append(plan.Files, EnforcingSwitchDiffFile{
					RelFile: rel, Line: idx + 1, OldLine: line, NewLine: next, UnifiedDiff: ud,
				})
				allDiffs.WriteString(ud)
			} else if strings.HasPrefix(lower, "ro.boot.selinux=") && strings.Contains(lower, "permissive") {
				plan.CurrentMode = "permissive"
				next := strings.Replace(line, "permissive", "enforcing", 1)
				ud := fmt.Sprintf("--- a/%s\n+++ b/%s\n@@ -%d,1 +%d,1 @@\n-%s\n+%s\n", rel, rel, idx+1, idx+1, line, next)
				plan.Files = append(plan.Files, EnforcingSwitchDiffFile{
					RelFile: rel, Line: idx + 1, OldLine: line, NewLine: next, UnifiedDiff: ud,
				})
				allDiffs.WriteString(ud)
			} else if strings.Contains(lower, "androidboot.selinux=enforcing") && plan.CurrentMode == "unknown" {
				plan.CurrentMode = "enforcing"
			}
		}
	}
	plan.CombinedDiff = allDiffs.String()
	return plan, nil
}

func buildLineUnifiedDiff(relPath, before, after string) string {
	bLines := strings.Split(before, "\n")
	aLines := strings.Split(after, "\n")
	var sb strings.Builder
	fmt.Fprintf(&sb, "--- a/%s\n+++ b/%s\n", relPath, relPath)
	maxLen := len(bLines)
	if len(aLines) > maxLen {
		maxLen = len(aLines)
	}
	for i := 0; i < maxLen; i++ {
		var bl, al string
		hasB, hasA := i < len(bLines), i < len(aLines)
		if hasB {
			bl = bLines[i]
		}
		if hasA {
			al = aLines[i]
		}
		if hasB && hasA && bl == al {
			continue
		}
		fmt.Fprintf(&sb, "@@ -%d,1 +%d,1 @@\n", i+1, i+1)
		if hasB && bl != "" {
			fmt.Fprintf(&sb, "-%s\n", bl)
		}
		if hasA && al != "" {
			fmt.Fprintf(&sb, "+%s\n", al)
		}
	}
	return sb.String()
}
