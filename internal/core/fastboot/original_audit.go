package fastboot

import (
	"bufio"
	"context"
	"fmt"
	"io"
	"os"
	"path"
	"strings"

	"omniforge/internal/core/apperr"
	"omniforge/internal/core/imgengine"
	"omniforge/internal/core/precheck"
	"omniforge/internal/core/sparse"
	"omniforge/internal/core/superimage"
	"omniforge/internal/core/sysinfo"
)

type OriginalInspection struct {
	Content    HashAuditReport
	Super      []SuperInspection
	Partitions []PartitionInspection
}

type SuperInspection struct {
	Member string
	Shards []string
	Slots  []superimage.SlotInspection
	Issue  string
}

type PartitionInspection struct {
	Member     string                            `json:"member"`
	Slot       *uint32                           `json:"slot,omitempty"`
	Partition  string                            `json:"partition,omitempty"`
	Filesystem string                            `json:"filesystem,omitempty"`
	Issue      string                            `json:"issue,omitempty"`
	Checks     *precheck.PartitionPrecheckReport `json:"checks,omitempty"`
}

// AuditOriginal collects AVB, super and filesystem metadata in the same
// fingerprint-verified archive pass.
func AuditOriginal(ctx context.Context, preview Preview, scratch string, progress func(int)) (OriginalInspection, error) {
	audit := newHashAudit(preview.Images, preview.AVB, scratch)
	result := OriginalInspection{Super: []SuperInspection{}, Partitions: []PartitionInspection{}}
	groups, groupByMember := planSuperShards(preview)
	for _, group := range groups {
		defer group.close()
	}
	scanProgress := progress
	if progress != nil && len(groups) != 0 {
		scanProgress = func(percent int) { progress(percent * 80 / 100) }
	}
	members := make(map[string]Image, len(preview.Images))
	for _, image := range preview.Images {
		members[image.Member] = image
	}
	report, err := audit.run(ctx, preview, scanProgress, func(ctx context.Context, member string, size int64, body io.Reader) error {
		image, found := members[member]
		if !found {
			return audit.check(ctx, member, size, body)
		}
		if size != image.Bytes {
			return changedArchive(preview.Source)
		}
		delete(members, member)
		if group := groupByMember[member]; group != nil {
			return audit.stageSuperShard(ctx, group, image, body)
		}
		return audit.inspectOriginalMember(ctx, image, body, &result)
	})
	if err != nil {
		return OriginalInspection{}, err
	}
	if len(members) != 0 {
		return OriginalInspection{}, changedArchive(preview.Source)
	}
	for i, group := range groups {
		if err := ctx.Err(); err != nil {
			return OriginalInspection{}, err
		}
		if progress != nil {
			progress(80 + i*20/len(groups))
		}
		item, partitions, err := group.inspect(ctx)
		if err != nil {
			return OriginalInspection{}, err
		}
		result.Super = append(result.Super, item)
		result.Partitions = append(result.Partitions, partitions...)
	}
	result.Content = report
	return result, nil
}

func (a *hashAudit) inspectOriginalMember(ctx context.Context, image Image, body io.Reader, result *OriginalInspection) error {
	isSuper := strings.EqualFold(image.Name, "super.img")
	entry := PartitionInspection{Member: image.Member, Partition: strings.TrimSuffix(image.Name, path.Ext(image.Name))}
	skip := func(reason string) error {
		entry.Issue = reason
		result.Partitions = append(result.Partitions, entry)
		if isSuper {
			result.Super = append(result.Super, SuperInspection{Member: image.Member, Issue: reason})
		}
		return a.check(ctx, image.Member, image.Bytes, body)
	}
	if image.FormatIssue {
		return skip("镜像容器文件头无法读取。")
	}
	if !isSuper && !image.Sparse {
		const probeBytes = 1536
		input := bufio.NewReaderSize(body, probeBytes)
		header, err := input.Peek(probeBytes)
		if err != nil && err != io.EOF {
			return err
		}
		body = input
		entry.Filesystem = imgengine.FilesystemInHeader(header)
		if entry.Filesystem == "" {
			return skip("未识别到 ext4 或 EROFS 文件系统。")
		}
	}
	file, issue := openOriginalStage(a.scratch, image.Bytes)
	if issue != "" {
		return skip(issue)
	}
	defer os.Remove(file.Name())
	defer file.Close()
	written, err := io.Copy(file, body)
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if err != nil || written != image.Bytes {
		return apperr.Wrap(apperr.CodeStateSaveFailed, "暂存原包镜像失败，体检报告未更新。", image.Member, err)
	}
	if err := a.checkAt(ctx, image.Member, image.Bytes, file); err != nil {
		return err
	}
	if isSuper {
		item, partitions, err := inspectSuperOriginal(ctx, image.Member, file.Name(), true)
		if err != nil {
			return err
		}
		result.Super = append(result.Super, item)
		result.Partitions = append(result.Partitions, partitions...)
		return nil
	}

	var logical io.ReaderAt = file
	size := image.Bytes
	if image.Sparse {
		sparseImage, err := sparse.OpenReaderAt(ctx, file, size)
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if err != nil || sparseImage == nil {
			entry.Issue = "无法读取 Android Sparse 块结构。"
			result.Partitions = append(result.Partitions, entry)
			return nil
		}
		logical, size = sparseImage, sparseImage.Size()
	}
	entry = inspectOriginalPartition(ctx, entry, logical, size)
	result.Partitions = append(result.Partitions, entry)
	return ctx.Err()
}

func openOriginalStage(scratch string, size int64) (*os.File, string) {
	if space, err := sysinfo.QueryDiskSpace(scratch); err == nil && space.TotalBytes > 0 && space.FreeBytes < uint64(size) {
		return nil, fmt.Sprintf("工程位置的剩余空间不足。检查需要暂存 %d 字节，当前可用 %d 字节。", size, space.FreeBytes)
	}
	file, err := os.CreateTemp(scratch, ".fastboot-original-*.tmp")
	if err != nil {
		return nil, "无法在工程位置创建镜像检查临时文件。"
	}
	return file, ""
}

func inspectSuperOriginal(ctx context.Context, member, filename string, checkFilesystems bool) (SuperInspection, []PartitionInspection, error) {
	return inspectSuperSlots(ctx, member, checkFilesystems, func(visit func(*superimage.Image) error) ([]superimage.SlotInspection, error) {
		return superimage.InspectSlots(ctx, filename, visit)
	})
}

func inspectSuperSlots(ctx context.Context, member string, checkFilesystems bool, readSlots func(func(*superimage.Image) error) ([]superimage.SlotInspection, error)) (SuperInspection, []PartitionInspection, error) {
	item := SuperInspection{Member: member}
	var partitions []PartitionInspection
	var visit func(*superimage.Image) error
	if checkFilesystems {
		visit = func(image *superimage.Image) error {
			slot := image.Layout.Slot
			for _, part := range image.Layout.Partitions {
				if err := ctx.Err(); err != nil {
					return err
				}
				if part.SizeBytes == 0 {
					continue
				}
				entry := PartitionInspection{Member: member, Slot: &slot, Partition: part.Name, Issue: part.Unavailable}
				if part.Unavailable == "" {
					view, err := image.OpenPartition(part.Name)
					if err != nil {
						entry.Issue = apperr.AsError(err).UserMessage
					} else {
						entry = inspectOriginalPartition(ctx, entry, view, view.Size())
					}
				}
				partitions = append(partitions, entry)
			}
			return ctx.Err()
		}
	}
	slots, err := readSlots(visit)
	if ctx.Err() != nil {
		return SuperInspection{}, nil, ctx.Err()
	}
	if err != nil {
		item.Issue = apperr.AsError(err).UserMessage
		if checkFilesystems {
			partitions = append(partitions, PartitionInspection{Member: member, Issue: item.Issue})
		}
		return item, partitions, nil
	}
	for _, slot := range slots {
		if slot.Layout != nil {
			slot.Layout.SourcePath = member
		} else if checkFilesystems {
			partitions = append(partitions, PartitionInspection{Member: member, Slot: &slot.Slot, Issue: slot.Issue})
		}
	}
	if checkFilesystems && len(partitions) == 0 {
		partitions = append(partitions, PartitionInspection{Member: member, Issue: "可读槽位没有非空逻辑分区。"})
	}
	item.Slots = slots
	return item, partitions, nil
}

func inspectOriginalPartition(ctx context.Context, entry PartitionInspection, data io.ReaderAt, size int64) PartitionInspection {
	metadata, err := imgengine.ReadFilesystemMetadata(ctx, data, size, entry.Partition)
	entry.Filesystem = metadata.Context.Meta.FilesystemType
	switch {
	case err != nil:
		entry.Issue = fmt.Sprintf("无法完整读取文件系统节点或权限元数据。%v", err)
	case entry.Filesystem == "":
		entry.Issue = "未识别到 ext4 或 EROFS 文件系统。"
	default:
		checks := precheck.InspectOriginalPartition(&metadata.Context, metadata.Inventory)
		entry.Checks = &checks
	}
	return entry
}
