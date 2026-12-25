package fastboot

import (
	"context"
	"path"
	"slices"
	"strings"

	"omniforge/internal/core/apperr"
	"omniforge/internal/core/avb"
)

type VBMetaEntry struct {
	Member   string        `json:"member"`
	Kind     string        `json:"kind,omitempty"`
	Footer   *avb.Footer   `json:"footer,omitempty"`
	Metadata *avb.Metadata `json:"metadata,omitempty"`
	Issue    string        `json:"issue,omitempty"`
}

type AVBReference struct {
	Member           string  `json:"member"`
	VBMetaMember     string  `json:"vbmetaMember"`
	Kind             string  `json:"kind"`
	RollbackLocation *uint32 `json:"rollbackLocation,omitempty"`
	KeyMatches       *bool   `json:"keyMatches,omitempty"`
	partition        string
	hash             *avb.HashDescriptor
	hashtree         *avb.HashtreeDescriptor
	vbmetaStatus     string
	footerLimit      uint64
}

type AVBOverview struct {
	VBMeta       []VBMetaEntry  `json:"vbmeta"`
	References   []AVBReference `json:"references"`
	imageMembers []string
}

type RollbackCheck struct {
	Member   string  `json:"member"`
	Before   *uint64 `json:"before,string,omitempty"`
	After    uint64  `json:"after,string"`
	Location *uint32 `json:"location,omitempty"`
	Result   string  `json:"result"`
}

type AVBReport struct {
	Before          AVBOverview      `json:"before"`
	After           AVBOverview      `json:"after"`
	Affected        []AVBReference   `json:"affected"`
	Rollback        []RollbackCheck  `json:"rollback"`
	Hashes          HashAuditReport  `json:"hashes"`
	BeforeTrust     *TrustAudit      `json:"beforeTrust,omitempty"`
	AfterTrust      *TrustAudit      `json:"afterTrust,omitempty"`
	Baseline        []BaselineCheck  `json:"baseline,omitempty"`
	SourceHashes    *HashAuditReport `json:"sourceHashes,omitempty"`
	ForcedP1Export  bool             `json:"forcedP1Export,omitempty"`
	SkippedP1Checks []BaselineCheck  `json:"skippedP1Checks,omitempty"`
}

func isVBMetaName(name string) bool {
	name = strings.ToLower(name)
	return name == "vbmeta.img" || (strings.HasPrefix(name, "vbmeta_") && strings.HasSuffix(name, ".img"))
}

func validDescriptorPartition(name string) bool {
	return name != "" && name != "." && name != ".." && !strings.ContainsAny(name, "/\\:\x00")
}

func buildAVBOverview(images []Image, entries []VBMetaEntry) AVBOverview {
	overview := AVBOverview{VBMeta: entries, References: []AVBReference{}}
	if overview.VBMeta == nil {
		overview.VBMeta = []VBMetaEntry{}
	}
	members := make(map[string]VBMetaEntry, len(images))
	for _, image := range images {
		members[image.Member] = VBMetaEntry{Member: image.Member}
		overview.imageMembers = append(overview.imageMembers, image.Member)
	}
	for _, entry := range entries {
		members[entry.Member] = entry
	}
	for _, entry := range entries {
		if entry.Metadata == nil {
			continue
		}
		for _, desc := range entry.Metadata.Descriptors {
			if !validDescriptorPartition(desc.Partition) {
				continue
			}
			base := path.Join(path.Dir(entry.Member), desc.Partition)
			targets := []string{base + ".img"}
			if desc.Kind == "chain" {
				target, reason := selectChainNode(entry.Member, desc, members)
				if reason != "" {
					continue
				}
				targets = []string{target.Member}
			} else if desc.UsesAB {
				slot := partitionSuffix(entry.Member)
				if slot == "" {
					targets = append(targets, base+"_a.img", base+"_b.img")
				} else {
					targets = []string{base + slot + ".img"}
				}
			}
			for _, target := range targets {
				if _, found := members[target]; !found {
					continue
				}
				ref := AVBReference{
					Member: target, VBMetaMember: entry.Member, Kind: desc.Kind, RollbackLocation: desc.RollbackLocation,
					partition: desc.Partition, hash: desc.Hash, hashtree: desc.Hashtree, vbmetaStatus: entry.Metadata.SignatureStatus,
				}
				if entry.Footer != nil && entry.Member == target && desc.Kind != "chain" {
					ref.footerLimit = entry.Footer.VBMetaOffset
				}
				if targetMeta := members[target].Metadata; desc.Kind == "chain" && targetMeta != nil &&
					desc.PublicKeySHA256 != "" && targetMeta.PublicKeySHA256 != "" {
					match := desc.PublicKeySHA256 == targetMeta.PublicKeySHA256
					ref.KeyMatches = &match
				}
				overview.References = append(overview.References, ref)
			}
		}
	}
	return overview
}

func partitionSuffix(member string) string {
	name := strings.TrimSuffix(strings.ToLower(path.Base(member)), ".img")
	if strings.HasSuffix(name, "_a") || strings.HasSuffix(name, "_b") {
		return name[len(name)-2:]
	}
	return ""
}

func effectiveLocation(overview AVBOverview, entry VBMetaEntry) (uint32, bool) {
	var location uint32
	found := false
	for _, ref := range overview.References {
		if ref.Member != entry.Member || ref.RollbackLocation == nil {
			continue
		}
		if found && *ref.RollbackLocation != location {
			return 0, false
		}
		location, found = *ref.RollbackLocation, true
	}
	if found {
		return location, true
	}
	name := strings.TrimSuffix(strings.ToLower(path.Base(entry.Member)), ".img")
	if strings.TrimSuffix(name, partitionSuffix(entry.Member)) == "vbmeta" && entry.Metadata != nil {
		return entry.Metadata.RollbackLocation, true
	}
	return 0, false
}

func auditReplacements(ctx context.Context, preview Preview, updates map[string]preparedReplacement, scratch string) (AVBReport, error) {
	report := AVBReport{Before: preview.AVB, Affected: []AVBReference{}, Rollback: []RollbackCheck{}}
	newEntries := slices.Clone(preview.AVB.VBMeta)
	known := make(map[string]bool, len(newEntries))
	for i, entry := range newEntries {
		known[entry.Member] = true
		if update, ok := updates[entry.Member]; ok {
			newEntries[i] = update.metadata
		}
	}
	rootChanged := false
	for _, image := range preview.Images {
		update, changed := updates[image.Member]
		if !changed {
			continue
		}
		rootChanged = rootChanged || isRootVBMeta(image.Member)
		if (update.metadata.Kind == "footer" || update.metadata.Kind == "vbmeta") && !known[image.Member] {
			newEntries = append(newEntries, update.metadata)
		}
	}
	if rootChanged {
		var err error
		newEntries, err = readChainedMetadata(ctx, preview.Source, preview.SHA256, scratch, preview.Images, newEntries, updates, preview.preScannedFooters, nil)
		if err != nil {
			return AVBReport{}, err
		}
	} else {
		slices.SortFunc(newEntries, func(a, b VBMetaEntry) int { return strings.Compare(a.Member, b.Member) })
	}
	report.After = buildAVBOverview(preview.Images, newEntries)
	for _, ref := range report.Before.References {
		if _, changed := updates[ref.Member]; changed {
			report.Affected = append(report.Affected, ref)
		}
	}
	for _, entry := range report.Before.VBMeta {
		updated, exists := updates[entry.Member]
		if !exists {
			continue
		}
		target := updated.metadata
		if target.Metadata == nil {
			if entry.Metadata != nil && (entry.Metadata.SignatureStatus == "valid" || entry.Metadata.RollbackIndex > 0) {
				return AVBReport{}, apperr.NewPrecheckError("P1", "原包镜像包含有效的 AVB 元数据，替换镜像缺少或损坏了 AVB 元数据，已拦截导出。", entry.Member)
			}
			continue
		}
		check := RollbackCheck{Member: entry.Member, After: target.Metadata.RollbackIndex, Result: "no_baseline"}
		if entry.Metadata != nil {
			check.Before = &entry.Metadata.RollbackIndex
			if entry.Metadata.SignatureStatus == "valid" && target.Metadata.SignatureStatus != "valid" {
				return AVBReport{}, apperr.NewPrecheckError("P1", "原包 AVB 元数据的内置公钥验签通过，替换镜像未达到同等验签状态。", entry.Member)
			}
			oldLocation, oldOK := effectiveLocation(report.Before, entry)
			newLocation, newOK := effectiveLocation(report.After, target)
			switch {
			case !oldOK || !newOK:
				check.Result = "location_unknown"
			case oldLocation != newLocation:
				check.Result = "location_changed"
			case *check.Before > check.After:
				return AVBReport{}, apperr.NewPrecheckError("P1", "同一回滚位置的 vbmeta 索引低于原包，已拦截导出。", entry.Member)
			default:
				check.Location = &newLocation
				check.Result = "not_decreased"
			}
		}
		report.Rollback = append(report.Rollback, check)
	}
	return report, nil
}
