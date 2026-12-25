package imgengine

import (
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"fmt"
	"io"
	"math"
	"os"
	"path/filepath"
	"slices"

	"github.com/diskfs/go-diskfs/filesystem/ext4/crc"

	"omniforge/internal/core/apperr"
	"omniforge/internal/core/sparse"
	"omniforge/internal/core/superimage"
)

const (
	compositeSectorSize = 512
	superGeometryMagic  = 0x616c4467
	superGeometryBlock  = 4096
)

type CompositeSegment struct {
	OffsetBytes     int64  `json:"offsetBytes"`
	Format          string `json:"format"`
	Label           string `json:"label"`
	ExpectedBytes   int64  `json:"expectedBytes"`
	AvailableBytes  int64  `json:"availableBytes"`
	SuperDevices    int    `json:"superDevices,omitempty"`
	SuperPartitions int    `json:"superPartitions,omitempty"`
	SuperReadable   int    `json:"superReadable"`
}

func (s CompositeSegment) IsComplete() bool { return s.AvailableBytes == s.ExpectedBytes }

type CompositeScan struct {
	SourcePath   string             `json:"sourcePath"`
	SourceBytes  int64              `json:"sourceBytes"`
	SourceSHA256 string             `json:"sourceSha256"`
	Segments     []CompositeSegment `json:"segments"`
}

type CompositeExtract struct {
	ImagePath string           `json:"imagePath"`
	Segment   CompositeSegment `json:"segment"`
	SHA256    string           `json:"sha256"`
}

type CompositeTarget struct {
	Index      int
	OutputPath string
}

// ScanComposite looks for top-level ext4 and Android super regions at sector
// boundaries. Once metadata establishes a region's size, bytes inside it are
// hashed without looking for additional headers in its files or partitions.
func ScanComposite(ctx context.Context, source string, progress func(done, total int64)) (CompositeScan, error) {
	path, err := filepath.Abs(source)
	if err != nil {
		return CompositeScan{}, err
	}
	f, size, err := openCompositeSource(path)
	if err != nil {
		return CompositeScan{}, err
	}
	defer f.Close()
	if _, wrapped, err := sparse.InspectReader(io.NewSectionReader(f, 0, size)); err != nil {
		return CompositeScan{}, err
	} else if wrapped {
		return CompositeScan{}, apperr.New(apperr.CodeUnsupportedFormat, "分段扫描需要 Raw 镜像。Android Sparse 镜像可使用单分区解包或 super 预览。", path)
	}
	result := CompositeScan{SourcePath: path, SourceBytes: size, Segments: []CompositeSegment{}}
	const chunkSize = 256 << 10
	const lookahead = 2*superGeometryBlock + 4
	window := make([]byte, chunkSize+lookahead)
	hash := sha256.New()
	var next int64
	for start := int64(0); start < size; {
		if err := ctx.Err(); err != nil {
			return CompositeScan{}, err
		}
		length := min(chunkSize, size-start)
		data := window[:min(length+lookahead, size-start)]
		if _, err := f.ReadAt(data, start); err != nil {
			return CompositeScan{}, err
		}
		_, _ = hash.Write(data[:length])
		for next < start+length {
			candidate := data[next-start:]
			detected, ok := probeCompositeSegment(ctx, f, candidate, next, size-next)
			if !ok {
				next += min(compositeSectorSize, size-next)
				continue
			}
			result.Segments = append(result.Segments, detected)
			next += detected.AvailableBytes
			if padding := next % compositeSectorSize; padding != 0 {
				next += min(compositeSectorSize-padding, size-next)
			}
		}
		start += length
		if progress != nil {
			progress(start, size)
		}
	}
	if err := ctx.Err(); err != nil {
		return CompositeScan{}, err
	}
	if err := checkCompositeSize(f, size); err != nil {
		return CompositeScan{}, err
	}
	result.SourceSHA256 = hex.EncodeToString(hash.Sum(nil))
	return result, nil
}

func probeCompositeSegment(ctx context.Context, f *os.File, data []byte, start, available int64) (CompositeSegment, bool) {
	const superblockEnd = int(superblockOff) + 1024
	if len(data) >= superblockEnd && binary.LittleEndian.Uint16(data[superblockOff+56:superblockOff+58]) == ext4SuperMagic {
		if segment, ok := probeExt4Region(f, data[superblockOff:superblockEnd], start, available); ok {
			return segment, true
		}
	}
	primary := len(data) >= superGeometryBlock+4 && binary.LittleEndian.Uint32(data[superGeometryBlock:]) == superGeometryMagic
	backup := len(data) >= 2*superGeometryBlock+4 && binary.LittleEndian.Uint32(data[2*superGeometryBlock:]) == superGeometryMagic
	if !primary && !backup {
		return CompositeSegment{}, false
	}
	layout, err := superimage.ProbeRegion(ctx, io.NewSectionReader(f, start, available))
	if err != nil || len(layout.Devices) == 0 {
		return CompositeSegment{}, false
	}
	device := layout.Devices[0]
	if device.SizeBytes > math.MaxInt64 || device.SizeBytes%compositeSectorSize != 0 {
		return CompositeSegment{}, false
	}
	expected := int64(device.SizeBytes)
	readable := 0
	for _, part := range layout.Partitions {
		if part.Unavailable == "" {
			readable++
		}
	}
	return CompositeSegment{OffsetBytes: start, Format: "super", Label: device.Name,
		ExpectedBytes: expected, AvailableBytes: min(expected, available), SuperDevices: len(layout.Devices),
		SuperPartitions: len(layout.Partitions), SuperReadable: readable}, true
}

// The ext4 magic alone is insufficient, especially when scanning arbitrary
// payloads. Check the primary superblock, group-zero table and root inode.
func probeExt4Region(r io.ReaderAt, sb []byte, start, available int64) (CompositeSegment, bool) {
	le := binary.LittleEndian
	incompat := le.Uint32(sb[96:100])
	if le.Uint32(sb[76:80]) != 1 || le.Uint16(sb[90:92]) != 0 || le.Uint32(sb[24:28]) > 6 || incompat&0x40 == 0 {
		return CompositeSegment{}, false
	}
	if le.Uint32(sb[100:104])&0x400 != 0 && crc.CRC32c(0xffffffff, sb[:0x3fc]) != le.Uint32(sb[0x3fc:]) {
		return CompositeSegment{}, false
	}
	var info ImageSummary
	parseSuperblockBytes(sb, &info)
	block := uint64(info.BlockSize)
	if info.Filesystem != "ext4" || info.TotalBlocks < 4 || info.TotalBlocks > math.MaxInt64/block {
		return CompositeSegment{}, false
	}
	first, groupBlocks := uint64(le.Uint32(sb[20:24])), uint64(le.Uint32(sb[32:36]))
	inodes, inodesPerGroup, inodeSize := uint64(le.Uint32(sb[:4])), uint64(le.Uint32(sb[40:44])), uint64(le.Uint16(sb[88:90]))
	if (block == 1024 && first != 1) || (block > 1024 && first != 0) || groupBlocks == 0 ||
		inodes < 2 || inodesPerGroup < 2 || inodesPerGroup > block*8 || inodeSize < 128 || inodeSize > block || inodeSize&(inodeSize-1) != 0 {
		return CompositeSegment{}, false
	}
	if 1+(inodes-1)/inodesPerGroup > 1+(info.TotalBlocks-first-1)/groupBlocks {
		return CompositeSegment{}, false
	}
	expected := int64(info.TotalBlocks * block)
	bounded := min(expected, available)
	region := io.NewSectionReader(r, start, bounded)
	var gd [64]byte
	gdSize := 32
	if incompat&0x80 != 0 {
		descSize := int(le.Uint16(sb[254:256]))
		if descSize >= 64 {
			gdSize = 64
		}
	}
	if _, err := region.ReadAt(gd[:gdSize], int64((first+1)*block)); err != nil {
		return CompositeSegment{}, false
	}
	table := uint64(le.Uint32(gd[8:12]))
	if gdSize == 64 {
		table |= uint64(le.Uint32(gd[40:44])) << 32
	}
	if table <= first+1 || table >= info.TotalBlocks {
		return CompositeSegment{}, false
	}
	root := table*block + inodeSize // inode 2, stored immediately after inode 1
	var entry [32]byte
	if root > uint64(bounded) || uint64(len(entry)) > uint64(bounded)-root {
		return CompositeSegment{}, false
	}
	if _, err := region.ReadAt(entry[:], int64(root)); err != nil ||
		le.Uint16(entry[:2])&0xf000 != 0x4000 || le.Uint16(entry[26:28]) == 0 {
		return CompositeSegment{}, false
	}
	return CompositeSegment{OffsetBytes: start, Format: "ext4", Label: info.VolumeLabel,
		ExpectedBytes: expected, AvailableBytes: bounded}, true
}

func ExtractComposite(ctx context.Context, scan CompositeScan, index int, output string, progress func(done, total int64)) (CompositeExtract, error) {
	results, err := ExtractCompositeBatch(ctx, scan, []CompositeTarget{{Index: index, OutputPath: output}}, progress)
	if err != nil {
		return CompositeExtract{}, err
	}
	return results[0], nil
}

// ExtractCompositeBatch writes selected byte ranges in scan order while hashing one
// input stream. Only the current segment's output handle is held open. A
// failed extraction removes every output it created.
func ExtractCompositeBatch(ctx context.Context, scan CompositeScan, targets []CompositeTarget, progress func(done, total int64)) ([]CompositeExtract, error) {
	if len(targets) == 0 || len(targets) > len(scan.Segments) {
		return nil, apperr.New(apperr.CodeInvalidPath, "请选择扫描结果中的分段。", "")
	}
	ordered := slices.SortedFunc(slices.Values(targets), func(a, b CompositeTarget) int { return cmp.Compare(a.Index, b.Index) })
	outputs := make([]CompositeExtract, len(ordered))
	var previousEnd int64
	for i, target := range ordered {
		if target.Index < 0 || target.Index >= len(scan.Segments) || (i > 0 && target.Index == ordered[i-1].Index) {
			return nil, apperr.New(apperr.CodeInvalidPath, "所选分段重复或超出扫描结果。", "")
		}
		segment := scan.Segments[target.Index]
		if segment.OffsetBytes < previousEnd || segment.AvailableBytes <= 0 || segment.AvailableBytes > segment.ExpectedBytes ||
			segment.OffsetBytes > scan.SourceBytes || segment.AvailableBytes > scan.SourceBytes-segment.OffsetBytes {
			return nil, apperr.New(apperr.CodeCorruptedInput, "分段位置重叠或长度超出源镜像。", scan.SourcePath)
		}
		previousEnd = segment.OffsetBytes + segment.AvailableBytes
		outputs[i] = CompositeExtract{ImagePath: target.OutputPath, Segment: segment}
	}
	src, size, err := openCompositeSource(scan.SourcePath)
	if err != nil {
		return nil, err
	}
	defer src.Close()
	if size != scan.SourceBytes {
		return nil, changedCompositeSource(scan.SourcePath)
	}
	var dest *os.File
	var created, current int
	verified := false
	defer func() {
		if dest != nil {
			_ = dest.Close()
		}
		if !verified {
			for _, output := range outputs[:created] {
				_ = os.Remove(output.ImagePath)
			}
		}
	}()
	sourceHash, pieceHash := sha256.New(), sha256.New()
	err = visitImageRanges(ctx, src, size, func(chunk []byte, pos int64) error {
		_, _ = sourceHash.Write(chunk)
		chunkEnd := pos + int64(len(chunk))
		for current < len(outputs) && outputs[current].Segment.OffsetBytes < chunkEnd {
			output := &outputs[current]
			if dest == nil {
				file, err := os.OpenFile(output.ImagePath, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0644)
				if err != nil {
					return err
				}
				dest = file
				created++
				pieceHash.Reset()
			}
			start := output.Segment.OffsetBytes
			end := start + output.Segment.AvailableBytes
			part := chunk[max(pos, start)-pos : min(chunkEnd, end)-pos]
			if _, err := dest.Write(part); err != nil {
				return err
			}
			_, _ = pieceHash.Write(part)
			if end > chunkEnd {
				break
			}
			if err := dest.Close(); err != nil {
				return err
			}
			dest = nil
			output.SHA256 = hex.EncodeToString(pieceHash.Sum(nil))
			current++
		}
		if progress != nil {
			progress(chunkEnd, size)
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	if current != len(outputs) {
		return nil, apperr.New(apperr.CodeCorruptedInput, "未能读取完整的所选分段。", scan.SourcePath)
	}
	if err := checkCompositeSize(src, size); err != nil {
		return nil, err
	}
	if hex.EncodeToString(sourceHash.Sum(nil)) != scan.SourceSHA256 {
		return nil, changedCompositeSource(scan.SourcePath)
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	verified = true
	return outputs, nil
}

func openCompositeSource(path string) (*os.File, int64, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, 0, apperr.Wrap(apperr.CodeFileNotFound, "无法打开待扫描的镜像。", path, err)
	}
	info, err := f.Stat()
	if err != nil || !info.Mode().IsRegular() {
		_ = f.Close()
		return nil, 0, apperr.Wrap(apperr.CodeInvalidPath, "请选择普通的镜像文件。", path, err)
	}
	return f, info.Size(), nil
}

func checkCompositeSize(f *os.File, expected int64) error {
	info, err := f.Stat()
	if err != nil {
		return err
	}
	if info.Size() != expected {
		return changedCompositeSource(f.Name())
	}
	return nil
}

func changedCompositeSource(path string) error {
	return apperr.New(apperr.CodeCorruptedInput, "源镜像已变化，请重新扫描后再提取。", fmt.Sprintf("source=%s", path))
}
