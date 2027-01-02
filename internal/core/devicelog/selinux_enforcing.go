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
	SnapshotRoot           string                      `json:"-"` // External backup directory (NEVER inside WorkTreeRoot)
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
	kind       string // allow | dontaudit | neverallow
	src        string
	tgt        string
	cls        string
	srcInclude []string
	srcExclude map[string]bool
	tgtInclude []string
	tgtExclude map[string]bool
	clsSet     map[string]bool
	perms      map[string]bool
	negPerms   bool
	file       string
	lineNo     int
	raw        string
}

var (
	reCILPolicyRule  = regexp.MustCompile(`^\(\s*(allow|dontaudit|neverallow)\s+([^\s()]+)\s+([^\s()]+)\s+\(\s*([^\s()]+)\s+\(([^()]+)\)\s*\)\s*\)`)
	reTEPolicyRule   = regexp.MustCompile(`^\s*(allow|dontaudit|neverallow)\s+(\{[^}]+\}|[^\s:;]+)\s+(\{[^}]+\}|[^\s:;]+)\s*:\s*(\{[^}]+\}|[^\s:;]+)\s+(~?\{[^}]+\}|~?[^\s;]+)\s*;`)
	reCILTypeAttrSet = regexp.MustCompile(`^\(\s*typeattributeset\s+([^\s()]+)\s+\(([^()]+)\)\s*\)`)
	reTETypeDecl     = regexp.MustCompile(`^\s*type\s+([A-Za-z0-9_]+)\s*,\s*([^;]+);`)
	reTETypeAttr     = regexp.MustCompile(`^\s*typeattribute\s+([A-Za-z0-9_]+)\s+([^;]+);`)

	reAndroidbootPermissive = regexp.MustCompile(`(?i)(\bandroidboot\.selinux=)permissive\b`)
	reRoBootPermissive      = regexp.MustCompile(`(?i)(^\s*ro\.boot\.selinux=)permissive\b`)
	reAndroidbootEnforcing  = regexp.MustCompile(`(?i)\bandroidboot\.selinux=enforcing\b`)
	reRoBootEnforcing       = regexp.MustCompile(`(?i)^\s*ro\.boot\.selinux=enforcing\b`)
)

func parseTypeExpr(expr string) (include []string, exclude map[string]bool) {
	trimmed := strings.TrimSpace(expr)
	trimmed = strings.TrimSpace(strings.TrimSuffix(strings.TrimPrefix(trimmed, "{"), "}"))
	for _, tok := range strings.Fields(trimmed) {
		if strings.HasPrefix(tok, "-") && len(tok) > 1 {
			if exclude == nil {
				exclude = map[string]bool{}
			}
			exclude[tok[1:]] = true
		} else if tok != "" {
			include = append(include, tok)
		}
	}
	return include, exclude
}

func canonicalRuleKey(kind, src, tgt, cls string) string {
	normTgt := tgt
	if normTgt == "self" {
		normTgt = src
	}
	return fmt.Sprintf("%s|%s|%s|%s", kind, src, normTgt, cls)
}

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
			kind:       m[1],
			src:        m[2],
			tgt:        m[3],
			cls:        m[4],
			srcInclude: []string{m[2]},
			tgtInclude: []string{m[3]},
			clsSet:     map[string]bool{m[4]: true},
			perms:      perms,
			file:       relFile,
			lineNo:     lineNo,
			raw:        trimmed,
		}, true
	}
	if m := reTEPolicyRule.FindStringSubmatch(trimmed); len(m) == 6 {
		srcInc, srcExc := parseTypeExpr(m[2])
		tgtInc, tgtExc := parseTypeExpr(m[3])
		clsInc, _ := parseTypeExpr(m[4])
		clsSet := map[string]bool{}
		for _, c := range clsInc {
			clsSet[c] = true
		}
		rawPerms := strings.TrimSpace(m[5])
		neg := strings.HasPrefix(rawPerms, "~")
		rawPerms = strings.TrimPrefix(rawPerms, "~")
		rawPerms = strings.TrimSpace(strings.TrimSuffix(strings.TrimPrefix(rawPerms, "{"), "}"))
		perms := map[string]bool{}
		for _, p := range strings.Fields(rawPerms) {
			perms[p] = true
		}
		srcSingle := ""
		if len(srcInc) == 1 && len(srcExc) == 0 {
			srcSingle = srcInc[0]
		}
		tgtSingle := ""
		if len(tgtInc) == 1 && len(tgtExc) == 0 {
			tgtSingle = tgtInc[0]
		}
		clsSingle := ""
		if len(clsInc) == 1 {
			clsSingle = clsInc[0]
		}
		return parsedPolicyRule{
			kind:       m[1],
			src:        srcSingle,
			tgt:        tgtSingle,
			cls:        clsSingle,
			srcInclude: srcInc,
			srcExclude: srcExc,
			tgtInclude: tgtInc,
			tgtExclude: tgtExc,
			clsSet:     clsSet,
			perms:      perms,
			negPerms:   neg,
			file:       relFile,
			lineNo:     lineNo,
			raw:        trimmed,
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

func scanNeverallowAndAttributes(workTreeRoot string) ([]parsedPolicyRule, map[string]map[string]bool) {
	var out []parsedPolicyRule
	attrMembers := map[string]map[string]bool{}
	addAttrMember := func(attr, member string) {
		a := strings.TrimSpace(attr)
		m := strings.TrimSpace(member)
		if a == "" || m == "" || strings.HasPrefix(m, "-") {
			return
		}
		if attrMembers[a] == nil {
			attrMembers[a] = map[string]bool{}
		}
		attrMembers[a][m] = true
	}

	_ = filepath.WalkDir(workTreeRoot, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		if d.Type()&os.ModeSymlink != 0 {
			if d.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		rel, rErr := filepath.Rel(workTreeRoot, p)
		if rErr != nil {
			return nil
		}
		slash := filepath.ToSlash(rel)
		if d.IsDir() {
			// Skip hidden/dot directories (e.g., .git, legacy backup dirs) and overly deep trees.
			if rel != "." && strings.HasPrefix(d.Name(), ".") {
				return filepath.SkipDir
			}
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
			trimmed := strings.TrimSpace(line)
			if trimmed == "" || strings.HasPrefix(trimmed, ";") || strings.HasPrefix(trimmed, "#") {
				continue
			}
			if strings.Contains(trimmed, "typeattributeset") {
				if m := reCILTypeAttrSet.FindStringSubmatch(trimmed); len(m) == 3 {
					for _, tok := range strings.Fields(m[2]) {
						if tok != "and" && tok != "or" && tok != "not" && tok != "xor" && tok != "all" {
							addAttrMember(m[1], tok)
						}
					}
				}
			} else if strings.HasPrefix(trimmed, "type ") {
				if m := reTETypeDecl.FindStringSubmatch(trimmed); len(m) == 3 {
					for _, attr := range strings.Split(m[2], ",") {
						addAttrMember(attr, m[1])
					}
				}
			} else if strings.HasPrefix(trimmed, "typeattribute ") {
				if m := reTETypeAttr.FindStringSubmatch(trimmed); len(m) == 3 {
					for _, attr := range strings.Split(m[2], ",") {
						addAttrMember(attr, m[1])
					}
				}
			}
			if strings.Contains(trimmed, "neverallow") {
				if pr, ok := parsePolicyRuleLine(trimmed, slash, idx+1); ok && pr.kind == "neverallow" {
					out = append(out, pr)
				}
			}
		}
		return nil
	})
	return out, attrMembers
}

func matchesTypeOrAttr(concrete, pattern string, attrMembers map[string]map[string]bool) bool {
	if pattern == "*" || pattern == concrete {
		return true
	}
	if members := attrMembers[pattern]; members != nil && members[concrete] {
		return true
	}
	return false
}

func matchesEntitySet(concrete string, include []string, exclude map[string]bool, attrMembers map[string]map[string]bool) bool {
	if len(exclude) > 0 {
		for ex := range exclude {
			if matchesTypeOrAttr(concrete, ex, attrMembers) {
				return false
			}
		}
	}
	for _, inc := range include {
		if matchesTypeOrAttr(concrete, inc, attrMembers) {
			return true
		}
	}
	return false
}

func matchesNeverallow(cand SELinuxAllowRule, na parsedPolicyRule, attrMembers map[string]map[string]bool) (bool, []string) {
	if !matchesEntitySet(cand.SourceContext, na.srcInclude, na.srcExclude, attrMembers) {
		return false, nil
	}
	tgtMatched := matchesEntitySet(cand.TargetContext, na.tgtInclude, na.tgtExclude, attrMembers)
	if !tgtMatched && cand.SourceContext == cand.TargetContext {
		for _, inc := range na.tgtInclude {
			if inc == "self" {
				tgtMatched = true
				break
			}
		}
	}
	if !tgtMatched {
		return false, nil
	}
	if !na.clsSet["*"] && !na.clsSet[cand.TClass] {
		return false, nil
	}
	var overlap []string
	for _, p := range cand.Permissions {
		hit := false
		if na.negPerms {
			hit = !na.perms[p]
		} else {
			hit = na.perms["*"] || na.perms[p]
		}
		if hit {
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
	canonRel := rel
	if r, rErr := filepath.Rel(cleanRoot, targetAbs); rErr == nil && filepath.IsLocal(r) {
		canonRel = filepath.ToSlash(r)
	}
	format := DetectSELinuxPatchFormat(canonRel, requestedFormat)

	// Parse existing rules in target file keyed by canonical "kind|src|canonTgt|cls"
	existingByTriple := map[string]parsedPolicyRule{}
	if raw, rErr := os.ReadFile(targetAbs); rErr == nil {
		for idx, line := range strings.Split(strings.ReplaceAll(string(raw), "\r\n", "\n"), "\n") {
			if pr, ok := parsePolicyRuleLine(line, canonRel, idx+1); ok && (pr.kind == "allow" || pr.kind == "dontaudit") && pr.src != "" && pr.tgt != "" && pr.cls != "" {
				key := canonicalRuleKey(pr.kind, pr.src, pr.tgt, pr.cls)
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

	neverallows, attrMembers := scanNeverallowAndAttributes(cleanRoot)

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
				if hit, perms := matchesNeverallow(r, na, attrMembers); hit {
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
		key := canonicalRuleKey(act, r.SourceContext, r.TargetContext, r.TClass)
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
	canonRel := filepath.ToSlash(rel)
	if r, rErr := filepath.Rel(cleanRoot, targetAbs); rErr == nil && filepath.IsLocal(r) {
		canonRel = filepath.ToSlash(r)
	}
	format := DetectSELinuxPatchFormat(canonRel, requestedFormat)

	selSet := map[string]bool{}
	for _, id := range selectedIDs {
		if t := strings.TrimSpace(id); t != "" {
			selSet[t] = true
		}
	}
	if len(selSet) == 0 {
		return SELinuxEnforcingPatchPlan{}, apperr.New(apperr.CodeInvalidPath, "请至少勾选一条 SELinux 候选规则。", canonRel)
	}

	var origContent string
	if raw, rErr := os.ReadFile(targetAbs); rErr == nil {
		origContent = strings.ReplaceAll(string(raw), "\r\n", "\n")
	} else if !os.IsNotExist(rErr) {
		return SELinuxEnforcingPatchPlan{}, apperr.Wrap(apperr.CodeFileNotFound, "读取策略文件失败。", targetAbs, rErr)
	}

	lines := strings.Split(origContent, "\n")
	// Index ALL existing line numbers per canonical (kind|src|canonTgt|cls) so duplicate lines are collapsed cleanly.
	tripleLineIndices := map[string][]int{}
	tripleExistingPerms := map[string]map[string]bool{}
	for idx, l := range lines {
		if pr, ok := parsePolicyRuleLine(l, canonRel, idx+1); ok && (pr.kind == "allow" || pr.kind == "dontaudit") && pr.src != "" && pr.tgt != "" && pr.cls != "" {
			key := canonicalRuleKey(pr.kind, pr.src, pr.tgt, pr.cls)
			tripleLineIndices[key] = append(tripleLineIndices[key], idx)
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
	appendedIdxByKey := map[string]int{}
	removedLines := map[int]bool{}
	plan := SELinuxEnforcingPatchPlan{
		WorkTreeRoot:  cleanRoot,
		TargetRelPath: canonRel,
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

		key := canonicalRuleKey(c.Action, c.SourceContext, c.TargetContext, c.TClass)
		if idxs, exists := tripleLineIndices[key]; exists && len(idxs) > 0 {
			// Replace first existing line with merged permission union and remove any duplicate lines for the same triple.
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
			lines[idxs[0]] = stmt
			for _, dupIdx := range idxs[1:] {
				removedLines[dupIdx] = true
			}
			tripleLineIndices[key] = idxs[:1]
			tripleExistingPerms[key] = mergedSet
			plan.ReplacedCount++
		} else if appIdx, appExists := appendedIdxByKey[key]; appExists {
			// Multiple selected candidates share the same triple: merge into the already-queued appended statement!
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
			appended[appIdx] = stmt
			tripleExistingPerms[key] = mergedSet
		} else {
			appendedIdxByKey[key] = len(appended)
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
			canonRel,
		)
	}

	keptLines := make([]string, 0, len(lines))
	for i, l := range lines {
		if removedLines[i] {
			continue
		}
		keptLines = append(keptLines, l)
	}
	patched := strings.Join(keptLines, "\n")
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

// ApplyEnforcingPatchWithVerify atomically writes plan with a byte-for-byte snapshot stored OUTSIDE
// WorkTreeRoot, then runs secilc / checkpolicy / sepolicy-analyze if applicable; any verification failure
// triggers automatic rollback (REQ-01).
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
	avcCount := 0
	if strings.TrimSpace(rawAVCText) != "" {
		parsedAVC := ParseAVCDeniedText(rawAVCText)
		avcCount = parsedAVC.TotalDenials
		if avcCount == 0 {
			for _, l := range strings.Split(rawAVCText, "\n") {
				if strings.Contains(strings.ToLower(l), "avc:") {
					avcCount++
				}
			}
		}
	}
	sess := SELinuxEnforcingSession{
		AVCSnapshotHash:         hex.EncodeToString(sum[:8]),
		TotalAVCCount:           avcCount,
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

	// Backup snapshot strictly OUTSIDE WorkTreeRoot so unpacked partition images are NEVER polluted!
	origBytes, origErr := os.ReadFile(plan.TargetAbsPath)
	existed := origErr == nil
	snapBase := strings.TrimSpace(plan.SnapshotRoot)
	if snapBase == "" || isSubpath(plan.WorkTreeRoot, snapBase) {
		snapBase = filepath.Join(os.TempDir(), "omniforge-selinux-snaps")
	}
	snapPath := filepath.Join(
		snapBase,
		fmt.Sprintf("snap-%s-%d", time.Now().Format("20060102-150405"), time.Now().UnixNano()%1_000_000),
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

	rollback := func() error {
		var rbErr error
		if existed {
			rbErr = safepath.WriteFileInRoot(plan.WorkTreeRoot, plan.TargetAbsPath, origBytes, 0o644)
		} else {
			if err := os.Remove(plan.TargetAbsPath); err != nil && !os.IsNotExist(err) {
				rbErr = err
			}
		}
		if rbErr == nil {
			sess.RolledBack = true
		}
		return rbErr
	}

	if err := safepath.MkdirAllInRoot(plan.WorkTreeRoot, filepath.Dir(plan.TargetAbsPath), 0o755); err != nil {
		return sess, err
	}
	if err := safepath.WriteFileInRoot(plan.WorkTreeRoot, plan.TargetAbsPath, []byte(plan.PatchedContent), 0o644); err != nil {
		_ = rollback()
		return sess, apperr.Wrap(apperr.CodeStateSaveFailed, "写入 SELinux 策略补丁失败。", plan.TargetRelPath, err)
	}

	// Run policy validator (override for tests, else Treble-aware secilc / format-appropriate tool)
	if validatorOverride != nil {
		toolName, passed, out := validatorOverride(ctx, plan.TargetAbsPath)
		sess.ValidationTool = toolName
		sess.ValidationPassed = passed
		sess.ValidationOutput = out
		if !passed {
			rbErr := rollback()
			msg := fmt.Sprintf("策略校验（%s）未通过，已自动回滚快照：%s", toolName, strings.TrimSpace(out))
			if rbErr != nil {
				msg = fmt.Sprintf("策略校验（%s）未通过且回滚失败（%v）：%s", toolName, rbErr, strings.TrimSpace(out))
			}
			return sess, apperr.New(apperr.CodeBlocked, msg, plan.TargetRelPath)
		}
	} else if toolName, found, passed, out := runAvailableSELinuxValidator(ctx, plan.WorkTreeRoot, plan.TargetAbsPath, toolsWorkDir, configuredSecilcPath); found {
		sess.ValidationTool = toolName
		sess.ValidationPassed = passed
		sess.ValidationOutput = out
		if !passed {
			rbErr := rollback()
			msg := fmt.Sprintf("策略校验（%s）未通过，已自动回滚快照：%s", toolName, strings.TrimSpace(out))
			if rbErr != nil {
				msg = fmt.Sprintf("策略校验（%s）未通过且回滚失败（%v）：%s", toolName, rbErr, strings.TrimSpace(out))
			}
			return sess, apperr.New(apperr.CodeBlocked, msg, plan.TargetRelPath)
		}
	} else {
		sess.ValidationTool = "none"
		sess.ValidationPassed = false
		sess.ValidationOutput = "未检测到适用于当前策略格式的外部编译器（.cil 需 secilc），仅完成语法格式与 neverallow 静态检查"
	}

	sess.GateBasis = []string{
		fmt.Sprintf("avc 快照哈希：%s（共 %d 条 avc）", sess.AVCSnapshotHash, sess.TotalAVCCount),
		fmt.Sprintf("本轮新增 %d 条 · 替换合并 %d 条 · 未处理 avc %d 条", sess.GeneratedCount, sess.ReplacedCount, sess.UnresolvedCount),
		fmt.Sprintf("外部策略编译器校验：%s（passed=%v）", sess.ValidationTool, sess.ValidationPassed),
	}
	sess.CanSwitchEnforcing = sess.UnresolvedCount == 0 && sess.NeverallowConflictCount == 0 && sess.ValidationPassed
	return sess, nil
}

func isSubpath(root, target string) bool {
	if strings.TrimSpace(root) == "" || strings.TrimSpace(target) == "" {
		return false
	}
	absR, err1 := filepath.Abs(filepath.Clean(root))
	absT, err2 := filepath.Abs(filepath.Clean(target))
	if err1 != nil || err2 != nil {
		return false
	}
	rel, err := filepath.Rel(absR, absT)
	return err == nil && (rel == "." || filepath.IsLocal(rel))
}

func discoverTrebleCILSiblings(workTreeRoot, primaryPolicyFile string) []string {
	files := []string{filepath.Clean(primaryPolicyFile)}
	seen := map[string]bool{strings.ToLower(filepath.Clean(primaryPolicyFile)): true}
	if strings.TrimSpace(workTreeRoot) == "" {
		return files
	}
	knownOrder := []string{
		"etc/selinux/plat_sepolicy.cil",
		"system/etc/selinux/plat_sepolicy.cil",
		"system/system/etc/selinux/plat_sepolicy.cil",
		"etc/selinux/plat_pub_versioned.cil",
		"vendor/etc/selinux/plat_pub_versioned.cil",
		"etc/selinux/system_ext_sepolicy.cil",
		"system_ext/etc/selinux/system_ext_sepolicy.cil",
		"etc/selinux/product_sepolicy.cil",
		"product/etc/selinux/product_sepolicy.cil",
		"etc/selinux/vendor_sepolicy.cil",
		"vendor/etc/selinux/vendor_sepolicy.cil",
		"etc/selinux/odm_sepolicy.cil",
		"odm/etc/selinux/odm_sepolicy.cil",
	}
	for _, rel := range knownOrder {
		cand := filepath.Join(workTreeRoot, filepath.FromSlash(rel))
		if safepath.EnsureSafeTarget(workTreeRoot, cand) != nil {
			continue
		}
		if st, err := os.Stat(cand); err == nil && !st.IsDir() {
			k := strings.ToLower(filepath.Clean(cand))
			if !seen[k] {
				seen[k] = true
				files = append(files, filepath.Clean(cand))
			}
		}
	}
	// Also include matching mapping/*.cil if plat_sepolicy and vendor_sepolicy coexist
	if len(files) > 1 {
		for _, mapDirRel := range []string{"etc/selinux/mapping", "system/etc/selinux/mapping", "system/system/etc/selinux/mapping"} {
			mapDir := filepath.Join(workTreeRoot, filepath.FromSlash(mapDirRel))
			ents, err := os.ReadDir(mapDir)
			if err != nil {
				continue
			}
			var cils []string
			for _, ent := range ents {
				if !ent.IsDir() && strings.HasSuffix(strings.ToLower(ent.Name()), ".cil") {
					cils = append(cils, filepath.Join(mapDir, ent.Name()))
				}
			}
			sort.Strings(cils)
			if len(cils) > 0 {
				latest := filepath.Clean(cils[len(cils)-1])
				k := strings.ToLower(latest)
				if !seen[k] && safepath.EnsureSafeTarget(workTreeRoot, latest) == nil {
					seen[k] = true
					files = append(files, latest)
				}
				break
			}
		}
	}
	return files
}

func runAvailableSELinuxValidator(ctx context.Context, workTreeRoot, policyFile, toolsWorkDir, configuredSecilcPath string) (toolName string, found bool, passed bool, output string) {
	lower := strings.ToLower(policyFile)
	if strings.HasSuffix(lower, ".cil") {
		cilFiles := discoverTrebleCILSiblings(workTreeRoot, policyFile)
		res, _ := VerifySELinuxWithSecilcFiles(ctx, configuredSecilcPath, toolsWorkDir, cilFiles)
		if res.ToolFound {
			return "secilc", true, res.Verified, res.Output
		}
		// Never pass .cil files to checkpolicy (-M -C expects monolithic policy.conf) or sepolicy-analyze (expects binary sepolicy).
		return "", false, false, ""
	}
	if strings.HasSuffix(lower, ".conf") {
		if binPath := locateAuxiliarySELinuxTool("checkpolicy", toolsWorkDir); binPath != "" {
			cmd, err := toolset.BuildExternalToolCommand(ctx, binPath, "-M", "-C", policyFile)
			if err == nil {
				var buf bytes.Buffer
				cmd.Stdout = &buf
				cmd.Stderr = &buf
				runErr := cmd.Run()
				return "checkpolicy", true, runErr == nil, strings.TrimSpace(buf.String())
			}
		}
		return "", false, false, ""
	}
	if strings.HasSuffix(lower, ".te") {
		// Standalone .te fragments require m4 + full AOSP policy tree; never feed raw .te into checkpolicy/sepolicy-analyze.
		return "", false, false, ""
	}
	// Compiled binary sepolicy file: validate with sepolicy-analyze neverallow if installed.
	if binPath := locateAuxiliarySELinuxTool("sepolicy-analyze", toolsWorkDir); binPath != "" {
		cmd, err := toolset.BuildExternalToolCommand(ctx, binPath, policyFile, "neverallow")
		if err == nil {
			var buf bytes.Buffer
			cmd.Stdout = &buf
			cmd.Stderr = &buf
			runErr := cmd.Run()
			return "sepolicy-analyze", true, runErr == nil, strings.TrimSpace(buf.String())
		}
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
		"vendor/default.prop",
		"vendor/build.prop",
		"vendor/etc/build.prop",
		"system/build.prop",
		"system/system/build.prop",
		"system/etc/build.prop",
		"product/build.prop",
		"product/etc/build.prop",
		"system_ext/etc/build.prop",
		"odm/etc/build.prop",
	}
	var allDiffs strings.Builder
	for _, rel := range candidates {
		abs := filepath.Join(cleanRoot, filepath.FromSlash(rel))
		if safepath.EnsureSafeTarget(cleanRoot, abs) != nil {
			continue
		}
		raw, err := os.ReadFile(abs)
		if err != nil {
			continue
		}
		lines := strings.Split(strings.ReplaceAll(string(raw), "\r\n", "\n"), "\n")
		for idx, line := range lines {
			trimmed := strings.TrimSpace(line)
			if trimmed == "" || strings.HasPrefix(trimmed, "#") {
				continue
			}
			if reAndroidbootPermissive.MatchString(line) {
				plan.CurrentMode = "permissive"
				next := reAndroidbootPermissive.ReplaceAllString(line, "${1}enforcing")
				ud := fmt.Sprintf("--- a/%s\n+++ b/%s\n@@ -%d,1 +%d,1 @@\n-%s\n+%s\n", rel, rel, idx+1, idx+1, line, next)
				plan.Files = append(plan.Files, EnforcingSwitchDiffFile{
					RelFile: rel, Line: idx + 1, OldLine: line, NewLine: next, UnifiedDiff: ud,
				})
				allDiffs.WriteString(ud)
			} else if reRoBootPermissive.MatchString(line) {
				plan.CurrentMode = "permissive"
				next := reRoBootPermissive.ReplaceAllString(line, "${1}enforcing")
				ud := fmt.Sprintf("--- a/%s\n+++ b/%s\n@@ -%d,1 +%d,1 @@\n-%s\n+%s\n", rel, rel, idx+1, idx+1, line, next)
				plan.Files = append(plan.Files, EnforcingSwitchDiffFile{
					RelFile: rel, Line: idx + 1, OldLine: line, NewLine: next, UnifiedDiff: ud,
				})
				allDiffs.WriteString(ud)
			} else if (reAndroidbootEnforcing.MatchString(line) || reRoBootEnforcing.MatchString(line)) && plan.CurrentMode == "unknown" {
				plan.CurrentMode = "enforcing"
			}
		}
	}
	plan.CombinedDiff = allDiffs.String()
	return plan, nil
}

func buildLineUnifiedDiff(relPath, before, after string) string {
	var sb strings.Builder
	fmt.Fprintf(&sb, "--- a/%s\n+++ b/%s\n", relPath, relPath)
	if before == after {
		return sb.String()
	}
	bLines := splitDiffLines(before)
	aLines := splitDiffLines(after)
	// Trim common prefix & suffix so LCS stays small even on multi-thousand-line plat_sepolicy.cil files.
	prefix := 0
	for prefix < len(bLines) && prefix < len(aLines) && bLines[prefix] == aLines[prefix] {
		prefix++
	}
	suffix := 0
	for suffix < len(bLines)-prefix && suffix < len(aLines)-prefix &&
		bLines[len(bLines)-1-suffix] == aLines[len(aLines)-1-suffix] {
		suffix++
	}
	midB := bLines[prefix : len(bLines)-suffix]
	midA := aLines[prefix : len(aLines)-suffix]

	type editOp struct {
		op   byte // ' ', '-', '+'
		line string
	}
	var ops []editOp
	if len(midB)*len(midA) <= 250000 {
		m, n := len(midB), len(midA)
		dp := make([][]int, m+1)
		for i := range dp {
			dp[i] = make([]int, n+1)
		}
		for i := m - 1; i >= 0; i-- {
			for j := n - 1; j >= 0; j-- {
				if midB[i] == midA[j] {
					dp[i][j] = dp[i+1][j+1] + 1
				} else if dp[i+1][j] >= dp[i][j+1] {
					dp[i][j] = dp[i+1][j]
				} else {
					dp[i][j] = dp[i][j+1]
				}
			}
		}
		i, j := 0, 0
		for i < m || j < n {
			if i < m && j < n && midB[i] == midA[j] {
				ops = append(ops, editOp{' ', midB[i]})
				i++
				j++
			} else if i < m && (j == n || dp[i+1][j] >= dp[i][j+1]) {
				ops = append(ops, editOp{'-', midB[i]})
				i++
			} else {
				ops = append(ops, editOp{'+', midA[j]})
				j++
			}
		}
	} else {
		for _, l := range midB {
			ops = append(ops, editOp{'-', l})
		}
		for _, l := range midA {
			ops = append(ops, editOp{'+', l})
		}
	}

	ctxBeforeStart := prefix - 2
	if ctxBeforeStart < 0 {
		ctxBeforeStart = 0
	}
	ctxAfterEnd := suffix
	if ctxAfterEnd > 2 {
		ctxAfterEnd = 2
	}
	oldStart := ctxBeforeStart + 1
	oldCount := (prefix - ctxBeforeStart) + len(midB) + ctxAfterEnd
	newCount := (prefix - ctxBeforeStart) + len(midA) + ctxAfterEnd
	fmt.Fprintf(&sb, "@@ -%d,%d +%d,%d @@\n", oldStart, oldCount, oldStart, newCount)
	for i := ctxBeforeStart; i < prefix; i++ {
		fmt.Fprintf(&sb, " %s\n", bLines[i])
	}
	for _, op := range ops {
		fmt.Fprintf(&sb, "%c%s\n", op.op, op.line)
	}
	for i := 0; i < ctxAfterEnd; i++ {
		fmt.Fprintf(&sb, " %s\n", bLines[len(bLines)-suffix+i])
	}
	return sb.String()
}

func splitDiffLines(s string) []string {
	if s == "" {
		return nil
	}
	s = strings.TrimSuffix(s, "\n")
	return strings.Split(s, "\n")
}
