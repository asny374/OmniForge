package fastboot

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"io"
	"os"
	"path/filepath"
	"slices"

	"omniforge/internal/core/apperr"
	"omniforge/internal/core/avb"
)

// SignHashRepair pins both inputs to those evaluated by P1 and uses the
// same public key as the selected trusted vbmeta template.
func SignHashRepair(ctx context.Context, preview Preview, plan HashRepair, keyPath, output string, report func(float64, string)) (avb.SignResult, error) {
	if report == nil {
		report = func(float64, string) {}
	}
	if plan.KeySHA256 == "" || plan.PayloadSHA == "" || plan.Partition == "" {
		return avb.SignResult{}, apperr.New(apperr.CodeInvalidPath, "签名建议缺少输入指纹，请重新运行 P1 预检。", plan.Member)
	}
	scratch, err := os.MkdirTemp(filepath.Dir(output), ".p1-sign-")
	if err != nil {
		return avb.SignResult{}, err
	}
	defer os.RemoveAll(scratch)
	template, err := stageVBMetaTemplate(ctx, preview, plan.VBMeta, plan.Template, plan.TemplateSHA, scratch, report)
	if err != nil {
		return avb.SignResult{}, err
	}
	const stage = "正在暂存并核对替换分区的指纹"
	report(18, stage)
	payload := filepath.Join(scratch, "payload.img")
	if err := stagePinnedImage(ctx, plan.Payload, plan.PayloadSHA, payload, func(percent int) {
		report(18+0.12*float64(percent), stage)
	}); err != nil {
		return avb.SignResult{}, err
	}
	progress := func(percent float64, message string) { report(30+0.69*percent, message) }
	if plan.Kind == "chain" {
		return avb.SignWithChainKey(ctx, template, plan.Partition, payload, plan.ChildSHA, keyPath, plan.KeySHA256, output, progress)
	}
	return avb.SignWithPartitionHash(ctx, template, plan.Partition, payload, keyPath, plan.KeySHA256, output, progress)
}

// SignFlagsRepair applies AVB header flags (1=hashtree disabled, 2=verification disabled,
// 3=both disabled) to the pinned top-level vbmeta template without modifying any fstab.
func SignFlagsRepair(ctx context.Context, preview Preview, plan FlagsRepair, flags uint32, keyPath, keySHA256, output string, report func(float64, string)) (avb.SignResult, error) {
	if report == nil {
		report = func(float64, string) {}
	}
	if flags < avb.FlagHashtreeDisabled || flags > avb.FlagDisableAll {
		return avb.SignResult{}, apperr.New(apperr.CodeAVBDescriptorFailed,
			"P1 的 --flags 方案仅支持 1（禁用 hashtree）、2（禁用 verification）或 3（同时禁用）。", plan.VBMeta)
	}
	if plan.VBMeta == "" || keyPath == "" || keySHA256 == "" {
		return avb.SignResult{}, apperr.New(apperr.CodeInvalidPath, "缺少目标 vbmeta 或签名私钥。", plan.VBMeta)
	}
	scratch, err := os.MkdirTemp(filepath.Dir(output), ".p1-flags-")
	if err != nil {
		return avb.SignResult{}, err
	}
	defer os.RemoveAll(scratch)
	template, err := stageVBMetaTemplate(ctx, preview, plan.VBMeta, plan.Template, plan.TemplateSHA, scratch, report)
	if err != nil {
		return avb.SignResult{}, err
	}
	progress := func(percent float64, message string) { report(20+0.79*percent, message) }
	return avb.SignStandaloneWithFlags(ctx, template, keyPath, keySHA256, flags, output, progress)
}

func stageVBMetaTemplate(ctx context.Context, preview Preview, vbmetaMember, templatePath, templateSHA, scratch string, report func(float64, string)) (string, error) {
	report(3, "正在核对原包和签名模板")
	sourceProgress := func(percent int) { report(3+0.14*float64(percent), "正在核对原包和签名模板") }
	template := filepath.Join(scratch, "vbmeta.img")
	if templatePath == "" {
		idx := slices.IndexFunc(preview.Images, func(image Image) bool { return image.Member == vbmetaMember })
		if idx < 0 {
			return "", apperr.New(apperr.CodeInvalidPath, "原包中找不到预检选中的 vbmeta 模板。", vbmetaMember)
		}
		file, err := os.OpenFile(template, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
		if err != nil {
			return "", err
		}
		err = Extract(ctx, preview, preview.Images[idx], file, sourceProgress)
		closeErr := file.Close()
		if err != nil {
			return "", err
		}
		if closeErr != nil {
			return "", closeErr
		}
		return template, nil
	}
	original, err := os.Open(preview.Source)
	if err != nil {
		return "", err
	}
	info, err := original.Stat()
	if err != nil || !info.Mode().IsRegular() {
		_ = original.Close()
		return "", apperr.Wrap(apperr.CodeInvalidPath, "无法读取预览时使用的原线刷包。", preview.Source, err)
	}
	hash := sha256.New()
	_, err = io.Copy(hash, &scanReader{ctx: ctx, source: original, total: info.Size(), progress: sourceProgress})
	_ = original.Close()
	if err != nil {
		return "", err
	}
	if hex.EncodeToString(hash.Sum(nil)) != preview.SHA256 {
		return "", changedArchive(preview.Source)
	}
	if err := stagePinnedImage(ctx, templatePath, templateSHA, template, nil); err != nil {
		return "", err
	}
	return template, nil
}

func stagePinnedImage(ctx context.Context, source, fingerprint, output string, progress func(int)) error {
	input, err := os.Open(source)
	if err != nil {
		return err
	}
	defer input.Close()
	info, err := input.Stat()
	if err != nil || !info.Mode().IsRegular() || info.Size() <= 0 {
		return apperr.Wrap(apperr.CodeInvalidPath, "请选择有效的镜像文件。", source, err)
	}
	dest, err := os.OpenFile(output, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return err
	}
	h := sha256.New()
	_, copyErr := io.Copy(io.MultiWriter(dest, h), &scanReader{ctx: ctx, source: input, total: info.Size(), progress: progress})
	closeErr := dest.Close()
	if copyErr != nil {
		return copyErr
	}
	if closeErr != nil {
		return closeErr
	}
	if hex.EncodeToString(h.Sum(nil)) != fingerprint {
		return apperr.New(apperr.CodeCorruptedInput, "签名输入与预检时的指纹不一致，请重新运行 P1 预检。", source)
	}
	return nil
}
