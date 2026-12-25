package avb

import (
	"bytes"
	"context"
	"crypto/rsa"
	"fmt"
	"omniforge/internal/core/apperr"
)

// SignWithChainKey pins both public keys. Only the selected chain key is replaced.
func SignWithChainKey(ctx context.Context, source, partition, payload, childSHA, keyPath, fingerprint, output string, report func(float64, string)) (SignResult, error) {
	if partition == "" || len(childSHA) != 64 {
		return SignResult{}, apperr.New(apperr.CodeInvalidPath, "请选择链式分区和可信子公钥。", partition)
	}
	return signStandalone(ctx, source, keyPath, fingerprint, output, &partitionHashUpdate{partition: partition, payload: payload, childSHA: childSHA}, report)
}

func chainTarget(meta Metadata, name string) (Descriptor, error) {
	var target Descriptor
	locations := map[uint32]bool{meta.RollbackLocation: true}
	for _, d := range meta.Descriptors {
		if d.Kind == "chain" {
			if d.RollbackLocation == nil || *d.RollbackLocation == 0 || locations[*d.RollbackLocation] {
				return Descriptor{}, fmt.Errorf("链式分区回滚位置为零或重复")
			}
			locations[*d.RollbackLocation] = true
		}
		if d.Partition == name {
			if d.Kind != "chain" || target.Kind != "" {
				return Descriptor{}, fmt.Errorf("目标分区重复或描述符类型冲突")
			}
			target = d
		}
	}
	if target.PublicKeySHA256 == "" {
		return Descriptor{}, fmt.Errorf("未找到链公钥")
	}
	return target, nil
}

// CheckChainRotation limits chain key rotation to a new signing key on the same child policy.
func CheckChainRotation(parent Metadata, name string, old, next Metadata) error {
	d, err := chainTarget(parent, name)
	if err != nil {
		return err
	}
	if old.SignatureStatus != "valid" || next.SignatureStatus != "valid" || old.PublicKeySHA256 != d.PublicKeySHA256 || next.PublicKeySHA256 == d.PublicKeySHA256 {
		return fmt.Errorf("原链或替换子镜像的签名不符合换钥条件")
	}
	if next.Flags != 0 || next.RollbackIndex < old.RollbackIndex || old.RollbackLocation != next.RollbackLocation || (next.RollbackLocation != 0 && next.RollbackLocation != *d.RollbackLocation) {
		return fmt.Errorf("验证标志或回滚参数不兼容")
	}
	if next.Algorithm != old.Algorithm || next.descriptorFingerprint != old.descriptorFingerprint {
		return fmt.Errorf("子镜像算法或描述符发生变化，请核对分区归属并使用独立签名")
	}
	for _, desc := range next.Descriptors {
		if desc.Kind == "chain" {
			return fmt.Errorf("不支持嵌套链")
		}
	}
	return nil
}

func prepareChain(ctx context.Context, original standaloneImage, update partitionHashUpdate, signer string) (*PartitionHashDetails, []byte, error) {
	fail := func(msg string) (*PartitionHashDetails, []byte, error) {
		return nil, nil, apperr.New(apperr.CodeAVBDescriptorFailed, msg, update.partition)
	}
	if original.info.SignatureStatus != "valid" || original.info.PublicKeySHA256 != signer {
		return fail("请使用与已签上级 vbmeta 匹配的私钥。")
	}
	target, err := chainTarget(original.info, update.partition)
	if err != nil {
		return fail(err.Error())
	}
	child, err := readStandalone(ctx, update.payload)
	if err != nil {
		return nil, nil, apperr.Wrap(apperr.CodeAVBDescriptorFailed, "请选择已签名的独立 Raw 子 vbmeta。", update.payload, err)
	}
	if child.info.SignatureStatus != "valid" || child.info.PublicKeySHA256 != update.childSHA {
		return fail("子 vbmeta 签名无效或与所选可信子公钥不符。")
	}
	if child.info.Flags != 0 || child.info.RollbackLocation != 0 && child.info.RollbackLocation != *target.RollbackLocation {
		return fail("子 vbmeta 验证标志或回滚位置与链式分区不兼容。")
	}
	for _, d := range child.info.Descriptors {
		if d.Kind == "chain" {
			return fail("暂不支持嵌套链式分区。")
		}
	}
	h := child.blocks.header
	pub, _ := section(child.blocks.aux, u64(h[64:]), u64(h[72:]))
	n, ok := avbModulus(pub, u32(pub))
	if !ok || !bytes.Equal(pub, encodePublicKey(&rsa.PublicKey{N: n, E: 65537})) {
		return fail("子公钥编码无效。")
	}
	if target.PublicKeySHA256 == update.childSHA {
		return fail("上级链公钥已经与子镜像一致。")
	}
	data := bytes.Clone(original.descriptors)
	for rest := data; len(rest) > 0; {
		size := 16 + int(u64(rest[8:]))
		body := rest[16:size]
		if u64(rest) == 4 {
			start := 76 + int(u32(body[4:]))
			if string(body[76:start]) == update.partition {
				length := int(u32(body[8:]))
				if length != len(pub) {
					return fail("当前仅支持相同 RSA 位数的链公钥更新。")
				}
				copy(body[start:start+length], pub)
				return &PartitionHashDetails{Kind: "chain", Partition: update.partition, Algorithm: child.info.Algorithm, OriginalDigest: target.PublicKeySHA256, ReplacementDigest: update.childSHA, OriginalBytes: uint64(length), ReplacementBytes: uint64(len(pub)), PayloadSHA256: child.sha256}, data, nil
			}
		}
		rest = rest[size:]
	}
	return fail("未找到链式分区。")
}
