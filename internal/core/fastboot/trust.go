package fastboot

import (
	"path"
	"strings"

	"omniforge/internal/core/avb"
)

type TrustCheck struct {
	Member    string `json:"member"`
	Parent    string `json:"parent,omitempty"`
	Partition string `json:"partition,omitempty"`
	Status    string `json:"status"`
	Reason    string `json:"reason,omitempty"`
}

type TrustAudit struct {
	AnchorSHA256 string       `json:"anchorSha256"`
	Entries      []TrustCheck `json:"entries"`
}

// AuditTrust checks top-level and delegated AVB metadata using a user-supplied public key.
func AuditTrust(overview AVBOverview, anchor avb.TrustAnchor) TrustAudit {
	report := TrustAudit{AnchorSHA256: anchor.SHA256, Entries: []TrustCheck{}}
	members := make(map[string]VBMetaEntry, len(overview.VBMeta))
	for _, member := range overview.imageMembers {
		members[member] = VBMetaEntry{Member: member}
	}
	rootNames := make(map[string]int)
	for _, entry := range overview.VBMeta {
		members[entry.Member] = entry
		if isRootVBMeta(entry.Member) {
			rootNames[strings.ToLower(entry.Member)]++
		}
	}
	covered := make(map[string]bool)
	roots := 0
	for _, entry := range overview.VBMeta {
		if !isRootVBMeta(entry.Member) {
			continue
		}
		roots++
		covered[entry.Member] = true
		check := TrustCheck{Member: entry.Member, Status: "unchecked", Reason: "存在名称歧义的顶层 vbmeta"}
		if entry.Footer != nil {
			check.Reason = "顶层 vbmeta 需要独立元数据"
		} else if rootNames[strings.ToLower(entry.Member)] == 1 {
			check = checkTrustNode(entry, anchor.SHA256, check)
		}
		report.Entries = append(report.Entries, check)
		if check.Status != "verified" {
			continue
		}
		partitions := make(map[string]int)
		for _, desc := range entry.Metadata.Descriptors {
			if desc.Kind == "chain" {
				partitions[desc.Partition]++
			}
		}
		for _, desc := range entry.Metadata.Descriptors {
			if desc.Kind != "chain" {
				continue
			}
			check := TrustCheck{Parent: entry.Member, Partition: desc.Partition, Status: "unchecked"}
			if desc.RollbackLocation == nil || *desc.RollbackLocation == 0 || partitions[desc.Partition] > 1 {
				check.Reason = "链描述符的回滚位置无效或分区声明重复"
				report.Entries = append(report.Entries, check)
				continue
			}
			child, reason := selectChainNode(entry.Member, desc, members)
			if reason != "" {
				check.Reason = reason
				report.Entries = append(report.Entries, check)
				continue
			}
			check.Member = child.Member
			covered[child.Member] = true
			if isRootVBMeta(child.Member) {
				check.Reason = "链描述符指向了另一个顶层 vbmeta"
			} else if desc.PublicKeySHA256 == "" {
				check.Reason = "链描述符未包含子公钥"
			} else {
				check = checkTrustNode(child, desc.PublicKeySHA256, check)
				if check.Status == "verified" {
					for _, nested := range child.Metadata.Descriptors {
						if nested.Kind == "chain" {
							check.Status, check.Reason = "unchecked", "子级 vbmeta 包含嵌套链描述符"
							break
						}
					}
				}
			}
			report.Entries = append(report.Entries, check)
		}
	}
	if roots == 0 {
		report.Entries = append(report.Entries, TrustCheck{Status: "unchecked", Reason: "未找到独立的顶层 vbmeta 镜像"})
	}
	for _, entry := range overview.VBMeta {
		if !covered[entry.Member] {
			report.Entries = append(report.Entries, TrustCheck{
				Member: entry.Member, Status: "unchecked", Reason: "未关联到已用所选公钥核对的顶层 vbmeta",
			})
		}
	}
	return report
}

func isRootVBMeta(member string) bool {
	name := strings.ToLower(path.Base(member))
	return name == "vbmeta.img" || name == "vbmeta_a.img" || name == "vbmeta_b.img"
}

func selectChainNode(parent string, desc avb.Descriptor, members map[string]VBMetaEntry) (VBMetaEntry, string) {
	if !validDescriptorPartition(desc.Partition) {
		return VBMetaEntry{}, "链描述符的分区名无效"
	}
	base := path.Join(path.Dir(parent), desc.Partition)
	if !desc.UsesAB {
		if entry, ok := members[base+".img"]; ok {
			return entry, ""
		}
		return VBMetaEntry{}, "包内未找到对应的链式分区镜像"
	}
	if slot := partitionSuffix(parent); slot != "" {
		if entry, ok := members[base+slot+".img"]; ok {
			return entry, ""
		}
		return VBMetaEntry{}, "包内未找到同槽位的链式分区镜像"
	}
	_, a := members[base+"_a.img"]
	_, b := members[base+"_b.img"]
	if a || b {
		return VBMetaEntry{}, "顶层 vbmeta 未指定槽位，无法确认对应的子级"
	}
	if entry, ok := members[base+".img"]; ok {
		return entry, ""
	}
	return VBMetaEntry{}, "包内未找到对应的链式分区镜像"
}

func checkTrustNode(entry VBMetaEntry, expected string, check TrustCheck) TrustCheck {
	check.Status = "unchecked"
	switch {
	case entry.Metadata == nil:
		check.Reason = entry.Issue
		if check.Reason == "" {
			check.Reason = "链式分区的 AVB 元数据未检"
		}
	case entry.Metadata.SignatureStatus == "invalid":
		check.Status, check.Reason = "mismatch", "vbmeta 内置公钥验签失败"
	case entry.Metadata.SignatureStatus != "valid":
		check.Reason = "vbmeta 无签名或算法暂未支持"
	case entry.Metadata.PublicKeySHA256 != expected:
		check.Status, check.Reason = "mismatch", "内置公钥与该级要求的公钥不一致"
	case entry.Metadata.Flags != 0:
		check.Reason = "vbmeta 已设置 flags=" + avb.DescribeFlags(entry.Metadata.Flags) + "，未按完整校验链确认"
	default:
		check.Status = "verified"
		check.Reason = ""
	}
	return check
}
