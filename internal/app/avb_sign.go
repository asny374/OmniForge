package app

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	wailsruntime "github.com/wailsapp/wails/v2/pkg/runtime"

	"omniforge/internal/core/apperr"
	"omniforge/internal/core/avb"
	"omniforge/internal/core/taskqueue"
)

type avbKeySelection struct {
	avb.SigningKeyInfo
	Path string `json:"path"`
}

type avbSignExport struct {
	avb.SignResult
	SourcePath  string `json:"sourcePath"`
	PayloadPath string `json:"payloadPath,omitempty"`
	ImagePath   string `json:"imagePath"`
	OutputDir   string `json:"outputDir"`
	ReportDir   string `json:"reportDir"`
	ReportPath  string `json:"reportPath"`
	PreviewID   string `json:"previewId,omitempty"`
	PrecheckID  string `json:"precheckId,omitempty"`
	VBMeta      string `json:"vbmeta,omitempty"`
}

func (s *Service) PickAVBSigningKey() Response[*avbKeySelection] {
	ctx := s.wailsCtx()
	if ctx == nil {
		return errResp[*avbKeySelection](s.logger, "avb", apperr.New(apperr.CodeInternalError, "桌面窗口尚未就绪。", ""))
	}
	path, err := wailsruntime.OpenFileDialog(ctx, wailsruntime.OpenDialogOptions{
		Title: "选择用于签名的 RSA 私钥",
		Filters: []wailsruntime.FileFilter{{DisplayName: "RSA PEM 私钥", Pattern: "*.pem;*.key"},
			{DisplayName: "全部文件", Pattern: "*.*"}},
	})
	if err != nil {
		return errResp[*avbKeySelection](s.logger, "avb", apperr.New(apperr.CodeInvalidPath, "无法选择 AVB 签名密钥。", ""))
	}
	if path == "" {
		return okResp[*avbKeySelection](nil)
	}
	info, err := avb.InspectSigningKey(path)
	if err != nil {
		return errResp[*avbKeySelection](s.logger, "avb", err)
	}
	return okResp(&avbKeySelection{SigningKeyInfo: info, Path: path})
}

func (s *Service) SignStandaloneVBMeta(source, keyPath, keySHA256, outputRoot string) Response[string] {
	return s.submitAVBSigning(false, "", source, "", "", keyPath, keySHA256, outputRoot, nil)
}

func (s *Service) SignStandaloneVBMetaWithFlags(source, keyPath, keySHA256 string, flags uint32, outputRoot string) Response[string] {
	if flags > avb.FlagDisableAll {
		return errResp[string](s.logger, "avb", apperr.New(apperr.CodeAVBDescriptorFailed,
			"AVB flags 仅支持 0（启用校验）、1（禁用 hashtree）、2（禁用 verification）或 3（同时禁用）。",
			fmt.Sprintf("flags=%d", flags)))
	}
	return s.submitAVBSigning(false, "", source, "", "", keyPath, keySHA256, outputRoot, &flags)
}

func (s *Service) SignPartitionAVBHashFooter(source, payload, keyPath, keySHA256, outputRoot string) Response[string] {
	if strings.TrimSpace(payload) == "" {
		return errResp[string](s.logger, "avb", apperr.New(apperr.CodeInvalidPath, "请选择修改后的分区内容。", ""))
	}
	return s.submitAVBSigning(false, "", source, payload, "", keyPath, keySHA256, outputRoot, nil)
}

func (s *Service) UpdateVBMetaPartitionHash(source, partition, replacement, keyPath, keySHA256, outputRoot string) Response[string] {
	if partition == "" || strings.TrimSpace(replacement) == "" {
		return errResp[string](s.logger, "avb", apperr.New(apperr.CodeInvalidPath, "请选择要更新摘要的分区和替换镜像。", ""))
	}
	return s.submitAVBSigning(false, "", source, replacement, partition, keyPath, keySHA256, outputRoot, nil)
}

func (s *Service) UpdateVBMetaChainKey(source, partition, child, childSHA, keyPath, keySHA256, outputRoot string) Response[string] {
	if partition == "" || child == "" || len(childSHA) != 64 {
		return errResp[string](s.logger, "avb", apperr.New(apperr.CodeInvalidPath, "请选择链式分区、子镜像和可信子公钥。", ""))
	}
	return s.submitAVBSigning(false, childSHA, source, child, partition, keyPath, keySHA256, outputRoot, nil)
}

func (s *Service) SignPartitionAVBSparseFooter(source, payload, keyPath, keySHA256, outputRoot string) Response[string] {
	if strings.TrimSpace(payload) == "" {
		return errResp[string](s.logger, "avb", apperr.New(apperr.CodeInvalidPath, "请选择修改后的分区内容。", ""))
	}
	return s.submitAVBSigning(true, "", source, payload, "", keyPath, keySHA256, outputRoot, nil)
}

func (s *Service) submitAVBSigning(sparseOutput bool, childSHA, source, payload, partition, keyPath, keySHA256, outputRoot string, flagsOverride *uint32) Response[string] {
	s.workspaceMu.RLock()
	defer s.workspaceMu.RUnlock()
	if strings.TrimSpace(source) == "" || keyPath == "" || keySHA256 == "" {
		return errResp[string](s.logger, "avb", apperr.New(apperr.CodeInvalidPath, "请选择签名模板和签名密钥。", ""))
	}
	if strings.TrimSpace(outputRoot) == "" {
		outputRoot = s.settingsMgr.Get().Paths.ProjectsDir
	}
	title, imageName, reportName := "重签 vbmeta", "vbmeta.img", "vbmeta-signing-report.json"
	switch {
	case sparseOutput:
		title, imageName, reportName = "签名 Sparse 分区 Footer", "partition-sparse.img", "footer-signing-report.json"
	case childSHA != "":
		title, reportName = "同步链公钥并重签 vbmeta", "vbmeta-chain-update-report.json"
	case partition != "":
		title, reportName = "更新并重签 vbmeta", "vbmeta-hash-update-report.json"
	case payload != "":
		title, imageName, reportName = "签名分区 Footer", "partition.img", "footer-signing-report.json"
	case flagsOverride != nil:
		title, reportName = fmt.Sprintf("重签 vbmeta (--flags %d)", *flagsOverride), "vbmeta-flags-report.json"
	}
	var requestedFlags uint32
	hasFlags := flagsOverride != nil
	if hasFlags {
		requestedFlags = *flagsOverride
	}
	id, err := s.queue.Submit("avb_sign", title+" · "+filepath.Base(source), func(ctx context.Context, rep taskqueue.Reporter) (any, error) {
		return s.runAVBSigning(ctx, outputRoot, title, imageName, reportName, avbSignExport{SourcePath: source, PayloadPath: payload}, func(output string) (avb.SignResult, error) {
			switch {
			case partition != "":
				if childSHA != "" {
					return avb.SignWithChainKey(ctx, source, partition, payload, childSHA, keyPath, keySHA256, output, rep.Report)
				}
				return avb.SignWithPartitionHash(ctx, source, partition, payload, keyPath, keySHA256, output, rep.Report)
			case payload != "":
				if sparseOutput {
					return avb.SignSparseFooter(ctx, source, payload, keyPath, keySHA256, output, rep.Report)
				}
				return avb.SignHashFooter(ctx, source, payload, keyPath, keySHA256, output, rep.Report)
			case hasFlags:
				return avb.SignStandaloneWithFlags(ctx, source, keyPath, keySHA256, requestedFlags, output, rep.Report)
			default:
				return avb.SignStandalone(ctx, source, keyPath, keySHA256, output, rep.Report)
			}
		})
	})
	if err != nil {
		return errResp[string](s.logger, "avb", err)
	}
	return okResp(id)
}

func (s *Service) runAVBSigning(ctx context.Context, outputRoot, title, imageName, reportName string, export avbSignExport, sign func(string) (avb.SignResult, error)) (avbSignExport, error) {
	if err := os.MkdirAll(outputRoot, 0755); err != nil {
		return avbSignExport{}, err
	}
	root, err := canonicalDir(outputRoot)
	if err != nil {
		return avbSignExport{}, err
	}
	labelSource := export.SourcePath
	if strings.TrimSpace(labelSource) == "" {
		labelSource = imageName
	}
	dir, err := createReadableDir(root, "AVB-重签", inferPartitionLabelFromSource(labelSource))
	if err != nil {
		return avbSignExport{}, err
	}
	canonDir, cErr := canonicalDir(dir)
	if cErr != nil {
		canonDir = dir
	}
	if err := s.recordProjectOutput(canonDir); err != nil {
		_ = os.RemoveAll(dir)
		return avbSignExport{}, err
	}
	output := filepath.Join(dir, imageName)
	complete := false
	defer func() {
		if !complete {
			_ = os.RemoveAll(dir)
			s.removeProjectOutputRecord(canonDir)
			if export.ReportDir != "" {
				_ = os.RemoveAll(export.ReportDir)
			}
		}
	}()
	result, err := sign(output)
	if err != nil {
		return avbSignExport{}, err
	}
	reports := filepath.Join(s.dataRoot, "avb-signing-reports")
	if err := os.MkdirAll(reports, 0755); err != nil {
		return avbSignExport{}, err
	}
	export.ReportDir, err = os.MkdirTemp(reports, "签名-")
	if err != nil {
		return avbSignExport{}, err
	}
	export.SignResult, export.ImagePath, export.OutputDir = result, output, dir
	export.ReportPath = filepath.Join(export.ReportDir, reportName)
	data, err := json.MarshalIndent(export, "", "  ")
	if err != nil {
		return avbSignExport{}, err
	}
	if err := os.WriteFile(export.ReportPath, data, 0644); err != nil {
		return avbSignExport{}, apperr.Wrap(apperr.CodeStateSaveFailed, "无法保存 AVB 签名报告。", export.ReportPath, err)
	}
	if err := ctx.Err(); err != nil {
		return avbSignExport{}, err
	}
	complete = true
	s.logger.Info("avb", title+"已通过回读校验",
		fmt.Sprintf("source=%s image=%s keySha256=%s knownTestKey=%v flags=%d", export.SourcePath, output, result.Key.SHA256, result.Key.KnownTestKey, result.After.Flags))
	return export, nil
}
