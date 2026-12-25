package fastboot

import (
	"fmt"
	"strings"

	"omniforge/internal/core/apperr"
)

type BaselineCheck struct {
	Kind        string `json:"kind"`
	Member      string `json:"member"`
	VBMeta      string `json:"vbmeta,omitempty"`
	Before      string `json:"before"`
	After       string `json:"after"`
	Result      string `json:"result"`
	RepairIssue string `json:"repairIssue,omitempty"`
}

type baselineKey struct {
	kind, member, parent, partition string
}

// trustedMembers includes only vbmeta nodes verified from the selected key.
func trustedMembers(audit TrustAudit) map[string]bool {
	members := make(map[string]bool)
	for _, entry := range audit.Entries {
		if entry.Status == "verified" && entry.Member != "" {
			members[entry.Member] = true
		}
	}
	return members
}

func affectedBaseline(overview AVBOverview, trust TrustAudit, updates map[string]preparedReplacement) AVBOverview {
	verified := trustedMembers(trust)
	baseline := AVBOverview{VBMeta: overview.VBMeta}
	for _, ref := range overview.References {
		if ref.Kind == "chain" || !verified[ref.VBMetaMember] {
			continue
		}
		_, memberChanged := updates[ref.Member]
		_, vbmetaChanged := updates[ref.VBMetaMember]
		if memberChanged || vbmetaChanged {
			baseline.References = append(baseline.References, ref)
		}
	}
	return baseline
}

func compareTrust(before, after TrustAudit) []BaselineCheck {
	var baseline []BaselineCheck
	outcomes := make(map[baselineKey]string, len(after.Entries))
	oldChains := make(map[baselineKey]bool)
	for _, entry := range after.Entries {
		key := baselineKey{member: entry.Member, parent: entry.Parent, partition: entry.Partition}
		outcomes[key] = entry.Status
	}
	for _, entry := range before.Entries {
		if entry.Parent != "" {
			oldChains[baselineKey{parent: entry.Parent, partition: entry.Partition}] = true
		}
		key := baselineKey{member: entry.Member, parent: entry.Parent, partition: entry.Partition}
		member := entry.Member
		if member == "" {
			member = entry.Partition
		}
		if member == "" {
			member = "顶层 vbmeta"
		}
		baseline = append(baseline, compareBaseline("trust", member, entry.Parent, entry.Status, outcomes[key], "verified"))
	}
	for _, entry := range after.Entries {
		if entry.Parent != "" && entry.Status == "mismatch" &&
			!oldChains[baselineKey{parent: entry.Parent, partition: entry.Partition}] {
			baseline = append(baseline, BaselineCheck{
				Kind: "trust", Member: entry.Member, VBMeta: entry.Parent,
				Before: "missing", After: "mismatch", Result: "regression",
			})
		}
	}
	return baseline
}

// A newly introduced or newly authenticated descriptor with a confirmed content
// mismatch is a regression even when the old package had no verified baseline for it.
func compareNewHashes(before AVBOverview, beforeTrust TrustAudit, after HashAuditReport, finalTrust TrustAudit) []BaselineCheck {
	beforeVerified := trustedMembers(beforeTrust)
	verified := trustedMembers(finalTrust)
	known := make(map[baselineKey]bool, len(before.References))
	for _, ref := range before.References {
		if beforeVerified[ref.VBMetaMember] {
			known[baselineKey{kind: ref.Kind, member: ref.Member, parent: ref.VBMetaMember}] = true
		}
	}
	var checks []BaselineCheck
	for _, entry := range after.Entries {
		if entry.Status != "mismatch" || !verified[entry.VBMetaMember] {
			continue
		}
		key := baselineKey{kind: entry.Kind, member: entry.Member, parent: entry.VBMetaMember}
		if !known[key] {
			known[key] = true
			checks = append(checks, BaselineCheck{
				Kind: entry.Kind, Member: entry.Member, VBMeta: entry.VBMetaMember,
				Before: "missing", After: "mismatch", Result: "regression",
			})
		}
	}
	return checks
}

func compareHashes(before, after HashAuditReport, finalTrust TrustAudit) []BaselineCheck {
	verified := trustedMembers(finalTrust)
	outcomes := make(map[baselineKey]string, len(after.Entries))
	for _, entry := range after.Entries {
		if !verified[entry.VBMetaMember] {
			continue
		}
		key := baselineKey{kind: entry.Kind, member: entry.Member, parent: entry.VBMetaMember}
		outcomes[key] = worstHashOutcome(outcomes[key], entry.Status)
	}
	original := make(map[baselineKey]string, len(before.Entries))
	keys := make([]baselineKey, 0, len(before.Entries))
	for _, entry := range before.Entries {
		key := baselineKey{kind: entry.Kind, member: entry.Member, parent: entry.VBMetaMember}
		if _, seen := original[key]; !seen {
			keys = append(keys, key)
		}
		original[key] = worstHashOutcome(original[key], entry.Status)
	}
	baseline := make([]BaselineCheck, 0, len(keys))
	for _, key := range keys {
		baseline = append(baseline, compareBaseline(key.kind, key.member, key.parent, original[key], outcomes[key], "match"))
	}
	return baseline
}

func worstHashOutcome(previous, next string) string {
	if previous == "" || previous == "match" || next == "mismatch" {
		return next
	}
	return previous
}

func compareBaseline(kind, member, vbmeta, before, after, passing string) BaselineCheck {
	if after == "" {
		after = "missing"
	}
	check := BaselineCheck{Kind: kind, Member: member, VBMeta: vbmeta, Before: before, After: after}
	switch {
	case before == passing && after != passing:
		check.Result = "regression"
	case before == "mismatch" && after != passing:
		check.Result = "preexisting"
	case after == passing && before == passing:
		check.Result = "retained"
	case before == "mismatch" && after == passing:
		check.Result = "resolved"
	default:
		check.Result = "unconfirmed"
	}
	return check
}

func blockAVBRegressions(checks []BaselineCheck) error {
	var affected []string
	for _, check := range checks {
		if check.Result != "regression" {
			continue
		}
		label := check.Member
		switch check.Kind {
		case "trust":
			label += "（签名链）"
		case "hash":
			label += "（分区摘要）"
		case "hashtree":
			label += "（哈希树）"
		}
		affected = append(affected, label)
	}
	if len(affected) == 0 {
		return nil
	}
	message := "替换产生新的 AVB 问题，已拦截导出。受影响的条目包括 " +
		strings.Join(affected[:min(3, len(affected))], "、")
	if len(affected) > 3 {
		message += fmt.Sprintf("，共 %d 项", len(affected))
	}
	err := apperr.New(apperr.CodePrecheckBlocked, message, strings.Join(affected, "\n"))
	err.RuleID = "P1"
	return err
}
