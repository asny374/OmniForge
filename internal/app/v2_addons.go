package app

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	wailsruntime "github.com/wailsapp/wails/v2/pkg/runtime"

	"omniforge/internal/core/apperr"
	"omniforge/internal/core/avb"
	"omniforge/internal/core/bootimg"
	"omniforge/internal/core/debloat"
	"omniforge/internal/core/forceadb"
	"omniforge/internal/core/fsctx"
	"omniforge/internal/core/imgengine"
	"omniforge/internal/core/payload"
	"omniforge/internal/core/preflight"
	"omniforge/internal/core/romdiff"
	"omniforge/internal/core/semantic"
	"omniforge/internal/core/superimage"
	"omniforge/internal/core/sysinfo"
	"omniforge/internal/core/sysmodule"
	"omniforge/internal/core/taskqueue"
)

// ===== A1: Deep Compare -> Export Module / Porting Rules =====

func (s *Service) ExportCompareDiffToModule(
	mode, left, right string,
	selectedPaths []string,
	outputDir, moduleName string,
) Response[romdiff.ModuleExportResult] {
	if strings.TrimSpace(outputDir) == "" {
		outputDir = s.settingsMgr.Get().Paths.ProjectsDir
	}
	res, err := romdiff.ExportDiffToModuleZIP(context.Background(), mode, left, right, selectedPaths, outputDir, moduleName)
	if err != nil {
		return errResp[romdiff.ModuleExportResult](s.logger, "compare", err)
	}
	s.logger.Info("compare", res.Summary, "zip="+res.ZipPath)
	return okResp(res)
}

func (s *Service) BuildComparePortingRules(
	mode, left, right string,
	selectedPaths []string,
) Response[romdiff.PortingRuleBundle] {
	res, err := romdiff.BuildPortingRulesFromDiff(context.Background(), mode, left, right, selectedPaths)
	if err != nil {
		return errResp[romdiff.PortingRuleBundle](s.logger, "compare", err)
	}
	return okResp(res)
}

// ===== A3: One-Click Slim & Repack =====

func (s *Service) RunWorkTreeSlimAndRepack(workTree string, relPaths []string) Response[string] {
	s.workspaceMu.RLock()
	defer s.workspaceMu.RUnlock()
	if strings.TrimSpace(workTree) == "" {
		return errResp[string](s.logger, "debloat", apperr.New(apperr.CodeInvalidPath, "请先选择已解包分区目录。", ""))
	}
	if len(relPaths) == 0 {
		return errResp[string](s.logger, "debloat", apperr.New(apperr.CodeInvalidPath, "请至少勾选一项预装应用再执行纯瘦身重打。", ""))
	}
	proj, err := s.resolvePartitionProject(workTree)
	if err != nil {
		return errResp[string](s.logger, "debloat", err)
	}
	bundle, bErr := fsctx.Load(proj.ContextDir)
	if bErr != nil {
		return errResp[string](s.logger, "debloat", bErr)
	}
	partName := bundle.Meta.PartitionName
	fsType := strings.ToLower(strings.TrimSpace(bundle.Meta.FilesystemType))
	if fsType != "erofs" && fsType != "ext4" {
		return errResp[string](s.logger, "debloat", apperr.New(apperr.CodeUnsupportedFormat,
			fmt.Sprintf("当前分区文件系统为 %q，纯瘦身回打包仅支持 ext4 或 erofs 分区。", fsType), proj.WorkTree))
	}
	projKey := projectLockKey(proj.WorkTree)
	cfg := s.settingsMgr.Get()

	s.slimRunMu.Lock()
	if s.activeSlimWorkTrees == nil {
		s.activeSlimWorkTrees = make(map[string]string)
	}
	if _, busy := s.activeSlimWorkTrees[projKey]; busy {
		s.slimRunMu.Unlock()
		return errResp[string](s.logger, "debloat", apperr.New(apperr.CodeBlocked, "该工程已有纯瘦身重打任务正在执行，请等待完成后再提交。", proj.WorkTree))
	}
	s.activeSlimWorkTrees[projKey] = ""
	s.slimRunMu.Unlock()

	releaseSlim := func(taskID string) {
		s.slimRunMu.Lock()
		if cur, ok := s.activeSlimWorkTrees[projKey]; ok && (taskID == "" || cur == taskID || cur == "") {
			delete(s.activeSlimWorkTrees, projKey)
		}
		s.slimRunMu.Unlock()
	}

	id, err := s.queue.SubmitWithHooks("slim_repack", "纯瘦身重打 · "+partName, func(ctx context.Context, rep taskqueue.Reporter) (any, error) {
		// Hold the project lock continuously from debloat removal through inline repack completion
		// so no concurrent editor/task can mutate the worktree mid-operation, and run repack inline
		// so we never submit a child task onto the same bounded worker pool (zero deadlock).
		unlock, lErr := s.lockProjectContext(ctx, proj.WorkTree)
		if lErr != nil {
			return nil, lErr
		}
		defer unlock()

		rep.Report(15, fmt.Sprintf("正在按清单精简 %d 项预装应用…", len(relPaths)))
		rmRes, rErr := debloat.RemoveFromWorkTree(ctx, proj.WorkTree, partName, relPaths)
		if rErr != nil {
			return nil, rErr
		}
		rep.Report(45, fmt.Sprintf("精简完成（释放 %s），正在原格式回打包 %s…",
			sysinfo.FormatBytesHuman(uint64(max(int64(0), rmRes.FreedBytes))), strings.ToUpper(fsType)))

		subRep := scaledTaskReporter{parent: rep, minPct: 45, maxPct: 98}
		var outImgPath, outDir string
		if fsType == "erofs" {
			exp, pErr := s.executeErofsRepackLocked(ctx, subRep, proj, cfg.Paths.ToolsWorkDir, ErofsRepackOptions{
				WorkTree:         proj.WorkTree,
				OutputSparseMode: "keep",
				OutputFileName:   partName + ".img",
			})
			if pErr != nil {
				return nil, pErr
			}
			outImgPath = exp.Outcome.ImagePath
			outDir = exp.OutputDir
		} else {
			exp, pErr := s.executeExt4RepackLocked(ctx, subRep, proj, cfg.Paths.ToolsWorkDir, Ext4RepackOptions{
				WorkTree:         proj.WorkTree,
				OutputSparseMode: "keep",
				SizeMode:         "keep",
				OutputFileName:   partName + ".img",
			})
			if pErr != nil {
				return nil, pErr
			}
			outImgPath = exp.ImagePath
			outDir = exp.OutputDir
		}
		rep.Report(100, fmt.Sprintf("已精简 %d 项并完成回打包", rmRes.RemovedCount))
		return map[string]any{
			"partition":    partName,
			"filesystem":   fsType,
			"removedCount": rmRes.RemovedCount,
			"freedBytes":   rmRes.FreedBytes,
			"imagePath":    outImgPath,
			"outputDir":    outDir,
			"summary": fmt.Sprintf("已精简 %d 项（释放 %s）并完成 %s 回打包（%s.img）",
				rmRes.RemovedCount, sysinfo.FormatBytesHuman(uint64(max(int64(0), rmRes.FreedBytes))), strings.ToUpper(fsType), partName),
		}, nil
	}, taskqueue.SubmitHooks{
		OnBeforeEnqueue: func(taskID string) {
			s.slimRunMu.Lock()
			s.activeSlimWorkTrees[projKey] = taskID
			s.slimRunMu.Unlock()
		},
		OnDone: func(taskID string, _ taskqueue.Status) {
			releaseSlim(taskID)
		},
	})
	if err != nil {
		releaseSlim("")
		return errResp[string](s.logger, "debloat", err)
	}
	return okResp(id)
}

type scaledTaskReporter struct {
	parent taskqueue.Reporter
	minPct float64
	maxPct float64
}

func (r scaledTaskReporter) Report(percent float64, stageText string) {
	if r.parent == nil {
		return
	}
	if percent < 0 {
		percent = 0
	}
	if percent > 100 {
		percent = 100
	}
	scaled := r.minPct + (r.maxPct-r.minPct)*(percent/100.0)
	r.parent.Report(scaled, stageText)
}

// ===== A4: Payload SHA-256 & Incremental Dependency Manifest Export =====

func (s *Service) ExportPayloadManifestDialog(inputPath string) Response[string] {
	if strings.TrimSpace(inputPath) == "" {
		return errResp[string](s.logger, "payload", apperr.New(apperr.CodeInvalidPath, "请先选择并体检 payload.bin 或 OTA ZIP。", ""))
	}
	insp, err := payload.Inspect(context.Background(), inputPath)
	if err != nil {
		return errResp[string](s.logger, "payload", err)
	}
	ctx := s.wailsCtx()
	if ctx == nil {
		return errResp[string](s.logger, "payload", apperr.New(apperr.CodeInternalError, "桌面窗口尚未就绪。", ""))
	}
	dst, err := wailsruntime.SaveFileDialog(ctx, wailsruntime.SaveDialogOptions{
		Title:           "导出 Payload 分区 SHA-256 与增量预检清单",
		DefaultFilename: fmt.Sprintf("payload-manifest-%s.md", time.Now().Format("20060102-150405")),
		Filters:         []wailsruntime.FileFilter{{DisplayName: "Markdown (*.md)", Pattern: "*.md"}},
	})
	if err != nil {
		return errResp[string](s.logger, "payload", err)
	}
	if strings.TrimSpace(dst) == "" {
		return okResp("")
	}
	var sb strings.Builder
	sb.WriteString("# OmniForge Payload 分区校验与增量预检清单\n\n")
	fmt.Fprintf(&sb, "- 源文件：`%s`\n", insp.InputPath)
	fmt.Fprintf(&sb, "- 格式版本：v%d（minor=%d · 块大小 %d B）\n", insp.FormatVersion, insp.MinorVersion, insp.BlockSize)
	fmt.Fprintf(&sb, "- 安全补丁：`%s`\n", insp.SecurityPatchLevel)
	if insp.IsIncremental {
		sb.WriteString("- **⚠️ 增量 OTA 包提示**：该包包含差分操作（SOURCE_COPY / BSDIFF / PUFFDIFF），不能直接从零提取完整镜像，必须先提供对应基线版本的源分区镜像。\n")
	} else {
		sb.WriteString("- **全量 OTA 包**：可直接离线提取全部独立分区镜像。\n")
	}
	sb.WriteString("\n| 分区名 | 大小 | 操作数 | 编码 | 声明 SHA-256 |\n| --- | --- | --- | --- | --- |\n")
	for _, p := range insp.Partitions {
		fmt.Fprintf(&sb, "| %s | %s | %d | %s | `%s` |\n",
			p.Name, sysinfo.FormatBytesHuman(p.SizeBytes), p.OpCount, strings.Join(p.Codecs, ","), p.DeclaredSHA256)
	}
	if err := os.WriteFile(dst, []byte(sb.String()), 0o644); err != nil {
		return errResp[string](s.logger, "payload", err)
	}
	return okResp(dst)
}

// ===== B1: Repack Size Delta + Super Space Simulation =====

type SuperFitSimulation struct {
	PartitionName   string `json:"partitionName"`
	OriginalBytes   int64  `json:"originalBytes"`
	RepackedBytes   int64  `json:"repackedBytes"`
	DeltaBytes      int64  `json:"deltaBytes"`
	SuperTotalBytes int64  `json:"superTotalBytes"`
	SuperUsedAfter  int64  `json:"superUsedAfter"`
	SuperFreeAfter  int64  `json:"superFreeAfter"`
	WillOverflow    bool   `json:"willOverflow"`
	RecommendErofs  bool   `json:"recommendErofs"`
	Summary         string `json:"summary"`
}

func (s *Service) SimulateSuperFit(repackedImgPath, partitionName, superPath string) Response[SuperFitSimulation] {
	st, err := os.Stat(repackedImgPath)
	if err != nil {
		return errResp[SuperFitSimulation](s.logger, "super", apperr.Wrap(apperr.CodeFileNotFound, "找不到回打包产物镜像。", repackedImgPath, err))
	}
	repackedSz := st.Size()
	if sum, iErr := imgengine.InspectImage(repackedImgPath); iErr == nil && sum.LogicalBytes > 0 {
		repackedSz = sum.LogicalBytes
	}
	sim := SuperFitSimulation{
		PartitionName: partitionName,
		RepackedBytes: repackedSz,
	}
	if strings.TrimSpace(superPath) != "" {
		img, lErr := superimage.Open(context.Background(), superPath, 0)
		if lErr != nil {
			return errResp[SuperFitSimulation](s.logger, "super",
				apperr.Wrap(apperr.CodeCorruptedInput, "无法解析所选 super.img 元数据，请确认选择了有效的动态分区 super 镜像。", superPath, lErr))
		}
		layout := img.Layout
		_ = img.Close()

		var totalCap int64
		for _, dev := range layout.Devices {
			usable := int64(dev.SizeBytes) - int64(dev.FirstSector)*512
			if usable > 0 {
				totalCap += usable
			} else {
				totalCap += int64(dev.SizeBytes)
			}
		}
		if totalCap == 0 {
			totalCap = layout.LogicalBytes
		}

		targetNorm := strings.TrimSuffix(strings.TrimSuffix(strings.ToLower(strings.TrimSpace(partitionName)), "_a"), "_b")
		// Prefer matching non-empty / active slot partition once (never double-count system_a + 0-byte system_b)
		matchedIdx := -1
		for i, p := range layout.Partitions {
			pNorm := strings.TrimSuffix(strings.TrimSuffix(strings.ToLower(p.Name), "_a"), "_b")
			if pNorm == targetNorm {
				if matchedIdx < 0 || (layout.Partitions[matchedIdx].SizeBytes == 0 && p.SizeBytes > 0) {
					matchedIdx = i
				}
			}
		}

		var used int64
		targetGroup := ""
		groupUsed := make(map[string]int64)
		for i, p := range layout.Partitions {
			sz := p.SizeBytes
			if i == matchedIdx {
				sim.OriginalBytes = p.SizeBytes
				targetGroup = p.Group
				sz = repackedSz
			}
			used += sz
			if p.Group != "" {
				groupUsed[p.Group] += sz
			}
		}
		if matchedIdx < 0 {
			used += repackedSz
		}

		// Also respect target group's MaximumBytes (critical on A/B super partitions!)
		effectiveCap := totalCap
		effectiveUsed := used
		if targetGroup != "" {
			for _, g := range layout.Groups {
				if g.Name == targetGroup && g.MaximumBytes > 0 {
					if int64(g.MaximumBytes) < effectiveCap {
						effectiveCap = int64(g.MaximumBytes)
						effectiveUsed = groupUsed[targetGroup]
					}
					break
				}
			}
		}

		sim.SuperTotalBytes = effectiveCap
		sim.SuperUsedAfter = effectiveUsed
		sim.SuperFreeAfter = effectiveCap - effectiveUsed
		sim.DeltaBytes = repackedSz - sim.OriginalBytes
		sim.WillOverflow = effectiveCap > 0 && effectiveUsed > effectiveCap
		sim.RecommendErofs = sim.WillOverflow || sim.SuperFreeAfter < (64<<20)
	}
	if sim.WillOverflow {
		sim.Summary = fmt.Sprintf("⚠️ 放入 super.img 将超限 %s！建议改用 EROFS lz4hc,4 或精简预装。",
			sysinfo.FormatBytesHuman(uint64(-sim.SuperFreeAfter)))
	} else if sim.SuperTotalBytes > 0 {
		sim.Summary = fmt.Sprintf("预演通过：放入 super.img 后剩余 %s（分区变化 %+d B）",
			sysinfo.FormatBytesHuman(uint64(max(int64(0), sim.SuperFreeAfter))), sim.DeltaBytes)
	} else {
		sim.Summary = fmt.Sprintf("新镜像逻辑体积：%s（选择 super.img 后可预演总容量）", sysinfo.FormatBytesHuman(uint64(max(int64(0), repackedSz))))
	}
	return okResp(sim)
}

// ===== B2: Cross-FS Auto fstab Fix =====

type CrossFSFstabFixResult struct {
	FstabRootDir string   `json:"fstabRootDir"`
	MatchedFiles []string `json:"matchedFiles"`
	ChangedLines int      `json:"changedLines"`
	Applied      bool     `json:"applied"`
	Summary      string   `json:"summary"`
}

func (s *Service) AutoFixCrossFSFstab(fstabRootDir, partitionName, targetFS string, apply bool) Response[CrossFSFstabFixResult] {
	if strings.TrimSpace(fstabRootDir) == "" {
		return errResp[CrossFSFstabFixResult](s.logger, "fstab", apperr.New(apperr.CodeInvalidPath, "请先选择已解包的 vendor_boot 或 vendor 目录以扫描 fstab。", ""))
	}
	if apply {
		s.workspaceMu.RLock()
		defer s.workspaceMu.RUnlock()
		unlock, writeErr := s.lockProjectForWrite(fstabRootDir)
		if writeErr != nil {
			return errResp[CrossFSFstabFixResult](s.logger, "project", writeErr)
		}
		defer unlock()
	}
	targetFS = strings.ToLower(strings.TrimSpace(targetFS))
	fromFS := "erofs"
	if targetFS == "erofs" {
		fromFS = "ext4"
	} else if targetFS != "ext4" {
		return errResp[CrossFSFstabFixResult](s.logger, "fstab", apperr.New(apperr.CodeInvalidPath, "目标文件系统仅支持 ext4 或 erofs。", targetFS))
	}
	files, err := bootimg.ScanFstabFiles(fstabRootDir)
	if err != nil {
		return errResp[CrossFSFstabFixResult](s.logger, "fstab", err)
	}
	if len(files) == 0 {
		return errResp[CrossFSFstabFixResult](s.logger, "fstab", apperr.New(apperr.CodeFileNotFound, "在指定目录中未扫描到任何 fstab 文件。", fstabRootDir))
	}
	res := CrossFSFstabFixResult{
		FstabRootDir: fstabRootDir,
		MatchedFiles: []string{},
		Applied:      apply,
	}

	// Normalize partition name: strip A/B suffixes; for Android 10+ SAR `system`, match BOTH `/` and `/system`!
	basePart := strings.TrimPrefix(strings.ToLower(strings.TrimSpace(partitionName)), "/")
	basePart = strings.TrimSuffix(strings.TrimSuffix(basePart, "_a"), "_b")
	var targetMounts []string
	if basePart == "system" {
		targetMounts = []string{"/", "/system"}
	} else if basePart != "" {
		targetMounts = []string{"/" + basePart}
	}

	var firstErr error
	res.MatchedFiles = []string{}
	patchedFiles := 0
	for _, f := range files {
		hasMatch := false
		for _, e := range f.Entries {
			if !strings.EqualFold(e.FsType, fromFS) {
				continue
			}
			if len(targetMounts) == 0 {
				hasMatch = true
				break
			}
			for _, m := range targetMounts {
				if strings.EqualFold(e.MountPoint, m) {
					hasMatch = true
					break
				}
			}
		}
		if !hasMatch {
			continue
		}
		res.MatchedFiles = append(res.MatchedFiles, f.RelPath)
		if apply {
			opts := bootimg.FstabPatchOptions{
				ConvertFsFrom:     fromFS,
				ConvertFsTo:       targetFS,
				TargetMountPoints: targetMounts,
			}
			pRes, pErr := bootimg.PatchFstabFile(fstabRootDir, f.RelPath, opts)
			if pErr != nil {
				if firstErr == nil {
					firstErr = pErr
				}
				continue
			}
			if pRes.ChangedLines > 0 {
				patchedFiles++
			}
			res.ChangedLines += pRes.ChangedLines
		}
	}
	if firstErr != nil && res.ChangedLines == 0 {
		return errResp[CrossFSFstabFixResult](s.logger, "fstab", firstErr)
	}

	if apply {
		if res.ChangedLines == 0 {
			res.Summary = fmt.Sprintf("目录 %s 的 %d 个 fstab 文件中未找到 %s (%s) 挂载项，未修改任何文件。",
				filepath.Base(fstabRootDir), len(files), firstNonEmptyStr(basePart, "目标分区"), fromFS)
		} else {
			res.Summary = fmt.Sprintf("已在 %s 联动修补 %d/%d 个 fstab 文件（%s → %s，共更新 %d 行，原文件已生成 .bak）",
				filepath.Base(fstabRootDir), patchedFiles, len(res.MatchedFiles), fromFS, targetFS, res.ChangedLines)
			if firstErr != nil {
				res.Summary += "（部分文件修补失败，详情见日志）"
			}
		}
	} else {
		if len(res.MatchedFiles) == 0 {
			res.Summary = fmt.Sprintf("目录 %s 的 fstab 文件中未检测到 %s (%s) 挂载项。", filepath.Base(fstabRootDir), firstNonEmptyStr(basePart, "目标分区"), fromFS)
		} else {
			res.Summary = fmt.Sprintf("检测到 %d 个 fstab 文件可联动同步 %s → %s（%s）",
				len(res.MatchedFiles), fromFS, targetFS, strings.Join(res.MatchedFiles, ", "))
		}
	}
	return okResp(res)
}

// ===== B3 / B4 / B5: External WorkTree Diff, Boot .ko Modules, DTBO Inspect =====

func (s *Service) DiffWorkTreeExternalChanges(workTree string) Response[imgengine.ExternalWorkTreeDiffReport] {
	proj, err := s.resolvePartitionProject(workTree)
	if err != nil {
		return errResp[imgengine.ExternalWorkTreeDiffReport](s.logger, "imgengine", err)
	}
	rep, err := imgengine.DiffWorkTreeExternal(proj.WorkTree, proj.ContextDir)
	if err != nil {
		return errResp[imgengine.ExternalWorkTreeDiffReport](s.logger, "imgengine", err)
	}
	return okResp(rep)
}

func (s *Service) InspectBootModules(workDir, kernelBanner string) Response[imgengine.BootModulesReport] {
	rep, err := imgengine.InspectBootKernelModules(workDir, kernelBanner)
	if err != nil {
		return errResp[imgengine.BootModulesReport](s.logger, "boot", err)
	}
	return okResp(rep)
}

func (s *Service) PickDTBOFile() Response[string] {
	ctx := s.wailsCtx()
	if ctx == nil {
		return errResp[string](s.logger, "imgengine", apperr.New(apperr.CodeInternalError, "桌面窗口尚未就绪。", ""))
	}
	p, err := wailsruntime.OpenFileDialog(ctx, wailsruntime.OpenDialogOptions{
		Title: "选择 dtbo.img 进行只读体检",
		Filters: []wailsruntime.FileFilter{
			{DisplayName: "DTBO 镜像 (*.img;*.bin)", Pattern: "*.img;*.bin"},
			{DisplayName: "所有文件 (*.*)", Pattern: "*.*"},
		},
	})
	if err != nil {
		return errResp[string](s.logger, "imgengine", err)
	}
	return okResp(p)
}

func (s *Service) InspectDTBOImage(imagePath string) Response[imgengine.DTBOInspection] {
	rep, err := imgengine.InspectDTBO(imagePath)
	if err != nil {
		return errResp[imgengine.DTBOInspection](s.logger, "imgengine", err)
	}
	return okResp(rep)
}

// ===== C1 / C2 / C3 / C4 / C5: Debloat Deps, Prop Presets, BootAnim Builder, Module Tree Preview, Clean Debug =====

func (s *Service) CheckDebloatDependencies(workTree string, selectedRelPaths []string) Response[debloat.DependencyCheckReport] {
	partName := ""
	if proj, pErr := s.resolvePartitionProject(workTree); pErr == nil {
		if bundle, bErr := fsctx.Load(proj.ContextDir); bErr == nil {
			partName = bundle.Meta.PartitionName
		}
	}
	scanRes, err := debloat.ScanWorkTree(context.Background(), workTree, partName)
	if err != nil {
		return errResp[debloat.DependencyCheckReport](s.logger, "debloat", err)
	}
	rep := debloat.CheckRemovalDependencies(workTree, selectedRelPaths, scanRes.Apps)
	return okResp(rep)
}

type PropQuickPreset struct {
	ID          string            `json:"id"`
	Name        string            `json:"name"`
	Category    string            `json:"category"`
	Description string            `json:"description"`
	Props       map[string]string `json:"props"`
}

func (s *Service) ListPropQuickPresets() Response[[]PropQuickPreset] {
	return okResp([]PropQuickPreset{
		{
			ID:          "high_refresh_unlock",
			Name:        "解锁高刷 / 丝滑帧率提示",
			Category:    "显示与流畅",
			Description: "设置常见高刷与渲染提示属性（实际效果视 ROM 框架而定）",
			Props: map[string]string{
				"ro.surface_flinger.use_content_detection_for_refresh_rate": "false",
				"persist.sys.dfps.level":                                    "120",
			},
		},
		{
			ID:          "disable_log_noise",
			Name:        "降低后台冗余调试日志",
			Category:    "省电与精简",
			Description: "减少开机后无关 debug 日志写入开销",
			Props: map[string]string{
				"profiler.force_disable_ulog":    "1",
				"profiler.force_disable_err_rpt": "1",
				"logcat.live":                    "disable",
			},
		},
		{
			ID:          "media_vol_steps",
			Name:        "扩展媒体音量调节阶数 (30 级)",
			Category:    "音频与体验",
			Description: "让媒体音量调节更细腻，避免一格太大或太小",
			Props: map[string]string{
				"ro.config.media_vol_steps":   "30",
				"ro.config.vc_call_vol_steps": "15",
			},
		},
		{
			ID:          "camera_hal3",
			Name:        "启用 Camera2 API / HAL3 标志",
			Category:    "相机与影像",
			Description: "经典相机 HAL3 启用标志，方便使用第三方谷歌相机",
			Props: map[string]string{
				"persist.camera.HAL3.enabled":        "1",
				"persist.vendor.camera.HAL3.enabled": "1",
			},
		},
	})
}

func (s *Service) PickBootAnimSources() Response[[]string] {
	ctx := s.wailsCtx()
	if ctx == nil {
		return errResp[[]string](s.logger, "semantic", apperr.New(apperr.CodeInternalError, "桌面窗口尚未就绪。", ""))
	}
	files, err := wailsruntime.OpenMultipleFilesDialog(ctx, wailsruntime.OpenDialogOptions{
		Title: "选择 1 个 GIF 动图或多张 PNG/JPG 帧图",
		Filters: []wailsruntime.FileFilter{
			{DisplayName: "动画与图片 (*.gif;*.png;*.jpg;*.jpeg)", Pattern: "*.gif;*.png;*.jpg;*.jpeg"},
			{DisplayName: "所有文件 (*.*)", Pattern: "*.*"},
		},
	})
	if err != nil {
		return errResp[[]string](s.logger, "semantic", err)
	}
	return okResp(files)
}

func (s *Service) BuildBootAnimationZIP(req semantic.BootAnimBuildRequest) Response[semantic.BootAnimBuildResult] {
	if strings.TrimSpace(req.OutputDir) == "" {
		req.OutputDir = s.settingsMgr.Get().Paths.ProjectsDir
	}
	res, err := semantic.BuildBootAnimationZIP(req)
	if err != nil {
		return errResp[semantic.BootAnimBuildResult](s.logger, "semantic", err)
	}
	s.logger.Info("semantic", res.Summary, "zip="+res.ZipPath)
	return okResp(res)
}

type ModuleTreePreview struct {
	ModuleID   string   `json:"moduleId"`
	ZipEntries []string `json:"zipEntries"`
	Warnings   []string `json:"warnings,omitempty"`
	Summary    string   `json:"summary"`
}

func (s *Service) PreviewUniversalModuleTree(req sysmodule.UniversalModuleRequest) Response[ModuleTreePreview] {
	entries := []string{
		"META-INF/com/google/android/update-binary",
		"META-INF/com/google/android/updater-script",
		"module.prop",
		"customize.sh",
	}
	var warnings []string
	seenDest := make(map[string]bool)
	part := strings.TrimSpace(req.Partition)
	if part == "" {
		part = "system"
	}
	for _, rel := range req.SelectedRelPaths {
		clean := strings.TrimLeft(filepath.ToSlash(strings.TrimSpace(rel)), "/")
		if clean == "" {
			continue
		}
		if strings.Contains(clean, "..") {
			warnings = append(warnings, "路径含非法上级跳转 (..)，实际打包时将被拦截："+clean)
			continue
		}
		dest := sysmodule.MapModuleDestPath(part, clean)
		if dest == "" {
			warnings = append(warnings, "无法映射有效模块目标路径："+clean)
			continue
		}
		if strings.Contains(dest, "system/system/") {
			warnings = append(warnings, "路径可能存在嵌套重复："+dest)
		}
		if seenDest[dest] {
			warnings = append(warnings, "存在重复目标路径（将自动去重）："+dest)
			continue
		}
		seenDest[dest] = true
		entries = append(entries, dest)
	}
	if len(req.PropOverrides) > 0 {
		entries = append(entries, fmt.Sprintf("system.prop (%d 条属性)", len(req.PropOverrides)))
	}
	for _, rp := range req.ReplacePaths {
		cleanRP := strings.TrimRight(strings.TrimSpace(filepath.ToSlash(rp)), "/")
		if cleanRP == "" {
			continue
		}
		if cleanRP == "/" || strings.Contains(cleanRP, "..") {
			warnings = append(warnings, "危险或无效的 REPLACE 路径："+cleanRP)
			continue
		}
		entries = append(entries, strings.TrimPrefix(cleanRP, "/")+"/.replace")
	}
	modID := strings.TrimSpace(req.ModuleID)
	if modID == "" {
		modID = "omniforge_module"
	} else if strings.ContainsAny(modID, " /\\:*?\"<>|") {
		warnings = append(warnings, "模块 ID 含空格或非法符号，建议仅使用字母、数字、下划线或短横线："+modID)
	}
	return okResp(ModuleTreePreview{
		ModuleID:   modID,
		ZipEntries: entries,
		Warnings:   warnings,
		Summary:    fmt.Sprintf("预计打包 %d 项内容（%d 项路径风险提示）", len(entries), len(warnings)),
	})
}

func (s *Service) ScanWorkTreeDebugFlags(workTree string) Response[forceadb.DebugCleanReport] {
	rep, err := forceadb.ScanOrCleanDebugFlags(workTree, false)
	if err != nil {
		return errResp[forceadb.DebugCleanReport](s.logger, "forceadb", err)
	}
	return okResp(rep)
}

func (s *Service) CleanWorkTreeDebugFlags(workTree string) Response[forceadb.DebugCleanReport] {
	s.workspaceMu.RLock()
	defer s.workspaceMu.RUnlock()
	unlock, writeErr := s.lockProjectForWrite(workTree)
	if writeErr != nil {
		return errResp[forceadb.DebugCleanReport](s.logger, "project", writeErr)
	}
	defer unlock()
	rep, err := forceadb.ScanOrCleanDebugFlags(workTree, true)
	if err != nil {
		return errResp[forceadb.DebugCleanReport](s.logger, "forceadb", err)
	}
	s.logger.Info("forceadb", rep.Summary, "workTree="+workTree)
	return okResp(rep)
}

// ===== D1 / D2 / D3: Pre-Flash Health Audit, AVB Partition Size Guard, Batch AVB Chain Sign =====

func (s *Service) RunPreFlashHealthAudit(req preflight.AuditRequest) Response[preflight.AuditReport] {
	rep := preflight.RunAudit(req)
	s.logger.Info("preflight", rep.Summary, fmt.Sprintf("red=%d yellow=%d green=%d", rep.RedCount, rep.YellowCount, rep.GreenCount))
	return okResp(rep)
}

type AVBSizeGuardResult struct {
	OriginalBytes    int64  `json:"originalBytes"`
	ReplacementBytes int64  `json:"replacementBytes"`
	DeltaBytes       int64  `json:"deltaBytes"`
	Oversized        bool   `json:"oversized"`
	Summary          string `json:"summary"`
}

func (s *Service) CheckAVBPartitionSizeGuard(originalImgPath, replacementImgPath string) Response[AVBSizeGuardResult] {
	origInfo, err := os.Stat(originalImgPath)
	if err != nil {
		return errResp[AVBSizeGuardResult](s.logger, "avb", err)
	}
	repInfo, err := os.Stat(replacementImgPath)
	if err != nil {
		return errResp[AVBSizeGuardResult](s.logger, "avb", err)
	}
	repSz := repInfo.Size()
	if sum, e := imgengine.InspectImage(replacementImgPath); e == nil && sum.LogicalBytes > 0 {
		repSz = sum.LogicalBytes
	}

	// Inspect AVB metadata on originalImgPath to avoid comparing standalone 4KB vbmeta.img against 64MB boot.img!
	if avbInsp, aErr := avb.InspectImage(context.Background(), originalImgPath); aErr == nil {
		if avbInsp.Kind == "vbmeta" {
			// Match replacement partition name against vbmeta hash/hashtree descriptors if possible
			repPart := strings.ToLower(strings.TrimSuffix(filepath.Base(replacementImgPath), filepath.Ext(replacementImgPath)))
			repPart = strings.TrimSuffix(strings.TrimSuffix(repPart, "_a"), "_b")
			if avbInsp.Metadata != nil {
				for _, d := range avbInsp.Metadata.Descriptors {
					dPart := strings.TrimSuffix(strings.TrimSuffix(strings.ToLower(d.Partition), "_a"), "_b")
					var descImgBytes uint64
					if d.Hash != nil {
						descImgBytes = d.Hash.ImageBytes
					} else if d.Hashtree != nil {
						descImgBytes = d.Hashtree.ImageBytes
					}
					if dPart == repPart && descImgBytes > 0 {
						origDescSz := int64(descImgBytes)
						delta := repSz - origDescSz
						over := delta > 0
						summary := fmt.Sprintf("vbmeta 描述符核对（%s）：新镜像 %s ≤ 原描述符记录 %s（差值 %+d B）",
							d.Partition, sysinfo.FormatBytesHuman(uint64(repSz)), sysinfo.FormatBytesHuman(descImgBytes), delta)
						if over {
							summary = fmt.Sprintf("⚠️ 提醒：新镜像比原 vbmeta 中 %s 描述符记录多出 %s，请确认未超出该物理分区槽位容量！",
								d.Partition, sysinfo.FormatBytesHuman(uint64(delta)))
						}
						return okResp(AVBSizeGuardResult{
							OriginalBytes:    origDescSz,
							ReplacementBytes: repSz,
							DeltaBytes:       delta,
							Oversized:        over,
							Summary:          summary,
						})
					}
				}
			}
			return okResp(AVBSizeGuardResult{
				OriginalBytes:    0,
				ReplacementBytes: repSz,
				DeltaBytes:       0,
				Oversized:        false,
				Summary: fmt.Sprintf("源图为独立 vbmeta.img（%s），未直接记录物理分区总容量；新分区镜像逻辑体积为 %s，请以原分区镜像或分区表上限为准。",
					sysinfo.FormatBytesHuman(uint64(origInfo.Size())), sysinfo.FormatBytesHuman(uint64(repSz))),
			})
		}
		if avbInsp.Footer != nil && avbInsp.LogicalBytes > 0 {
			// Reserve 4 KiB minimum overhead (or original footer+vbmeta overhead) for AVB footer + alignment
			reserve := int64(4096)
			if avbInsp.Footer.VBMetaBytes > 0 {
				reserve = max(reserve, int64(avbInsp.Footer.VBMetaBytes)+4096)
			}
			budget := avbInsp.LogicalBytes - reserve
			delta := repSz - budget
			over := delta > 0
			summary := fmt.Sprintf("AVB 分区上限校验通过：新镜像 %s ≤ 可用上限 %s（原物理分区 %s，已扣除尾部签名开销）",
				sysinfo.FormatBytesHuman(uint64(repSz)),
				sysinfo.FormatBytesHuman(uint64(max(int64(0), budget))),
				sysinfo.FormatBytesHuman(uint64(avbInsp.LogicalBytes)))
			if over {
				summary = fmt.Sprintf("⚠️ 严重警告：新镜像超出 AVB 物理分区可用上限 %s（含尾部签名预留）！Footer 签名或 fastboot 刷入必失败！",
					sysinfo.FormatBytesHuman(uint64(delta)))
			}
			return okResp(AVBSizeGuardResult{
				OriginalBytes:    budget,
				ReplacementBytes: repSz,
				DeltaBytes:       delta,
				Oversized:        over,
				Summary:          summary,
			})
		}
	}

	origSz := origInfo.Size()
	if sum, e := imgengine.InspectImage(originalImgPath); e == nil && sum.LogicalBytes > 0 {
		origSz = sum.LogicalBytes
	}
	delta := repSz - origSz
	over := delta > 0
	summary := fmt.Sprintf("大小校验通过：新镜像 %s ≤ 原镜像 %s（差值 %+d B）",
		sysinfo.FormatBytesHuman(uint64(repSz)), sysinfo.FormatBytesHuman(uint64(origSz)), delta)
	if over {
		summary = fmt.Sprintf("⚠️ 严重警告：新镜像比原镜像多出 %s！AVB 签名或 fastboot 刷入可能失败，请先精简或改用 EROFS lz4hc,4！",
			sysinfo.FormatBytesHuman(uint64(delta)))
	}
	return okResp(AVBSizeGuardResult{
		OriginalBytes:    origSz,
		ReplacementBytes: repSz,
		DeltaBytes:       delta,
		Oversized:        over,
		Summary:          summary,
	})
}

type BatchAVBPartitionUpdate struct {
	Partition       string `json:"partition"`
	ReplacementPath string `json:"replacementPath"`
}

func (s *Service) RunBatchAVBChainSign(vbmetaPath string, updates []BatchAVBPartitionUpdate, keyPath, keySHA256, outputRoot string) Response[string] {
	s.workspaceMu.RLock()
	defer s.workspaceMu.RUnlock()
	if strings.TrimSpace(vbmetaPath) == "" || len(updates) == 0 || strings.TrimSpace(keyPath) == "" {
		return errResp[string](s.logger, "avb", apperr.New(apperr.CodeInvalidPath, "批量链式重签需要指定源 vbmeta.img、至少一个替换分区镜像与 RSA 签名私钥。", ""))
	}
	for i, u := range updates {
		if strings.TrimSpace(u.Partition) == "" || strings.TrimSpace(u.ReplacementPath) == "" {
			return errResp[string](s.logger, "avb", apperr.New(apperr.CodeInvalidPath,
				fmt.Sprintf("批量队列第 %d 项缺少分区名或替换镜像路径。", i+1), ""))
		}
	}
	if strings.TrimSpace(outputRoot) == "" {
		outputRoot = s.settingsMgr.Get().Paths.ProjectsDir
	}
	id, err := s.queue.Submit("avb_batch_sign", fmt.Sprintf("批量更新 vbmeta（%d 分区）", len(updates)), func(ctx context.Context, rep taskqueue.Reporter) (any, error) {
		outDir, _, err := sysinfo.ReserveUniqueDir(filepath.Join(outputRoot, "avb-batch-"+time.Now().Format("20060102-150405")))
		if err != nil {
			return nil, err
		}
		completed := false
		var tempFiles []string
		defer func() {
			for _, tf := range tempFiles {
				_ = os.Remove(tf)
			}
			if !completed {
				_ = os.RemoveAll(outDir)
			}
		}()

		currentVBMeta := vbmetaPath
		var applied []string
		for i, u := range updates {
			pct := float64(i) / float64(len(updates)) * 90
			rep.Report(pct, fmt.Sprintf("正在更新 %s 哈希描述符（%d/%d）…", u.Partition, i+1, len(updates)))
			var stepOut string
			if i == len(updates)-1 {
				stepOut = filepath.Join(outDir, filepath.Base(vbmetaPath))
			} else {
				stepOut = filepath.Join(outDir, fmt.Sprintf(".omniforge_vbmeta_step_%d.tmp", i+1))
				tempFiles = append(tempFiles, stepOut)
			}
			_, err := avb.SignWithPartitionHash(ctx, currentVBMeta, u.Partition, u.ReplacementPath, keyPath, keySHA256, stepOut, nil)
			if err != nil {
				return nil, err
			}
			currentVBMeta = stepOut
			applied = append(applied, u.Partition)
		}
		completed = true
		rep.Report(100, "批量链式重签完成")
		return map[string]any{
			"outputDir":  outDir,
			"imagePath":  currentVBMeta,
			"partitions": applied,
			"summary":    fmt.Sprintf("已连续更新 %d 个分区摘要（%s）并重签 %s", len(applied), strings.Join(applied, ", "), filepath.Base(currentVBMeta)),
		}, nil
	})
	if err != nil {
		return errResp[string](s.logger, "avb", err)
	}
	return okResp(id)
}

// ===== Helper for thread-safe atomic JSON persistence under dataRoot =====

// readDataJSONNoLock reads a JSON file under dataRoot without acquiring workspaceMu.
// Callers MUST already hold workspaceMu (RLock or Lock) and their file-specific mutex.
func (s *Service) readDataJSONNoLock(rel string, dst any) error {
	raw, err := os.ReadFile(filepath.Join(s.dataRoot, filepath.FromSlash(rel)))
	if err != nil {
		return err
	}
	return json.Unmarshal(raw, dst)
}

// writeDataJSONNoLock atomically writes a JSON file under dataRoot without acquiring workspaceMu.
// Callers MUST already hold workspaceMu (RLock or Lock) and their file-specific mutex.
func (s *Service) writeDataJSONNoLock(rel string, v any) error {
	p := filepath.Join(s.dataRoot, filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		return err
	}
	raw, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return err
	}
	return writeFileAtomic(p, raw, 0o644)
}

func (s *Service) readDataJSON(rel string, dst any) error {
	s.workspaceMu.RLock()
	defer s.workspaceMu.RUnlock()
	return s.readDataJSONNoLock(rel, dst)
}

func (s *Service) writeDataJSON(rel string, v any) error {
	s.workspaceMu.Lock()
	defer s.workspaceMu.Unlock()
	return s.writeDataJSONNoLock(rel, v)
}
