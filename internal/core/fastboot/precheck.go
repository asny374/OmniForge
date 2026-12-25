package fastboot

import (
	"archive/tar"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"io"
	"slices"

	"omniforge/internal/core/apperr"
	"omniforge/internal/core/avb"
)

type HashRepair struct {
	ChildSHA    string `json:"childSha256,omitempty"`
	OldChildSHA string `json:"oldChildSha256,omitempty"`
	Kind        string `json:"kind"`
	Member      string `json:"member"`
	VBMeta      string `json:"vbmeta"`
	Partition   string `json:"partition"`
	KeySHA256   string `json:"keySha256"`
	Payload     string `json:"payload"`
	PayloadSHA  string `json:"payloadSha256"`
	Template    string `json:"template,omitempty"`
	TemplateSHA string `json:"templateSha256,omitempty"`
}

type FlagsRepair struct {
	VBMeta           string   `json:"vbmeta"`
	KeySHA256        string   `json:"keySha256"`
	CurrentFlags     uint32   `json:"currentFlags"`
	RecommendedFlags uint32   `json:"recommendedFlags"`
	AffectedMembers  []string `json:"affectedMembers"`
	Template         string   `json:"template,omitempty"`
	TemplateSHA      string   `json:"templateSha256,omitempty"`
}

type ReplacementPrecheck struct {
	SourceSHA256     string          `json:"sourceSha256"`
	AnchorSHA256     string          `json:"anchorSha256"`
	Checks           []BaselineCheck `json:"checks"`
	HashRepairs      []HashRepair    `json:"hashRepairs"`
	FlagsRepairs     []FlagsRepair   `json:"flagsRepairs"`
	UnchainedMembers []string        `json:"unchainedMembers,omitempty"`
	Blocked          bool            `json:"blocked"`
}

// PrecheckReplacements applies the archive's P1 baseline to the proposed
// replacements before compression. Unmodified members are read from the
// original archive once for both sides of the comparison.
func PrecheckReplacements(ctx context.Context, preview Preview, replacements []Replacement, anchor avb.TrustAnchor, scratch string, report func(float64, string)) (ReplacementPrecheck, error) {
	if report == nil {
		report = func(float64, string) {}
	}
	updates, err := prepareReplacements(ctx, preview, replacements, report)
	if err != nil {
		return ReplacementPrecheck{}, err
	}
	defer closePreparedReplacements(updates)
	audit, err := auditReplacements(ctx, preview, updates, scratch)
	if err != nil {
		return ReplacementPrecheck{}, err
	}
	beforeTrust := AuditTrust(audit.Before, anchor)
	afterTrust := AuditTrust(audit.After, anchor)
	before := affectedBaseline(audit.Before, beforeTrust, updates)
	archiveSide := AVBOverview{References: slices.Clone(before.References)}
	replacementSide := AVBOverview{}
	beforeVerified := trustedMembers(beforeTrust)
	afterVerified := trustedMembers(afterTrust)
	oldReferences := make(map[baselineKey]bool, len(audit.Before.References))
	for _, ref := range audit.Before.References {
		if beforeVerified[ref.VBMetaMember] {
			oldReferences[baselineKey{kind: ref.Kind, member: ref.Member, parent: ref.VBMetaMember}] = true
		}
	}
	for _, ref := range audit.After.References {
		if ref.Kind == "chain" {
			continue
		}
		key := baselineKey{kind: ref.Kind, member: ref.Member, parent: ref.VBMetaMember}
		if _, changed := updates[ref.Member]; changed {
			replacementSide.References = append(replacementSide.References, ref)
		} else if _, changed := updates[ref.VBMetaMember]; changed || (afterVerified[ref.VBMetaMember] && !oldReferences[key]) {
			archiveSide.References = append(archiveSide.References, ref)
		}
	}
	archiveHashes := newHashAudit(preview.Images, archiveSide, scratch)
	sum, err := scan(ctx, preview.Source, func(percent int) {
		report(18+0.52*float64(percent), "正在检查原包与拟保留条目的 AVB 摘要")
	}, func(hdr *tar.Header, input io.Reader) error {
		member, _ := regularMember(hdr)
		return archiveHashes.check(ctx, member, hdr.Size, input)
	})
	if err != nil {
		return ReplacementPrecheck{}, err
	}
	if sum != preview.SHA256 {
		return ReplacementPrecheck{}, changedArchive(preview.Source)
	}
	replacementHashes := newHashAudit(preview.Images, replacementSide, scratch)
	for i, selection := range replacements {
		update := updates[selection.Member]
		if replacementHashes.hasChecks(selection.Member) {
			if err := replacementHashes.checkLogical(ctx, selection.Member, update.change.LogicalBytes,
				io.NewSectionReader(update.logical, 0, update.change.LogicalBytes), update.logical); err != nil {
				return ReplacementPrecheck{}, err
			}
		}
		if _, err := update.file.Seek(0, io.SeekStart); err != nil {
			return ReplacementPrecheck{}, err
		}
		h := sha256.New()
		if _, err := io.Copy(h, &scanReader{ctx: ctx, source: update.file}); err != nil {
			return ReplacementPrecheck{}, err
		}
		if hex.EncodeToString(h.Sum(nil)) != update.change.SHA256 {
			return ReplacementPrecheck{}, apperr.New(apperr.CodeCorruptedInput, "替换镜像在预检期间发生变化。", selection.Member)
		}
		report(70+29*float64(i+1)/float64(len(replacements)), "正在核对替换分区的 AVB 摘要")
	}
	split := len(before.References)
	baseline := HashAuditReport{Entries: archiveHashes.report.Entries[:split]}
	proposed := HashAuditReport{Entries: append(slices.Clone(archiveHashes.report.Entries[split:]), replacementHashes.report.Entries...)}
	checks := append([]BaselineCheck{}, compareTrust(beforeTrust, afterTrust)...)
	checks = append(checks, compareHashes(baseline, proposed, afterTrust)...)
	checks = append(checks, compareNewHashes(audit.Before, beforeTrust, proposed, afterTrust)...)
	repairs := hashRepairs(audit.Before, audit.After, afterTrust, preview.Images, checks, replacements, updates, replacementHashes.report)
	flagsPlans := flagsRepairs(audit.Before, audit.After, beforeTrust, preview.Images, checks, replacements, updates)
	unchained := unchainedMembers(audit.Before, audit.After, replacements)
	return ReplacementPrecheck{SourceSHA256: sum, AnchorSHA256: anchor.SHA256, Checks: checks,
		Blocked:          blockAVBRegressions(checks) != nil,
		HashRepairs:      repairs,
		FlagsRepairs:     flagsPlans,
		UnchainedMembers: unchained}, nil
}

func hashRepairs(original, overview AVBOverview, trust TrustAudit, images []Image, checks []BaselineCheck, replacements []Replacement, updates map[string]preparedReplacement, hashes HashAuditReport) []HashRepair {
	verified := trustedMembers(trust)
	standalone := make(map[string]avb.Metadata)
	for _, entry := range overview.VBMeta {
		if verified[entry.Member] && entry.Kind == "vbmeta" && entry.Metadata != nil && entry.Metadata.PublicKeySHA256 != "" {
			standalone[entry.Member] = *entry.Metadata
		}
	}
	for _, image := range images {
		if image.Sparse {
			delete(standalone, image.Member)
		}
	}
	paths := make(map[string]string, len(replacements))
	for _, selection := range replacements {
		paths[selection.Member] = selection.Source
	}
	regressions := make(map[baselineKey]*BaselineCheck)
	for i := range checks {
		check := &checks[i]
		if check.Kind == "trust" && check.VBMeta != "" && check.Before == "verified" && check.After == "mismatch" && check.Result == "regression" {
			regressions[baselineKey{kind: "chain", member: check.Member, parent: check.VBMeta}] = check
		}
		if (check.Kind == "hash" || check.Kind == "hashtree") && check.Result == "regression" && check.After == "mismatch" {
			regressions[baselineKey{kind: check.Kind, member: check.Member, parent: check.VBMeta}] = check
		}
	}
	// A descriptor applying to more than one member cannot be repaired by
	// updating it for just one of those members.
	refCounts := make(map[baselineKey]int)
	for _, ref := range overview.References {
		refCounts[baselineKey{parent: ref.VBMetaMember, partition: ref.partition}]++
	}
	oldChildren := map[string]*avb.Metadata{}
	for _, entry := range original.VBMeta {
		if entry.Kind == "vbmeta" {
			oldChildren[entry.Member] = entry.Metadata
		}
	}
	repairs := []HashRepair{}
	for _, ref := range overview.References {
		key := baselineKey{kind: ref.Kind, member: ref.Member, parent: ref.VBMetaMember}
		check := regressions[key]
		if check == nil || paths[ref.Member] == "" ||
			refCounts[baselineKey{parent: ref.VBMetaMember, partition: ref.partition}] != 1 {
			continue
		}
		metadata, ok := standalone[ref.VBMetaMember]
		if !ok {
			continue
		}
		var childSHA, oldChildSHA string
		if ref.Kind == "chain" {
			old := oldChildren[ref.Member]
			u := updates[ref.Member]
			next := u.metadata.Metadata
			if old == nil || next == nil || u.change.Sparse || u.metadata.Kind != "vbmeta" || updates[ref.VBMetaMember].change.Sparse {
				check.RepairIssue = "链换钥需要独立 Raw 上级和子 vbmeta。"
				continue
			}
			if err := avb.CheckChainRotation(metadata, ref.partition, *old, *next); err != nil {
				check.RepairIssue = err.Error()
				continue
			}
			childSHA, oldChildSHA = next.PublicKeySHA256, old.PublicKeySHA256
		} else if ref.Kind == "hashtree" {
			check.RepairIssue = treeRepairIssue(metadata, ref, updates[ref.Member], hashes)
			if check.RepairIssue != "" {
				continue
			}
		} else if !avb.SupportsPartitionHashUpdate(metadata, ref.partition) {
			continue
		}
		repairs = append(repairs, HashRepair{Kind: ref.Kind, ChildSHA: childSHA, OldChildSHA: oldChildSHA, Member: ref.Member, VBMeta: ref.VBMetaMember,
			Partition: ref.partition, KeySHA256: metadata.PublicKeySHA256,
			Payload: paths[ref.Member], PayloadSHA: updates[ref.Member].change.SHA256,
			Template: paths[ref.VBMetaMember], TemplateSHA: updates[ref.VBMetaMember].change.SHA256})
	}
	return repairs
}

func treeRepairIssue(parent avb.Metadata, ref AVBReference, update preparedReplacement, hashes HashAuditReport) string {
	entry := update.metadata
	if entry.Footer == nil || entry.Metadata == nil {
		return "同步需要带有效哈希树 Footer 的 Raw 或 Sparse 分区，请先在 AVB 离线签名中重建。"
	}
	if _, err := avb.TreeUpdateTarget(parent, ref.partition, *entry.Metadata, *entry.Footer); err != nil {
		return err.Error()
	}
	// The parent is expected to mismatch. Only a separate check against the
	// replacement's own signed descriptor can establish its tree is intact.
	for _, hash := range hashes.Entries {
		if hash.Kind == "hashtree" && hash.Member == ref.Member && hash.VBMetaMember == ref.Member && hash.Status == "match" {
			return ""
		}
	}
	return "替换分区自身的哈希树未通过校验，请先重建分区 Footer。"
}

// unchainedMembers lists replaced partitions that are neither vbmeta images nor
// referenced by any AVB descriptor in the archive (Spec Section 6 P1).
func unchainedMembers(before, after AVBOverview, replacements []Replacement) []string {
	inChain := make(map[string]bool)
	mark := func(ov AVBOverview) {
		for _, entry := range ov.VBMeta {
			if entry.Kind == "vbmeta" || entry.Kind == "footer" {
				inChain[entry.Member] = true
			}
		}
		for _, ref := range ov.References {
			inChain[ref.Member] = true
		}
	}
	mark(before)
	mark(after)
	seen := make(map[string]bool)
	var unchained []string
	for _, sel := range replacements {
		if !inChain[sel.Member] && !seen[sel.Member] {
			seen[sel.Member] = true
			unchained = append(unchained, sel.Member)
		}
	}
	return unchained
}

// flagsRepairs offers the --flags strategy (Spec Section 6 P1 & 11.2) on top-level
// standalone Raw vbmeta images covering any P1 regression. In AOSP libavb, non-zero
// flags are only honored on top-level vbmeta images (never chained child vbmeta).
func flagsRepairs(before, after AVBOverview, beforeTrust TrustAudit, images []Image, checks []BaselineCheck, replacements []Replacement, updates map[string]preparedReplacement) []FlagsRepair {
	sparseImages := make(map[string]bool, len(images))
	for _, img := range images {
		if img.Sparse {
			sparseImages[img.Member] = true
		}
	}
	roots := make(map[string]avb.Metadata)
	for _, entry := range after.VBMeta {
		if !isRootVBMeta(entry.Member) || entry.Kind != "vbmeta" || entry.Metadata == nil {
			continue
		}
		if update, changed := updates[entry.Member]; changed {
			if update.change.Sparse {
				continue
			}
		} else if sparseImages[entry.Member] {
			continue
		}
		roots[entry.Member] = *entry.Metadata
	}
	if len(roots) == 0 {
		return []FlagsRepair{}
	}
	beforeVerified := trustedMembers(beforeTrust)
	childToRoots := make(map[string][]string)
	addChain := func(ov AVBOverview) {
		for _, ref := range ov.References {
			if ref.Kind == "chain" && isRootVBMeta(ref.VBMetaMember) {
				if !slices.Contains(childToRoots[ref.Member], ref.VBMetaMember) {
					childToRoots[ref.Member] = append(childToRoots[ref.Member], ref.VBMetaMember)
				}
			}
		}
	}
	addChain(after)
	addChain(before)

	type agg struct {
		members          map[string]bool
		needsHashtreeOff bool
		needsVerifOff    bool
	}
	byRoot := make(map[string]*agg)
	for _, check := range checks {
		if check.Result != "regression" {
			continue
		}
		var targets []string
		switch {
		case isRootVBMeta(check.VBMeta):
			targets = []string{check.VBMeta}
		case check.VBMeta != "" && len(childToRoots[check.VBMeta]) > 0:
			targets = childToRoots[check.VBMeta]
		case isRootVBMeta(check.Member):
			targets = []string{check.Member}
		}
		for _, root := range targets {
			if _, ok := roots[root]; !ok {
				continue
			}
			if !beforeVerified[root] && check.VBMeta != root && check.Member != root {
				continue
			}
			entry := byRoot[root]
			if entry == nil {
				entry = &agg{members: make(map[string]bool)}
				byRoot[root] = entry
			}
			entry.members[check.Member] = true
			if check.Kind == "hashtree" {
				entry.needsHashtreeOff = true
			} else {
				entry.needsVerifOff = true
			}
		}
	}
	if len(byRoot) == 0 {
		return []FlagsRepair{}
	}
	paths := make(map[string]string, len(replacements))
	for _, sel := range replacements {
		paths[sel.Member] = sel.Source
	}
	rootNames := make([]string, 0, len(byRoot))
	for root := range byRoot {
		rootNames = append(rootNames, root)
	}
	slices.Sort(rootNames)
	result := make([]FlagsRepair, 0, len(rootNames))
	for _, root := range rootNames {
		item := byRoot[root]
		members := make([]string, 0, len(item.members))
		for m := range item.members {
			members = append(members, m)
		}
		slices.Sort(members)
		var recommended uint32
		if item.needsHashtreeOff {
			recommended |= avb.FlagHashtreeDisabled
		}
		if item.needsVerifOff {
			recommended |= avb.FlagVerificationDisabled
		}
		if recommended == 0 {
			recommended = avb.FlagVerificationDisabled
		}
		meta := roots[root]
		result = append(result, FlagsRepair{
			VBMeta:           root,
			KeySHA256:        meta.PublicKeySHA256,
			CurrentFlags:     meta.Flags,
			RecommendedFlags: recommended,
			AffectedMembers:  members,
			Template:         paths[root],
			TemplateSHA:      updates[root].change.SHA256,
		})
	}
	return result
}
