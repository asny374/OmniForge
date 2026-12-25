package fastboot

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"unicode"

	"omniforge/internal/core/apperr"
	"omniforge/internal/core/avb"
	"omniforge/internal/core/precheck"
	"omniforge/internal/core/sparse"
	"omniforge/internal/core/superimage"
)

type Replacement struct {
	Member string `json:"member"`
	Source string `json:"source"`
}

type Change struct {
	Member        string `json:"member"`
	OriginalBytes int64  `json:"originalBytes"`
	NewBytes      int64  `json:"newBytes"`
	LogicalBytes  int64  `json:"logicalBytes"`
	Sparse        bool   `json:"sparse"`
	SHA256        string `json:"sha256"`
}

type RepackResult struct {
	OutputFormat     string                  `json:"outputFormat,omitempty"`
	SourceSHA256     string                  `json:"sourceSha256"`
	SHA256           string                  `json:"sha256"`
	SizeBytes        int64                   `json:"sizeBytes"`
	Compression      int                     `json:"compression"`
	VerifiedMembers  int                     `json:"verifiedMembers"`
	UnchangedMembers int                     `json:"unchangedMembers"`
	PreservedScripts int                     `json:"preservedScripts"`
	Scripts          []string                `json:"scripts,omitempty"`
	Changes          []Change                `json:"changes"`
	ChecksumUpdates  []FactoryChecksumUpdate `json:"checksumUpdates,omitempty"`
	ChecksumIssues   []FactoryChecksumIssue  `json:"checksumIssues,omitempty"`
	Unchecked        []string                `json:"unchecked"`
	AVB              AVBReport               `json:"avb"`
	FilesystemChecks FilesystemPrecheck      `json:"filesystemChecks"`
}

type preparedReplacement struct {
	file     *os.File
	logical  io.ReaderAt
	change   Change
	metadata VBMetaEntry
}

type manifestMember struct {
	header  [32]byte
	content string
}

type RepackOptions struct {
	Rules   FilesystemRules
	ForceP1 bool
}

// Repack writes an archive to a new file and verifies it before returning it to the caller.
func Repack(ctx context.Context, preview Preview, replacements []Replacement, output string, compression int, anchor *avb.TrustAnchor, report func(float64, string)) (RepackResult, error) {
	return RepackWithOptions(ctx, preview, replacements, output, compression, anchor, RepackOptions{Rules: FilesystemRules{P2: true, P3: true, P4: true}}, report)
}

func RepackWithFilesystemRules(ctx context.Context, preview Preview, replacements []Replacement, output string, compression int, anchor *avb.TrustAnchor, rules FilesystemRules, report func(float64, string)) (RepackResult, error) {
	return RepackWithOptions(ctx, preview, replacements, output, compression, anchor, RepackOptions{Rules: rules}, report)
}

func RepackWithOptions(ctx context.Context, preview Preview, replacements []Replacement, output string, compression int, anchor *avb.TrustAnchor, opts RepackOptions, report func(float64, string)) (RepackResult, error) {
	rules := opts.Rules
	if compression < gzip.NoCompression || compression > gzip.BestCompression {
		return RepackResult{}, fmt.Errorf("invalid gzip compression level %d", compression)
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
	changedImageDirs := make(map[string]bool, len(updates))
	for member := range updates {
		changedImageDirs[path.Dir(member)] = true
	}
	filesystems, err := compareReplacementFilesystems(ctx, preview, replacements, updates, filepath.Dir(output), rules, func(percent int) {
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
	audit, err := auditReplacements(ctx, preview, updates, filepath.Dir(output))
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
			baseline = newHashAudit(preview.Images, overview, filepath.Dir(output))
		}
	}

	file, err := os.OpenFile(output, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0644)
	if err != nil {
		return RepackResult{}, err
	}
	complete := false
	defer func() {
		if !complete {
			_ = file.Close()
			_ = os.Remove(output)
		}
	}()
	gz, err := gzip.NewWriterLevel(file, compression)
	if err != nil {
		return RepackResult{}, err
	}
	writer := tar.NewWriter(gz)
	var manifest []manifestMember
	writtenChecksums := 0
	seenLinks := make(map[string]bool)
	seenRegular := make(map[string]bool)
	parentDirs := make(map[string]bool)
	recordParents := func(p string) {
		for dir := path.Dir(p); dir != "." && dir != "/"; dir = path.Dir(dir) {
			parentDirs[dir] = true
		}
	}
	for _, img := range preview.Images {
		recordParents(img.Member)
	}
	for member := range checksums.bodies {
		recordParents(member)
	}
	result := RepackResult{
		OutputFormat: "fastboot_tgz",
		SourceSHA256: preview.SHA256, Compression: compression,
		AVB:              audit,
		FilesystemChecks: filesystems,
		ChecksumUpdates:  checksums.updates,
		ChecksumIssues:   checksums.issues,
		Unchecked:        []string{"设备信任的公钥与分区内容的 AVB 验证", "设备回滚值与厂商 ARB", "真机刷入与启动"},
	}
	original, err := scan(ctx, preview.Source, func(percent int) {
		progress(40+0.35*float64(percent), "正在流式回打包")
	}, func(header *tar.Header, input io.Reader) error {
		hdr, err := writableHeader(header)
		if err != nil {
			return err
		}
		cleanPath, _ := safeTarPath(hdr.Name)
		switch hdr.Typeflag {
		case tar.TypeSymlink, tar.TypeLink:
			if seenLinks[cleanPath] || seenRegular[cleanPath] || parentDirs[cleanPath] {
				return apperr.New(apperr.CodeInvalidPath, "线刷包含有与文件或目录冲突的归档链接，无法回打包。", hdr.Name)
			}
			for dir := path.Dir(cleanPath); dir != "." && dir != "/"; dir = path.Dir(dir) {
				if seenLinks[dir] {
					return apperr.New(apperr.CodeInvalidPath, "线刷包含有经由链接目录重定向的条目，无法回打包。", hdr.Name)
				}
			}
			seenLinks[cleanPath] = true
		case tar.TypeReg:
			if seenLinks[cleanPath] {
				return apperr.New(apperr.CodeInvalidPath, "线刷包含有与链接路径冲突的普通文件，无法回打包。", hdr.Name)
			}
			for dir := path.Dir(cleanPath); dir != "." && dir != "/"; dir = path.Dir(dir) {
				if seenLinks[dir] {
					return apperr.New(apperr.CodeInvalidPath, "线刷包含有经由链接目录重定向的普通文件，无法回打包。", hdr.Name)
				}
			}
			seenRegular[cleanPath] = true
			recordParents(cleanPath)
		}
		member, _ := regularMember(hdr)
		update, replace := updates[member]
		checksumBody, replaceChecksum := checksums.bodies[member]
		if replace {
			if hdr.Size != update.change.OriginalBytes {
				return changedArchive(preview.Source)
			}
			if baseline != nil {
				if err := baseline.check(ctx, member, hdr.Size, input); err != nil {
					return err
				}
			}
			hdr.Size = update.change.NewBytes
			input = &scanReader{ctx: ctx, source: update.file}
		} else if replaceChecksum {
			hdr.Size = int64(len(checksumBody))
			input = bytes.NewReader(checksumBody)
			writtenChecksums++
		}
		if err := writer.WriteHeader(hdr); err != nil {
			return apperr.Wrap(apperr.CodeUnsupportedFormat, "无法保留原线刷包条目的归档元数据。", hdr.Name, err)
		}
		hash := sha256.New()
		target := io.MultiWriter(writer, hash)
		body := &io.LimitedReader{R: input, N: hdr.Size}
		if baseline != nil && !replace && !replaceChecksum {
			// Collect the old AVB digest while copying the unchanged bytes.
			if err := baseline.check(ctx, member, hdr.Size, io.TeeReader(body, target)); err != nil {
				return err
			}
		}
		if _, err := io.Copy(target, body); err != nil {
			return err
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
				return apperr.New(apperr.CodeCorruptedInput, "替换镜像在打包期间发生变化。", hdr.Name)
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
			if lower := strings.ToLower(path.Base(hdr.Name)); hdr.Typeflag == tar.TypeReg &&
				strings.HasPrefix(lower, "flash_all") && (strings.HasSuffix(lower, ".sh") || strings.HasSuffix(lower, ".bat")) {
				result.PreservedScripts++
				result.Scripts = append(result.Scripts, cleanPath)
			}
		}
		metadata, err := headerDigest(hdr)
		if err != nil {
			return err
		}
		manifest = append(manifest, manifestMember{header: metadata, content: sum})
		return nil
	})
	if err != nil {
		return RepackResult{}, err
	}
	if original != preview.SHA256 || len(result.Changes) != len(updates) || writtenChecksums != len(checksums.bodies) {
		return RepackResult{}, changedArchive(preview.Source)
	}
	if err := writer.Close(); err != nil {
		return RepackResult{}, err
	}
	if err := gz.Close(); err != nil {
		return RepackResult{}, err
	}
	if err := file.Close(); err != nil {
		return RepackResult{}, err
	}

	hashAudit := newHashAudit(preview.Images, audit.After, filepath.Dir(output))
	sum, err := scan(ctx, output, func(percent int) {
		progress(75+0.24*float64(percent), "正在回读归档条目并核对 AVB 摘要")
	}, func(hdr *tar.Header, input io.Reader) error {
		metadata, err := headerDigest(hdr)
		if err != nil {
			return err
		}
		i := result.VerifiedMembers
		if i >= len(manifest) || metadata != manifest[i].header {
			return apperr.New(apperr.CodeCorruptedInput, "成品的归档条目或元数据与原包布局不一致。", hdr.Name)
		}
		hash := sha256.New()
		body := io.TeeReader(input, hash)
		member, _ := regularMember(hdr)
		if err := hashAudit.check(ctx, member, hdr.Size, body); err != nil {
			return err
		}
		if _, err := io.Copy(io.Discard, body); err != nil {
			return err
		}
		if hex.EncodeToString(hash.Sum(nil)) != manifest[i].content {
			return apperr.New(apperr.CodeCorruptedInput, "成品回读的条目 SHA-256 不一致。", hdr.Name)
		}
		result.VerifiedMembers++
		return nil
	})
	if err != nil {
		return RepackResult{}, err
	}
	if result.VerifiedMembers != len(manifest) {
		return RepackResult{}, apperr.New(apperr.CodeCorruptedInput, "成品归档条目数与预期不一致。", output)
	}
	info, err := os.Stat(output)
	if err != nil {
		return RepackResult{}, err
	}
	result.SHA256, result.SizeBytes = sum, info.Size()
	hashAudit.report.ArchiveSHA256 = sum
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
	slices.Sort(result.Scripts)
	complete = true
	return result, nil
}

// Match manifests scoped to a replaced image directory, including packs with
// multiple ROM roots. The archive byte check alone cannot validate their values.
func factoryChecksumList(member string, changedImageDirs map[string]bool) bool {
	dir := path.Dir(member)
	switch strings.ToLower(path.Base(member)) {
	case "md5sum.xml":
		return changedImageDirs[path.Join(dir, "images")] || changedImageDirs[dir]
	case "crclist.txt", "sparsecrclist.txt":
		return changedImageDirs[dir]
	default:
		return false
	}
}

func prepareReplacements(ctx context.Context, preview Preview, replacements []Replacement, progress func(float64, string)) (map[string]preparedReplacement, error) {
	if len(replacements) == 0 {
		return nil, apperr.New(apperr.CodeInvalidPath, "请至少选择一个替换镜像。", "")
	}
	images := make(map[string]Image, len(preview.Images))
	for _, image := range preview.Images {
		images[image.Member] = image
	}
	progress(0, "正在预检替换镜像")
	updates := make(map[string]preparedReplacement, len(replacements))
	for i, replacement := range replacements {
		image, exists := images[replacement.Member]
		_, duplicate := updates[replacement.Member]
		if !exists || duplicate {
			closePreparedReplacements(updates)
			return nil, apperr.New(apperr.CodeInvalidPath, "替换目标重复或不在预览列表中。", replacement.Member)
		}
		update, err := prepareReplacement(ctx, preview.Source, image, replacement.Source)
		if err != nil {
			closePreparedReplacements(updates)
			return nil, err
		}
		updates[image.Member] = update
		progress(15*float64(i+1)/float64(len(replacements)), "替换镜像预检")
	}
	return updates, nil
}

func closePreparedReplacements(updates map[string]preparedReplacement) {
	for _, update := range updates {
		_ = update.file.Close()
	}
}

func prepareReplacement(ctx context.Context, original string, image Image, source string) (preparedReplacement, error) {
	file, err := os.Open(source)
	if err != nil {
		return preparedReplacement{}, apperr.Wrap(apperr.CodeFileNotFound, "无法打开替换镜像。", source, err)
	}
	ready := false
	defer func() {
		if !ready {
			_ = file.Close()
		}
	}()
	info, err := file.Stat()
	if err != nil || !info.Mode().IsRegular() || info.Size() == 0 {
		return preparedReplacement{}, apperr.Wrap(apperr.CodeInvalidPath, "替换镜像须为非空文件。", source, err)
	}
	originalInfo, err := os.Stat(original)
	if err != nil {
		return preparedReplacement{}, err
	}
	if os.SameFile(info, originalInfo) {
		return preparedReplacement{}, apperr.New(apperr.CodeInvalidPath, "原线刷包不能作为替换镜像。", source)
	}
	fileHeader, isSparse, err := sparse.InspectReader(io.NewSectionReader(file, 0, info.Size()))
	if err != nil {
		return preparedReplacement{}, err
	}
	if image.FormatIssue || image.Sparse != isSparse {
		return preparedReplacement{}, apperr.New(apperr.CodePrecheckBlocked, "替换镜像须沿用原镜像的 Raw 或 Android Sparse 格式。", image.Member)
	}
	logical := info.Size()
	var logicalReader io.ReaderAt = file
	if isSparse {
		logical = fileHeader.UncompressedBytes
		if logical != image.LogicalBytes {
			return preparedReplacement{}, apperr.New(apperr.CodePrecheckBlocked, "替换的 Sparse 镜像逻辑大小与原镜像不一致。", image.Member)
		}
		indexed, err := sparse.OpenReaderAt(ctx, file, info.Size())
		if err != nil {
			return preparedReplacement{}, apperr.Wrap(apperr.CodeCorruptedInput, "替换镜像的 Android Sparse 块结构无效。", source, err)
		}
		logicalReader = indexed
	}
	if isWholeSuper(image) {
		if logical != image.LogicalBytes {
			return preparedReplacement{}, apperr.New(apperr.CodePrecheckBlocked, "替换的 super 镜像逻辑大小与原镜像不一致。", image.Member)
		}
		_, err := superimage.ProbeRegion(ctx, io.NewSectionReader(logicalReader, 0, logical))
		if err != nil {
			if ctx.Err() != nil {
				return preparedReplacement{}, ctx.Err()
			}
			failure := apperr.Wrap(apperr.CodePrecheckBlocked, "替换的 super 镜像槽位 0 未通过布局校验。", source, err)
			failure.RuleID = precheck.RuleP4
			return preparedReplacement{}, failure
		}
	}
	metadata := metadataEntry(image.Member, logicalReader, logical)
	if isVBMetaName(image.Name) {
		if metadata.Kind != "vbmeta" || metadata.Metadata == nil {
			return preparedReplacement{}, apperr.New(apperr.CodePrecheckBlocked, "替换的独立 vbmeta 元数据无法读取。", source+" "+metadata.Issue)
		}
		if metadata.Metadata.SignatureStatus == "invalid" {
			return preparedReplacement{}, apperr.New(apperr.CodePrecheckBlocked, "替换的 vbmeta 内置公钥验签失败。", source)
		}
	}
	hash := sha256.New()
	n, err := io.Copy(hash, &scanReader{ctx: ctx, source: file})
	if err != nil {
		return preparedReplacement{}, err
	}
	latest, err := file.Stat()
	if err != nil {
		return preparedReplacement{}, err
	}
	if n != info.Size() || latest.Size() != info.Size() || !latest.ModTime().Equal(info.ModTime()) {
		return preparedReplacement{}, apperr.New(apperr.CodeCorruptedInput, "替换镜像在预检期间发生变化。", source)
	}
	if _, err := file.Seek(0, io.SeekStart); err != nil {
		return preparedReplacement{}, err
	}
	ready = true
	return preparedReplacement{file: file, logical: logicalReader, metadata: metadata, change: Change{
		Member: image.Member, OriginalBytes: image.Bytes, NewBytes: n, LogicalBytes: logical, Sparse: isSparse,
		SHA256: hex.EncodeToString(hash.Sum(nil)),
	}}, nil
}

func writableHeader(hdr *tar.Header) (*tar.Header, error) {
	cleanName, safe := safeTarPath(hdr.Name)
	if !safe || (cleanName == "." && hdr.Typeflag != tar.TypeDir) {
		return nil, apperr.New(apperr.CodeInvalidPath, "线刷包含有不安全的归档路径，无法回打包。", hdr.Name)
	}
	switch hdr.Typeflag {
	case tar.TypeReg, tar.TypeRegA, tar.TypeDir:
	case tar.TypeSymlink, tar.TypeLink:
		linkTarget, safe := safeTarPath(hdr.Linkname)
		if !safe || linkTarget == "." {
			return nil, apperr.New(apperr.CodeInvalidPath, "线刷包含有无法安全保留的归档链接，无法回打包。", hdr.Name)
		}
	default:
		return nil, apperr.New(apperr.CodeUnsupportedFormat, "线刷包含有当前无法原样回写的特殊归档条目。", hdr.Name)
	}
	for key := range hdr.PAXRecords {
		if strings.HasPrefix(key, "GNU.sparse.") {
			return nil, apperr.New(apperr.CodeUnsupportedFormat, "暂不支持回写使用 GNU Sparse TAR 存储的条目。", hdr.Name)
		}
	}
	copied := *hdr
	if copied.Typeflag == tar.TypeRegA {
		copied.Typeflag = tar.TypeReg
	}
	copied.Format = tar.FormatPAX
	return &copied, nil
}

func safeTarPath(name string) (string, bool) {
	if name == "" || path.IsAbs(name) || strings.ContainsAny(name, "\\:<>\"|?*") || strings.IndexFunc(name, unicode.IsControl) != -1 {
		return "", false
	}
	for _, part := range strings.Split(name, "/") {
		if part != "" && part != "." && (!filepath.IsLocal(part) || strings.TrimRight(part, " .") != part) {
			return "", false
		}
	}
	return path.Clean(name), true
}

func headerDigest(header *tar.Header) ([32]byte, error) {
	hdr := *header
	hdr.Format = tar.FormatUnknown
	hdr.PAXRecords = nil
	for key, value := range header.PAXRecords {
		switch key {
		case "path", "linkpath", "size", "uid", "gid", "uname", "gname", "mtime", "atime", "ctime":
			// These records duplicate the decoded fields, so compare those fields directly.
		default:
			if hdr.PAXRecords == nil {
				hdr.PAXRecords = make(map[string]string)
			}
			hdr.PAXRecords[key] = value
		}
	}
	data, err := json.Marshal(&hdr)
	return sha256.Sum256(data), err
}
