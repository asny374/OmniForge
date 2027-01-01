package app

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"omniforge/internal/core/apperr"
	"omniforge/internal/core/bootimg"
	"omniforge/internal/core/sysinfo"
	"omniforge/internal/core/taskqueue"
	"omniforge/internal/core/toolset"
)

// VendorBootWorkDirSummary describes an unpacked vendor_boot v3/v4 workspace discovered on disk.
type VendorBootWorkDirSummary struct {
	WorkDir       string `json:"workDir"`
	ProjectName   string `json:"projectName"`
	Engine        string `json:"engine,omitempty"`
	HeaderVersion uint32 `json:"headerVersion"`
	PageSize      uint32 `json:"pageSize"`
	RamdiskCount  int    `json:"ramdiskCount"`
	HasDTB        bool   `json:"hasDtb"`
	HasBootconfig bool   `json:"hasBootconfig"`
	Cmdline       string `json:"cmdline"`
	Bootconfig    string `json:"bootconfig"`
	FstabCount    int    `json:"fstabCount"`
}

// InspectVendorBoot parses a v3/v4 vendor_boot.img strictly read-only.
func (s *Service) InspectVendorBoot(imagePath string) Response[bootimg.VendorBootInfo] {
	cleanSrc := strings.TrimSpace(imagePath)
	if cleanSrc == "" {
		return errResp[bootimg.VendorBootInfo](s.logger, "vendor_boot", apperr.New(apperr.CodeInvalidPath, "请选择 vendor_boot.img 镜像文件。", ""))
	}
	pv, err := bootimg.ParseVendorBootFile(cleanSrc)
	if err != nil {
		return errResp[bootimg.VendorBootInfo](s.logger, "vendor_boot", err)
	}
	s.logger.Info("vendor_boot", fmt.Sprintf("vendor_boot 解析完成: %s (v%d)", filepath.Base(cleanSrc), pv.Info.HeaderVersion),
		fmt.Sprintf("path=%s pageSize=%d fragments=%d dtb=%d bootconfig=%d", cleanSrc, pv.Info.PageSize, len(pv.Info.RamdiskFragments), pv.Info.DTBSize, pv.Info.BootconfigSize))
	return okResp(pv.Info)
}

// UnpackVendorBoot asynchronously unpacks a v3/v4 vendor_boot.img into a managed `VendorBoot解包-*` directory.
func (s *Service) UnpackVendorBoot(imagePath, outputRoot string) Response[string] {
	return s.UnpackVendorBootWithEngine(imagePath, outputRoot, bootimg.EngineBuiltin)
}

// UnpackVendorBootWithEngine unpacks vendor_boot.img using either "builtin" or external "magiskboot".
func (s *Service) UnpackVendorBootWithEngine(imagePath, outputRoot, engine string) Response[string] {
	s.workspaceMu.RLock()
	defer s.workspaceMu.RUnlock()

	cleanSrc := strings.TrimSpace(imagePath)
	if cleanSrc == "" {
		return errResp[string](s.logger, "vendor_boot", apperr.New(apperr.CodeInvalidPath, "请选择 vendor_boot.img 镜像文件。", ""))
	}
	eng := strings.ToLower(strings.TrimSpace(engine))
	if eng == "" {
		eng = bootimg.EngineBuiltin
	}
	if eng != bootimg.EngineBuiltin && eng != bootimg.EngineMagiskboot {
		return errResp[string](s.logger, "vendor_boot", apperr.New(apperr.CodeInvalidPath, fmt.Sprintf("不支持的 vendor_boot 解包引擎：%s", engine), engine))
	}
	var mbPath string
	if eng == bootimg.EngineMagiskboot {
		st, err := s.resolveExternalTool(toolset.ToolMagiskboot)
		if err != nil {
			return errResp[string](s.logger, "vendor_boot", err)
		}
		mbPath = st.Path
	}
	root := strings.TrimSpace(outputRoot)
	if root == "" {
		root = s.settingsMgr.Get().Paths.ProjectsDir
	}

	taskID, err := s.queue.Submit("vendor_boot_unpack", "解包 vendor_boot · "+filepath.Base(cleanSrc), func(ctx context.Context, rep taskqueue.Reporter) (any, error) {
		rep.Report(10, "正在解析 vendor_boot 头部与分段")
		if err := os.MkdirAll(root, 0o755); err != nil {
			return nil, apperr.Wrap(apperr.CodeInvalidPath, "无法创建 vendor_boot 解包根目录。", root, err)
		}
		canonRoot, err := canonicalDir(root)
		if err != nil {
			return nil, err
		}
		base := inferPartitionLabelFromSource(cleanSrc)
		if base == "" {
			base = "vendor_boot"
		}
		dir, err := createReadableDir(canonRoot, "VendorBoot解包", base)
		if err != nil {
			return nil, apperr.Wrap(apperr.CodeInvalidPath, "无法创建 vendor_boot 解包目录。", canonRoot, err)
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

		rep.Report(45, "正在提取 vendor_ramdisk、DTB 与 bootconfig")
		var res bootimg.VendorBootUnpackResult
		if eng == bootimg.EngineMagiskboot {
			res, err = bootimg.UnpackVendorBootWithMagiskboot(ctx, mbPath, cleanSrc, dir)
		} else {
			res, err = bootimg.UnpackVendorBootToDir(cleanSrc, dir)
		}
		if err != nil {
			return nil, err
		}
		complete = true
		rep.Report(100, "vendor_boot 解包完成")
		s.logger.Info("vendor_boot", "vendor_boot 解包完成: "+filepath.Base(cleanSrc),
			fmt.Sprintf("engine=%s dir=%s v%d fragments=%d", eng, dir, res.Info.HeaderVersion, len(res.Fragments)))
		return res, nil
	})
	if err != nil {
		return errResp[string](s.logger, "vendor_boot", err)
	}
	return okResp(taskID)
}

// RepackVendorBoot asynchronously repacks an unpacked vendor_boot directory into a managed `VendorBoot回打包-*` directory.
func (s *Service) RepackVendorBoot(workDir string, opts bootimg.VendorBootRepackOptions, outputRoot string) Response[string] {
	s.workspaceMu.RLock()
	defer s.workspaceMu.RUnlock()

	cleanWork := strings.TrimSpace(workDir)
	if cleanWork == "" {
		return errResp[string](s.logger, "vendor_boot", apperr.New(apperr.CodeInvalidPath, "请选择已解包的 vendor_boot 工作目录。", ""))
	}
	useEngine := strings.ToLower(strings.TrimSpace(opts.Engine))
	if useEngine == "" {
		if m, mErr := bootimg.ReadVendorBootMeta(cleanWork); mErr == nil {
			useEngine = strings.ToLower(strings.TrimSpace(m.Engine))
		}
	}
	if useEngine == "" {
		useEngine = bootimg.EngineBuiltin
	}
	var mbPath string
	if useEngine == bootimg.EngineMagiskboot {
		st, err := s.resolveExternalTool(toolset.ToolMagiskboot)
		if err != nil {
			return errResp[string](s.logger, "vendor_boot", err)
		}
		mbPath = st.Path
	}
	root := strings.TrimSpace(outputRoot)
	if root == "" {
		root = s.settingsMgr.Get().Paths.ProjectsDir
	}

	taskID, err := s.queue.Submit("vendor_boot_repack", "回打包 vendor_boot · "+filepath.Base(cleanWork), func(ctx context.Context, rep taskqueue.Reporter) (any, error) {
		lockTarget := cleanWork
		if canon, cErr := canonicalDir(cleanWork); cErr == nil {
			lockTarget = canon
		}
		unlock, lErr := s.lockProjectContext(ctx, lockTarget)
		if lErr != nil {
			return nil, lErr
		}
		defer unlock()

		rep.Report(12, "正在准备 vendor_boot 回打包输出目录")
		if err := os.MkdirAll(root, 0o755); err != nil {
			return nil, apperr.Wrap(apperr.CodeInvalidPath, "无法创建 vendor_boot 回打包根目录。", root, err)
		}
		canonRoot, err := canonicalDir(root)
		if err != nil {
			return nil, err
		}
		workLabel := strings.TrimPrefix(strings.TrimPrefix(filepath.Base(cleanWork), "VendorBoot解包_"), "VendorBoot解包-")
		if strings.TrimSpace(workLabel) == "" {
			workLabel = "vendor_boot"
		}
		outDir, err := createReadableDir(canonRoot, "VendorBoot回打包", workLabel)
		if err != nil {
			return nil, apperr.Wrap(apperr.CodeImageRepackFailed, "无法创建 vendor_boot 回打包输出目录。", canonRoot, err)
		}
		canonOut, cErr := canonicalDir(outDir)
		if cErr != nil {
			canonOut = outDir
		}
		if err := s.recordProjectOutput(canonOut); err != nil {
			_ = os.RemoveAll(outDir)
			return nil, err
		}
		complete := false
		defer func() {
			if !complete {
				_ = os.RemoveAll(outDir)
				s.removeProjectOutputRecord(canonOut)
			}
		}()

		rep.Report(50, "正在打包 vendor_ramdisk、头部并执行回读校验")
		var res bootimg.VendorBootRepackResult
		if useEngine == bootimg.EngineMagiskboot {
			res, err = bootimg.RepackVendorBootWithMagiskboot(ctx, mbPath, cleanWork, outDir, opts)
		} else {
			res, err = bootimg.RepackVendorBootFromDir(cleanWork, outDir, opts)
		}
		if err != nil {
			return nil, err
		}
		complete = true
		rep.Report(100, "vendor_boot 回打包与回读校验通过")
		s.logger.Info("vendor_boot", "vendor_boot 回打包完成",
			fmt.Sprintf("work=%s out=%s bytes=%d sha256=%s", cleanWork, res.ImagePath, res.ImageBytes, res.ImageSHA256))
		return res, nil
	})
	if err != nil {
		return errResp[string](s.logger, "vendor_boot", err)
	}
	return okResp(taskID)
}

// ListVendorBootWorkDirs scans ProjectsDir and project-outputs for unpacked vendor_boot workspaces.
func (s *Service) ListVendorBootWorkDirs() Response[[]VendorBootWorkDirSummary] {
	s.workspaceMu.RLock()
	defer s.workspaceMu.RUnlock()

	roots := []string{s.settingsMgr.Get().Paths.ProjectsDir, filepath.Join(s.dataRoot, "projects")}
	outStateDirs := []string{s.projectOutputsDir(), filepath.Join(s.dataRoot, "project-outputs")}
	candidates := make([]string, 0, 16)
	seen := make(map[string]bool)
	addCandidate := func(dir string) {
		dir = sysinfo.ExpandLongPath(dir)
		k := pathIdentity(dir)
		if seen[k] {
			return
		}
		seen[k] = true
		candidates = append(candidates, dir)
	}

	for _, outStateDir := range outStateDirs {
		if entries, err := os.ReadDir(outStateDir); err == nil {
			for _, de := range entries {
				if de.IsDir() || !strings.HasSuffix(de.Name(), ".json") {
					continue
				}
				raw, err := os.ReadFile(filepath.Join(outStateDir, de.Name()))
				if err != nil {
					continue
				}
				var dirStr string
				if json.Unmarshal(raw, &dirStr) == nil && strings.TrimSpace(dirStr) != "" {
					addCandidate(dirStr)
					continue
				}
				var rec struct {
					Path string `json:"path"`
				}
				if json.Unmarshal(raw, &rec) == nil && strings.TrimSpace(rec.Path) != "" {
					addCandidate(rec.Path)
				}
			}
		}
	}
	for _, root := range roots {
		if entries, err := os.ReadDir(root); err == nil {
			for _, de := range entries {
				if !de.IsDir() {
					continue
				}
				entryDir := filepath.Join(root, de.Name())
				if strings.HasPrefix(de.Name(), "VendorBoot解包-") || strings.HasPrefix(de.Name(), "VendorBoot解包_") {
					addCandidate(entryDir)
				}
				if kernelEntries, kErr := os.ReadDir(filepath.Join(entryDir, wsDirKernelBoot)); kErr == nil {
					for _, ke := range kernelEntries {
						if ke.IsDir() {
							addCandidate(filepath.Join(entryDir, wsDirKernelBoot, ke.Name()))
						}
					}
				}
			}
		}
	}

	type workItem struct {
		summary VendorBootWorkDirSummary
		modUnix int64
	}
	found := make([]workItem, 0, len(candidates))
	for _, dir := range candidates {
		metaPath := filepath.Join(dir, bootimg.VendorBootMetaFileName)
		raw, err := os.ReadFile(metaPath)
		if err != nil {
			continue
		}
		var meta bootimg.VendorBootMeta
		if json.Unmarshal(raw, &meta) != nil || meta.SchemaVersion != 1 {
			continue
		}
		ramdiskCount := len(meta.Fragments)
		if ramdiskCount == 0 && (meta.RamdiskExtracted || meta.Info.VendorRamdiskSize > 0) {
			ramdiskCount = 1
		}
		fstabCount := 0
		if fstabs, fErr := bootimg.ScanFstabFiles(dir); fErr == nil {
			fstabCount = len(fstabs)
		}
		var modUnix int64
		if st, sErr := os.Stat(dir); sErr == nil {
			modUnix = st.ModTime().UnixNano()
		}
		found = append(found, workItem{
			summary: VendorBootWorkDirSummary{
				WorkDir:       dir,
				ProjectName:   friendlyWorkspaceProjectName(dir),
				Engine:        meta.Engine,
				HeaderVersion: meta.Info.HeaderVersion,
				PageSize:      meta.Info.PageSize,
				RamdiskCount:  ramdiskCount,
				HasDTB:        meta.HasDTB,
				HasBootconfig: meta.HasBootconfig,
				Cmdline:       meta.Info.Cmdline,
				Bootconfig:    meta.Info.Bootconfig,
				FstabCount:    fstabCount,
			},
			modUnix: modUnix,
		})
	}

	slices.SortFunc(found, func(a, b workItem) int {
		if a.modUnix != b.modUnix {
			if a.modUnix > b.modUnix {
				return -1
			}
			return 1
		}
		return strings.Compare(a.summary.WorkDir, b.summary.WorkDir)
	})
	items := make([]VendorBootWorkDirSummary, 0, len(found))
	for _, it := range found {
		items = append(items, it.summary)
	}
	return okResp(items)
}

// ScanFstabInDir safely scans rootDir (e.g. an unpacked vendor_boot or vendor worktree) for Android fstab.* files.
func (s *Service) ScanFstabInDir(rootDir string) Response[[]bootimg.FstabFileInfo] {
	cleanRoot := strings.TrimSpace(rootDir)
	if cleanRoot == "" {
		return errResp[[]bootimg.FstabFileInfo](s.logger, "fstab", apperr.New(apperr.CodeInvalidPath, "请指定要扫描 fstab 的目录。", ""))
	}
	files, err := bootimg.ScanFstabFiles(cleanRoot)
	if err != nil {
		return errResp[[]bootimg.FstabFileInfo](s.logger, "fstab", err)
	}
	if files == nil {
		files = []bootimg.FstabFileInfo{}
	}
	return okResp(files)
}

// PatchFstabInDir patches one fstab file inside rootDir with automatic `.bak` backup and project locking.
func (s *Service) PatchFstabInDir(rootDir, relPath string, opts bootimg.FstabPatchOptions) Response[bootimg.FstabPatchResult] {
	s.workspaceMu.RLock()
	defer s.workspaceMu.RUnlock()

	cleanRoot := strings.TrimSpace(rootDir)
	if cleanRoot == "" || strings.TrimSpace(relPath) == "" {
		return errResp[bootimg.FstabPatchResult](s.logger, "fstab", apperr.New(apperr.CodeInvalidPath, "请指定 fstab 所在目录与目标文件相对路径。", ""))
	}
	hasFsConv := strings.TrimSpace(opts.ConvertFsFrom) != "" && strings.TrimSpace(opts.ConvertFsTo) != "" && !strings.EqualFold(opts.ConvertFsFrom, opts.ConvertFsTo)
	if !opts.DisableAVB && !opts.DisableEncryption && !hasFsConv {
		return errResp[bootimg.FstabPatchResult](s.logger, "fstab", apperr.New(apperr.CodeInvalidPath, "请至少选择一项 fstab 修补选项（去 AVB、去强制加密或文件系统转换）。", ""))
	}

	lockTarget := cleanRoot
	if project, err := s.resolvePartitionProject(cleanRoot); err == nil {
		lockTarget = project.WorkTree
	} else if canon, err := canonicalDir(cleanRoot); err == nil {
		lockTarget = canon
	}
	unlock, writeErr := s.lockProjectForWrite(lockTarget)
	if writeErr != nil {
		return errResp[bootimg.FstabPatchResult](s.logger, "project", writeErr)
	}
	defer unlock()

	res, err := bootimg.PatchFstabFile(cleanRoot, relPath, opts)
	if err != nil {
		return errResp[bootimg.FstabPatchResult](s.logger, "fstab", err)
	}
	s.logger.Info("fstab", fmt.Sprintf("fstab 修补完成: %s（修改 %d 行）", relPath, res.ChangedLines),
		fmt.Sprintf("path=%s backup=%s disableAvb=%t disableEnc=%t fs=%s->%s",
			res.Path, res.BackupPath, opts.DisableAVB, opts.DisableEncryption, opts.ConvertFsFrom, opts.ConvertFsTo))
	return okResp(res)
}
