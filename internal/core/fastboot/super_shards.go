package fastboot

import (
	"cmp"
	"context"
	"fmt"
	"io"
	"math"
	"os"
	"path"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"omniforge/internal/core/apperr"
	"omniforge/internal/core/sparse"
	"omniforge/internal/core/superimage"
)

var superShardName = regexp.MustCompile(`^super(?:\.img\.([0-9]+)|_([0-9]+)\.img|\.([0-9]+)\.img)$`)

type numberedSuperShard struct {
	image  Image
	style  int
	number int
}

type superShardGroup struct {
	member string
	shards []numberedSuperShard
	issue  string
	total  int64
	staged int64
	stage  *os.File
	inputs []sparse.Shard
}

func planSuperShards(preview Preview) ([]*superShardGroup, map[string]*superShardGroup) {
	dirs := make(map[string]*superShardGroup)
	standalone := make(map[string]bool)
	byMember := make(map[string]*superShardGroup)
	var groups []*superShardGroup
	for _, image := range preview.Images {
		name := strings.ToLower(image.Name)
		dir := path.Dir(image.Member)
		if name == "super.img" {
			standalone[dir] = true
			continue
		}
		match := superShardName.FindStringSubmatch(name)
		if match == nil {
			continue
		}
		group := dirs[dir]
		if group == nil {
			group = &superShardGroup{member: path.Join(dir, "super.img")}
			dirs[dir] = group
			groups = append(groups, group)
		}
		shard := numberedSuperShard{image: image}
		for style, part := range match[1:] {
			if part == "" {
				continue
			}
			number, err := strconv.ParseUint(part, 10, 31)
			shard.style, shard.number = style, int(number)
			if err != nil {
				group.issue = "分片编号超出支持范围。"
			}
			break
		}
		group.shards = append(group.shards, shard)
		byMember[image.Member] = group
	}
	slices.SortFunc(groups, func(a, b *superShardGroup) int { return cmp.Compare(a.member, b.member) })
	for _, group := range groups {
		dir := path.Dir(group.member)
		if standalone[dir] {
			group.issue = "目录内同时有独立 super.img 和编号分片，无法自动确定分片归属。"
		} else if preview.superMaps[dir] || preview.superMaps[path.Dir(dir)] {
			group.issue = "发现 super_map 映射表，需依据映射确认分片版本和顺序。"
		}
		group.validate()
	}
	return groups, byMember
}

func (group *superShardGroup) validate() {
	slices.SortStableFunc(group.shards, func(a, b numberedSuperShard) int { return cmp.Compare(a.number, b.number) })
	if group.issue != "" {
		return
	}
	first := group.shards[0]
	if len(group.shards) < 2 || first.number > 1 {
		group.issue = "分片组缺少起始分片或只有一个成员。"
		return
	}
	for i, shard := range group.shards {
		switch {
		case shard.style != first.style:
			group.issue = "目录内使用多种分片命名，无法确定它们属于同一镜像。"
		case shard.number != first.number+i:
			group.issue = "分片编号缺失或重复。"
		case shard.image.FormatIssue || !shard.image.Sparse:
			group.issue = "分片容器损坏或并非 Android Sparse。"
		case shard.image.Bytes > math.MaxInt64-group.total:
			group.issue = "分片总大小超出支持范围。"
		}
		if group.issue != "" {
			return
		}
		group.total += shard.image.Bytes
	}
}

func (group *superShardGroup) close() {
	if group.stage != nil {
		_ = group.stage.Close()
		_ = os.Remove(group.stage.Name())
		group.stage = nil
	}
}

func (a *hashAudit) stageSuperShard(ctx context.Context, group *superShardGroup, image Image, body io.Reader) error {
	view, err := group.stageMember(ctx, a.scratch, image, body)
	if err != nil {
		return err
	}
	if view == nil {
		return a.check(ctx, image.Member, image.Bytes, body)
	}
	return a.checkAt(ctx, image.Member, image.Bytes, view)
}

func (group *superShardGroup) stageMember(ctx context.Context, scratch string, image Image, body io.Reader) (*io.SectionReader, error) {
	if group.issue != "" {
		return nil, nil
	}
	if group.stage == nil {
		group.stage, group.issue = openOriginalStage(scratch, group.total)
		if group.issue != "" {
			return nil, nil
		}
	}
	written, err := io.Copy(group.stage, body)
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	if err != nil || written != image.Bytes {
		return nil, apperr.Wrap(apperr.CodeStateSaveFailed, "暂存 super 分片失败。", image.Member, err)
	}
	view := io.NewSectionReader(group.stage, group.staged, written)
	group.inputs = append(group.inputs, sparse.Shard{Name: image.Member, Source: view, Bytes: written})
	group.staged += written
	return view, nil
}

func (group *superShardGroup) inspect(ctx context.Context) (SuperInspection, []PartitionInspection, error) {
	defer group.close()
	return group.inspectInputs(ctx, group.inputs, group.staged, true)
}

func (group *superShardGroup) inspectInputs(ctx context.Context, inputs []sparse.Shard, encodedBytes int64, checkFilesystems bool) (SuperInspection, []PartitionInspection, error) {
	members := make([]string, 0, len(group.shards))
	for _, shard := range group.shards {
		members = append(members, shard.image.Member)
	}
	var item SuperInspection
	var partitions []PartitionInspection
	var err error
	issue := group.issue
	if issue == "" {
		merged, openErr := sparse.OpenShards(ctx, inputs)
		if ctx.Err() != nil {
			return item, nil, ctx.Err()
		}
		if openErr == nil {
			item, partitions, err = inspectSuperSlots(ctx, group.member, checkFilesystems, func(visit func(*superimage.Image) error) ([]superimage.SlotInspection, error) {
				return superimage.InspectShardSlots(ctx, merged, group.member, encodedBytes, visit)
			})
		} else {
			issue = fmt.Sprintf("无法按逻辑地址合并分片。%v", openErr)
		}
	}
	if issue != "" {
		item = SuperInspection{Member: group.member, Issue: issue}
		if checkFilesystems {
			partitions = []PartitionInspection{{Member: group.member, Issue: issue}}
		}
	}
	item.Shards = members
	return item, partitions, err
}
