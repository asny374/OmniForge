package app

import (
	"context"
	"fmt"
	"path/filepath"
	"slices"
	"strings"

	"omniforge/internal/core/apperr"
	"omniforge/internal/core/avb"
	"omniforge/internal/core/fastboot"
	"omniforge/internal/core/taskqueue"
)

// SignFastbootHashRepair updates the parent vbmeta partition hash/hashtree descriptor
// directly from a fastboot preview and replacement list.
func (s *Service) SignFastbootHashRepair(previewID string, replacements []fastboot.Replacement, member, vbmetaMember, keyPath, keySHA256, outputRoot string) Response[string] {
	return s.signFastbootAVB(previewID, replacements, member, vbmetaMember, "", "", keyPath, keySHA256, outputRoot)
}

// SignFastbootChainRepair updates a chained vbmeta public key directly from a fastboot
// preview, replacement list, and child public key anchor file.
func (s *Service) SignFastbootChainRepair(previewID string, replacements []fastboot.Replacement, member, vbmetaMember, keyPath, keySHA256, outputRoot, anchorPath string) Response[string] {
	if strings.TrimSpace(anchorPath) == "" {
		return errResp[string](s.logger, "avb", apperr.New(apperr.CodeInvalidPath, "请选择可信子公钥。", ""))
	}
	anchor, err := avb.ReadTrustAnchor(anchorPath)
	if err != nil {
		return errResp[string](s.logger, "avb", err)
	}
	return s.signFastbootAVB(previewID, replacements, member, vbmetaMember, "chain", anchor.SHA256, keyPath, keySHA256, outputRoot)
}

// SignFastbootFlagsRepair re-signs a top-level vbmeta image from a fastboot preview with
// explicit AVB header flags (1=hashtree disabled, 2=verification disabled, 3=both disabled).
func (s *Service) SignFastbootFlagsRepair(previewID string, replacements []fastboot.Replacement, vbmetaMember string, flags uint32, keyPath, keySHA256, outputRoot string) Response[string] {
	s.workspaceMu.RLock()
	defer s.workspaceMu.RUnlock()
	if flags < avb.FlagHashtreeDisabled || flags > avb.FlagDisableAll {
		return errResp[string](s.logger, "avb", apperr.New(apperr.CodeAVBDescriptorFailed,
			"AVB --flags 仅支持 1（禁用 hashtree）、2（禁用 verification）或 3（同时禁用）。", fmt.Sprintf("flags=%d", flags)))
	}
	previewTask, _ := s.queue.Get(previewID)
	preview, ok := previewTask.ResultData.(fastboot.Preview)
	if !ok || previewTask.Status != taskqueue.StatusSucceeded {
		return errResp[string](s.logger, "avb", apperr.New(apperr.CodeInvalidPath, "请先预览线刷包。", previewID))
	}
	if strings.TrimSpace(keyPath) == "" || strings.TrimSpace(keySHA256) == "" {
		return errResp[string](s.logger, "avb", apperr.New(apperr.CodeInvalidPath, "请选择用于重签 --flags vbmeta 的 RSA 私钥。", previewID))
	}
	selections := slices.Clone(replacements)
	if strings.TrimSpace(outputRoot) == "" {
		outputRoot = s.settingsMgr.Get().Paths.ProjectsDir
	}
	title := fmt.Sprintf("AVB --flags %d", flags)
	id, err := s.queue.Submit("fastboot_avb_sign", title+" · "+filepath.Base(preview.Source), func(ctx context.Context, rep taskqueue.Reporter) (any, error) {
		plan, err := fastboot.ResolveFlagsRepair(ctx, preview, selections, vbmetaMember, keySHA256)
		if err != nil {
			return nil, err
		}
		export := avbSignExport{SourcePath: preview.Source, PreviewID: previewID, VBMeta: plan.VBMeta}
		if plan.Template != "" {
			export.SourcePath = plan.Template
		}
		return s.runAVBSigning(ctx, outputRoot, title, "vbmeta.img", "fastboot-avb-flags-report.json", export, func(output string) (avb.SignResult, error) {
			return fastboot.SignFlagsRepair(ctx, preview, plan, flags, keyPath, keySHA256, output, rep.Report)
		})
	})
	if err != nil {
		return errResp[string](s.logger, "avb", err)
	}
	return okResp(id)
}

func (s *Service) signFastbootAVB(previewID string, replacements []fastboot.Replacement, member, vbmetaMember, kind, childSHA, keyPath, keySHA256, outputRoot string) Response[string] {
	s.workspaceMu.RLock()
	defer s.workspaceMu.RUnlock()
	previewTask, _ := s.queue.Get(previewID)
	preview, ok := previewTask.ResultData.(fastboot.Preview)
	if !ok || previewTask.Status != taskqueue.StatusSucceeded {
		return errResp[string](s.logger, "avb", apperr.New(apperr.CodeInvalidPath, "请先预览线刷包。", previewID))
	}
	if len(replacements) == 0 {
		return errResp[string](s.logger, "avb", apperr.New(apperr.CodeInvalidPath, "请提供待重签的替换镜像列表。", previewID))
	}
	if strings.TrimSpace(keyPath) == "" || strings.TrimSpace(keySHA256) == "" {
		return errResp[string](s.logger, "avb", apperr.New(apperr.CodeAVBDescriptorFailed, "请选择用于重签目标 vbmeta 的 RSA 私钥。", vbmetaMember))
	}
	selections := slices.Clone(replacements)
	if strings.TrimSpace(outputRoot) == "" {
		outputRoot = s.settingsMgr.Get().Paths.ProjectsDir
	}
	title := "AVB 摘要同步"
	if kind == "chain" {
		title = "AVB 链公钥同步"
	}
	id, err := s.queue.Submit("fastboot_avb_sign", title+" · "+filepath.Base(member), func(ctx context.Context, rep taskqueue.Reporter) (any, error) {
		plan, err := fastboot.ResolveHashRepair(ctx, preview, selections, member, vbmetaMember, kind, childSHA, keySHA256)
		if err != nil {
			return nil, err
		}
		export := avbSignExport{
			SourcePath:  preview.Source,
			PayloadPath: plan.Payload,
			PreviewID:   previewID,
			VBMeta:      plan.VBMeta,
		}
		if plan.Template != "" {
			export.SourcePath = plan.Template
		}
		return s.runAVBSigning(ctx, outputRoot, title, "vbmeta.img", "fastboot-avb-sign-report.json", export, func(output string) (avb.SignResult, error) {
			return fastboot.SignHashRepair(ctx, preview, plan, keyPath, output, rep.Report)
		})
	})
	if err != nil {
		return errResp[string](s.logger, "avb", err)
	}
	return okResp(id)
}
