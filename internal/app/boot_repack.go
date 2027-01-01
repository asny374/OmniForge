package app

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"omniforge/internal/core/apperr"
	"omniforge/internal/core/bootimg"
	"omniforge/internal/core/sysinfo"
	"omniforge/internal/core/taskqueue"
	"omniforge/internal/core/toolset"
)

type BootWorkDirSummary struct {
	WorkDir          string                   `json:"workDir"`
	ProjectName      string                   `json:"projectName"`
	RamdiskDir       string                   `json:"ramdiskDir,omitempty"`
	ModTime          string                   `json:"modTime"`
	Meta             bootimg.UnpackedBootMeta `json:"meta"`
}

type BootRepackExport struct {
	bootimg.RepackDirResult
	OutputDir  string `json:"outputDir"`
	ReportPath string `json:"reportPath"`
}

func (s *Service) UnpackBootImage(imagePath, outputRoot string) Response[string] {
	return s.UnpackBootImageWithEngine(imagePath, outputRoot, bootimg.EngineBuiltin)
}

// UnpackBootImageWithEngine unpacks boot.img / init_boot.img using either the built-in Go engine
// ("builtin") or external magiskboot ("magiskboot"). When "magiskboot" is selected and not found,
// it explicitly returns CodeToolNotFound without silent fallback.
func (s *Service) UnpackBootImageWithEngine(imagePath, outputRoot, engine string) Response[string] {
	s.workspaceMu.RLock()
	defer s.workspaceMu.RUnlock()
	cleanSrc := strings.TrimSpace(imagePath)
	if cleanSrc == "" {
		return errResp[string](s.logger, "bootimg", apperr.New(apperr.CodeInvalidPath, "请选择 boot.img 或 init_boot.img 文件。", ""))
	}
	eng := strings.ToLower(strings.TrimSpace(engine))
	if eng == "" {
		eng = bootimg.EngineBuiltin
	}
	if eng != bootimg.EngineBuiltin && eng != bootimg.EngineMagiskboot {
		return errResp[string](s.logger, "bootimg", apperr.New(apperr.CodeInvalidPath, fmt.Sprintf("不支持的 Boot 解包引擎：%s", engine), engine))
	}
	var mbPath string
	if eng == bootimg.EngineMagiskboot {
		st, err := s.resolveExternalTool(toolset.ToolMagiskboot)
		if err != nil {
			return errResp[string](s.logger, "bootimg", err)
		}
		mbPath = st.Path
	}
	root := strings.TrimSpace(outputRoot)
	if root == "" {
		root = s.settingsMgr.Get().Paths.ProjectsDir
	}
	base := strings.TrimSuffix(filepath.Base(cleanSrc), filepath.Ext(cleanSrc))
	base = strings.TrimSpace(strings.NewReplacer("/", "_", "\\", "_", ":", "_", "*", "_", "?", "_", "\"", "_", "<", "_", ">", "_", "|", "_").Replace(base))
	if base == "" {
		base = "boot"
	}
	id, err := s.queue.Submit("boot_unpack", "解包 Boot · "+filepath.Base(cleanSrc), func(ctx context.Context, rep taskqueue.Reporter) (any, error) {
		rep.Report(10, "正在解析 Boot 镜像头部与分段")
		if err := os.MkdirAll(root, 0o755); err != nil {
			return nil, apperr.Wrap(apperr.CodeInvalidPath, "无法创建 Boot 解包目录。", root, err)
		}
		canonRoot, err := canonicalDir(root)
		if err != nil {
			return nil, err
		}
		dir, err := createReadableDir(canonRoot, "Boot解包", base)
		if err != nil {
			return nil, apperr.Wrap(apperr.CodeInvalidPath, "无法创建 Boot 工程子目录。", canonRoot, err)
		}
		if err := s.recordProjectOutput(dir); err != nil {
			_ = os.Remove(dir)
			return nil, err
		}
		complete := false
		defer func() {
			if !complete {
				_ = os.RemoveAll(dir)
				s.removeProjectOutputRecord(dir)
			}
		}()
		rep.Report(45, "正在写出内核、Ramdisk 目录树与权限清单")
		var res bootimg.UnpackDirResult
		if eng == bootimg.EngineMagiskboot {
			res, err = bootimg.UnpackToDirWithMagiskboot(ctx, mbPath, cleanSrc, dir)
		} else {
			res, err = bootimg.UnpackToDir(cleanSrc, dir)
		}
		if err != nil {
			return nil, err
		}
		complete = true
		rep.Report(100, "Boot 镜像解包完成")
		s.logger.Info("bootimg", "Boot 镜像解包完成: "+filepath.Base(cleanSrc),
			fmt.Sprintf("engine=%s dir=%s hdr=v%d ramdisk=%s entries=%d", eng, dir, res.Meta.HeaderVersion, res.Meta.RamdiskFormat, res.Meta.RamdiskEntryCount))
		return res, nil
	})
	if err != nil {
		return errResp[string](s.logger, "bootimg", err)
	}
	return okResp(id)
}

func (s *Service) RepackBootImage(req bootimg.RepackDirRequest) Response[string] {
	s.workspaceMu.RLock()
	defer s.workspaceMu.RUnlock()
	cleanWork := strings.TrimSpace(req.WorkDir)
	if cleanWork == "" {
		return errResp[string](s.logger, "bootimg", apperr.New(apperr.CodeInvalidPath, "请选择已解包的 Boot 工程目录。", ""))
	}
	meta, err := bootimg.ReadUnpackedMeta(cleanWork)
	if err != nil {
		return errResp[string](s.logger, "bootimg", err)
	}
	useEngine := strings.ToLower(strings.TrimSpace(req.Engine))
	if useEngine == "" {
		useEngine = strings.ToLower(strings.TrimSpace(meta.Engine))
	}
	if useEngine == "" {
		useEngine = bootimg.EngineBuiltin
	}
	var mbPath string
	if useEngine == bootimg.EngineMagiskboot {
		st, err := s.resolveExternalTool(toolset.ToolMagiskboot)
		if err != nil {
			return errResp[string](s.logger, "bootimg", err)
		}
		mbPath = st.Path
	}
	outName := filepath.Base(meta.SourcePath)
	if outName == "" || outName == "." {
		outName = "boot.img"
	}
	if !strings.HasSuffix(strings.ToLower(outName), ".img") {
		outName += ".img"
	}
	id, err := s.queue.Submit("boot_repack", "回打包 Boot · "+filepath.Base(cleanWork), func(ctx context.Context, rep taskqueue.Reporter) (any, error) {
		unlock, lErr := s.lockProjectContext(ctx, cleanWork)
		if lErr != nil {
			return nil, lErr
		}
		defer unlock()
		rep.Report(15, "正在读取修改后的 Ramdisk 目录与内核组件")
		outBase := filepath.Join(cleanWork, "out")
		if err := os.MkdirAll(outBase, 0o755); err != nil {
			return nil, err
		}
		outDir, err := createReadableDir(outBase, "Boot回打包", inferPartitionLabelFromSource(outName))
		if err != nil {
			return nil, err
		}
		outImg := filepath.Join(outDir, outName)
		reportPath := filepath.Join(outDir, "boot-repack-report.json")
		complete := false
		defer func() {
			if !complete {
				_ = os.RemoveAll(outDir)
			}
		}()
		rep.Report(50, "正在重打包 Boot 镜像并执行回读校验")
		runReq := req
		runReq.WorkDir = cleanWork
		runReq.OutputPath = outImg
		var built bootimg.RepackDirResult
		if useEngine == bootimg.EngineMagiskboot {
			built, err = bootimg.RepackFromDirWithMagiskboot(ctx, mbPath, runReq)
		} else {
			built, err = bootimg.RepackFromDir(runReq)
		}
		if err != nil {
			return nil, err
		}
		export := BootRepackExport{
			RepackDirResult: built,
			OutputDir:       outDir,
			ReportPath:      reportPath,
		}
		raw, err := json.MarshalIndent(export, "", "  ")
		if err != nil {
			return nil, err
		}
		if err := os.WriteFile(reportPath, raw, 0o644); err != nil {
			return nil, apperr.Wrap(apperr.CodeStateSaveFailed, "无法写入 Boot 回打包报告。", reportPath, err)
		}
		complete = true
		rep.Report(100, "Boot 回打包与回读校验通过")
		s.logger.Info("bootimg", "Boot 回打包完成", fmt.Sprintf("work=%s out=%s size=%d sha256=%s", cleanWork, outImg, built.ImageBytes, built.ImageSHA256))
		return export, nil
	})
	if err != nil {
		return errResp[string](s.logger, "bootimg", err)
	}
	return okResp(id)
}

func (s *Service) ListBootWorkDirs() Response[[]BootWorkDirSummary] {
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
				// recordProjectOutput writes a canonical JSON string; also tolerate legacy {"path": ...} records.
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
				if strings.HasPrefix(de.Name(), "Boot解包-") || strings.HasPrefix(de.Name(), "Boot解包_") {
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

	items := make([]BootWorkDirSummary, 0, len(candidates))
	for _, dir := range candidates {
		meta, err := bootimg.ReadUnpackedMeta(dir)
		if err != nil {
			continue
		}
		modTime := ""
		if st, err := os.Stat(dir); err == nil {
			modTime = st.ModTime().Format(time.RFC3339)
		}
		rdDir := ""
		if meta.RamdiskExtracted {
			rdDir = filepath.Join(dir, bootimg.RamdiskExtractedDir)
		}
		items = append(items, BootWorkDirSummary{
			WorkDir:     dir,
			ProjectName: friendlyWorkspaceProjectName(dir),
			RamdiskDir:  rdDir,
			ModTime:     modTime,
			Meta:        meta,
		})
	}
	slices.SortFunc(items, func(a, b BootWorkDirSummary) int {
		if a.ModTime != b.ModTime {
			return strings.Compare(b.ModTime, a.ModTime)
		}
		return strings.Compare(a.WorkDir, b.WorkDir)
	})
	return okResp(items)
}
