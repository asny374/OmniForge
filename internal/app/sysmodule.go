package app

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"omniforge/internal/core/apperr"
	"omniforge/internal/core/sysmodule"
	"omniforge/internal/core/taskqueue"
)

// DiffWorkTreeForModule scans an unpacked partition worktree against its locked baseline context
// and propedit journal history to preview added/modified files and property overrides for a universal module.
func (s *Service) DiffWorkTreeForModule(workTree string) Response[sysmodule.WorkTreeDiffSummary] {
	s.workspaceMu.RLock()
	defer s.workspaceMu.RUnlock()

	trimmed := strings.TrimSpace(workTree)
	if trimmed == "" {
		return errResp[sysmodule.WorkTreeDiffSummary](s.logger, "sysmodule", apperr.New(apperr.CodeInvalidPath, "请指定已解包的分区工作目录。", ""))
	}

	var canonWork, contextDir, stateDir string
	if project, err := s.resolvePartitionProject(trimmed); err == nil {
		canonWork = project.WorkTree
		contextDir = project.ContextDir
		stateDir = project.StateDir
	} else {
		canon, cErr := canonicalDir(trimmed)
		if cErr != nil {
			return errResp[sysmodule.WorkTreeDiffSummary](s.logger, "sysmodule", cErr)
		}
		canonWork = canon
		if fi, fErr := os.Stat(filepath.Join(canon+".ctx", "context.yaml")); fErr == nil && !fi.IsDir() {
			contextDir = canon + ".ctx"
		} else if fi, fErr := os.Stat(filepath.Join(canon, "context.yaml")); fErr == nil && !fi.IsDir() {
			contextDir = canon
		}
		stateDir = s.partitionStateDir(canon)
	}

	unlock, writeErr := s.lockProjectForWrite(canonWork)
	if writeErr != nil {
		return errResp[sysmodule.WorkTreeDiffSummary](s.logger, "project", writeErr)
	}
	defer unlock()

	summary, err := sysmodule.DiffWorkTree(canonWork, contextDir, stateDir)
	if err != nil {
		return errResp[sysmodule.WorkTreeDiffSummary](s.logger, "sysmodule", err)
	}
	s.logger.Info("sysmodule", fmt.Sprintf("工作树差异扫描完成（新增 %d / 修改 %d / 属性变更 %d）",
		summary.AddedCount, summary.ModifiedCount, len(summary.PropChanges)),
		fmt.Sprintf("workTree=%s partition=%s contextDir=%s", canonWork, summary.Partition, contextDir))
	return okResp(summary)
}

// BuildUniversalModuleZIP asynchronously packages selected worktree files, system.prop overrides,
// and/or REPLACE paths into a verified universal Magisk / KernelSU / APatch systemless module ZIP.
func (s *Service) BuildUniversalModuleZIP(req sysmodule.UniversalModuleRequest) Response[string] {
	s.workspaceMu.RLock()
	defer s.workspaceMu.RUnlock()

	if len(req.SelectedRelPaths) == 0 && len(req.PropOverrides) == 0 && len(req.ReplacePaths) == 0 {
		return errResp[string](s.logger, "sysmodule", apperr.New(apperr.CodeInvalidPath,
			"请至少选择覆盖文件、属性覆盖项或 REPLACE 路径中的一项后再生成通用模块。", ""))
	}
	if len(req.SelectedRelPaths) > 0 && strings.TrimSpace(req.WorkTree) == "" {
		return errResp[string](s.logger, "sysmodule", apperr.New(apperr.CodeInvalidPath,
			"选择了工作树覆盖文件时必须指定分区工作目录。", ""))
	}

	runReq := req
	if strings.TrimSpace(runReq.WorkTree) != "" {
		if project, err := s.resolvePartitionProject(runReq.WorkTree); err == nil {
			runReq.WorkTree = project.WorkTree
			if strings.TrimSpace(runReq.ContextDir) == "" {
				runReq.ContextDir = project.ContextDir
			}
		} else if canon, cErr := canonicalDir(runReq.WorkTree); cErr == nil {
			runReq.WorkTree = canon
			if strings.TrimSpace(runReq.ContextDir) == "" {
				if fi, fErr := os.Stat(filepath.Join(canon+".ctx", "context.yaml")); fErr == nil && !fi.IsDir() {
					runReq.ContextDir = canon + ".ctx"
				}
			}
		}
	}

	outRoot := strings.TrimSpace(runReq.OutputDir)
	if outRoot == "" {
		outRoot = s.settingsMgr.Get().Paths.ProjectsDir
	}

	titleLabel := strings.TrimSpace(runReq.ModuleName)
	if titleLabel == "" {
		titleLabel = strings.TrimSpace(runReq.ModuleID)
	}
	if titleLabel == "" {
		titleLabel = "通用 Systemless 模块"
	}

	taskID, err := s.queue.Submit("sysmodule_build", "构建通用模块 · "+titleLabel, func(ctx context.Context, rep taskqueue.Reporter) (any, error) {
		rep.Report(10, "正在准备通用模块受管输出目录")
		if err := os.MkdirAll(outRoot, 0o755); err != nil {
			return nil, apperr.Wrap(apperr.CodeInvalidPath, "无法创建通用模块输出根目录。", outRoot, err)
		}
		canonRoot, err := canonicalDir(outRoot)
		if err != nil {
			return nil, err
		}
		dirLabel := strings.TrimSpace(runReq.ModuleID)
		if dirLabel == "" {
			dirLabel = strings.TrimSpace(runReq.ModuleName)
		}
		outDir, err := createReadableDir(canonRoot, "通用模块", dirLabel)
		if err != nil {
			return nil, apperr.Wrap(apperr.CodeStateSaveFailed, "无法创建通用模块受管目录。", canonRoot, err)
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

		if strings.TrimSpace(runReq.WorkTree) != "" {
			unlock, lErr := s.lockProjectContext(ctx, runReq.WorkTree)
			if lErr != nil {
				return nil, lErr
			}
			defer unlock()
		}

		rep.Report(45, "正在写入覆盖文件、system.prop 与模块脚本并执行回读校验")
		runReq.OutputDir = outDir
		res, err := sysmodule.BuildUniversalModuleZIP(ctx, runReq)
		if err != nil {
			return nil, err
		}
		complete = true
		rep.Report(100, "通用 Systemless 模块 ZIP 生成并校验通过")
		s.logger.Info("sysmodule", fmt.Sprintf("通用模块构建完成: %s（%d 覆盖文件 / %d 属性 / %d REPLACE）",
			res.ModuleID, res.OverlayFiles, res.PropCount, res.ReplaceCount),
			fmt.Sprintf("zip=%s bytes=%d sha256=%s", res.ZipPath, res.ZipBytes, res.ZipSHA256))
		return res, nil
	})
	if err != nil {
		return errResp[string](s.logger, "sysmodule", err)
	}
	return okResp(taskID)
}
