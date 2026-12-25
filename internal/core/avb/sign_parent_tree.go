package avb

import (
	"bytes"
	"context"
	"encoding/hex"
	"fmt"

	"omniforge/internal/core/apperr"
)

func partitionTree(meta Metadata, name string) (*HashtreeDescriptor, error) {
	if meta.treeUpdateBlocked {
		return nil, fmt.Errorf("vbmeta 含内核命令行或其他无法同步的描述符")
	}
	var tree *HashtreeDescriptor
	for _, desc := range meta.Descriptors {
		if desc.Partition != name {
			continue
		}
		if tree != nil || desc.Hashtree == nil {
			return nil, fmt.Errorf("目标分区的描述符类型冲突或存在重复条目")
		}
		tree = desc.Hashtree
	}
	if tree == nil {
		return nil, fmt.Errorf("未找到目标分区的哈希树描述符")
	}
	if err := validateTreeSpec(*tree); err != nil {
		return nil, err
	}
	return tree, nil
}

// TreeUpdateTarget locates the parent descriptor eligible for a P1 repair. The caller
// must also verify the replacement's stored tree against its own signed root.
func TreeUpdateTarget(parent Metadata, name string, child Metadata, footer Footer) (*HashtreeDescriptor, error) {
	before, err := partitionTree(parent, name)
	if err != nil {
		return nil, err
	}
	if child.SignatureStatus != "valid" {
		return nil, fmt.Errorf("替换分区内嵌的 vbmeta 签名无效")
	}
	after, err := partitionTree(child, name)
	if err != nil {
		return nil, err
	}
	if err := validateTreeTemplate(child, footer, *after); err != nil {
		return nil, err
	}
	if before.Algorithm != after.Algorithm || !bytes.Equal(before.Salt, after.Salt) || before.Flags != after.Flags {
		return nil, fmt.Errorf("替换分区的哈希算法、盐值或验证标志与上级 vbmeta 不一致")
	}
	return before, nil
}

func preparePartitionTree(ctx context.Context, original standaloneImage, update partitionHashUpdate, progress func(float64, string)) (*PartitionHashDetails, []byte, error) {
	progress(20, "正在校验替换分区的哈希树 Footer")
	child, err := readHashFooter(ctx, update.payload, func(ratio float64) {
		progress(20+34*ratio, "正在逐层复算替换分区的哈希树并核对根摘要")
	})
	if err != nil {
		return nil, nil, apperr.Wrap(apperr.CodeAVBDescriptorFailed, "需要带有效哈希树 Footer 的 Raw 或 Sparse 分区。"+err.Error(), update.payload, err)
	}
	before, err := TreeUpdateTarget(original.info, update.partition, child.info, child.footer)
	if err != nil {
		return nil, nil, apperr.Wrap(apperr.CodeAVBDescriptorFailed, "无法同步上级哈希树。"+err.Error(), update.partition, err)
	}
	after := child.tree
	details := &PartitionHashDetails{
		Kind: "hashtree", Partition: update.partition, Algorithm: after.Algorithm,
		OriginalBytes: before.ImageBytes, ReplacementBytes: after.ImageBytes,
		OriginalTreeBytes: before.TreeBytes, ReplacementTreeBytes: after.TreeBytes,
		OriginalDigest: hex.EncodeToString(before.Digest), ReplacementDigest: child.content.Actual,
		Sparse: child.sparse, PayloadSHA256: child.payloadSHA, FooterVerified: true,
	}
	return details, updateTreeDescriptor(original.descriptors, update.partition, *after), nil
}
