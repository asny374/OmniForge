package avb

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"fmt"
	"io"
	"os"

	"omniforge/internal/core/apperr"
	"omniforge/internal/core/sparse"
)

type PartitionHashDetails struct {
	Kind                 string `json:"kind"`
	OriginalTreeBytes    uint64 `json:"originalTreeBytes,string"`
	ReplacementTreeBytes uint64 `json:"replacementTreeBytes,string"`
	Partition            string `json:"partition"`
	Algorithm            string `json:"algorithm"`
	OriginalBytes        uint64 `json:"originalBytes,string"`
	ReplacementBytes     uint64 `json:"replacementBytes,string"`
	OriginalDigest       string `json:"originalDigest"`
	ReplacementDigest    string `json:"replacementDigest"`
	PayloadSHA256        string `json:"payloadSha256"`
	Sparse               bool   `json:"sparse"`
	FooterVerified       bool   `json:"footerVerified"`
}

type partitionHashUpdate struct {
	childSHA  string
	partition string
	payload   string
}

// SignWithPartitionHash updates one hash or hashtree in standalone Raw vbmeta.
// Tree updates require a signed Raw partition with its verified tree attached.
func SignWithPartitionHash(ctx context.Context, source, partition, payload, keyPath, fingerprint, output string, report func(float64, string)) (SignResult, error) {
	if partition == "" || payload == "" {
		return SignResult{}, apperr.New(apperr.CodeInvalidPath, "请选择要更新摘要的分区和替换镜像。", "")
	}
	return signStandalone(ctx, source, keyPath, fingerprint, output, &partitionHashUpdate{partition: partition, payload: payload}, report)
}

// SupportsPartitionHashUpdate uses the same descriptor requirements as signing.
func SupportsPartitionHashUpdate(meta Metadata, partition string) bool {
	_, err := findPartitionHash(meta, partition)
	return err == nil
}

func findPartitionHash(meta Metadata, partition string) (HashDescriptor, error) {
	var spec *HashDescriptor
	for _, desc := range meta.Descriptors {
		if desc.Partition != partition {
			continue
		}
		if spec != nil || desc.Kind != "hash" || desc.Hash == nil {
			return HashDescriptor{}, apperr.New(apperr.CodeAVBDescriptorFailed, "分区需要有唯一的哈希描述符，且不能同时使用哈希树或委派链。", partition)
		}
		spec = desc.Hash
	}
	if spec == nil {
		return HashDescriptor{}, apperr.New(apperr.CodeAVBDescriptorFailed, "独立 vbmeta 未找到所选分区的哈希描述符。", partition)
	}
	algorithm := imageHashAlgorithm(spec.Algorithm)
	if algorithm == 0 || len(spec.Digest) != algorithm.Size() {
		return HashDescriptor{}, apperr.New(apperr.CodeAVBDescriptorFailed, "仅支持具有完整 SHA-256 或 SHA-512 摘要的描述符。", partition)
	}
	return *spec, nil
}

func preparePartitionHash(ctx context.Context, original standaloneImage, update partitionHashUpdate, progress func(float64, string)) (*PartitionHashDetails, []byte, error) {
	for _, desc := range original.info.Descriptors {
		if desc.Partition == update.partition && desc.Kind == "hashtree" {
			return preparePartitionTree(ctx, original, update, progress)
		}
	}
	spec, err := findPartitionHash(original.info, update.partition)
	if err != nil {
		return nil, nil, err
	}
	file, err := os.Open(update.payload)
	if err != nil {
		return nil, nil, apperr.Wrap(apperr.CodeInvalidPath, "无法打开替换分区镜像。", update.payload, err)
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil || !info.Mode().IsRegular() || info.Size() <= 0 {
		return nil, nil, apperr.Wrap(apperr.CodeInvalidPath, "请选择非空的替换分区镜像。", update.payload, err)
	}
	progress(20, "正在读取替换分区的逻辑数据")
	sparseImage, err := sparse.OpenReaderAt(ctx, file, info.Size())
	if err != nil {
		return nil, nil, apperr.Wrap(apperr.CodeCorruptedInput, "无法读取替换分区的 Sparse 结构。", update.payload, err)
	}
	var logical io.ReaderAt = file
	payloadBytes := info.Size()
	if sparseImage != nil {
		logical, payloadBytes = sparseImage, sparseImage.Size()
	}
	embedded, err := ReadImageMetadata(logical, payloadBytes)
	if err != nil || embedded.Kind == "vbmeta" {
		return nil, nil, apperr.Wrap(apperr.CodeAVBDescriptorFailed, "替换镜像应为分区内容或带有有效哈希 Footer 的分区。", update.payload, err)
	}
	oldBytes, oldDigest := spec.ImageBytes, hex.EncodeToString(spec.Digest)
	specs := []HashDescriptor{spec}
	if embedded.Footer != nil {
		footerHash, err := findPartitionHash(*embedded.Metadata, update.partition)
		if err != nil || embedded.Metadata.SignatureStatus != "valid" ||
			footerHash.ImageBytes != embedded.Footer.OriginalBytes || embedded.Footer.OriginalBytes == 0 {
			return nil, nil, apperr.Wrap(apperr.CodeAVBDescriptorFailed, "替换镜像的哈希 Footer 无法对应该分区或签名无效。", update.payload, err)
		}
		payloadBytes = int64(embedded.Footer.OriginalBytes)
		specs = append(specs, footerHash)
	}
	if payloadBytes <= 0 {
		return nil, nil, apperr.New(apperr.CodeInvalidPath, "替换分区的有效内容为空。", update.payload)
	}
	specs[0].ImageBytes = uint64(payloadBytes)
	payloadSHA := sha256.New()
	counter := &imageDigestProgress{total: payloadBytes, report: func(ratio float64) {
		progress(24+30*ratio, "正在流式核对替换分区并计算新摘要")
	}}
	reader := io.TeeReader(io.NewSectionReader(logical, 0, payloadBytes), io.MultiWriter(payloadSHA, counter))
	hashes, err := CheckHashes(ctx, reader, payloadBytes, specs)
	if err != nil {
		return nil, nil, err
	}
	if embedded.Footer != nil && hashes[1].Status != "match" {
		return nil, nil, apperr.New(apperr.CodeAVBDescriptorFailed, "替换镜像的内容与内嵌哈希 Footer 不一致。", update.payload)
	}
	current, err := os.Stat(update.payload)
	if err != nil || !os.SameFile(info, current) || current.Size() != info.Size() || !current.ModTime().Equal(info.ModTime()) {
		return nil, nil, apperr.Wrap(apperr.CodeCorruptedInput, "替换镜像在核对期间发生变化。", update.payload, err)
	}
	digest, err := hex.DecodeString(hashes[0].Actual)
	if err != nil || len(digest) != len(spec.Digest) {
		return nil, nil, fmt.Errorf("无法生成该分区的 AVB 摘要")
	}
	return &PartitionHashDetails{
		Kind:      "hash",
		Partition: update.partition, Algorithm: spec.Algorithm, OriginalBytes: oldBytes,
		ReplacementBytes: uint64(payloadBytes), OriginalDigest: oldDigest, ReplacementDigest: hashes[0].Actual,
		PayloadSHA256: fmt.Sprintf("%x", payloadSHA.Sum(nil)), Sparse: sparseImage != nil, FooterVerified: embedded.Footer != nil,
	}, updateHashDescriptor(original.descriptors, update.partition, uint64(payloadBytes), digest), nil
}

// updateHashDescriptor operates only on descriptors already validated by the
// parser and changes exactly the chosen descriptor's length and digest.
func updateHashDescriptor(original []byte, partition string, imageBytes uint64, digest []byte) []byte {
	data := bytes.Clone(original)
	for offset := 0; offset < len(data); {
		size := int(u64(data[offset+8:]))
		if u64(data[offset:]) == 2 {
			desc := data[offset+16 : offset+16+size]
			nameEnd := 116 + int(u32(desc[40:]))
			if string(desc[116:nameEnd]) == partition {
				binary.BigEndian.PutUint64(desc, imageBytes)
				digestStart := nameEnd + int(u32(desc[44:]))
				copy(desc[digestStart:], digest)
				break
			}
		}
		offset += 16 + size
	}
	return data
}
