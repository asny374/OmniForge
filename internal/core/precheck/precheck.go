// Package precheck implements partition-level preflight rules (Spec Section 6),
// starting with P2 (SELinux context integrity) and P3 (fs_config integrity) with
// baseline comparison against the locked partition context (.ctx).
package precheck

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/binary"
	"fmt"
	"io/fs"
	"math"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"omniforge/internal/core/apperr"
	"omniforge/internal/core/cygsymlink"
	"omniforge/internal/core/fsctx"
)

const (
	RuleP2 = "P2"
	RuleP3 = "P3"
)

const (
	CategoryNewIssue         = "new_issue"
	CategoryBaselineExisting = "baseline_existing"
	CategoryUncomparable     = "uncomparable"
)

const (
	SeverityBlocking = "blocking"
	SeverityWarning  = "warning"
)

const (
	RuleStatusPassed   = "passed"
	RuleStatusWarning  = "warning"
	RuleStatusBlocked  = "blocked"
	RuleStatusDisabled = "disabled"
)

const (
	CodeMissingSELinuxLabel  = "missing_selinux_label"
	CodeInvalidSELinuxLabel  = "invalid_selinux_label"
	CodeInvalidSELinuxXattr  = "invalid_selinux_xattr"
	CodeSELinuxXattrMismatch = "selinux_xattr_mismatch"
	CodeMissingFsConfig      = "missing_fs_config"
	CodeInvalidFsConfig      = "invalid_fs_config"
	CodeInvalidCapXattr      = "invalid_capability_xattr"
	CodeCapXattrMismatch     = "capability_xattr_mismatch"
	CodeUnsupportedNode      = "unsupported_node"
)

// PartitionRequest configures a P2/P3 preflight inspection for an unpacked partition worktree.
type PartitionRequest struct {
	WorkTreeDir string
	ContextDir  string
	EnableP2    bool
	EnableP3    bool
}

// ApplyFixesRequest applies user-confirmed inferred P2/P3 values for missing items into ContextDir.
type ApplyFixesRequest struct {
	WorkTreeDir             string
	ContextDir              string
	ApplyP2                 bool
	ApplyP3                 bool
	IncludeBaselineWarnings bool
}

// ApplyFixesResult summarizes what was written and includes the refreshed precheck report.
type ApplyFixesResult struct {
	AppliedP2 int                     `json:"appliedP2"`
	AppliedP3 int                     `json:"appliedP3"`
	Report    PartitionPrecheckReport `json:"report"`
}

// Finding represents one P2 or P3 precheck finding on a worktree node.
type Finding struct {
	RuleID                 string               `json:"ruleId"`
	RelPath                string               `json:"relPath"`
	DisplayPath            string               `json:"displayPath"`
	NodeType               string               `json:"nodeType"` // "dir" | "file" | "symlink" | "other"
	Category               string               `json:"category"` // "new_issue" | "baseline_existing" | "uncomparable"
	Severity               string               `json:"severity"` // "blocking" | "warning"
	Code                   string               `json:"code"`
	Message                string               `json:"message"`
	Fixable                bool                 `json:"fixable"`
	InferredLabel          string               `json:"inferredLabel,omitempty"`
	InferredLabelReason    string               `json:"inferredLabelReason,omitempty"`
	InferredFsConfig       *fsctx.FsConfigEntry `json:"inferredFsConfig,omitempty"`
	InferredFsConfigReason string               `json:"inferredFsConfigReason,omitempty"`
}

// RuleReport summarizes a single rule (P2 or P3).
type RuleReport struct {
	RuleID            string    `json:"ruleId"`
	Name              string    `json:"name"`
	Enabled           bool      `json:"enabled"`
	Status            string    `json:"status"` // "passed" | "warning" | "blocked" | "disabled"
	BlockingCount     int       `json:"blockingCount"`
	WarningCount      int       `json:"warningCount"`
	UncomparableCount int       `json:"uncomparableCount"`
	FixableCount      int       `json:"fixableCount"`
	Findings          []Finding `json:"findings"`
}

// PartitionPrecheckReport is the structured P2/P3 report for an unpacked partition worktree.
type PartitionPrecheckReport struct {
	WorkTreeDir       string       `json:"workTreeDir"`
	Partition         string       `json:"partition"`
	Filesystem        string       `json:"filesystem"`
	CheckedAt         string       `json:"checkedAt"`
	NodesScanned      int          `json:"nodesScanned"`
	HasFsBaseline     bool         `json:"hasFsBaseline"`
	HasLabelBaseline  bool         `json:"hasLabelBaseline"`
	BlockingCount     int          `json:"blockingCount"`
	WarningCount      int          `json:"warningCount"`
	UncomparableCount int          `json:"uncomparableCount"`
	FixableBlocking   int          `json:"fixableBlocking"`
	FixableWarnings   int          `json:"fixableWarnings"`
	Passed            bool         `json:"passed"`
	ForcedExport      bool         `json:"forcedExport,omitempty"`
	SkippedBlocking   []Finding    `json:"skippedBlocking,omitempty"`
	Rules             []RuleReport `json:"rules"`
}

type scannedNode struct {
	relPosix string
	nodeType string
}

// InspectPartition scans WorkTreeDir and evaluates P2 (SELinux) and P3 (fs_config)
// against the locked ContextBundle baseline.
func InspectPartition(ctx context.Context, req PartitionRequest) (PartitionPrecheckReport, error) {
	if strings.TrimSpace(req.WorkTreeDir) == "" || strings.TrimSpace(req.ContextDir) == "" {
		return PartitionPrecheckReport{}, apperr.New(apperr.CodeInvalidPath, "预检需要解包工作目录和分区上下文目录。", "")
	}
	absWork, err := filepath.Abs(filepath.Clean(req.WorkTreeDir))
	if err != nil {
		return PartitionPrecheckReport{}, apperr.Wrap(apperr.CodeInvalidPath, "无法解析解包工作目录路径。", req.WorkTreeDir, err)
	}
	st, err := os.Stat(absWork)
	if err != nil || !st.IsDir() {
		return PartitionPrecheckReport{}, apperr.Wrap(apperr.CodeInvalidPath, "解包工作目录不存在或不是目录。", absWork, err)
	}

	bundle, err := fsctx.Load(req.ContextDir)
	if err != nil {
		return PartitionPrecheckReport{}, err
	}

	nodes, err := scanWorkTree(ctx, absWork)
	if err != nil {
		return PartitionPrecheckReport{}, err
	}
	report := inspectPartitionRules(bundle, nodes, req.EnableP2, req.EnableP3, false)
	report.WorkTreeDir = absWork
	return report, nil
}

// InspectOriginalPartition evaluates P2/P3 against the original on-image inode
// inventory. Findings here describe the original input and cannot gate export.
func InspectOriginalPartition(bundle *fsctx.ContextBundle, inventory map[string]fs.FileMode) PartitionPrecheckReport {
	nodes := make([]scannedNode, 0, len(inventory))
	for rel, mode := range inventory {
		nodeType := "other"
		switch {
		case mode.IsDir():
			nodeType = "dir"
		case mode&fs.ModeSymlink != 0:
			nodeType = "symlink"
		case mode.IsRegular():
			nodeType = "file"
		}
		nodes = append(nodes, scannedNode{relPosix: rel, nodeType: nodeType})
	}
	sort.Slice(nodes, func(i, j int) bool { return nodes[i].relPosix < nodes[j].relPosix })
	return inspectPartitionRules(bundle, nodes, true, true, true)
}

func inspectPartitionRules(bundle *fsctx.ContextBundle, nodes []scannedNode, enableP2, enableP3, original bool) PartitionPrecheckReport {
	hasFsBaseline := len(bundle.FsConfig) > 0 || len(bundle.Meta.BaselineNodes) > 0
	hasLabelBaseline := len(bundle.FileContexts) > 0 || len(bundle.RawRegexCtx) > 0
	baselineSet := buildBaselineNodeSet(bundle)
	if original {
		for _, node := range nodes {
			baselineSet[node.relPosix] = struct{}{}
		}
		hasFsBaseline = len(nodes) > 0
	}

	p2Rule := evaluateP2(bundle, nodes, enableP2, hasFsBaseline, hasLabelBaseline, baselineSet)
	p3Rule := evaluateP3(bundle, nodes, enableP3, hasFsBaseline)
	if original {
		recordOriginalFindings(&p2Rule)
		recordOriginalFindings(&p3Rule)
	}

	report := PartitionPrecheckReport{
		Partition:        bundle.Meta.PartitionName,
		Filesystem:       bundle.Meta.FilesystemType,
		CheckedAt:        time.Now().Format(time.RFC3339),
		NodesScanned:     len(nodes),
		HasFsBaseline:    hasFsBaseline,
		HasLabelBaseline: hasLabelBaseline,
		Rules:            []RuleReport{p2Rule, p3Rule},
	}

	for _, r := range report.Rules {
		report.BlockingCount += r.BlockingCount
		report.WarningCount += r.WarningCount
		report.UncomparableCount += r.UncomparableCount
		for _, f := range r.Findings {
			if !f.Fixable {
				continue
			}
			if f.Severity == SeverityBlocking {
				report.FixableBlocking++
			} else {
				report.FixableWarnings++
			}
		}
	}
	report.Passed = report.BlockingCount == 0
	return report
}

func recordOriginalFindings(rule *RuleReport) {
	findings := rule.Findings
	rule.Findings = findings[:0]
	rule.BlockingCount, rule.WarningCount, rule.UncomparableCount, rule.FixableCount = 0, 0, 0, 0
	for _, finding := range findings {
		finding.Category, finding.Severity, finding.Fixable = CategoryBaselineExisting, SeverityWarning, false
		switch finding.Code {
		case CodeMissingSELinuxLabel:
			finding.Message = "原镜像的节点缺少 SELinux 标签。"
		case CodeMissingFsConfig:
			finding.Message = "原镜像的节点缺少可核对的 UID、GID、权限或能力位记录。"
		case CodeUnsupportedNode:
			finding.Message = "原镜像包含特殊节点，当前回打包流程无法安全回写。"
		}
		addFinding(rule, finding)
	}
	finalizeRuleStatus(rule)
}

// ApplyConfirmedFixes writes user-confirmed inferred SELinux labels (P2) and/or fs_config
// entries (P3) for missing nodes into ContextDir, then re-runs precheck to return updated state.
func ApplyConfirmedFixes(ctx context.Context, req ApplyFixesRequest) (ApplyFixesResult, error) {
	if !req.ApplyP2 && !req.ApplyP3 {
		return ApplyFixesResult{}, apperr.New(apperr.CodePrecheckRuleErr, "未选择要确认写入的 P2 或 P3 推断项。", "")
	}
	initial, err := InspectPartition(ctx, PartitionRequest{
		WorkTreeDir: req.WorkTreeDir,
		ContextDir:  req.ContextDir,
		EnableP2:    true,
		EnableP3:    true,
	})
	if err != nil {
		return ApplyFixesResult{}, err
	}

	bundle, err := fsctx.Load(req.ContextDir)
	if err != nil {
		return ApplyFixesResult{}, err
	}
	if bundle.FileContexts == nil {
		bundle.FileContexts = make(map[string]string)
	}
	if bundle.FsConfig == nil {
		bundle.FsConfig = make(map[string]fsctx.FsConfigEntry)
	}
	// Preserve the immutable original unpacked node inventory before adding any confirmed fs_config entries.
	if len(bundle.Meta.BaselineNodes) == 0 && len(bundle.FsConfig) > 0 {
		orig := make([]string, 0, len(bundle.FsConfig))
		for k := range bundle.FsConfig {
			orig = append(orig, k)
		}
		sort.Strings(orig)
		bundle.Meta.BaselineNodes = orig
	}

	var appliedP2, appliedP3 int
	for _, rule := range initial.Rules {
		for _, f := range rule.Findings {
			if !f.Fixable {
				continue
			}
			if f.Severity != SeverityBlocking && !req.IncludeBaselineWarnings {
				continue
			}
			switch f.RuleID {
			case RuleP2:
				if req.ApplyP2 && (f.Code == CodeMissingSELinuxLabel || f.Code == CodeSELinuxXattrMismatch) && f.InferredLabel != "" {
					bundle.FileContexts[f.RelPath] = f.InferredLabel
					if xattrs := bundle.SecurityXattrs[f.RelPath]; xattrs != nil {
						delete(xattrs, "security.selinux")
						if len(xattrs) == 0 {
							delete(bundle.SecurityXattrs, f.RelPath)
						}
					}
					appliedP2++
				}
			case RuleP3:
				if req.ApplyP3 && f.Code == CodeMissingFsConfig && f.InferredFsConfig != nil {
					entry := *f.InferredFsConfig
					entry.RelPath = f.RelPath
					bundle.FsConfig[f.RelPath] = entry
					appliedP3++
				}
			}
		}
	}

	if appliedP2 > 0 || appliedP3 > 0 {
		if err := bundle.Save(req.ContextDir); err != nil {
			return ApplyFixesResult{}, err
		}
	}

	refreshed, err := InspectPartition(ctx, PartitionRequest{
		WorkTreeDir: req.WorkTreeDir,
		ContextDir:  req.ContextDir,
		EnableP2:    true,
		EnableP3:    true,
	})
	if err != nil {
		return ApplyFixesResult{}, err
	}
	return ApplyFixesResult{
		AppliedP2: appliedP2,
		AppliedP3: appliedP3,
		Report:    refreshed,
	}, nil
}

// BlockingFindings returns all blocking findings across all rules in deterministic order.
func (r PartitionPrecheckReport) BlockingFindings() []Finding {
	var out []Finding
	for _, rule := range r.Rules {
		for _, f := range rule.Findings {
			if f.Severity == SeverityBlocking {
				out = append(out, f)
			}
		}
	}
	return out
}

// BlockingError converts any blocking findings into an OF-4001 precheck error.
func (r PartitionPrecheckReport) BlockingError() error {
	blocking := r.BlockingFindings()
	if len(blocking) == 0 {
		return nil
	}
	primaryRule := blocking[0].RuleID
	var p2Count, p3Count int
	var samples []string
	for _, f := range blocking {
		if f.RuleID == RuleP2 {
			p2Count++
		} else if f.RuleID == RuleP3 {
			p3Count++
		}
		if len(samples) < 4 {
			samples = append(samples, fmt.Sprintf("%s:%s", f.RuleID, f.DisplayPath))
		}
	}
	var parts []string
	if p2Count > 0 {
		parts = append(parts, fmt.Sprintf("P2 SELinux 拦截 %d 项", p2Count))
	}
	if p3Count > 0 {
		parts = append(parts, fmt.Sprintf("P3 fs_config 拦截 %d 项", p3Count))
	}
	userMsg := fmt.Sprintf("预检未通过（%s），请先在界面确认推断上下文或明确选择强制导出。示例：%s", strings.Join(parts, "，"), strings.Join(samples, "、"))
	techDetail := fmt.Sprintf("blocking=%d p2=%d p3=%d samples=%s", len(blocking), p2Count, p3Count, strings.Join(samples, ","))
	return apperr.NewPrecheckError(primaryRule, userMsg, techDetail)
}

func scanWorkTree(ctx context.Context, absWork string) ([]scannedNode, error) {
	var nodes []scannedNode
	err := filepath.WalkDir(absWork, func(full string, entry fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		rel, err := filepath.Rel(absWork, full)
		if err != nil {
			return err
		}
		if rel == "." {
			if !entry.IsDir() {
				return apperr.New(apperr.CodeInvalidPath, "解包工作路径必须是目录。", absWork)
			}
			nodes = append(nodes, scannedNode{relPosix: "", nodeType: "dir"})
			return nil
		}
		relPosix := strings.Trim(filepath.ToSlash(rel), "/")
		nodeType := "file"
		if entry.IsDir() {
			nodeType = "dir"
		} else {
			_, isLink, linkErr := cygsymlink.Read(full)
			if linkErr != nil {
				return apperr.Wrap(apperr.CodeImageRepackFailed, "读取工作目录符号链接状态失败。", relPosix, linkErr)
			}
			if isLink {
				nodeType = "symlink"
			} else if !entry.Type().IsRegular() {
				nodeType = "other"
			}
		}
		nodes = append(nodes, scannedNode{relPosix: relPosix, nodeType: nodeType})
		return nil
	})
	if err != nil {
		return nil, err
	}
	sort.Slice(nodes, func(i, j int) bool {
		return nodes[i].relPosix < nodes[j].relPosix
	})
	return nodes, nil
}

func buildBaselineNodeSet(bundle *fsctx.ContextBundle) map[string]struct{} {
	set := make(map[string]struct{})
	if len(bundle.Meta.BaselineNodes) > 0 {
		for _, p := range bundle.Meta.BaselineNodes {
			set[p] = struct{}{}
		}
		return set
	}
	for p := range bundle.FsConfig {
		set[p] = struct{}{}
	}
	return set
}

func evaluateP2(bundle *fsctx.ContextBundle, nodes []scannedNode, enabled, hasFsBaseline, hasLabelBaseline bool, baselineSet map[string]struct{}) RuleReport {
	rule := RuleReport{
		RuleID:   RuleP2,
		Name:     "SELinux 上下文完整性",
		Enabled:  enabled,
		Status:   RuleStatusDisabled,
		Findings: []Finding{},
	}
	if !enabled {
		return rule
	}

	for _, node := range nodes {
		rel := node.relPosix
		disp := displayPath(rel)
		_, inBaseline := baselineSet[rel]
		label := strings.TrimSpace(bundle.FileContexts[rel])

		// Check consistency against raw security.selinux xattr if recorded.
		if xattrs := bundle.SecurityXattrs[rel]; xattrs != nil {
			if encoded, exists := xattrs["security.selinux"]; exists {
				raw, err := base64.StdEncoding.DecodeString(encoded)
				if err != nil {
					addFinding(&rule, Finding{
						RuleID:      RuleP2,
						RelPath:     rel,
						DisplayPath: disp,
						NodeType:    node.nodeType,
						Category:    CategoryNewIssue,
						Severity:    SeverityBlocking,
						Code:        CodeInvalidSELinuxXattr,
						Message:     "原始 security.selinux 扩展属性编码损坏，无法安全回写。",
					})
					continue
				}
				xattrLabel := trimCString(raw)
				if xattrLabel != label {
					finding := Finding{
						RuleID:      RuleP2,
						RelPath:     rel,
						DisplayPath: disp,
						NodeType:    node.nodeType,
						Category:    CategoryNewIssue,
						Severity:    SeverityBlocking,
						Code:        CodeSELinuxXattrMismatch,
						Message:     fmt.Sprintf("file_contexts (%q) 与原始 security.selinux 扩展属性 (%q) 不一致。", label, xattrLabel),
					}
					if label == "" && isValidSELinuxLabel(xattrLabel) {
						finding.Fixable = true
						finding.InferredLabel = xattrLabel
						finding.InferredLabelReason = "沿用原镜像 security.selinux 扩展属性中的有效标签"
					}
					addFinding(&rule, finding)
					continue
				}
			}
		}

		if label == "" {
			inferred, reason := inferSELinuxLabel(bundle, rel)
			category := CategoryNewIssue
			severity := SeverityBlocking
			msg := "新增缺项：节点缺少 SELinux 标签，已按路径规则给出推断值，请确认。"
			if !hasFsBaseline {
				category = CategoryUncomparable
				severity = SeverityBlocking
				msg = "无法与原包基线比较（原上下文缺少基线节点清单），已按路径规则给出推断值，请确认。"
			} else if inBaseline {
				category = CategoryBaselineExisting
				severity = SeverityWarning
				msg = "原包即存在：该节点在原分区解包时无 SELinux 标签（仅警告，不拦截导出）。"
			} else if !hasLabelBaseline {
				category = CategoryUncomparable
				severity = SeverityBlocking
				msg = "新增节点且原包无 SELinux 标签基线，无法对比推断来源，已给出默认标签待确认。"
			}
			addFinding(&rule, Finding{
				RuleID:              RuleP2,
				RelPath:             rel,
				DisplayPath:         disp,
				NodeType:            node.nodeType,
				Category:            category,
				Severity:            severity,
				Code:                CodeMissingSELinuxLabel,
				Message:             msg,
				Fixable:             true,
				InferredLabel:       inferred,
				InferredLabelReason: reason,
			})
			continue
		}

		if !isValidSELinuxLabel(label) {
			addFinding(&rule, Finding{
				RuleID:      RuleP2,
				RelPath:     rel,
				DisplayPath: disp,
				NodeType:    node.nodeType,
				Category:    CategoryNewIssue,
				Severity:    SeverityBlocking,
				Code:        CodeInvalidSELinuxLabel,
				Message:     fmt.Sprintf("SELinux 标签格式无效：%q（应为 user:role:type:mls）。", label),
			})
		}
	}

	finalizeRuleStatus(&rule)
	return rule
}

func evaluateP3(bundle *fsctx.ContextBundle, nodes []scannedNode, enabled, hasFsBaseline bool) RuleReport {
	rule := RuleReport{
		RuleID:   RuleP3,
		Name:     "fs_config 完整性",
		Enabled:  enabled,
		Status:   RuleStatusDisabled,
		Findings: []Finding{},
	}
	if !enabled {
		return rule
	}

	specialSet := make(map[string]bool, len(bundle.Meta.Ext4SpecialNodes))
	for _, sp := range bundle.Meta.Ext4SpecialNodes {
		specialSet[sp] = true
	}

	for _, node := range nodes {
		rel := node.relPosix
		disp := displayPath(rel)
		if node.nodeType == "other" || specialSet[rel] {
			addFinding(&rule, Finding{
				RuleID:      RuleP3,
				RelPath:     rel,
				DisplayPath: disp,
				NodeType:    node.nodeType,
				Category:    CategoryNewIssue,
				Severity:    SeverityBlocking,
				Code:        CodeUnsupportedNode,
				Message:     "工作目录包含设备或非普通文件/目录/符号链接的特殊节点，无法安全回写。",
			})
			continue
		}

		cfg, ok := bundle.FsConfig[rel]
		if !ok {
			inferred, reason := inferFsConfig(rel, node.nodeType)
			category := CategoryNewIssue
			msg := "新增缺项：节点缺少 fs_config（UID/GID/权限/能力位）记录，已给出默认推断值，请确认。"
			if !hasFsBaseline {
				category = CategoryUncomparable
				msg = "无法与原包基线比较（原上下文未记录任何 fs_config 条目），已给出默认推断值，请确认。"
			}
			addFinding(&rule, Finding{
				RuleID:                 RuleP3,
				RelPath:                rel,
				DisplayPath:            disp,
				NodeType:               node.nodeType,
				Category:               category,
				Severity:               SeverityBlocking,
				Code:                   CodeMissingFsConfig,
				Message:                msg,
				Fixable:                true,
				InferredFsConfig:       &inferred,
				InferredFsConfigReason: reason,
			})
			continue
		}

		if cfg.UID < 0 || cfg.GID < 0 || uint64(cfg.UID) > math.MaxUint32 || uint64(cfg.GID) > math.MaxUint32 || cfg.Mode > 0o7777 {
			addFinding(&rule, Finding{
				RuleID:      RuleP3,
				RelPath:     rel,
				DisplayPath: disp,
				NodeType:    node.nodeType,
				Category:    CategoryNewIssue,
				Severity:    SeverityBlocking,
				Code:        CodeInvalidFsConfig,
				Message:     fmt.Sprintf("fs_config 参数越界：uid=%d gid=%d mode=%04o。", cfg.UID, cfg.GID, cfg.Mode),
			})
			continue
		}

		if xattrs := bundle.SecurityXattrs[rel]; xattrs != nil {
			if encoded, exists := xattrs["security.capability"]; exists {
				raw, err := base64.StdEncoding.DecodeString(encoded)
				xattrCaps, validCap := decodeVfsCap(raw)
				if err != nil || !validCap {
					addFinding(&rule, Finding{
						RuleID:      RuleP3,
						RelPath:     rel,
						DisplayPath: disp,
						NodeType:    node.nodeType,
						Category:    CategoryNewIssue,
						Severity:    SeverityBlocking,
						Code:        CodeInvalidCapXattr,
						Message:     "原始 security.capability 扩展属性损坏，无法安全回写。",
					})
					continue
				}
				if xattrCaps != cfg.Capabilities {
					addFinding(&rule, Finding{
						RuleID:      RuleP3,
						RelPath:     rel,
						DisplayPath: disp,
						NodeType:    node.nodeType,
						Category:    CategoryNewIssue,
						Severity:    SeverityBlocking,
						Code:        CodeCapXattrMismatch,
						Message:     fmt.Sprintf("fs_config 能力位 (0x%x) 与原始 security.capability 扩展属性 (0x%x) 不一致。", cfg.Capabilities, xattrCaps),
					})
				}
			}
		}
	}

	finalizeRuleStatus(&rule)
	return rule
}

func addFinding(rule *RuleReport, f Finding) {
	rule.Findings = append(rule.Findings, f)
	if f.Severity == SeverityBlocking {
		rule.BlockingCount++
	} else {
		rule.WarningCount++
	}
	if f.Category == CategoryUncomparable {
		rule.UncomparableCount++
	}
	if f.Fixable {
		rule.FixableCount++
	}
}

func finalizeRuleStatus(rule *RuleReport) {
	if !rule.Enabled {
		rule.Status = RuleStatusDisabled
		return
	}
	if rule.BlockingCount > 0 {
		rule.Status = RuleStatusBlocked
	} else if rule.WarningCount > 0 {
		rule.Status = RuleStatusWarning
	} else {
		rule.Status = RuleStatusPassed
	}
}

func displayPath(rel string) string {
	if rel == "" {
		return "/"
	}
	return "/" + rel
}

func inferSELinuxLabel(bundle *fsctx.ContextBundle, rel string) (string, string) {
	label, exact := bundle.LookupSELinuxLabel(rel)
	if exact {
		return label, "按 file_contexts 正则规则推断"
	}
	cur := strings.Trim(rel, "/")
	for cur != "" {
		parent := path.Dir(cur)
		if parent == "." || parent == "/" {
			parent = ""
		}
		if parent != "" {
			if lbl, ok := bundle.FileContexts[parent]; ok && lbl != "" {
				return lbl, fmt.Sprintf("按最近父目录 /%s 继承", parent)
			}
		}
		cur = parent
	}
	if rootLbl, ok := bundle.FileContexts[""]; ok && rootLbl != "" {
		return rootLbl, "按分区根目录 / 继承"
	}
	return label, "按默认规则回退"
}

func inferFsConfig(rel, nodeType string) (fsctx.FsConfigEntry, string) {
	mode := uint32(0o644)
	reason := "普通文件默认权限 0644 (0:0)"
	switch nodeType {
	case "dir":
		mode = 0o755
		reason = "目录默认权限 0755 (0:0)"
	case "symlink":
		mode = 0o777
		reason = "符号链接默认权限 0777 (0:0)"
	default:
		if strings.HasPrefix(rel, "bin/") || strings.HasPrefix(rel, "xbin/") || strings.Contains(rel, "/bin/") {
			mode = 0o755
			reason = "可执行目录文件默认权限 0755 (0:0)"
		}
	}
	return fsctx.FsConfigEntry{
		RelPath:      rel,
		UID:          0,
		GID:          0,
		Mode:         mode,
		Capabilities: 0,
	}, reason
}

func isValidSELinuxLabel(label string) bool {
	if label == "" || strings.ContainsAny(label, " \t\r\n\x00") {
		return false
	}
	parts := strings.Split(label, ":")
	if len(parts) < 4 {
		return false
	}
	for i := 0; i < 4; i++ {
		if strings.TrimSpace(parts[i]) == "" {
			return false
		}
	}
	return true
}

func trimCString(b []byte) string {
	if idx := bytes.IndexByte(b, 0); idx >= 0 {
		b = b[:idx]
	}
	return strings.TrimSpace(string(b))
}

func decodeVfsCap(raw []byte) (uint64, bool) {
	if len(raw) < 12 {
		return 0, false
	}
	rev := binary.LittleEndian.Uint32(raw[0:4]) & 0xFF000000
	switch rev {
	case 0x01000000:
		if len(raw) != 12 {
			return 0, false
		}
		return uint64(binary.LittleEndian.Uint32(raw[4:8])), true
	case 0x02000000:
		if len(raw) != 20 {
			return 0, false
		}
		lo := uint64(binary.LittleEndian.Uint32(raw[4:8]))
		hi := uint64(binary.LittleEndian.Uint32(raw[12:16]))
		return (hi << 32) | lo, true
	case 0x03000000:
		if len(raw) != 24 {
			return 0, false
		}
		lo := uint64(binary.LittleEndian.Uint32(raw[4:8]))
		hi := uint64(binary.LittleEndian.Uint32(raw[12:16]))
		return (hi << 32) | lo, true
	default:
		return 0, false
	}
}
