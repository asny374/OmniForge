package avb

import (
	"bufio"
	"bytes"
	"context"
	"crypto"
	_ "crypto/sha1"
	"encoding/hex"
	"io"
	"math/bits"
)

type HashtreeDescriptor struct {
	HashDescriptor
	Version       uint32 `json:"version"`
	TreeOffset    uint64 `json:"treeOffset,string"`
	TreeBytes     uint64 `json:"treeBytes,string"`
	DataBlockSize uint32 `json:"dataBlockSize"`
	HashBlockSize uint32 `json:"hashBlockSize"`
	FECRoots      uint32 `json:"fecRoots,omitempty"`
	FECOffset     uint64 `json:"fecOffset,string,omitempty"`
	FECBytes      uint64 `json:"fecBytes,string,omitempty"`
	Flags         uint32 `json:"flags,omitempty"`
}

func treeAlgorithm(name string) crypto.Hash {
	if name == "sha1" {
		return crypto.SHA1
	}
	return imageHashAlgorithm(name)
}

// Levels are returned from leaves to root, in reverse of their disk order.
// Each digest occupies a power-of-two slot, including SHA-1's 32-byte slot.
func treeLevels(length, block uint64, algorithm crypto.Hash) (levels []uint64, total, slot uint64) {
	slot = uint64(1) << bits.Len(uint(algorithm.Size()-1))
	perBlock := block / slot
	for length > block {
		inputBlocks := (length-1)/block + 1
		length = ((inputBlocks-1)/perBlock + 1) * block
		levels = append(levels, length)
		total += length
	}
	return levels, total, slot
}

// CheckHashtree compares each stored level to hashes of its input blocks and
// anchors the top level in the root digest recorded in vbmeta. It does not
// interpret FEC or claim that the device accepts the signing key.
func CheckHashtree(ctx context.Context, image io.ReaderAt, size int64, spec HashtreeDescriptor) (HashResult, error) {
	return checkHashtree(ctx, image, size, spec, nil)
}

func checkHashtree(ctx context.Context, image io.ReaderAt, size int64, spec HashtreeDescriptor, progress func(float64)) (HashResult, error) {
	result := HashResult{Status: "unchecked", Expected: hex.EncodeToString(spec.Digest)}
	if len(spec.Digest) == 0 {
		result.Reason = "描述符使用设备端持久化根摘要"
		return result, nil
	}
	algorithm := treeAlgorithm(spec.Algorithm)
	if algorithm == 0 {
		result.Reason = "哈希树算法暂未支持"
		return result, nil
	}
	block := uint64(spec.HashBlockSize)
	if spec.Version != 1 || spec.DataBlockSize != spec.HashBlockSize ||
		block < 512 || block > 64*1024 || block&(block-1) != 0 {
		result.Reason = "暂不支持该 dm-verity 版本或块大小组合"
		return result, nil
	}
	result.Status = "mismatch"
	if len(spec.Digest) != algorithm.Size() || spec.ImageBytes == 0 {
		result.Reason = "哈希树描述符的根摘要长度或数据长度无效"
		return result, nil
	}
	if size < 0 || spec.ImageBytes > uint64(size) || spec.TreeOffset > uint64(size) ||
		spec.TreeBytes > uint64(size)-spec.TreeOffset ||
		(spec.TreeBytes > 0 && spec.TreeOffset < spec.ImageBytes) {
		result.Reason = "数据或哈希树范围超出镜像，或两者发生重叠"
		return result, nil
	}
	if spec.TreeBytes == 0 && spec.ImageBytes > block {
		result.Status, result.Reason = "unchecked", "镜像未存放哈希树"
		return result, nil
	}
	levels, total, slot := treeLevels(spec.ImageBytes, block, algorithm)
	if spec.TreeBytes != total {
		result.Reason = "存储的哈希树大小不符合描述符"
		return result, nil
	}
	if spec.TreeBytes > 0 {
		var marker [8]byte
		if _, err := image.ReadAt(marker[:], int64(spec.TreeOffset)); err != nil {
			return result, err
		}
		if string(marker[:]) == "ZeRoHaSH" {
			result.Status, result.Reason = "unchecked", "镜像中的哈希树标记为待重建"
			return result, nil
		}
	}
	digest := make([]byte, 0, algorithm.Size())
	hasher := algorithm.New()
	saltedHash := func(data []byte) []byte {
		hasher.Reset()
		_, _ = hasher.Write(spec.Salt)
		_, _ = hasher.Write(data)
		return hasher.Sum(digest[:0])
	}
	dataBlock := make([]byte, int(block))
	if err := ctx.Err(); err != nil {
		return result, err
	}
	rootOffset, rootBytes := spec.TreeOffset, block
	if len(levels) == 0 {
		rootOffset, rootBytes = 0, spec.ImageBytes
	}
	if _, err := image.ReadAt(dataBlock[:rootBytes], int64(rootOffset)); err != nil {
		return result, err
	}
	rootDigest := saltedHash(dataBlock)
	rootMatches := bytes.Equal(rootDigest, spec.Digest)
	result.Actual = hex.EncodeToString(rootDigest)

	expected, stored := make([]byte, int(block)), make([]byte, int(block))
	input := bufio.NewReaderSize(bytes.NewReader(nil), 256*1024)
	onDisk := bufio.NewReaderSize(bytes.NewReader(nil), 128*1024)
	inputOffset, inputSize := uint64(0), spec.ImageBytes
	levelOffset := spec.TreeOffset + spec.TreeBytes
	for _, levelSize := range levels {
		levelOffset -= levelSize
		input.Reset(io.NewSectionReader(image, int64(inputOffset), int64(inputSize)))
		onDisk.Reset(io.NewSectionReader(image, int64(levelOffset), int64(levelSize)))
		remaining := inputSize
		for verified := uint64(0); verified < levelSize; verified += block {
			if err := ctx.Err(); err != nil {
				return result, err
			}
			clear(expected)
			for pos := uint64(0); pos < block && remaining > 0; pos += slot {
				if err := ctx.Err(); err != nil {
					return result, err
				}
				n := min(remaining, block)
				if _, err := io.ReadFull(input, dataBlock[:n]); err != nil {
					return result, err
				}
				clear(dataBlock[n:])
				copy(expected[pos:pos+slot], saltedHash(dataBlock))
				remaining -= n
			}
			if _, err := io.ReadFull(onDisk, stored); err != nil {
				return result, err
			}
			if !bytes.Equal(expected, stored) {
				result.Reason = "重算的块摘要与镜像中存储的哈希树不一致"
				return result, nil
			}
			if progress != nil && inputOffset == 0 && verified%(32*block) == 0 {
				progress(float64(inputSize-remaining) / float64(inputSize))
			}
		}
		inputOffset, inputSize = levelOffset, levelSize
	}
	if !rootMatches {
		result.Reason = "镜像哈希树的根摘要与 vbmeta 声明不一致"
		return result, nil
	}
	result.Status = "match"
	return result, nil
}
