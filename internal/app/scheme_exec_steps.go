package app

import (
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"omniforge/internal/core/apperr"
	"omniforge/internal/core/avb"
	"omniforge/internal/core/bootimg"
	"omniforge/internal/core/debloat"
	"omniforge/internal/core/erofslab"
	"omniforge/internal/core/executil"
	"omniforge/internal/core/fastboot"
	"omniforge/internal/core/fsctx"
	"omniforge/internal/core/imgengine"
	"omniforge/internal/core/propedit"
	"omniforge/internal/core/rommeta"
	"omniforge/internal/core/scheme"
	"omniforge/internal/core/settings"
	"omniforge/internal/core/superimage"
)

func (s *Service) execSchemeUnpackPackage(ctx context.Context, sctx *scheme.StepContext, runOutDir string) (string, []string, error) {
	pkg := strings.TrimSpace(sctx.Vars["package_path"])
	if pkg == "" {
		return "", nil, apperr.New(apperr.CodeInvalidPath, "unpack_package 需要指定输入文件（package_path）。", "")
	}
	lower := strings.ToLower(pkg)
	if strings.HasSuffix(lower, ".img") || strings.HasSuffix(lower, ".raw") || strings.HasSuffix(lower, ".bin") {
		part := inferPartitionNameFromPath(pkg)
		if err := validatePartitionName(part); err != nil {
			return "", nil, err
		}
		sctx.State.PackageFormat = "single_img"
		sctx.State.PackageImages[part] = pkg
		sctx.State.LastPartition = part
		return fmt.Sprintf("登记单分区镜像 %s（只读引用）", part), []string{pkg}, nil
	}
	if strings.HasSuffix(lower, ".tgz") || strings.HasSuffix(lower, ".tar.gz") || strings.HasSuffix(lower, ".zip") {
		preview, err := fastboot.InspectWithScratch(ctx, pkg, s.dataRoot, nil)
		if err != nil {
			return "", nil, err
		}
		extractDir := filepath.Join(runOutDir, "package-images")
		if err := os.MkdirAll(extractDir, 0755); err != nil {
			return "", nil, err
		}
		if sctx.State.PackageImages == nil {
			sctx.State.PackageImages = make(map[string]string)
		}
		if sctx.State.PackageMembers == nil {
			sctx.State.PackageMembers = make(map[string]string)
		}
		sctx.State.PackageFormat = "xiaomi_tgz"
		extracted := make([]string, 0, len(preview.Images))
		unpackable := make([]string, 0, len(preview.Images))
		unpackableSeen := make(map[string]bool)
		seenDestLower := make(map[string]string)
		err = fastboot.ExtractSelection(ctx, preview, preview.Images, nil, func(img fastboot.Image, body io.Reader) error {
			part := inferPartitionNameFromPath(img.Name)
			if err := validatePartitionName(part); err != nil {
				return err
			}
			baseImgName, err := validateLocalFileName(filepath.Base(img.Name))
			if err != nil {
				return err
			}
			lowName := strings.ToLower(baseImgName)
			if prev, dup := seenDestLower[lowName]; dup {
				return apperr.New(apperr.CodeCorruptedInput, fmt.Sprintf("线刷包内存在同名/大小写冲突镜像：%s 与 %s。", prev, img.Member), img.Member)
			}
			seenDestLower[lowName] = img.Member
			dest := filepath.Join(extractDir, baseImgName)
			f, fErr := os.Create(dest)
			if fErr != nil {
				return fErr
			}
			_, cErr := io.Copy(f, body)
			clErr := f.Close()
			if cErr != nil {
				_ = os.Remove(dest)
				return cErr
			}
			if clErr != nil {
				_ = os.Remove(dest)
				return clErr
			}
			sctx.State.PackageImages[part] = dest
			sctx.State.PackageMembers[part] = img.Member
			extracted = append(extracted, dest)
			if !strings.EqualFold(img.Name, "super.img") {
				if sum, iErr := imgengine.InspectImage(dest); iErr == nil {
					fsType := strings.ToLower(strings.TrimSpace(sum.Filesystem))
					if (fsType == "ext4" || fsType == "erofs") && !unpackableSeen[part] {
						unpackableSeen[part] = true
						unpackable = append(unpackable, part)
					}
				}
			}
			return nil
		})
		if err != nil {
			return "", nil, err
		}
		slices.Sort(unpackable)
		sctx.State.UnpackablePartitions = unpackable
		return fmt.Sprintf("已从线刷包单次流式提取 %d 个镜像（可解包文件系统分区 %d 个：%s）", len(extracted), len(unpackable), strings.Join(unpackable, ", ")), extracted, nil
	}
	return "", nil, apperr.New(apperr.CodeUnsupportedFormat, "unpack_package 仅支持 .img/.raw/.bin 或小米 .tgz/.zip 线刷包。", pkg)
}

func (s *Service) execSchemeUnpackImage(ctx context.Context, cfg settings.GlobalSettings, sctx *scheme.StepContext, runOutDir string) (string, []string, error) {
	part := strings.TrimSpace(sctx.Partition)
	if part == "" {
		part = strings.TrimSpace(sctx.ResolvedParams["partition"])
	}
	imgPath := ""
	if part != "" {
		if p, ok := sctx.State.PackageImages[part]; ok {
			imgPath = p
		}
	}
	if imgPath == "" {
		imgPath = strings.TrimSpace(sctx.Vars["package_path"])
	}
	if imgPath == "" {
		return "", nil, apperr.New(apperr.CodeInvalidPath, "unpack_image 缺少可解包的分区镜像路径。", part)
	}
	if part == "" {
		part = inferPartitionNameFromPath(imgPath)
	}
	if err := validatePartitionName(part); err != nil {
		return "", nil, err
	}

	workRoot := filepath.Join(runOutDir, "work")
	slotDir := filepath.Join(workRoot, part)
	workTree := filepath.Join(slotDir, "分区内容")
	ctxDir := filepath.Join(slotDir, "分区内容.ctx")
	stateDir := filepath.Join(slotDir, "state")
	if err := os.MkdirAll(stateDir, 0755); err != nil {
		return "", nil, err
	}
	// If unpack_image is re-executed after checkpoint demotion, clean any pre-existing workTree/ctxDir
	// strictly inside runOutDir/work so imgengine.UnpackImage's exclusive os.Mkdir succeeds cleanly.
	for _, staleDir := range []string{workTree, ctxDir} {
		if isStrictSubPath(workRoot, staleDir) {
			if _, stErr := os.Lstat(staleDir); stErr == nil {
				if rmErr := os.RemoveAll(staleDir); rmErr != nil {
					return "", nil, apperr.Wrap(apperr.CodeInvalidPath, "续做重解包前清理旧工作目录失败。", staleDir, rmErr)
				}
			}
		}
	}

	res, err := s.images.UnpackImage(ctx, imgengine.UnpackRequest{
		ImagePath:     imgPath,
		PartitionName: part,
		WorkTreeDir:   workTree,
		ContextDir:    ctxDir,
		ToolsWorkDir:  cfg.Paths.ToolsWorkDir,
		TempDir:       filepath.Join(runOutDir, ".tmp"),
	}, nil)
	if err != nil {
		return "", nil, err
	}

	resolvedPart := strings.TrimSpace(res.PartitionName)
	if resolvedPart == "" || validatePartitionName(resolvedPart) != nil {
		resolvedPart = part
	}
	slot := scheme.PartitionSlot{
		Partition:   resolvedPart,
		SourceImage: imgPath,
		WorkTree:    res.WorkTreeDir,
		ContextDir:  res.ContextDir,
		StateDir:    stateDir,
		Filesystem:  res.Filesystem,
	}
	sctx.State.PartitionSlots[resolvedPart] = slot
	if part != "" && part != resolvedPart {
		sctx.State.PartitionSlots[part] = slot
	}
	sctx.State.LastPartition = resolvedPart
	return fmt.Sprintf("已解包 %s（%s，%d 个普通文件）", resolvedPart, res.Filesystem, res.FileCount), []string{res.WorkTreeDir}, nil
}

func (s *Service) execSchemeExtractContext(sctx *scheme.StepContext) (string, []string, error) {
	slot, err := resolveActiveSlot(sctx)
	if err != nil {
		return "", nil, err
	}
	bundle, err := fsctx.Load(slot.ContextDir)
	if err != nil {
		return "", nil, err
	}
	return fmt.Sprintf("已锁定 %s 上下文（%s · fs_config %d 项 · SELinux %d 项）",
		bundle.Meta.PartitionName, bundle.Meta.FilesystemType, len(bundle.FsConfig), len(bundle.FileContexts)), []string{slot.ContextDir}, nil
}

func (s *Service) execSchemeEditProp(sctx *scheme.StepContext) (string, []string, error) {
	slot, err := resolveActiveSlot(sctx)
	if err != nil {
		return "", nil, err
	}
	fileRel := strings.TrimSpace(sctx.ResolvedParams["file"])
	if fileRel == "" {
		return "", nil, apperr.New(apperr.CodeConfigParseFailed, "edit_prop 步骤缺少 params.file 参数。", "")
	}
	cleanRel := filepath.FromSlash(strings.TrimLeft(fileRel, "/"))
	if !filepath.IsLocal(cleanRel) {
		return "", nil, apperr.New(apperr.CodeInvalidPath, "edit_prop 目标文件必须位于当前分区工作树内。", fileRel)
	}
	absProp := filepath.Join(slot.WorkTree, cleanRel)

	rawSet, ok := sctx.RawParams["set"]
	if !ok || rawSet == nil {
		return "", nil, apperr.New(apperr.CodeConfigParseFailed, "edit_prop 步骤缺少 params.set 键值对映射。", fileRel)
	}
	kvMap, err := toStringMap(rawSet, sctx.Vars)
	if err != nil {
		return "", nil, err
	}
	if len(kvMap) == 0 {
		return "edit_prop 映射为空，跳过写入", nil, nil
	}

	pf, err := propedit.Open(slot.WorkTree, slot.ContextDir, slot.StateDir, absProp)
	if err != nil {
		return "", nil, err
	}
	defer pf.Close()

	keys := make([]string, 0, len(kvMap))
	for k := range kvMap {
		keys = append(keys, k)
	}
	slices.Sort(keys)

	applied := 0
	for _, k := range keys {
		val := kvMap[k]
		snap, err := pf.Snapshot()
		if err != nil {
			return "", nil, err
		}
		var matches []propedit.Property
		for _, p := range snap.Properties {
			if p.Key == k {
				matches = append(matches, p)
			}
		}
		if len(matches) == 0 {
			nextSnap, err := pf.Apply(snap.SHA256, propedit.Edit{Line: 0, Key: k, Value: val})
			if err != nil {
				return "", nil, err
			}
			if nextSnap.SHA256 != snap.SHA256 {
				applied++
			}
			continue
		}
		curSHA := snap.SHA256
		for _, m := range matches {
			if m.Value == val {
				continue
			}
			nextSnap, err := pf.Apply(curSHA, propedit.Edit{Line: m.Line, Key: k, Value: val})
			if err != nil {
				return "", nil, err
			}
			if nextSnap.SHA256 != curSHA {
				applied++
				curSHA = nextSnap.SHA256
			}
		}
	}
	return fmt.Sprintf("已在 %s 应用 %d 处属性修改（保留 BOM/换行与修订历史）", fileRel, applied), []string{absProp}, nil
}

func (s *Service) execSchemeDebloat(ctx context.Context, sctx *scheme.StepContext, runOutDir string) (string, []string, error) {
	slot, err := resolveActiveSlot(sctx)
	if err != nil {
		return "", nil, err
	}
	mode := strings.TrimSpace(sctx.ResolvedParams["mode"])
	if mode == "" {
		mode = debloat.ModeModule
	}
	mode, err = debloat.ValidateMode(mode)
	if err != nil {
		return "", nil, err
	}

	rawTargets := toStringSlice(sctx.RawParams["list"], sctx.Vars)
	if len(rawTargets) == 0 {
		return "debloat 清单为空，跳过精简", nil, nil
	}

	scan, err := debloat.ScanWorkTree(ctx, slot.WorkTree, slot.Partition)
	if err != nil {
		return "", nil, err
	}
	wantSet := make(map[string]bool, len(rawTargets))
	for _, t := range rawTargets {
		wantSet[strings.ToLower(strings.TrimSpace(t))] = true
	}
	matchedRel := make([]string, 0)
	for _, app := range scan.Apps {
		if wantSet[strings.ToLower(app.RelPath)] || wantSet[strings.ToLower(app.DirName)] || (app.PackageName != "" && wantSet[strings.ToLower(app.PackageName)]) {
			matchedRel = append(matchedRel, app.RelPath)
		}
	}
	if len(matchedRel) == 0 {
		return "未在当前分区命中清单中的预装应用，跳过", nil, nil
	}

	if mode == debloat.ModeModule {
		if err := validatePartitionName(slot.Partition); err != nil {
			return "", nil, err
		}
		_, selected, err := debloat.SelectApps(ctx, slot.WorkTree, slot.Partition, matchedRel)
		if err != nil {
			return "", nil, err
		}
		zipPath := filepath.Join(runOutDir, fmt.Sprintf("debloat-%s-module.zip", slot.Partition))
		modRes, err := debloat.BuildModuleZIP(ctx, scan, selected, zipPath)
		if err != nil {
			return "", nil, err
		}
		return fmt.Sprintf("已生成无损精简模块 ZIP（%d 项，%d 字节）", len(modRes.Apps), modRes.ZipBytes), []string{modRes.ZipPath}, nil
	}

	remRes, err := debloat.RemoveFromWorkTree(ctx, slot.WorkTree, slot.Partition, matchedRel)
	if err != nil {
		return "", nil, err
	}
	return fmt.Sprintf("已从工作树移出 %d 个预装应用目录（释放 %d 字节）", remRes.RemovedCount, remRes.FreedBytes), nil, nil
}

func (s *Service) execSchemeRunCommand(ctx context.Context, sctx *scheme.StepContext, runOutDir string) (string, []string, error) {
	cmdPath := strings.TrimSpace(sctx.ResolvedParams["cmd"])
	if cmdPath == "" {
		return "", nil, apperr.New(apperr.CodeConfigParseFailed, "run_command 步骤缺少 params.cmd。", "")
	}
	args := toStringSlice(sctx.RawParams["args"], sctx.Vars)
	if len(args) > maxSchemeRunCmdArgs {
		return "", nil, apperr.New(apperr.CodeConfigParseFailed, fmt.Sprintf("run_command 参数数量（%d）超过安全上限（%d）。", len(args), maxSchemeRunCmdArgs), cmdPath)
	}
	for i, a := range args {
		if len(a) > maxSchemeRunCmdArgLen {
			return "", nil, apperr.New(apperr.CodeConfigParseFailed, fmt.Sprintf("run_command 第 %d 个参数长度超过安全上限（%d 字节）。", i+1, maxSchemeRunCmdArgLen), cmdPath)
		}
	}
	workDir := strings.TrimSpace(sctx.ResolvedParams["workdir"])
	if workDir == "" {
		if slot, err := resolveActiveSlot(sctx); err == nil && slot.WorkTree != "" {
			workDir = slot.WorkTree
		} else {
			workDir = runOutDir
		}
	}
	res, err := s.runner.Run(ctx, executil.Request{
		BinaryPath: cmdPath,
		Args:       args,
		WorkDir:    workDir,
		Timeout:    5 * time.Minute,
	})
	if err != nil {
		return "", nil, err
	}
	return fmt.Sprintf("命令 %s 执行成功（退出码 %d，耗时 %d ms）", filepath.Base(cmdPath), res.ExitCode, res.Elapsed.Milliseconds()), nil, nil
}

func (s *Service) execSchemeRepackImage(ctx context.Context, cfg settings.GlobalSettings, sctx *scheme.StepContext, runOutDir string) (string, []string, error) {
	slot, err := resolveActiveSlot(sctx)
	if err != nil {
		return "", nil, err
	}
	if err := validatePartitionName(slot.Partition); err != nil {
		return "", nil, err
	}
	repackDir := filepath.Join(runOutDir, "repacked")
	if err := os.MkdirAll(repackDir, 0755); err != nil {
		return "", nil, err
	}
	outImg := filepath.Join(repackDir, slot.Partition+".img")

	updateSlot := func(repackedPath string) {
		slot.RepackedImage = repackedPath
		sctx.State.PartitionSlots[slot.Partition] = slot
		for k, existing := range sctx.State.PartitionSlots {
			if existing.WorkTree != "" && pathIdentity(existing.WorkTree) == pathIdentity(slot.WorkTree) {
				existing.RepackedImage = repackedPath
				sctx.State.PartitionSlots[k] = existing
			}
		}
		sctx.State.LastRepackedImage = repackedPath
		sctx.State.LastPartition = slot.Partition
	}

	switch strings.ToLower(slot.Filesystem) {
	case "ext4":
		res, err := s.images.RepackExt4(ctx, imgengine.Ext4RepackRequest{
			WorkTreeDir: slot.WorkTree,
			ContextDir:  slot.ContextDir,
			OutputPath:  outImg,
			ToolsDir:    cfg.Paths.ToolsWorkDir,
		}, nil)
		if err != nil {
			return "", nil, err
		}
		updateSlot(res.ImagePath)
		return fmt.Sprintf("ext4 回打包并通过回读校验（%d 字节，校验 %d 文件）", res.ImageBytes, res.FilesVerified), []string{res.ImagePath}, nil

	case "erofs":
		res, err := s.lab.RepackProject(ctx, erofslab.ProjectRequest{
			WorkTreeDir:     slot.WorkTree,
			ContextDir:      slot.ContextDir,
			OutputImagePath: outImg,
			ToolsWorkDir:    cfg.Paths.ToolsWorkDir,
		}, nil)
		if err != nil {
			return "", nil, err
		}
		updateSlot(res.Outcome.ImagePath)
		return fmt.Sprintf("EROFS 回打包并通过解回校验（%d 字节，%s）", res.Outcome.ImageBytes, res.Outcome.Compressor), []string{res.Outcome.ImagePath}, nil

	default:
		return "", nil, apperr.New(apperr.CodeUnsupportedFormat, "不支持回打包该文件系统类型："+slot.Filesystem, slot.Partition)
	}
}

func (s *Service) execSchemeRepackPackage(ctx context.Context, cfg settings.GlobalSettings, doc scheme.Document, sctx *scheme.StepContext, runOutDir string) (string, []string, error) {
	pkgPath := strings.TrimSpace(sctx.Vars["package_path"])
	if pkgPath == "" {
		return "", nil, apperr.New(apperr.CodeInvalidPath, "repack_package 缺少原始线刷包路径（package_path）。", "")
	}
	repackedSlots := collectUniquePartitionSlots(sctx.State, true)
	if len(repackedSlots) == 0 {
		return "", nil, apperr.New(apperr.CodeFileNotFound, "repack_package 未找到任何已回打包的替换分区镜像（请先执行 repack_image）。", pkgPath)
	}

	preview, err := fastboot.InspectWithScratch(ctx, pkgPath, s.dataRoot, nil)
	if err != nil {
		return "", nil, err
	}
	mappings, err := resolveFastbootMembersFromSlots(preview, sctx.State, repackedSlots)
	if err != nil {
		return "", nil, err
	}
	if sctx.State.PackageMembers == nil {
		sctx.State.PackageMembers = make(map[string]string, len(mappings))
	}
	replacements := make([]fastboot.Replacement, 0, len(mappings))
	for _, m := range mappings {
		sctx.State.PackageMembers[m.Slot.Partition] = m.Member
		replacements = append(replacements, fastboot.Replacement{
			Member: m.Member,
			Source: m.Slot.RepackedImage,
		})
	}

	outFormat := strings.ToLower(strings.TrimSpace(sctx.ResolvedParams["format"]))
	if outFormat == "" && doc.Overrides != nil && doc.Overrides.OutputFormat != nil && strings.TrimSpace(*doc.Overrides.OutputFormat) != "" {
		outFormat = strings.ToLower(strings.TrimSpace(*doc.Overrides.OutputFormat))
	}
	if outFormat == "" {
		outFormat = strings.ToLower(strings.TrimSpace(cfg.RepackDefaults.OutputFormat))
	}
	if outFormat == "" || outFormat == "script" {
		outFormat = "fastboot_script"
	} else if outFormat == "tgz" {
		outFormat = "fastboot_tgz"
	}

	compression := cfg.RepackDefaults.CompressionLevel
	if doc.Overrides != nil && doc.Overrides.CompressionLevel != nil {
		compression = *doc.Overrides.CompressionLevel
	}

	var anchor *avb.TrustAnchor
	if anchorPath := strings.TrimSpace(sctx.ResolvedParams["trust_anchor"]); anchorPath != "" {
		loaded, aErr := avb.ReadTrustAnchor(anchorPath)
		if aErr != nil {
			return "", nil, aErr
		}
		anchor = &loaded
	}

	pkgBaseDir := filepath.Join(runOutDir, "repacked-package")
	if err := os.MkdirAll(pkgBaseDir, 0755); err != nil {
		return "", nil, err
	}
	info := rommeta.Inspect(filepath.Base(pkgPath))
	if preview.ROMInfo != nil {
		info = *preview.ROMInfo
	}
	model := strings.TrimSpace(sctx.Vars["model"])
	if model == "" {
		model = info.ModelCode
	}
	version := strings.TrimSpace(sctx.Vars["version"])
	if version == "" {
		version = info.Version
	}

	switch outFormat {
	case "fastboot_script":
		stem := rommeta.RenderOutputName(cfg.Paths.OutputNameTemplate, rommeta.OutputNameVars{
			Model:        model,
			Version:      version,
			Region:       info.RegionCode,
			Format:       "script",
			FallbackStem: filepath.Base(pkgPath),
		}, time.Now())
		pkgDir, aErr := allocateUniqueDir(pkgBaseDir, stem)
		if aErr != nil {
			return "", nil, apperr.Wrap(apperr.CodeStateSaveFailed, "无法原子分配唯一 fastboot 导出目录。", pkgBaseDir, aErr)
		}
		stageTmp, stErr := os.MkdirTemp(pkgBaseDir, ".fb-stage-*")
		if stErr != nil {
			_ = os.RemoveAll(pkgDir)
			return "", nil, stErr
		}
		_ = os.Remove(stageTmp)
		res, rErr := fastboot.ExportScriptPackage(ctx, preview, replacements, stageTmp, anchor, nil)
		if rErr != nil {
			_ = os.RemoveAll(stageTmp)
			_ = os.RemoveAll(pkgDir)
			return "", nil, rErr
		}
		if mvErr := moveDirEntriesInto(stageTmp, pkgDir); mvErr != nil {
			_ = os.RemoveAll(stageTmp)
			_ = os.RemoveAll(pkgDir)
			return "", nil, mvErr
		}
		_ = os.RemoveAll(stageTmp)
		sctx.State.RepackedPackagePath = pkgDir
		sctx.State.RepackedPackageFormat = "fastboot_script"
		return fmt.Sprintf("整包 fastboot 脚本包回打包通过回读校验（替换 %d 分区 · 保留 %d 脚本 · 核验 %d 成员）",
			len(res.Changes), res.PreservedScripts, res.VerifiedMembers), []string{pkgDir}, nil

	case "fastboot_tgz":
		stem := rommeta.RenderOutputName(cfg.Paths.OutputNameTemplate, rommeta.OutputNameVars{
			Model:        model,
			Version:      version,
			Region:       info.RegionCode,
			Format:       "tgz",
			FallbackStem: filepath.Base(pkgPath),
		}, time.Now())
		outTgz, aErr := reserveUniqueFilePath(pkgBaseDir, stem, ".tgz")
		if aErr != nil {
			return "", nil, apperr.Wrap(apperr.CodeStateSaveFailed, "无法原子分配唯一 fastboot tgz 输出路径。", pkgBaseDir, aErr)
		}
		stageFile, sErr := os.CreateTemp(pkgBaseDir, ".fb-tgz-*.tmp")
		if sErr != nil {
			_ = os.Remove(outTgz)
			return "", nil, sErr
		}
		stageTgz := stageFile.Name()
		_ = stageFile.Close()
		_ = os.Remove(stageTgz)
		res, rErr := fastboot.Repack(ctx, preview, replacements, stageTgz, compression, anchor, nil)
		if rErr != nil {
			_ = os.Remove(stageTgz)
			_ = os.Remove(outTgz)
			return "", nil, rErr
		}
		if err := os.Rename(stageTgz, outTgz); err != nil {
			_ = os.Remove(stageTgz)
			_ = os.Remove(outTgz)
			return "", nil, err
		}
		sctx.State.RepackedPackagePath = outTgz
		sctx.State.RepackedPackageFormat = "fastboot_tgz"
		return fmt.Sprintf("整包小米线刷包 (.tgz) 回打包通过回读校验（%d 字节 · 替换 %d 分区 · 保留 %d 脚本）",
			res.SizeBytes, len(res.Changes), res.PreservedScripts), []string{outTgz}, nil

	default:
		return "", nil, apperr.New(apperr.CodeUnsupportedFormat, "repack_package 不支持的输出格式："+outFormat+"（支持 fastboot_script / fastboot_tgz）", outFormat)
	}
}

func (s *Service) execSchemeVerifyByReunpack(ctx context.Context, cfg settings.GlobalSettings, sctx *scheme.StepContext, runOutDir string) (string, []string, error) {
	// If a full fastboot package was built by repack_package, verify the package & its replaced partition images!
	if sctx.State.RepackedPackagePath != "" && strings.TrimSpace(sctx.Partition) == "" {
		pkgPath := sctx.State.RepackedPackagePath
		switch sctx.State.RepackedPackageFormat {
		case "fastboot_tgz":
			inspected, err := fastboot.Inspect(ctx, pkgPath, nil)
			if err != nil {
				return "", nil, apperr.Wrap(apperr.CodeVerifyUnpackFailed, "整包 .tgz 独立回读校验失败。", pkgPath, err)
			}
			tmpVerify, err := os.MkdirTemp(runOutDir, ".verify-reunpack-")
			if err != nil {
				return "", nil, err
			}
			defer os.RemoveAll(tmpVerify)
			repackedSlots := collectUniquePartitionSlots(sctx.State, true)
			if len(repackedSlots) == 0 {
				return "", nil, apperr.New(apperr.CodeVerifyUnpackFailed, "整包 .tgz 解回校验失败：未找到已回打包的替换分区记录。", pkgPath)
			}
			mappings, mErr := resolveFastbootMembersFromSlots(inspected, sctx.State, repackedSlots)
			if mErr != nil {
				return "", nil, apperr.Wrap(apperr.CodeVerifyUnpackFailed, "整包 .tgz 内未匹配到待核验的替换分区镜像。", pkgPath, mErr)
			}
			wantMembers := make(map[string]string, len(mappings))
			for _, m := range mappings {
				if err := validatePartitionName(m.Slot.Partition); err != nil {
					return "", nil, err
				}
				wantMembers[m.Member] = m.Slot.Partition
			}
			verifiedParts := 0
			var toExtract []fastboot.Image
			for _, img := range inspected.Images {
				if _, ok := wantMembers[img.Member]; ok {
					toExtract = append(toExtract, img)
				}
			}
			if len(toExtract) == 0 {
				return "", nil, apperr.New(apperr.CodeVerifyUnpackFailed, "整包 .tgz 解回校验失败：归档中未找到任何已替换的分区镜像成员。", pkgPath)
			}
			if err := fastboot.ExtractSelection(ctx, inspected, toExtract, nil, func(img fastboot.Image, body io.Reader) error {
				part := wantMembers[img.Member]
				if err := validatePartitionName(part); err != nil {
					return err
				}
				baseName, err := validateLocalFileName(filepath.Base(img.Name))
				if err != nil {
					return err
				}
				imgOut := filepath.Join(tmpVerify, baseName)
				f, fErr := os.Create(imgOut)
				if fErr != nil {
					return fErr
				}
				_, cErr := io.Copy(f, body)
				clErr := f.Close()
				if cErr != nil {
					return cErr
				}
				if clErr != nil {
					return clErr
				}
				if _, uErr := s.images.UnpackImage(ctx, imgengine.UnpackRequest{
					ImagePath:     imgOut,
					PartitionName: part,
					WorkTreeDir:   filepath.Join(tmpVerify, "tree-"+part),
					ContextDir:    filepath.Join(tmpVerify, "ctx-"+part),
					ToolsWorkDir:  cfg.Paths.ToolsWorkDir,
					TempDir:       filepath.Join(tmpVerify, "tmp-"+part),
				}, nil); uErr != nil {
					return apperr.Wrap(apperr.CodeVerifyUnpackFailed, fmt.Sprintf("整包内替换分区 %s 解回校验失败。", part), imgOut, uErr)
				}
				verifiedParts++
				return nil
			}); err != nil {
				return "", nil, err
			}
			if verifiedParts == 0 || verifiedParts < len(wantMembers) {
				return "", nil, apperr.New(apperr.CodeVerifyUnpackFailed, fmt.Sprintf("整包 .tgz 解回校验未覆盖全部替换分区（预期 %d 个，实际核验 %d 个）。", len(wantMembers), verifiedParts), pkgPath)
			}
			return fmt.Sprintf("整包 .tgz 解回校验通过（共 %d 镜像，已解回核验 %d 个替换分区，SHA-256 %s…）",
				len(inspected.Images), verifiedParts, shortHash(inspected.SHA256, 12)), nil, nil

		case "fastboot_script":
			tmpVerify, err := os.MkdirTemp(runOutDir, ".verify-reunpack-")
			if err != nil {
				return "", nil, err
			}
			defer os.RemoveAll(tmpVerify)
			repackedSlots := collectUniquePartitionSlots(sctx.State, true)
			if len(repackedSlots) == 0 {
				return "", nil, apperr.New(apperr.CodeVerifyUnpackFailed, "整包 fastboot 脚本包解回校验失败：未找到已回打包的替换分区记录。", pkgPath)
			}
			verifiedParts := 0
			for _, slot := range repackedSlots {
				if err := validatePartitionName(slot.Partition); err != nil {
					return "", nil, err
				}
				candidate := resolveScriptPackageMemberPath(pkgPath, sctx.State, slot)
				if candidate == "" {
					return "", nil, apperr.New(apperr.CodeVerifyUnpackFailed, fmt.Sprintf("脚本包内缺少替换分区镜像 %s。", slot.Partition), pkgPath)
				}
				if _, sErr := os.Stat(candidate); sErr != nil {
					return "", nil, apperr.Wrap(apperr.CodeVerifyUnpackFailed, fmt.Sprintf("脚本包内缺少替换分区镜像 %s。", slot.Partition), candidate, sErr)
				}
				if _, uErr := s.images.UnpackImage(ctx, imgengine.UnpackRequest{
					ImagePath:     candidate,
					PartitionName: slot.Partition,
					WorkTreeDir:   filepath.Join(tmpVerify, "tree-"+slot.Partition),
					ContextDir:    filepath.Join(tmpVerify, "ctx-"+slot.Partition),
					ToolsWorkDir:  cfg.Paths.ToolsWorkDir,
					TempDir:       filepath.Join(tmpVerify, "tmp-"+slot.Partition),
				}, nil); uErr != nil {
					return "", nil, apperr.Wrap(apperr.CodeVerifyUnpackFailed, fmt.Sprintf("脚本包内替换分区 %s 解回校验失败。", slot.Partition), candidate, uErr)
				}
				verifiedParts++
			}
			if verifiedParts == 0 {
				return "", nil, apperr.New(apperr.CodeVerifyUnpackFailed, "整包 fastboot 脚本包解回校验失败：未核验到任何替换分区镜像。", pkgPath)
			}
			return fmt.Sprintf("整包 fastboot 脚本包解回校验通过（已独立解回核验 %d 个替换分区）", verifiedParts), nil, nil
		}
	}

	// Single or multi-partition image unpack verification.
	var targets []scheme.PartitionSlot
	if strings.TrimSpace(sctx.Partition) != "" || strings.TrimSpace(sctx.ResolvedParams["partition"]) != "" {
		if slot, err := resolveActiveSlot(sctx); err == nil && slot.RepackedImage != "" {
			targets = []scheme.PartitionSlot{slot}
		}
	} else {
		targets = collectUniquePartitionSlots(sctx.State, true)
	}
	if len(targets) == 0 && sctx.State.LastRepackedImage != "" {
		targets = []scheme.PartitionSlot{{Partition: sctx.State.LastPartition, RepackedImage: sctx.State.LastRepackedImage}}
	}
	if len(targets) == 0 {
		return "", nil, apperr.New(apperr.CodeFileNotFound, "verify_by_reunpack 未找到待校验的回打包镜像。", "")
	}

	tmpVerify, err := os.MkdirTemp(runOutDir, ".verify-reunpack-")
	if err != nil {
		return "", nil, err
	}
	defer os.RemoveAll(tmpVerify)

	totalFiles := 0
	var lastFS, lastSHA string
	for _, slot := range targets {
		if err := validatePartitionName(slot.Partition); err != nil {
			return "", nil, err
		}
		res, uErr := s.images.UnpackImage(ctx, imgengine.UnpackRequest{
			ImagePath:     slot.RepackedImage,
			PartitionName: slot.Partition,
			WorkTreeDir:   filepath.Join(tmpVerify, "tree-"+slot.Partition),
			ContextDir:    filepath.Join(tmpVerify, "ctx-"+slot.Partition),
			ToolsWorkDir:  cfg.Paths.ToolsWorkDir,
			TempDir:       filepath.Join(tmpVerify, "tmp-"+slot.Partition),
		}, nil)
		if uErr != nil {
			return "", nil, apperr.Wrap(apperr.CodeVerifyUnpackFailed, "成品解回校验失败。", slot.RepackedImage, uErr)
		}
		totalFiles += res.FileCount
		lastFS = res.Filesystem
		lastSHA = res.SourceSHA256
	}
	if len(targets) == 1 {
		return fmt.Sprintf("成品解回校验通过（%s · %d 个普通文件 · SHA-256 %s…）", lastFS, totalFiles, shortHash(lastSHA, 12)), nil, nil
	}
	return fmt.Sprintf("多分区成品解回校验全部通过（%d 个分区 · 共 %d 个普通文件）", len(targets), totalFiles), nil, nil
}

func (s *Service) execSchemeExport(ctx context.Context, cfg settings.GlobalSettings, sctx *scheme.StepContext, runOutDir string) (string, []string, error) {
	if err := ctx.Err(); err != nil {
		return "", nil, err
	}
	destDir := strings.TrimSpace(sctx.ResolvedParams["dest"])
	if destDir == "" {
		destDir = filepath.Join(runOutDir, "export")
	}
	if err := os.MkdirAll(destDir, 0755); err != nil {
		return "", nil, apperr.Wrap(apperr.CodeStateSaveFailed, "无法创建导出目录。", destDir, err)
	}

	tpl := strings.TrimSpace(sctx.ResolvedParams["name_template"])
	if tpl == "" {
		tpl = cfg.Paths.OutputNameTemplate
	}
	now := time.Now()
	pkgInfo := rommeta.Inspect(filepath.Base(strings.TrimSpace(sctx.Vars["package_path"])))

	// Case 1: Export a full repacked fastboot package (script dir or .tgz) built by repack_package.
	if sctx.State.RepackedPackagePath != "" && strings.TrimSpace(sctx.Partition) == "" {
		srcPkg := sctx.State.RepackedPackagePath
		fmtTag := "script"
		ext := ""
		if sctx.State.RepackedPackageFormat == "fastboot_tgz" {
			fmtTag = "tgz"
			ext = ".tgz"
		}
		stem := rommeta.RenderOutputName(tpl, rommeta.OutputNameVars{
			Model:        sctx.Vars["model"],
			Version:      sctx.Vars["version"],
			Region:       pkgInfo.RegionCode,
			Format:       fmtTag,
			FallbackStem: filepath.Base(srcPkg),
		}, now)
		if ext == ".tgz" {
			destPath, sha, n, err := copyFileToUniqueWithSHA256(ctx, srcPkg, destDir, stem, ext)
			if err != nil {
				return "", nil, apperr.Wrap(apperr.CodeStateSaveFailed, "导出整包线刷包失败。", destDir, err)
			}
			sctx.State.ExportedArtifacts = append(sctx.State.ExportedArtifacts, destPath)
			return fmt.Sprintf("已按命名模板导出整包 %s（%d 字节，SHA-256 %s…）", filepath.Base(destPath), n, shortHash(sha, 12)), []string{destPath}, nil
		}
		destPath, err := allocateUniqueDir(destDir, stem)
		if err != nil {
			return "", nil, apperr.Wrap(apperr.CodeStateSaveFailed, "无法创建唯一导出目录。", destDir, err)
		}
		filesCopied, err := copyDirRecursive(ctx, srcPkg, destPath)
		if err != nil {
			_ = os.RemoveAll(destPath)
			return "", nil, apperr.Wrap(apperr.CodeStateSaveFailed, "导出整包 fastboot 脚本包目录失败。", destPath, err)
		}
		sctx.State.ExportedArtifacts = append(sctx.State.ExportedArtifacts, destPath)
		return fmt.Sprintf("已按命名模板导出整包脚本目录 %s（%d 个文件）", filepath.Base(destPath), filesCopied), []string{destPath}, nil
	}

	// Case 2: Export single or multiple repacked partition images with collision-proof naming.
	var targets []scheme.PartitionSlot
	explicitPart := strings.TrimSpace(sctx.Partition)
	if explicitPart == "" {
		explicitPart = strings.TrimSpace(sctx.ResolvedParams["partition"])
	}
	if explicitPart != "" {
		if slot, err := resolveActiveSlot(sctx); err == nil && slot.RepackedImage != "" {
			targets = []scheme.PartitionSlot{slot}
		}
	} else {
		targets = collectUniquePartitionSlots(sctx.State, true)
	}
	if len(targets) == 0 && sctx.State.LastRepackedImage != "" {
		targets = []scheme.PartitionSlot{{Partition: sctx.State.LastPartition, RepackedImage: sctx.State.LastRepackedImage}}
	}
	if len(targets) == 0 {
		return "", nil, apperr.New(apperr.CodeFileNotFound, "export 步骤未找到已生成的成品镜像。", "")
	}

	multiPart := len(targets) > 1 || sctx.LoopPartitionCount > 1 || len(collectUniquePartitionSlots(sctx.State, true)) > 1
	exported := make([]string, 0, len(targets))
	var lastSummary string
	for _, slot := range targets {
		srcImg := slot.RepackedImage
		part := slot.Partition
		ext := filepath.Ext(srcImg)
		if ext == "" {
			ext = ".img"
		}
		stem := rommeta.RenderPartitionOutputName(tpl, rommeta.OutputNameVars{
			Model:        sctx.Vars["model"],
			Version:      sctx.Vars["version"],
			Region:       pkgInfo.RegionCode,
			Format:       strings.TrimPrefix(strings.ToLower(ext), "."),
			Partition:    part,
			FallbackStem: strings.TrimSuffix(filepath.Base(srcImg), ext),
		}, now, multiPart)
		destFile, sha, n, err := copyFileToUniqueWithSHA256(ctx, srcImg, destDir, stem, ext)
		if err != nil {
			return "", nil, apperr.Wrap(apperr.CodeStateSaveFailed, "导出成品文件失败。", destDir, err)
		}
		sctx.State.ExportedArtifacts = append(sctx.State.ExportedArtifacts, destFile)
		exported = append(exported, destFile)
		lastSummary = fmt.Sprintf("已按命名模板导出 %s（%d 字节，SHA-256 %s…）", filepath.Base(destFile), n, shortHash(sha, 12))
	}
	if len(exported) == 1 {
		return lastSummary, exported, nil
	}
	names := make([]string, 0, len(exported))
	for _, p := range exported {
		names = append(names, filepath.Base(p))
	}
	return fmt.Sprintf("已按防覆盖命名规则导出 %d 个分区镜像：%s", len(exported), strings.Join(names, ", ")), exported, nil
}

func resolveActiveSlot(sctx *scheme.StepContext) (scheme.PartitionSlot, error) {
	key := strings.TrimSpace(sctx.Partition)
	if key == "" {
		key = strings.TrimSpace(sctx.ResolvedParams["partition"])
	}
	if key == "" {
		key = sctx.State.LastPartition
	}
	if key != "" {
		if slot, ok := sctx.State.PartitionSlots[key]; ok && slot.WorkTree != "" {
			return slot, nil
		}
	}
	return scheme.PartitionSlot{}, apperr.New(apperr.CodeContextMissing, "当前步骤缺少已解包的分区上下文（请先执行 unpack_image）。", key)
}

func (s *Service) execSchemeInjectRoot(ctx context.Context, sctx *scheme.StepContext, runOutDir string) (string, []string, error) {
	provider := strings.ToLower(strings.TrimSpace(sctx.ResolvedParams["type"]))
	if provider == "" {
		provider = strings.ToLower(strings.TrimSpace(sctx.ResolvedParams["provider"]))
	}
	if provider == "" {
		return "", nil, apperr.New(apperr.CodeInvalidPath, "inject_root 步骤缺少 type 参数（magisk / kernelsu / apatch）。", "")
	}
	payload := strings.TrimSpace(sctx.ResolvedParams["payload"])
	if payload == "" {
		return "", nil, apperr.New(apperr.CodeInvalidPath, "inject_root 步骤缺少离线载荷 payload 路径（Magisk APK/ZIP、KernelSU Image/ZIP 或 APatch 内核/kpimg）。", provider)
	}

	part := strings.TrimSpace(sctx.Partition)
	if part == "" {
		part = strings.TrimSpace(sctx.ResolvedParams["partition"])
	}
	imgPath := ""
	if part != "" {
		if p, ok := sctx.State.PackageImages[part]; ok {
			imgPath = p
		}
	}
	if imgPath == "" {
		// Prefer init_boot for Magisk if present in package images, otherwise boot, otherwise package_path.
		if provider == bootimg.ProviderMagisk {
			if p, ok := sctx.State.PackageImages["init_boot"]; ok {
				part, imgPath = "init_boot", p
			}
		}
		if imgPath == "" {
			if p, ok := sctx.State.PackageImages["boot"]; ok {
				part, imgPath = "boot", p
			}
		}
		if imgPath == "" {
			imgPath = strings.TrimSpace(sctx.Vars["package_path"])
			if part == "" {
				part = inferPartitionNameFromPath(imgPath)
			}
		}
	}
	if imgPath == "" {
		return "", nil, apperr.New(apperr.CodeInvalidPath, "inject_root 未找到可修补的 boot / init_boot 镜像路径。", provider)
	}
	if err := validatePartitionName(part); err != nil {
		return "", nil, err
	}

	parseBoolParam := func(key string, def bool) bool {
		v := strings.ToLower(strings.TrimSpace(sctx.ResolvedParams[key]))
		if v == "" {
			return def
		}
		return v == "true" || v == "1" || v == "yes"
	}

	outDir := filepath.Join(runOutDir, "root-injected", part)
	runner := executil.NewRunner(s.logger)
	res, err := bootimg.InjectRoot(ctx, bootimg.RootInjectRequest{
		Provider:         provider,
		InputImagePath:   imgPath,
		PayloadPath:      payload,
		AuxLKMPath:       strings.TrimSpace(sctx.ResolvedParams["aux_lkm"]),
		KPToolsPath:      strings.TrimSpace(sctx.ResolvedParams["kptools"]),
		SuperKey:         strings.TrimSpace(sctx.ResolvedParams["super_key"]),
		OutputDir:        outDir,
		KeepVerity:       parseBoolParam("keep_verity", true),
		KeepForceEncrypt: parseBoolParam("keep_force_encrypt", true),
		PatchVBMetaFlag:  parseBoolParam("patch_vbmeta_flag", false),
		RecoveryMode:     parseBoolParam("recovery_mode", false),
		PreserveSize:     parseBoolParam("preserve_size", true),
	}, runner)
	if err != nil {
		return "", nil, err
	}
	slot := sctx.State.PartitionSlots[part]
	slot.Partition = part
	slot.RepackedImage = res.OutputImagePath
	sctx.State.PartitionSlots[part] = slot
	sctx.State.LastRepackedImage = res.OutputImagePath
	sctx.State.LastPartition = part
	return fmt.Sprintf("已完成 %s 离线注入（%s -> %s，回读校验通过）", provider, part, filepath.Base(res.OutputImagePath)), []string{res.OutputImagePath, res.ReportJSONPath, res.ReportMDPath}, nil
}

func (s *Service) execSchemeRepackSuper(ctx context.Context, cfg settings.GlobalSettings, doc scheme.Document, sctx *scheme.StepContext, runOutDir string) (string, []string, error) {
	sourceSuper := strings.TrimSpace(sctx.ResolvedParams["source"])
	if sourceSuper == "" {
		sourceSuper = strings.TrimSpace(sctx.ResolvedParams["super_image"])
	}
	if sourceSuper == "" && sctx.State != nil && sctx.State.PackageImages != nil {
		sourceSuper = strings.TrimSpace(sctx.State.PackageImages["super"])
	}
	if sourceSuper == "" {
		if pkg := strings.TrimSpace(sctx.Vars["package_path"]); pkg != "" {
			if probe, err := superimage.Open(ctx, pkg, 0); err == nil {
				_ = probe.Close()
				sourceSuper = pkg
			}
		}
	}
	if sourceSuper == "" {
		return "", nil, apperr.New(apperr.CodeFileNotFound, "repack_super 未找到源 super.img（请先通过 unpack_package 提取或在 params.source 指定 super 路径）。", "")
	}

	var slotNum uint32
	if rawSlot := strings.TrimSpace(sctx.ResolvedParams["slot"]); rawSlot != "" {
		v, err := strconv.ParseUint(rawSlot, 10, 32)
		if err != nil {
			return "", nil, apperr.New(apperr.CodeConfigParseFailed, fmt.Sprintf("repack_super 槽位参数 slot=%q 无效。", rawSlot), rawSlot)
		}
		slotNum = uint32(v)
	}
	sparseMode := strings.TrimSpace(sctx.ResolvedParams["sparse_mode"])
	if sparseMode == "" {
		sparseMode = "keep"
	}
	allowResize := false
	if rawResize := strings.ToLower(strings.TrimSpace(sctx.ResolvedParams["allow_resize"])); rawResize == "true" || rawResize == "1" || rawResize == "yes" {
		allowResize = true
	}

	superImg, err := superimage.Open(ctx, sourceSuper, slotNum)
	if err != nil {
		return "", nil, err
	}
	defer superImg.Close()

	// Build partition name lookup inside the opened super slot.
	partByLower := make(map[string]string, len(superImg.Layout.Partitions))
	for _, p := range superImg.Layout.Partitions {
		partByLower[strings.ToLower(p.Name)] = p.Name
	}
	matchSuperPartition := func(name string) (string, bool) {
		low := strings.ToLower(strings.TrimSpace(name))
		if low == "" || low == "super" {
			return "", false
		}
		if exact, ok := partByLower[low]; ok {
			return exact, true
		}
		suffix := "_a"
		if slotNum == 1 {
			suffix = "_b"
		}
		if matched, ok := partByLower[low+suffix]; ok {
			return matched, true
		}
		for _, alt := range []string{"_a", "_b"} {
			if matched, ok := partByLower[low+alt]; ok {
				return matched, true
			}
		}
		return "", false
	}

	replByPart := make(map[string]superimage.Replacement)
	if explicitPart := strings.TrimSpace(sctx.ResolvedParams["partition"]); explicitPart != "" {
		if explicitRepl := strings.TrimSpace(sctx.ResolvedParams["replacement"]); explicitRepl != "" {
			if matched, ok := matchSuperPartition(explicitPart); ok {
				replByPart[strings.ToLower(matched)] = superimage.Replacement{Partition: matched, Path: explicitRepl}
			} else {
				replByPart[strings.ToLower(explicitPart)] = superimage.Replacement{Partition: explicitPart, Path: explicitRepl}
			}
		}
	}
	for _, slot := range collectUniquePartitionSlots(sctx.State, true) {
		if matched, ok := matchSuperPartition(slot.Partition); ok {
			key := strings.ToLower(matched)
			if _, exists := replByPart[key]; !exists {
				replByPart[key] = superimage.Replacement{Partition: matched, Path: slot.RepackedImage}
			}
		}
	}
	replacements := make([]superimage.Replacement, 0, len(replByPart))
	for _, r := range replByPart {
		replacements = append(replacements, r)
	}
	slices.SortFunc(replacements, func(a, b superimage.Replacement) int {
		return strings.Compare(a.Partition, b.Partition)
	})

	tools, err := s.tools.EnsurePartitionTools(cfg.Paths.ToolsWorkDir)
	if err != nil {
		return "", nil, err
	}

	superDir := filepath.Join(runOutDir, "super")
	if err := os.MkdirAll(superDir, 0o755); err != nil {
		return "", nil, apperr.Wrap(apperr.CodeStateSaveFailed, "无法创建 super 重组输出目录。", superDir, err)
	}
	outSuper := filepath.Join(superDir, "super.img")
	_ = os.Remove(outSuper)

	built, err := superImg.RepackWithOptions(ctx, tools, s.runner, outSuper, superimage.RepackOptions{
		Replacements:     replacements,
		OutputSparseMode: sparseMode,
		AllowResize:      allowResize,
	}, nil)
	if err != nil {
		return "", nil, err
	}

	if sctx.State.PackageImages == nil {
		sctx.State.PackageImages = make(map[string]string)
	}
	if sctx.State.PartitionSlots == nil {
		sctx.State.PartitionSlots = make(map[string]scheme.PartitionSlot)
	}
	sctx.State.PackageImages["super"] = built.ImagePath
	sctx.State.PartitionSlots["super"] = scheme.PartitionSlot{
		Partition:     "super",
		SourceImage:   sourceSuper,
		RepackedImage: built.ImagePath,
	}
	sctx.State.LastPartition = "super"
	sctx.State.LastRepackedImage = built.ImagePath

	return fmt.Sprintf("super.img 重组并通过回读校验（替换 %d 分区 · %d 字节 · sparse=%t）",
		len(replacements), built.SizeBytes, built.Sparse), []string{built.ImagePath}, nil
}

func (s *Service) resolveSchemeAVBKey(rawKey, expectedSHA string) (string, string, error) {
	trimmed := strings.TrimSpace(rawKey)
	if trimmed == "" {
		return "", "", apperr.New(apperr.CodeKeyInvalid, "sign_avb 缺少签名密钥参数 params.key（支持本地密钥库 SHA-256 指纹或 PEM 私钥文件路径）。", "")
	}

	// 1. Exact 64-hex SHA-256 lookup in stored AVB keyring.
	lowHex := strings.ToLower(strings.TrimSuffix(trimmed, ".ofkey"))
	if avbFingerprint.MatchString(lowHex) {
		stored := s.storedKey(lowHex)
		if fi, err := os.Stat(stored.Path); err == nil && fi.Mode().IsRegular() {
			if expectedSHA != "" && !strings.EqualFold(expectedSHA, stored.SHA256) {
				return "", "", apperr.New(apperr.CodeKeyInvalid, "指定的 AVB 密钥指纹与 params.key_sha256 不一致。", lowHex)
			}
			return stored.Path, stored.SHA256, nil
		}
	}

	// 2. Prefix/name match in stored AVB keyring (e.g. 8+ hex prefix).
	if len(lowHex) >= 8 {
		if listResp := s.ListAVBKeys(); listResp.OK {
			var matches []storedAVBKey
			for _, k := range listResp.Data {
				if strings.HasPrefix(k.SHA256, lowHex) || strings.EqualFold(filepath.Base(k.Path), trimmed) {
					matches = append(matches, k)
				}
			}
			if len(matches) == 1 {
				if expectedSHA != "" && !strings.EqualFold(expectedSHA, matches[0].SHA256) {
					return "", "", apperr.New(apperr.CodeKeyInvalid, "匹配到的密钥库指纹与 params.key_sha256 不一致。", matches[0].SHA256)
				}
				return matches[0].Path, matches[0].SHA256, nil
			}
		}
	}

	// 3. Treat as PEM / .ofkey file path and inspect via avb.InspectSigningKey.
	cleanPath := filepath.Clean(trimmed)
	info, err := avb.InspectSigningKey(cleanPath)
	if err != nil {
		return "", "", err
	}
	if expectedSHA != "" && !strings.EqualFold(expectedSHA, info.SHA256) {
		return "", "", apperr.New(apperr.CodeKeyInvalid, "PEM 私钥的公钥指纹与 params.key_sha256 不一致。", info.SHA256)
	}
	return cleanPath, info.SHA256, nil
}

func (s *Service) execSchemeSignAVB(ctx context.Context, sctx *scheme.StepContext, runOutDir string) (string, []string, error) {
	rawKey := strings.TrimSpace(sctx.ResolvedParams["key"])
	if rawKey == "" {
		rawKey = strings.TrimSpace(sctx.ResolvedParams["key_path"])
	}
	expectedSHA := strings.TrimSpace(sctx.ResolvedParams["key_sha256"])
	keyPath, keySHA, err := s.resolveSchemeAVBKey(rawKey, expectedSHA)
	if err != nil {
		return "", nil, err
	}

	mode := strings.ToLower(strings.TrimSpace(sctx.ResolvedParams["mode"]))
	if mode == "" {
		if strings.TrimSpace(sctx.ResolvedParams["flags"]) != "" {
			mode = "flags"
		} else if len(collectUniquePartitionSlots(sctx.State, true)) > 0 {
			mode = "footer"
		} else {
			mode = "vbmeta"
		}
	}

	outDir := filepath.Join(runOutDir, "avb-signed")
	if err := os.MkdirAll(outDir, 0o755); err != nil {
		return "", nil, apperr.Wrap(apperr.CodeStateSaveFailed, "无法创建 AVB 签名输出目录。", outDir, err)
	}

	parseFlags := func(required bool) (uint32, bool, error) {
		raw := strings.TrimSpace(sctx.ResolvedParams["flags"])
		if raw == "" {
			if required {
				return 0, false, apperr.New(apperr.CodeAVBDescriptorFailed, "sign_avb mode=flags 必须提供 params.flags（0–3）。", "")
			}
			return 0, false, nil
		}
		v, pErr := strconv.ParseUint(raw, 10, 32)
		if pErr != nil || uint32(v) > avb.FlagDisableAll {
			return 0, false, apperr.New(apperr.CodeAVBDescriptorFailed, "AVB flags 仅支持 0、1、2 或 3。", raw)
		}
		return uint32(v), true, nil
	}

	switch mode {
	case "footer":
		var targets []scheme.PartitionSlot
		explicitPart := strings.TrimSpace(sctx.Partition)
		if explicitPart == "" {
			explicitPart = strings.TrimSpace(sctx.ResolvedParams["partition"])
		}
		if explicitPart != "" {
			if slot, ok := sctx.State.PartitionSlots[explicitPart]; ok && strings.TrimSpace(slot.RepackedImage) != "" {
				targets = []scheme.PartitionSlot{slot}
			}
		} else {
			targets = collectUniquePartitionSlots(sctx.State, true)
		}
		if len(targets) == 0 {
			return "", nil, apperr.New(apperr.CodeFileNotFound, "sign_avb (mode=footer) 未找到已回打包的分区镜像。", explicitPart)
		}

		artifacts := make([]string, 0, len(targets))
		for _, slot := range targets {
			templatePath := strings.TrimSpace(sctx.ResolvedParams["template"])
			if templatePath == "" {
				templatePath = strings.TrimSpace(slot.SourceImage)
			}
			if templatePath == "" && sctx.State != nil && sctx.State.PackageImages != nil {
				templatePath = strings.TrimSpace(sctx.State.PackageImages[slot.Partition])
			}
			if templatePath == "" {
				return "", nil, apperr.New(apperr.CodeFileNotFound, fmt.Sprintf("sign_avb 缺少分区 %s 的原始 AVB Footer 模板镜像。", slot.Partition), slot.Partition)
			}
			outImg, aErr := reserveUniqueFilePath(outDir, slot.Partition+"-signed", ".img")
			if aErr != nil {
				return "", nil, apperr.Wrap(apperr.CodeStateSaveFailed, "无法原子分配签名输出路径。", outDir, aErr)
			}
			stageImg, stErr := makeUnclaimedStagePath(outDir, ".avb-stage-*.img")
			if stErr != nil {
				_ = os.Remove(outImg)
				return "", nil, stErr
			}
			wantSparse := strings.EqualFold(strings.TrimSpace(sctx.ResolvedParams["sparse"]), "true")
			if !wantSparse {
				if insp, iErr := avb.InspectImage(ctx, templatePath); iErr == nil && insp.Sparse {
					wantSparse = true
				}
			}
			var signErr error
			if wantSparse {
				_, signErr = avb.SignSparseFooter(ctx, templatePath, slot.RepackedImage, keyPath, keySHA, stageImg, nil)
			} else {
				_, signErr = avb.SignHashFooter(ctx, templatePath, slot.RepackedImage, keyPath, keySHA, stageImg, nil)
			}
			if signErr != nil {
				_ = os.Remove(stageImg)
				_ = os.Remove(outImg)
				return "", nil, signErr
			}
			if mvErr := os.Rename(stageImg, outImg); mvErr != nil {
				_ = os.Remove(stageImg)
				_ = os.Remove(outImg)
				return "", nil, mvErr
			}
			// Update slot RepackedImage so downstream repack_package / export uses the signed image.
			oldRepacked := slot.RepackedImage
			slot.RepackedImage = outImg
			sctx.State.PartitionSlots[slot.Partition] = slot
			for k, existing := range sctx.State.PartitionSlots {
				if existing.RepackedImage != "" && pathIdentity(existing.RepackedImage) == pathIdentity(oldRepacked) {
					existing.RepackedImage = outImg
					sctx.State.PartitionSlots[k] = existing
				}
			}
			sctx.State.LastRepackedImage = outImg
			sctx.State.LastPartition = slot.Partition
			artifacts = append(artifacts, outImg)
		}
		return fmt.Sprintf("已完成 %d 个分区的 AVB Footer 离线签名（公钥 %s…）", len(artifacts), shortHash(keySHA, 12)), artifacts, nil

	case "vbmeta", "flags":
		flagsVal, hasFlags, fErr := parseFlags(mode == "flags")
		if fErr != nil {
			return "", nil, fErr
		}
		vbSource := strings.TrimSpace(sctx.ResolvedParams["source"])
		if vbSource == "" {
			vbSource = strings.TrimSpace(sctx.ResolvedParams["vbmeta"])
		}
		if vbSource == "" && sctx.State != nil && sctx.State.PackageImages != nil {
			vbSource = strings.TrimSpace(sctx.State.PackageImages["vbmeta"])
		}
		if vbSource == "" {
			if pkg := strings.TrimSpace(sctx.Vars["package_path"]); pkg != "" {
				if insp, iErr := avb.InspectImage(ctx, pkg); iErr == nil && insp.Kind == "vbmeta" {
					vbSource = pkg
				}
			}
		}
		if vbSource == "" {
			return "", nil, apperr.New(apperr.CodeFileNotFound, "sign_avb 未找到源 vbmeta.img（请在 params.source 指定或先通过 unpack_package 提取）。", "")
		}

		partName := inferPartitionNameFromPath(vbSource)
		if partName == "" {
			partName = "vbmeta"
		}
		outImg, aErr := reserveUniqueFilePath(outDir, partName, ".img")
		if aErr != nil {
			return "", nil, apperr.Wrap(apperr.CodeStateSaveFailed, "无法原子分配 vbmeta 签名输出路径。", outDir, aErr)
		}
		stageImg, stErr := makeUnclaimedStagePath(outDir, ".avb-stage-*.img")
		if stErr != nil {
			_ = os.Remove(outImg)
			return "", nil, stErr
		}

		var (
			signRes avb.SignResult
			signErr error
		)
		targetPart := strings.TrimSpace(sctx.ResolvedParams["partition"])
		if hasFlags {
			signRes, signErr = avb.SignStandaloneWithFlags(ctx, vbSource, keyPath, keySHA, flagsVal, stageImg, nil)
		} else if targetPart != "" {
			var replImg string
			if slot, ok := sctx.State.PartitionSlots[targetPart]; ok && strings.TrimSpace(slot.RepackedImage) != "" {
				replImg = slot.RepackedImage
			} else if p := strings.TrimSpace(sctx.ResolvedParams["replacement"]); p != "" {
				replImg = p
			}
			if replImg == "" {
				_ = os.Remove(stageImg)
				_ = os.Remove(outImg)
				return "", nil, apperr.New(apperr.CodeFileNotFound, fmt.Sprintf("sign_avb 未找到分区 %s 的替换镜像以更新 vbmeta 摘要。", targetPart), targetPart)
			}
			signRes, signErr = avb.SignWithPartitionHash(ctx, vbSource, targetPart, replImg, keyPath, keySHA, stageImg, nil)
		} else {
			signRes, signErr = avb.SignStandalone(ctx, vbSource, keyPath, keySHA, stageImg, nil)
		}
		if signErr != nil {
			_ = os.Remove(stageImg)
			_ = os.Remove(outImg)
			return "", nil, signErr
		}
		if mvErr := os.Rename(stageImg, outImg); mvErr != nil {
			_ = os.Remove(stageImg)
			_ = os.Remove(outImg)
			return "", nil, mvErr
		}

		if sctx.State.PackageImages == nil {
			sctx.State.PackageImages = make(map[string]string)
		}
		if sctx.State.PartitionSlots == nil {
			sctx.State.PartitionSlots = make(map[string]scheme.PartitionSlot)
		}
		sctx.State.PackageImages[partName] = outImg
		sctx.State.PartitionSlots[partName] = scheme.PartitionSlot{
			Partition:     partName,
			SourceImage:   vbSource,
			RepackedImage: outImg,
		}
		sctx.State.LastPartition = partName
		sctx.State.LastRepackedImage = outImg

		return fmt.Sprintf("已完成 vbmeta 离线签名（mode=%s · flags=%d · 公钥 %s…）",
			mode, signRes.After.Flags, shortHash(keySHA, 12)), []string{outImg}, nil

	default:
		return "", nil, apperr.New(apperr.CodeUnsupportedFormat, fmt.Sprintf("sign_avb 不支持的签名模式 %q（仅支持 footer / vbmeta / flags）。", mode), mode)
	}
}

func shortHash(s string, n int) string {
	if n <= 0 || len(s) <= n {
		return s
	}
	return s[:n]
}
