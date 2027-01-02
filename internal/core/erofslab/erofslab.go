// Package erofslab implements the three EROFS repacking routes specified in Section 2 & Section 9,
// along with the automated Phase 1 Inaugural EROFS Validation Experiment ("EROFS 验证实验"):
//
//  1. Route A (cygwin_dir): Cygwin mkfs.erofs directory mode (primary production route)
//  2. Route B (tar_stream): Tarball stream mode (mkfs.erofs --tar=f with PAX SELinux xattrs & native symlinks)
//  3. Route C (go_erofs_plain): Pure-Go github.com/erofs/go-erofs uncompressed builder
//
// Each route output is verified via fsck.erofs AND re-unpacked to cross-check file content digests,
// fs_config (UID/GID/Mode), SELinux file_contexts labels, and POSIX symlink targets against the source baseline.
package erofslab

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	iofs "io/fs"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"time"

	erofs "github.com/erofs/go-erofs"

	"omniforge/internal/core/apperr"
	"omniforge/internal/core/applog"
	"omniforge/internal/core/cygsymlink"
	"omniforge/internal/core/executil"
	"omniforge/internal/core/fsctx"
	"omniforge/internal/core/imgengine"
	"omniforge/internal/core/toolset"
)

// RouteID identifies one of the three EROFS writing strategies.
type RouteID string

const (
	RouteCygwinDir    RouteID = "cygwin_dir"
	RouteTarStream    RouteID = "tar_stream"
	RouteGoErofsPlain RouteID = "go_erofs_plain"
)

// RepackRequest configures a single EROFS repack operation from an unpacked directory + context.
type RepackRequest struct {
	Route              RouteID
	WorkTreeDir        string
	ContextDir         string
	OutputImagePath    string
	ToolsWorkDir       string
	CompressorOverride string // Optional; defaults to ContextBundle.Meta.Compressor (ignored by go_erofs_plain)
	PClusterOverride   uint32 // Optional; only set >4096 when target kernel >= 5.13 (Spec Section 11.5)
	MinGWMkfsBinary    string // Optional external native MinGW mkfs.erofs.exe path for Route B
}

// RepackOutcome describes the artifact and timing of a single EROFS repack route.
type RepackOutcome struct {
	Route       RouteID `json:"route"`
	RouteLabel  string  `json:"routeLabel"`
	BinaryNote  string  `json:"binaryNote"`
	ImagePath   string  `json:"imagePath"`
	ImageBytes  int64   `json:"imageBytes"`
	ImageSHA256 string  `json:"imageSha256"`
	Compressor  string  `json:"compressor"`
	ElapsedMs   int64   `json:"elapsedMs"`
}

// RouteVerification captures the complete verification metrics of one route against the baseline image.
type RouteVerification struct {
	Outcome           RepackOutcome     `json:"outcome"`
	BuildSucceeded    bool              `json:"buildSucceeded"`
	BuildError        string            `json:"buildError,omitempty"`
	FsckPassed        bool              `json:"fsckPassed"`
	FsckOutput        string            `json:"fsckOutput,omitempty"`
	FilesChecked      int               `json:"filesChecked"`
	FileHashesMatched bool              `json:"fileHashesMatched"`
	FsConfigMatched   int               `json:"fsConfigMatched"`
	FsConfigTotal     int               `json:"fsConfigTotal"`
	SelinuxMatched    int               `json:"selinuxMatched"`
	SelinuxTotal      int               `json:"selinuxTotal"`
	UnlabelledNodes   int               `json:"unlabelledNodes,omitempty"`
	SymlinksMatched   int               `json:"symlinksMatched"`
	SymlinksTotal     int               `json:"symlinksTotal"`
	Mismatches        []string          `json:"mismatches,omitempty"`
	OverallPassed     bool              `json:"overallPassed"`
	CompressionRetry  *CompressionRetry `json:"compressionRetry,omitempty"`
}

type CompressionRetry struct {
	OriginalCompressor string   `json:"originalCompressor"`
	OriginalBinaryNote string   `json:"originalBinaryNote,omitempty"`
	OriginalSHA256     string   `json:"originalSha256"`
	OriginalElapsedMs  int64    `json:"originalElapsedMs"`
	ReplacementTool    string   `json:"replacementTool,omitempty"`
	Mismatches         []string `json:"mismatches"`
	Error              string   `json:"error,omitempty"`
}

// ExperimentRequest configures a full 3-route EROFS validation experiment.
type ExperimentRequest struct {
	SourceImagePath string // Existing factory/sample EROFS .img (raw or sparse)
	OutputDir       string // Directory where unpacked baseline, 3 repacked images, and reports are written
	ToolsWorkDir    string // Directory for self-extracted embedded tools
	MinGWMkfsBinary string // Optional external MinGW mkfs.erofs path
}

// ExperimentReport is the structured deliverable of Spec Section 9's Inaugural EROFS Experiment.
type ExperimentReport struct {
	GeneratedAt        string              `json:"generatedAt"`
	SourceImagePath    string              `json:"sourceImagePath"`
	SourceSHA256       string              `json:"sourceSha256"`
	SourceFileBytes    int64               `json:"sourceFileBytes"`
	SourceLogicalBytes int64               `json:"sourceLogicalBytes"`
	PartitionName      string              `json:"partitionName"`
	OriginalCompressor string              `json:"originalCompressor"`
	BaselineFiles      int                 `json:"baselineFiles"`
	BaselineDirs       int                 `json:"baselineDirs"`
	BaselineSymlinks   int                 `json:"baselineSymlinks"`
	OutputDir          string              `json:"outputDir"`
	MarkdownReportPath string              `json:"markdownReportPath"`
	JSONReportPath     string              `json:"jsonReportPath"`
	Routes             []RouteVerification `json:"routes"`
	AllRoutesPassed    bool                `json:"allRoutesPassed"`
}

// Lab orchestrates EROFS repacking, fsck verification, and 3-route comparative experiments.
type Lab struct {
	logger *applog.Logger
	tools  *toolset.Manager
	runner *executil.Runner
	imgEng *imgengine.Engine
}

// New constructs an EROFS Lab service.
func New(logger *applog.Logger, tools *toolset.Manager, runner *executil.Runner) *Lab {
	if tools == nil {
		tools = toolset.NewManager(logger)
	}
	if runner == nil {
		runner = executil.NewRunner(logger)
	}
	return &Lab{
		logger: logger,
		tools:  tools,
		runner: runner,
		imgEng: imgengine.New(logger, tools, runner),
	}
}

func resolveRealPathForContainCheck(raw string) (string, error) {
	abs, err := filepath.Abs(filepath.Clean(raw))
	if err != nil {
		return "", err
	}
	if ev, eErr := resolveExistingRealPath(abs); eErr == nil && ev != "" {
		return filepath.Clean(ev), nil
	}
	cur := abs
	var tail []string
	for {
		parent := filepath.Dir(cur)
		if parent == cur {
			return abs, nil
		}
		tail = append(tail, filepath.Base(cur))
		cur = parent
		if ev, eErr := resolveExistingRealPath(cur); eErr == nil && ev != "" {
			res := ev
			for i := len(tail) - 1; i >= 0; i-- {
				res = filepath.Join(res, tail[i])
			}
			return filepath.Clean(res), nil
		}
	}
}

func isPathInsideDirResolved(dirPath, candidatePath string) bool {
	absDir, err1 := filepath.Abs(filepath.Clean(dirPath))
	absCand, err2 := filepath.Abs(filepath.Clean(candidatePath))
	checkPair := func(base, target string) bool {
		if runtime.GOOS == "windows" {
			base = strings.ToLower(base)
			target = strings.ToLower(target)
		}
		if base == target {
			return true
		}
		rel, err := filepath.Rel(base, target)
		return err == nil && filepath.IsLocal(rel)
	}
	if err1 == nil && err2 == nil && checkPair(absDir, absCand) {
		return true
	}
	realDir, err3 := resolveRealPathForContainCheck(dirPath)
	realCand, err4 := resolveRealPathForContainCheck(candidatePath)
	if err3 == nil && err4 == nil && checkPair(realDir, realCand) {
		return true
	}
	return false
}

// Repack builds an EROFS image from an unpacked directory tree and locked ContextDir using the chosen route.
func (l *Lab) Repack(ctx context.Context, req RepackRequest) (RepackOutcome, error) {
	workDir := filepath.Clean(req.WorkTreeDir)
	ctxDir := filepath.Clean(req.ContextDir)
	outImg := filepath.Clean(req.OutputImagePath)

	bundle, err := fsctx.Load(ctxDir)
	if err != nil {
		return RepackOutcome{}, err
	}
	if isPathInsideDirResolved(workDir, outImg) {
		return RepackOutcome{}, apperr.New(apperr.CodeInvalidPath, "回打包输出镜像不能放在源工作树目录内部（含符号链接/联接点别名，会递归包含自身）。", outImg)
	}
	if err := filepath.WalkDir(workDir, func(p string, d os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if m := d.Type(); m&(os.ModeNamedPipe|os.ModeDevice|os.ModeCharDevice|os.ModeSocket) != 0 {
			return apperr.New(apperr.CodeUnsupportedFormat, "工作树包含不支持的特殊设备或管道文件，已中止回打包。", p)
		}
		rel, err := filepath.Rel(workDir, p)
		if err != nil {
			return err
		}
		if rel == "." {
			rel = ""
		}
		origRel := ""
		if rel != "" {
			origRel = bundle.OrigPath(filepath.ToSlash(rel))
		}
		if _, ok := bundle.FsConfig[origRel]; !ok {
			return apperr.New(apperr.CodeContextMissing, "文件缺少原始权限记录。", origRel)
		}
		return nil
	}); err != nil {
		return RepackOutcome{}, err
	}
	if err := os.MkdirAll(filepath.Dir(outImg), 0o755); err != nil {
		return RepackOutcome{}, apperr.Wrap(apperr.CodeImageRepackFailed, "无法创建回打包输出目录。", outImg, err)
	}
	dest, err := os.OpenFile(outImg, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return RepackOutcome{}, apperr.Wrap(apperr.CodeImageRepackFailed, "无法创建新镜像，请使用空闲的输出路径。", outImg, err)
	}
	completed := false
	defer func() {
		if !completed {
			_ = os.Remove(outImg)
		}
	}()
	if err = dest.Close(); err != nil {
		return RepackOutcome{}, err
	}

	comp := strings.TrimSpace(req.CompressorOverride)
	if comp == "" {
		comp = strings.TrimSpace(bundle.Meta.Compressor)
	}
	if (comp == "" || comp == "未读到") && req.Route != RouteGoErofsPlain {
		algoReport := imgengine.DetectErofsCompressionSupport("", "")
		_, valErr := imgengine.ValidateExplicitErofsCompressor("", algoReport)
		return RepackOutcome{}, valErr
	}

	start := time.Now()
	var outcome RepackOutcome
	switch req.Route {
	case RouteCygwinDir:
		outcome, err = l.repackCygwinDir(ctx, req, bundle, workDir, outImg, comp)
	case RouteTarStream:
		outcome, err = l.repackTarStream(ctx, req, bundle, workDir, outImg, comp)
	case RouteGoErofsPlain:
		outcome, err = l.repackGoErofsPlain(ctx, bundle, workDir, outImg)
	default:
		return RepackOutcome{}, apperr.New(apperr.CodeUnsupportedFormat, fmt.Sprintf("未知的 EROFS 打包路线: %s", req.Route), string(req.Route))
	}
	if err != nil {
		return outcome, err
	}

	outcome.ElapsedMs = time.Since(start).Milliseconds()
	st, err := os.Stat(outImg)
	if err != nil {
		return outcome, apperr.Wrap(apperr.CodeImageRepackFailed, "打包完成但未找到输出镜像文件。", outImg, err)
	}
	outcome.ImageBytes = st.Size()
	sum, err := hashFileSHA256(ctx, outImg)
	if err != nil {
		return outcome, err
	}
	completed = true
	outcome.ImageSHA256 = sum
	return outcome, nil
}

func (l *Lab) repackCygwinDir(
	ctx context.Context,
	req RepackRequest,
	bundle *fsctx.ContextBundle,
	workDir string,
	outImg string,
	comp string,
) (RepackOutcome, error) {
	toolsPaths, err := l.ensureTools(req.ToolsWorkDir, outImg)
	if err != nil {
		return RepackOutcome{}, err
	}

	// Spec Section 11.6: Heal Cygwin symlink attributes before invoking Cygwin mkfs.erofs!
	if _, err := cygsymlink.HealTreeForCygwin(workDir, bundle.Symlinks); err != nil {
		return RepackOutcome{}, err
	}

	tmpCfgDir, err := os.MkdirTemp(filepath.Dir(outImg), ".mkfs_cfg_*")
	if err != nil {
		return RepackOutcome{}, apperr.Wrap(apperr.CodeImageRepackFailed, "无法创建临时上下文配置目录。", "", err)
	}
	defer os.RemoveAll(tmpCfgDir)

	fsCfgText, fileCtxText := bundle.RenderCanonicalConfigs("")
	fsCfgPath := filepath.Join(tmpCfgDir, "fs_config")
	fileCtxPath := filepath.Join(tmpCfgDir, "file_contexts")
	if err := os.WriteFile(fsCfgPath, []byte(fsCfgText), 0o644); err != nil {
		return RepackOutcome{}, apperr.Wrap(apperr.CodeImageRepackFailed, "写入临时 fs_config 失败。", fsCfgPath, err)
	}
	if err := os.WriteFile(fileCtxPath, []byte(fileCtxText), 0o644); err != nil {
		return RepackOutcome{}, apperr.Wrap(apperr.CodeImageRepackFailed, "写入临时 file_contexts 失败。", fileCtxPath, err)
	}

	args := buildCommonMkfsArgs(bundle, comp, req.PClusterOverride)
	args = append(args,
		"--fs-config-file="+fsCfgPath,
		"--file-contexts="+fileCtxPath,
		"--quiet",
		outImg,
		workDir,
	)

	if _, err := l.runner.Run(ctx, executil.Request{
		BinaryPath:   toolsPaths.MkfsExe,
		RetryDLLInit: true,
		Args:         args,
		Env:          toolset.DefaultEnv(),
		Timeout:      time.Hour,
		OutputLimit:  65536,
	}); err != nil {
		return RepackOutcome{}, err
	}

	return RepackOutcome{
		Route:      RouteCygwinDir,
		RouteLabel: "路线 A：Cygwin 版 mkfs.erofs（主线目录模式）",
		BinaryNote: fmt.Sprintf("%s (cygwin1.dll + --fs-config-file + --file-contexts)", toolsPaths.Version),
		ImagePath:  outImg,
		Compressor: comp,
	}, nil
}

func (l *Lab) repackTarStream(
	ctx context.Context,
	req RepackRequest,
	bundle *fsctx.ContextBundle,
	workDir string,
	outImg string,
	comp string,
) (RepackOutcome, error) {
	toolsPaths, err := l.ensureTools(req.ToolsWorkDir, outImg)
	if err != nil {
		return RepackOutcome{}, err
	}

	tarF, err := os.CreateTemp(filepath.Dir(outImg), ".erofs-*.pax.tar")
	if err != nil {
		return RepackOutcome{}, apperr.Wrap(apperr.CodeImageRepackFailed, "创建临时 PAX Tar 流文件失败。", filepath.Dir(outImg), err)
	}
	tarPath := tarF.Name()
	defer os.Remove(tarPath)
	if err := bundle.WritePAXTar(workDir, tarF); err != nil {
		_ = tarF.Close()
		return RepackOutcome{}, err
	}
	if err := tarF.Close(); err != nil {
		return RepackOutcome{}, err
	}

	mkfsBin := toolsPaths.MkfsExe
	binNote := fmt.Sprintf("内嵌 Cygwin mkfs.erofs %s，--tar=f", toolsPaths.Version)
	args := buildCommonMkfsArgs(bundle, comp, req.PClusterOverride)
	if custom := strings.TrimSpace(req.MinGWMkfsBinary); custom != "" {
		mkfsBin = filepath.Clean(custom)
		hash, err := hashFileSHA256(ctx, mkfsBin)
		if err != nil {
			return RepackOutcome{}, err
		}
		// The native MinGW build can stall in compressed tar mode with zero workers.
		args = append(args, "--workers=1")
		binNote = fmt.Sprintf("外部 mkfs.erofs (%s)，SHA-256 %s，--tar=f --workers=1", filepath.Base(mkfsBin), hash)
	}

	args = append(args,
		"--tar=f",
		"--quiet",
		outImg,
		tarPath,
	)

	env := append(toolset.DefaultEnv(), "TMPDIR="+filepath.Dir(outImg))
	if _, err := l.runner.Run(ctx, executil.Request{
		BinaryPath:   mkfsBin,
		RetryDLLInit: strings.TrimSpace(req.MinGWMkfsBinary) == "",
		Args:         args,
		Env:          env,
		Timeout:      time.Hour,
		OutputLimit:  65536,
	}); err != nil {
		return RepackOutcome{}, err
	}

	return RepackOutcome{
		Route:      RouteTarStream,
		RouteLabel: "路线 B：Tar 流输入模式（--tar=f + PAX xattr）",
		BinaryNote: binNote,
		ImagePath:  outImg,
		Compressor: comp,
	}, nil
}

func (l *Lab) repackGoErofsPlain(
	ctx context.Context,
	bundle *fsctx.ContextBundle,
	workDir string,
	outImg string,
) (RepackOutcome, error) {
	outF, err := os.OpenFile(outImg, os.O_CREATE|os.O_TRUNC|os.O_RDWR, 0o644)
	if err != nil {
		return RepackOutcome{}, apperr.Wrap(apperr.CodeImageRepackFailed, "创建纯 Go EROFS 输出文件失败。", outImg, err)
	}
	outClosed := false
	defer func() {
		if !outClosed {
			_ = outF.Close()
		}
	}()

	blkSize := int(bundle.Meta.BlockSize)
	if blkSize < 512 || blkSize > 65536 {
		blkSize = 4096
	}
	ts := uint64(1700000000)
	if bundle.Meta.FixedTimestamp > 0 {
		ts = uint64(bundle.Meta.FixedTimestamp)
	}

	spoolDir := filepath.Dir(outImg)
	w := erofs.Create(
		outF,
		erofs.WithBlockSize(blkSize),
		erofs.WithBuildTime(ts, 0),
		erofs.WithTempDir(spoolDir),
	)

	// Collect all nodes in sorted order so directories are created before children
	type node struct {
		relPosix string
		fullPath string
		isDir    bool
	}
	var nodes []node
	err = filepath.WalkDir(workDir, func(p string, d os.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if p == workDir {
			nodes = append(nodes, node{relPosix: "", fullPath: p, isDir: true})
			return nil
		}
		rel, rErr := filepath.Rel(workDir, p)
		if rErr != nil {
			return rErr
		}
		hostRel := strings.Trim(filepath.ToSlash(rel), "/")
		nodes = append(nodes, node{
			relPosix: bundle.OrigPath(hostRel),
			fullPath: p,
			isDir:    d.IsDir(),
		})
		return nil
	})
	if err != nil {
		_ = w.Close()
		return RepackOutcome{}, apperr.Wrap(apperr.CodeImageRepackFailed, "遍历纯 Go EROFS 目录树失败。", workDir, err)
	}

	sort.Slice(nodes, func(i, j int) bool {
		return nodes[i].relPosix < nodes[j].relPosix
	})

	copyBuf := make([]byte, 256*1024)
	mtime := time.Unix(int64(ts), 0).UTC()

	for _, nd := range nodes {
		if err := ctx.Err(); err != nil {
			_ = w.Close()
			return RepackOutcome{}, err
		}

		erofsPath := "/"
		if nd.relPosix != "" {
			erofsPath = "/" + nd.relPosix
		}
		cfg := bundle.FsConfig[nd.relPosix]
		goMode := unixPermToGoMode(cfg.Mode)

		if nd.isDir {
			if err := w.Mkdir(erofsPath, goMode); err != nil {
				_ = w.Close()
				return RepackOutcome{}, apperr.Wrap(apperr.CodeImageRepackFailed, fmt.Sprintf("go-erofs 创建目录失败: %s", erofsPath), "", err)
			}
		} else {
			target, isLink, rErr := cygsymlink.Read(nd.fullPath)
			if rErr != nil {
				_ = w.Close()
				return RepackOutcome{}, apperr.Wrap(apperr.CodeImageRepackFailed, "读取符号链接状态失败。", nd.fullPath, rErr)
			}
			if isLink {
				if err := w.Symlink(target, erofsPath); err != nil {
					_ = w.Close()
					return RepackOutcome{}, apperr.Wrap(apperr.CodeImageRepackFailed, fmt.Sprintf("go-erofs 创建符号链接失败: %s", erofsPath), "", err)
				}
			} else {
				ef, err := w.Create(erofsPath)
				if err != nil {
					_ = w.Close()
					return RepackOutcome{}, apperr.Wrap(apperr.CodeImageRepackFailed, fmt.Sprintf("go-erofs 创建文件节点失败: %s", erofsPath), "", err)
				}
				srcF, err := os.Open(nd.fullPath)
				if err != nil {
					_ = ef.Close()
					_ = w.Close()
					return RepackOutcome{}, apperr.Wrap(apperr.CodeImageRepackFailed, "打开源文件失败。", nd.fullPath, err)
				}
				_, cpErr := io.CopyBuffer(ef, srcF, copyBuf)
				_ = srcF.Close()
				closeEfErr := ef.Close()
				if cpErr != nil {
					_ = w.Close()
					return RepackOutcome{}, apperr.Wrap(apperr.CodeImageRepackFailed, "流式写入 go-erofs 数据失败。", nd.fullPath, cpErr)
				}
				if closeEfErr != nil {
					_ = w.Close()
					return RepackOutcome{}, apperr.Wrap(apperr.CodeImageRepackFailed, "提交 go-erofs 文件失败。", erofsPath, closeEfErr)
				}
				if err := w.Chmod(erofsPath, goMode); err != nil {
					_ = w.Close()
					return RepackOutcome{}, apperr.Wrap(apperr.CodeImageRepackFailed, "设置 go-erofs 文件权限失败。", erofsPath, err)
				}
			}
		}

		if err := w.Chown(erofsPath, cfg.UID, cfg.GID); err != nil {
			_ = w.Close()
			return RepackOutcome{}, apperr.Wrap(apperr.CodeImageRepackFailed, "设置 go-erofs UID/GID 失败。", erofsPath, err)
		}
		_ = w.Chtimes(erofsPath, mtime, mtime)

		selinuxRaw, capRaw, xErr := bundle.ResolveSecurityXattrs(nd.relPosix)
		if xErr != nil {
			_ = w.Close()
			return RepackOutcome{}, xErr
		}
		if len(selinuxRaw) > 0 {
			if err := w.Setxattr(erofsPath, "security.selinux", string(selinuxRaw)); err != nil {
				_ = w.Close()
				return RepackOutcome{}, apperr.Wrap(apperr.CodeImageRepackFailed, "写入 go-erofs SELinux xattr 失败。", erofsPath, err)
			}
		}
		if len(capRaw) > 0 {
			if err := w.Setxattr(erofsPath, "security.capability", string(capRaw)); err != nil {
				_ = w.Close()
				return RepackOutcome{}, err
			}
		}
	}

	if err := w.Close(); err != nil {
		return RepackOutcome{}, apperr.Wrap(apperr.CodeImageRepackFailed, "封装纯 Go EROFS 超级块与元数据失败。", outImg, err)
	}
	outClosed = true
	if err := outF.Close(); err != nil {
		return RepackOutcome{}, apperr.Wrap(apperr.CodeImageRepackFailed, "关闭纯 Go EROFS 输出文件失败。", outImg, err)
	}

	return RepackOutcome{
		Route:      RouteGoErofsPlain,
		RouteLabel: "路线 C：go-erofs（纯 Go 无压缩模式）",
		BinaryNote: "github.com/erofs/go-erofs v0.3.2 (纯 Go 零外部进程, CGO_ENABLED=0)",
		ImagePath:  outImg,
		Compressor: "none",
	}, nil
}

// RunFsck executes fsck.erofs --xattrs against imagePath and returns (passed, outputSummary, error).
func (l *Lab) RunFsck(ctx context.Context, imagePath, toolsWorkDir string) (bool, string, error) {
	cleanImg := filepath.Clean(imagePath)
	toolsPaths, err := l.ensureTools(toolsWorkDir, cleanImg)
	if err != nil {
		return false, "", err
	}
	res, runErr := l.runner.Run(ctx, executil.Request{
		BinaryPath:   toolsPaths.FsckExe,
		RetryDLLInit: true,
		Args:         []string{"--xattrs", cleanImg},
		Env:          toolset.DefaultEnv(),
		Timeout:      time.Hour,
		OutputLimit:  65536,
	})
	if runErr != nil {
		return false, res.CombinedOutput(), runErr
	}
	out := res.CombinedOutput()
	if out == "" {
		out = "fsck.erofs --xattrs 校验通过（退出码 0，无结构或扩展属性异常）"
	}
	return true, out, nil
}

// GenerateSampleErofsImage creates a realistic, multi-feature Android EROFS partition image
// (including nested dirs, prop files, Chinese+space filenames, gid=2000 executables with capabilities,
// relative & absolute symlinks, and multi-domain SELinux labels) for instant repeatable benchmarking.
func (l *Lab) GenerateSampleErofsImage(ctx context.Context, destImgPath, toolsWorkDir string) (string, error) {
	cleanDest := filepath.Clean(destImgPath)
	if err := os.MkdirAll(filepath.Dir(cleanDest), 0o755); err != nil {
		return "", apperr.Wrap(apperr.CodeImageRepackFailed, "无法创建测试样本目录。", cleanDest, err)
	}

	tmpDir, err := os.MkdirTemp(filepath.Dir(cleanDest), ".sample_src_*")
	if err != nil {
		return "", apperr.Wrap(apperr.CodeImageRepackFailed, "无法创建样本构建临时目录。", "", err)
	}
	defer os.RemoveAll(tmpDir)

	srcTree := filepath.Join(tmpDir, "erofs_sample")
	ctxDir := filepath.Join(tmpDir, "erofs_sample.ctx")

	for _, sub := range []string{"etc", "bin", "media"} {
		if err := os.MkdirAll(filepath.Join(srcTree, sub), 0o755); err != nil {
			return "", err
		}
	}

	if err := os.WriteFile(
		filepath.Join(srcTree, "etc", "prop.default"),
		[]byte("ro.product.sample.brand=Xiaomi\nro.product.sample.region=CN\n"),
		0o644,
	); err != nil {
		return "", err
	}
	if err := os.WriteFile(
		filepath.Join(srcTree, "etc", "中文特性_配置.xml"),
		[]byte("<?xml version=\"1.0\" encoding=\"utf-8\"?>\n<features><item name=\"omniforge_verified\">true</item></features>\n"),
		0o644,
	); err != nil {
		return "", err
	}
	if err := os.WriteFile(
		filepath.Join(srcTree, "bin", "cust_daemon"),
		[]byte("#!/system/bin/sh\necho 'OmniForge EROFS verification daemon'\n"),
		0o755,
	); err != nil {
		return "", err
	}

	// 256 KiB mixed compressible/structured payload to exercise multi-block compression
	assetData := make([]byte, 256*1024)
	for i := range assetData {
		assetData[i] = byte((i/64 + i%17) & 0xFF)
	}
	if err := os.WriteFile(filepath.Join(srcTree, "media", "boot_resource.bin"), assetData, 0o644); err != nil {
		return "", err
	}

	// Both relative and absolute POSIX symlinks
	if err := cygsymlink.Write(filepath.Join(srcTree, "etc", "build.prop"), "prop.default"); err != nil {
		return "", err
	}
	if err := cygsymlink.Write(filepath.Join(srcTree, "bin", "sh_target"), "/system/bin/sh"); err != nil {
		return "", err
	}

	bundle := &fsctx.ContextBundle{
		Meta: fsctx.Metadata{
			PartitionName:  "erofs_sample",
			FilesystemType: "erofs",
			BlockSize:      4096,
			AlignmentBytes: 4096,
			UUID:           "6a8b21c4-9d10-4e3f-8b5a-1c2d3e4f5a6b",
			FixedTimestamp: 1730000000,
			Compressor:     "lz4hc,9",
			MountPoint:     "/erofs_sample",
		},
		FsConfig: map[string]fsctx.FsConfigEntry{
			"":                        {RelPath: "", UID: 0, GID: 0, Mode: 0o755},
			"etc":                     {RelPath: "etc", UID: 0, GID: 0, Mode: 0o755},
			"etc/prop.default":        {RelPath: "etc/prop.default", UID: 0, GID: 0, Mode: 0o644},
			"etc/中文特性_配置.xml":         {RelPath: "etc/中文特性_配置.xml", UID: 0, GID: 0, Mode: 0o644},
			"etc/build.prop":          {RelPath: "etc/build.prop", UID: 0, GID: 0, Mode: 0o777},
			"bin":                     {RelPath: "bin", UID: 0, GID: 2000, Mode: 0o755},
			"bin/cust_daemon":         {RelPath: "bin/cust_daemon", UID: 0, GID: 2000, Mode: 0o755, Capabilities: 0xc0},
			"bin/sh_target":           {RelPath: "bin/sh_target", UID: 0, GID: 2000, Mode: 0o777},
			"media":                   {RelPath: "media", UID: 0, GID: 0, Mode: 0o755},
			"media/boot_resource.bin": {RelPath: "media/boot_resource.bin", UID: 0, GID: 0, Mode: 0o644},
		},
		FileContexts: map[string]string{
			"":                        "u:object_r:vendor_file:s0",
			"etc":                     "u:object_r:vendor_configs_file:s0",
			"etc/prop.default":        "u:object_r:vendor_configs_file:s0",
			"etc/中文特性_配置.xml":         "u:object_r:vendor_configs_file:s0",
			"etc/build.prop":          "u:object_r:vendor_configs_file:s0",
			"bin":                     "u:object_r:vendor_file:s0",
			"bin/cust_daemon":         "u:object_r:vendor_toolbox_exec:s0",
			"bin/sh_target":           "u:object_r:vendor_toolbox_exec:s0",
			"media":                   "u:object_r:vendor_file:s0",
			"media/boot_resource.bin": "u:object_r:vendor_file:s0",
		},
	}
	if err := bundle.ReconcileWithTree(srcTree); err != nil {
		return "", err
	}
	if err := bundle.Save(ctxDir); err != nil {
		return "", err
	}

	if _, err := l.Repack(ctx, RepackRequest{
		Route:           RouteCygwinDir,
		WorkTreeDir:     srcTree,
		ContextDir:      ctxDir,
		OutputImagePath: cleanDest,
		ToolsWorkDir:    toolsWorkDir,
	}); err != nil {
		return "", err
	}
	return cleanDest, nil
}

// RunThreeRouteExperiment executes Spec Section 9's Inaugural EROFS Validation Experiment:
//  1. Unpacks SourceImagePath, locking its fs_config, file_contexts, symlinks, and original parameters.
//  2. Repacks the identical directory tree via all 3 routes (Cygwin dir, Tar stream --tar=f, pure-Go go-erofs).
//  3. Validates every output via fsck.erofs --xattrs AND re-unpacks each output to cross-verify file hashes,
//     UID/GID/Mode, SELinux labels, and POSIX symlink targets against the unpacked baseline.
//  4. Writes structured JSON and Markdown verification reports to req.OutputDir.
func (l *Lab) RunThreeRouteExperiment(
	ctx context.Context,
	req ExperimentRequest,
	progress func(pct float64, stage string),
) (ExperimentReport, error) {
	report := func(pct float64, msg string) {
		if progress != nil {
			progress(pct, msg)
		}
	}

	srcImg := filepath.Clean(strings.TrimSpace(req.SourceImagePath))
	outDir := filepath.Clean(strings.TrimSpace(req.OutputDir))
	if strings.TrimSpace(req.SourceImagePath) == "" || strings.TrimSpace(req.OutputDir) == "" || outDir == "." {
		return ExperimentReport{}, apperr.New(apperr.CodeInvalidPath, "实验源镜像路径与输出目录均不能为空。", "")
	}
	if err := os.MkdirAll(filepath.Dir(outDir), 0o755); err != nil {
		return ExperimentReport{}, err
	}
	if err := os.Mkdir(outDir, 0o755); err != nil {
		return ExperimentReport{}, apperr.Wrap(apperr.CodeInvalidPath, "无法创建 EROFS 实验输出目录。", outDir, err)
	}

	sum, err := imgengine.InspectImage(srcImg)
	if err != nil {
		return ExperimentReport{}, err
	}
	if sum.Filesystem != "erofs" {
		return ExperimentReport{}, apperr.New(
			apperr.CodeUnsupportedFormat,
			fmt.Sprintf("EROFS 验证实验要求输入 EROFS 镜像（当前检测到格式：%s）。", sum.Filesystem),
			srcImg,
		)
	}

	baseWorkDir := filepath.Join(outDir, "baseline_work")
	baseCtxDir := filepath.Join(outDir, "baseline.ctx")

	report(5, "步骤 1/4：解包源 EROFS 镜像并锁定原包上下文基线...")
	unpackRes, err := l.imgEng.UnpackImage(ctx, imgengine.UnpackRequest{
		ImagePath:    srcImg,
		WorkTreeDir:  baseWorkDir,
		ContextDir:   baseCtxDir,
		ToolsWorkDir: req.ToolsWorkDir,
		TempDir:      outDir,
	}, func(p float64, s string) {
		report(5+p*0.20, "基线解包: "+s)
	})
	if err != nil {
		return ExperimentReport{}, err
	}

	baseBundle, err := fsctx.Load(baseCtxDir)
	if err != nil {
		return ExperimentReport{}, err
	}
	baseDigests, err := computeTreeFileDigests(ctx, baseWorkDir, baseBundle)
	if err != nil {
		return ExperimentReport{}, err
	}

	routes := []struct {
		id       RouteID
		fileName string
	}{
		{RouteCygwinDir, fmt.Sprintf("%s_routeA_cygwin.img", unpackRes.PartitionName)},
		{RouteTarStream, fmt.Sprintf("%s_routeB_tar.img", unpackRes.PartitionName)},
		{RouteGoErofsPlain, fmt.Sprintf("%s_routeC_go_erofs.img", unpackRes.PartitionName)},
	}

	results := make([]RouteVerification, 0, len(routes))
	allPassed := true

	verifyRoute := func(build RepackRequest, pct float64) RouteVerification {
		outcome, buildErr := l.Repack(ctx, build)
		rv := RouteVerification{Outcome: outcome}
		if buildErr != nil {
			rv.Outcome.Route = build.Route
			rv.Outcome.RouteLabel = string(build.Route)
			rv.BuildError = apperr.AsError(buildErr).LogSummary()
			return rv
		}
		rv.BuildSucceeded = true

		fileName := filepath.Base(build.OutputImagePath)
		report(pct+10, fmt.Sprintf("正在对 %s 执行 fsck.erofs --xattrs 结构校验...", fileName))
		fsckOK, fsckOut, fsckErr := l.RunFsck(ctx, build.OutputImagePath, req.ToolsWorkDir)
		if fsckErr != nil {
			rv.FsckPassed = false
			rv.FsckOutput = strings.TrimSpace(fsckErr.Error() + " " + fsckOut)
		} else {
			rv.FsckPassed = fsckOK
			rv.FsckOutput = fsckOut
		}

		report(pct+15, fmt.Sprintf("正在解回校验 %s 文件哈希、权限、SELinux 与符号链接...", fileName))
		verifyTree := filepath.Join(outDir, fmt.Sprintf(".verify_work_%s", build.Route))
		verifyCtx := filepath.Join(outDir, fmt.Sprintf(".verify_ctx_%s", build.Route))
		defer os.RemoveAll(verifyTree)
		defer os.RemoveAll(verifyCtx)
		_, reUnpackErr := l.imgEng.UnpackImage(ctx, imgengine.UnpackRequest{
			ImagePath:     build.OutputImagePath,
			PartitionName: unpackRes.PartitionName,
			WorkTreeDir:   verifyTree,
			ContextDir:    verifyCtx,
			ToolsWorkDir:  req.ToolsWorkDir,
			TempDir:       outDir,
		}, nil)

		if reUnpackErr != nil {
			rv.Mismatches = append(rv.Mismatches, "解回校验失败: "+apperr.AsError(reUnpackErr).Error())
		} else {
			compareRouteAgainstBaseline(ctx, baseBundle, baseDigests, verifyTree, verifyCtx, false, &rv)
		}
		rv.OverallPassed = rv.verified()
		return rv
	}

	for idx, rt := range routes {
		if err := ctx.Err(); err != nil {
			return ExperimentReport{}, err
		}
		basePct := 25.0 + float64(idx)*23.0
		report(basePct, fmt.Sprintf("步骤 %d/4 · 正在打包并校验 %s", idx+2, rt.id))
		build := RepackRequest{
			Route: rt.id, WorkTreeDir: baseWorkDir, ContextDir: baseCtxDir,
			OutputImagePath: filepath.Join(outDir, rt.fileName), ToolsWorkDir: req.ToolsWorkDir, MinGWMkfsBinary: req.MinGWMkfsBinary,
		}
		publishedImage := build.OutputImagePath
		externalTar := rt.id == RouteTarStream && strings.TrimSpace(build.MinGWMkfsBinary) != ""
		if externalTar {
			stage, err := os.MkdirTemp(outDir, ".erofs-tar-")
			if err != nil {
				return ExperimentReport{}, apperr.Wrap(apperr.CodeImageRepackFailed, "无法创建 Tar 路线临时目录。", outDir, err)
			}
			defer os.RemoveAll(stage)
			build.OutputImagePath = filepath.Join(stage, rt.fileName)
		}
		rv := verifyRoute(build, basePct)
		if ctx.Err() == nil && externalTar &&
			rv.BuildSucceeded && rv.Outcome.Compressor != "none" && rv.FilesChecked > 0 && !rv.FileHashesMatched {
			retry := &CompressionRetry{
				OriginalCompressor: rv.Outcome.Compressor,
				OriginalBinaryNote: rv.Outcome.BinaryNote,
				OriginalSHA256:     rv.Outcome.ImageSHA256,
				OriginalElapsedMs:  rv.Outcome.ElapsedMs,
				ReplacementTool:    "embedded_cygwin",
				Mismatches:         rv.Mismatches,
			}
			if err := os.Remove(build.OutputImagePath); err != nil {
				retry.Error = "无法移除回读失败的试验产物。" + err.Error()
			} else {
				report(basePct+15, "MinGW 压缩产物回读不一致，正在用内嵌 Cygwin 工具按原压缩参数重试")
				if l.logger != nil {
					l.logger.Warn("erofslab", apperr.CodeImageRepackFailed,
						"MinGW Tar 压缩产物回读不一致，切换到内嵌 Cygwin 工具重试", retry.OriginalSHA256)
				}
				build.MinGWMkfsBinary = ""
				rv = verifyRoute(build, basePct+5)
			}
			rv.CompressionRetry = retry
		}
		if err := ctx.Err(); err != nil {
			return ExperimentReport{}, err
		}
		if externalTar {
			rv.Outcome.ImagePath = ""
			if rv.OverallPassed {
				if err := publishVerifiedImage(build.OutputImagePath, publishedImage); err != nil {
					rv.BuildError = apperr.AsError(err).Error()
					rv.OverallPassed = false
				} else {
					rv.Outcome.ImagePath = publishedImage
				}
			}
		}
		if !rv.OverallPassed {
			allPassed = false
		}
		results = append(results, rv)
	}

	report(96, "正在生成可供真机刷入核对的 EROFS 实验校验报告...")
	mdPath := filepath.Join(outDir, "EROFS_EXPERIMENT_REPORT.md")
	jsonPath := filepath.Join(outDir, "erofs_experiment_report.json")

	expReport := ExperimentReport{
		GeneratedAt:        time.Now().Format("2006-01-02 15:04:05"),
		SourceImagePath:    srcImg,
		SourceSHA256:       unpackRes.SourceSHA256,
		SourceFileBytes:    sum.FileBytes,
		SourceLogicalBytes: sum.LogicalBytes,
		PartitionName:      unpackRes.PartitionName,
		OriginalCompressor: unpackRes.DetectedOption,
		BaselineFiles:      unpackRes.FileCount,
		BaselineDirs:       unpackRes.DirCount,
		BaselineSymlinks:   unpackRes.SymlinkCount,
		OutputDir:          outDir,
		MarkdownReportPath: mdPath,
		JSONReportPath:     jsonPath,
		Routes:             results,
		AllRoutesPassed:    allPassed,
	}

	if err := ctx.Err(); err != nil {
		return ExperimentReport{}, err
	}
	rawJSON, err := json.MarshalIndent(expReport, "", "  ")
	if err != nil {
		return ExperimentReport{}, err
	}
	if err := os.WriteFile(jsonPath, rawJSON, 0o644); err != nil {
		return ExperimentReport{}, apperr.Wrap(apperr.CodeStateSaveFailed, "保存 JSON 实验报告失败。", jsonPath, err)
	}
	if err := os.WriteFile(mdPath, []byte(renderMarkdownReport(expReport)), 0o644); err != nil {
		return ExperimentReport{}, apperr.Wrap(apperr.CodeStateSaveFailed, "保存 Markdown 实验报告失败。", mdPath, err)
	}

	if l.logger != nil {
		l.logger.Info("erofslab", fmt.Sprintf("EROFS 三路线验证实验完成 (全部通过=%v)", allPassed), fmt.Sprintf("report=%s", mdPath))
	}
	report(100, "EROFS 三路线验证实验完成")
	return expReport, nil
}

func (r RouteVerification) verified() bool {
	return r.BuildSucceeded && r.FsckPassed && r.FileHashesMatched &&
		r.FsConfigMatched == r.FsConfigTotal && r.SelinuxMatched == r.SelinuxTotal &&
		r.SymlinksMatched == r.SymlinksTotal && len(r.Mismatches) == 0
}

func compareRouteAgainstBaseline(
	ctx context.Context,
	baseBundle *fsctx.ContextBundle,
	baseDigests map[string]string,
	verifyTree string,
	verifyCtx string,
	allowUnlabelled bool,
	rv *RouteVerification,
) {
	gotBundle, err := fsctx.Load(verifyCtx)
	if err != nil {
		rv.Mismatches = append(rv.Mismatches, "读取解回上下文失败: "+err.Error())
		return
	}
	gotDigests, err := computeTreeFileDigests(ctx, verifyTree, gotBundle)
	if err != nil {
		rv.Mismatches = append(rv.Mismatches, "计算解回文件哈希失败: "+err.Error())
		return
	}

	// 1. Regular file count & SHA-256 comparison
	rv.FilesChecked = len(baseDigests)
	hashesOK := len(gotDigests) == len(baseDigests)
	for rel, wantHash := range baseDigests {
		gotHash, ok := gotDigests[rel]
		if !ok {
			hashesOK = false
			rv.Mismatches = appendMismatch(rv.Mismatches, fmt.Sprintf("缺失普通文件: %s", rel))
		} else if gotHash != wantHash {
			hashesOK = false
			rv.Mismatches = appendMismatch(rv.Mismatches, fmt.Sprintf("文件内容哈希不一致: %s", rel))
		}
	}
	rv.FileHashesMatched = hashesOK

	// 2. Symlink targets comparison
	rv.SymlinksTotal = len(baseBundle.Symlinks)
	for rel := range gotBundle.Symlinks {
		if _, exists := baseBundle.Symlinks[rel]; !exists {
			rv.Mismatches = appendMismatch(rv.Mismatches, "解回新增符号链接 /"+rel)
		}
	}
	for rel, wantTarget := range baseBundle.Symlinks {
		gotTarget, ok := gotBundle.Symlinks[rel]
		if !ok {
			rv.Mismatches = appendMismatch(rv.Mismatches, fmt.Sprintf("符号链接丢失或被误打包为普通文件: %s (期望 -> %s)", rel, wantTarget))
			continue
		}
		if gotTarget != wantTarget {
			rv.Mismatches = appendMismatch(rv.Mismatches, fmt.Sprintf("符号链接目标不一致: %s (得到 %q, 期望 %q)", rel, gotTarget, wantTarget))
			continue
		}
		rv.SymlinksMatched++
	}

	for rel := range gotBundle.FsConfig {
		if _, ok := baseBundle.FsConfig[rel]; !ok {
			rv.Mismatches = appendMismatch(rv.Mismatches, "解回目录树新增条目: /"+rel)
		}
	}
	for rel, wantCfg := range baseBundle.FsConfig {
		_, isFile := baseDigests[rel]
		_, isLink := baseBundle.Symlinks[rel]
		if !isFile && !isLink {
			hostDirRel := gotBundle.HostPath(rel)
			info, err := os.Lstat(filepath.Join(verifyTree, filepath.FromSlash(hostDirRel)))
			if err != nil || !info.IsDir() {
				rv.Mismatches = appendMismatch(rv.Mismatches, "解回缺少原目录 /"+rel)
			}
		}
		rv.FsConfigTotal++
		gotCfg, ok := gotBundle.FsConfig[rel]
		if !ok {
			rv.Mismatches = appendMismatch(rv.Mismatches, fmt.Sprintf("fs_config 缺失条目: /%s", rel))
			continue
		}
		if gotCfg.UID != wantCfg.UID || gotCfg.GID != wantCfg.GID || gotCfg.Mode != wantCfg.Mode || gotCfg.Capabilities != wantCfg.Capabilities {
			rv.Mismatches = appendMismatch(
				rv.Mismatches,
				fmt.Sprintf("fs_config 不一致 /%s: 得到 %d:%d %04o caps=%#x, 期望 %d:%d %04o caps=%#x", rel, gotCfg.UID, gotCfg.GID, gotCfg.Mode, gotCfg.Capabilities, wantCfg.UID, wantCfg.GID, wantCfg.Mode, wantCfg.Capabilities),
			)
			continue
		}
		rv.FsConfigMatched++
	}

	for rel := range baseBundle.FsConfig {
		wantLbl := baseBundle.FileContexts[rel]
		gotLbl := gotBundle.FileContexts[rel]
		if allowUnlabelled && wantLbl == "" && gotLbl == "" {
			rv.UnlabelledNodes++
			continue
		}
		rv.SelinuxTotal++
		if !allowUnlabelled && wantLbl == "" {
			rv.Mismatches = appendMismatch(rv.Mismatches, "原包 SELinux 标签未读到: /"+rel)
			continue
		}
		if gotLbl != wantLbl {
			rv.Mismatches = appendMismatch(
				rv.Mismatches,
				fmt.Sprintf("SELinux 标签不一致 /%s: 得到 %q, 期望 %q", rel, gotLbl, wantLbl),
			)
			continue
		}
		rv.SelinuxMatched++
	}
}

func appendMismatch(list []string, item string) []string {
	if len(list) < 25 {
		return append(list, item)
	}
	if len(list) == 25 {
		return append(list, "其余差异已省略。")
	}
	return list
}

func computeTreeFileDigests(ctx context.Context, root string, bundle *fsctx.ContextBundle) (map[string]string, error) {
	out := make(map[string]string)
	err := filepath.WalkDir(root, func(p string, d os.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		if p == root || d.IsDir() {
			return nil
		}
		_, isLink, rErr := cygsymlink.Read(p)
		if rErr != nil {
			return rErr
		}
		if isLink {
			return nil
		}
		rel, err := filepath.Rel(root, p)
		if err != nil {
			return err
		}
		h, err := hashFileSHA256(ctx, p)
		if err != nil {
			return err
		}
		hostRel := strings.Trim(filepath.ToSlash(rel), "/")
		key := hostRel
		if bundle != nil {
			key = bundle.OrigPath(hostRel)
		}
		out[key] = h
		return nil
	})
	return out, err
}

func buildCommonMkfsArgs(bundle *fsctx.ContextBundle, comp string, pcluster uint32) []string {
	var args []string
	if bs := bundle.Meta.BlockSize; bs >= 512 && bs <= 65536 && bs&(bs-1) == 0 && bs != 4096 {
		args = append(args, "-b", strconv.FormatUint(uint64(bs), 10))
	}
	if pcluster == 0 && bundle.Meta.PClusterBytes > 0 {
		pcluster = bundle.Meta.PClusterBytes
	}
	if comp != "" && comp != "none" {
		args = append(args, "-z"+comp)
		if pcluster > 4096 {
			args = append(args, fmt.Sprintf("-C%d", pcluster))
		}
	}
	ts := bundle.Meta.FixedTimestamp
	if ts <= 0 {
		ts = 1700000000
	}
	args = append(args, "-T", strconv.FormatInt(ts, 10))
	if len(strings.TrimSpace(bundle.Meta.UUID)) == 36 {
		args = append(args, "-U", strings.TrimSpace(bundle.Meta.UUID))
	}
	if lbl := strings.TrimSpace(bundle.Meta.VolumeLabel); lbl != "" {
		args = append(args, "-L", lbl)
	}
	return args
}

func unixPermToGoMode(mode uint32) iofs.FileMode {
	m := iofs.FileMode(mode & 0o777)
	if mode&0o4000 != 0 {
		m |= iofs.ModeSetuid
	}
	if mode&0o2000 != 0 {
		m |= iofs.ModeSetgid
	}
	if mode&0o1000 != 0 {
		m |= iofs.ModeSticky
	}
	return m
}

func (l *Lab) ensureTools(toolsWorkDir, anchorPath string) (toolset.ErofsPaths, error) {
	root := strings.TrimSpace(toolsWorkDir)
	if root == "" {
		root = filepath.Join(filepath.Dir(anchorPath), ".tools_runtime")
	}
	return l.tools.EnsureErofsTools(root)
}

func hashFileSHA256(ctx context.Context, path string) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", apperr.Wrap(apperr.CodeFileNotFound, "无法打开文件计算 SHA-256。", path, err)
	}
	defer f.Close()
	h := sha256.New()
	buf := make([]byte, 256*1024)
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
			return "", rErr
		}
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

func renderMarkdownReport(rep ExperimentReport) string {
	var b strings.Builder
	b.WriteString("# OmniForge 一期立项实验：EROFS 三路线对比验证报告\n\n")
	fmt.Fprintf(&b, "- **生成时间**：`%s`\n", rep.GeneratedAt)
	fmt.Fprintf(&b, "- **输入源镜像**：`%s`\n", rep.SourceImagePath)
	fmt.Fprintf(&b, "- **源镜像 SHA-256**：`%s`\n", rep.SourceSHA256)
	fmt.Fprintf(&b, "- **分区名 / 原压缩参数**：`%s` / `%s`\n", rep.PartitionName, rep.OriginalCompressor)
	fmt.Fprintf(&b, "- **源镜像大小**：文件 `%d` 字节（逻辑 `%d` 字节）\n", rep.SourceFileBytes, rep.SourceLogicalBytes)
	fmt.Fprintf(&b, "- **基线节点统计**：普通文件 `%d` 个 · 目录 `%d` 个 · 符号链接 `%d` 个\n", rep.BaselineFiles, rep.BaselineDirs, rep.BaselineSymlinks)
	statusStr := "全部通过 (PASS)"
	if !rep.AllRoutesPassed {
		statusStr = "存在未通过项 (详见下表)"
	}
	fmt.Fprintf(&b, "- **程序侧自动校验总结论**：**%s**\n\n", statusStr)

	b.WriteString("## 1. 三路线打包与回读校验对比表\n\n")
	b.WriteString("| 打包路线 | 压缩参数 | 产物大小 (Bytes) | 打包耗时 (ms) | `fsck.erofs` | 文件哈希 | `fs_config` | SELinux 标签 | 符号链接 | 综合结论 |\n")
	b.WriteString("|---|---|---:|---:|---|---|---|---|---|---|\n")
	for _, r := range rep.Routes {
		fsckCol := "PASS"
		if !r.FsckPassed {
			fsckCol = "FAIL"
		}
		hashCol := "PASS"
		if !r.FileHashesMatched {
			hashCol = "FAIL"
		}
		verdict := "PASS"
		if !r.OverallPassed {
			verdict = "FAIL"
		}
		fmt.Fprintf(
			&b,
			"| %s | `%s` | %d | %d | %s | %s (%d) | %d/%d | %d/%d | %d/%d | **%s** |\n",
			r.Outcome.RouteLabel,
			r.Outcome.Compressor,
			r.Outcome.ImageBytes,
			r.Outcome.ElapsedMs,
			fsckCol,
			hashCol,
			r.FilesChecked,
			r.FsConfigMatched,
			r.FsConfigTotal,
			r.SelinuxMatched,
			r.SelinuxTotal,
			r.SymlinksMatched,
			r.SymlinksTotal,
			verdict,
		)
	}

	b.WriteString("\n## 2. 各路线产物清单与工具链说明\n\n")
	for _, r := range rep.Routes {
		fmt.Fprintf(&b, "### %s\n", r.Outcome.RouteLabel)
		fmt.Fprintf(&b, "- **执行实现**：%s\n", r.Outcome.BinaryNote)
		if r.Outcome.ImagePath == "" {
			b.WriteString("- **输出镜像**：未发布\n")
		} else {
			fmt.Fprintf(&b, "- **输出镜像**：`%s`\n", r.Outcome.ImagePath)
		}
		fmt.Fprintf(&b, "- **产物 SHA-256**：`%s`\n", r.Outcome.ImageSHA256)
		if r.BuildError != "" {
			fmt.Fprintf(&b, "- **构建错误**：`%s`\n", r.BuildError)
		}
		if retry := r.CompressionRetry; retry != nil {
			fmt.Fprintf(&b, "- MinGW Tar 压缩产物回读不一致。原压缩模式 `%s`，耗时 %d ms，SHA-256 为 `%s`。\n",
				retry.OriginalCompressor, retry.OriginalElapsedMs, retry.OriginalSHA256)
			fmt.Fprintf(&b, "- **首次执行实现**：%s\n", retry.OriginalBinaryNote)
			if retry.Error != "" {
				fmt.Fprintf(&b, "- 重试准备失败 · %s\n", retry.Error)
			} else {
				b.WriteString("- 使用内嵌 Cygwin 工具按原压缩参数重试。\n")
			}
			for _, mismatch := range retry.Mismatches {
				fmt.Fprintf(&b, "  - 首次产物 · %s\n", mismatch)
			}
		}
		fmt.Fprintf(&b, "- **`fsck.erofs` 输出摘要**：`%s`\n", strings.ReplaceAll(strings.TrimSpace(r.FsckOutput), "\n", " | "))
		if len(r.Mismatches) > 0 {
			b.WriteString("- **发现的差异项**：\n")
			for _, m := range r.Mismatches {
				fmt.Fprintf(&b, "  - %s\n", m)
			}
		}
		b.WriteByte('\n')
	}

	b.WriteString("## 真机验收\n\n开机结果、SELinux enforcing 状态及设备端标签均待真机核对。请记录机型、分区、被测镜像 SHA-256 和实测结果。\n")
	return b.String()
}
