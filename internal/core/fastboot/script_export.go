package fastboot

import (
	"archive/tar"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"

	"omniforge/internal/core/apperr"
	"omniforge/internal/core/avb"
	"omniforge/internal/core/sysinfo"
)

type scriptManifestEntry struct {
	relPath string
	member  string
	size    int64
	sha256  string
}

// ExportScriptPackage writes an unpacked Xiaomi fastboot script package directory
// (images/ + flash_all*.bat/.sh scripts + synchronized factory checksum manifests)
// into a new directory outputDir and verifies every written file and AVB digest by
// independent readback before returning (Spec Section 3.4, 5, 11.9).
func ExportScriptPackage(ctx context.Context, preview Preview, replacements []Replacement, outputDir string, anchor *avb.TrustAnchor, opts RepackOptions, report func(float64, string)) (RepackResult, error) {
	if strings.TrimSpace(outputDir) == "" {
		return RepackResult{}, apperr.New(apperr.CodeInvalidPath, "请指定 fastboot 脚本包的导出目录。", "")
	}
	progress := func(pct float64, message string) {
		if report != nil {
			report(pct, message)
		}
	}
	updates, err := prepareReplacements(ctx, preview, replacements, progress)
	if err != nil {
		return RepackResult{}, err
	}
	defer closePreparedReplacements(updates)

	scratchParent := filepath.Dir(outputDir)
	changedImageDirs := make(map[string]bool, len(updates))
	for member := range updates {
		changedImageDirs[path.Dir(member)] = true
	}
	filesystems, err := compareReplacementFilesystems(ctx, preview, replacements, updates, scratchParent, opts.Rules, func(percent int) {
		progress(15+0.19*float64(percent), "正在对比原包与替换镜像的 P2/P3 和 P4")
	})
	if err != nil {
		return RepackResult{}, err
	}
	if err := filesystems.blockingError(); err != nil {
		return RepackResult{}, err
	}
	checksums, err := planFactoryChecksums(ctx, preview, updates, changedImageDirs, func(percent int) {
		progress(34+0.05*float64(percent), "正在核对厂商校验清单和替换镜像")
	})
	if err != nil {
		return RepackResult{}, err
	}
	progress(39, "正在核对替换后的 AVB 签名链")
	audit, err := auditReplacements(ctx, preview, updates, scratchParent)
	if err != nil {
		return RepackResult{}, err
	}
	var baseline *hashAudit
	if anchor != nil {
		before, after := AuditTrust(audit.Before, *anchor), AuditTrust(audit.After, *anchor)
		audit.BeforeTrust, audit.AfterTrust = &before, &after
		audit.Baseline = compareTrust(before, after)
		if !opts.ForceP1 {
			if err := blockAVBRegressions(audit.Baseline); err != nil {
				return RepackResult{}, err
			}
		}
		overview := affectedBaseline(audit.Before, before, updates)
		if len(overview.References) > 0 {
			baseline = newHashAudit(preview.Images, overview, scratchParent)
		}
	}

	// Precheck destination volume free space for the unpacked images.
	var estimatedBytes int64
	for _, img := range preview.Images {
		if u, ok := updates[img.Member]; ok {
			estimatedBytes += u.change.NewBytes
		} else {
			estimatedBytes += img.Bytes
		}
	}
	if space, err := sysinfo.QueryDiskSpace(scratchParent); err == nil && estimatedBytes > 0 && space.FreeBytes < uint64(estimatedBytes) {
		return RepackResult{}, apperr.New(apperr.CodeInsufficientSpace,
			"目标磁盘可用空间不足，无法导出 fastboot 脚本包目录。",
			fmt.Sprintf("dir=%s need=%d free=%d", scratchParent, estimatedBytes, space.FreeBytes))
	}

	if err := os.Mkdir(outputDir, 0755); err != nil {
		return RepackResult{}, apperr.Wrap(apperr.CodeStateSaveFailed, "无法创建 fastboot 脚本包暂存目录。", outputDir, err)
	}
	complete := false
	defer func() {
		if !complete {
			_ = os.RemoveAll(outputDir)
		}
	}()

	root, err := os.OpenRoot(outputDir)
	if err != nil {
		return RepackResult{}, apperr.Wrap(apperr.CodeStateSaveFailed, "无法打开 fastboot 脚本包暂存目录。", outputDir, err)
	}
	defer root.Close()

	var manifest []scriptManifestEntry
	writtenChecksums := 0
	seenFiles := make(map[string]string)
	seenDirs := make(map[string]string)
	registerParentDirs := func(cleanPath string) error {
		for dir := path.Dir(cleanPath); dir != "." && dir != "/"; dir = path.Dir(dir) {
			low := strings.ToLower(dir)
			if prev, conflict := seenFiles[low]; conflict {
				return apperr.New(apperr.CodeInvalidPath, "线刷包含有与文件冲突的目录路径，无法导出脚本包。", prev)
			}
			seenDirs[low] = dir
		}
		return nil
	}

	result := RepackResult{
		OutputFormat:     "fastboot_script",
		SourceSHA256:     preview.SHA256,
		AVB:              audit,
		FilesystemChecks: filesystems,
		ChecksumUpdates:  checksums.updates,
		ChecksumIssues:   checksums.issues,
		Unchecked:        []string{"设备信任的公钥与分区内容的 AVB 验证", "设备回滚值与厂商 ARB", "真机刷入与启动"},
	}

	original, err := scan(ctx, preview.Source, func(percent int) {
		progress(40+0.35*float64(percent), "正在流式导出 fastboot 脚本包目录")
	}, func(header *tar.Header, input io.Reader) error {
		hdr, err := writableHeader(header)
		if err != nil {
			return err
		}
		cleanPath, _ := safeTarPath(hdr.Name)
		switch hdr.Typeflag {
		case tar.TypeSymlink, tar.TypeLink:
			return apperr.New(apperr.CodeUnsupportedFormat, "fastboot 脚本包目录导出暂不支持归档内的符号链接或硬链接条目。", hdr.Name)
		case tar.TypeDir:
			if cleanPath == "." {
				return nil
			}
			low := strings.ToLower(cleanPath)
			if prev, conflict := seenFiles[low]; conflict {
				return apperr.New(apperr.CodeInvalidPath, "线刷包含有在 Windows 路径下与文件冲突的目录，无法导出脚本包。", prev)
			}
			if prev, exists := seenDirs[low]; exists && prev != cleanPath {
				return apperr.New(apperr.CodeInvalidPath, "线刷包含有在 Windows 大小写不敏感路径下冲突的目录，无法导出脚本包。", hdr.Name)
			}
			if err := registerParentDirs(cleanPath); err != nil {
				return err
			}
			seenDirs[low] = cleanPath
			return rootMkdirAll(root, cleanPath)
		case tar.TypeReg:
			low := strings.ToLower(cleanPath)
			if _, exists := seenFiles[low]; exists {
				return apperr.New(apperr.CodeInvalidPath, "线刷包含有重复或在 Windows 大小写不敏感路径下冲突的文件，无法导出脚本包。", hdr.Name)
			}
			if _, conflict := seenDirs[low]; conflict {
				return apperr.New(apperr.CodeInvalidPath, "线刷包含有与目录冲突的文件路径，无法导出脚本包。", hdr.Name)
			}
			if err := registerParentDirs(cleanPath); err != nil {
				return err
			}
			seenFiles[low] = cleanPath
		default:
			return apperr.New(apperr.CodeUnsupportedFormat, "线刷包含有当前无法导出的特殊归档条目。", hdr.Name)
		}

		member, _ := regularMember(hdr)
		update, replace := updates[member]
		checksumBody, replaceChecksum := checksums.bodies[member]
		writeSize := hdr.Size
		if replace {
			if hdr.Size != update.change.OriginalBytes {
				return changedArchive(preview.Source)
			}
			if baseline != nil {
				if err := baseline.check(ctx, member, hdr.Size, input); err != nil {
					return err
				}
			}
			writeSize = update.change.NewBytes
			input = &scanReader{ctx: ctx, source: update.file}
		} else if replaceChecksum {
			writeSize = int64(len(checksumBody))
			input = bytes.NewReader(checksumBody)
			writtenChecksums++
		}
		if writeSize > 64<<20 {
			if err := checkScratchSpace(scratchParent, writeSize); err != nil {
				return err
			}
		}
		if dir := path.Dir(cleanPath); dir != "." && dir != "/" {
			if err := rootMkdirAll(root, dir); err != nil {
				return err
			}
		}
		fileMode := os.FileMode(0644)
		if strings.HasSuffix(strings.ToLower(cleanPath), ".sh") {
			fileMode = 0755
		}
		dst, err := root.OpenFile(cleanPath, os.O_WRONLY|os.O_CREATE|os.O_EXCL, fileMode)
		if err != nil {
			return apperr.Wrap(apperr.CodeStateSaveFailed, "无法写入脚本包文件。", cleanPath, err)
		}
		hash := sha256.New()
		target := io.MultiWriter(dst, hash)
		body := &io.LimitedReader{R: input, N: writeSize}
		var copyErr error
		if baseline != nil && !replace && !replaceChecksum {
			copyErr = baseline.check(ctx, member, writeSize, io.TeeReader(body, target))
		}
		if copyErr == nil {
			_, copyErr = io.Copy(target, body)
		}
		closeErr := dst.Close()
		if copyErr != nil {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			return copyErr
		}
		if closeErr != nil {
			return apperr.Wrap(apperr.CodeStateSaveFailed, "写入脚本包文件失败。", cleanPath, closeErr)
		}
		if body.N != 0 {
			return apperr.New(apperr.CodeCorruptedInput, "归档条目长度与文件头不一致。", hdr.Name)
		}
		sum := hex.EncodeToString(hash.Sum(nil))
		if replace {
			info, err := update.file.Stat()
			if err != nil {
				return err
			}
			if sum != update.change.SHA256 || info.Size() != update.change.NewBytes {
				return apperr.New(apperr.CodeCorruptedInput, "替换镜像在导出期间发生变化。", hdr.Name)
			}
			result.Changes = append(result.Changes, update.change)
		} else {
			if !replaceChecksum {
				result.UnchangedMembers++
			}
			unchecked, known := checksums.unchecked[member]
			if unchecked || !known && factoryChecksumList(member, changedImageDirs) {
				result.Unchecked = append(result.Unchecked, fmt.Sprintf("厂商校验清单 %s 中的摘要未与替换镜像核对", member))
			}
			if lower := strings.ToLower(path.Base(cleanPath)); strings.HasPrefix(lower, "flash_all") &&
				(strings.HasSuffix(lower, ".sh") || strings.HasSuffix(lower, ".bat")) {
				result.PreservedScripts++
				result.Scripts = append(result.Scripts, cleanPath)
			}
		}
		manifest = append(manifest, scriptManifestEntry{
			relPath: cleanPath,
			member:  member,
			size:    writeSize,
			sha256:  sum,
		})
		return nil
	})
	if err != nil {
		return RepackResult{}, err
	}
	if original != preview.SHA256 || len(result.Changes) != len(updates) || writtenChecksums != len(checksums.bodies) {
		return RepackResult{}, changedArchive(preview.Source)
	}

	// Independent full readback verification of every file written to the script directory.
	hashAudit := newHashAudit(preview.Images, audit.After, scratchParent)
	var totalBytes int64
	for i, entry := range manifest {
		if err := ctx.Err(); err != nil {
			return RepackResult{}, err
		}
		f, err := root.Open(entry.relPath)
		if err != nil {
			return RepackResult{}, apperr.Wrap(apperr.CodeCorruptedInput, "无法回读导出的脚本包文件。", entry.relPath, err)
		}
		st, statErr := f.Stat()
		if statErr != nil || !st.Mode().IsRegular() || st.Size() != entry.size {
			_ = f.Close()
			return RepackResult{}, apperr.Wrap(apperr.CodeCorruptedInput, "导出脚本包文件大小与预期不一致。", entry.relPath, statErr)
		}
		h := sha256.New()
		_, copyErr := io.Copy(h, &scanReader{ctx: ctx, source: f})
		if copyErr != nil {
			_ = f.Close()
			return RepackResult{}, copyErr
		}
		if hex.EncodeToString(h.Sum(nil)) != entry.sha256 {
			_ = f.Close()
			return RepackResult{}, apperr.New(apperr.CodeCorruptedInput, "导出脚本包文件回读 SHA-256 不一致。", entry.relPath)
		}
		if hashAudit.hasChecks(entry.member) {
			if err := hashAudit.checkAt(ctx, entry.member, entry.size, f); err != nil {
				_ = f.Close()
				return RepackResult{}, err
			}
		}
		if err := f.Close(); err != nil {
			return RepackResult{}, err
		}
		totalBytes += entry.size
		result.VerifiedMembers++
		progress(75+0.24*float64(i+1)/float64(max(1, len(manifest))), "正在回读校验脚本包文件与 AVB 摘要")
	}
	if result.VerifiedMembers != len(manifest) {
		return RepackResult{}, apperr.New(apperr.CodeCorruptedInput, "导出脚本包文件数与预期不一致。", outputDir)
	}

	// Deterministic manifest fingerprint over all verified files in the script package.
	sortedManifest := slices.Clone(manifest)
	slices.SortFunc(sortedManifest, func(a, b scriptManifestEntry) int {
		return strings.Compare(a.relPath, b.relPath)
	})
	manifestDigest := sha256.New()
	for _, entry := range sortedManifest {
		_, _ = fmt.Fprintf(manifestDigest, "%s\t%s\n", entry.relPath, entry.sha256)
	}
	pkgSum := hex.EncodeToString(manifestDigest.Sum(nil))

	result.SHA256 = pkgSum
	result.SizeBytes = totalBytes
	slices.Sort(result.Scripts)
	hashAudit.report.ArchiveSHA256 = pkgSum
	result.AVB.Hashes = hashAudit.report
	if baseline != nil {
		baseline.report.ArchiveSHA256 = original
		result.AVB.SourceHashes = &baseline.report
		result.AVB.Baseline = append(result.AVB.Baseline, compareHashes(baseline.report, hashAudit.report, *audit.AfterTrust)...)
	}
	if audit.AfterTrust != nil {
		var beforeTrust TrustAudit
		if audit.BeforeTrust != nil {
			beforeTrust = *audit.BeforeTrust
		}
		result.AVB.Baseline = append(result.AVB.Baseline, compareNewHashes(audit.Before, beforeTrust, hashAudit.report, *audit.AfterTrust)...)
		if err := blockAVBRegressions(result.AVB.Baseline); err != nil {
			if !opts.ForceP1 {
				return RepackResult{}, err
			}
			result.AVB.ForcedP1Export = true
			for _, check := range result.AVB.Baseline {
				if check.Result == "regression" {
					result.AVB.SkippedP1Checks = append(result.AVB.SkippedP1Checks, check)
				}
			}
			result.Unchecked = append(result.Unchecked, fmt.Sprintf("用户已确认跳过 %d 项 P1 拦截并强制导出（含 --flags 方案或签名链退化，仅限解锁 BL）", len(result.AVB.SkippedP1Checks)))
		}
	}
	complete = true
	return result, nil
}

func rootMkdirAll(root *os.Root, relDir string) error {
	parts := strings.Split(path.Clean(relDir), "/")
	cur := ""
	for _, part := range parts {
		if part == "" || part == "." {
			continue
		}
		if cur == "" {
			cur = part
		} else {
			cur += "/" + part
		}
		if err := root.Mkdir(cur, 0755); err != nil && !errors.Is(err, os.ErrExist) {
			return apperr.Wrap(apperr.CodeStateSaveFailed, "无法创建脚本包子目录。", cur, err)
		}
	}
	return nil
}
