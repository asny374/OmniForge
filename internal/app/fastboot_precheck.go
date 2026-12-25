package app

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"omniforge/internal/core/apperr"
	"omniforge/internal/core/avb"
	"omniforge/internal/core/fastboot"
	"omniforge/internal/core/taskqueue"
)

type fastbootPrecheckExport struct {
	fastboot.ReplacementPrecheck
	PreviewID    string                 `json:"previewId"`
	Replacements []fastboot.Replacement `json:"replacements"`
	ReportDir    string                 `json:"reportDir"`
	ReportPath   string                 `json:"reportPath"`
}

func (s *Service) PrecheckFastbootReplacements(previewID string, replacements []fastboot.Replacement, outputRoot string, selected *avb.TrustAnchor) Response[string] {
	s.workspaceMu.RLock()
	defer s.workspaceMu.RUnlock()
	task, _ := s.queue.Get(previewID)
	preview, ok := task.ResultData.(fastboot.Preview)
	if !ok || task.Status != taskqueue.StatusSucceeded || len(replacements) == 0 {
		return errResp[string](s.logger, "avb", apperr.New(apperr.CodeInvalidPath, "请先预览线刷包，再选择要预检的替换镜像。", previewID))
	}
	anchor, err := loadAVBTrustAnchor(selected)
	if err != nil {
		return errResp[string](s.logger, "avb", err)
	}
	if anchor == nil {
		return errResp[string](s.logger, "avb", apperr.New(apperr.CodeInvalidPath, "请先选择用于 P1 基线对比的可信 AVB 公钥。", previewID))
	}
	if strings.TrimSpace(outputRoot) == "" {
		outputRoot = s.settingsMgr.Get().Paths.ProjectsDir
	}
	selections := slices.Clone(replacements)
	id, err := s.queue.Submit("fastboot_p1_precheck", "P1 预检 · "+filepath.Base(preview.Source), func(ctx context.Context, rep taskqueue.Reporter) (any, error) {
		if err := os.MkdirAll(outputRoot, 0755); err != nil {
			return nil, err
		}
		root, err := canonicalDir(outputRoot)
		if err != nil {
			return nil, err
		}
		result, err := fastboot.PrecheckReplacements(ctx, preview, selections, *anchor, root, rep.Report)
		if err != nil {
			return nil, err
		}
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		reports := filepath.Join(s.dataRoot, "fastboot-reports")
		if err := os.MkdirAll(reports, 0755); err != nil {
			return nil, err
		}
		folder, err := os.MkdirTemp(reports, "p1-")
		if err != nil {
			return nil, err
		}
		export := fastbootPrecheckExport{ReplacementPrecheck: result, PreviewID: previewID, Replacements: selections,
			ReportDir: folder, ReportPath: filepath.Join(folder, "fastboot-p1-precheck.json")}
		data, err := json.MarshalIndent(export, "", "  ")
		if err == nil {
			err = os.WriteFile(export.ReportPath, data, 0644)
		}
		if err != nil {
			_ = os.Remove(export.ReportPath)
			_ = os.Remove(folder)
			return nil, apperr.Wrap(apperr.CodeStateSaveFailed, "无法保存 P1 预检报告。", folder, err)
		}
		return export, nil
	})
	if err != nil {
		return errResp[string](s.logger, "avb", err)
	}
	return okResp(id)
}

func (s *Service) SignFastbootHashRepair(precheckID string, index int, keyPath, keySHA256, outputRoot string) Response[string] {
	return s.signP1Repair(precheckID, index, keyPath, keySHA256, outputRoot, "")
}

func (s *Service) SignFastbootChainRepair(precheckID string, index int, keyPath, keySHA256, outputRoot, anchorPath string) Response[string] {
	if anchorPath == "" {
		return errResp[string](s.logger, "avb", apperr.New(apperr.CodeInvalidPath, "请选择可信子公钥。", ""))
	}
	return s.signP1Repair(precheckID, index, keyPath, keySHA256, outputRoot, anchorPath)
}

func (s *Service) SignFastbootFlagsRepair(precheckID string, index int, flags uint32, keyPath, keySHA256, outputRoot string) Response[string] {
	s.workspaceMu.RLock()
	defer s.workspaceMu.RUnlock()
	if flags < avb.FlagHashtreeDisabled || flags > avb.FlagDisableAll {
		return errResp[string](s.logger, "avb", apperr.New(apperr.CodeAVBDescriptorFailed,
			"P1 的 --flags 方案仅支持 1（禁用 hashtree）、2（禁用 verification）或 3（同时禁用）。", fmt.Sprintf("flags=%d", flags)))
	}
	task, _ := s.queue.Get(precheckID)
	checked, ok := task.ResultData.(fastbootPrecheckExport)
	if !ok || task.Status != taskqueue.StatusSucceeded || index < 0 || index >= len(checked.FlagsRepairs) {
		return errResp[string](s.logger, "avb", apperr.New(apperr.CodeInvalidPath, "请从已完成的 P1 预检报告选择要应用 --flags 的顶层 vbmeta。", precheckID))
	}
	previewTask, _ := s.queue.Get(checked.PreviewID)
	preview, ok := previewTask.ResultData.(fastboot.Preview)
	if !ok || preview.SHA256 != checked.SourceSHA256 {
		return errResp[string](s.logger, "avb", apperr.New(apperr.CodeInvalidPath, "请重新预览线刷包并运行 P1 预检。", checked.PreviewID))
	}
	if strings.TrimSpace(keyPath) == "" || strings.TrimSpace(keySHA256) == "" {
		return errResp[string](s.logger, "avb", apperr.New(apperr.CodeInvalidPath, "请选择用于重签 --flags vbmeta 的 RSA 私钥。", precheckID))
	}
	plan := checked.FlagsRepairs[index]
	if strings.TrimSpace(outputRoot) == "" {
		outputRoot = s.settingsMgr.Get().Paths.ProjectsDir
	}
	title := fmt.Sprintf("P1 --flags %d", flags)
	export := avbSignExport{SourcePath: preview.Source, PreviewID: checked.PreviewID, PrecheckID: precheckID, VBMeta: plan.VBMeta}
	if plan.Template != "" {
		export.SourcePath = plan.Template
	}
	id, err := s.queue.Submit("fastboot_p1_sign", title+" · "+filepath.Base(plan.VBMeta), func(ctx context.Context, rep taskqueue.Reporter) (any, error) {
		return s.runAVBSigning(ctx, outputRoot, title, "vbmeta.img", "fastboot-p1-flags-report.json", export, func(output string) (avb.SignResult, error) {
			return fastboot.SignFlagsRepair(ctx, preview, plan, flags, keyPath, keySHA256, output, rep.Report)
		})
	})
	if err != nil {
		return errResp[string](s.logger, "avb", err)
	}
	return okResp(id)
}

func (s *Service) signP1Repair(precheckID string, index int, keyPath, keySHA256, outputRoot, anchorPath string) Response[string] {
	s.workspaceMu.RLock()
	defer s.workspaceMu.RUnlock()
	task, _ := s.queue.Get(precheckID)
	checked, ok := task.ResultData.(fastbootPrecheckExport)
	if !ok || task.Status != taskqueue.StatusSucceeded || index < 0 || index >= len(checked.HashRepairs) {
		return errResp[string](s.logger, "avb", apperr.New(apperr.CodeInvalidPath, "请从已完成的 P1 预检报告选择要签名的摘要项。", precheckID))
	}
	previewTask, _ := s.queue.Get(checked.PreviewID)
	preview, ok := previewTask.ResultData.(fastboot.Preview)
	if !ok || preview.SHA256 != checked.SourceSHA256 {
		return errResp[string](s.logger, "avb", apperr.New(apperr.CodeInvalidPath, "请重新预览线刷包并运行 P1 预检。", checked.PreviewID))
	}
	plan := checked.HashRepairs[index]
	title := "P1 摘要同步"
	if plan.Kind == "chain" || anchorPath != "" {
		anchor, err := avb.ReadTrustAnchor(anchorPath)
		if plan.Kind != "chain" || err != nil || anchor.SHA256 != plan.ChildSHA {
			return errResp[string](s.logger, "avb", apperr.New(apperr.CodeAVBDescriptorFailed, "请提供与预检中替换子镜像签名匹配的可信 AVB 子公钥。", plan.Member))
		}
		title = "P1 链公钥同步"
	}
	if strings.TrimSpace(keyPath) == "" || keySHA256 != plan.KeySHA256 {
		return errResp[string](s.logger, "avb", apperr.New(apperr.CodeAVBDescriptorFailed, "请选择与目标 vbmeta 公钥指纹一致的 RSA 私钥。", plan.VBMeta))
	}
	if strings.TrimSpace(outputRoot) == "" {
		outputRoot = s.settingsMgr.Get().Paths.ProjectsDir
	}
	export := avbSignExport{SourcePath: preview.Source, PayloadPath: plan.Payload,
		PreviewID: checked.PreviewID, PrecheckID: precheckID, VBMeta: plan.VBMeta}
	if plan.Template != "" {
		export.SourcePath = plan.Template
	}
	id, err := s.queue.Submit("fastboot_p1_sign", title+" · "+plan.Partition, func(ctx context.Context, rep taskqueue.Reporter) (any, error) {
		return s.runAVBSigning(ctx, outputRoot, title, "vbmeta.img", "fastboot-p1-sign-report.json", export, func(output string) (avb.SignResult, error) {
			return fastboot.SignHashRepair(ctx, preview, plan, keyPath, output, rep.Report)
		})
	})
	if err != nil {
		return errResp[string](s.logger, "avb", err)
	}
	return okResp(id)
}
