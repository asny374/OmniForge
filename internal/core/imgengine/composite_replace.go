package imgengine

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"os"
	"path/filepath"

	"omniforge/internal/core/apperr"
	"omniforge/internal/core/executil"
	"omniforge/internal/core/sysinfo"
	"omniforge/internal/core/toolset"
)

type CompositeReplaceRequest struct {
	Scan            CompositeScan
	Index           int
	ReplacementPath string
	OutputPath      string
	ToolsDir        string
}

type CompositeReplaceResult struct {
	ImagePath             string           `json:"imagePath"`
	ImageBytes            int64            `json:"imageBytes"`
	Segment               CompositeSegment `json:"segment"`
	ReplacementPath       string           `json:"replacementPath"`
	ReplacementLabel      string           `json:"replacementLabel"`
	OriginalSegmentSHA256 string           `json:"originalSegmentSha256"`
	ReplacementSHA256     string           `json:"replacementSha256"`
	OutsideSegmentSHA256  string           `json:"outsideSegmentSha256"`
	OutsideSegmentBytes   int64            `json:"outsideSegmentBytes"`
	SHA256                string           `json:"sha256"`
	FilesystemWarning     string           `json:"filesystemWarning,omitempty"`
}

// ReplaceCompositeExt4 stages a complete replacement ext4, then assembles a
// new raw image and reads it back against the source and replacement hashes.
func (e *Engine) ReplaceCompositeExt4(ctx context.Context, req CompositeReplaceRequest, report func(float64, string)) (CompositeReplaceResult, error) {
	scan := req.Scan
	if req.Index < 0 || req.Index >= len(scan.Segments) {
		return CompositeReplaceResult{}, apperr.New(apperr.CodeInvalidPath, "请选择扫描结果中的一个完整 ext4 分段。", scan.SourcePath)
	}
	segment := scan.Segments[req.Index]
	if segment.Format != "ext4" || !segment.IsComplete() || segment.AvailableBytes <= 0 ||
		segment.OffsetBytes < 0 || segment.OffsetBytes > scan.SourceBytes || segment.AvailableBytes > scan.SourceBytes-segment.OffsetBytes {
		return CompositeReplaceResult{}, apperr.New(apperr.CodeUnsupportedFormat, "当前只支持回写完整的 ext4 分段。", scan.SourcePath)
	}
	if report == nil {
		report = func(float64, string) {}
	}
	source, sourceBytes, err := openCompositeSource(scan.SourcePath)
	if err != nil {
		return CompositeReplaceResult{}, err
	}
	defer source.Close()
	if sourceBytes != scan.SourceBytes {
		return CompositeReplaceResult{}, changedCompositeSource(scan.SourcePath)
	}
	result, err := e.replaceCompositeExt4(ctx, source, segment, req, report)
	if err != nil && ctx.Err() == nil {
		if apperr.AsError(err).Code == apperr.CodeInternalError {
			err = apperr.Wrap(apperr.CodeImageRepackFailed, "分段回写失败。", req.OutputPath, err)
		}
	}
	return result, err
}

func (e *Engine) replaceCompositeExt4(ctx context.Context, source *os.File, segment CompositeSegment, req CompositeReplaceRequest, report func(float64, string)) (CompositeReplaceResult, error) {
	outputDir := filepath.Dir(req.OutputPath)
	space, err := sysinfo.QueryDiskSpace(outputDir)
	if err != nil {
		return CompositeReplaceResult{}, err
	}
	if need := uint64(req.Scan.SourceBytes) + uint64(segment.AvailableBytes); need > space.FreeBytes {
		return CompositeReplaceResult{}, apperr.New(apperr.CodeImageRepackFailed, "工程磁盘空间不足，无法暂存原图副本及替换段。", fmt.Sprintf("need=%d available=%d", need, space.FreeBytes))
	}
	scratch, err := os.MkdirTemp(outputDir, ".replace-ext4-")
	if err != nil {
		return CompositeReplaceResult{}, err
	}
	defer os.RemoveAll(scratch)
	report(5, "正在检查替换段的长度和文件系统")
	const stagedName = "replacement.img"
	replacementPath := filepath.Join(scratch, stagedName)
	replacementSHA, err := stageCompositeReplacement(ctx, req.ReplacementPath, replacementPath, segment.AvailableBytes)
	if err != nil {
		return CompositeReplaceResult{}, err
	}
	replacement, err := os.Open(replacementPath)
	if err != nil {
		return CompositeReplaceResult{}, err
	}
	defer replacement.Close()
	var superblock [1024]byte
	if _, err := replacement.ReadAt(superblock[:], superblockOff); err != nil {
		return CompositeReplaceResult{}, invalidCompositeReplacement(req.ReplacementPath)
	}
	description, ok := probeExt4Region(replacement, superblock[:], 0, segment.AvailableBytes)
	if !ok || description.ExpectedBytes != segment.AvailableBytes {
		return CompositeReplaceResult{}, invalidCompositeReplacement(req.ReplacementPath)
	}
	tools, err := e.tools.EnsureExt4Tools(req.ToolsDir)
	if err != nil {
		return CompositeReplaceResult{}, err
	}
	check := executil.Request{BinaryPath: tools.E2fsprogsExe, WorkDir: scratch, Env: toolset.DefaultEnv(),
		Args: []string{"--unpin-program=e2fsck", "-f", "-n", stagedName}, OutputLimit: 65536}
	report(20, "正在只读检查替换段的 ext4 结构")
	warning, err := e.checkLayoutFilesystem(ctx, check)
	if err != nil {
		return CompositeReplaceResult{}, err
	}
	var baselineDigest string
	if warning != "" {
		report(23, "正在确认原段是否已有相同的 inode 位图告警")
		const originalName = "original-segment.img"
		original := filepath.Join(scratch, originalName)
		section := io.NewSectionReader(source, segment.OffsetBytes, segment.AvailableBytes)
		baselineDigest, err = copyCompositeSegment(ctx, section, segment.AvailableBytes, original)
		if err != nil {
			return CompositeReplaceResult{}, err
		}
		check.Args[3] = originalName
		originalWarning, checkErr := e.checkLayoutFilesystem(ctx, check)
		if checkErr != nil || originalWarning != warning {
			return CompositeReplaceResult{}, apperr.Wrap(apperr.CodeImageRepackFailed, "替换段的 inode 位图告警与原段的检查结果不一致。", req.Scan.SourcePath, checkErr)
		}
		if err := os.Remove(original); err != nil {
			return CompositeReplaceResult{}, err
		}
	}
	result := CompositeReplaceResult{ImagePath: req.OutputPath, ImageBytes: req.Scan.SourceBytes, Segment: segment,
		ReplacementPath: req.ReplacementPath, ReplacementLabel: description.Label, ReplacementSHA256: replacementSHA,
		OutsideSegmentBytes: req.Scan.SourceBytes - segment.AvailableBytes, FilesystemWarning: warning}
	output, err := os.OpenFile(req.OutputPath, os.O_CREATE|os.O_EXCL|os.O_RDWR, 0644)
	if err != nil {
		return CompositeReplaceResult{}, err
	}
	verified := false
	defer func() {
		_ = output.Close()
		if !verified {
			_ = os.Remove(req.OutputPath)
		}
	}()
	span := imageRange{segment.OffsetBytes, segment.OffsetBytes + segment.AvailableBytes}
	report(28, "正在生成原镜像副本并回写选定分段")
	sourceHash, originalHash, outsideHash := sha256.New(), sha256.New(), sha256.New()
	last := 28
	err = visitImageRanges(ctx, source, result.ImageBytes, func(chunk []byte, pos int64) error {
		_, _ = sourceHash.Write(chunk)
		from, to := compositeSpanInChunk(span, pos, len(chunk))
		_, _ = outsideHash.Write(chunk[:from])
		_, _ = outsideHash.Write(chunk[to:])
		if from < to {
			_, _ = originalHash.Write(chunk[from:to])
			if _, err := replacement.ReadAt(chunk[from:to], pos+int64(from)-span.start); err != nil {
				return err
			}
		}
		if _, err := output.Write(chunk); err != nil {
			return err
		}
		next := 28 + int(42*float64(pos+int64(len(chunk)))/float64(result.ImageBytes))
		if next > last {
			last = next
			report(float64(next), "正在生成原镜像副本并回写选定分段")
		}
		return nil
	})
	if err != nil {
		return CompositeReplaceResult{}, err
	}
	if err := checkCompositeSize(source, result.ImageBytes); err != nil {
		return CompositeReplaceResult{}, err
	}
	result.OriginalSegmentSHA256 = hex.EncodeToString(originalHash.Sum(nil))
	if hex.EncodeToString(sourceHash.Sum(nil)) != req.Scan.SourceSHA256 || (baselineDigest != "" && baselineDigest != result.OriginalSegmentSHA256) {
		return CompositeReplaceResult{}, changedCompositeSource(req.Scan.SourcePath)
	}
	result.OutsideSegmentSHA256 = hex.EncodeToString(outsideHash.Sum(nil))
	if err := verifyCompositeReplacement(ctx, output, span, &result, report); err != nil {
		return CompositeReplaceResult{}, err
	}
	if err := output.Close(); err != nil {
		return CompositeReplaceResult{}, err
	}
	if err := ctx.Err(); err != nil {
		return CompositeReplaceResult{}, err
	}
	verified = true
	return result, nil
}

func invalidCompositeReplacement(path string) error {
	return apperr.New(apperr.CodeUnsupportedFormat, "替换文件必须是大小与所选分段完全一致的 Raw ext4 镜像。", path)
}

func stageCompositeReplacement(ctx context.Context, path, stage string, expected int64) (string, error) {
	file, size, err := openCompositeSource(path)
	if err != nil {
		return "", err
	}
	defer file.Close()
	if size != expected {
		return "", invalidCompositeReplacement(path)
	}
	digest, err := copyCompositeSegment(ctx, file, size, stage)
	if err != nil {
		return "", err
	}
	return digest, checkCompositeSize(file, size)
}

func copyCompositeSegment(ctx context.Context, source io.ReaderAt, size int64, path string) (string, error) {
	file, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return "", err
	}
	h := sha256.New()
	writer := io.MultiWriter(file, h)
	err = visitImageRanges(ctx, source, size, func(data []byte, _ int64) error {
		_, err := writer.Write(data)
		return err
	})
	closeErr := file.Close()
	if err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), closeErr
}

func compositeSpanInChunk(span imageRange, pos int64, length int) (from, to int) {
	end := int64(length)
	return int(max(0, min(end, span.start-pos))), int(max(0, min(end, span.end-pos)))
}

func verifyCompositeReplacement(ctx context.Context, file *os.File, span imageRange, result *CompositeReplaceResult, report func(float64, string)) error {
	if info, err := file.Stat(); err != nil || info.Size() != result.ImageBytes {
		return apperr.Wrap(apperr.CodeImageRepackFailed, "成品镜像长度与原镜像不一致。", file.Name(), err)
	}
	const stage = "正在回读整图并核对分段内外的 SHA-256"
	report(72, stage)
	last := 72
	whole, inside, outside := sha256.New(), sha256.New(), sha256.New()
	err := visitImageRanges(ctx, file, result.ImageBytes, func(chunk []byte, pos int64) error {
		_, _ = whole.Write(chunk)
		from, to := compositeSpanInChunk(span, pos, len(chunk))
		_, _ = inside.Write(chunk[from:to])
		_, _ = outside.Write(chunk[:from])
		_, _ = outside.Write(chunk[to:])
		next := 72 + int(26*float64(pos+int64(len(chunk)))/float64(result.ImageBytes))
		if next > last {
			last = next
			report(float64(next), stage)
		}
		return nil
	})
	if err != nil {
		return err
	}
	if hex.EncodeToString(inside.Sum(nil)) != result.ReplacementSHA256 || hex.EncodeToString(outside.Sum(nil)) != result.OutsideSegmentSHA256 {
		return apperr.New(apperr.CodeImageRepackFailed, "成品未通过分段内外的 SHA-256 对账。", file.Name())
	}
	result.SHA256 = hex.EncodeToString(whole.Sum(nil))
	return nil
}
