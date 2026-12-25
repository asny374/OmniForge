package app

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	wailsruntime "github.com/wailsapp/wails/v2/pkg/runtime"

	"omniforge/internal/core/apperr"
	"omniforge/internal/core/sdat"
	"omniforge/internal/core/taskqueue"
)

// PickSdatFile opens a native file picker for block-based OTA files (.transfer.list / .new.dat / .br / .zip / .img).
func (s *Service) PickSdatFile(title string) Response[string] {
	ctx := s.wailsCtx()
	if ctx == nil {
		return errResp[string](s.logger, "sdat", apperr.New(apperr.CodeInternalError, "桌面窗口尚未就绪。", "nil wailsCtx"))
	}
	dialogTitle := strings.TrimSpace(title)
	if dialogTitle == "" {
		dialogTitle = "选择块级 OTA 文件（.transfer.list / .new.dat / .new.dat.br / .zip / .img）"
	}
	picked, err := wailsruntime.OpenFileDialog(ctx, wailsruntime.OpenDialogOptions{
		Title: dialogTitle,
		Filters: []wailsruntime.FileFilter{
			{DisplayName: "块级 OTA 与镜像文件 (*.transfer.list;*.dat;*.br;*.zip;*.img)", Pattern: "*.transfer.list;*.dat;*.br;*.zip;*.img"},
			{DisplayName: "全部文件 (*.*)", Pattern: "*.*"},
		},
	})
	if err != nil {
		return errResp[string](s.logger, "sdat", apperr.Wrap(apperr.CodeInvalidPath, "打开 sdat 文件选择器失败。", "", err))
	}
	return okResp(strings.TrimSpace(picked))
}

// PickBrotliBinary opens a native file picker specifically filtered for brotli.exe executables.
func (s *Service) PickBrotliBinary() Response[string] {
	ctx := s.wailsCtx()
	if ctx == nil {
		return errResp[string](s.logger, "sdat", apperr.New(apperr.CodeInternalError, "桌面窗口尚未就绪。", "nil wailsCtx"))
	}
	picked, err := wailsruntime.OpenFileDialog(ctx, wailsruntime.OpenDialogOptions{
		Title: "选择外部 brotli.exe 可执行文件（用于 .new.dat.br 解压与压缩）",
		Filters: []wailsruntime.FileFilter{
			{DisplayName: "可执行文件 (*.exe)", Pattern: "*.exe"},
			{DisplayName: "全部文件 (*.*)", Pattern: "*.*"},
		},
	})
	if err != nil {
		return errResp[string](s.logger, "sdat", apperr.Wrap(apperr.CodeInvalidPath, "打开 brotli.exe 选择器失败。", "", err))
	}
	return okResp(strings.TrimSpace(picked))
}

// InspectCompanionTransferList checks whether a sibling `<partition>.transfer.list` exists next to
// a `.new.dat` or `.new.dat.br` file and parses it without logging spurious errors when absent.
func (s *Service) InspectCompanionTransferList(dataPath string) Response[*sdat.TransferListInfo] {
	clean := filepath.Clean(strings.TrimSpace(dataPath))
	lower := strings.ToLower(clean)
	var listPath string
	switch {
	case strings.HasSuffix(lower, ".new.dat.br"):
		listPath = clean[:len(clean)-len(".new.dat.br")] + ".transfer.list"
	case strings.HasSuffix(lower, ".new.dat"):
		listPath = clean[:len(clean)-len(".new.dat")] + ".transfer.list"
	default:
		return okResp[*sdat.TransferListInfo](nil)
	}
	st, err := os.Stat(listPath)
	if err != nil || st.IsDir() {
		return okResp[*sdat.TransferListInfo](nil)
	}
	info, err := sdat.InspectTransferList(listPath)
	if err != nil {
		return okResp[*sdat.TransferListInfo](nil)
	}
	return okResp(&info)
}

// InspectSdatTransferList parses a `.transfer.list` (v1–v4) strictly read-only.
func (s *Service) InspectSdatTransferList(transferListPath string) Response[sdat.TransferListInfo] {
	clean := strings.TrimSpace(transferListPath)
	if clean == "" {
		return errResp[sdat.TransferListInfo](s.logger, "sdat", apperr.New(apperr.CodeInvalidPath, "请选择 .transfer.list 文件。", ""))
	}
	info, err := sdat.InspectTransferList(clean)
	if err != nil {
		return errResp[sdat.TransferListInfo](s.logger, "sdat", err)
	}
	return okResp(info)
}

// InspectZipSdatPartitions scans a Recovery OTA ZIP for `<partition>.transfer.list` + `.new.dat[.br]` pairs.
func (s *Service) InspectZipSdatPartitions(zipPath string) Response[[]string] {
	clean := strings.TrimSpace(zipPath)
	if clean == "" {
		return errResp[[]string](s.logger, "sdat", apperr.New(apperr.CodeInvalidPath, "请选择 Recovery OTA ZIP 包。", ""))
	}
	parts, err := sdat.InspectZipSdatPartitions(clean)
	if err != nil {
		return errResp[[]string](s.logger, "sdat", err)
	}
	if parts == nil {
		parts = []string{}
	}
	return okResp(parts)
}

// RunSdatToImg asynchronously converts a block-based OTA `.transfer.list` + `.new.dat[.br]` (or OTA ZIP)
// into a raw `.img` inside a managed `sdat转换-*` directory.
func (s *Service) RunSdatToImg(req sdat.SdatToImgRequest, outputRoot string) Response[string] {
	s.workspaceMu.RLock()
	defer s.workspaceMu.RUnlock()

	if strings.TrimSpace(req.TransferListPath) == "" && strings.TrimSpace(req.ZipPath) == "" {
		return errResp[string](s.logger, "sdat", apperr.New(apperr.CodeInvalidPath, "请提供 transfer.list 或包含它的 Recovery OTA ZIP 路径。", ""))
	}
	outRoot := strings.TrimSpace(outputRoot)
	if outRoot == "" {
		outRoot = s.settingsMgr.Get().Paths.ProjectsDir
	}

	label := strings.TrimSpace(req.Partition)
	if label == "" {
		if strings.TrimSpace(req.TransferListPath) != "" {
			label = filepath.Base(req.TransferListPath)
		} else {
			label = filepath.Base(req.ZipPath)
		}
	}

	runReq := req
	taskID, err := s.queue.Submit("sdat_to_img", "sdat2img 还原 · "+label, func(ctx context.Context, rep taskqueue.Reporter) (any, error) {
		rep.Report(2, "正在准备 sdat2img 输出目录")
		if err := os.MkdirAll(outRoot, 0o755); err != nil {
			return nil, apperr.Wrap(apperr.CodeInvalidPath, "无法创建 sdat2img 输出根目录。", outRoot, err)
		}
		canonRoot, err := canonicalDir(outRoot)
		if err != nil {
			return nil, err
		}
		dir, err := createReadableDir(canonRoot, "sdat转换", label)
		if err != nil {
			return nil, apperr.Wrap(apperr.CodeImageUnpackFailed, "无法创建 sdat2img 受管输出目录。", canonRoot, err)
		}
		canonDir, cErr := canonicalDir(dir)
		if cErr != nil {
			canonDir = dir
		}
		if err := s.recordProjectOutput(canonDir); err != nil {
			_ = os.RemoveAll(dir)
			return nil, err
		}
		complete := false
		defer func() {
			if !complete {
				_ = os.RemoveAll(dir)
				s.removeProjectOutputRecord(canonDir)
			}
		}()

		outName := strings.TrimSpace(runReq.OutputPath)
		part := strings.TrimSpace(runReq.Partition)
		if part == "" && strings.TrimSpace(runReq.TransferListPath) != "" {
			base := filepath.Base(runReq.TransferListPath)
			if strings.HasSuffix(strings.ToLower(base), ".transfer.list") {
				part = base[:len(base)-len(".transfer.list")]
			}
		}
		if outName != "" {
			outName = filepath.Base(outName)
		}
		runReq.OutputPath = filepath.Join(dir, sanitizeOutputImgName(outName, part))

		res, err := sdat.ConvertSdatToImg(ctx, runReq, rep.Report)
		if err != nil {
			return nil, err
		}
		complete = true
		s.logger.Info("sdat", fmt.Sprintf("sdat2img 还原完成: %s (%d 字节)", filepath.Base(res.OutputPath), res.OutputBytes),
			fmt.Sprintf("partition=%s out=%s blocks=%d brotli=%t sha256=%s", res.Partition, res.OutputPath, res.BlocksWritten, res.UsedBrotli, res.SHA256))
		return res, nil
	})
	if err != nil {
		return errResp[string](s.logger, "sdat", err)
	}
	return okResp(taskID)
}

// RunImgToSdat asynchronously encodes a raw `.img` into Android v4 `<partition>.transfer.list` +
// `<partition>.new.dat[.br]` inside a managed `sdat封装-*` directory.
func (s *Service) RunImgToSdat(req sdat.ImgToSdatRequest, outputRoot string) Response[string] {
	s.workspaceMu.RLock()
	defer s.workspaceMu.RUnlock()

	if strings.TrimSpace(req.InputImagePath) == "" {
		return errResp[string](s.logger, "sdat", apperr.New(apperr.CodeInvalidPath, "请选择要封装为 sdat 的原始分区 .img 文件。", ""))
	}

	runReq := req
	if strings.TrimSpace(runReq.Partition) == "" {
		runReq.Partition = inferPartitionNameFromPath(runReq.InputImagePath)
	}
	outRoot := strings.TrimSpace(outputRoot)
	if outRoot == "" {
		outRoot = strings.TrimSpace(runReq.OutputDir)
	}
	if outRoot == "" {
		outRoot = s.settingsMgr.Get().Paths.ProjectsDir
	}

	taskID, err := s.queue.Submit("img_to_sdat", "img2sdat 封装 · "+runReq.Partition, func(ctx context.Context, rep taskqueue.Reporter) (any, error) {
		rep.Report(2, "正在准备 img2sdat 输出目录")
		if err := os.MkdirAll(outRoot, 0o755); err != nil {
			return nil, apperr.Wrap(apperr.CodeInvalidPath, "无法创建 img2sdat 输出根目录。", outRoot, err)
		}
		canonRoot, err := canonicalDir(outRoot)
		if err != nil {
			return nil, err
		}
		dir, err := createReadableDir(canonRoot, "sdat封装", runReq.Partition)
		if err != nil {
			return nil, apperr.Wrap(apperr.CodeImageRepackFailed, "无法创建 img2sdat 受管输出目录。", canonRoot, err)
		}
		canonDir, cErr := canonicalDir(dir)
		if cErr != nil {
			canonDir = dir
		}
		if err := s.recordProjectOutput(canonDir); err != nil {
			_ = os.RemoveAll(dir)
			return nil, err
		}
		complete := false
		defer func() {
			if !complete {
				_ = os.RemoveAll(dir)
				s.removeProjectOutputRecord(canonDir)
			}
		}()

		runReq.OutputDir = dir
		res, err := sdat.ConvertImgToSdat(ctx, runReq, rep.Report)
		if err != nil {
			return nil, err
		}
		complete = true
		s.logger.Info("sdat", fmt.Sprintf("img2sdat 封装完成: %s（非零块 %d/%d）", res.Partition, res.NonZeroBlocks, res.TotalBlocks),
			fmt.Sprintf("list=%s dat=%s br=%s", res.TransferListPath, res.NewDatPath, res.BrotliPath))
		return res, nil
	})
	if err != nil {
		return errResp[string](s.logger, "sdat", err)
	}
	return okResp(taskID)
}
