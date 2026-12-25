package fastboot

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"omniforge/internal/core/apperr"
	"omniforge/internal/core/avb"
)

type HashRepair struct {
	ChildSHA    string `json:"childSha256,omitempty"`
	OldChildSHA string `json:"oldChildSha256,omitempty"`
	Kind        string `json:"kind"`
	Member      string `json:"member"`
	VBMeta      string `json:"vbmeta"`
	Partition   string `json:"partition"`
	KeySHA256   string `json:"keySha256"`
	Payload     string `json:"payload"`
	PayloadSHA  string `json:"payloadSha256"`
	Template    string `json:"template,omitempty"`
	TemplateSHA string `json:"templateSha256,omitempty"`
}

type FlagsRepair struct {
	VBMeta           string   `json:"vbmeta"`
	KeySHA256        string   `json:"keySha256"`
	CurrentFlags     uint32   `json:"currentFlags"`
	RecommendedFlags uint32   `json:"recommendedFlags"`
	AffectedMembers  []string `json:"affectedMembers"`
	Template         string   `json:"template,omitempty"`
	TemplateSHA      string   `json:"templateSha256,omitempty"`
}

// ResolveHashRepair builds a direct hash/hashtree/chain AVB signing plan from a fastboot preview
// and proposed replacements without requiring any prior validation report.
func ResolveHashRepair(ctx context.Context, preview Preview, replacements []Replacement, member, vbmetaMember, kind, childSHA, keySHA256 string) (HashRepair, error) {
	updates, err := prepareReplacements(ctx, preview, replacements, nil)
	if err != nil {
		return HashRepair{}, err
	}
	defer closePreparedReplacements(updates)

	paths := make(map[string]string, len(replacements))
	for _, r := range replacements {
		paths[r.Member] = r.Source
	}

	var matchedRef *AVBReference
	for i := range preview.AVB.References {
		ref := &preview.AVB.References[i]
		if member != "" && ref.Member != member {
			continue
		}
		if vbmetaMember != "" && ref.VBMetaMember != vbmetaMember {
			continue
		}
		if kind != "" && ref.Kind != kind {
			continue
		}
		if _, replaced := updates[ref.Member]; !replaced {
			continue
		}
		matchedRef = ref
		break
	}
	if matchedRef == nil {
		return HashRepair{}, apperr.New(apperr.CodeInvalidPath, "在当前线刷包和替换列表中未找到匹配的 AVB 分区引用。", member)
	}

	plan := HashRepair{
		Kind:       matchedRef.Kind,
		ChildSHA:   strings.TrimSpace(childSHA),
		Member:     matchedRef.Member,
		VBMeta:     matchedRef.VBMetaMember,
		Partition:  matchedRef.partition,
		KeySHA256:  strings.TrimSpace(keySHA256),
		Payload:    paths[matchedRef.Member],
		PayloadSHA: updates[matchedRef.Member].change.SHA256,
	}
	if tpl, ok := updates[matchedRef.VBMetaMember]; ok {
		plan.Template = paths[matchedRef.VBMetaMember]
		plan.TemplateSHA = tpl.change.SHA256
	}
	if plan.Kind == "chain" && plan.ChildSHA == "" {
		if m := updates[matchedRef.Member].metadata.Metadata; m != nil {
			plan.ChildSHA = m.PublicKeySHA256
		}
	}
	return plan, nil
}

// ResolveFlagsRepair locates the top-level vbmeta template for standalone --flags re-signing directly
// from a fastboot preview and optional replacements.
func ResolveFlagsRepair(ctx context.Context, preview Preview, replacements []Replacement, vbmetaMember, keySHA256 string) (FlagsRepair, error) {
	var updates map[string]preparedReplacement
	paths := make(map[string]string, len(replacements))
	if len(replacements) > 0 {
		var err error
		updates, err = prepareReplacements(ctx, preview, replacements, nil)
		if err != nil {
			return FlagsRepair{}, err
		}
		defer closePreparedReplacements(updates)
		for _, r := range replacements {
			paths[r.Member] = r.Source
		}
	}

	target := strings.TrimSpace(vbmetaMember)
	if target == "" {
		for _, entry := range preview.AVB.VBMeta {
			if entry.Kind == "vbmeta" && isRootVBMeta(entry.Member) {
				target = entry.Member
				break
			}
		}
	}
	if target == "" {
		return FlagsRepair{}, apperr.New(apperr.CodeInvalidPath, "线刷包中未找到可重签的顶层 vbmeta 镜像。", "")
	}

	plan := FlagsRepair{
		VBMeta:    target,
		KeySHA256: strings.TrimSpace(keySHA256),
	}
	if tpl, ok := updates[target]; ok {
		plan.Template = paths[target]
		plan.TemplateSHA = tpl.change.SHA256
	}
	return plan, nil
}

// SignHashRepair updates a vbmeta partition hash, hashtree descriptor, or chained public key
// using the selected RSA private key.
func SignHashRepair(ctx context.Context, preview Preview, plan HashRepair, keyPath, output string, report func(float64, string)) (avb.SignResult, error) {
	if report == nil {
		report = func(float64, string) {}
	}
	if plan.KeySHA256 == "" || plan.PayloadSHA == "" || plan.Partition == "" {
		return avb.SignResult{}, apperr.New(apperr.CodeInvalidPath, "AVB 重签参数不完整，请提供目标分区、替换镜像及私钥指纹。", plan.Member)
	}
	scratch, err := os.MkdirTemp(filepath.Dir(output), ".avb-sign-")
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
// 3=both disabled) to the selected top-level vbmeta template without modifying any fstab.
func SignFlagsRepair(ctx context.Context, preview Preview, plan FlagsRepair, flags uint32, keyPath, keySHA256, output string, report func(float64, string)) (avb.SignResult, error) {
	if report == nil {
		report = func(float64, string) {}
	}
	if flags < avb.FlagHashtreeDisabled || flags > avb.FlagDisableAll {
		return avb.SignResult{}, apperr.New(apperr.CodeAVBDescriptorFailed,
			"AVB --flags 仅支持 1（禁用 hashtree）、2（禁用 verification）或 3（同时禁用）。", plan.VBMeta)
	}
	if plan.VBMeta == "" || keyPath == "" || keySHA256 == "" {
		return avb.SignResult{}, apperr.New(apperr.CodeInvalidPath, "缺少目标 vbmeta 或签名私钥。", plan.VBMeta)
	}
	scratch, err := os.MkdirTemp(filepath.Dir(output), ".avb-flags-")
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
			return "", apperr.New(apperr.CodeInvalidPath, "原包中找不到指定的 vbmeta 模板。", vbmetaMember)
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
		return apperr.New(apperr.CodeCorruptedInput, "签名输入文件在读取期间发生变化。", source)
	}
	return nil
}
