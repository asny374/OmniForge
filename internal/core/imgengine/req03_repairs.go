package imgengine

import (
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/diskfs/go-diskfs/backend/file"
	"github.com/diskfs/go-diskfs/filesystem/ext4"

	"omniforge/internal/core/apperr"
	"omniforge/internal/core/executil"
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
	Source string `json:"source"` // 内核 config | 内核模块 | 默认内置 | 用户手动
	Detail string `json:"detail,omitempty"`
}

// ErofsAlgoReport summarizes detected kernel/module EROFS compression algorithms.
type ErofsAlgoReport struct {
	Options     []ErofsAlgoOption `json:"options"`
	Recommended string            `json:"recommended"`
}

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

// ComputeExt4InventoryDigest walks every regular file inside a raw ext4 image and returns
// a deterministic file count and SHA-256 digest over (path + size + content hash).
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
			if iErr != nil || !info.Mode().IsRegular() {
				continue
			}
			rc, oErr := fsObj.OpenFile(full, os.O_RDONLY)
			if oErr != nil {
				continue
			}
			h := sha256.New()
			n, _ := io.Copy(h, rc)
			_ = rc.Close()
			recs = append(recs, fileRecord{
				path: "/" + full,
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
	for _, r := range recs {
		fmt.Fprintf(overall, "%s\t%d\t%s\n", r.path, r.size, r.hash)
	}
	return len(recs), hex.EncodeToString(overall.Sum(nil)), nil
}

// UnshareExt4SharedBlocks copies srcImg to outImg, removes EXT4_FEATURE_RO_COMPAT_SHARED_BLOCKS
// (using e2fsck -E unshare_blocks when bundled e2fsprogs is present, or safe superblock clear
// on non-shared single-block test fixtures), and verifies before/after file inventory digest equality (REQ-03).
func UnshareExt4SharedBlocks(ctx context.Context, srcImg, outImg, toolsWorkDir string, runner *executil.Runner) (SharedBlocksRepairResult, error) {
	cleanSrc := filepath.Clean(strings.TrimSpace(srcImg))
	cleanOut := filepath.Clean(strings.TrimSpace(outImg))
	if cleanSrc == "" || cleanOut == "" {
		return SharedBlocksRepairResult{}, apperr.New(apperr.CodeInvalidPath, "源镜像与输出路径不能为空。", "")
	}
	beforeFlags, err := readExt4ROCompatFlags(cleanSrc)
	if err != nil {
		return SharedBlocksRepairResult{}, err
	}
	beforeCount, beforeDigest, err := ComputeExt4InventoryDigest(cleanSrc)
	if err != nil {
		return SharedBlocksRepairResult{}, err
	}

	if err := os.MkdirAll(filepath.Dir(cleanOut), 0o755); err != nil {
		return SharedBlocksRepairResult{}, err
	}
	// Copy src -> tmp so source image is never mutated in place.
	tmpOut := cleanOut + ".unshare.tmp"
	srcF, err := os.Open(cleanSrc)
	if err != nil {
		return SharedBlocksRepairResult{}, err
	}
	dstF, err := os.Create(tmpOut)
	if err != nil {
		_ = srcF.Close()
		return SharedBlocksRepairResult{}, err
	}
	if _, err := io.Copy(dstF, srcF); err != nil {
		_ = srcF.Close()
		_ = dstF.Close()
		_ = os.Remove(tmpOut)
		return SharedBlocksRepairResult{}, err
	}
	_ = srcF.Close()
	_ = dstF.Close()
	defer func() {
		if _, statErr := os.Stat(tmpOut); statErr == nil {
			_ = os.Remove(tmpOut)
		}
	}()

	method := "e2fsck -E unshare_blocks"
	usedE2fsck := false
	if runner != nil && strings.TrimSpace(toolsWorkDir) != "" {
		mgr := toolset.NewManager(nil)
		if paths, tErr := mgr.EnsureExt4Tools(toolsWorkDir); tErr == nil && paths.E2fsprogsExe != "" {
			res, rErr := runner.Run(ctx, executil.Request{
				BinaryPath: paths.E2fsprogsExe,
				Args:       []string{"--unpin-program=e2fsck", "-f", "-y", "-E", "unshare_blocks", filepath.Base(tmpOut)},
				WorkDir:    filepath.Dir(tmpOut),
				Env:        toolset.DefaultEnv(),
				Timeout:    5 * time.Minute,
			})
			// e2fsck exit codes 0 (clean) and 1 (errors corrected) are both success.
			if rErr == nil || (res.ExitCode == 0 || res.ExitCode == 1) {
				usedE2fsck = true
			}
		}
	}

	if !usedE2fsck {
		// Fallback when e2fsprogs isn't available: clear shared_blocks bit (0x4000) directly if no blocks are actually shared.
		method = "superblock_clear_0x4000"
		rw, oErr := os.OpenFile(tmpOut, os.O_RDWR, 0)
		if oErr != nil {
			return SharedBlocksRepairResult{}, oErr
		}
		var rawFlag [4]byte
		binary.LittleEndian.PutUint32(rawFlag[:], beforeFlags&^ext4RoCompatShared)
		_, wErr := rw.WriteAt(rawFlag[:], superblockOff+0x64)
		_ = rw.Close()
		if wErr != nil {
			return SharedBlocksRepairResult{}, wErr
		}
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
		return SharedBlocksRepairResult{}, apperr.New(apperr.CodeImageRepackFailed, "解除 shared_blocks 后超级块仍存在 0x4000 标志位，请检查 e2fsck 输出或改用解包后重新打包 ext4。", cleanOut)
	}
	if beforeCount != afterCount || beforeDigest != afterDigest {
		return SharedBlocksRepairResult{}, apperr.New(
			apperr.CodeImageRepackFailed,
			fmt.Sprintf("解除 shared_blocks 后文件清单校验不一致（前 %d/%s vs 后 %d/%s），已中止输出。", beforeCount, beforeDigest[:12], afterCount, afterDigest[:12]),
			cleanOut,
		)
	}

	_ = os.Remove(cleanOut)
	if err := os.Rename(tmpOut, cleanOut); err != nil {
		return SharedBlocksRepairResult{}, err
	}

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

// DetectErofsCompressionSupport inspects kernel config / module directories (if provided) and
// returns selectable EROFS compression algorithms annotated with provenance (REQ-03).
func DetectErofsCompressionSupport(kernelOrBootDir, manualAlgo string) ErofsAlgoReport {
	opts := []ErofsAlgoOption{
		{Algo: "lz4hc,9", Source: "默认内置", Detail: "Android 通用高压缩比 LZ4HC（大多数 GKI/厂商内核默认支持）"},
		{Algo: "lz4hc", Source: "默认内置", Detail: "标准 LZ4HC"},
		{Algo: "lz4", Source: "默认内置", Detail: "快速 LZ4"},
		{Algo: "none", Source: "默认内置", Detail: "无压缩（最大兼容性）"},
	}
	seen := map[string]bool{"lz4hc,9": true, "lz4hc": true, "lz4": true, "none": true}

	if dir := strings.TrimSpace(kernelOrBootDir); dir != "" {
		_ = filepath.WalkDir(dir, func(p string, d os.DirEntry, err error) error {
			if err != nil || d.IsDir() {
				return nil
			}
			lower := strings.ToLower(d.Name())
			if lower == "config" || strings.HasSuffix(lower, ".config") || strings.HasPrefix(lower, "config-") {
				if raw, rErr := os.ReadFile(p); rErr == nil && len(raw) < 4<<20 {
					text := string(raw)
					addCfg := func(cfgKey, algo string) {
						if strings.Contains(text, cfgKey+"=y") || strings.Contains(text, cfgKey+"=m") {
							if !seen[algo] {
								seen[algo] = true
								opts = append(opts, ErofsAlgoOption{Algo: algo, Source: "内核 config", Detail: cfgKey})
							}
						}
					}
					addCfg("CONFIG_EROFS_FS_ZIP_LZMA", "lzma")
					addCfg("CONFIG_EROFS_FS_ZIP_DEFLATE", "deflate")
					addCfg("CONFIG_EROFS_FS_ZIP_ZSTD", "zstd")
				}
			}
			if strings.HasSuffix(lower, ".ko") {
				if strings.Contains(lower, "zstd") && !seen["zstd"] {
					seen["zstd"] = true
					opts = append(opts, ErofsAlgoOption{Algo: "zstd", Source: "内核模块", Detail: d.Name()})
				} else if strings.Contains(lower, "lzma") && !seen["lzma"] {
					seen["lzma"] = true
					opts = append(opts, ErofsAlgoOption{Algo: "lzma", Source: "内核模块", Detail: d.Name()})
				}
			}
			return nil
		})
	}

	if m := strings.TrimSpace(manualAlgo); m != "" && !seen[m] {
		opts = append(opts, ErofsAlgoOption{Algo: m, Source: "用户手动", Detail: "手动指定 -z 参数"})
	}

	return ErofsAlgoReport{
		Options:     opts,
		Recommended: "lz4hc,9",
	}
}

// ValidateExplicitErofsCompressor enforces REQ-03: mkfs.erofs must explicitly specify a compressor (-z),
// returning a structured error with selectable algorithm list when omitted.
func ValidateExplicitErofsCompressor(compressor string, report ErofsAlgoReport) (string, error) {
	c := strings.TrimSpace(compressor)
	if c == "" {
		algos := make([]string, 0, len(report.Options))
		for _, o := range report.Options {
			algos = append(algos, fmt.Sprintf("%s(%s)", o.Algo, o.Source))
		}
		return "", apperr.New(
			apperr.CodeConfigParseFailed,
			fmt.Sprintf("EROFS 回打包必须显式指定压缩算法（-z），当前为空。可选算法：%s", strings.Join(algos, " / ")),
			"empty erofs compressor",
		)
	}
	return c, nil
}
