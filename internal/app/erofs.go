package app

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"

	wailsruntime "github.com/wailsapp/wails/v2/pkg/runtime"

	"omniforge/internal/core/apperr"
	"omniforge/internal/core/erofslab"
	"omniforge/internal/core/fsctx"
	"omniforge/internal/core/imgengine"
	"omniforge/internal/core/taskqueue"
)

type erofsExport struct {
	erofslab.ProjectRepackResult
	OutputDir  string `json:"outputDir"`
	ReportDir  string `json:"reportDir"`
	ReportPath string `json:"reportPath"`
}

type ErofsRepackOptions struct {
	WorkTree         string `json:"workTree"`
	OutputSparseMode string `json:"outputSparseMode"` // "keep", "raw", "sparse"
	Compressor       string `json:"compressor"`       // "", "none", "lz4", "lz4hc,9", "lzma", "zstd"
	PClusterBytes    uint32 `json:"pclusterBytes"`    // 0 (keep), 4096, 8192, 16384, 32768, 65536
	OutputFileName   string `json:"outputFileName"`   // Optional; defaults to <partition>.img
	AllowCrossFS     bool   `json:"allowCrossFs,omitempty"`
}

type BatchUnpackItem struct {
	SourcePath    string `json:"sourcePath"`
	PartitionName string `json:"partitionName,omitempty"`
	Filesystem    string `json:"filesystem,omitempty"`
	ProjectDir    string `json:"projectDir,omitempty"`
	WorkTreeDir   string `json:"workTreeDir,omitempty"`
	ContextDir    string `json:"contextDir,omitempty"`
	FileCount     int    `json:"fileCount,omitempty"`
	Status        string `json:"status"` // "succeeded" | "failed"
	ErrorMessage  string `json:"errorMessage,omitempty"`
}

type BatchUnpackResult struct {
	Total     int               `json:"total"`
	Succeeded int               `json:"succeeded"`
	Failed    int               `json:"failed"`
	Items     []BatchUnpackItem `json:"items"`
}

func sanitizeOutputImgName(raw, fallbackPartition string) string {
	name := strings.TrimSpace(raw)
	if name == "" {
		part := strings.TrimSpace(fallbackPartition)
		if part == "" {
			return "partition.img"
		}
		name = part + ".img"
	}
	name = filepath.Base(name)
	name = strings.NewReplacer(":", "_", "/", "_", "\\", "_", "*", "_", "?", "_", "\"", "_", "<", "_", ">", "_", "|", "_").Replace(name)
	if name == "" || name == "." || name == ".." {
		return "partition.img"
	}
	if !strings.HasSuffix(strings.ToLower(name), ".img") {
		name += ".img"
	}
	return name
}

func (s *Service) RepackErofs(workTree string) Response[string] {
	return s.repackErofsInternal(ErofsRepackOptions{WorkTree: workTree, OutputFileName: "partition.img"})
}

func (s *Service) RepackErofsWithOptions(req ErofsRepackOptions) Response[string] {
	return s.repackErofsInternal(req)
}

func (s *Service) repackErofsInternal(req ErofsRepackOptions) Response[string] {
	s.workspaceMu.RLock()
	defer s.workspaceMu.RUnlock()
	project, err := s.resolvePartitionProject(req.WorkTree)
	if err != nil {
		return errResp[string](s.logger, "erofs", err)
	}
	cfg := s.settingsMgr.Get()
	id, err := s.queue.Submit("erofs_repack", "回打包 EROFS · "+filepath.Base(project.Dir), func(ctx context.Context, rep taskqueue.Reporter) (any, error) {
		unlock, lErr := s.lockProjectContext(ctx, project.WorkTree)
		if lErr != nil {
			return nil, lErr
		}
		defer unlock()
		return s.executeErofsRepackLocked(ctx, rep, project, cfg.Paths.ToolsWorkDir, req)
	})
	if err != nil {
		return errResp[string](s.logger, "erofs", err)
	}
	return okResp(id)
}

// executeErofsRepackLocked runs an EROFS repack assuming the caller already holds the project lock for project.WorkTree.
func (s *Service) executeErofsRepackLocked(ctx context.Context, rep taskqueue.Reporter, project partitionProject, toolsWorkDir string, req ErofsRepackOptions) (erofsExport, error) {
	rep.Report(2, "正在加载分区上下文")
	bundle, err := fsctx.Load(project.ContextDir)
	if err != nil {
		return erofsExport{}, err
	}
	if bundle.Meta.FilesystemType != "erofs" && !req.AllowCrossFS {
		return erofsExport{}, apperr.New(apperr.CodeUnsupportedFormat, "请选择 EROFS 解包工程。", project.WorkTree)
	}
	effectiveCtxDir := project.ContextDir
	if bundle.Meta.FilesystemType != "erofs" && req.AllowCrossFS {
		origFS := bundle.Meta.FilesystemType
		// REQ-03: Never silently pick a default EROFS compressor when converting ext4/f2fs -> EROFS.
		detected := imgengine.DetectErofsCompressionSupport(project.WorkTree, "")
		explicitComp, cErr := imgengine.ValidateExplicitErofsCompressor(req.Compressor, detected)
		if cErr != nil {
			return erofsExport{}, cErr
		}
		req.Compressor = explicitComp
		tmpCtxDir, tErr := os.MkdirTemp("", "omniforge-crossfs-erofs-*")
		if tErr != nil {
			return erofsExport{}, apperr.Wrap(apperr.CodeStateSaveFailed, "无法创建跨文件系统临时上下文目录。", project.ContextDir, tErr)
		}
		defer os.RemoveAll(tmpCtxDir)
		bundle.Meta.FilesystemType = "erofs"
		if bundle.Meta.BlockSize == 0 {
			bundle.Meta.BlockSize = 4096
		}
		bundle.Meta.Compressor = explicitComp
		if sErr := bundle.Save(tmpCtxDir); sErr != nil {
			return erofsExport{}, sErr
		}
		effectiveCtxDir = tmpCtxDir
		s.logger.Warn("crossfs", "", fmt.Sprintf("跨文件系统转换（%s -> erofs，压缩算法=%s）：已适配 EROFS 上下文，刷入前请务必同步修改 fstab 挂载类型为 erofs 并移除 ext4 专属挂载标志。", origFS, explicitComp), project.WorkTree)
	}
	dir, reportDir, err := project.reserveRepackDirs("erofs")
	if err != nil {
		return erofsExport{}, err
	}
	fileName := sanitizeOutputImgName(req.OutputFileName, bundle.Meta.PartitionName)
	output := filepath.Join(dir, fileName)
	reportPath := filepath.Join(reportDir, "erofs-repack-report.json")
	complete := false
	defer func() {
		if !complete {
			_ = os.Remove(output)
			_ = os.Remove(reportPath)
			if reportDir != dir {
				_ = os.Remove(reportDir)
			}
			_ = os.Remove(dir)
		}
	}()
	result, err := s.lab.RepackProject(ctx, erofslab.ProjectRequest{
		WorkTreeDir: project.WorkTree, ContextDir: effectiveCtxDir,
		OutputImagePath: output, ToolsWorkDir: toolsWorkDir,
		OutputSparseMode:   req.OutputSparseMode,
		CompressorOverride: req.Compressor,
		PClusterOverride:   req.PClusterBytes,
	}, rep.Report)
	if err != nil {
		return erofsExport{}, err
	}
	if err := ctx.Err(); err != nil {
		return erofsExport{}, err
	}
	export := erofsExport{
		ProjectRepackResult: result, OutputDir: dir, ReportDir: reportDir, ReportPath: reportPath,
	}
	data, err := json.MarshalIndent(export, "", "  ")
	if err != nil {
		return erofsExport{}, err
	}
	if err := os.WriteFile(reportPath, data, 0644); err != nil {
		return erofsExport{}, apperr.Wrap(apperr.CodeStateSaveFailed, "无法保存 EROFS 回打包报告。", reportPath, err)
	}
	complete = true
	s.logger.Info("erofs", "EROFS 回打包与解回对账通过", fmt.Sprintf("work=%s out=%s compressor=%s sparse=%t sha256=%s", project.WorkTree, output, result.Outcome.Compressor, result.Sparse, result.Outcome.ImageSHA256))
	return export, nil
}

func (s *Service) PickImageFilesMulti() Response[[]string] {
	ctx := s.wailsCtx()
	if ctx == nil {
		return errResp[[]string](s.logger, "gui", apperr.New(apperr.CodeInternalError, "桌面窗口尚未就绪。", ""))
	}
	files, err := wailsruntime.OpenMultipleFilesDialog(ctx, wailsruntime.OpenDialogOptions{
		Title: "选择要解包的分区镜像（支持多选）",
		Filters: []wailsruntime.FileFilter{
			{DisplayName: "安卓分区镜像 (*.img;*.erofs;*.bin;*.raw)", Pattern: "*.img;*.erofs;*.bin;*.raw"},
			{DisplayName: "全部文件", Pattern: "*.*"},
		},
	})
	if err != nil {
		return errResp[[]string](s.logger, "gui", apperr.Wrap(apperr.CodeInvalidPath, "打开多选文件对话框失败。", "", err))
	}
	return okResp(files)
}

func (s *Service) InspectPartitionImageQuick(source string) Response[imgengine.ImageSummary] {
	clean := strings.TrimSpace(source)
	if clean == "" {
		return errResp[imgengine.ImageSummary](s.logger, "imgengine", apperr.New(apperr.CodeInvalidPath, "请选择分区镜像。", ""))
	}
	summary, err := imgengine.InspectImage(clean)
	if err != nil {
		return errResp[imgengine.ImageSummary](s.logger, "imgengine", err)
	}
	s.logger.Info("imgengine", "极速镜像识别完成: "+filepath.Base(clean),
		fmt.Sprintf("fs=%s sparse=%t fileBytes=%d logicalBytes=%d block=%d compressed=%t label=%s",
			summary.Filesystem, summary.IsSparse, summary.FileBytes, summary.LogicalBytes, summary.BlockSize, summary.IsCompressed, summary.VolumeLabel))
	return okResp(summary)
}

func (s *Service) UnpackPartitionsBatch(sources []string, outputRoot string) Response[string] {
	cleanList := make([]string, 0, len(sources))
	seen := make(map[string]bool)
	for _, raw := range sources {
		p := strings.TrimSpace(raw)
		if p == "" {
			continue
		}
		k := pathIdentity(p)
		if seen[k] {
			continue
		}
		seen[k] = true
		cleanList = append(cleanList, p)
	}
	if len(cleanList) == 0 {
		return errResp[string](s.logger, "imgengine", apperr.New(apperr.CodeInvalidPath, "请至少选择一个分区镜像文件。", ""))
	}
	if len(cleanList) == 1 {
		return s.UnpackPartitionTo(cleanList[0], outputRoot)
	}
	s.workspaceMu.RLock()
	defer s.workspaceMu.RUnlock()
	paths := s.settingsMgr.Get().Paths
	if strings.TrimSpace(outputRoot) == "" {
		outputRoot = paths.ProjectsDir
	}
	id, err := s.queue.Submit("partition_unpack_batch", fmt.Sprintf("批量解包 %d 个分区镜像", len(cleanList)), func(ctx context.Context, rep taskqueue.Reporter) (any, error) {
		items := make([]BatchUnpackItem, len(cleanList))
		perItemPct := make([]float64, len(cleanList))
		workers := boundedParallelWorkers(len(cleanList))

		jobCh := make(chan int, len(cleanList))
		for idx := range cleanList {
			jobCh <- idx
		}
		close(jobCh)

		var mu sync.Mutex
		var succeeded, failed, completed int

		reportOverall := func(stage string) {
			var sum float64
			for _, p := range perItemPct {
				sum += p
			}
			rep.Report(sum/float64(len(cleanList)), stage)
		}

		rep.Report(0, fmt.Sprintf("正在以 %d 路并发批量解包 %d 个分区镜像", workers, len(cleanList)))

		var wg sync.WaitGroup
		for w := 0; w < workers; w++ {
			wg.Add(1)
			go func() {
				defer wg.Done()
				for idx := range jobCh {
					if ctx.Err() != nil {
						return
					}
					src := cleanList[idx]
					baseName := filepath.Base(src)
					project, err := s.newPartitionProjectNamed(outputRoot, inferPartitionLabelFromSource(src))
					if err != nil {
						pub := apperr.ToPublic(err)
						mu.Lock()
						failed++
						completed++
						perItemPct[idx] = 100
						items[idx] = BatchUnpackItem{SourcePath: src, Status: "failed", ErrorMessage: pub.UserMessage}
						reportOverall(fmt.Sprintf("[%d/%d] %s 解包失败", completed, len(cleanList), baseName))
						mu.Unlock()
						continue
					}
					unpacked, err := s.images.UnpackImage(ctx, imgengine.UnpackRequest{
						ImagePath: src, WorkTreeDir: project.WorkTree,
						ContextDir: project.ContextDir, ToolsWorkDir: paths.ToolsWorkDir, TempDir: project.Dir,
					}, func(subPct float64, stage string) {
						mu.Lock()
						if subPct > perItemPct[idx] {
							perItemPct[idx] = subPct
						}
						reportOverall(fmt.Sprintf("[%d/%d] %s · %s", completed, len(cleanList), baseName, stage))
						mu.Unlock()
					})
					if err != nil {
						discardNewPartitionProject(project)
						if ctx.Err() != nil {
							return
						}
						pub := apperr.ToPublic(err)
						mu.Lock()
						failed++
						completed++
						perItemPct[idx] = 100
						items[idx] = BatchUnpackItem{SourcePath: src, Status: "failed", ErrorMessage: pub.UserMessage}
						reportOverall(fmt.Sprintf("[%d/%d] %s 解包失败", completed, len(cleanList), baseName))
						mu.Unlock()
						continue
					}
					if err := project.register(); err != nil {
						discardNewPartitionProject(project)
						pub := apperr.ToPublic(err)
						mu.Lock()
						failed++
						completed++
						perItemPct[idx] = 100
						items[idx] = BatchUnpackItem{SourcePath: src, Status: "failed", ErrorMessage: pub.UserMessage}
						reportOverall(fmt.Sprintf("[%d/%d] %s 登记失败", completed, len(cleanList), baseName))
						mu.Unlock()
						continue
					}
					mu.Lock()
					succeeded++
					completed++
					perItemPct[idx] = 100
					items[idx] = BatchUnpackItem{
						SourcePath:    src,
						PartitionName: unpacked.PartitionName,
						Filesystem:    unpacked.Filesystem,
						ProjectDir:    project.Dir,
						WorkTreeDir:   unpacked.WorkTreeDir,
						ContextDir:    unpacked.ContextDir,
						FileCount:     unpacked.FileCount,
						Status:        "succeeded",
					}
					reportOverall(fmt.Sprintf("[%d/%d] 已完成 %s", completed, len(cleanList), baseName))
					mu.Unlock()
				}
			}()
		}
		wg.Wait()
		if err := ctx.Err(); err != nil {
			return nil, apperr.Wrap(apperr.CodeTaskCancelled, "批量解包已取消。", "", err)
		}
		res := BatchUnpackResult{
			Total:     len(cleanList),
			Succeeded: succeeded,
			Failed:    failed,
			Items:     items,
		}
		if res.Succeeded == 0 && res.Failed > 0 {
			return res, apperr.New(apperr.CodeImageUnpackFailed, fmt.Sprintf("批量解包全部失败（成功 0 / 失败 %d），请检查输入镜像格式与完整性。", res.Failed), "")
		}
		rep.Report(100, fmt.Sprintf("批量解包完成：成功 %d / 失败 %d", res.Succeeded, res.Failed))
		return res, nil
	})
	if err != nil {
		return errResp[string](s.logger, "imgengine", err)
	}
	return okResp(id)
}

func (s *Service) PickImageToolFile(tool bool) Response[string] {
	ctx := s.wailsCtx()
	if ctx == nil {
		return errResp[string](s.logger, "gui", apperr.New(apperr.CodeInternalError, "桌面窗口尚未就绪。", ""))
	}
	title, pattern := "选择分区镜像", "*.img;*.erofs;*.bin;*.raw"
	if tool {
		title, pattern = "选择 MinGW 版 mkfs.erofs", "*.exe"
	}
	file, err := wailsruntime.OpenFileDialog(ctx, wailsruntime.OpenDialogOptions{Title: title, Filters: []wailsruntime.FileFilter{
		{DisplayName: title, Pattern: pattern}, {DisplayName: "全部文件", Pattern: "*.*"},
	}})
	if err != nil {
		return errResp[string](s.logger, "gui", apperr.Wrap(apperr.CodeInvalidPath, "选择实验文件失败。", title, err))
	}
	return okResp(file)
}

func (s *Service) RunErofsExperiment(source, tarTool string, sample bool) Response[string] {
	s.workspaceMu.RLock()
	defer s.workspaceMu.RUnlock()
	if !sample && strings.TrimSpace(source) == "" {
		return errResp[string](s.logger, "erofslab", apperr.New(apperr.CodeInvalidPath, "请选择 EROFS 分区镜像。", ""))
	}
	paths := s.settingsMgr.Get().Paths
	title := "EROFS 验证 · " + filepath.Base(source)
	if sample {
		title = "EROFS 验证 · 内置合成样本"
	}
	id, err := s.queue.Submit("erofs_experiment", title, func(ctx context.Context, rep taskqueue.Reporter) (any, error) {
		if err := os.MkdirAll(paths.ProjectsDir, 0755); err != nil {
			return nil, err
		}
		canonRoot, err := canonicalDir(paths.ProjectsDir)
		if err != nil {
			return nil, err
		}
		label := "内置样本"
		if !sample {
			label = inferPartitionLabelFromSource(source)
		}
		run, err := createReadableDir(canonRoot, "EROFS", label)
		if err != nil {
			return nil, err
		}
		canonRun, cErr := canonicalDir(run)
		if cErr != nil {
			canonRun = run
		}
		if err := s.recordProjectOutput(canonRun); err != nil {
			_ = os.RemoveAll(run)
			return nil, err
		}
		completed := false
		defer func() {
			if !completed {
				_ = os.RemoveAll(run)
				s.removeProjectOutputRecord(canonRun)
			}
		}()
		if sample {
			rep.Report(1, "正在生成内置合成样本")
			source, err = s.lab.GenerateSampleErofsImage(ctx, filepath.Join(run, "内置测试样本_erofs.img"), paths.ToolsWorkDir)
			if err != nil {
				return nil, err
			}
		}
		res, err := s.lab.RunThreeRouteExperiment(ctx, erofslab.ExperimentRequest{
			SourceImagePath: source, OutputDir: filepath.Join(run, "实验结果"), ToolsWorkDir: paths.ToolsWorkDir, MinGWMkfsBinary: tarTool,
		}, rep.Report)
		if err != nil {
			return nil, err
		}
		completed = true
		return res, nil
	})
	if err != nil {
		return errResp[string](s.logger, "erofslab", err)
	}
	return okResp(id)
}

func (s *Service) UnpackPartition(source string) Response[string] {
	return s.UnpackPartitionTo(source, "")
}

func (s *Service) UnpackPartitionTo(source, outputRoot string) Response[string] {
	s.workspaceMu.RLock()
	defer s.workspaceMu.RUnlock()
	if strings.TrimSpace(source) == "" {
		return errResp[string](s.logger, "imgengine", apperr.New(apperr.CodeInvalidPath, "请选择分区镜像。", ""))
	}
	paths := s.settingsMgr.Get().Paths
	if strings.TrimSpace(outputRoot) == "" {
		outputRoot = paths.ProjectsDir
	}
	id, err := s.queue.Submit("partition_unpack", "解包 · "+filepath.Base(source), func(ctx context.Context, rep taskqueue.Reporter) (any, error) {
		project, err := s.newPartitionProjectNamed(outputRoot, inferPartitionLabelFromSource(source))
		if err != nil {
			return nil, err
		}
		complete := false
		defer func() {
			if !complete {
				discardNewPartitionProject(project)
			}
		}()
		result, err := s.images.UnpackImage(ctx, imgengine.UnpackRequest{
			ImagePath: source, WorkTreeDir: project.WorkTree,
			ContextDir: project.ContextDir, ToolsWorkDir: paths.ToolsWorkDir, TempDir: project.Dir,
		}, rep.Report)
		if err != nil {
			return nil, err
		}
		if err := project.register(); err != nil {
			return nil, apperr.Wrap(apperr.CodeStateSaveFailed, "无法将工程登记到程序数据目录。", project.StateDir, err)
		}
		result.ProjectDir = project.Dir
		complete = true
		return result, nil
	})
	if err != nil {
		return errResp[string](s.logger, "imgengine", err)
	}
	return okResp(id)
}
