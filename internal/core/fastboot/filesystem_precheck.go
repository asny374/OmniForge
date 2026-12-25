package fastboot

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"path"
	"strings"

	"omniforge/internal/core/apperr"
	"omniforge/internal/core/precheck"
)

type FilesystemRules struct {
	P2 bool `json:"p2"`
	P3 bool `json:"p3"`
	P4 bool `json:"p4"`
}

func (r FilesystemRules) enabled(rule string) bool {
	return rule == precheck.RuleP2 && r.P2 || rule == precheck.RuleP3 && r.P3
}

type FilesystemPrecheck struct {
	SourceSHA256 string                  `json:"sourceSha256"`
	Rules        FilesystemRules         `json:"rules"`
	Checks       []FilesystemCheck       `json:"checks"`
	SuperChecks  []SuperReplacementCheck `json:"superChecks"`
	Blocked      bool                    `json:"blocked"`
}

type FilesystemCheck struct {
	Member           string             `json:"member"`
	Slot             *uint32            `json:"slot,omitempty"`
	Partition        string             `json:"partition,omitempty"`
	NewPartition     bool               `json:"newPartition,omitempty"`
	ReplacementSHA   string             `json:"replacementSha256,omitempty"`
	Filesystem       string             `json:"filesystem,omitempty"`
	Status           string             `json:"status"`
	Issue            string             `json:"issue,omitempty"`
	OriginalNodes    int                `json:"originalNodes"`
	ReplacementNodes int                `json:"replacementNodes"`
	Findings         []precheck.Finding `json:"findings"`
}

// PrecheckFilesystems previews P2/P3 and P4 without requiring an AVB trust anchor.
func PrecheckFilesystems(ctx context.Context, preview Preview, replacements []Replacement, scratch string, rules FilesystemRules, report func(float64, string)) (FilesystemPrecheck, error) {
	if report == nil {
		report = func(float64, string) {}
	}
	updates, err := prepareReplacements(ctx, preview, replacements, report)
	if err != nil {
		return FilesystemPrecheck{}, err
	}
	defer closePreparedReplacements(updates)
	comparison, err := compareReplacementFilesystems(ctx, preview, replacements, updates, scratch, rules, func(percent int) {
		report(15+0.70*float64(percent), "正在对比原包与替换镜像的 P2/P3 和 P4")
	})
	if err != nil {
		return FilesystemPrecheck{}, err
	}
	report(85, "正在复核替换镜像的指纹")
	for _, replacement := range replacements {
		update := updates[replacement.Member]
		hash := sha256.New()
		n, err := io.Copy(hash, &scanReader{ctx: ctx, source: io.NewSectionReader(update.file, 0, update.change.NewBytes)})
		if err != nil {
			return FilesystemPrecheck{}, err
		}
		info, err := update.file.Stat()
		if err != nil || n != update.change.NewBytes || info.Size() != n || hex.EncodeToString(hash.Sum(nil)) != update.change.SHA256 {
			return FilesystemPrecheck{}, apperr.Wrap(apperr.CodeCorruptedInput, "替换镜像在预检期间发生变化。", replacement.Member, err)
		}
	}
	return comparison, nil
}

func compareReplacementFilesystems(ctx context.Context, preview Preview, replacements []Replacement, updates map[string]preparedReplacement, scratch string, rules FilesystemRules, progress func(int)) (FilesystemPrecheck, error) {
	if progress != nil {
		progress(0)
	}
	result := FilesystemPrecheck{SourceSHA256: preview.SHA256, Rules: rules,
		Checks: make([]FilesystemCheck, 0, len(replacements)), SuperChecks: []SuperReplacementCheck{}}
	images := make(map[string]Image, len(preview.Images))
	for _, image := range preview.Images {
		images[image.Member] = image
	}
	var originals []Image
	proposed := make(map[string]PartitionInspection)
	positions := make(map[string]int)
	type pendingSuper struct {
		p4Index  int
		fsIndex  int
		snapshot superFilesystemSnapshot
	}
	supers := make(map[string]pendingSuper)
	superRows := make(map[int][]FilesystemCheck)
	groups, shardGroupByMember := planSuperShards(preview)
	shardPositions := make(map[*superShardGroup]pendingSuper)
	selectedShards := make(map[string]*superShardGroup)
	checkFilesystems := rules.P2 || rules.P3
	for _, selection := range replacements {
		if err := ctx.Err(); err != nil {
			return FilesystemPrecheck{}, err
		}
		update := updates[selection.Member]
		image := images[selection.Member]
		if group := shardGroupByMember[image.Member]; group != nil {
			if _, planned := shardPositions[group]; planned {
				continue
			}
			check := FilesystemCheck{Member: group.member, Status: "unchecked", Findings: []precheck.Finding{}, Issue: group.issue}
			p4 := SuperReplacementCheck{Member: group.member, Status: "unchecked", Issue: group.issue,
				Findings: []precheck.SuperFinding{}, Slots: []SuperSlotCheck{}}
			if !checkFilesystems {
				check.Status, check.Issue = "disabled", ""
			}
			if !rules.P4 {
				p4.Status, p4.Issue = "disabled", ""
			}
			for _, shard := range group.shards {
				member := shard.image.Member
				p4.Shards = append(p4.Shards, member)
				if replacement, changed := updates[member]; changed {
					p4.ReplacedShards = append(p4.ReplacedShards, replacement.change)
				}
				if group.issue == "" && (checkFilesystems || rules.P4) {
					originals = append(originals, shard.image)
					selectedShards[member] = group
				}
			}
			if group.issue == "" && (rules.P4 || checkFilesystems) {
				defer group.close()
			}
			shardPositions[group] = pendingSuper{p4Index: len(result.SuperChecks), fsIndex: len(result.Checks)}
			result.SuperChecks = append(result.SuperChecks, p4)
			result.Checks = append(result.Checks, check)
			continue
		}
		positions[image.Member] = len(result.Checks)
		wholeSuper := isWholeSuper(image)
		check := FilesystemCheck{Member: image.Member, ReplacementSHA: update.change.SHA256, Status: "unchecked", Findings: []precheck.Finding{}}
		if wholeSuper {
			superCheck := SuperReplacementCheck{Member: image.Member, ReplacementSHA: update.change.SHA256,
				Status: "unchecked", Findings: []precheck.SuperFinding{}, Slots: []SuperSlotCheck{}}
			if !rules.P4 {
				superCheck.Status = "disabled"
			}
			if rules.P4 || checkFilesystems {
				layout, partitions, err := inspectReplacementSuper(ctx, update, checkFilesystems)
				if err != nil {
					return FilesystemPrecheck{}, err
				}
				if layout.Issue != "" {
					check.Issue = "替换镜像布局无法读取。" + layout.Issue
					if checkFilesystems {
						ruleID := precheck.RuleP2
						if !rules.P2 {
							ruleID = precheck.RuleP3
						}
						check.Status = "blocked"
						check.Findings = append(check.Findings, precheck.Finding{
							RuleID: ruleID, DisplayPath: "/", Category: precheck.CategoryNewIssue,
							Severity: precheck.SeverityBlocking, Code: "unreadable_super_layout",
							Message: check.Issue,
						})
						result.Blocked = true
					}
					if rules.P4 {
						superCheck.Status, superCheck.Issue = "blocked", layout.Issue
						superCheck.Findings = append(superCheck.Findings, precheck.SuperFinding{
							RuleID: precheck.RuleP4, Target: "super", Category: precheck.CategoryUncomparable,
							Severity: precheck.SeverityBlocking, Code: precheck.CodeSuperSlotUnreadable, Message: layout.Issue})
						result.Blocked = true
					}
				} else {
					supers[image.Member] = pendingSuper{p4Index: len(result.SuperChecks), fsIndex: len(result.Checks),
						snapshot: superFilesystemSnapshot{super: layout, partitions: partitions}}
					originals = append(originals, image)
				}
			}
			result.SuperChecks = append(result.SuperChecks, superCheck)
		}
		switch {
		case !checkFilesystems:
			check.Status = "disabled"
		case wholeSuper:
			// A whole image gets one row per slot and logical partition after reading the original.
		default:
			entry := PartitionInspection{Member: image.Member, Partition: strings.TrimSuffix(image.Name, path.Ext(image.Name))}
			after := inspectOriginalPartition(ctx, entry, update.logical, update.change.LogicalBytes)
			check.Filesystem, check.Issue = after.Filesystem, after.Issue
			if after.Filesystem != "" || image.Filesystem != "" || image.Sparse {
				originals = append(originals, image)
				proposed[image.Member] = after
			}
		}
		result.Checks = append(result.Checks, check)
	}
	if len(originals) == 0 {
		return result, ctx.Err()
	}

	compareSuper := func(item pendingSuper, original, replacement superFilesystemSnapshot) error {
		p4 := &result.SuperChecks[item.p4Index]
		row := &result.Checks[item.fsIndex]
		if replacement.super.Issue != "" {
			if checkFilesystems {
				row.Issue = "拟导出的 super 分片无法核对。" + replacement.super.Issue
				if len(original.super.Slots) > 0 {
					ruleID := precheck.RuleP2
					if !rules.P2 {
						ruleID = precheck.RuleP3
					}
					row.Status = "blocked"
					row.Findings = append(row.Findings, precheck.Finding{
						RuleID: ruleID, DisplayPath: "/", Category: precheck.CategoryNewIssue,
						Severity: precheck.SeverityBlocking, Code: "invalid_replacement_shard_set",
						Message: row.Issue,
					})
					result.Blocked = true
				} else if original.super.Issue != "" {
					row.Issue += " 原包 · " + original.super.Issue
				}
			}
			if rules.P4 {
				p4.Issue = replacement.super.Issue
				if len(original.super.Slots) > 0 {
					p4.Status = "blocked"
					p4.Findings = append(p4.Findings, precheck.SuperFinding{RuleID: precheck.RuleP4, Target: "super",
						Category: precheck.CategoryNewIssue, Severity: precheck.SeverityBlocking,
						Code: "invalid_replacement_shard_set", Message: replacement.super.Issue})
					result.Blocked = true
				} else if original.super.Issue != "" {
					p4.Issue += " 原包 · " + original.super.Issue
				}
			}
			return nil
		}
		if rules.P4 {
			if err := compareSuperReplacement(ctx, p4, original.super.Slots, replacement.super.Slots, original.super.Issue); err != nil {
				return err
			}
			result.Blocked = result.Blocked || p4.Status == "blocked"
		}
		if checkFilesystems {
			rows, err := compareSuperFilesystems(ctx, *row, original, replacement, rules)
			if err != nil {
				return err
			}
			superRows[item.fsIndex] = rows
			for _, row := range rows {
				result.Blocked = result.Blocked || row.Status == "blocked"
			}
		}
		return nil
	}
	reader := newHashAudit(preview.Images, AVBOverview{}, scratch)
	err := ExtractSelection(ctx, preview, originals, progress, func(image Image, body io.Reader) error {
		if group := selectedShards[image.Member]; group != nil {
			_, err := group.stageMember(ctx, scratch, image, body)
			return err
		}
		if item, found := supers[image.Member]; found {
			layout, partitions, err := inspectOriginalSuperReplacement(ctx, scratch, image, body, checkFilesystems)
			if err != nil {
				return err
			}
			return compareSuper(item, superFilesystemSnapshot{super: layout, partitions: partitions}, item.snapshot)
		}
		var inspection OriginalInspection
		if err := reader.inspectOriginalMember(ctx, image, body, &inspection); err != nil {
			return err
		}
		if len(inspection.Partitions) != 1 {
			return fmt.Errorf("无法取得 %s 的独立分区基线", image.Member)
		}
		index := positions[image.Member]
		compareFilesystem(&result.Checks[index], inspection.Partitions[0], proposed[image.Member], rules)
		result.Blocked = result.Blocked || result.Checks[index].Status == "blocked"
		return ctx.Err()
	})
	if err != nil {
		return FilesystemPrecheck{}, err
	}
	for _, group := range groups {
		item, chosen := shardPositions[group]
		if !chosen || selectedShards[group.shards[0].image.Member] == nil {
			continue
		}
		original, replacement, err := group.inspectReplacementPair(ctx, updates, checkFilesystems)
		group.close()
		if err != nil {
			return FilesystemPrecheck{}, err
		}
		if err := compareSuper(item, original, replacement); err != nil {
			return FilesystemPrecheck{}, err
		}
	}
	if len(superRows) > 0 {
		var checks []FilesystemCheck
		for i, check := range result.Checks {
			if rows := superRows[i]; len(rows) > 0 {
				checks = append(checks, rows...)
			} else {
				checks = append(checks, check)
			}
		}
		result.Checks = checks
	}
	return result, nil
}

func compareFilesystem(check *FilesystemCheck, before, after PartitionInspection, rules FilesystemRules) {
	if after.Checks == nil {
		if before.Filesystem == "" && after.Filesystem == "" {
			return
		}
		rule := precheck.RuleP2
		if !rules.P2 {
			rule = precheck.RuleP3
		}
		if check.Filesystem == "" {
			check.Filesystem = before.Filesystem
		}
		check.Status = "blocked"
		check.Issue = "替换镜像缺少可核对的文件系统元数据。" + after.Issue
		check.Findings = append(check.Findings, precheck.Finding{RuleID: rule, DisplayPath: "/", NodeType: "other",
			Category: precheck.CategoryUncomparable, Severity: precheck.SeverityBlocking,
			Code: "unreadable_replacement_filesystem", Message: check.Issue})
		return
	}

	type issueKey struct{ rule, code, path, nodeType string }
	keyOf := func(f precheck.Finding) issueKey { return issueKey{f.RuleID, f.Code, f.RelPath, f.NodeType} }
	existing := make(map[issueKey]bool)
	check.ReplacementNodes = after.Checks.NodesScanned
	check.Status, check.Issue = "passed", ""
	if before.Checks == nil {
		check.Status = "unchecked"
		check.Issue = "原包文件系统基线未能读取。" + before.Issue
	} else {
		check.OriginalNodes = before.Checks.NodesScanned
		for _, rule := range before.Checks.Rules {
			if rules.enabled(rule.RuleID) {
				for _, finding := range rule.Findings {
					existing[keyOf(finding)] = true
				}
			}
		}
	}
	for _, rule := range after.Checks.Rules {
		if !rules.enabled(rule.RuleID) {
			continue
		}
		for _, finding := range rule.Findings {
			if existing[keyOf(finding)] {
				if check.Status == "passed" {
					check.Status = "warning"
				}
			} else {
				check.Status = "blocked"
				finding.Severity = precheck.SeverityBlocking
				finding.Category = precheck.CategoryNewIssue
				if before.Checks == nil {
					finding.Category = precheck.CategoryUncomparable
				}
				finding.Message = strings.Replace(finding.Message, "原镜像", "替换镜像", 1)
			}
			check.Findings = append(check.Findings, finding)
		}
	}
}

func (r FilesystemPrecheck) blockingError() error {
	for _, check := range r.SuperChecks {
		if err := check.blockingError(); err != nil {
			return err
		}
	}
	for _, check := range r.Checks {
		for _, finding := range check.Findings {
			if finding.Severity == precheck.SeverityBlocking {
				target := check.Member
				if check.Slot != nil {
					target = fmt.Sprintf("%s 槽位 %d · %s", target, *check.Slot, check.Partition)
				}
				message := fmt.Sprintf("%s 预检拦截 %s %s。%s", finding.RuleID, target, finding.DisplayPath, finding.Message)
				err := apperr.New(apperr.CodePrecheckBlocked, message, finding.Code)
				err.RuleID = finding.RuleID
				return err
			}
		}
	}
	return nil
}
