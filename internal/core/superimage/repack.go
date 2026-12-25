package superimage

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"omniforge/internal/core/apperr"
	"omniforge/internal/core/executil"
	"omniforge/internal/core/sparse"
	"omniforge/internal/core/sysinfo"
	"omniforge/internal/core/toolset"
)

const superAlignment = 1 << 20

type Replacement struct {
	Partition string `json:"partition"`
	Path      string `json:"path"`
}

type RepackOptions struct {
	Replacements     []Replacement
	OutputSparseMode string // "", "keep", "raw", "sparse"
	AllowResize      bool   // When true, replaced partitions resize to aligned replacement size (subject to P4 limits)
}

type RepackResult struct {
	ImagePath       string            `json:"imagePath"`
	SourcePath      string            `json:"sourcePath"`
	SourceSlot      uint32            `json:"sourceSlot"`
	ToolsVersion    string            `json:"toolsVersion"`
	Replacement     string            `json:"replacement,omitempty"`
	Replacements    []string          `json:"replacements,omitempty"`
	Sparse          bool              `json:"sparse"`
	SizeBytes       int64             `json:"sizeBytes"`
	PartitionHashes map[string]string `json:"partitionHashes"`
}

// Repack rebuilds a single-device super image. It publishes the output only after
// checking the new layout and streaming each logical partition back for verification.
func (i *Image) Repack(ctx context.Context, tools toolset.PartitionPaths, runner *executil.Runner,
	output string, replacement Replacement, report func(float64, string)) (RepackResult, error) {
	var opts RepackOptions
	if replacement.Path != "" || replacement.Partition != "" {
		opts.Replacements = []Replacement{replacement}
	}
	return i.RepackWithOptions(ctx, tools, runner, output, opts, report)
}

// RepackWithOptions rebuilds a single-device super image with zero, one, or multiple
// replaced logical partitions and optional Raw/Sparse output override.
func (i *Image) RepackWithOptions(ctx context.Context, tools toolset.PartitionPaths, runner *executil.Runner,
	output string, opts RepackOptions, report func(float64, string)) (RepackResult, error) {
	if report == nil {
		report = func(float64, string) {}
	}
	wantSparse := i.Layout.Sparse
	switch strings.ToLower(strings.TrimSpace(opts.OutputSparseMode)) {
	case "raw":
		wantSparse = false
	case "sparse":
		wantSparse = true
	case "", "keep":
	default:
		return RepackResult{}, apperr.New(apperr.CodeInvalidPath, "不支持的 super 输出格式，仅支持沿用原格式、Raw 或 Android Sparse。", opts.OutputSparseMode)
	}

	replMap := make(map[string]string, len(opts.Replacements))
	replOrder := make([]string, 0, len(opts.Replacements))
	sizeOverrides := make(map[string]int64, len(opts.Replacements))
	blockSize := int64(i.Layout.Geometry.LogicalBlockSize)
	if blockSize <= 0 {
		blockSize = 4096
	}
	for _, r := range opts.Replacements {
		if r.Path == "" || r.Partition == "" {
			return RepackResult{}, apperr.New(apperr.CodeInvalidPath, "请选择要替换的逻辑分区与镜像。", "")
		}
		if _, dup := replMap[r.Partition]; dup {
			return RepackResult{}, apperr.New(apperr.CodeInvalidPath, "同一逻辑分区不能重复指定替换镜像。", r.Partition)
		}
		part, err := i.Partition(r.Partition)
		if err != nil {
			return RepackResult{}, err
		}
		replMap[part.Name] = r.Path
		replOrder = append(replOrder, part.Name)
		if opts.AllowResize {
			sz, _, err := InspectReplacement(ctx, r.Path)
			if err != nil {
				return RepackResult{}, err
			}
			if sz <= 0 {
				return RepackResult{}, apperr.New(apperr.CodeImageRepackFailed, "替换镜像必须非空。", r.Path)
			}
			aligned := ((sz + blockSize - 1) / blockSize) * blockSize
			sizeOverrides[part.Name] = aligned
		}
	}

	plan, expectedParts, stageBytes, err := i.repackPlanWithSizes(ctx, sizeOverrides)
	if err != nil {
		return RepackResult{}, err
	}
	available, err := sysinfo.QueryDiskSpace(filepath.Dir(output))
	if err != nil {
		return RepackResult{}, err
	}
	if available.FreeBytes < stageBytes {
		return RepackResult{}, apperr.New(apperr.CodeImageRepackFailed, "工程盘空间不足，无法暂存分区和重组镜像。", fmt.Sprintf("required=%d free=%d", stageBytes, available.FreeBytes))
	}
	stage, err := os.MkdirTemp(filepath.Dir(output), ".super-repack-")
	if err != nil {
		return RepackResult{}, err
	}
	defer os.RemoveAll(stage)
	report(8, "正在用 lpdump 核对原始 super 布局")
	if err := i.checkWithLpdump(ctx, tools.DumpExe, runner, stage); err != nil {
		return RepackResult{}, err
	}

	hashes := make(map[string]string, len(expectedParts))
	var done int64
	total := int64(stageBytes - i.Layout.Devices[0].SizeBytes - superAlignment)
	if total <= 0 {
		total = 1
	}
	for index, part := range expectedParts {
		if part.SizeBytes == 0 {
			continue
		}
		localName := fmt.Sprintf("part-%d.img", index)
		target := filepath.Join(stage, localName)
		progress := func(n, _ int64) {
			report(10+45*float64(done+n)/float64(total), "正在准备 "+part.Name+" 的分区镜像")
		}
		var hash string
		if replPath, ok := replMap[part.Name]; ok {
			hash, err = stageReplacement(ctx, replPath, target, part.SizeBytes, progress)
		} else {
			var result ExtractResult
			result, err = i.Extract(ctx, part.Name, target, progress)
			hash = result.SHA256
		}
		if err != nil {
			return RepackResult{}, err
		}
		hashes[part.Name] = hash
		done += part.SizeBytes
		plan = append(plan, "--image", part.Name+"="+localName)
	}
	plan = append(plan, "--force-full-image", "--output", "rebuilt.img")
	if wantSparse {
		plan = append(plan, "--sparse")
	}
	report(57, "正在运行 lpmake 重组镜像")
	if _, err := runner.Run(ctx, executil.Request{
		BinaryPath:  tools.MakeExe,
		WorkDir:     stage,
		Args:        plan,
		Timeout:     time.Hour,
		OutputLimit: 65536,
	}); err != nil {
		return RepackResult{}, err
	}
	rebuilt := filepath.Join(stage, "rebuilt.img")
	result, err := Open(ctx, rebuilt, i.Layout.Slot)
	if err != nil {
		return RepackResult{}, err
	}
	if err := i.verifyRepackExpected(ctx, result, expectedParts, wantSparse, hashes, total, report); err != nil {
		result.Close()
		return RepackResult{}, err
	}
	if err := result.Close(); err != nil {
		return RepackResult{}, err
	}
	if err := ctx.Err(); err != nil {
		return RepackResult{}, err
	}
	// Reserve a previously unused destination before replacing the empty reservation.
	dest, err := os.OpenFile(output, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0644)
	if err != nil {
		return RepackResult{}, apperr.Wrap(apperr.CodeImageRepackFailed, "无法新建 super 成品路径。", output, err)
	}
	if err := dest.Close(); err != nil {
		_ = os.Remove(output)
		return RepackResult{}, err
	}
	if err := os.Rename(rebuilt, output); err != nil {
		_ = os.Remove(output)
		return RepackResult{}, err
	}
	singleRepl := ""
	if len(replOrder) == 1 {
		singleRepl = replOrder[0]
	} else if len(replOrder) > 1 {
		singleRepl = strings.Join(replOrder, ", ")
	}
	return RepackResult{ImagePath: output, SourcePath: i.Layout.SourcePath, SourceSlot: i.Layout.Slot, ToolsVersion: toolset.PartitionToolsVersion,
		Replacement: singleRepl, Replacements: replOrder, Sparse: result.Layout.Sparse, SizeBytes: result.Layout.FileBytes, PartitionHashes: hashes}, nil
}

func (i *Image) repackPlan(ctx context.Context) ([]string, uint64, error) {
	args, _, stageBytes, err := i.repackPlanWithSizes(ctx, nil)
	return args, stageBytes, err
}

func (i *Image) repackPlanWithSizes(ctx context.Context, sizeOverrides map[string]int64) ([]string, []Partition, uint64, error) {
	l := i.Layout
	if len(l.Devices) != 1 || l.Devices[0].Flags != 0 || l.Flags&^1 != 0 {
		return nil, nil, 0, apperr.New(apperr.CodeUnsupportedFormat, "当前重组支持常规单物理设备布局。", l.SourcePath)
	}
	device := l.Devices[0]
	if device.Alignment != superAlignment || device.AlignmentOffset != 0 {
		return nil, nil, 0, apperr.New(apperr.CodeImageRepackFailed, "P4 要求源布局采用 1 MiB 对齐，且对齐偏移为 0。", fmt.Sprintf("%+v", device))
	}
	// lpmake emits the same metadata for each slot. Refuse sources whose
	// slots would lose a different layout or a different extent mapping.
	slotImage := *i
	for slot := uint32(0); slot < l.Geometry.SlotCount; slot++ {
		if slot == l.Slot {
			continue
		}
		if err := slotImage.loadSlot(ctx, slot); err != nil {
			return nil, nil, 0, err
		}
		if slotImage.Layout.MetadataSHA256 != l.MetadataSHA256 {
			return nil, nil, 0, apperr.New(apperr.CodeUnsupportedFormat, "源镜像各槽布局不同，当前 lpmake 重组会丢失槽位差异。", fmt.Sprintf("slot=%d", slot))
		}
	}
	if !validLPArgName(device.Name) {
		return nil, nil, 0, fmt.Errorf("invalid super device name %q", device.Name)
	}
	args := []string{"--metadata-size", strconv.FormatUint(uint64(l.Geometry.MetadataMaxBytes), 10),
		"--metadata-slots", strconv.FormatUint(uint64(l.Geometry.SlotCount), 10),
		"--block-size", strconv.FormatUint(uint64(l.Geometry.LogicalBlockSize), 10),
		"--super-name", device.Name, "--device", fmt.Sprintf("%s:%d:%d:%d", device.Name, device.SizeBytes, superAlignment, 0)}
	if l.Flags&1 != 0 {
		args = append(args, "--virtual-ab")
	}
	limits := make(map[string]uint64, len(l.Groups))
	for _, group := range l.Groups {
		if _, duplicate := limits[group.Name]; duplicate || group.Flags != 0 || !validLPArgName(group.Name) {
			return nil, nil, 0, fmt.Errorf("unrepresentable super group %q", group.Name)
		}
		limits[group.Name] = group.MaximumBytes
		if group.Name == "default" {
			if group.MaximumBytes != 0 {
				return nil, nil, 0, fmt.Errorf("default group has a capacity lpmake cannot preserve")
			}
			continue
		}
		args = append(args, "--group", fmt.Sprintf("%s:%d", group.Name, group.MaximumBytes))
	}
	var total uint64
	used := make(map[string]uint64, len(l.Groups))
	expectedParts := make([]Partition, len(l.Partitions))
	for idx, part := range l.Partitions {
		if override, ok := sizeOverrides[part.Name]; ok {
			part.SizeBytes = override
		}
		expectedParts[idx] = part
		if part.Attributes&^1 != 0 || (part.SizeBytes > 0 && part.Unavailable != "") ||
			part.SizeBytes%int64(l.Geometry.LogicalBlockSize) != 0 {
			return nil, nil, 0, apperr.New(apperr.CodeUnsupportedFormat, "分区布局无法用当前 lpmake 重组。", fmt.Sprintf("%+v", part))
		}
		size := uint64(part.SizeBytes)
		if size > device.SizeBytes-total {
			return nil, nil, 0, apperr.New(apperr.CodeImageRepackFailed, "P4 逻辑分区总容量超过 super 容量。", part.Name)
		}
		total += size
		used[part.Group] += size
		if limit := limits[part.Group]; limit > 0 && used[part.Group] > limit {
			return nil, nil, 0, apperr.New(apperr.CodeImageRepackFailed, "P4 逻辑分区组超出原布局的容量上限。", part.Group)
		}
		attrs := "none"
		if part.Attributes&1 != 0 {
			attrs = "readonly"
		}
		args = append(args, "--partition", fmt.Sprintf("%s:%s:%d:%s", part.Name, attrs, size, part.Group))
	}
	if l.Geometry.SlotCount > 1 && total > device.SizeBytes/2 {
		return nil, nil, 0, apperr.New(apperr.CodeImageRepackFailed, "P4 多槽位镜像的逻辑分区总大小超过 super 容量的一半。", l.SourcePath)
	}
	const maxStageData = (1 << 63) - 1 - superAlignment
	if device.SizeBytes > maxStageData || total > maxStageData-device.SizeBytes {
		return nil, nil, 0, fmt.Errorf("super staging size exceeds supported range")
	}
	return args, expectedParts, device.SizeBytes + total + superAlignment, nil
}

func validLPArgName(value string) bool {
	return value != "" && !strings.ContainsAny(value, ":=\r\n\x00")
}

func (i *Image) verifyRepack(ctx context.Context, result *Image, hashes map[string]string, total int64, report func(float64, string)) error {
	return i.verifyRepackExpected(ctx, result, i.Layout.Partitions, i.Layout.Sparse, hashes, total, report)
}

func (i *Image) verifyRepackExpected(ctx context.Context, result *Image, expectedParts []Partition, wantSparse bool, hashes map[string]string, total int64, report func(float64, string)) error {
	orig, got := i.Layout, result.Layout
	orig.Geometry.Backup = false
	if wantSparse != got.Sparse || got.Geometry != orig.Geometry || orig.Flags != got.Flags ||
		!slices.Equal(orig.Groups, got.Groups) || !slices.Equal(orig.Devices, got.Devices) ||
		!slices.Equal(expectedParts, got.Partitions) {
		return apperr.New(apperr.CodeImageRepackFailed, "重组镜像的布局回读与预期布局不一致。", fmt.Sprintf("source=%s output=%s", orig.MetadataSHA256, got.MetadataSHA256))
	}
	slotImage := *result
	slotBytes := int64(got.Geometry.MetadataMaxBytes)
	backupRegion := int64(got.Geometry.SlotCount) * slotBytes
	for slot := uint32(0); slot < got.Geometry.SlotCount; slot++ {
		slotImage.Layout.Slot = slot
		primary := metadataStart + int64(slot)*slotBytes
		for _, offset := range []int64{primary, primary + backupRegion} {
			if err := slotImage.readMetadata(ctx, offset); err != nil {
				if ctx.Err() != nil {
					return ctx.Err()
				}
				return apperr.Wrap(apperr.CodeImageRepackFailed, "重组后槽位主备元数据回读失败。", fmt.Sprintf("slot=%d offset=%d", slot, offset), err)
			}
			if slotImage.Layout.MetadataSHA256 != got.MetadataSHA256 {
				return apperr.New(apperr.CodeImageRepackFailed, "重组后槽位主备元数据回读不一致。", fmt.Sprintf("slot=%d offset=%d", slot, offset))
			}
		}
	}
	var checked int64
	for _, part := range got.Partitions {
		if part.SizeBytes == 0 {
			continue
		}
		hash := sha256.New()
		if err := result.streamPartition(ctx, part, hash, func(done, _ int64) {
			report(65+34*float64(checked+done)/float64(total), "正在解回校验 "+part.Name)
		}); err != nil {
			return err
		}
		if hex.EncodeToString(hash.Sum(nil)) != hashes[part.Name] {
			return apperr.New(apperr.CodeImageRepackFailed, "重组后分区的 SHA-256 回读不一致。", part.Name)
		}
		checked += part.SizeBytes
	}
	return nil
}

// InspectReplacement checks the same Raw or Sparse container read by Repack.
func InspectReplacement(ctx context.Context, source string) (int64, bool, error) {
	f, data, size, err := openReplacement(ctx, source)
	if err != nil {
		return 0, false, err
	}
	defer f.Close()
	return size, data != f, nil
}

func openReplacement(ctx context.Context, source string) (*os.File, io.ReaderAt, int64, error) {
	in, err := os.Open(source)
	if err != nil {
		return nil, nil, 0, apperr.Wrap(apperr.CodeFileNotFound, "无法打开替换镜像。", source, err)
	}
	info, err := in.Stat()
	if err != nil || !info.Mode().IsRegular() {
		_ = in.Close()
		return nil, nil, 0, apperr.Wrap(apperr.CodeInvalidPath, "请选择普通的分区镜像文件。", source, err)
	}
	size := info.Size()
	index, err := sparse.OpenReaderAt(ctx, in, size)
	if err != nil {
		_ = in.Close()
		return nil, nil, 0, err
	}
	if index != nil {
		return in, index, index.Size(), nil
	}
	return in, in, size, nil
}

func stageReplacement(ctx context.Context, source, target string, capacity int64, progress func(int64, int64)) (string, error) {
	in, data, size, err := openReplacement(ctx, source)
	if err != nil {
		return "", err
	}
	defer in.Close()
	if size <= 0 || size > capacity {
		return "", apperr.New(apperr.CodeImageRepackFailed, "替换镜像必须非空，且逻辑大小不能超过原分区。", fmt.Sprintf("size=%d capacity=%d", size, capacity))
	}
	out, err := os.OpenFile(target, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0644)
	if err != nil {
		return "", err
	}
	defer out.Close()
	hash := sha256.New()
	dest := io.MultiWriter(out, hash)
	buf := make([]byte, 1<<20)
	progress(0, capacity)
	for pos := int64(0); pos < capacity; {
		if err := ctx.Err(); err != nil {
			return "", err
		}
		block := buf[:min(int64(len(buf)), capacity-pos)]
		n := min(int64(len(block)), max(0, size-pos))
		if n > 0 {
			if _, err := data.ReadAt(block[:n], pos); err != nil {
				return "", err
			}
		}
		clear(block[n:])
		if _, err := dest.Write(block); err != nil {
			return "", err
		}
		pos += int64(len(block))
		if pos == capacity || pos%(64<<20) == 0 {
			progress(pos, capacity)
		}
	}
	if err := out.Close(); err != nil {
		return "", err
	}
	return hex.EncodeToString(hash.Sum(nil)), nil
}

type dumpLayout struct {
	Partitions []struct {
		Name  string `json:"name"`
		Group string `json:"group_name"`
		Size  int64  `json:"size,string"`
	} `json:"partitions"`
	Groups []struct {
		Name string `json:"name"`
		Max  uint64 `json:"maximum_size,string"`
	} `json:"groups"`
	Devices []struct {
		Name        string `json:"name"`
		Size        uint64 `json:"size,string"`
		BlockSize   uint32 `json:"block_size,string"`
		Alignment   uint32 `json:"alignment,string"`
		AlignOffset uint32 `json:"alignment_offset,string"`
	} `json:"block_devices"`
}

func (i *Image) checkWithLpdump(ctx context.Context, binary string, runner *executil.Runner, stage string) error {
	l := i.Layout
	// lpdump operates on raw files. Only copy through the selected slot's
	// backup metadata header and tables, so Sparse input needs no full expansion.
	offset := int64(metadataStart) + int64(l.Geometry.MetadataMaxBytes)*(int64(l.Geometry.SlotCount)+int64(l.Slot))
	var header [48]byte
	if !l.MetadataBackup {
		offset -= int64(l.Geometry.MetadataMaxBytes) * int64(l.Geometry.SlotCount)
	}
	if _, err := i.data.ReadAt(header[:], offset); err != nil {
		return err
	}
	length := offset + int64(le.Uint32(header[8:12])) + int64(le.Uint32(header[44:48]))
	const metadataName = "source-metadata.img"
	metadataPath := filepath.Join(stage, metadataName)
	f, err := os.OpenFile(metadataPath, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0644)
	if err != nil {
		return err
	}
	defer os.Remove(metadataPath)
	reader := io.NewSectionReader(i.data, 0, length)
	buf := make([]byte, 1<<20)
	for remaining := length; remaining > 0; {
		if err := ctx.Err(); err != nil {
			f.Close()
			return err
		}
		block := buf[:min(remaining, int64(len(buf)))]
		if _, err := io.ReadFull(reader, block); err != nil {
			f.Close()
			return err
		}
		if _, err := f.Write(block); err != nil {
			f.Close()
			return err
		}
		remaining -= int64(len(block))
	}
	if err := f.Close(); err != nil {
		return err
	}
	req := executil.Request{
		BinaryPath:  binary,
		WorkDir:     stage,
		Args:        []string{"--slot", strconv.Itoa(int(l.Slot)), metadataName},
		OutputLimit: 65536,
	}
	result, err := runner.Run(ctx, req)
	if err != nil {
		return err
	}
	for label, want := range map[string]uint32{"Metadata max size": l.Geometry.MetadataMaxBytes, "Metadata slot count": l.Geometry.SlotCount} {
		var match bool
		for _, line := range strings.Split(result.Stdout, "\n") {
			if value, ok := strings.CutPrefix(strings.TrimSpace(line), label+": "); ok {
				match = strings.TrimSuffix(value, " bytes") == strconv.FormatUint(uint64(want), 10)
				break
			}
		}
		if !match {
			return apperr.New(apperr.CodeCorruptedInput, "lpdump 与源几何参数不一致。", label)
		}
	}
	req.Args = append([]string{"--json"}, req.Args...)
	result, err = runner.Run(ctx, req)
	if err != nil {
		return err
	}
	var dump dumpLayout
	if err := json.Unmarshal([]byte(result.Stdout), &dump); err != nil {
		return apperr.Wrap(apperr.CodeCorruptedInput, "无法解析 lpdump 布局输出。", metadataName, err)
	}
	if !matchesDump(l, dump) {
		return apperr.New(apperr.CodeCorruptedInput, "lpdump 与源分区布局不一致。", metadataName)
	}
	return nil
}

func matchesDump(layout Layout, dump dumpLayout) bool {
	if len(dump.Partitions) != len(layout.Partitions) || len(dump.Groups) != len(layout.Groups) || len(dump.Devices) != 1 {
		return false
	}
	for index, part := range dump.Partitions {
		want := layout.Partitions[index]
		if part.Name != want.Name || part.Group != want.Group || part.Size != want.SizeBytes {
			return false
		}
	}
	for index, group := range dump.Groups {
		want := layout.Groups[index]
		if group.Name != want.Name || group.Max != want.MaximumBytes {
			return false
		}
	}
	dev, want := dump.Devices[0], layout.Devices[0]
	return dev.Name == want.Name && dev.Size == want.SizeBytes && dev.BlockSize == layout.Geometry.LogicalBlockSize &&
		dev.Alignment == want.Alignment && dev.AlignOffset == want.AlignmentOffset
}
