package avb

import (
	"context"
	"io"
	"os"
	"path/filepath"

	"omniforge/internal/core/apperr"
	"omniforge/internal/core/sparse"
)

func footerReader(ctx context.Context, src io.ReaderAt, size int64) (*io.SectionReader, bool, error) {
	decoded, err := sparse.OpenReaderAt(ctx, src, size)
	if err != nil {
		return nil, false, err
	}
	if decoded != nil {
		return io.NewSectionReader(decoded, 0, decoded.Size()), true, nil
	}
	return io.NewSectionReader(src, 0, size), false, nil
}

// SignSparseFooter signs the logical partition first, then independently verifies
// the encoded file and compares its expanded bytes with the verified Raw image.
func SignSparseFooter(ctx context.Context, template, payload, key, fingerprint, output string, progress func(float64, string)) (SignResult, error) {
	if progress == nil {
		progress = func(float64, string) {}
	}
	stage, err := os.MkdirTemp(filepath.Dir(output), ".avb-sparse-")
	if err != nil {
		return SignResult{}, err
	}
	defer os.Remove(stage)
	raw := filepath.Join(stage, "partition.raw")
	result, err := SignHashFooter(ctx, template, payload, key, fingerprint, raw, func(p float64, msg string) { progress(p*0.65, msg) })
	if err != nil {
		return SignResult{}, err
	}
	defer os.Remove(raw)
	if err := sparse.SparseWithExplicitZeros(ctx, raw, output, func(n, total int64) {
		progress(65+17*float64(n)/float64(total), "正在编码 Sparse 镜像并保留零填充块")
	}); err != nil {
		return SignResult{}, err
	}
	complete := false
	defer func() {
		if !complete {
			_ = os.Remove(output)
		}
	}()
	verified, err := readHashFooter(ctx, output, func(r float64) { progress(82+16*r, "正在展开核对 Sparse 签名、分区内容及整图指纹") })
	if err != nil || !verified.sparse || verified.bytes != result.ImageBytes || verified.logicalSHA != result.ImageSHA256 || verified.info.SignatureStatus != "valid" || verified.info.PublicKeySHA256 != result.Key.SHA256 {
		return SignResult{}, apperr.Wrap(apperr.CodeAVBSignFailed, "Sparse 展开后未通过整图与签名校验。", output, err)
	}
	if err := ctx.Err(); err != nil {
		return SignResult{}, err
	}
	result.ImageSHA256 = verified.sha256
	result.ImageBytes = verified.fileBytes
	result.Footer.Sparse = true
	complete = true
	return result, nil
}
