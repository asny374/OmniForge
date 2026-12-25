package app

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"omniforge/internal/core/apperr"
	"omniforge/internal/core/fastboot"
	"omniforge/internal/core/precheck"
	"omniforge/internal/core/taskqueue"
)

type fastbootFilesystemExport struct {
	fastboot.FilesystemPrecheck
	PreviewID    string                 `json:"previewId"`
	Replacements []fastboot.Replacement `json:"replacements"`
	ReportDir    string                 `json:"reportDir"`
	ReportPath   string                 `json:"reportPath"`
}

func (s *Service) fastbootFilesystemRules() fastboot.FilesystemRules {
	return fastboot.FilesystemRules{
		P2: s.effectivePrecheckRule(precheck.RuleP2),
		P3: s.effectivePrecheckRule(precheck.RuleP3),
		P4: s.effectivePrecheckRule(precheck.RuleP4),
	}
}

func (s *Service) PrecheckFastbootFilesystems(previewID string, replacements []fastboot.Replacement, outputRoot string) Response[string] {
	s.workspaceMu.RLock()
	defer s.workspaceMu.RUnlock()
	task, _ := s.queue.Get(previewID)
	preview, ok := task.ResultData.(fastboot.Preview)
	if !ok || task.Status != taskqueue.StatusSucceeded || len(replacements) == 0 {
		return errResp[string](s.logger, "fastboot", apperr.New(apperr.CodeInvalidPath, "请先预览线刷包并选择替换镜像。", previewID))
	}
	if strings.TrimSpace(outputRoot) == "" {
		outputRoot = s.settingsMgr.Get().Paths.ProjectsDir
	}
	selections := slices.Clone(replacements)
	rules := s.fastbootFilesystemRules()
	id, err := s.queue.Submit("fastboot_filesystem_precheck", "P2–P4 预检 · "+filepath.Base(preview.Source), func(ctx context.Context, rep taskqueue.Reporter) (any, error) {
		if err := os.MkdirAll(outputRoot, 0755); err != nil {
			return nil, err
		}
		root, err := canonicalDir(outputRoot)
		if err != nil {
			return nil, err
		}
		result, err := fastboot.PrecheckFilesystems(ctx, preview, selections, root, rules, rep.Report)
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
		folder, err := os.MkdirTemp(reports, "p2-p4-")
		if err != nil {
			return nil, err
		}
		export := fastbootFilesystemExport{FilesystemPrecheck: result, PreviewID: previewID, Replacements: selections,
			ReportDir: folder, ReportPath: filepath.Join(folder, "fastboot-filesystem-precheck.json")}
		data, err := json.MarshalIndent(export, "", "  ")
		if err == nil {
			err = os.WriteFile(export.ReportPath, data, 0644)
		}
		if err != nil {
			_ = os.Remove(export.ReportPath)
			_ = os.Remove(folder)
			return nil, apperr.Wrap(apperr.CodeStateSaveFailed, "无法保存 P2–P4 预检报告。", folder, err)
		}
		return export, nil
	})
	if err != nil {
		return errResp[string](s.logger, "fastboot", err)
	}
	return okResp(id)
}
