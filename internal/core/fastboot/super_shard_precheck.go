package fastboot

import (
	"context"
	"io"
	"math"

	"omniforge/internal/core/sparse"
)

func (group *superShardGroup) replacementInputs(updates map[string]preparedReplacement) ([]sparse.Shard, int64, string) {
	inputs := make([]sparse.Shard, 0, len(group.inputs))
	var total int64
	for _, src := range group.inputs {
		if update, replaced := updates[src.Name]; replaced {
			src.Bytes = update.change.NewBytes
			src.Source = io.NewSectionReader(update.file, 0, src.Bytes)
		}
		if src.Bytes > math.MaxInt64-total {
			return nil, 0, "拟导出的分片总大小超出支持范围。"
		}
		total += src.Bytes
		inputs = append(inputs, src)
	}
	return inputs, total, ""
}

func (group *superShardGroup) inspectReplacementPair(ctx context.Context, updates map[string]preparedReplacement, checkFilesystems bool) (superFilesystemSnapshot, superFilesystemSnapshot, error) {
	var original, proposed superFilesystemSnapshot
	var err error
	original.super, original.partitions, err = group.inspectInputs(ctx, group.inputs, group.staged, checkFilesystems)
	if err != nil {
		return original, proposed, err
	}
	inputs, total, issue := group.replacementInputs(updates)
	if issue != "" {
		proposed.super = SuperInspection{Member: group.member, Issue: issue}
		return original, proposed, nil
	}
	proposed.super, proposed.partitions, err = group.inspectInputs(ctx, inputs, total, checkFilesystems)
	return original, proposed, err
}
