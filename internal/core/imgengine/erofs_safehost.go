package imgengine

import (
	"context"
	"encoding/base64"
	"fmt"
	"io"
	iofs "io/fs"
	"os"
	"path"
	"path/filepath"
	"strings"

	erofs "github.com/erofs/go-erofs"

	"omniforge/internal/core/apperr"
	"omniforge/internal/core/cygsymlink"
	"omniforge/internal/core/fsctx"
	"omniforge/internal/core/safepath"
)

// erofsHasWindowsHostileNames probes an EROFS image in pure Go (metadata only) and reports
// whether any node has a Windows-illegal filename, reserved device name, trailing dot/space,
// or case-only sibling collision that would corrupt or silently overwrite on NTFS.
func erofsHasWindowsHostileNames(ctx context.Context, rawImgPath string) bool {
	if ctx != nil && ctx.Err() != nil {
		return false
	}
	f, err := os.Open(rawImgPath)
	if err != nil {
		return false
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil {
		return false
	}
	img, err := erofs.Open(io.NewSectionReader(f, 0, st.Size()), erofs.WithCompressedMetadata())
	if err != nil {
		return false
	}

	const maxProbeDepth = 64
	visitedDirs := make(map[int64]bool)
	if rootInfo, rErr := iofs.Stat(img, "."); rErr == nil {
		if stat, ok := rootInfo.Sys().(*erofs.Stat); ok && stat != nil && stat.Ino != 0 {
			visitedDirs[stat.Ino] = true
		}
	}

	hostile := false
	var walk func(dir string, depth int)
	walk = func(dir string, depth int) {
		if hostile || depth > maxProbeDepth {
			return
		}
		if ctx != nil && ctx.Err() != nil {
			return
		}
		entries, err := iofs.ReadDir(img, dir)
		if err != nil {
			return
		}
		seenLower := make(map[string]string, len(entries))
		for _, de := range entries {
			if ctx != nil && ctx.Err() != nil {
				return
			}
			name := de.Name()
			if name == "." || name == ".." {
				continue
			}
			if fsctx.NeedsWindowsEscape(name) {
				hostile = true
				return
			}
			low := strings.ToLower(name)
			if prev, exists := seenLower[low]; exists && prev != name {
				hostile = true
				return
			}
			seenLower[low] = name
			if de.IsDir() {
				if info, iErr := de.Info(); iErr == nil {
					if stat, ok := info.Sys().(*erofs.Stat); ok && stat != nil && stat.Ino != 0 {
						if visitedDirs[stat.Ino] {
							continue // cycle detected; break recursion
						}
						visitedDirs[stat.Ino] = true
					}
				}
				child := name
				if dir != "." && dir != "" {
					child = path.Join(dir, name)
				}
				walk(child, depth+1)
			}
		}
	}
	walk(".", 0)
	return hostile
}

// unpackErofsSafeHost extracts an EROFS image directly in pure Go via go-erofs using
// reversible NTFS host path escaping (fsctx.HostPathMapper) so case collisions, Windows
// reserved names (CON/NUL/COM1...), trailing dots/spaces, and illegal characters are
// preserved losslessly without silent overwrites.
func (e *Engine) unpackErofsSafeHost(
	ctx context.Context,
	summary ImageSummary,
	partName string,
	rawImgPath string,
	srcHash string,
	workDir string,
	ctxDir string,
	report func(float64, string),
) (UnpackResult, error) {
	report(55, "检测到 Windows 特殊文件名/大小写冲突，正在使用安全映射模式解包 EROFS...")
	f, err := os.Open(rawImgPath)
	if err != nil {
		return UnpackResult{}, apperr.Wrap(apperr.CodeFileNotFound, "无法打开 EROFS 镜像。", rawImgPath, err)
	}
	defer f.Close()

	efs, err := erofs.EroFS(f)
	if err != nil {
		return UnpackResult{}, apperr.Wrap(apperr.CodeImageUnpackFailed, "纯 Go EROFS 读取器打开镜像失败。", rawImgPath, err)
	}

	fsCfgMap := make(map[string]fsctx.FsConfigEntry)
	fileCtxMap := make(map[string]string)
	symlinksMap := make(map[string]string)
	security := make(map[string]map[string]string)
	hostMapper := fsctx.NewHostPathMapper()

	recordNodeMeta := func(rel string, info iofs.FileInfo) {
		mode := extractUnixPermBits(info.Mode())
		var uid, gid int
		var caps uint64
		if stat, ok := info.Sys().(*erofs.Stat); ok && stat != nil {
			uid = int(stat.UID)
			gid = int(stat.GID)
			for _, key := range []string{"security.selinux", "security.capability"} {
				if val, found := stat.Xattrs[key]; found {
					raw := []byte(val)
					if security[rel] == nil {
						security[rel] = make(map[string]string)
					}
					security[rel][key] = base64.StdEncoding.EncodeToString(raw)
					if key == "security.selinux" {
						if lbl := trimCString(raw); lbl != "" {
							fileCtxMap[rel] = lbl
						}
					}
					if key == "security.capability" {
						caps = decodeVfsCapV2(raw)
					}
				}
			}
		}
		fsCfgMap[rel] = fsctx.FsConfigEntry{
			RelPath:      rel,
			UID:          uid,
			GID:          gid,
			Mode:         mode,
			Capabilities: caps,
		}
	}

	if rootInfo, rErr := iofs.Stat(efs, "."); rErr == nil {
		recordNodeMeta("", rootInfo)
	} else {
		fsCfgMap[""] = fsctx.FsConfigEntry{RelPath: "", UID: 0, GID: 0, Mode: 0o755}
	}

	copyBuf := make([]byte, 256*1024)
	var fileCount, dirCount, linkCount int
	var totalCopied int64
	const maxErofsCopyBytes int64 = 128 * 1024 * 1024 * 1024
	const maxErofsDepth = 64
	visitedDirs := make(map[int64]bool)
	if rootInfo, rErr := iofs.Stat(efs, "."); rErr == nil {
		if stat, ok := rootInfo.Sys().(*erofs.Stat); ok && stat != nil && stat.Ino != 0 {
			visitedDirs[stat.Ino] = true
		}
	}

	var walk func(erofsDir string, depth int) error
	walk = func(erofsDir string, depth int) error {
		if depth > maxErofsDepth {
			return apperr.New(apperr.CodeCorruptedInput, "EROFS 目录嵌套深度超过安全上限（64 层）。", erofsDir)
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		entries, err := iofs.ReadDir(efs, erofsDir)
		if err != nil {
			return apperr.Wrap(apperr.CodeImageUnpackFailed, fmt.Sprintf("读取 EROFS 目录 %s 失败。", erofsDir), erofsDir, err)
		}
		for _, de := range entries {
			name := de.Name()
			if name == "." || name == ".." {
				continue
			}
			if strings.ContainsAny(name, `/\`) || strings.ContainsRune(name, 0) {
				return apperr.New(apperr.CodeCorruptedInput, "检测到非法 EROFS 目录项名（含路径分隔符或空字符），已拦截路径穿越。", name)
			}
			childPath := name
			if erofsDir != "." && erofsDir != "" {
				childPath = path.Join(erofsDir, name)
			}
			relPosix := strings.TrimPrefix(childPath, "/")
			hostRel := hostMapper.Map(relPosix)
			if hostRel == "" || !filepath.IsLocal(filepath.FromSlash(hostRel)) {
				return apperr.New(apperr.CodeCorruptedInput, "EROFS 映射目标路径超出工作目录。", relPosix)
			}
			hostDest := filepath.Join(workDir, filepath.FromSlash(hostRel))
			if relCheck, rErr := filepath.Rel(workDir, hostDest); rErr != nil || !filepath.IsLocal(relCheck) {
				return apperr.New(apperr.CodeCorruptedInput, "EROFS 节点目标路径越界，已阻止写入。", relPosix)
			}

			info, iErr := de.Info()
			if iErr != nil {
				return apperr.Wrap(apperr.CodeImageUnpackFailed, fmt.Sprintf("读取 EROFS 节点信息失败：%s", relPosix), relPosix, iErr)
			}
			recordNodeMeta(relPosix, info)

			if info.IsDir() {
				if stat, ok := info.Sys().(*erofs.Stat); ok && stat != nil && stat.Ino != 0 {
					if visitedDirs[stat.Ino] {
						return apperr.New(apperr.CodeCorruptedInput, "检测到 EROFS 目录环引用，已中止解包以防死循环。", relPosix)
					}
					visitedDirs[stat.Ino] = true
				}
				dirCount++
				if err := safepath.MkdirAllInRoot(workDir, hostDest, 0o755); err != nil {
					return apperr.Wrap(apperr.CodeImageUnpackFailed, "创建本地子目录失败。", hostDest, err)
				}
				if err := walk(childPath, depth+1); err != nil {
					return err
				}
				continue
			}

			if info.Mode()&iofs.ModeSymlink != 0 {
				linkCount++
				var target string
				if rc, oErr := efs.Open(childPath); oErr == nil {
					b, _ := io.ReadAll(io.LimitReader(rc, 4096))
					_ = rc.Close()
					target = strings.TrimRight(string(b), "\x00")
				}
				if err := safepath.MkdirAllInRoot(workDir, filepath.Dir(hostDest), 0o755); err != nil {
					return apperr.Wrap(apperr.CodeImageUnpackFailed, "创建符号链接父目录失败。", hostDest, err)
				}
				if err := safepath.EnsureSafeTarget(workDir, hostDest); err != nil {
					return err
				}
				if err := cygsymlink.Write(hostDest, target); err != nil {
					return err
				}
				symlinksMap[relPosix] = target
				continue
			}

			if !info.Mode().IsRegular() {
				continue
			}

			fileCount++
			if err := safepath.MkdirAllInRoot(workDir, filepath.Dir(hostDest), 0o755); err != nil {
				return apperr.Wrap(apperr.CodeImageUnpackFailed, "创建文件父目录失败。", hostDest, err)
			}
			if err := safepath.EnsureSafeTarget(workDir, hostDest); err != nil {
				return err
			}
			srcF, err := efs.Open(childPath)
			if err != nil {
				return apperr.Wrap(apperr.CodeImageUnpackFailed, fmt.Sprintf("读取 EROFS 文件失败：%s", relPosix), relPosix, err)
			}
			dstF, err := os.OpenFile(hostDest, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o644)
			if err != nil {
				_ = srcF.Close()
				return apperr.Wrap(apperr.CodeImageUnpackFailed, "创建本地输出文件失败。", hostDest, err)
			}
			nCopied, cpErr := io.CopyBuffer(dstF, io.LimitReader(srcF, maxErofsCopyBytes-totalCopied+1), copyBuf)
			closeErr := dstF.Close()
			_ = srcF.Close()
			totalCopied += nCopied
			if totalCopied > maxErofsCopyBytes {
				_ = os.Remove(hostDest)
				return apperr.New(apperr.CodeCorruptedInput, "EROFS 解压累计体积超过安全上限（128 GiB）。", relPosix)
			}
			if cpErr != nil {
				return apperr.Wrap(apperr.CodeImageUnpackFailed, fmt.Sprintf("流式写出 EROFS 文件失败：%s", relPosix), relPosix, cpErr)
			}
			if closeErr != nil {
				return apperr.Wrap(apperr.CodeImageUnpackFailed, fmt.Sprintf("关闭输出文件失败：%s", relPosix), relPosix, closeErr)
			}
		}
		return nil
	}

	if err := walk(".", 0); err != nil {
		return UnpackResult{}, err
	}

	report(90, "正在保存 EROFS 安全映射上下文 (.ctx)...")
	detectedComp := "none"
	if summary.IsCompressed {
		detectedComp = "lz4hc,9"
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
			UUID:              summary.UUID,
			VolumeLabel:       summary.VolumeLabel,
			FixedTimestamp:    summary.BuildTimestamp,
			Compressor:        detectedComp,
			MountPoint:        "/" + partName,
			SourceSHA256:      srcHash,
			HostPathMap:       hostMapper.MapCopy(),
		},
		FsConfig:       fsCfgMap,
		FileContexts:   fileCtxMap,
		Symlinks:       symlinksMap,
		SecurityXattrs: security,
	}
	if err := bundle.Save(ctxDir); err != nil {
		return UnpackResult{}, err
	}

	report(100, "EROFS 分区安全映射解包完成")
	return UnpackResult{
		PartitionName:  partName,
		Filesystem:     "erofs",
		WasSparse:      summary.IsSparse,
		WorkTreeDir:    workDir,
		ContextDir:     ctxDir,
		FileCount:      fileCount,
		DirCount:       dirCount,
		SymlinkCount:   linkCount,
		LogicalBytes:   summary.LogicalBytes,
		SourceSHA256:   srcHash,
		DetectedOption: detectedComp,
		Summary:        summary,
	}, nil
}
