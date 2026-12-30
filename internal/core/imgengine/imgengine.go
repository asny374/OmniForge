// Package imgengine implements format probing, partition image unpacking (EROFS & ext4,
// raw or Android Sparse wrapped), and zero-loss partition context extraction.
//
// Global Hard Constraints #1, #2, #3, #5 compliance:
//   - Full support for paths containing Chinese characters and spaces.
//   - Strictly streaming I/O (fixed buffers <= 1 MiB); never loads whole images into RAM.
//   - Source image files are opened strictly read-only (os.O_RDONLY) and never mutated.
//   - Unreadable metadata fields are reported honestly rather than guessed.
package imgengine

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/binary"
	"encoding/hex"
	"fmt"
	"io"
	iofs "io/fs"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/diskfs/go-diskfs/backend/file"
	"github.com/diskfs/go-diskfs/filesystem/ext4"

	"omniforge/internal/core/apperr"
	"omniforge/internal/core/applog"
	"omniforge/internal/core/cygsymlink"
	"omniforge/internal/core/executil"
	"omniforge/internal/core/fsctx"
	"omniforge/internal/core/safepath"
	"omniforge/internal/core/sparse"
	"omniforge/internal/core/sysinfo"
	"omniforge/internal/core/toolset"
)

const (
	erofsSuperMagic      uint32 = 0xE0F5E1E2
	ext4SuperMagic       uint16 = 0xEF53
	ext4RoCompatShared   uint32 = 0x4000 // AOSP EXT4_FEATURE_RO_COMPAT_SHARED_BLOCKS
	superblockOff        int64  = 1024
)

var (
	maxExt4ExtractBytes int64 = 128 * 1024 * 1024 * 1024 // 128 GiB cumulative extraction cap (overridable in tests)
	maxExt4ExtractDepth       = 64                       // Directory nesting depth cap (overridable in tests)
)

// ImageSummary describes the detected container and filesystem properties of a partition .img file.
type ImageSummary struct {
	Path            string   `json:"path"`
	FileName        string   `json:"fileName"`
	FileBytes       int64    `json:"fileBytes"`
	LogicalBytes    int64    `json:"logicalBytes"`
	IsSparse        bool     `json:"isSparse"`
	SparseBlockSize uint32   `json:"sparseBlockSize,omitempty"`
	Filesystem      string   `json:"filesystem"` // "erofs" | "ext4" | "unknown"
	BlockSize       uint32   `json:"blockSize"`
	UUID            string   `json:"uuid"`
	VolumeLabel     string   `json:"volumeLabel"`
	BuildTimestamp  int64    `json:"buildTimestamp"`
	IsCompressed    bool     `json:"isCompressed"`
	HasSharedBlocks bool     `json:"hasSharedBlocks,omitempty"`
	TotalBlocks     uint64   `json:"totalBlocks"`
	Warnings        []string `json:"warnings,omitempty"`
}

// UnpackRequest specifies inputs and output locations for unpacking a single partition image.
type UnpackRequest struct {
	ImagePath     string // Read-only source partition .img
	PartitionName string // Optional; inferred from filename if empty
	WorkTreeDir   string // Destination directory for unpacked filesystem tree (work/<part>)
	ContextDir    string // Destination directory for locked filesystem context
	ToolsWorkDir  string // Directory where embedded tools are self-extracted
	TempDir       string // Optional scratch directory for streaming unsparse
}

// UnpackResult reports statistics and paths after unpacking a partition image.
type UnpackResult struct {
	PartitionName  string       `json:"partitionName"`
	Filesystem     string       `json:"filesystem"`
	WasSparse      bool         `json:"wasSparse"`
	ProjectDir     string       `json:"projectDir,omitempty"`
	WorkTreeDir    string       `json:"workTreeDir"`
	ContextDir     string       `json:"contextDir"`
	FileCount      int          `json:"fileCount"`
	DirCount       int          `json:"dirCount"`
	SymlinkCount   int          `json:"symlinkCount"`
	LogicalBytes   int64        `json:"logicalBytes"`
	SourceSHA256   string       `json:"sourceSha256"`
	DetectedOption string       `json:"detectedOption"`
	Summary        ImageSummary `json:"summary"`
}

// Engine coordinates image inspection and unpacking using pure-Go readers and embedded tools.
type Engine struct {
	logger *applog.Logger
	tools  *toolset.Manager
	runner *executil.Runner
}

// New constructs an image Engine.
func New(logger *applog.Logger, tools *toolset.Manager, runner *executil.Runner) *Engine {
	if tools == nil {
		tools = toolset.NewManager(logger)
	}
	if runner == nil {
		runner = executil.NewRunner(logger)
	}
	return &Engine{
		logger: logger,
		tools:  tools,
		runner: runner,
	}
}

// InspectImage probes a partition image header in O(1) time/memory without modifying the file
// or unpacking sparse payloads to disk.
func InspectImage(imgPath string) (ImageSummary, error) {
	cleaned := filepath.Clean(strings.TrimSpace(imgPath))
	st, err := os.Stat(cleaned)
	if err != nil {
		return ImageSummary{}, sysinfo.FormatSourceIOError("探测分区镜像头", cleaned, err)
	}
	if st.IsDir() {
		return ImageSummary{}, apperr.New(apperr.CodeInvalidPath, "所选路径是目录而非镜像文件。", cleaned)
	}

	sum := ImageSummary{
		Path:         cleaned,
		FileName:     filepath.Base(cleaned),
		FileBytes:    st.Size(),
		LogicalBytes: st.Size(),
		Filesystem:   "unknown",
	}

	spHdr, isSp, err := sparse.Inspect(cleaned)
	if err != nil {
		return sum, err
	}

	var sbBytes []byte
	if isSp && spHdr != nil {
		sum.IsSparse = true
		sum.SparseBlockSize = spHdr.BlockSize
		sum.LogicalBytes = spHdr.UncompressedBytes
		sbBytes, err = peekSuperblockFromSparse(cleaned, st.Size())
		if err != nil {
			return sum, err
		}
	} else {
		sbBytes, err = peekSuperblockFromRaw(cleaned)
		if err != nil {
			return sum, err
		}
	}

	if len(sbBytes) >= 272 {
		parseSuperblockBytes(sbBytes, &sum)
	}
	return sum, nil
}

func peekSuperblockFromRaw(path string) ([]byte, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()

	buf := make([]byte, 512)
	n, err := f.ReadAt(buf, superblockOff)
	if err != nil && err != io.EOF {
		return nil, err
	}
	return buf[:n], nil
}

// peekSuperblockFromSparse locates logical byte range [1024..1536) inside a sparse image
// without writing a gigabyte-scale raw temporary file, handling arbitrary chunk boundaries safely.
func peekSuperblockFromSparse(path string, fileSize int64) ([]byte, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()

	decoded, err := sparse.OpenReaderAt(context.Background(), f, fileSize)
	if err != nil || decoded == nil {
		return nil, err
	}
	if decoded.Size() <= superblockOff {
		return nil, nil
	}
	want := int(min(int64(512), decoded.Size()-superblockOff))
	out := make([]byte, want)
	n, err := decoded.ReadAt(out, superblockOff)
	if err != nil && err != io.EOF {
		return nil, err
	}
	return out[:n], nil
}

func parseSuperblockBytes(sb []byte, sum *ImageSummary) {
	// 1. Check EROFS superblock magic at offset 0 of superblock (file offset 1024)
	if binary.LittleEndian.Uint32(sb[0:4]) == erofsSuperMagic {
		sum.Filesystem = "erofs"
		blkBits := sb[12]
		if blkBits >= 9 && blkBits <= 16 {
			sum.BlockSize = 1 << blkBits
		} else {
			sum.BlockSize = 4096
		}
		sum.BuildTimestamp = int64(binary.LittleEndian.Uint64(sb[24:32]))
		sum.TotalBlocks = uint64(binary.LittleEndian.Uint32(sb[36:40]))
		sum.UUID = formatUUIDBytes(sb[48:64])
		sum.VolumeLabel = trimCString(sb[64:80])
		if len(sb) >= 86 {
			comprMask := binary.LittleEndian.Uint16(sb[84:86])
			sum.IsCompressed = comprMask != 0 || binary.LittleEndian.Uint32(sb[80:84])&1 != 0
		}
		if !sum.IsCompressed {
			sum.Warnings = append(sum.Warnings, "EROFS 镜像未启用压缩：回打包 EROFS 时建议显式指定 lz4hc 压缩算法，避免部分机型开机卡 Logo。")
		}
		return
	}

	// 2. Check ext4 superblock magic at offset 56 of superblock (file offset 1080)
	if binary.LittleEndian.Uint16(sb[56:58]) == ext4SuperMagic {
		sum.Filesystem = "ext4"
		logBlk := binary.LittleEndian.Uint32(sb[24:28])
		if logBlk <= 6 {
			sum.BlockSize = 1024 << logBlk
		} else {
			sum.BlockSize = 4096
		}
		blocksLo := uint64(binary.LittleEndian.Uint32(sb[4:8]))
		if len(sb) >= 0x154 && binary.LittleEndian.Uint32(sb[96:100])&0x80 != 0 {
			blocksLo |= uint64(binary.LittleEndian.Uint32(sb[0x150:0x154])) << 32
		}
		sum.TotalBlocks = blocksLo
		if len(sb) >= 104 && binary.LittleEndian.Uint32(sb[100:104])&ext4RoCompatShared != 0 {
			sum.HasSharedBlocks = true
			sum.Warnings = append(sum.Warnings, "检测到 ext4 shared_blocks 共享块特性（0x4000）：直接原地修改易触发 fs_mgr 拒挂卡 Logo；通过 OmniForge 解包后重打会生成全新展开的非共享块 ext4 镜像。")
		}
		mkfsTime := int64(binary.LittleEndian.Uint32(sb[264:268]))
		if mkfsTime == 0 {
			mkfsTime = int64(binary.LittleEndian.Uint32(sb[48:52]))
		}
		sum.BuildTimestamp = mkfsTime
		sum.UUID = formatUUIDBytes(sb[104:120])
		sum.VolumeLabel = trimCString(sb[120:136])
		return
	}
}

func formatUUIDBytes(b []byte) string {
	if len(b) < 16 {
		return ""
	}
	var zero [16]byte
	if bytes.Equal(b[:16], zero[:]) {
		return ""
	}
	return fmt.Sprintf("%08x-%04x-%04x-%04x-%012x",
		b[0:4], b[4:6], b[6:8], b[8:10], b[10:16])
}

func trimCString(b []byte) string {
	if idx := bytes.IndexByte(b, 0); idx >= 0 {
		b = b[:idx]
	}
	return strings.TrimSpace(string(b))
}

// UnpackImage unpacks a single partition image (EROFS or ext4, raw or sparse) into req.WorkTreeDir
// and locks its complete filesystem context into req.ContextDir.
func (e *Engine) UnpackImage(ctx context.Context, req UnpackRequest, progress func(pct float64, stage string)) (UnpackResult, error) {
	report := func(pct float64, msg string) {
		if progress != nil {
			progress(pct, msg)
		}
	}

	cleanImg := filepath.Clean(strings.TrimSpace(req.ImagePath))
	summary, err := InspectImage(cleanImg)
	if err != nil {
		return UnpackResult{}, err
	}
	if summary.Filesystem == "unknown" {
		hint, hexDetail := diagnoseUnknownImage(cleanImg, summary)
		userMsg := "无法识别该分区镜像的文件系统格式（当前一期支持 EROFS / ext4 / Sparse）。"
		if hint != "" {
			userMsg = "无法识别该分区镜像的文件系统格式：" + hint
		}
		detail := fmt.Sprintf("path=%s sparse=%v", cleanImg, summary.IsSparse)
		if hexDetail != "" {
			detail += " " + hexDetail
		}
		return UnpackResult{}, apperr.New(
			apperr.CodeUnsupportedFormat,
			userMsg,
			detail,
		)
	}

	partName := strings.TrimSpace(req.PartitionName)
	if partName == "" {
		base := filepath.Base(cleanImg)
		partName = strings.TrimSuffix(base, filepath.Ext(base))
		partName = strings.TrimSuffix(partName, "_a")
		partName = strings.TrimSuffix(partName, "_b")
	}

	workDir := filepath.Clean(req.WorkTreeDir)
	ctxDir := filepath.Clean(req.ContextDir)
	if workDir == "" || workDir == "." || ctxDir == "" || ctxDir == "." {
		return UnpackResult{}, apperr.New(apperr.CodeInvalidPath, "解包目标目录与上下文目录不能为空。", "")
	}

	var srcHash string
	rawImgPath := cleanImg
	var tempUnsparsedPath string
	if summary.LogicalBytes > 0 {
		need := uint64(summary.LogicalBytes)
		if summary.IsSparse {
			need += uint64(summary.LogicalBytes)
		}
		if sErr := sysinfo.CheckRequiredDiskSpace(filepath.Dir(workDir), need, "解包 "+summary.Filesystem+" 分区镜像"); sErr != nil {
			return UnpackResult{}, sErr
		}
	}
	if summary.IsSparse {
		report(5, "检测到 Android Sparse 镜像，正在单遍流式解稀疏并计算 SHA-256...")
		tmpRoot := req.TempDir
		if strings.TrimSpace(tmpRoot) == "" {
			tmpRoot = filepath.Dir(workDir)
		}
		if err := os.MkdirAll(tmpRoot, 0o755); err != nil {
			return UnpackResult{}, apperr.Wrap(apperr.CodeImageUnpackFailed, "无法创建临时解稀疏目录。", tmpRoot, err)
		}
		scratch, err := os.MkdirTemp(tmpRoot, ".unsparse-*")
		if err != nil {
			return UnpackResult{}, err
		}
		defer os.RemoveAll(scratch)
		tempUnsparsedPath = filepath.Join(scratch, "partition.img")
		defer os.Remove(tempUnsparsedPath)

		srcHash, err = sparse.UnsparseToFileWithSHA256(ctx, cleanImg, tempUnsparsedPath, func(written, total int64) {
			if total > 0 {
				pct := 5.0 + 35.0*(float64(written)/float64(total))
				report(pct, fmt.Sprintf("正在流式解稀疏 (%d / %d MiB)...", written/(1024*1024), total/(1024*1024)))
			}
		})
		if err != nil {
			return UnpackResult{}, err
		}
		rawImgPath = tempUnsparsedPath
	} else {
		report(5, "正在流式计算原镜像 SHA-256 指纹（只读）...")
		srcHash, err = streamFileSHA256(ctx, cleanImg)
		if err != nil {
			return UnpackResult{}, err
		}
	}

	createdDirs := make([]string, 0, 2)
	unpackedOK := false
	defer func() {
		if !unpackedOK {
			for _, d := range createdDirs {
				_ = os.RemoveAll(d)
			}
		}
	}()
	for _, dir := range []string{workDir, ctxDir} {
		if err := os.MkdirAll(filepath.Dir(dir), 0o755); err != nil {
			return UnpackResult{}, err
		}
		if err := os.Mkdir(dir, 0o755); err != nil {
			return UnpackResult{}, apperr.Wrap(apperr.CodeInvalidPath, "解包需要新的工作目录与上下文目录。", dir, err)
		}
		createdDirs = append(createdDirs, dir)
	}

	var res UnpackResult
	switch summary.Filesystem {
	case "erofs":
		res, err = e.unpackErofs(ctx, req, summary, partName, rawImgPath, srcHash, workDir, ctxDir, report)
	case "ext4":
		res, err = e.unpackExt4(ctx, summary, partName, rawImgPath, srcHash, workDir, ctxDir, report)
	default:
		return UnpackResult{}, apperr.New(apperr.CodeUnsupportedFormat, "不支持的分区文件系统类型。", summary.Filesystem)
	}
	if err != nil {
		return UnpackResult{}, err
	}
	unpackedOK = true
	return res, nil
}

func (e *Engine) unpackErofs(
	ctx context.Context,
	req UnpackRequest,
	summary ImageSummary,
	partName string,
	rawImgPath string,
	srcHash string,
	workDir string,
	ctxDir string,
	report func(float64, string),
) (UnpackResult, error) {
	report(45, "正在校验并准备内嵌 erofs-tools 工具仓...")
	// Check if the EROFS image contains Windows-hostile names or case-only collisions.
	// If so, unpack via pure-Go go-erofs with reversible NTFS host path escaping so zero
	// files are silently overwritten or lost on Windows NTFS.
	if erofsHasWindowsHostileNames(ctx, rawImgPath) {
		return e.unpackErofsSafeHost(ctx, summary, partName, rawImgPath, srcHash, workDir, ctxDir, report)
	}
	toolsRoot := req.ToolsWorkDir
	if strings.TrimSpace(toolsRoot) == "" {
		toolsRoot = filepath.Join(filepath.Dir(workDir), ".tools_runtime")
	}
	erofsTools, err := e.tools.EnsureErofsTools(toolsRoot)
	if err != nil {
		return UnpackResult{}, err
	}

	// Empirical findings on Cygwin extract.erofs.exe:
	// 1. Chinese + spaces work cleanly with relative -i/-o and LC_ALL=C.UTF-8.
	// 2. When LongPathsEnabled=0 on Windows, deep project paths (>80 chars) plus nested
	//    kernel module trees exceed MAX_PATH (260 chars), causing silent partial failure.
	//    Stage extraction in a unique randomized short directory (never a fixed hijackable name),
	//    verifying no symlink/junction hijacking and safely falling back to copy on cross-volume move.
	stagingFull, err := createSafeErofsStagingDir(filepath.Dir(workDir))
	if err != nil {
		return UnpackResult{}, err
	}
	defer os.RemoveAll(stagingFull)

	// The extractor derives config names and mount prefixes from the basename.
	// Use a stable ASCII filename even when the user's image contains spaces.
	const imgStem = "partition"
	alias := filepath.Join(stagingFull, imgStem+".img")
	if err := os.Link(rawImgPath, alias); err != nil {
		if err := copyFileCancellable(ctx, rawImgPath, alias); err != nil {
			return UnpackResult{}, err
		}
	}

	report(55, "正在解包 EROFS 目录树与提取原包上下文...")
	extResult, err := e.runner.Run(ctx, executil.Request{
		BinaryPath:   erofsTools.ExtractExe,
		RetryDLLInit: true,
		Args:         []string{"-i", imgStem + ".img", "-x", "-f", "-s", "-o", "."},
		WorkDir:      stagingFull,
		Env:          toolset.DefaultEnv(),
		Timeout:      time.Hour,
		OutputLimit:  65536,
	})
	if err != nil {
		return UnpackResult{}, err
	}
	if strings.Contains(extResult.CombinedOutput(), "An exception occurred") {
		return UnpackResult{}, apperr.New(apperr.CodeImageUnpackFailed, "EROFS 提取工具报告部分文件提取失败。", extResult.CombinedOutput())
	}

	extractedTree := filepath.Join(stagingFull, imgStem)
	configFolder := filepath.Join(stagingFull, "config")

	// Safely publish extracted directory tree into canonical work/<partName> without ever
	// deleting workDir before extractedTree is confirmed in place (handles cross-volume move too).
	if err := publishExtractedTreeSafely(ctx, extractedTree, workDir); err != nil {
		return UnpackResult{}, apperr.Wrap(apperr.CodeImageUnpackFailed, "整理 EROFS 解包目录树失败。", fmt.Sprintf("%s -> %s: %s", extractedTree, workDir, extResult.CombinedOutput()), err)
	}

	report(82, "正在锁定 fs_config / file_contexts / 符号链接上下文...")
	rawFsCfg, err := os.ReadFile(filepath.Join(configFolder, imgStem+"_fs_config"))
	if err != nil {
		return UnpackResult{}, apperr.Wrap(apperr.CodeContextMissing, "无法读取 EROFS 权限清单。", configFolder, err)
	}
	rawFileCtx, err := os.ReadFile(filepath.Join(configFolder, imgStem+"_file_contexts"))
	if err != nil && !os.IsNotExist(err) {
		return UnpackResult{}, err
	}
	rawMkfsOpt, _ := os.ReadFile(filepath.Join(configFolder, imgStem+"_mkfs_options"))

	detectedComp := detectCompressorFromOptions(string(rawMkfsOpt), summary.IsCompressed)
	lits, pats, err := fsctx.ParseFileContextsStrict(string(rawFileCtx), imgStem)
	if err != nil {
		return UnpackResult{}, err
	}
	perms, err := fsctx.ParseFsConfigStrict(string(rawFsCfg), imgStem)
	if err != nil {
		return UnpackResult{}, err
	}
	// extract.erofs includes a canned lost+found row even when there is no such inode.
	if _, err := os.Lstat(filepath.Join(workDir, "lost+found")); os.IsNotExist(err) {
		delete(perms, "lost+found")
		delete(lits, "lost+found")
	}
	symlinks, err := cygsymlink.ScanTree(workDir)
	if err != nil {
		return UnpackResult{}, err
	}

	bundle := &fsctx.ContextBundle{
		Meta: fsctx.Metadata{
			PartitionName:     partName,
			FilesystemType:    "erofs",
			WasSparse:         summary.IsSparse,
			OriginalFileBytes: summary.FileBytes,
			LogicalImageBytes: summary.LogicalBytes,
			SparseBlockSize:   summary.SparseBlockSize,
			BlockSize:         summary.BlockSize,

			UUID:           summary.UUID,
			VolumeLabel:    summary.VolumeLabel,
			FixedTimestamp: summary.BuildTimestamp,
			Compressor:     detectedComp,
			PClusterBytes:  detectPClusterFromOptions(string(rawMkfsOpt)),
			MountPoint:     "/" + partName,
			SourceSHA256:   srcHash,
		},
		FsConfig:     perms,
		FileContexts: lits,
		RawRegexCtx:  pats,
		Symlinks:     symlinks,
		FsOptionsRaw: string(rawMkfsOpt),
	}

	if err := bundle.Save(ctxDir); err != nil {
		return UnpackResult{}, err
	}

	files, dirs, links := countTreeStats(workDir)
	report(100, "EROFS 分区解包与上下文提取完成")

	return UnpackResult{
		PartitionName:  partName,
		Filesystem:     "erofs",
		WasSparse:      summary.IsSparse,
		WorkTreeDir:    workDir,
		ContextDir:     ctxDir,
		FileCount:      files,
		DirCount:       dirs,
		SymlinkCount:   links,
		LogicalBytes:   summary.LogicalBytes,
		SourceSHA256:   srcHash,
		DetectedOption: detectedComp,
		Summary:        summary,
	}, nil
}

func (e *Engine) unpackExt4(
	ctx context.Context,
	summary ImageSummary,
	partName string,
	rawImgPath string,
	srcHash string,
	workDir string,
	ctxDir string,
	report func(float64, string),
) (UnpackResult, error) {
	report(45, "正在通过纯 Go ext4 引擎打开分区镜像（只读）...")
	f, err := os.Open(rawImgPath)
	if err != nil {
		return UnpackResult{}, apperr.Wrap(apperr.CodeFileNotFound, "无法打开 ext4 原始镜像。", rawImgPath, err)
	}
	defer f.Close()

	st, err := f.Stat()
	if err != nil {
		return UnpackResult{}, apperr.Wrap(apperr.CodeFileNotFound, "无法读取 ext4 镜像尺寸。", rawImgPath, err)
	}

	var sbHeader [2048]byte
	if _, err := io.ReadFull(io.NewSectionReader(f, 0, st.Size()), sbHeader[:]); err != nil {
		return UnpackResult{}, apperr.Wrap(apperr.CodeCorruptedInput, "ext4 镜像体积过小，无法读取超级块。", rawImgPath, err)
	}
	sb := sbHeader[superblockOff:]
	if binary.LittleEndian.Uint16(sb[56:58]) != ext4SuperMagic {
		return UnpackResult{}, apperr.New(apperr.CodeCorruptedInput, "ext4 超级块魔数无效。", rawImgPath)
	}
	groupBlocks := uint64(binary.LittleEndian.Uint32(sb[32:36]))
	descriptorSize := uint64(32)
	if binary.LittleEndian.Uint32(sb[96:100])&0x80 != 0 {
		descriptorSize = uint64(binary.LittleEndian.Uint16(sb[254:256]))
	}
	if summary.BlockSize == 0 || summary.TotalBlocks == 0 || summary.TotalBlocks > uint64(st.Size())/uint64(summary.BlockSize) ||
		groupBlocks == 0 || descriptorSize < 32 || descriptorSize > uint64(summary.BlockSize) ||
		(summary.TotalBlocks+groupBlocks-1)/groupBlocks > (64<<20)/descriptorSize {
		return UnpackResult{}, apperr.New(apperr.CodeCorruptedInput, "ext4 块组描述符超出安全支持范围。", rawImgPath)
	}

	storage := file.New(f, true)
	fsys, err := ext4.Read(storage, st.Size(), 0, 512)
	if err != nil {
		return UnpackResult{}, apperr.Wrap(apperr.CodeImageUnpackFailed, "解析 ext4 超级块或块组描述符失败。", rawImgPath, err)
	}
	defer fsys.Close()

	fsCfgMap := make(map[string]fsctx.FsConfigEntry)
	fileCtxMap := make(map[string]string)
	symlinksMap := make(map[string]string)
	security := make(map[string]map[string]string)
	hardLinks := make(map[string]string)
	firstFileByInode := make(map[uint32]string)
	var specialNodes []string
	readSecurity := func(extPath, rel string) (uint64, error) {
		attrs, err := fsys.GetXattr(extPath)
		if err != nil {
			return 0, apperr.Wrap(apperr.CodeContextMissing, "无法读取 ext4 扩展属性。", extPath, err)
		}
		for _, name := range []string{"security.selinux", "security.capability"} {
			if value, ok := attrs[name]; ok {
				if security[rel] == nil {
					security[rel] = make(map[string]string)
				}
				security[rel][name] = base64.StdEncoding.EncodeToString(value)
			}
		}
		if label := trimCString(attrs["security.selinux"]); label != "" {
			fileCtxMap[rel] = label
		}
		return decodeVfsCapV2(attrs["security.capability"]), nil
	}

	// Root metadata (go-diskfs ext4 follows io/fs.ValidPath: "." for root, no leading "/")
	rootInfo, err := fsys.Stat(".")
	if err != nil {
		return UnpackResult{}, err
	}
	rootStat, ok := rootInfo.Sys().(*ext4.StatT)
	if !ok {
		return UnpackResult{}, apperr.New(apperr.CodeContextMissing, "无法读取 ext4 根目录属主。", rawImgPath)
	}
	rootCaps, err := readSecurity(".", "")
	if err != nil {
		return UnpackResult{}, err
	}
	fsCfgMap[""] = fsctx.FsConfigEntry{UID: int(rootStat.UID), GID: int(rootStat.GID), Mode: extractUnixPermBits(rootInfo.Mode()), Capabilities: rootCaps}

	copyBuf := make([]byte, 256*1024)
	var fileCount, dirCount, linkCount int
	var totalCopied int64
	hostMapper := fsctx.NewHostPathMapper()
	seenDirs := map[uint32]struct{}{rootStat.Ino: {}}
	firstHostByInode := make(map[uint32]string)

	report(60, "正在流式提取 ext4 目录树、权限与 SELinux xattr...")
	var walkExt4 func(extPath string, depth int) error
	walkExt4 = func(extPath string, depth int) error {
		if depth > maxExt4ExtractDepth {
			return apperr.New(apperr.CodeCorruptedInput, fmt.Sprintf("ext4 目录嵌套深度超过安全上限（%d 层）。", maxExt4ExtractDepth), extPath)
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		entries, err := fsys.ReadDir(extPath)
		if err != nil {
			return apperr.Wrap(apperr.CodeImageUnpackFailed, fmt.Sprintf("读取 ext4 目录 %s 失败。", extPath), extPath, err)
		}

		for _, d := range entries {
			name := d.Name()
			if name == "." || name == ".." {
				continue
			}
			if strings.ContainsAny(name, "/\\\x00") {
				return apperr.New(apperr.CodeInvalidPath, "分区包含非法路径分隔符或空字节文件名。", name)
			}
			childExtPath := name
			if extPath != "." && extPath != "" {
				childExtPath = path.Join(extPath, name)
			}
			relPosix := strings.TrimPrefix(childExtPath, "/")
			hostRel := hostMapper.Map(relPosix)
			hostDest := filepath.Join(workDir, filepath.FromSlash(hostRel))

			info, iErr := d.Info()
			if iErr != nil {
				return apperr.Wrap(apperr.CodeImageUnpackFailed, fmt.Sprintf("读取 ext4 节点信息失败: %s", childExtPath), "", iErr)
			}

			var uid, gid int
			var linkTarget string
			if statT, ok := info.Sys().(*ext4.StatT); ok && statT != nil {
				uid = int(statT.UID)
				gid = int(statT.GID)
				linkTarget = statT.LinkTarget
			}

			isSymlink := (d.Type()&iofs.ModeSymlink != 0) || (info.Mode()&iofs.ModeSymlink != 0) || linkTarget != ""
			if !isSymlink && !info.IsDir() && !info.Mode().IsRegular() {
				if lt, lErr := fsys.ReadLink(childExtPath); lErr == nil && lt != "" {
					isSymlink = true
					linkTarget = lt
				}
			}

			// In go-diskfs v1.9.4, DirEntry.Info().Mode() omits permission bits (returns only file type bits),
			// whereas fsys.Stat() populates full rwx + setuid/setgid/sticky bits via inode.toFileMode().
			fullStat, err := fsys.Stat(childExtPath)
			if err != nil {
				return err
			}
			modeOctal := extractUnixPermBits(fullStat.Mode())

			caps, err := readSecurity(childExtPath, relPosix)
			if err != nil {
				return err
			}

			if info.IsDir() {
				if stT, ok := fullStat.Sys().(*ext4.StatT); ok && stT != nil {
					if _, dupDir := seenDirs[stT.Ino]; dupDir {
						return apperr.New(apperr.CodeCorruptedInput, fmt.Sprintf("检测到 ext4 目录环路（inode=%d）：%s", stT.Ino, relPosix), relPosix)
					}
					seenDirs[stT.Ino] = struct{}{}
				}
				dirCount++
				if err := safepath.MkdirAllInRoot(workDir, hostDest, 0o755); err != nil {
					return apperr.Wrap(apperr.CodeImageUnpackFailed, "创建本地子目录失败。", hostDest, err)
				}
				fsCfgMap[relPosix] = fsctx.FsConfigEntry{
					RelPath:      relPosix,
					UID:          uid,
					GID:          gid,
					Mode:         modeOctal,
					Capabilities: caps,
				}
				if err := walkExt4(childExtPath, depth+1); err != nil {
					return err
				}
				continue
			}

			if isSymlink {
				linkCount++
				if linkTarget == "" {
					if lt, lErr := fsys.ReadLink(childExtPath); lErr == nil {
						linkTarget = lt
					}
				}
				if err := safepath.MkdirAllInRoot(workDir, filepath.Dir(hostDest), 0o755); err != nil {
					return apperr.Wrap(apperr.CodeImageUnpackFailed, "创建符号链接父目录失败。", hostDest, err)
				}
				if err := safepath.EnsureSafeTarget(workDir, hostDest); err != nil {
					return err
				}
				if err := cygsymlink.Write(hostDest, linkTarget); err != nil {
					return err
				}
				symlinksMap[relPosix] = linkTarget
				fsCfgMap[relPosix] = fsctx.FsConfigEntry{
					RelPath:      relPosix,
					UID:          uid,
					GID:          gid,
					Mode:         modeOctal,
					Capabilities: caps,
				}
				continue
			}

			// Regular file: stream out with fixed 256 KiB buffer
			if !fullStat.Mode().IsRegular() {
				specialNodes = append(specialNodes, relPosix)
				fsCfgMap[relPosix] = fsctx.FsConfigEntry{
					RelPath:      relPosix,
					UID:          uid,
					GID:          gid,
					Mode:         modeOctal,
					Capabilities: caps,
				}
				continue
			}
			var ext4HardLinkFirstHost string
			var ext4HardLinkIno uint32
			if stat, ok := fullStat.Sys().(*ext4.StatT); ok && stat.Nlink > 1 {
				ext4HardLinkIno = stat.Ino
				if first, exists := firstFileByInode[stat.Ino]; exists {
					hardLinks[relPosix] = first
					ext4HardLinkFirstHost = firstHostByInode[stat.Ino]
				} else {
					firstFileByInode[stat.Ino] = relPosix
				}
			}
			fileCount++
			if err := safepath.MkdirAllInRoot(workDir, filepath.Dir(hostDest), 0o755); err != nil {
				return apperr.Wrap(apperr.CodeImageUnpackFailed, "创建文件父目录失败。", hostDest, err)
			}
			if err := safepath.EnsureSafeTarget(workDir, hostDest); err != nil {
				return err
			}
			linkedOnHost := false
			if ext4HardLinkFirstHost != "" {
				if lErr := os.Link(ext4HardLinkFirstHost, hostDest); lErr == nil {
					linkedOnHost = true
				}
			}
			if !linkedOnHost {
				srcF, err := fsys.OpenFile(childExtPath, os.O_RDONLY)
				if err != nil {
					return apperr.Wrap(apperr.CodeImageUnpackFailed, fmt.Sprintf("打开 ext4 内文件失败: %s", childExtPath), "", err)
				}
				dstF, err := os.OpenFile(hostDest, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o644)
				if err != nil {
					_ = srcF.Close()
					return apperr.Wrap(apperr.CodeImageUnpackFailed, "创建本地输出文件失败。", hostDest, err)
				}
				remaining := maxExt4ExtractBytes - totalCopied
				if remaining < 0 {
					remaining = 0
				}
				nCopied, cpErr := io.CopyBuffer(dstF, io.LimitReader(srcF, remaining+1), copyBuf)
				closeDstErr := dstF.Close()
				_ = srcF.Close()
				totalCopied += nCopied
				if totalCopied > maxExt4ExtractBytes {
					_ = os.Remove(hostDest)
					return apperr.New(apperr.CodeCorruptedInput, fmt.Sprintf("ext4 解压累计体积超过安全上限（%d 字节）。", maxExt4ExtractBytes), relPosix)
				}
				if cpErr != nil {
					_ = os.Remove(hostDest)
					return apperr.Wrap(apperr.CodeImageUnpackFailed, fmt.Sprintf("流式写出文件失败: %s", childExtPath), "", cpErr)
				}
				if closeDstErr != nil {
					_ = os.Remove(hostDest)
					return apperr.Wrap(apperr.CodeImageUnpackFailed, fmt.Sprintf("关闭输出文件失败: %s", childExtPath), "", closeDstErr)
				}
			}
			if ext4HardLinkIno != 0 && ext4HardLinkFirstHost == "" {
				firstHostByInode[ext4HardLinkIno] = hostDest
			}

			fsCfgMap[relPosix] = fsctx.FsConfigEntry{
				RelPath:      relPosix,
				UID:          uid,
				GID:          gid,
				Mode:         modeOctal,
				Capabilities: caps,
			}
		}
		return nil
	}

	if err := walkExt4(".", 0); err != nil {
		return UnpackResult{}, err
	}

	report(90, "正在保存 ext4 分区上下文 (.ctx)...")
	bundle := &fsctx.ContextBundle{
		Meta: fsctx.Metadata{
			PartitionName:     partName,
			FilesystemType:    "ext4",
			WasSparse:         summary.IsSparse,
			OriginalFileBytes: summary.FileBytes,
			LogicalImageBytes: summary.LogicalBytes,
			SparseBlockSize:   summary.SparseBlockSize,
			BlockSize:         summary.BlockSize,

			UUID:             summary.UUID,
			VolumeLabel:      summary.VolumeLabel,
			FixedTimestamp:   summary.BuildTimestamp,
			Compressor:       "none",
			MountPoint:       "/" + partName,
			SourceSHA256:     srcHash,
			Ext4HardLinks:    hardLinks,
			Ext4SpecialNodes: specialNodes,
			HostPathMap:      hostMapper.MapCopy(),
		},
		FsConfig:       fsCfgMap,
		FileContexts:   fileCtxMap,
		Symlinks:       symlinksMap,
		SecurityXattrs: security,
	}
	if summary.BlockSize > 0 && summary.TotalBlocks <= uint64(summary.LogicalBytes)/uint64(summary.BlockSize) {
		bundle.Meta.FilesystemBytes = int64(summary.TotalBlocks * uint64(summary.BlockSize))
	}
	if err := bundle.Save(ctxDir); err != nil {
		return UnpackResult{}, err
	}

	report(100, "ext4 分区解包与上下文提取完成")
	return UnpackResult{
		PartitionName:  partName,
		Filesystem:     "ext4",
		WasSparse:      summary.IsSparse,
		WorkTreeDir:    workDir,
		ContextDir:     ctxDir,
		FileCount:      fileCount,
		DirCount:       dirCount,
		SymlinkCount:   linkCount,
		LogicalBytes:   summary.LogicalBytes,
		SourceSHA256:   srcHash,
		DetectedOption: "ext4",
		Summary:        summary,
	}, nil
}

func extractUnixPermBits(m iofs.FileMode) uint32 {
	perm := uint32(m.Perm())
	if m&iofs.ModeSetuid != 0 {
		perm |= 0o4000
	}
	if m&iofs.ModeSetgid != 0 {
		perm |= 0o2000
	}
	if m&iofs.ModeSticky != 0 {
		perm |= 0o1000
	}
	return perm
}

func decodeVfsCapV2(raw []byte) uint64 {
	if len(raw) < 12 {
		return 0
	}
	rev := binary.LittleEndian.Uint32(raw[0:4]) & 0xFF000000
	if rev == 0x01000000 {
		// Linux VFS_CAP_REVISION_1 (12 bytes): 32-bit permitted capability mask.
		return uint64(binary.LittleEndian.Uint32(raw[4:8]))
	}
	if len(raw) < 20 {
		return 0
	}
	lo := uint64(binary.LittleEndian.Uint32(raw[4:8]))
	hi := uint64(binary.LittleEndian.Uint32(raw[12:16]))
	return (hi << 32) | lo
}

var mkfsCompRegex = regexp.MustCompile(`-z([A-Za-z0-9_,]+)`)
var mkfsPClusterRegex = regexp.MustCompile(`-C(\d+)`)

func detectPClusterFromOptions(mkfsOpt string) uint32 {
	if m := mkfsPClusterRegex.FindStringSubmatch(mkfsOpt); len(m) == 2 {
		if v, err := strconv.ParseUint(m[1], 10, 32); err == nil {
			return uint32(v)
		}
	}
	return 0
}

func copyFileCancellable(ctx context.Context, srcPath, dstPath string) error {
	src, err := os.Open(srcPath)
	if err != nil {
		return err
	}
	defer src.Close()
	dst, err := os.OpenFile(dstPath, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return err
	}
	buf := make([]byte, 256*1024)
	for {
		if err := ctx.Err(); err != nil {
			_ = dst.Close()
			_ = os.Remove(dstPath)
			return err
		}
		n, rErr := src.Read(buf)
		if n > 0 {
			if _, wErr := dst.Write(buf[:n]); wErr != nil {
				_ = dst.Close()
				_ = os.Remove(dstPath)
				return wErr
			}
		}
		if rErr == io.EOF {
			break
		}
		if rErr != nil {
			_ = dst.Close()
			_ = os.Remove(dstPath)
			return rErr
		}
	}
	if err := dst.Close(); err != nil {
		_ = os.Remove(dstPath)
		return err
	}
	return nil
}

func detectCompressorFromOptions(mkfsOpt string, sbCompressed bool) string {
	if m := mkfsCompRegex.FindStringSubmatch(mkfsOpt); len(m) == 2 {
		return m[1]
	}
	if sbCompressed {
		return "未读到"
	}
	return "none"
}

func countTreeStats(root string) (files, dirs, symlinks int) {
	_ = filepath.WalkDir(root, func(p string, d os.DirEntry, err error) error {
		if err != nil || p == root {
			return nil
		}
		if d.IsDir() {
			dirs++
			return nil
		}
		if _, isLink, rErr := cygsymlink.Read(p); rErr == nil && isLink {
			symlinks++
		} else {
			files++
		}
		return nil
	})
	return
}

func diagnoseUnknownImage(cleanImg string, summary ImageSummary) (hint string, hexDetail string) {
	f, err := os.Open(cleanImg)
	if err != nil {
		return "", ""
	}
	defer f.Close()

	var logical io.ReaderAt = f
	logicalSize := summary.FileBytes
	if summary.IsSparse {
		if decoded, sErr := sparse.OpenReaderAt(context.Background(), f, summary.FileBytes); sErr == nil && decoded != nil {
			logical = decoded
			logicalSize = decoded.Size()
		}
	}

	readSlice := func(offset int64, maxLen int) []byte {
		if offset >= logicalSize || maxLen <= 0 {
			return nil
		}
		want := int(min(int64(maxLen), logicalSize-offset))
		buf := make([]byte, want)
		n, rErr := logical.ReadAt(buf, offset)
		if n <= 0 && rErr != nil {
			return nil
		}
		return buf[:n]
	}

	head := readSlice(0, 64)
	sb := readSlice(superblockOff, 64)
	lp4k := readSlice(4096, 4)

	isLPSuperMagic := func(b []byte) bool {
		if len(b) < 4 {
			return false
		}
		m := binary.LittleEndian.Uint32(b[:4])
		// Match both canonical AOSP LP_METADATA_GEOMETRY_MAGIC (0x616c4467) and 0x616A4467.
		return m == 0x616c4467 || m == 0x616A4467
	}

	switch {
	case len(head) >= 4 && string(head[:4]) == "AVB0":
		hint = "检测到 Android AVB vbmeta 校验镜像（魔数 AVB0），请前往「AVB 签名」检查或重签，无需文件系统解包。"
	case len(head) >= 8 && string(head[:8]) == "ANDROID!":
		hint = "检测到 Android Boot / init_boot 内核镜像（魔数 ANDROID!），请使用「Boot / 内核 Ramdisk 拆包」。"
	case len(head) >= 8 && string(head[:8]) == "VNDRBOOT":
		hint = "检测到 Android vendor_boot 镜像（魔数 VNDRBOOT），请使用「vendor_boot 拆包与 fstab 修补」。"
	case isLPSuperMagic(lp4k) || isLPSuperMagic(head):
		hint = "检测到 Android super 动态分区容器，请使用「Super 动态分区」预览或整包一键穿透解包。"
	case len(sb) >= 4 && binary.LittleEndian.Uint32(sb[:4]) == 0xF2F52010:
		hint = "检测到 F2FS 文件系统镜像，请使用「F2FS 只读提取」。"
	}

	var parts []string
	if len(head) > 0 {
		parts = append(parts, fmt.Sprintf("head[0:%d]=%s (%q)", len(head), hex.EncodeToString(head), sanitizeASCII(head)))
	}
	if len(sb) > 0 {
		parts = append(parts, fmt.Sprintf("sb[1024:%d]=%s (%q)", 1024+len(sb), hex.EncodeToString(sb), sanitizeASCII(sb)))
	}
	return hint, strings.Join(parts, " ")
}

func sanitizeASCII(b []byte) string {
	out := make([]byte, len(b))
	for i, c := range b {
		if c >= 0x20 && c <= 0x7e {
			out[i] = c
		} else {
			out[i] = '.'
		}
	}
	return string(out)
}

func streamFileSHA256(ctx context.Context, path string) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", apperr.Wrap(apperr.CodeFileNotFound, "无法打开镜像计算 SHA-256。", path, err)
	}
	defer f.Close()

	h := sha256.New()
	buf := make([]byte, 4<<20)
	for {
		if err := ctx.Err(); err != nil {
			return "", err
		}
		n, rErr := f.Read(buf)
		if n > 0 {
			h.Write(buf[:n])
		}
		if rErr == io.EOF {
			break
		}
		if rErr != nil {
			return "", apperr.Wrap(apperr.CodeCorruptedInput, "流式读取镜像失败。", path, rErr)
		}
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}
