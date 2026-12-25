package app

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	wailsruntime "github.com/wailsapp/wails/v2/pkg/runtime"

	"omniforge/internal/core/apperr"
	"omniforge/internal/core/fsctx"
	"omniforge/internal/core/precheck"
)

const extendedPrecheckReportsDir = "extended-precheck-reports"

// ExtendedPrecheckRequest configures an on-demand Spec Section 6 P5-P8 preflight check.
type ExtendedPrecheckRequest struct {
	// P5 (EROFS compatibility)
	WorkTree            string `json:"workTree,omitempty"`
	BootImagePath       string `json:"bootImagePath,omitempty"`
	TargetKernelVersion string `json:"targetKernelVersion,omitempty"`

	// P6 (ARB / rollback)
	BaselineAVBImagePath  string `json:"baselineAvbImagePath,omitempty"`
	CandidateAVBImagePath string `json:"candidateAvbImagePath,omitempty"`
	DeviceRollbackText    string `json:"deviceRollbackText,omitempty"`

	// P7 (Samsung Binary & Knox)
	SamsungActive           bool   `json:"samsungActive,omitempty"`
	SamsungBaselineVersion  string `json:"samsungBaselineVersion,omitempty"`
	SamsungCandidateVersion string `json:"samsungCandidateVersion,omitempty"`
	SamsungKnoxConfirmation string `json:"samsungKnoxConfirmation,omitempty"`

	// P8 (OTA ZIP testkey signature)
	OTAZipPath string `json:"otaZipPath,omitempty"`
}

// ExtendedPrecheckExport wraps the structured P5-P8 report with its persisted JSON path.
type ExtendedPrecheckExport struct {
	precheck.ExtendedReport
	ReportDir  string `json:"reportDir"`
	ReportPath string `json:"reportPath"`
}

// PickExtendedPrecheckFile opens a native Windows file picker for P5/P6/P8 inputs.
func (s *Service) PickExtendedPrecheckFile(kind string) Response[string] {
	ctx := s.wailsCtx()
	if ctx == nil {
		return errResp[string](s.logger, "precheck", apperr.New(apperr.CodeInternalError, "桌面窗口尚未就绪。", ""))
	}
	var title string
	var filters []wailsruntime.FileFilter
	switch strings.ToLower(strings.TrimSpace(kind)) {
	case "boot":
		title = "选择原包 boot / vendor_boot / 内核镜像（P5 提取内核版本）"
		filters = []wailsruntime.FileFilter{
			{DisplayName: "Android 内核/镜像文件", Pattern: "*.img;*.bin;*.raw"},
			{DisplayName: "全部文件", Pattern: "*.*"},
		}
	case "avb":
		title = "选择 AVB vbmeta 或带 Footer 的分区镜像（P6 检查 rollback index）"
		filters = []wailsruntime.FileFilter{
			{DisplayName: "AVB 镜像文件", Pattern: "*.img;*.bin"},
			{DisplayName: "全部文件", Pattern: "*.*"},
		}
	case "ota":
		title = "选择 Android OTA ZIP 刷机包（P8 检查签名证书）"
		filters = []wailsruntime.FileFilter{
			{DisplayName: "OTA ZIP 文件", Pattern: "*.zip"},
			{DisplayName: "全部文件", Pattern: "*.*"},
		}
	default:
		return errResp[string](s.logger, "precheck", apperr.New(apperr.CodeInvalidPath, "不支持的预检文件选择类型。", kind))
	}
	picked, err := wailsruntime.OpenFileDialog(ctx, wailsruntime.OpenDialogOptions{
		Title:   title,
		Filters: filters,
	})
	if err != nil {
		return errResp[string](s.logger, "precheck", apperr.Wrap(apperr.CodeInvalidPath, "无法打开文件选择对话框。", kind, err))
	}
	return okResp(picked)
}

// RunExtendedPrecheck evaluates Spec Section 6 rules P5-P8 using live 3-tier settings
// (Project > Scheme > Global) and saves a JSON audit report under <dataRoot>/extended-precheck-reports/.
func (s *Service) RunExtendedPrecheck(req ExtendedPrecheckRequest) Response[ExtendedPrecheckExport] {
	s.workspaceMu.RLock()
	defer s.workspaceMu.RUnlock()

	coreReq := precheck.ExtendedRequest{
		EnableP5: s.effectivePrecheckRule(precheck.RuleP5),
		EnableP6: s.effectivePrecheckRule(precheck.RuleP6),
		EnableP7: s.effectivePrecheckRule(precheck.RuleP7),
		EnableP8: s.effectivePrecheckRule(precheck.RuleP8),
	}

	// Build P5 request when a worktree, boot image, or target kernel version is provided.
	if strings.TrimSpace(req.WorkTree) != "" || strings.TrimSpace(req.BootImagePath) != "" || strings.TrimSpace(req.TargetKernelVersion) != "" {
		p5 := &precheck.P5Request{
			BootImagePath:       strings.TrimSpace(req.BootImagePath),
			TargetKernelVersion: strings.TrimSpace(req.TargetKernelVersion),
		}
		if strings.TrimSpace(req.WorkTree) != "" {
			proj, err := s.resolvePartitionProject(req.WorkTree)
			if err != nil {
				return errResp[ExtendedPrecheckExport](s.logger, "precheck", err)
			}
			bundle, err := fsctx.Load(proj.ContextDir)
			if err != nil {
				return errResp[ExtendedPrecheckExport](s.logger, "precheck", err)
			}
			p5.Partition = bundle.Meta.PartitionName
			p5.Filesystem = bundle.Meta.FilesystemType
			p5.Compressor = bundle.Meta.Compressor
			p5.PClusterBytes = bundle.Meta.PClusterBytes
		}
		coreReq.P5 = p5
	}

	// Build P6 request when baseline/candidate AVB images or device rollback value are provided.
	if strings.TrimSpace(req.BaselineAVBImagePath) != "" || strings.TrimSpace(req.CandidateAVBImagePath) != "" || strings.TrimSpace(req.DeviceRollbackText) != "" {
		p6 := &precheck.P6Request{
			BaselineImagePath:  strings.TrimSpace(req.BaselineAVBImagePath),
			CandidateImagePath: strings.TrimSpace(req.CandidateAVBImagePath),
		}
		if trimmedDev := strings.TrimSpace(req.DeviceRollbackText); trimmedDev != "" {
			parsed, err := strconv.ParseUint(trimmedDev, 10, 64)
			if err != nil {
				return errResp[ExtendedPrecheckExport](s.logger, "precheck", apperr.New(apperr.CodeConfigParseFailed, "设备当前 ARB / Rollback 值必须为非负整数或留空（未检）。", trimmedDev))
			}
			p6.DeviceRollback = &parsed
		}
		coreReq.P6 = p6
	}

	// Build P7 request when Samsung check is active or version inputs are provided.
	if req.SamsungActive || strings.TrimSpace(req.SamsungBaselineVersion) != "" || strings.TrimSpace(req.SamsungCandidateVersion) != "" {
		coreReq.P7 = &precheck.P7Request{
			Active:           req.SamsungActive,
			BaselineVersion:  strings.TrimSpace(req.SamsungBaselineVersion),
			CandidateVersion: strings.TrimSpace(req.SamsungCandidateVersion),
			KnoxConfirmation: strings.TrimSpace(req.SamsungKnoxConfirmation),
		}
	}

	// Build P8 request when an OTA ZIP path is provided.
	if strings.TrimSpace(req.OTAZipPath) != "" {
		coreReq.P8 = &precheck.P8Request{
			ZipPath: strings.TrimSpace(req.OTAZipPath),
		}
	}

	report, err := precheck.EvaluateExtended(context.Background(), coreReq)
	if err != nil {
		return errResp[ExtendedPrecheckExport](s.logger, "precheck", err)
	}

	reportsRoot := filepath.Join(s.dataRoot, extendedPrecheckReportsDir)
	if err := os.MkdirAll(reportsRoot, 0755); err != nil {
		return errResp[ExtendedPrecheckExport](s.logger, "precheck", apperr.Wrap(apperr.CodeStateSaveFailed, "无法创建扩展预检报告目录。", reportsRoot, err))
	}
	reportDir, err := os.MkdirTemp(reportsRoot, "预检-")
	if err != nil {
		return errResp[ExtendedPrecheckExport](s.logger, "precheck", apperr.Wrap(apperr.CodeStateSaveFailed, "无法创建扩展预检输出目录。", reportsRoot, err))
	}
	reportPath := filepath.Join(reportDir, "extended-precheck-report.json")
	export := ExtendedPrecheckExport{
		ExtendedReport: report,
		ReportDir:      reportDir,
		ReportPath:     reportPath,
	}
	raw, err := json.MarshalIndent(export, "", "  ")
	if err != nil {
		_ = os.RemoveAll(reportDir)
		return errResp[ExtendedPrecheckExport](s.logger, "precheck", apperr.Wrap(apperr.CodeStateSaveFailed, "无法序列化扩展预检报告。", reportPath, err))
	}
	if err := os.WriteFile(reportPath, raw, 0644); err != nil {
		_ = os.RemoveAll(reportDir)
		return errResp[ExtendedPrecheckExport](s.logger, "precheck", apperr.Wrap(apperr.CodeStateSaveFailed, "无法保存扩展预检报告。", reportPath, err))
	}

	detail := fmt.Sprintf("blocking=%d warning=%d uncomparable=%d report=%s",
		report.BlockingCount, report.WarningCount, report.UncomparableCount, reportPath)
	if report.BlockingCount > 0 {
		s.logger.Warn("precheck", apperr.CodePrecheckBlocked, "扩展预检（P5–P8）发现拦截项", detail)
	} else if report.P7 != nil && report.P7.KnoxConfirmed {
		s.logger.Info("precheck", "扩展预检（P5–P8）完成（用户已手动确认三星 Knox 熔断风险）", detail)
	} else {
		s.logger.Info("precheck", "扩展预检（P5–P8）完成", detail)
	}
	return okResp(export)
}
