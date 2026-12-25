package app

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"omniforge/internal/core/apperr"
	"omniforge/internal/core/f2fs"
	"omniforge/internal/core/taskqueue"
)

// InspectF2FSImage parses the F2FS superblock and active checkpoint strictly read-only.
func (s *Service) InspectF2FSImage(imagePath string) Response[f2fs.F2FSInfo] {
	clean := strings.TrimSpace(imagePath)
	if clean == "" {
		return errResp[f2fs.F2FSInfo](s.logger, "f2fs", apperr.New(apperr.CodeInvalidPath, "请选择 F2FS 分区镜像文件。", ""))
	}
	info, err := f2fs.InspectF2FS(clean)
	if err != nil {
		return errResp[f2fs.F2FSInfo](s.logger, "f2fs", err)
	}
	s.logger.Info("f2fs", fmt.Sprintf("F2FS 镜像识别完成: %s", filepath.Base(clean)),
		fmt.Sprintf("label=%s uuid=%s blocks=%d blockSize=%d", info.VolumeLabel, info.UUID, info.BlockCount, info.BlockSize))
	return okResp(info)
}

// ExtractF2FSImage asynchronously extracts readable files from a raw or Sparse F2FS image into `F2FS提取-*`.
func (s *Service) ExtractF2FSImage(imagePath, outputRoot string) Response[string] {
	s.workspaceMu.RLock()
	defer s.workspaceMu.RUnlock()

	cleanSrc := strings.TrimSpace(imagePath)
	if cleanSrc == "" {
		return errResp[string](s.logger, "f2fs", apperr.New(apperr.CodeInvalidPath, "请选择 F2FS 分区镜像文件。", ""))
	}
	outRoot := strings.TrimSpace(outputRoot)
	if outRoot == "" {
		outRoot = s.settingsMgr.Get().Paths.ProjectsDir
	}

	taskID, err := s.queue.Submit("f2fs_extract", "F2FS 只读提取 · "+filepath.Base(cleanSrc), func(ctx context.Context, rep taskqueue.Reporter) (any, error) {
		rep.Report(3, "正在准备 F2FS 只读提取目录")
		if err := os.MkdirAll(outRoot, 0o755); err != nil {
			return nil, apperr.Wrap(apperr.CodeInvalidPath, "无法创建 F2FS 提取根目录。", outRoot, err)
		}
		canonRoot, err := canonicalDir(outRoot)
		if err != nil {
			return nil, err
		}
		base := inferPartitionLabelFromSource(cleanSrc)
		if base == "" {
			base = "f2fs"
		}
		dir, err := createReadableDir(canonRoot, "F2FS提取", base)
		if err != nil {
			return nil, apperr.Wrap(apperr.CodeImageUnpackFailed, "无法创建 F2FS 提取受管目录。", canonRoot, err)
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

		res, err := f2fs.ExtractF2FS(ctx, cleanSrc, dir, rep.Report)
		if err != nil {
			return nil, err
		}
		if rawReport, jErr := json.MarshalIndent(res, "", "  "); jErr == nil {
			_ = os.WriteFile(filepath.Join(dir, "f2fs-extract-report.json"), rawReport, 0o644)
		}
		complete = true
		s.logger.Info("f2fs", fmt.Sprintf("F2FS 只读提取完成: %s（%d 文件 / %d 目录 / %d 符号链接）",
			filepath.Base(cleanSrc), res.FilesExtracted, res.DirsExtracted, res.SymlinksExtracted),
			fmt.Sprintf("out=%s bytes=%d", res.OutputDir, res.BytesExtracted))
		return res, nil
	})
	if err != nil {
		return errResp[string](s.logger, "f2fs", err)
	}
	return okResp(taskID)
}

// ConvertPartitionFilesystem repacks an unpacked partition worktree into the requested target
// filesystem ("ext4" or "erofs"), enabling lossless EROFS <-> ext4 cross-FS conversion while
// preserving original fs_config / file_contexts / symlinks and reminding the user to patch fstab.
func (s *Service) ConvertPartitionFilesystem(workTree, targetFS string, ext4Req Ext4RepackOptions, erofsReq ErofsRepackOptions) Response[string] {
	cleanWork := strings.TrimSpace(workTree)
	if cleanWork == "" {
		return errResp[string](s.logger, "crossfs", apperr.New(apperr.CodeInvalidPath, "请选择已解包的分区工作目录。", ""))
	}
	target := strings.ToLower(strings.TrimSpace(targetFS))
	switch target {
	case "ext4":
		ext4Req.WorkTree = cleanWork
		ext4Req.AllowCrossFS = true
		s.logger.Warn("crossfs", "", "即将执行跨文件系统打包为 ext4：刷入前请务必在 vendor_boot / vendor 的 fstab 中同步将对应分区挂载类型改为 ext4。", cleanWork)
		return s.RepackExt4WithOptions(ext4Req)
	case "erofs":
		erofsReq.WorkTree = cleanWork
		erofsReq.AllowCrossFS = true
		s.logger.Warn("crossfs", "", "即将执行跨文件系统打包为 EROFS：刷入前请务必在 vendor_boot / vendor 的 fstab 中同步将对应分区挂载类型改为 erofs 并移除不兼容参数。", cleanWork)
		return s.RepackErofsWithOptions(erofsReq)
	default:
		return errResp[string](s.logger, "crossfs", apperr.New(apperr.CodeUnsupportedFormat,
			fmt.Sprintf("不支持的跨文件系统转换目标：%q（仅支持 ext4 或 erofs）。", targetFS), targetFS))
	}
}
