// Package superimage reads AOSP dynamic partition metadata and extracts individual logical images.
package superimage

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"time"

	"omniforge/internal/core/apperr"
	"omniforge/internal/core/sparse"
)

const (
	sectorSize    = 512
	geometrySize  = 4096
	metadataStart = 3 * geometrySize
	geometryMagic = 0x616c4467
	metadataMagic = 0x414c5030
	maxTableBytes = 8 << 20
	partDisabled  = 1 << 3
)

var (
	le               = binary.LittleEndian
	errGeometryMagic = errors.New("missing super geometry magic")
)

type Geometry struct {
	MetadataMaxBytes uint32 `json:"metadataMaxBytes"`
	SlotCount        uint32 `json:"slotCount"`
	LogicalBlockSize uint32 `json:"logicalBlockSize"`
	Backup           bool   `json:"backup"`
}

type Device struct {
	Name            string `json:"name"`
	SizeBytes       uint64 `json:"sizeBytes"`
	FirstSector     uint64 `json:"firstSector"`
	Alignment       uint32 `json:"alignment"`
	AlignmentOffset uint32 `json:"alignmentOffset"`
	Flags           uint32 `json:"flags"`
}

type Group struct {
	Name         string `json:"name"`
	MaximumBytes uint64 `json:"maximumBytes"`
	Flags        uint32 `json:"flags"`
}

type Partition struct {
	Name        string `json:"name"`
	Group       string `json:"group"`
	SizeBytes   int64  `json:"sizeBytes"`
	Attributes  uint32 `json:"attributes"`
	Unavailable string `json:"unavailable,omitempty"`
}

type Layout struct {
	SourcePath     string      `json:"sourcePath"`
	FileBytes      int64       `json:"fileBytes"`
	LogicalBytes   int64       `json:"logicalBytes"`
	Sparse         bool        `json:"sparse"`
	Geometry       Geometry    `json:"geometry"`
	Slot           uint32      `json:"slot"`
	MetadataBackup bool        `json:"metadataBackup"`
	MinorVersion   uint16      `json:"minorVersion"`
	Flags          uint32      `json:"flags"`
	MetadataSHA256 string      `json:"metadataSha256"`
	Devices        []Device    `json:"devices"`
	Groups         []Group     `json:"groups"`
	Partitions     []Partition `json:"partitions"`
}

type Image struct {
	file       *os.File
	data       io.ReaderAt
	Layout     Layout
	partitions map[string][]extent
	covered    func(offset, length int64) bool
}

type extent struct {
	sectors, offset uint64
	device          uint32
	zero            bool
}

type ExtractResult struct {
	ImagePath string    `json:"imagePath"`
	Partition Partition `json:"partition"`
	SHA256    string    `json:"sha256"`
}

// Open checks LP geometry, headers and tables with their stored SHA-256 checksums.
// The selected slot's backup is used if its primary metadata cannot be parsed.
func Open(ctx context.Context, path string, slot uint32) (*Image, error) {
	image, err := openSuperData(ctx, path)
	if err != nil {
		return nil, err
	}
	if err := image.loadLayout(ctx, slot); err != nil {
		_ = image.Close()
		return nil, err
	}
	return image, nil
}

func openSuperData(ctx context.Context, path string) (*Image, error) {
	absolute, err := filepath.Abs(path)
	if err != nil {
		return nil, err
	}
	f, err := os.Open(absolute)
	if err != nil {
		return nil, apperr.Wrap(apperr.CodeFileNotFound, "无法打开 super 镜像。", absolute, err)
	}
	keepOpen := false
	defer func() {
		if !keepOpen {
			_ = f.Close()
		}
	}()
	st, err := f.Stat()
	if err != nil || !st.Mode().IsRegular() {
		return nil, apperr.Wrap(apperr.CodeInvalidPath, "请选择普通的 super 镜像文件。", absolute, err)
	}
	image := &Image{file: f, data: f}
	image.Layout = Layout{SourcePath: absolute, FileBytes: st.Size(), LogicalBytes: st.Size()}
	index, err := sparse.OpenReaderAt(ctx, f, st.Size())
	if err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return nil, apperr.Wrap(apperr.CodeCorruptedInput, "无法读取 Android Sparse 镜像块。", absolute, err)
	}
	if index != nil {
		image.data = index
		image.Layout.Sparse = true
		image.Layout.LogicalBytes = index.Size()
	}
	keepOpen = true
	return image, nil
}

// ProbeRegion validates slot zero of a raw super region bounded by its available bytes.
// A shorter region can carry valid metadata, with missing extents reported by the layout.
func ProbeRegion(ctx context.Context, region *io.SectionReader) (Layout, error) {
	image := Image{data: region, Layout: Layout{FileBytes: region.Size(), LogicalBytes: region.Size()}}
	if err := image.loadLayout(ctx, 0); err != nil {
		return Layout{}, err
	}
	return image.Layout, nil
}

func (i *Image) loadLayout(ctx context.Context, slot uint32) error {
	if err := i.loadGeometry(); err != nil {
		return err
	}
	return i.loadSlot(ctx, slot)
}

func (i *Image) loadGeometry() error {
	geometry, primaryErr := readGeometry(i.data, geometrySize)
	if primaryErr != nil {
		var err error
		geometry, err = readGeometry(i.data, 2*geometrySize)
		if err != nil {
			if _, emptyErr := readGeometry(i.data, 0); emptyErr == nil {
				return apperr.New(apperr.CodeUnsupportedFormat, "此文件仅保存 super 几何与元数据，请选择含分区数据的完整 super 镜像。", i.Layout.SourcePath)
			}
			if errors.Is(primaryErr, errGeometryMagic) && errors.Is(err, errGeometryMagic) {
				return apperr.New(apperr.CodeUnsupportedFormat, "未识别到 Android super 镜像。", i.Layout.SourcePath)
			}
			return apperr.Wrap(apperr.CodeCorruptedInput, "super 主几何与备份几何均无法读取。", i.Layout.SourcePath, errors.Join(primaryErr, err))
		}
		geometry.Backup = true
	}
	i.Layout.Geometry = geometry
	return nil
}

func (i *Image) loadSlot(ctx context.Context, slot uint32) error {
	geometry := i.Layout.Geometry
	if slot >= geometry.SlotCount {
		return apperr.New(apperr.CodeInvalidPath, fmt.Sprintf("元数据槽位超出范围，可选 0 至 %d。", geometry.SlotCount-1), i.Layout.SourcePath)
	}
	i.Layout.Slot, i.Layout.MetadataBackup = slot, false
	offset := int64(metadataStart) + int64(slot)*int64(geometry.MetadataMaxBytes)
	err := i.readMetadata(ctx, offset)
	if err != nil {
		backupOffset := offset + int64(geometry.MetadataMaxBytes)*int64(geometry.SlotCount)
		if backupErr := i.readMetadata(ctx, backupOffset); backupErr != nil {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			return apperr.Wrap(apperr.CodeCorruptedInput, "该槽位的主元数据和备份元数据均无法读取。", i.Layout.SourcePath, errors.Join(err, backupErr))
		}
		i.Layout.MetadataBackup = true
	}
	return nil
}

func (i *Image) Close() error {
	if i == nil || i.file == nil {
		return nil
	}
	return i.file.Close()
}

func readGeometry(r io.ReaderAt, offset int64) (Geometry, error) {
	var data [52]byte
	if _, err := r.ReadAt(data[:4], offset); err != nil || le.Uint32(data[:4]) != geometryMagic {
		return Geometry{}, errGeometryMagic
	}
	if _, err := r.ReadAt(data[:], offset); err != nil {
		return Geometry{}, err
	}
	if le.Uint32(data[4:8]) != uint32(len(data)) || !checkDigest(data[:], 8) {
		return Geometry{}, fmt.Errorf("super geometry size or SHA-256 is invalid")
	}
	geometry := Geometry{MetadataMaxBytes: le.Uint32(data[40:44]), SlotCount: le.Uint32(data[44:48]), LogicalBlockSize: le.Uint32(data[48:52])}
	if geometry.MetadataMaxBytes < sectorSize || geometry.MetadataMaxBytes%sectorSize != 0 ||
		geometry.LogicalBlockSize == 0 || geometry.LogicalBlockSize%sectorSize != 0 || geometry.SlotCount == 0 ||
		uint64(geometry.MetadataMaxBytes)*uint64(geometry.SlotCount) > (1<<63-metadataStart)/2-1 {
		return Geometry{}, fmt.Errorf("invalid geometry fields: %+v", geometry)
	}
	return geometry, nil
}

func checkDigest(data []byte, offset int) bool {
	var want [32]byte
	copy(want[:], data[offset:offset+32])
	clear(data[offset : offset+32])
	got := sha256.Sum256(data)
	copy(data[offset:offset+32], want[:])
	return got == want
}

func readTable(tables, descriptor []byte, width uint32) ([][]byte, error) {
	begin, count := uint64(le.Uint32(descriptor[:4])), uint64(le.Uint32(descriptor[4:8]))
	if le.Uint32(descriptor[8:12]) != width || begin+uint64(width)*count > uint64(len(tables)) {
		return nil, fmt.Errorf("invalid LP table descriptor (start=%d count=%d entry size=%d)", begin, count, le.Uint32(descriptor[8:12]))
	}
	rows := make([][]byte, count)
	for j := range rows {
		rows[j] = tables[begin : begin+uint64(width)]
		begin += uint64(width)
	}
	return rows, nil
}

func readName(data []byte) string {
	if n := bytes.IndexByte(data, 0); n >= 0 {
		data = data[:n]
	}
	return string(data)
}

func partitionName(name string, suffix bool, slot uint32) (string, error) {
	if name == "" {
		return "", fmt.Errorf("empty partition name")
	}
	for _, c := range name {
		if (c < 'a' || c > 'z') && (c < 'A' || c > 'Z') && (c < '0' || c > '9') && c != '_' {
			return "", fmt.Errorf("invalid partition name %q", name)
		}
	}
	if suffix {
		if slot >= 26 || len(name)+2 > 36 {
			return "", fmt.Errorf("invalid partition name or slot suffix: %s slot %d", name, slot)
		}
		name += "_" + string(rune('a'+slot))
	}
	return name, nil
}

func (i *Image) readMetadata(ctx context.Context, offset int64) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	var header [256]byte
	if _, err := i.data.ReadAt(header[:128], offset); err != nil {
		return err
	}
	minor := le.Uint16(header[6:8])
	if le.Uint32(header[:4]) != metadataMagic || le.Uint16(header[4:6]) != 10 || minor > 2 {
		return fmt.Errorf("invalid or unsupported super metadata header")
	}
	headerSize := int64(le.Uint32(header[8:12]))
	if minor < 2 && headerSize != 128 || minor == 2 && headerSize != 256 {
		return fmt.Errorf("unexpected super metadata header size %d", headerSize)
	}
	if headerSize == 256 {
		if _, err := i.data.ReadAt(header[128:], offset+128); err != nil {
			return err
		}
	}
	if !checkDigest(header[:headerSize], 12) {
		return fmt.Errorf("super metadata header failed SHA-256")
	}
	size := int64(le.Uint32(header[44:48]))
	if size > maxTableBytes || headerSize+size > int64(i.Layout.Geometry.MetadataMaxBytes) ||
		offset > i.Layout.LogicalBytes-headerSize-size {
		return fmt.Errorf("super metadata table size %d exceeds read bounds", size)
	}
	tables := make([]byte, size)
	if _, err := i.data.ReadAt(tables, offset+headerSize); err != nil {
		return err
	}
	digest := sha256.Sum256(tables)
	if !bytes.Equal(digest[:], header[48:80]) {
		return fmt.Errorf("super metadata tables failed SHA-256")
	}
	parts, err := readTable(tables, header[80:92], 52)
	if err != nil {
		return err
	}
	extents, err := readTable(tables, header[92:104], 24)
	if err != nil {
		return err
	}
	groups, err := readTable(tables, header[104:116], 48)
	if err != nil {
		return err
	}
	devices, err := readTable(tables, header[116:128], 64)
	if err != nil {
		return err
	}
	parsed := i.Layout
	parsed.MinorVersion = minor
	parsed.Flags = le.Uint32(header[128:132])
	parsed.MetadataSHA256 = hex.EncodeToString(header[12:44])
	parsed.Devices = make([]Device, 0, len(devices))
	parsed.Groups = make([]Group, 0, len(groups))
	parsed.Partitions = make([]Partition, 0, len(parts))
	validAttributes := uint32(3)
	if minor >= 1 {
		validAttributes = 15
	}
	for _, row := range devices {
		device := Device{Name: readName(row[24:60]), SizeBytes: le.Uint64(row[16:24]), FirstSector: le.Uint64(row[:8]),
			Alignment: le.Uint32(row[8:12]), AlignmentOffset: le.Uint32(row[12:16]), Flags: le.Uint32(row[60:64])}
		if device.FirstSector > device.SizeBytes/sectorSize {
			return fmt.Errorf("invalid first logical sector in device %q", device.Name)
		}
		parsed.Devices = append(parsed.Devices, device)
	}
	region := uint64(metadataStart) + 2*uint64(parsed.Geometry.MetadataMaxBytes)*uint64(parsed.Geometry.SlotCount)
	if len(parsed.Devices) == 0 || parsed.Devices[0].FirstSector*sectorSize < region {
		return fmt.Errorf("super metadata area overlaps partition extents or has no backing device")
	}
	for _, row := range groups {
		parsed.Groups = append(parsed.Groups, Group{Name: readName(row[:36]), MaximumBytes: le.Uint64(row[40:48]), Flags: le.Uint32(row[36:40])})
	}
	entries := make(map[string][]extent, len(parts))
	used := make([]bool, len(extents))
	for _, row := range parts {
		attributes := le.Uint32(row[36:40])
		if attributes&^validAttributes != 0 {
			return fmt.Errorf("invalid attributes %#x for partition %q", attributes, readName(row[:36]))
		}
		name, err := partitionName(readName(row[:36]), attributes&2 != 0, i.Layout.Slot)
		if err != nil {
			return err
		}
		if _, duplicate := entries[name]; duplicate {
			return fmt.Errorf("duplicate logical partition %q", name)
		}
		first, count := uint64(le.Uint32(row[40:44])), uint64(le.Uint32(row[44:48]))
		group := le.Uint32(row[48:52])
		if first+count > uint64(len(extents)) || uint64(group) >= uint64(len(groups)) {
			return fmt.Errorf("invalid extents or group for partition %q", name)
		}
		info := Partition{Name: name, Group: parsed.Groups[group].Name, Attributes: attributes}
		list := make([]extent, 0, count)
		for k, row := range extents[first : first+count] {
			if used[first+uint64(k)] {
				return fmt.Errorf("shared metadata extent index in partition %q", name)
			}
			used[first+uint64(k)] = true
			item := extent{sectors: le.Uint64(row[:8]), offset: le.Uint64(row[12:20]), device: le.Uint32(row[20:24])}
			if item.sectors > uint64((1<<63-1-info.SizeBytes)/sectorSize) {
				return fmt.Errorf("partition %q exceeds size limit", name)
			}
			info.SizeBytes += int64(item.sectors) * sectorSize
			switch kind := le.Uint32(row[8:12]); kind {
			case 0:
				if uint64(item.device) >= uint64(len(devices)) {
					return fmt.Errorf("partition %q references a missing device", name)
				}
				device := parsed.Devices[item.device]
				last := device.SizeBytes / sectorSize
				if item.offset < device.FirstSector || item.offset > last || item.sectors > last-item.offset {
					return fmt.Errorf("partition %q extent exceeds device %q", name, device.Name)
				}
				if item.device != 0 {
					info.Unavailable = "需要独立的物理分区镜像"
				} else if item.offset+item.sectors > uint64(i.Layout.LogicalBytes/sectorSize) {
					info.Unavailable = "当前文件缺少分区数据"
				} else if i.covered != nil && !i.covered(int64(item.offset*sectorSize), int64(item.sectors*sectorSize)) {
					info.Unavailable = "分区区段未被 Sparse 分片的数据块完整覆盖"
				}
			case 1:
				item.zero = true
				if item.offset != 0 || item.device != 0 {
					return fmt.Errorf("invalid zero extent for %q", name)
				}
			default:
				info.Unavailable = fmt.Sprintf("未支持的区段类型 %d", kind)
			}
			list = append(list, item)
		}
		if info.SizeBytes == 0 {
			info.Unavailable = "空分区"
		} else if attributes&partDisabled != 0 {
			info.Unavailable = "元数据标记为停用"
		}
		parsed.Partitions = append(parsed.Partitions, info)
		entries[name] = list
	}
	i.Layout, i.partitions = parsed, entries
	return nil
}

func (i *Image) Partition(name string) (Partition, error) {
	for _, part := range i.Layout.Partitions {
		if part.Name == name {
			if part.Unavailable != "" {
				return Partition{}, apperr.New(apperr.CodeUnsupportedFormat, "无法提取 "+part.Name+"，"+part.Unavailable+"。", i.Layout.SourcePath)
			}
			return part, nil
		}
	}
	return Partition{}, apperr.New(apperr.CodeInvalidPath, "所选槽位未找到该逻辑分区。", name)
}

// Extract writes only the selected logical partition and leaves existing files intact.
func (i *Image) Extract(ctx context.Context, name, output string, notify func(done, total int64)) (ExtractResult, error) {
	part, err := i.Partition(name)
	if err != nil {
		return ExtractResult{}, err
	}
	if err := ctx.Err(); err != nil {
		return ExtractResult{}, err
	}
	f, err := os.OpenFile(output, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0644)
	if err != nil {
		return ExtractResult{}, apperr.Wrap(apperr.CodeImageUnpackFailed, "无法新建分区镜像文件。", output, err)
	}
	complete := false
	defer func() {
		_ = f.Close()
		if !complete {
			_ = os.Remove(output)
		}
	}()
	hash := sha256.New()
	if err := i.streamPartition(ctx, part, io.MultiWriter(f, hash), notify); err != nil {
		return ExtractResult{}, err
	}
	if err := f.Close(); err != nil {
		return ExtractResult{}, err
	}
	complete = true
	return ExtractResult{ImagePath: output, Partition: part, SHA256: hex.EncodeToString(hash.Sum(nil))}, nil
}

func (i *Image) streamPartition(ctx context.Context, part Partition, dest io.Writer, notify func(done, total int64)) error {
	buf := make([]byte, 1<<20)
	var done int64
	var last time.Time
	for _, span := range i.partitions[part.Name] {
		length := int64(span.sectors * sectorSize)
		offset := int64(span.offset * sectorSize)
		for length > 0 {
			if err := ctx.Err(); err != nil {
				return err
			}
			block := buf[:min(length, int64(len(buf)))]
			if span.zero {
				clear(block)
			} else if _, err := i.data.ReadAt(block, offset); err != nil {
				return apperr.Wrap(apperr.CodeImageUnpackFailed, "读取 super 分区数据失败。", part.Name, err)
			}
			if _, err := dest.Write(block); err != nil {
				return apperr.Wrap(apperr.CodeImageUnpackFailed, "写入所选逻辑分区失败。", part.Name, err)
			}
			count := int64(len(block))
			offset += count
			length -= count
			done += count
			if notify != nil && (done == part.SizeBytes || time.Since(last) >= 200*time.Millisecond) {
				last = time.Now()
				notify(done, part.SizeBytes)
			}
		}
	}
	return ctx.Err()
}
