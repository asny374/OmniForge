package app

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"

	"omniforge/internal/core/apperr"
	"omniforge/internal/core/fastboot"
	"omniforge/internal/core/taskqueue"
)

type factoryChecksumAuditExport struct {
	fastboot.FactoryChecksumAudit
	PreviewID  string `json:"previewId"`
	Source     string `json:"source"`
	ReportDir  string `json:"reportDir"`
	ReportPath string `json:"reportPath"`
}

func (s *Service) AuditFastbootFactoryChecksums(previewID string) Response[string] {
	s.workspaceMu.RLock()
	defer s.workspaceMu.RUnlock()
	task, _ := s.queue.Get(previewID)
	preview, ok := task.ResultData.(fastboot.Preview)
	if !ok || task.Status != taskqueue.StatusSucceeded {
		return errResp[string](s.logger, "fastboot", apperr.New(apperr.CodeInvalidPath, "请先预览线刷包。", previewID))
	}
	id, err := s.queue.Submit("fastboot_factory_checksum_audit", "核对厂商清单 · "+filepath.Base(preview.Source), func(ctx context.Context, rep taskqueue.Reporter) (any, error) {
		rep.Report(0, "正在核对包内厂商校验清单")
		audit, err := fastboot.AuditFactoryChecksums(ctx, preview, func(percent int) {
			rep.Report(float64(percent)*0.95, "正在流式核对原包 CRC、MD5 和 Sparse 分片数")
		})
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
		dir, err := os.MkdirTemp(reports, "factory-checksums-")
		if err != nil {
			return nil, err
		}
		export := factoryChecksumAuditExport{FactoryChecksumAudit: audit, PreviewID: previewID, Source: preview.Source,
			ReportDir: dir, ReportPath: filepath.Join(dir, "factory-checksums-audit.json")}
		data, err := json.MarshalIndent(export, "", "  ")
		if err == nil {
			err = os.WriteFile(export.ReportPath, data, 0644)
		}
		if err != nil {
			_ = os.Remove(export.ReportPath)
			_ = os.Remove(dir)
			return nil, apperr.Wrap(apperr.CodeStateSaveFailed, "无法保存厂商校验清单报告。", export.ReportPath, err)
		}
		return export, nil
	})
	if err != nil {
		return errResp[string](s.logger, "fastboot", err)
	}
	return okResp(id)
}
