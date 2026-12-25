package imgengine

import (
	"bytes"
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/diskfs/go-diskfs/backend/file"
	"github.com/diskfs/go-diskfs/filesystem/ext4"

	"omniforge/internal/core/apperr"
	"omniforge/internal/core/executil"
	"omniforge/internal/core/fsctx"
	"omniforge/internal/core/sysinfo"
	"omniforge/internal/core/toolset"
)

const layoutFileLimit = 256 << 10

type Ext4LayoutRequest struct {
	SourcePath, RelativePath, OutputPath, ToolsDir string
	Metadata                                       fsctx.Metadata
	Content                                        []byte
}

type Ext4LayoutResult struct {
	Partition         string `json:"partition"`
	ImagePath         string `json:"imagePath"`
	RelativePath      string `json:"relativePath"`
	ImageBytes        int64  `json:"imageBytes"`
	FilesystemBytes   int64  `json:"filesystemBytes"`
	SourceSHA256      string `json:"sourceSha256"`
	SHA256            string `json:"sha256"`
	TrailingSHA256    string `json:"trailingSha256,omitempty"`
	ChangedBytes      int64  `json:"changedBytes"`
	OldFileBytes      int    `json:"oldFileBytes"`
	NewFileBytes      int    `json:"newFileBytes"`
	FilesystemWarning string `json:"filesystemWarning,omitempty"`
}

type imageRange struct{ start, end int64 }

var (
	layoutInodeLocation = regexp.MustCompile(`(?m)^\s*located at block ([0-9]+), offset 0x([0-9a-fA-F]+)\s*$`)
	layoutExtentLine    = regexp.MustCompile(`^\s*[0-9]+/\s*[0-9]+\s+[0-9]+/\s*[0-9]+\s+([0-9]+)\s*-\s*([0-9]+)\s+([0-9]+)\s*-\s*([0-9]+)\s+([0-9]+)\s*$`)
)

// ExportExt4PreservingLayout replaces one existing file in a staged raw copy.
// Byte ranges outside the mapped data and necessary inode fields are verified
// before the copy is published, including any data after the filesystem.
func (e *Engine) ExportExt4PreservingLayout(ctx context.Context, req Ext4LayoutRequest, report func(float64, string)) (Ext4LayoutResult, error) {
	if report == nil {
		report = func(float64, string) {}
	}
	meta := req.Metadata
	if meta.FilesystemType != "ext4" || meta.WasSparse || len(meta.SourceSHA256) != 64 {
		return Ext4LayoutResult{}, apperr.New(apperr.CodeUnsupportedFormat, "保留布局导出需要带有原图指纹的 Raw ext4 工程。", meta.PartitionName)
	}
	if !filepath.IsLocal(req.RelativePath) || req.RelativePath == "." || len(req.Content) == 0 || len(req.Content) > layoutFileLimit {
		return Ext4LayoutResult{}, apperr.New(apperr.CodeInvalidPath, "请选择工程中大小在 1 字节至 256 KiB 之间的原有文件。", req.RelativePath)
	}
	result, err := e.exportExt4Layout(ctx, req, report)
	if err != nil && ctx.Err() == nil {
		err = apperr.Wrap(apperr.CodeImageRepackFailed, "无法保留原镜像布局。"+err.Error(), req.RelativePath, err)
	}
	return result, err
}

func (e *Engine) exportExt4Layout(ctx context.Context, req Ext4LayoutRequest, report func(float64, string)) (Ext4LayoutResult, error) {
	summary, err := InspectImage(req.SourcePath)
	if err != nil {
		return Ext4LayoutResult{}, err
	}
	block := int64(summary.BlockSize)
	if summary.IsSparse || summary.Filesystem != "ext4" || summary.FileBytes != req.Metadata.LogicalImageBytes ||
		block == 0 || summary.TotalBlocks == 0 || summary.TotalBlocks > uint64(summary.FileBytes/block) {
		return Ext4LayoutResult{}, fmt.Errorf("请选择解包时使用的 Raw ext4 原镜像")
	}
	result := Ext4LayoutResult{Partition: req.Metadata.PartitionName, ImagePath: req.OutputPath,
		RelativePath: filepath.ToSlash(req.RelativePath), ImageBytes: summary.FileBytes, FilesystemBytes: int64(summary.TotalBlocks) * block,
		NewFileBytes: len(req.Content)}
	outputDir := filepath.Dir(req.OutputPath)
	space, err := sysinfo.QueryDiskSpace(outputDir)
	if err != nil {
		return Ext4LayoutResult{}, err
	}
	if space.FreeBytes < uint64(result.ImageBytes) {
		return Ext4LayoutResult{}, fmt.Errorf("工程磁盘无法容纳完整镜像，需要至少 %d 字节", result.ImageBytes)
	}
	stage, err := os.MkdirTemp(outputDir, ".ext4-layout-")
	if err != nil {
		return Ext4LayoutResult{}, err
	}
	defer os.RemoveAll(stage)
	const imageName = "partition.img"
	staged := filepath.Join(stage, imageName)
	source, err := os.Open(req.SourcePath)
	if err != nil {
		return Ext4LayoutResult{}, err
	}
	defer source.Close()
	info, err := source.Stat()
	if err != nil || !info.Mode().IsRegular() || info.Size() != summary.FileBytes {
		return Ext4LayoutResult{}, fmt.Errorf("原镜像不是长度匹配的普通文件")
	}
	copyFile, err := os.OpenFile(staged, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return Ext4LayoutResult{}, err
	}
	report(5, "正在复制原镜像并核对工程指纹")
	hash := sha256.New()
	writer := io.MultiWriter(copyFile, hash)
	lastPercent := 5
	err = visitImageRanges(ctx, source, result.ImageBytes, func(chunk []byte, pos int64) error {
		_, err := writer.Write(chunk)
		percent := 5 + int(25*float64(pos+int64(len(chunk)))/float64(result.ImageBytes))
		if percent > lastPercent {
			report(float64(percent), "正在复制原镜像并核对工程指纹")
			lastPercent = percent
		}
		return err
	})
	closeErr := copyFile.Close()
	if err != nil || closeErr != nil {
		return Ext4LayoutResult{}, fmt.Errorf("复制原镜像失败：%v %v", err, closeErr)
	}
	result.SourceSHA256 = hex.EncodeToString(hash.Sum(nil))
	if !strings.EqualFold(result.SourceSHA256, req.Metadata.SourceSHA256) {
		return Ext4LayoutResult{}, fmt.Errorf("原镜像 SHA-256 与解包工程不一致，请选择原图")
	}

	tools, err := e.tools.EnsureExt4Tools(req.ToolsDir)
	if err != nil {
		return Ext4LayoutResult{}, err
	}
	debugArgs := executil.Request{BinaryPath: tools.DebugfsExe, RetryDLLInit: true, WorkDir: stage, Env: toolset.DefaultEnv(), OutputLimit: 65536}
	checkArgs := executil.Request{BinaryPath: tools.E2fsprogsExe, WorkDir: stage, Env: toolset.DefaultEnv(),
		Args: []string{"--unpin-program=e2fsck", "-f", "-n", imageName}, OutputLimit: 65536}
	report(33, "正在检查原文件系统和目标文件的块映射")
	result.FilesystemWarning, err = e.checkLayoutFilesystem(ctx, checkArgs)
	if err != nil {
		return Ext4LayoutResult{}, err
	}
	inode, before, err := readLayoutFile(staged, result.FilesystemBytes, result.RelativePath)
	if err != nil {
		return Ext4LayoutResult{}, err
	}
	result.OldFileBytes = len(before)
	if bytes.Equal(before, req.Content) {
		return Ext4LayoutResult{}, fmt.Errorf("所选属性文件与原图内容一致，请先保存修改")
	}
	blocks := (int64(len(before)) + block - 1) / block
	if (int64(len(req.Content))+block-1)/block != blocks {
		return Ext4LayoutResult{}, fmt.Errorf("修改后的文件跨越了原有文件块边界，无法保留原布局")
	}
	inodeSpec := fmt.Sprintf("<%d>", inode)
	debugArgs.Args = []string{"-R", "imap " + inodeSpec, imageName}
	output, err := e.runner.Run(ctx, debugArgs)
	location := layoutInodeLocation.FindStringSubmatch(output.Stdout)
	if err != nil || location == nil {
		return Ext4LayoutResult{}, fmt.Errorf("无法定位目标 inode：%s", output.CombinedOutput())
	}
	inodeBlock, blockErr := strconv.ParseInt(location[1], 10, 64)
	inBlock, offsetErr := strconv.ParseInt(location[2], 16, 64)
	if blockErr != nil || offsetErr != nil || inodeBlock <= 0 || uint64(inodeBlock) >= summary.TotalBlocks || inBlock > block-128 {
		return Ext4LayoutResult{}, fmt.Errorf("目标 inode 偏移超出文件系统范围")
	}
	inodeOffset := inodeBlock*block + inBlock
	var sb [104]byte
	var rawInode [128]byte
	if _, err := source.ReadAt(sb[:], superblockOff); err != nil {
		return Ext4LayoutResult{}, err
	}
	if _, err := source.ReadAt(rawInode[:], inodeOffset); err != nil {
		return Ext4LayoutResult{}, err
	}
	roFeatures := binary.LittleEndian.Uint32(sb[100:104])
	flags := binary.LittleEndian.Uint32(rawInode[32:36])
	// Shared blocks, bigalloc and verity have rules beyond editing one inode.
	if roFeatures&(0x200|0x4000) != 0 || flags&0x100000 != 0 {
		return Ext4LayoutResult{}, fmt.Errorf("目标使用 bigalloc、共享块或 fs-verity，无法保留布局写回")
	}
	debugArgs.Args = []string{"-R", "dump_extents -l " + inodeSpec, imageName}
	output, err = e.runner.Run(ctx, debugArgs)
	if err != nil {
		return Ext4LayoutResult{}, err
	}
	dataRanges, err := parseLayoutExtents(output.Stdout, blocks, int64(summary.TotalBlocks), block)
	if err != nil {
		return Ext4LayoutResult{}, err
	}
	report(53, "正在把所选文件写入原有数据块")
	allowed, err := writeLayoutData(staged, dataRanges, before, req.Content)
	if err != nil {
		return Ext4LayoutResult{}, err
	}
	if len(before) != len(req.Content) {
		debugArgs.Args = []string{"-w", "-R", fmt.Sprintf("set_inode_field %s size %d", inodeSpec, len(req.Content)), imageName}
		if _, err := e.runner.Run(ctx, debugArgs); err != nil {
			return Ext4LayoutResult{}, err
		}
		// debugfs updates the inode checksum on metadata_csum filesystems.
		allowed = append(allowed, imageRange{inodeOffset + 4, inodeOffset + 8})
		if roFeatures&0x400 != 0 {
			allowed = append(allowed, imageRange{inodeOffset + 0x7c, inodeOffset + 0x7e})
			inodeSize := int64(binary.LittleEndian.Uint16(sb[88:90]))
			if inodeSize >= 132 && inBlock <= block-132 {
				allowed = append(allowed, imageRange{inodeOffset + 0x82, inodeOffset + 0x84})
			}
		}
	}
	report(65, "正在重新读取属性文件并复核 ext4 结构")
	readInode, after, err := readLayoutFile(staged, result.FilesystemBytes, result.RelativePath)
	if err != nil || readInode != inode || !bytes.Equal(after, req.Content) {
		return Ext4LayoutResult{}, fmt.Errorf("成品文件内容或 inode 回读不一致：%v", err)
	}
	warning, err := e.checkLayoutFilesystem(ctx, checkArgs)
	if err != nil || warning != result.FilesystemWarning {
		return Ext4LayoutResult{}, fmt.Errorf("成品文件系统检查与原图结果不一致：%v", err)
	}
	report(78, "正在逐字节核对其他区域及镜像尾部")
	if err := verifyLayoutCopy(ctx, source, staged, allowed, &result, report); err != nil {
		return Ext4LayoutResult{}, err
	}
	if err := ctx.Err(); err != nil {
		return Ext4LayoutResult{}, err
	}
	destination, err := os.OpenFile(req.OutputPath, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0644)
	if err != nil {
		return Ext4LayoutResult{}, err
	}
	if err := destination.Close(); err != nil {
		_ = os.Remove(req.OutputPath)
		return Ext4LayoutResult{}, err
	}
	if err := os.Rename(staged, req.OutputPath); err != nil {
		_ = os.Remove(req.OutputPath)
		return Ext4LayoutResult{}, err
	}
	report(100, "保留布局导出完成，其他字节一致")
	return result, nil
}

func readLayoutFile(image string, fsBytes int64, name string) (uint32, []byte, error) {
	fd, err := os.Open(image)
	if err != nil {
		return 0, nil, err
	}
	defer fd.Close()
	fsys, err := ext4.Read(file.New(fd, true), fsBytes, 0, 512)
	if err != nil {
		return 0, nil, err
	}
	defer fsys.Close()
	info, err := fsys.Stat(name)
	if err != nil {
		return 0, nil, fmt.Errorf("在原镜像中找不到文件 %q：%w", name, err)
	}
	stat, ok := info.Sys().(*ext4.StatT)
	if !ok || !info.Mode().IsRegular() || stat.Nlink != 1 || !stat.Flags.Extents || stat.Flags.InlineData || stat.Flags.Encrypted ||
		stat.Flags.Compressed || stat.Flags.Immutable || stat.Flags.AppendOnly || info.Size() <= 0 || info.Size() > layoutFileLimit {
		return 0, nil, fmt.Errorf("只支持已分配 extent、无硬链接的普通小文件：%s", name)
	}
	entry, err := fsys.OpenFile(name, os.O_RDONLY)
	if err != nil {
		return 0, nil, err
	}
	defer entry.Close()
	content := make([]byte, info.Size())
	_, err = io.ReadFull(entry, content)
	return stat.Ino, content, err
}

func parseLayoutExtents(output string, blocks, totalBlocks, block int64) ([]imageRange, error) {
	var ranges []imageRange
	var next int64
	for _, line := range strings.Split(strings.TrimSpace(output), "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "Level Entries") {
			continue
		}
		fields := layoutExtentLine.FindStringSubmatch(line)
		if fields == nil {
			return nil, fmt.Errorf("文件存在未初始化块或无法识别的 extent 映射：%s", line)
		}
		var numbers [5]int64
		for i := range numbers {
			number, err := strconv.ParseInt(fields[i+1], 10, 64)
			if err != nil {
				return nil, err
			}
			numbers[i] = number
		}
		first, last, physical, physicalLast, count := numbers[0], numbers[1], numbers[2], numbers[3], numbers[4]
		if first != next || last < first || last >= blocks || physical <= 0 || physicalLast < physical || physicalLast >= totalBlocks ||
			count != last-first+1 || count != physicalLast-physical+1 {
			return nil, fmt.Errorf("文件存在空洞、额外分配块或超出范围的 extent")
		}
		ranges = append(ranges, imageRange{physical * block, (physicalLast + 1) * block})
		next = last + 1
	}
	if next != blocks {
		return nil, fmt.Errorf("目标文件的 extent 未覆盖全部数据块")
	}
	return ranges, nil
}

func writeLayoutData(image string, ranges []imageRange, before, content []byte) ([]imageRange, error) {
	fd, err := os.OpenFile(image, os.O_RDWR, 0)
	if err != nil {
		return nil, err
	}
	defer fd.Close()
	data := make([]byte, max(len(before), len(content)))
	copy(data, content) // Clear bytes removed by a shrink within the last block.
	var allowed []imageRange
	for _, extent := range ranges {
		size := min(int(extent.end-extent.start), len(data))
		oldSize := min(size, len(before))
		original := make([]byte, oldSize)
		if _, err := fd.ReadAt(original, extent.start); err != nil || !bytes.Equal(original, before[:oldSize]) {
			return nil, fmt.Errorf("原块内容与独立文件读取不一致：%v", err)
		}
		if _, err := fd.WriteAt(data[:size], extent.start); err != nil {
			return nil, err
		}
		allowed = append(allowed, imageRange{extent.start, extent.start + int64(size)})
		before, data = before[oldSize:], data[size:]
	}
	return allowed, fd.Sync()
}

func (e *Engine) checkLayoutFilesystem(ctx context.Context, req executil.Request) (string, error) {
	result, err := e.runner.Run(ctx, req)
	if err == nil {
		return "", nil
	}
	// The opcust factory sample contains non-set padding in a legacy inode
	// bitmap. Accept only that diagnostic, and require it on both copies.
	const padding = "Padding at end of inode bitmap is not set. Fix? no"
	if result.ExitCode == 4 || result.ExitCode == 1024 {
		found := false
		for _, line := range strings.Split(result.CombinedOutput(), "\n") {
			line = strings.TrimSpace(line)
			switch {
			case line == padding:
				found = true
			case line == "", strings.HasPrefix(line, "Pass "), strings.HasPrefix(line, "e2fsck "),
				strings.HasPrefix(line, "ext2fs_check_if_mount: Can't check if filesystem is mounted due to missing mtab file"),
				strings.HasSuffix(line, ": ********** WARNING: Filesystem still has errors **********"),
				strings.HasSuffix(line, " blocks") && strings.Contains(line, " files ("):
			default:
				return "", err
			}
		}
		if found {
			return "原镜像与成品有相同的旧式 ext4 inode 位图填充告警。", nil
		}
	}
	return "", err
}

func visitImageRanges(ctx context.Context, src io.ReaderAt, size int64, visit func([]byte, int64) error) error {
	buffer := make([]byte, 256<<10)
	for pos := int64(0); pos < size; {
		if err := ctx.Err(); err != nil {
			return err
		}
		chunk := buffer[:min(int64(len(buffer)), size-pos)]
		if _, err := src.ReadAt(chunk, pos); err != nil {
			return err
		}
		if err := visit(chunk, pos); err != nil {
			return err
		}
		pos += int64(len(chunk))
	}
	return nil
}

func verifyLayoutCopy(ctx context.Context, src *os.File, staged string, allowed []imageRange, result *Ext4LayoutResult, report func(float64, string)) error {
	fd, err := os.Open(staged)
	if err != nil {
		return err
	}
	defer fd.Close()
	info, err := fd.Stat()
	if err != nil || info.Size() != result.ImageBytes {
		return fmt.Errorf("成品镜像长度与原图不一致")
	}
	slices.SortFunc(allowed, func(a, b imageRange) int { return cmp.Compare(a.start, b.start) })
	var end int64
	for _, span := range allowed {
		if span.start < end || span.end > result.FilesystemBytes {
			return fmt.Errorf("允许修改的文件块与 inode 范围重叠或越界")
		}
		end = span.end
	}
	sourceHash, outputHash, tailHash := sha256.New(), sha256.New(), sha256.New()
	buffer := make([]byte, 256<<10)
	lastPercent := 78
	err = visitImageRanges(ctx, src, result.ImageBytes, func(before []byte, pos int64) error {
		after := buffer[:len(before)]
		if _, err := fd.ReadAt(after, pos); err != nil {
			return err
		}
		end := pos + int64(len(before))
		cursor := pos
		for len(allowed) > 0 && allowed[0].start < end {
			span := allowed[0]
			from, to := max(pos, span.start), min(end, span.end)
			if !bytes.Equal(before[cursor-pos:from-pos], after[cursor-pos:from-pos]) {
				return fmt.Errorf("目标文件以外的镜像数据发生变化，偏移范围 %d–%d", cursor, from)
			}
			for i := from - pos; i < to-pos; i++ {
				if before[i] != after[i] {
					result.ChangedBytes++
				}
			}
			cursor = to
			if to < span.end {
				break
			}
			allowed = allowed[1:]
		}
		if !bytes.Equal(before[cursor-pos:], after[cursor-pos:]) {
			return fmt.Errorf("目标文件以外的镜像数据发生变化，偏移范围 %d–%d", cursor, end)
		}
		sourceHash.Write(before)
		outputHash.Write(after)
		if end > result.FilesystemBytes {
			tailHash.Write(after[max(0, result.FilesystemBytes-pos):])
		}
		percent := 78 + int(20*float64(end)/float64(result.ImageBytes))
		if percent > lastPercent {
			report(float64(percent), "正在逐字节核对其他区域及镜像尾部")
			lastPercent = percent
		}
		return nil
	})
	if err != nil {
		return err
	}
	if hex.EncodeToString(sourceHash.Sum(nil)) != result.SourceSHA256 {
		return fmt.Errorf("导出期间原镜像发生变化，请重新选择并导出")
	}
	result.SHA256 = hex.EncodeToString(outputHash.Sum(nil))
	if result.FilesystemBytes < result.ImageBytes {
		result.TrailingSHA256 = hex.EncodeToString(tailHash.Sum(nil))
	}
	return nil
}
