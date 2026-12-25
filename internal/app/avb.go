package app

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"

	wailsruntime "github.com/wailsapp/wails/v2/pkg/runtime"

	"omniforge/internal/core/apperr"
	"omniforge/internal/core/avb"
	"omniforge/internal/core/fastboot"
	"omniforge/internal/core/taskqueue"
)

func (s *Service) PickAVBTrustAnchor() Response[*avb.TrustAnchor] {
	ctx := s.wailsCtx()
	if ctx == nil {
		return errResp[*avb.TrustAnchor](s.logger, "avb", apperr.New(apperr.CodeInternalError, "桌面窗口尚未就绪。", ""))
	}
	file, err := wailsruntime.OpenFileDialog(ctx, wailsruntime.OpenDialogOptions{
		Title:   "选择独立获取的 AVB 可信公钥",
		Filters: []wailsruntime.FileFilter{{DisplayName: "AVB RSA 公钥", Pattern: "*.avbpubkey;*.bin"}},
	})
	if err != nil {
		return errResp[*avb.TrustAnchor](s.logger, "avb", apperr.Wrap(apperr.CodeInvalidPath, "无法选择 AVB 公钥文件。", "", err))
	}
	if file == "" {
		return okResp[*avb.TrustAnchor](nil)
	}
	anchor, err := avb.ReadTrustAnchor(file)
	if err != nil {
		return errResp[*avb.TrustAnchor](s.logger, "avb", apperr.Wrap(apperr.CodeInvalidPath, "所选文件不是受支持的 AVB RSA 公钥。", file, err))
	}
	return okResp(&anchor)
}

func loadAVBTrustAnchor(selected *avb.TrustAnchor) (*avb.TrustAnchor, error) {
	if selected == nil {
		return nil, nil
	}
	anchor, err := avb.ReadTrustAnchor(selected.Path)
	if err != nil || anchor.SHA256 != selected.SHA256 {
		return nil, apperr.Wrap(apperr.CodeInvalidPath, "所选 AVB 公钥已变化或无法读取，请重新选择。", selected.Path, err)
	}
	return &anchor, nil
}

func (s *Service) CheckFastbootTrust(previewID string, selected avb.TrustAnchor) Response[fastboot.TrustAudit] {
	task, _ := s.queue.Get(previewID)
	preview, ok := task.ResultData.(fastboot.Preview)
	if !ok || task.Status != taskqueue.StatusSucceeded {
		return errResp[fastboot.TrustAudit](s.logger, "avb", apperr.New(apperr.CodeInvalidPath, "请先预览线刷包。", previewID))
	}
	anchor, err := loadAVBTrustAnchor(&selected)
	if err != nil {
		return errResp[fastboot.TrustAudit](s.logger, "avb", err)
	}
	return okResp(fastboot.AuditTrust(preview.AVB, *anchor))
}

func (s *Service) InspectPartitionAVB(source string) Response[string] {
	return s.inspectPartitionAVB(source, "avb_inspect")
}

func (s *Service) InspectVBMetaForSigning(source string) Response[string] {
	return s.inspectPartitionAVB(source, "avb_sign_preview")
}

func (s *Service) inspectPartitionAVB(source, taskKind string) Response[string] {
	s.workspaceMu.RLock()
	defer s.workspaceMu.RUnlock()
	if strings.TrimSpace(source) == "" {
		return errResp[string](s.logger, "avb", apperr.New(apperr.CodeInvalidPath, "请选择分区镜像。", ""))
	}
	id, err := s.queue.Submit(taskKind, "检查镜像 AVB · "+filepath.Base(source), func(ctx context.Context, rep taskqueue.Reporter) (any, error) {
		rep.Report(5, "正在只读检查 AVB 元数据和镜像内容")
		report, err := avb.InspectImage(ctx, source)
		if err != nil {
			return nil, apperr.Wrap(apperr.CodeAVBDescriptorFailed, "无法读取镜像的 AVB 元数据。", source, err)
		}
		return report, nil
	})
	if err != nil {
		return errResp[string](s.logger, "avb", err)
	}
	return okResp(id)
}

type archiveHashExport struct {
	fastboot.HashAuditReport
	Metadata   fastboot.AVBOverview `json:"metadata"`
	PreviewID  string               `json:"previewId"`
	Source     string               `json:"source"`
	ReportDir  string               `json:"reportDir"`
	ReportPath string               `json:"reportPath"`
	Trust      *fastboot.TrustAudit `json:"trust,omitempty"`
}

func (s *Service) AuditFastbootHashes(previewID, scratch string) Response[string] {
	return s.AuditFastbootHashesWithTrust(previewID, scratch, nil)
}

func (s *Service) AuditFastbootHashesWithTrust(previewID, scratch string, selected *avb.TrustAnchor) Response[string] {
	s.workspaceMu.RLock()
	defer s.workspaceMu.RUnlock()
	task, _ := s.queue.Get(previewID)
	preview, ok := task.ResultData.(fastboot.Preview)
	if !ok || task.Status != taskqueue.StatusSucceeded {
		return errResp[string](s.logger, "avb", apperr.New(apperr.CodeInvalidPath, "请先预览线刷包。", previewID))
	}
	if strings.TrimSpace(scratch) == "" {
		scratch = s.settingsMgr.Get().Paths.ProjectsDir
	}
	anchor, err := loadAVBTrustAnchor(selected)
	if err != nil {
		return errResp[string](s.logger, "avb", err)
	}
	id, err := s.queue.Submit("fastboot_hash_audit", "核对分区摘要 · "+filepath.Base(preview.Source), func(ctx context.Context, rep taskqueue.Reporter) (any, error) {
		if err := os.MkdirAll(scratch, 0755); err != nil {
			return nil, err
		}
		root, err := canonicalDir(scratch)
		if err != nil {
			return nil, err
		}
		rep.Report(0, "开始核对包内 AVB 摘要")
		report, err := fastboot.AuditHashes(ctx, preview, root, func(percent int) {
			rep.Report(float64(percent), "正在流式核对原包镜像摘要")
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
		dir, err := os.MkdirTemp(reports, "audit-")
		if err != nil {
			return nil, err
		}
		export := archiveHashExport{
			HashAuditReport: report, PreviewID: previewID, Source: preview.Source, ReportDir: dir,
			Metadata:   preview.AVB,
			ReportPath: filepath.Join(dir, "avb-hash-audit.json"),
		}
		if anchor != nil {
			trust := fastboot.AuditTrust(preview.AVB, *anchor)
			export.Trust = &trust
		}
		data, err := json.MarshalIndent(export, "", "  ")
		if err == nil {
			err = os.WriteFile(export.ReportPath, data, 0644)
		}
		if err != nil {
			_ = os.Remove(export.ReportPath)
			_ = os.Remove(dir)
			return nil, apperr.Wrap(apperr.CodeStateSaveFailed, "无法保存原包摘要报告。", export.ReportPath, err)
		}
		return export, nil
	})
	if err != nil {
		return errResp[string](s.logger, "avb", err)
	}
	return okResp(id)
}
