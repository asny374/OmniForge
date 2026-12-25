package avb

import (
	"bufio"
	"bytes"
	"context"
	"encoding/binary"
	"fmt"
	"io"
	"os"
)

func validateTreeSpec(spec HashtreeDescriptor) error {
	if spec.FECRoots != 0 || spec.FECOffset != 0 || spec.FECBytes != 0 {
		return fmt.Errorf("模板带有 FEC 纠错数据，暂不支持重建")
	}
	if spec.Version != 1 || spec.DataBlockSize != 4096 || spec.HashBlockSize != 4096 {
		return fmt.Errorf("哈希树签名要求 dm-verity v1 和 4096 字节数据块与哈希块")
	}
	algorithm := treeAlgorithm(spec.Algorithm)
	if algorithm == 0 || len(spec.Digest) != algorithm.Size() {
		return fmt.Errorf("模板需要可读取的 SHA-1、SHA-256 或 SHA-512 根摘要")
	}
	_, total, _ := treeLevels(spec.ImageBytes, uint64(spec.DataBlockSize), algorithm)
	if spec.ImageBytes == 0 || spec.ImageBytes%4096 != 0 || spec.TreeOffset != spec.ImageBytes || total != spec.TreeBytes {
		return fmt.Errorf("哈希树位置或长度与分区数据不一致")
	}
	return nil
}

func validateTreeTemplate(meta Metadata, footer Footer, spec HashtreeDescriptor) error {
	if err := validateTreeSpec(spec); err != nil {
		return err
	}
	if spec.ImageBytes != uint64(roundAVBBlock(int64(footer.OriginalBytes))) ||
		spec.TreeOffset > footer.VBMetaOffset ||
		spec.TreeBytes != footer.VBMetaOffset-spec.TreeOffset {
		return fmt.Errorf("哈希树、数据与 vbmeta 的位置不符合连续 Raw 布局")
	}
	if meta.treeUpdateBlocked || len(meta.Descriptors) != 1 {
		return fmt.Errorf("哈希树模板还含有无法同步的描述符")
	}
	return nil
}

// buildFooterTree appends each level to its final location. The next pass
// reads the preceding level from disk, keeping memory independent of image size.
func buildFooterTree(ctx context.Context, out *os.File, original HashtreeDescriptor, dataBytes, capacity int64, progress func(float64, string)) (HashtreeDescriptor, error) {
	spec := original
	spec.ImageBytes = uint64(roundAVBBlock(dataBytes))
	spec.TreeOffset = spec.ImageBytes
	algorithm := treeAlgorithm(spec.Algorithm)
	block := uint64(spec.DataBlockSize)
	levels, total, slot := treeLevels(spec.ImageBytes, block, algorithm)
	if int64(spec.ImageBytes) > capacity-2*avbRawBlockBytes || int64(total) > capacity-2*avbRawBlockBytes-int64(spec.ImageBytes) {
		return spec, fmt.Errorf("新哈希树与签名元数据超过模板分区容量")
	}
	spec.TreeBytes = total
	if err := out.Truncate(int64(spec.ImageBytes)); err != nil {
		return spec, err
	}
	hasher := algorithm.New()
	digest := make([]byte, 0, algorithm.Size())
	hashBlock := func(data []byte) []byte {
		hasher.Reset()
		_, _ = hasher.Write(spec.Salt)
		_, _ = hasher.Write(data)
		return hasher.Sum(digest[:0])
	}
	input := make([]byte, block)
	hashes := make([]byte, block)
	offset, length := uint64(0), spec.ImageBytes
	writeAt := spec.TreeOffset + total
	var generated uint64
	reader := bufio.NewReaderSize(out, 256<<10)
	for _, levelSize := range levels {
		writeAt -= levelSize
		reader.Reset(io.NewSectionReader(out, int64(offset), int64(length)))
		for pos, remaining := uint64(0), length; pos < levelSize; pos += block {
			if err := ctx.Err(); err != nil {
				return spec, err
			}
			clear(hashes)
			for index := uint64(0); index < block && remaining > 0; index += slot {
				if _, err := io.ReadFull(reader, input); err != nil {
					return spec, err
				}
				copy(hashes[index:], hashBlock(input))
				remaining -= block
			}
			if _, err := out.WriteAt(hashes, int64(writeAt+pos)); err != nil {
				return spec, err
			}
			if pos%(32*block) == 0 {
				progress(56+18*float64(generated+pos)/float64(total), "正在逐层生成分区哈希树")
			}
		}
		offset, length = writeAt, levelSize
		generated += levelSize
	}
	if _, err := out.ReadAt(input, int64(offset)); err != nil {
		return spec, err
	}
	spec.Digest = hashBlock(input)
	return spec, ctx.Err()
}

// The caller has checked all record boundaries and the target is unique.
// Preserve unrelated partitions, properties, flags and salt.
func updateTreeDescriptor(original []byte, partition string, spec HashtreeDescriptor) []byte {
	updated := bytes.Clone(original)
	for data := updated; len(data) > 0; data = data[16+u64(data[8:]):] {
		if u64(data) != 1 {
			continue
		}
		body := data[16 : 16+u64(data[8:])]
		nameEnd := 164 + int(u32(body[88:]))
		if string(body[164:nameEnd]) != partition {
			continue
		}
		binary.BigEndian.PutUint64(body[4:], spec.ImageBytes)
		binary.BigEndian.PutUint64(body[12:], spec.TreeOffset)
		binary.BigEndian.PutUint64(body[20:], spec.TreeBytes)
		digestStart := nameEnd + int(u32(body[92:]))
		copy(body[digestStart:], spec.Digest)
		break
	}
	return updated
}
