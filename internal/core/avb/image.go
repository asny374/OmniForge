package avb

import (
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"omniforge/internal/core/sparse"
)

const footerSize = 64

type Footer struct {
	OriginalBytes uint64 `json:"originalBytes"`
	VBMetaOffset  uint64 `json:"vbmetaOffset"`
	VBMetaBytes   uint64 `json:"vbmetaBytes"`
}

type ImageInspection struct {
	Path         string              `json:"path"`
	Kind         string              `json:"kind"`
	Bytes        int64               `json:"bytes"`
	LogicalBytes int64               `json:"logicalBytes"`
	Sparse       bool                `json:"sparse"`
	Footer       *Footer             `json:"footer,omitempty"`
	Metadata     *Metadata           `json:"metadata,omitempty"`
	Checks       []ImageContentCheck `json:"checks,omitempty"`
}

type ImageContentCheck struct {
	Partition string `json:"partition"`
	Kind      string `json:"kind"`
	HashResult
}

// InspectImage reads standalone vbmeta or the footer at the logical end of a
// Raw or Android Sparse image. It never writes an expanded image.
func InspectImage(ctx context.Context, source string) (ImageInspection, error) {
	abs, err := filepath.Abs(source)
	if err != nil {
		return ImageInspection{}, err
	}
	file, err := os.Open(abs)
	if err != nil {
		return ImageInspection{}, err
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil {
		return ImageInspection{}, err
	}
	if !info.Mode().IsRegular() {
		return ImageInspection{}, fmt.Errorf("请选择普通镜像文件")
	}
	reader, err := sparse.OpenReaderAt(ctx, file, info.Size())
	if err != nil {
		return ImageInspection{}, err
	}
	var logical io.ReaderAt = file
	logicalBytes := info.Size()
	if reader != nil {
		logical = reader
		logicalBytes = reader.Size()
	}
	report, err := ReadImageMetadata(logical, logicalBytes)
	if err != nil {
		return ImageInspection{}, err
	}
	report.Path, report.Bytes, report.LogicalBytes, report.Sparse = abs, info.Size(), logicalBytes, reader != nil
	if report.Footer != nil {
		report.Checks, err = inspectEmbeddedContent(ctx, logical, int64(report.Footer.VBMetaOffset), abs, report.Metadata.Descriptors)
		if err != nil {
			return ImageInspection{}, err
		}
	}
	return report, nil
}

// ReadImageMetadata locates and validates AVB metadata in a logical image.
// A recognized kind is retained on parse errors so callers can report unreadable nodes.
func ReadImageMetadata(logical io.ReaderAt, size int64) (ImageInspection, error) {
	report := ImageInspection{Kind: "none"}
	if size >= 4 {
		var magic [4]byte
		if _, err := logical.ReadAt(magic[:], 0); err != nil {
			return ImageInspection{}, err
		}
		if string(magic[:]) == "AVB0" {
			report.Kind = "vbmeta"
			meta, err := ReadVBMeta(io.NewSectionReader(logical, 0, size))
			if err != nil {
				return report, err
			}
			report.Metadata = &meta
			return report, nil
		}
	}
	if size < footerSize {
		return report, nil
	}
	var tail [footerSize]byte
	footerOffset := size - footerSize
	if _, err := logical.ReadAt(tail[:], footerOffset); err != nil {
		return ImageInspection{}, err
	}
	if string(tail[:4]) != "AVBf" {
		return report, nil
	}
	report.Kind = "footer"
	footer := Footer{OriginalBytes: u64(tail[12:]), VBMetaOffset: u64(tail[20:]), VBMetaBytes: u64(tail[28:])}
	if u32(tail[4:]) != 1 || footer.VBMetaBytes < headerSize || footer.VBMetaBytes > maxImageSize ||
		footer.OriginalBytes > footer.VBMetaOffset || footer.VBMetaOffset > uint64(footerOffset) ||
		footer.VBMetaBytes > uint64(footerOffset)-footer.VBMetaOffset {
		return report, fmt.Errorf("AVB 尾部的版本、偏移或长度无效")
	}
	meta, err := ReadVBMeta(io.NewSectionReader(logical, int64(footer.VBMetaOffset), int64(footer.VBMetaBytes)))
	if err != nil {
		return report, err
	}
	report.Footer, report.Metadata = &footer, &meta
	return report, nil
}

func inspectEmbeddedContent(ctx context.Context, logical io.ReaderAt, bytes int64, source string, descriptors []Descriptor) ([]ImageContentCheck, error) {
	var candidates []Descriptor
	for _, desc := range descriptors {
		if desc.Hash != nil || desc.Hashtree != nil {
			candidates = append(candidates, desc)
		}
	}
	name := strings.ToLower(filepath.Base(source))
	name = strings.TrimSuffix(name, filepath.Ext(name))
	checks := make([]ImageContentCheck, 0, len(candidates))
	for _, desc := range candidates {
		check := ImageContentCheck{Partition: desc.Partition, Kind: desc.Kind}
		partition := strings.ToLower(desc.Partition)
		matches := name == partition || desc.UsesAB && (name == partition+"_a" || name == partition+"_b")
		switch {
		case !matches && len(candidates) > 1:
			check.HashResult = HashResult{Status: "unchecked", Reason: "文件名与该分区描述符无法关联"}
		case desc.Hashtree != nil:
			result, err := CheckHashtree(ctx, logical, bytes, *desc.Hashtree)
			if err != nil {
				return nil, err
			}
			check.HashResult = result
		default:
			results, err := CheckHashes(ctx, io.NewSectionReader(logical, 0, bytes), bytes, []HashDescriptor{*desc.Hash})
			if err != nil {
				return nil, err
			}
			check.HashResult = results[0]
		}
		checks = append(checks, check)
	}
	return checks, nil
}
