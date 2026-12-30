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
	"omniforge/internal/core/debloat"
	"omniforge/internal/core/fsctx"
	"omniforge/internal/core/recipe"
	"omniforge/internal/core/taskqueue"
)

const recipeReportsDir = "recipe-reports"

// RecipeCaptureRequest describes the inputs for capturing a reusable YAML recipe from
// an unpacked partition project.
type RecipeCaptureRequest struct {
	WorkTree      string                `json:"workTree"`
	Name          string                `json:"name"`
	Description   string                `json:"description,omitempty"`
	SourceModel   string                `json:"sourceModel,omitempty"`
	SourceVersion string                `json:"sourceVersion,omitempty"`
	PropEdits     []recipe.PropEditRule `json:"propEdits,omitempty"`
	DebloatMode   string                `json:"debloatMode,omitempty"`
	DebloatPaths  []string              `json:"debloatPaths,omitempty"`
}

// RecipeCaptureResult returns the saved global recipe entry plus the optional project-local mirror path.
type RecipeCaptureResult struct {
	recipe.Entry
	ProjectMirrorPath string `json:"projectMirrorPath,omitempty"`
}

// RecipeReplayExport wraps a completed recipe replay with its persisted JSON audit report.
type RecipeReplayExport struct {
	recipe.ReplayResult
	RecipeID        string `json:"recipeId"`
	ModuleOutputDir string `json:"moduleOutputDir,omitempty"`
	ReportDir       string `json:"reportDir"`
	ReportPath      string `json:"reportPath"`
}

// ListRecipes lists all saved modification recipes in <dataRoot>/recipes/.
func (s *Service) ListRecipes() Response[[]recipe.Entry] {
	s.workspaceMu.RLock()
	defer s.workspaceMu.RUnlock()
	entries, err := s.recipeStore.List()
	if err != nil {
		return errResp[[]recipe.Entry](s.logger, "recipe", err)
	}
	return okResp(entries)
}

// CaptureProjectRecipe creates a declarative YAML recipe anchored to the target partition's
// verified context metadata, stores it in <dataRoot>/recipes/, and mirrors it to <project>/recipes/.
func (s *Service) CaptureProjectRecipe(req RecipeCaptureRequest) Response[RecipeCaptureResult] {
	s.workspaceMu.Lock()
	defer s.workspaceMu.Unlock()

	if strings.TrimSpace(req.WorkTree) == "" {
		return errResp[RecipeCaptureResult](s.logger, "recipe", apperr.New(apperr.CodeInvalidPath, "请先选择已解包的分区目录。", ""))
	}
	proj, err := s.resolvePartitionProject(req.WorkTree)
	if err != nil {
		return errResp[RecipeCaptureResult](s.logger, "recipe", err)
	}
	bundle, err := fsctx.Load(proj.ContextDir)
	if err != nil {
		return errResp[RecipeCaptureResult](s.logger, "recipe", err)
	}

	normalizedEdits := make([]recipe.PropEditRule, 0, len(req.PropEdits))
	for _, rule := range req.PropEdits {
		fileRel := strings.TrimSpace(rule.File)
		if filepath.IsAbs(fileRel) {
			if rel, relErr := filepath.Rel(proj.WorkTree, fileRel); relErr == nil && filepath.IsLocal(rel) {
				fileRel = filepath.ToSlash(rel)
			}
		}
		rule.File = fileRel
		normalizedEdits = append(normalizedEdits, rule)
	}

	var debloatPlan *recipe.DebloatPlan
	if len(req.DebloatPaths) > 0 {
		mode := strings.TrimSpace(req.DebloatMode)
		if mode == "" {
			mode = debloat.ModeModule
		}
		debloatPlan = &recipe.DebloatPlan{
			Mode:  mode,
			Paths: req.DebloatPaths,
		}
	}

	doc := recipe.Document{
		SchemaVersion: recipe.CurrentSchemaVersion,
		Meta: recipe.Meta{
			Name:          req.Name,
			Description:   req.Description,
			CreatedAt:     time.Now().Format(time.RFC3339),
			SourceModel:   req.SourceModel,
			SourceVersion: req.SourceVersion,
		},
		TargetLayout: recipe.TargetLayout{
			Partition:  bundle.Meta.PartitionName,
			Filesystem: bundle.Meta.FilesystemType,
		},
		PropEdits: normalizedEdits,
		Debloat:   debloatPlan,
	}

	// Verify that every referenced file and app dir genuinely exists in the source project
	// before saving the recipe so broken recipes are rejected immediately.
	compat, err := recipe.CheckCompatibility(context.Background(), doc, proj.WorkTree, bundle.Meta.PartitionName, bundle.Meta.FilesystemType)
	if err != nil {
		return errResp[RecipeCaptureResult](s.logger, "recipe", err)
	}
	if !compat.Compatible {
		reasons := make([]string, 0, len(compat.Issues))
		for _, issue := range compat.Issues {
			reasons = append(reasons, issue.Message)
		}
		return errResp[RecipeCaptureResult](s.logger, "recipe", apperr.New(
			apperr.CodeBlocked,
			fmt.Sprintf("配方引用的文件或应用目录在当前分区中不完整（共 %d 项），无法保存。", len(compat.Issues)),
			strings.Join(reasons, " | "),
		))
	}

	entry, err := s.recipeStore.SaveDocument("", doc)
	if err != nil {
		return errResp[RecipeCaptureResult](s.logger, "recipe", err)
	}

	mirrorPath := ""
	if filepath.Base(filepath.Dir(proj.WorkTree)) == "work" {
		projectDir := filepath.Dir(filepath.Dir(proj.WorkTree))
		mirrorDir := filepath.Join(projectDir, "recipes")
		if mkErr := os.MkdirAll(mirrorDir, 0755); mkErr == nil {
			candidate := filepath.Join(mirrorDir, entry.ID+".yaml")
			if wErr := os.WriteFile(candidate, []byte(entry.RawYAML), 0644); wErr == nil {
				mirrorPath = candidate
			}
		}
	}

	s.logger.Info("recipe", "已保存修改配方",
		fmt.Sprintf("id=%s name=%s partition=%s fs=%s propEdits=%d debloat=%v mirror=%s",
			entry.ID, entry.Document.Meta.Name, entry.Document.TargetLayout.Partition,
			entry.Document.TargetLayout.Filesystem, len(entry.Document.PropEdits),
			entry.Document.Debloat != nil, mirrorPath))
	return okResp(RecipeCaptureResult{
		Entry:             entry,
		ProjectMirrorPath: mirrorPath,
	})
}

// SaveRecipeYAML validates and saves raw YAML into the recipe store.
func (s *Service) SaveRecipeYAML(id, rawYAML string) Response[recipe.Entry] {
	s.workspaceMu.Lock()
	defer s.workspaceMu.Unlock()
	entry, err := s.recipeStore.SaveYAML(id, []byte(rawYAML))
	if err != nil {
		return errResp[recipe.Entry](s.logger, "recipe", err)
	}
	s.logger.Info("recipe", "已保存修改配方 (YAML)", fmt.Sprintf("id=%s name=%s", entry.ID, entry.Document.Meta.Name))
	return okResp(entry)
}

// DeleteRecipe removes a stored recipe by ID.
func (s *Service) DeleteRecipe(id string) Response[bool] {
	s.workspaceMu.Lock()
	defer s.workspaceMu.Unlock()
	if err := s.recipeStore.Delete(id); err != nil {
		return errResp[bool](s.logger, "recipe", err)
	}
	s.logger.Info("recipe", "已删除修改配方", fmt.Sprintf("id=%s", id))
	return okResp(true)
}

// ImportRecipeFile imports an external YAML recipe file read-only into <dataRoot>/recipes/.
func (s *Service) ImportRecipeFile(sourcePath string) Response[recipe.Entry] {
	s.workspaceMu.Lock()
	defer s.workspaceMu.Unlock()
	entry, err := s.recipeStore.ImportFile(sourcePath)
	if err != nil {
		return errResp[recipe.Entry](s.logger, "recipe", err)
	}
	s.logger.Info("recipe", "已导入修改配方", fmt.Sprintf("source=%s id=%s name=%s", sourcePath, entry.ID, entry.Document.Meta.Name))
	return okResp(entry)
}

// ImportRecipeDialog opens a native Windows file picker to import a recipe YAML file.
func (s *Service) ImportRecipeDialog() Response[*recipe.Entry] {
	ctx := s.wailsCtx()
	if ctx == nil {
		return errResp[*recipe.Entry](s.logger, "recipe", apperr.New(apperr.CodeInternalError, "桌面窗口尚未就绪。", ""))
	}
	path, err := wailsruntime.OpenFileDialog(ctx, wailsruntime.OpenDialogOptions{
		Title: "导入 OmniForge 修改配方 (YAML)",
		Filters: []wailsruntime.FileFilter{
			{DisplayName: "YAML 配方文件", Pattern: "*.yaml;*.yml"},
			{DisplayName: "全部文件", Pattern: "*.*"},
		},
	})
	if err != nil {
		return errResp[*recipe.Entry](s.logger, "recipe", apperr.Wrap(apperr.CodeInvalidPath, "无法打开配方选择对话框。", "", err))
	}
	if strings.TrimSpace(path) == "" {
		return okResp[*recipe.Entry](nil)
	}
	res := s.ImportRecipeFile(path)
	if !res.OK {
		return Response[*recipe.Entry]{OK: false, Error: res.Error}
	}
	entry := res.Data
	return okResp(&entry)
}

// ExportRecipeFile writes a stored recipe YAML to destPath.
func (s *Service) ExportRecipeFile(id, destPath string) Response[string] {
	s.workspaceMu.RLock()
	defer s.workspaceMu.RUnlock()
	out, err := s.recipeStore.ExportFile(id, destPath)
	if err != nil {
		return errResp[string](s.logger, "recipe", err)
	}
	s.logger.Info("recipe", "已导出修改配方", fmt.Sprintf("id=%s dest=%s", id, out))
	return okResp(out)
}

// ExportRecipeDialog opens a native Windows save dialog to export a stored recipe YAML.
func (s *Service) ExportRecipeDialog(id string) Response[string] {
	ctx := s.wailsCtx()
	if ctx == nil {
		return errResp[string](s.logger, "recipe", apperr.New(apperr.CodeInternalError, "桌面窗口尚未就绪。", ""))
	}
	s.workspaceMu.RLock()
	entry, err := s.recipeStore.Get(id)
	s.workspaceMu.RUnlock()
	if err != nil {
		return errResp[string](s.logger, "recipe", err)
	}
	dest, err := wailsruntime.SaveFileDialog(ctx, wailsruntime.SaveDialogOptions{
		Title:           "导出修改配方 YAML",
		DefaultFilename: entry.ID + ".yaml",
		Filters: []wailsruntime.FileFilter{
			{DisplayName: "YAML 配方文件", Pattern: "*.yaml;*.yml"},
		},
	})
	if err != nil {
		return errResp[string](s.logger, "recipe", apperr.Wrap(apperr.CodeInvalidPath, "无法打开配方保存对话框。", "", err))
	}
	if strings.TrimSpace(dest) == "" {
		return okResp("")
	}
	return s.ExportRecipeFile(id, dest)
}

// CheckRecipeCompatibility validates whether a stored recipe is compatible with targetWorkTree
// before replay without mutating any file (Spec Section 5).
func (s *Service) CheckRecipeCompatibility(id, targetWorkTree string) Response[recipe.CompatibilityReport] {
	s.workspaceMu.RLock()
	defer s.workspaceMu.RUnlock()

	entry, err := s.recipeStore.Get(id)
	if err != nil {
		return errResp[recipe.CompatibilityReport](s.logger, "recipe", err)
	}
	proj, err := s.resolvePartitionProject(targetWorkTree)
	if err != nil {
		return errResp[recipe.CompatibilityReport](s.logger, "recipe", err)
	}
	bundle, err := fsctx.Load(proj.ContextDir)
	if err != nil {
		return errResp[recipe.CompatibilityReport](s.logger, "recipe", err)
	}
	report, err := recipe.CheckCompatibility(
		context.Background(),
		entry.Document,
		proj.WorkTree,
		bundle.Meta.PartitionName,
		bundle.Meta.FilesystemType,
	)
	if err != nil {
		return errResp[recipe.CompatibilityReport](s.logger, "recipe", err)
	}
	return okResp(report)
}

// ReplayRecipe replays a saved modification recipe onto targetWorkTree inside the managed
// task queue after verifying target layout compatibility.
func (s *Service) ReplayRecipe(id, targetWorkTree, outputRoot string, confirmRemove bool) Response[string] {
	s.workspaceMu.RLock()
	defer s.workspaceMu.RUnlock()

	entry, err := s.recipeStore.Get(id)
	if err != nil {
		return errResp[string](s.logger, "recipe", err)
	}
	if entry.Document.Debloat != nil && entry.Document.Debloat.Mode == debloat.ModeRemove && !confirmRemove {
		return errResp[string](s.logger, "recipe", apperr.New(
			apperr.CodeBlocked,
			"该配方包含删本体精简（remove）步骤，重放前请勾选二次确认。",
			entry.ID,
		))
	}
	proj, err := s.resolvePartitionProject(targetWorkTree)
	if err != nil {
		return errResp[string](s.logger, "recipe", err)
	}
	bundle, err := fsctx.Load(proj.ContextDir)
	if err != nil {
		return errResp[string](s.logger, "recipe", err)
	}
	if strings.TrimSpace(outputRoot) == "" {
		outputRoot = s.settingsMgr.Get().Paths.ProjectsDir
	}

	recipeID := entry.ID
	doc := entry.Document
	targetPart := bundle.Meta.PartitionName
	targetFS := bundle.Meta.FilesystemType

	taskID, err := s.queue.Submit("recipe_replay", "重放修改配方 · "+doc.Meta.Name, func(ctx context.Context, rep taskqueue.Reporter) (any, error) {
		unlock, lErr := s.lockProjectContext(ctx, proj.WorkTree)
		if lErr != nil {
			return nil, lErr
		}
		defer unlock()

		rep.Report(15, "正在校验目标分区布局与配方兼容性")
		compat, err := recipe.CheckCompatibility(ctx, doc, proj.WorkTree, targetPart, targetFS)
		if err != nil {
			return nil, err
		}
		if !compat.Compatible {
			reasons := make([]string, 0, len(compat.Issues))
			for _, issue := range compat.Issues {
				reasons = append(reasons, issue.Message)
			}
			s.logger.Warn("recipe", apperr.CodeBlocked, "配方重放因目标布局不兼容被拦截",
				fmt.Sprintf("id=%s target=%s issues=%s", recipeID, proj.WorkTree, strings.Join(reasons, " | ")))
			return nil, apperr.New(
				apperr.CodeBlocked,
				fmt.Sprintf("目标包布局与配方不兼容（共 %d 项不匹配），已拦截重放且未修改任何文件。", len(compat.Issues)),
				strings.Join(reasons, " | "),
			)
		}

		var moduleOutDir, moduleZipPath string
		var reportDir, reportPath string
		complete := false
		defer func() {
			if !complete {
				if moduleOutDir != "" {
					_ = os.RemoveAll(moduleOutDir)
				}
				if reportDir != "" {
					_ = os.RemoveAll(reportDir)
				}
			}
		}()

		if doc.Debloat != nil && doc.Debloat.Mode == debloat.ModeModule {
			if err := os.MkdirAll(outputRoot, 0755); err != nil {
				return nil, err
			}
			root, err := canonicalDir(outputRoot)
			if err != nil {
				return nil, err
			}
			modLabel := targetPart
			if strings.TrimSpace(modLabel) == "" {
				modLabel = doc.Meta.Name
			}
			moduleOutDir, err = createReadableDir(root, "精简模块", modLabel)
			if err != nil {
				return nil, err
			}
			moduleZipPath = filepath.Join(moduleOutDir, "omniforge-debloat-module.zip")
		}

		rep.Report(55, "正在按配方重放 Prop 与精简步骤")
		res, err := recipe.Replay(ctx, doc, proj.WorkTree, proj.ContextDir, proj.StateDir, targetPart, targetFS, moduleZipPath)
		if err != nil {
			return nil, err
		}

		reportsRoot := filepath.Join(s.dataRoot, recipeReportsDir)
		if err := os.MkdirAll(reportsRoot, 0755); err != nil {
			return nil, err
		}
		reportDir, err = os.MkdirTemp(reportsRoot, "重放-")
		if err != nil {
			return nil, err
		}
		reportPath = filepath.Join(reportDir, "recipe-replay-report.json")
		export := RecipeReplayExport{
			ReplayResult:    res,
			RecipeID:        recipeID,
			ModuleOutputDir: moduleOutDir,
			ReportDir:       reportDir,
			ReportPath:      reportPath,
		}
		rawReport, err := json.MarshalIndent(export, "", "  ")
		if err != nil {
			return nil, err
		}
		if err := os.WriteFile(reportPath, rawReport, 0644); err != nil {
			return nil, apperr.Wrap(apperr.CodeStateSaveFailed, "无法保存配方重放报告。", reportPath, err)
		}
		if moduleOutDir != "" {
			if err := s.recordProjectOutput(moduleOutDir); err != nil {
				return nil, err
			}
		}

		complete = true
		detail := fmt.Sprintf("id=%s target=%s propEdits=%d files=%d module=%v remove=%v report=%s",
			recipeID, proj.WorkTree, res.PropEditsApplied, len(res.PropFilesTouched),
			res.DebloatModule != nil, res.DebloatRemove != nil, reportPath)
		if res.DebloatRemove != nil && res.DebloatRemove.HighRiskCount > 0 {
			s.logger.Warn("recipe", apperr.CodeBlocked, "配方重放完成（包含用户确认的高危删本体操作）", detail)
		} else {
			s.logger.Info("recipe", "修改配方重放完成", detail)
		}
		rep.Report(100, fmt.Sprintf("配方重放完成：应用 %d 条 Prop 修改", res.PropEditsApplied))
		return export, nil
	})
	if err != nil {
		return errResp[string](s.logger, "recipe", err)
	}
	return okResp(taskID)
}
