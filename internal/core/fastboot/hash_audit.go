package fastboot

import (
	"archive/tar"
	"context"
	"io"
	"os"

	"omniforge/internal/core/apperr"
	"omniforge/internal/core/avb"
	"omniforge/internal/core/sparse"
)

type PartitionHashAudit struct {
	Member       string `json:"member"`
	VBMetaMember string `json:"vbmetaMember"`
	VBMetaStatus string `json:"vbmetaStatus"`
	Kind         string `json:"kind"`
	Algorithm    string `json:"algorithm,omitempty"`
	ImageBytes   uint64 `json:"imageBytes,string"`
	avb.HashResult
}

type HashAuditReport struct {
	ArchiveSHA256 string               `json:"archiveSha256"`
	Entries       []PartitionHashAudit `json:"entries"`
}

type hashAudit struct {
	report  HashAuditReport
	indices map[string][]int
	specs   map[string][]avb.HashDescriptor
	images  map[string]Image
	scratch string
	trees   map[string][]treeAudit
}

type treeAudit struct {
	index       int
	spec        avb.HashtreeDescriptor
	footerLimit uint64
}

func newHashAudit(images []Image, overview AVBOverview, scratch string) *hashAudit {
	audit := &hashAudit{
		report: HashAuditReport{Entries: []PartitionHashAudit{}}, indices: make(map[string][]int),
		specs: make(map[string][]avb.HashDescriptor), images: make(map[string]Image), scratch: scratch,
		trees: make(map[string][]treeAudit),
	}
	for _, image := range images {
		audit.images[image.Member] = image
	}
	for _, ref := range overview.References {
		if ref.Kind == "chain" {
			continue
		}
		entry := PartitionHashAudit{
			Member: ref.Member, VBMetaMember: ref.VBMetaMember, VBMetaStatus: ref.vbmetaStatus, Kind: ref.Kind,
			HashResult: avb.HashResult{Status: "unchecked"},
		}
		switch {
		case audit.images[ref.Member].FormatIssue:
			entry.Reason = "镜像容器文件头无法读取"
		case ref.Kind == "hashtree":
			if ref.hashtree == nil {
				entry.Reason = "无法读取哈希树描述符"
			} else if len(ref.hashtree.Digest) == 0 {
				entry.Reason = "描述符使用设备端持久化根摘要"
			} else {
				entry.Algorithm, entry.ImageBytes = ref.hashtree.Algorithm, ref.hashtree.ImageBytes
				audit.trees[ref.Member] = append(audit.trees[ref.Member], treeAudit{index: len(audit.report.Entries), spec: *ref.hashtree, footerLimit: ref.footerLimit})
			}
		case ref.hash == nil:
			entry.Reason = "无法读取哈希描述符"
		case len(ref.hash.Digest) == 0:
			entry.Reason = "描述符使用设备端持久化摘要"
		case ref.footerLimit > 0 && ref.hash.ImageBytes > ref.footerLimit:
			entry.Reason = "摘要保护范围越过 Footer 指向的 vbmeta 起点"
		default:
			entry.Algorithm, entry.ImageBytes = ref.hash.Algorithm, ref.hash.ImageBytes
			audit.indices[ref.Member] = append(audit.indices[ref.Member], len(audit.report.Entries))
			audit.specs[ref.Member] = append(audit.specs[ref.Member], *ref.hash)
		}
		audit.report.Entries = append(audit.report.Entries, entry)
	}
	return audit
}

// AuditHashes streams one archive pass for all matched integrity descriptors and
// checks that the compressed archive still matches the preview's fingerprint.
func AuditHashes(ctx context.Context, preview Preview, scratch string, progress func(int)) (HashAuditReport, error) {
	audit := newHashAudit(preview.Images, preview.AVB, scratch)
	return audit.run(ctx, preview, progress, audit.check)
}

func (a *hashAudit) run(ctx context.Context, preview Preview, progress func(int), check func(context.Context, string, int64, io.Reader) error) (HashAuditReport, error) {
	sum, err := scan(ctx, preview.Source, progress, func(hdr *tar.Header, input io.Reader) error {
		member, regular := regularMember(hdr)
		if !regular {
			return nil
		}
		return check(ctx, member, hdr.Size, input)
	})
	if err != nil {
		return HashAuditReport{}, err
	}
	if sum != preview.SHA256 {
		return HashAuditReport{}, changedArchive(preview.Source)
	}
	a.report.ArchiveSHA256 = sum
	return a.report, nil
}

func (a *hashAudit) check(ctx context.Context, member string, bytes int64, input io.Reader) error {
	if !a.hasChecks(member) {
		return nil
	}
	if a.images[member].Sparse || len(a.trees[member]) > 0 {
		// Hashtree verification needs random access to stored levels and data.
		// For Sparse, keep the encoded data, even when checking a hashtree.
		if err := checkScratchSpace(a.scratch, bytes); err != nil {
			return err
		}
		file, err := os.CreateTemp(a.scratch, ".avb-image-*.tmp")
		if err != nil {
			return apperr.Wrap(apperr.CodeStateSaveFailed, "无法在项目位置创建 AVB 校验临时文件。", a.scratch, err)
		}
		defer os.Remove(file.Name())
		defer file.Close()
		if _, err := io.Copy(file, input); err != nil {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			return apperr.Wrap(apperr.CodeStateSaveFailed, "暂存 AVB 校验镜像失败。", member, err)
		}
		return a.checkAt(ctx, member, bytes, file)
	}
	return a.checkLogical(ctx, member, bytes, input, nil)
}

func (a *hashAudit) hasChecks(member string) bool {
	return len(a.specs[member]) != 0 || len(a.trees[member]) != 0
}

func (a *hashAudit) checkAt(ctx context.Context, member string, size int64, logicalAt io.ReaderAt) error {
	if !a.hasChecks(member) {
		return nil
	}
	if a.images[member].Sparse {
		decoded, err := sparse.OpenReaderAt(ctx, logicalAt, size)
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if err != nil || decoded == nil {
			for _, index := range a.indices[member] {
				a.report.Entries[index].Reason = "无法读取 Sparse 块结构"
			}
			for _, tree := range a.trees[member] {
				a.report.Entries[tree.index].Reason = "无法读取 Sparse 块结构"
			}
			return nil
		}
		size, logicalAt = decoded.Size(), decoded
	}
	return a.checkLogical(ctx, member, size, io.NewSectionReader(logicalAt, 0, size), logicalAt)
}

func (a *hashAudit) checkLogical(ctx context.Context, member string, size int64, logical io.Reader, logicalAt io.ReaderAt) error {
	results, err := avb.CheckHashes(ctx, logical, size, a.specs[member])
	if err != nil {
		return err
	}
	for i, index := range a.indices[member] {
		a.report.Entries[index].HashResult = results[i]
	}
	for _, tree := range a.trees[member] {
		limit := size
		if tree.footerLimit > 0 {
			limit = min(limit, int64(tree.footerLimit))
		}
		result, err := avb.CheckHashtree(ctx, logicalAt, limit, tree.spec)
		if err != nil {
			return err
		}
		a.report.Entries[tree.index].HashResult = result
	}
	return nil
}
