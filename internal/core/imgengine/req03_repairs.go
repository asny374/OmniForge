package imgengine

import (
	"bufio"
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	iofs "io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"sort"
	"strings"
	"time"

	"github.com/diskfs/go-diskfs/backend/file"
	"github.com/diskfs/go-diskfs/filesystem/ext4"

	"omniforge/internal/core/apperr"
	"omniforge/internal/core/executil"
	"omniforge/internal/core/safepath"
	"omniforge/internal/core/sparse"
	"omniforge/internal/core/toolset"
)

// SharedBlocksRepairResult records before/after superblock flags and file inventory SHA-256 digest (REQ-03).
type SharedBlocksRepairResult struct {
	SourceImage           string `json:"sourceImage"`
	OutputImage           string `json:"outputImage"`
	BeforeHasSharedBlocks bool   `json:"beforeHasSharedBlocks"`
	AfterHasSharedBlocks  bool   `json:"afterHasSharedBlocks"`
	BeforeROCompatHex     string `json:"beforeRoCompatHex"`
	AfterROCompatHex      string `json:"afterRoCompatHex"`
	BeforeFileCount       int    `json:"beforeFileCount"`
	AfterFileCount        int    `json:"afterFileCount"`
	BeforeDigest          string `json:"beforeDigest"`
	AfterDigest           string `json:"afterDigest"`
	Verified              bool   `json:"verified"`
	Method                string `json:"method"`
}

// ErofsAlgoOption describes one selectable EROFS compression algorithm with provenance (REQ-03).
type ErofsAlgoOption struct {
	Algo   string `json:"algo"`
	Source string `json:"source"` // 内核 config | 默认内置 | 用户手动
	Detail string `json:"detail,omitempty"`
}

// ErofsAlgoReport summarizes detected kernel/module EROFS compression algorithms.
type ErofsAlgoReport struct {
	Options     []ErofsAlgoOption `json:"options"`
	Recommended string            `json:"recommended"`
}

var validErofsCompressorRe = regexp.MustCompile(`^(none|lz4|lz4hc(,[0-9]|,1[0-2])?|lzma(,[0-9])?|deflate(,[0-9])?|zstd(,[0-9]+)?)$`)

func readExt4ROCompatFlags(imgPath string) (uint32, error) {
	f, err := os.Open(imgPath)
	if err != nil {
		return 0, err
	}
	defer f.Close()
	// ext4 superblock is at byte offset 1024; s_feature_ro_compat is at sb+0x64 (100).
	var sb [128]byte
	if _, err := f.ReadAt(sb[:], superblockOff); err != nil {
		return 0, err
	}
	magic := binary.LittleEndian.Uint16(sb[0x38:0x3A])
	if magic != ext4SuperMagic {
		return 0, apperr.New(apperr.CodeUnsupportedFormat, "目标镜像不是原始 ext4 文件系统镜像（请先转换 sparse 或提供 raw ext4）。", imgPath)
	}
	return binary.LittleEndian.Uint32(sb[0x64:0x68]), nil
}

// ComputeExt4InventoryDigest walks every regular file and symlink inside a raw ext4 image and returns
// a deterministic file count and SHA-256 digest over (path + kind + mode + uid/gid + size + content/target hash).
func ComputeExt4InventoryDigest(imgPath string) (int, string, error) {
	f, err := os.Open(imgPath)
	if err != nil {
		return 0, "", err
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil {
		return 0, "", err
	}
	be := file.New(f, true)
	fsObj, err := ext4.Read(be, st.Size(), 0, 512)
	if err != nil {
		return 0, "", apperr.Wrap(apperr.CodeCorruptedInput, "无法读取 ext4 文件系统以计算文件清单校验。", imgPath, err)
	}
	defer fsObj.Close()

	type fileRecord struct {
		path string
		kind string
		mode uint32
		uid  uint32
		gid  uint32
		hash string
		size int64
	}
	var recs []fileRecord
	var walk func(dir string) error
	walk = func(dir string) error {
		entries, rErr := fsObj.ReadDir(dir)
		if rErr != nil {
			return rErr
		}
		sort.Slice(entries, func(i, j int) bool { return entries[i].Name() < entries[j].Name() })
		for _, ent := range entries {
			name := ent.Name()
			if name == "." || name == ".." || name == "lost+found" {
				continue
			}
			full := name
			if dir != "." && dir != "" {
				full = dir + "/" + name
			}
			if ent.IsDir() {
				if err := walk(full); err != nil {
					return err
				}
				continue
			}
			info, iErr := ent.Info()
			if iErr != nil {
				return fmt.Errorf("stat ext4 entry %s: %w", full, iErr)
			}
			var uid, gid uint32
			if statT, ok := info.Sys().(*ext4.StatT); ok && statT != nil {
				uid = statT.UID
				gid = statT.GID
			}
			fullStat, sErr := fsObj.Stat(full)
			modeBits := uint32(info.Mode().Perm())
			if sErr == nil {
				modeBits = uint32(fullStat.Mode() & (iofs.ModePerm | iofs.ModeSetuid | iofs.ModeSetgid | iofs.ModeSticky))
			}

			isSymlink := ent.Type()&iofs.ModeSymlink != 0 || info.Mode()&iofs.ModeSymlink != 0
			if isSymlink {
				target, lErr := fsObj.ReadLink(full)
				if lErr != nil {
					return fmt.Errorf("readlink ext4 %s: %w", full, lErr)
				}
				recs = append(recs, fileRecord{
					path: "/" + full,
					kind: "link",
					mode: modeBits,
					uid:  uid,
					gid:  gid,
					hash: target,
					size: int64(len(target)),
				})
				continue
			}
			if !info.Mode().IsRegular() {
				continue
			}
			rc, oErr := fsObj.OpenFile(full, os.O_RDONLY)
			if oErr != nil {
				return fmt.Errorf("open ext4 file %s: %w", full, oErr)
			}
			h := sha256.New()
			n, cErr := io.Copy(h, rc)
			_ = rc.Close()
			if cErr != nil {
				return fmt.Errorf("read ext4 file %s: %w", full, cErr)
			}
			recs = append(recs, fileRecord{
				path: "/" + full,
				kind: "file",
				mode: modeBits,
				uid:  uid,
				gid:  gid,
				hash: hex.EncodeToString(h.Sum(nil)),
				size: n,
			})
		}
		return nil
	}
	if err := walk("."); err != nil {
		return 0, "", err
	}

	sort.Slice(recs, func(i, j int) bool { return recs[i].path < recs[j].path })
	overall := sha256.New()
	regularCount := 0
	for _, r := range recs {
		if r.kind == "file" {
			regularCount++
		}
		fmt.Fprintf(overall, "%s\t%s\t%o\t%d:%d\t%d\t%s\n", r.path, r.kind, r.mode, r.uid, r.gid, r.size, r.hash)
	}
	return regularCount, hex.EncodeToString(overall.Sum(nil)), nil
}

func sameFilePath(a, b string) bool {
	absA, err1 := filepath.Abs(a)
	absB, err2 := filepath.Abs(b)
	if err1 != nil || err2 != nil {
		return false
	}
	if runtime.GOOS == "windows" {
		return strings.EqualFold(absA, absB)
	}
	return absA == absB
}

func normalizeE2fsckExitCode(code int) int {
	// Bundled Cygwin/MSYS2 multi-call wrappers (--unpin-program=e2fsck on Windows) can return
	// POSIX wait-status encoded exit codes (e.g. exit 1 -> 0x0100 = 256).
	if code >= 256 && code <= 0xff00 && (code&0xff) == 0 {
		return code >> 8
	}
	return code
}

// isE2fsckAcceptableExit checks that e2fsck actually executed and exited with bitmask 0..3
// (0=clean, 1=corrected, 2=corrected+reboot, 3=1|2). Any bit >= 4 or binary spawn error is rejected.
func isE2fsckAcceptableExit(res executil.Result, rErr error) bool {
	if rErr == nil {
		return true
	}
	var exitErr *exec.ExitError
	if errors.As(rErr, &exitErr) {
		code := normalizeE2fsckExitCode(exitErr.ExitCode())
		return code >= 1 && code <= 3
	}
	if ae := apperr.AsError(rErr); ae != nil && ae.Code == apperr.CodeToolNonZeroExit {
		code := normalizeE2fsckExitCode(res.ExitCode)
		return code >= 1 && code <= 3
	}
	return false
}

// UnshareExt4SharedBlocks copies (or unsparses) srcImg to outImg, removes EXT4_FEATURE_RO_COMPAT_SHARED_BLOCKS
// strictly via bundled e2fsck (-E unshare_blocks) + read-only e2fsck -fn check, and verifies before/after
// file inventory SHA-256 digest equality (REQ-03). Never blindly clears 0x4000 without unsharing blocks.
func UnshareExt4SharedBlocks(ctx context.Context, srcImg, outImg, toolsWorkDir string, runner *executil.Runner) (SharedBlocksRepairResult, error) {
	rawSrc := strings.TrimSpace(srcImg)
	rawOut := strings.TrimSpace(outImg)
	if rawSrc == "" || rawOut == "" {
		return SharedBlocksRepairResult{}, apperr.New(apperr.CodeInvalidPath, "源镜像与输出路径不能为空。", "")
	}
	cleanSrc := filepath.Clean(rawSrc)
	cleanOut := filepath.Clean(rawOut)
	if sameFilePath(cleanSrc, cleanOut) {
		return SharedBlocksRepairResult{}, apperr.New(apperr.CodeInvalidPath, "输出镜像路径不能与源镜像相同（必须写入新文件以保护原镜像）。", cleanOut)
	}
	if err := safepath.CheckNoLinks(cleanSrc); err != nil {
		return SharedBlocksRepairResult{}, err
	}
	if err := os.MkdirAll(filepath.Dir(cleanOut), 0o755); err != nil {
		return SharedBlocksRepairResult{}, err
	}
	if err := safepath.CheckNoLinks(filepath.Dir(cleanOut)); err != nil {
		return SharedBlocksRepairResult{}, err
	}

	// Create unique temp work file in target directory so concurrent calls never collide.
	tmpF, err := os.CreateTemp(filepath.Dir(cleanOut), ".omniforge-unshare-*.img")
	if err != nil {
		return SharedBlocksRepairResult{}, err
	}
	tmpOut := tmpF.Name()
	_ = tmpF.Close()
	committed := false
	defer func() {
		if !committed {
			_ = os.Remove(tmpOut)
		}
	}()

	// Support both raw and Android Sparse ext4 source images transparently.
	summary, sErr := InspectImage(cleanSrc)
	if sErr != nil {
		return SharedBlocksRepairResult{}, sErr
	}
	if !strings.EqualFold(summary.Filesystem, "ext4") {
		return SharedBlocksRepairResult{}, apperr.New(apperr.CodeUnsupportedFormat, fmt.Sprintf("目标镜像不是 ext4 文件系统（检测到：%s）。", summary.Filesystem), cleanSrc)
	}
	if summary.IsSparse {
		if err := sparse.UnsparseToFile(ctx, cleanSrc, tmpOut, nil); err != nil {
			return SharedBlocksRepairResult{}, apperr.Wrap(apperr.CodeImageUnpackFailed, "转换 Sparse ext4 源镜像为 Raw 失败。", cleanSrc, err)
		}
	} else {
		srcF, oErr := os.Open(cleanSrc)
		if oErr != nil {
			return SharedBlocksRepairResult{}, oErr
		}
		dstF, cErr := os.Create(tmpOut)
		if cErr != nil {
			_ = srcF.Close()
			return SharedBlocksRepairResult{}, cErr
		}
		_, cpErr := io.Copy(dstF, srcF)
		cl1 := srcF.Close()
		cl2 := dstF.Close()
		if cpErr != nil {
			return SharedBlocksRepairResult{}, cpErr
		}
		if cl1 != nil {
			return SharedBlocksRepairResult{}, cl1
		}
		if cl2 != nil {
			return SharedBlocksRepairResult{}, cl2
		}
	}

	beforeFlags, err := readExt4ROCompatFlags(tmpOut)
	if err != nil {
		return SharedBlocksRepairResult{}, err
	}
	beforeCount, beforeDigest, err := ComputeExt4InventoryDigest(tmpOut)
	if err != nil {
		return SharedBlocksRepairResult{}, err
	}

	method := "e2fsck -E unshare_blocks"
	if runner == nil || strings.TrimSpace(toolsWorkDir) == "" {
		return SharedBlocksRepairResult{}, apperr.New(
			apperr.CodeToolNotFound,
			"解除 ext4 shared_blocks 需要内置 e2fsprogs 工具链，禁止在无 e2fsck 时直接篡改超级块标志位。",
			cleanSrc,
		)
	}
	mgr := toolset.NewManager(nil)
	paths, tErr := mgr.EnsureExt4Tools(toolsWorkDir)
	if tErr != nil || strings.TrimSpace(paths.E2fsprogsExe) == "" {
		return SharedBlocksRepairResult{}, apperr.Wrap(
			apperr.CodeToolNotFound,
			"无法准备内置 e2fsprogs 工具链，已中止解除 shared_blocks。",
			toolsWorkDir,
			tErr,
		)
	}

	res, rErr := runner.Run(ctx, executil.Request{
		BinaryPath:   paths.E2fsprogsExe,
		RetryDLLInit: true,
		Args:         []string{"--unpin-program=e2fsck", "-f", "-y", "-E", "unshare_blocks", filepath.Base(tmpOut)},
		WorkDir:      filepath.Dir(tmpOut),
		Env:          toolset.DefaultEnv(),
		Timeout:      5 * time.Minute,
	})
	if !isE2fsckAcceptableExit(res, rErr) {
		detail := strings.TrimSpace(res.Stderr + "\n" + res.Stdout)
		if detail == "" && rErr != nil {
			detail = rErr.Error()
		}
		return SharedBlocksRepairResult{}, apperr.New(
			apperr.CodeImageRepackFailed,
			fmt.Sprintf("e2fsck -E unshare_blocks 执行失败（exit=%d；常见原因：原镜像已压缩至最小容量无空闲块可用于解共享，请先解包后使用「自动扩容」重新打包 ext4）：%s", res.ExitCode, detail),
			cleanSrc,
		)
	}

	// Post-unshare read-only structural + checksum verification via e2fsck -fn.
	chkRes, chkErr := runner.Run(ctx, executil.Request{
		BinaryPath:   paths.E2fsprogsExe,
		RetryDLLInit: true,
		Args:         []string{"--unpin-program=e2fsck", "-f", "-n", filepath.Base(tmpOut)},
		WorkDir:      filepath.Dir(tmpOut),
		Env:          toolset.DefaultEnv(),
		Timeout:      5 * time.Minute,
	})
	if chkErr != nil {
		detail := strings.TrimSpace(chkRes.Stderr + "\n" + chkRes.Stdout)
		if detail == "" {
			detail = chkErr.Error()
		}
		return SharedBlocksRepairResult{}, apperr.New(
			apperr.CodeImageRepackFailed,
			fmt.Sprintf("解除 shared_blocks 后 e2fsck 只读完整性校验未通过，已中止输出：%s", detail),
			cleanOut,
		)
	}

	afterFlags, err := readExt4ROCompatFlags(tmpOut)
	if err != nil {
		return SharedBlocksRepairResult{}, err
	}
	afterCount, afterDigest, err := ComputeExt4InventoryDigest(tmpOut)
	if err != nil {
		return SharedBlocksRepairResult{}, err
	}
	if afterFlags&ext4RoCompatShared != 0 {
		return SharedBlocksRepairResult{}, apperr.New(apperr.CodeImageRepackFailed, "解除 shared_blocks 后超级块仍存在 0x4000 标志位，请先解包后重新打包 ext4。", cleanOut)
	}
	if beforeCount != afterCount || beforeDigest != afterDigest {
		return SharedBlocksRepairResult{}, apperr.New(
			apperr.CodeImageRepackFailed,
			fmt.Sprintf("解除 shared_blocks 后文件清单校验不一致（前 %d/%s vs 后 %d/%s），已中止输出。", beforeCount, beforeDigest[:12], afterCount, afterDigest[:12]),
			cleanOut,
		)
	}

	// Safe swap-backup publish: never delete existing cleanOut before rename succeeds.
	if _, statErr := os.Lstat(cleanOut); statErr == nil {
		swapBak := tmpOut + ".oldbak"
		if err := os.Rename(cleanOut, swapBak); err != nil {
			return SharedBlocksRepairResult{}, apperr.Wrap(apperr.CodeStateSaveFailed, "目标文件已存在且无法备份替换。", cleanOut, err)
		}
		if err := os.Rename(tmpOut, cleanOut); err != nil {
			_ = os.Rename(swapBak, cleanOut)
			return SharedBlocksRepairResult{}, apperr.Wrap(apperr.CodeStateSaveFailed, "重命名输出镜像失败，已还原原目标文件。", cleanOut, err)
		}
		_ = os.Remove(swapBak)
	} else {
		if err := os.Rename(tmpOut, cleanOut); err != nil {
			return SharedBlocksRepairResult{}, err
		}
	}
	committed = true

	return SharedBlocksRepairResult{
		SourceImage:           cleanSrc,
		OutputImage:           cleanOut,
		BeforeHasSharedBlocks: beforeFlags&ext4RoCompatShared != 0,
		AfterHasSharedBlocks:  afterFlags&ext4RoCompatShared != 0,
		BeforeROCompatHex:     fmt.Sprintf("0x%08x", beforeFlags),
		AfterROCompatHex:      fmt.Sprintf("0x%08x", afterFlags),
		BeforeFileCount:       beforeCount,
		AfterFileCount:        afterCount,
		BeforeDigest:          beforeDigest,
		AfterDigest:           afterDigest,
		Verified:              true,
		Method:                method,
	}, nil
}

// DetectErofsCompressionSupport inspects kernel config files (if provided) and
// returns selectable EROFS compression algorithms annotated with provenance (REQ-03).
func DetectErofsCompressionSupport(kernelOrBootDir, manualAlgo string) ErofsAlgoReport {
	opts := []ErofsAlgoOption{
		{Algo: "lz4hc,4", Source: "默认内置", Detail: "通用省空间 LZ4HC（高兼容性）"},
		{Algo: "lz4hc,9", Source: "默认内置", Detail: "Android 通用高压缩比 LZ4HC（大多数 GKI/厂商内核默认支持）"},
		{Algo: "lz4hc,12", Source: "默认内置", Detail: "极限压缩 LZ4HC"},
		{Algo: "lz4hc", Source: "默认内置", Detail: "标准 LZ4HC"},
		{Algo: "lz4", Source: "默认内置", Detail: "快速 LZ4"},
		{Algo: "none", Source: "默认内置", Detail: "无压缩（最大兼容性）"},
	}
	seen := map[string]bool{
		"lz4hc,4": true, "lz4hc,9": true, "lz4hc,12": true,
		"lz4hc": true, "lz4": true, "none": true,
	}

	if dir := strings.TrimSpace(kernelOrBootDir); dir != "" {
		_ = filepath.WalkDir(dir, func(p string, d os.DirEntry, err error) error {
			if err != nil || d.IsDir() || d.Type()&os.ModeSymlink != 0 {
				return nil
			}
			lower := strings.ToLower(d.Name())
			if lower == "config" || strings.HasSuffix(lower, ".config") || strings.HasPrefix(lower, "config-") {
				if raw, rErr := os.ReadFile(p); rErr == nil && len(raw) < 4<<20 {
					sc := bufio.NewScanner(strings.NewReader(string(raw)))
					for sc.Scan() {
						line := strings.TrimSpace(sc.Text())
						if line == "" || strings.HasPrefix(line, "#") {
							continue
						}
						checkCfg := func(cfgKey, algo string) {
							if line == cfgKey+"=y" || line == cfgKey+"=m" {
								if !seen[algo] {
									seen[algo] = true
									opts = append(opts, ErofsAlgoOption{Algo: algo, Source: "内核 config", Detail: cfgKey})
								}
							}
						}
						checkCfg("CONFIG_EROFS_FS_ZIP_LZMA", "lzma")
						checkCfg("CONFIG_EROFS_FS_ZIP_DEFLATE", "deflate")
						checkCfg("CONFIG_EROFS_FS_ZIP_ZSTD", "zstd")
					}
				}
			}
			return nil
		})
	}

	if m := strings.TrimSpace(manualAlgo); m != "" && validErofsCompressorRe.MatchString(m) && !seen[m] {
		opts = append(opts, ErofsAlgoOption{Algo: m, Source: "用户手动", Detail: "手动指定 -z 参数"})
	}

	return ErofsAlgoReport{
		Options:     opts,
		Recommended: "lz4hc,9",
	}
}

// ValidateExplicitErofsCompressor enforces REQ-03: mkfs.erofs must explicitly specify a valid compressor (-z),
// returning a structured error with selectable algorithm list when omitted or invalid.
func ValidateExplicitErofsCompressor(compressor string, report ErofsAlgoReport) (string, error) {
	c := strings.TrimSpace(compressor)
	if len(report.Options) == 0 {
		report = DetectErofsCompressionSupport("", "")
	}
	algos := make([]string, 0, len(report.Options))
	for _, o := range report.Options {
		algos = append(algos, fmt.Sprintf("%s(%s)", o.Algo, o.Source))
	}
	if c == "" || c == "未读到" {
		return "", apperr.New(
			apperr.CodeConfigParseFailed,
			fmt.Sprintf("EROFS 回打包必须显式指定压缩算法（-z），当前为空。可选算法：%s", strings.Join(algos, " / ")),
			"empty erofs compressor",
		)
	}
	if !validErofsCompressorRe.MatchString(c) {
		return "", apperr.New(
			apperr.CodeConfigParseFailed,
			fmt.Sprintf("非法的 EROFS 压缩算法参数 %q。可选算法：%s", c, strings.Join(algos, " / ")),
			c,
		)
	}
	return c, nil
}
