package app

import (
	"encoding/json"
	"fmt"
	"os"
	"strings"

	wailsruntime "github.com/wailsapp/wails/v2/pkg/runtime"

	"omniforge/internal/core/apperr"
	"omniforge/internal/core/porting"
)

// CreatePortingBoardFromTemplate creates and persists a starter Kanban board from one of
// the four built-in templates (same_brand / cross_brand / gsi / blank).
func (s *Service) CreatePortingBoardFromTemplate(templateType, name string) Response[porting.Board] {
	s.workspaceMu.Lock()
	defer s.workspaceMu.Unlock()
	if s.portingStore == nil {
		return errResp[porting.Board](s.logger, "porting", apperr.New(apperr.CodeInternalError, "移植看板存储未初始化。", ""))
	}
	board := porting.NewBoardFromTemplate(porting.PortType(strings.TrimSpace(templateType)), name)
	saved, err := s.portingStore.Save(board)
	if err != nil {
		return errResp[porting.Board](s.logger, "porting", err)
	}
	s.logger.Info("porting", fmt.Sprintf("已从模板创建移植看板：%s（%s，%d 张卡）", saved.Name, saved.PortType, len(saved.Cards)), saved.ID)
	return okResp(saved)
}

// ExportPortingRecipe exports a path-free portable recipe (JSON + compact share text),
// automatically updating the board's author, version, and changelog when changeSummary is supplied.
func (s *Service) ExportPortingRecipe(boardID, author, changeSummary string) Response[porting.RecipeExportResult] {
	s.workspaceMu.Lock()
	defer s.workspaceMu.Unlock()
	if s.portingStore == nil {
		return errResp[porting.RecipeExportResult](s.logger, "porting", apperr.New(apperr.CodeInternalError, "移植看板存储未初始化。", ""))
	}
	board, err := s.portingStore.Get(boardID)
	if err != nil {
		return errResp[porting.RecipeExportResult](s.logger, "porting", err)
	}
	rec, updatedBoard := porting.BuildBoardRecipe(board, author, changeSummary)
	savedBoard, err := s.portingStore.Save(updatedBoard)
	if err != nil {
		return errResp[porting.RecipeExportResult](s.logger, "porting", err)
	}
	pretty, err := json.MarshalIndent(rec, "", "  ")
	if err != nil {
		return errResp[porting.RecipeExportResult](s.logger, "porting", apperr.Wrap(apperr.CodeConfigParseFailed, "序列化配方 JSON 失败。", boardID, err))
	}
	shareText, err := porting.EncodeShareText(rec)
	if err != nil {
		return errResp[porting.RecipeExportResult](s.logger, "porting", err)
	}
	s.logger.Info("porting", fmt.Sprintf("已导出移植配方：%s v%d（%d 张卡）", rec.Name, rec.Version, len(rec.Cards)), boardID)
	return okResp(porting.RecipeExportResult{
		Recipe:    rec,
		JSON:      string(pretty),
		ShareText: shareText,
		Board:     &savedBoard,
	})
}

// ExportPortingRecipeFileDialog opens a Save dialog and writes the sanitized portable recipe JSON file.
func (s *Service) ExportPortingRecipeFileDialog(boardID, author, changeSummary string) Response[string] {
	ctx := s.wailsCtx()
	if ctx == nil {
		return errResp[string](s.logger, "porting", apperr.New(apperr.CodeInternalError, "桌面窗口上下文尚未就绪。", ""))
	}
	s.workspaceMu.RLock()
	if s.portingStore == nil {
		s.workspaceMu.RUnlock()
		return errResp[string](s.logger, "porting", apperr.New(apperr.CodeInternalError, "移植看板存储未初始化。", ""))
	}
	board, gErr := s.portingStore.Get(boardID)
	s.workspaceMu.RUnlock()
	if gErr != nil {
		return errResp[string](s.logger, "porting", gErr)
	}
	nextVersion := board.Version + 1
	if nextVersion < 1 {
		nextVersion = 1
	}
	defaultName := sanitizeDirToken(board.Name, "omniforge-porting-recipe") + fmt.Sprintf("-v%d.json", nextVersion)
	dst, err := wailsruntime.SaveFileDialog(ctx, wailsruntime.SaveDialogOptions{
		Title:           "导出移植看板配方 JSON",
		DefaultFilename: defaultName,
		Filters: []wailsruntime.FileFilter{
			{DisplayName: "OmniForge 移植配方 (*.json)", Pattern: "*.json"},
			{DisplayName: "全部文件", Pattern: "*.*"},
		},
	})
	if err != nil {
		return errResp[string](s.logger, "porting", apperr.Wrap(apperr.CodeInvalidPath, "打开保存文件对话框失败。", "", err))
	}
	dst = strings.TrimSpace(dst)
	if dst == "" {
		return okResp("")
	}
	exp := s.ExportPortingRecipe(boardID, author, changeSummary)
	if !exp.OK {
		return Response[string]{OK: false, Error: exp.Error}
	}
	// ExportPortingRecipe has already committed the author, version and
	// revision. Keep the editor in sync even if writing the export fails.
	if exp.Data.Board != nil {
		s.emitEvent("porting:updated", *exp.Data.Board)
	}
	if err := os.WriteFile(dst, []byte(exp.Data.JSON), 0o644); err != nil {
		return errResp[string](s.logger, "porting", apperr.Wrap(apperr.CodeStateSaveFailed, "写入配方文件失败。", dst, err))
	}
	s.logger.Info("porting", "已保存移植配方文件", dst)
	return okResp(dst)
}

// ExportPortingSingleCard exports one card from boardID as a standalone shareable single-card recipe.
func (s *Service) ExportPortingSingleCard(boardID, cardID, author string) Response[porting.RecipeExportResult] {
	s.workspaceMu.RLock()
	defer s.workspaceMu.RUnlock()
	if s.portingStore == nil {
		return errResp[porting.RecipeExportResult](s.logger, "porting", apperr.New(apperr.CodeInternalError, "移植看板存储未初始化。", ""))
	}
	board, err := s.portingStore.Get(boardID)
	if err != nil {
		return errResp[porting.RecipeExportResult](s.logger, "porting", err)
	}
	var target *porting.Card
	for i := range board.Cards {
		if board.Cards[i].ID == cardID {
			target = &board.Cards[i]
			break
		}
	}
	if target == nil {
		return errResp[porting.RecipeExportResult](s.logger, "porting", apperr.New(apperr.CodeFileNotFound, "找不到指定的移植卡片。", cardID))
	}
	useAuthor := strings.TrimSpace(author)
	if useAuthor == "" {
		useAuthor = board.Author
	}
	rec := porting.BuildSingleCardRecipe(*target, useAuthor)
	pretty, err := json.MarshalIndent(rec, "", "  ")
	if err != nil {
		return errResp[porting.RecipeExportResult](s.logger, "porting", apperr.Wrap(apperr.CodeConfigParseFailed, "序列化单卡配方失败。", cardID, err))
	}
	shareText, err := porting.EncodeShareText(rec)
	if err != nil {
		return errResp[porting.RecipeExportResult](s.logger, "porting", err)
	}
	s.logger.Info("porting", fmt.Sprintf("已导出单卡配方：%s", target.Title), cardID)
	return okResp(porting.RecipeExportResult{
		Recipe:    rec,
		JSON:      string(pretty),
		ShareText: shareText,
	})
}

// PickPortingRecipeFile opens a native file dialog for a recipe JSON/TXT file and returns its raw content.
func (s *Service) PickPortingRecipeFile() Response[string] {
	ctx := s.wailsCtx()
	if ctx == nil {
		return errResp[string](s.logger, "porting", apperr.New(apperr.CodeInternalError, "桌面窗口上下文尚未就绪。", ""))
	}
	chosen, err := wailsruntime.OpenFileDialog(ctx, wailsruntime.OpenDialogOptions{
		Title: "选择要导入的移植配方文件",
		Filters: []wailsruntime.FileFilter{
			{DisplayName: "移植配方 (*.json;*.txt)", Pattern: "*.json;*.txt"},
			{DisplayName: "全部文件", Pattern: "*.*"},
		},
	})
	if err != nil {
		return errResp[string](s.logger, "porting", apperr.Wrap(apperr.CodeInvalidPath, "打开配方文件对话框失败。", "", err))
	}
	chosen = strings.TrimSpace(chosen)
	if chosen == "" {
		return okResp("")
	}
	raw, err := os.ReadFile(chosen)
	if err != nil {
		return errResp[string](s.logger, "porting", apperr.Wrap(apperr.CodeFileNotFound, "读取配方文件失败。", chosen, err))
	}
	return okResp(string(raw))
}

// PreviewPortingRecipeImport parses a recipe (JSON / compact share text / URI) and computes
// a non-destructive diff preview against currentBoardID (optional) before user confirmation.
func (s *Service) PreviewPortingRecipeImport(currentBoardID, rawText string) Response[porting.RecipeDiffPreview] {
	rec, err := porting.DecodeRecipeInput(rawText)
	if err != nil {
		return errResp[porting.RecipeDiffPreview](s.logger, "porting", err)
	}
	var current *porting.Board
	if strings.TrimSpace(currentBoardID) != "" {
		s.workspaceMu.RLock()
		if s.portingStore != nil {
			if b, gErr := s.portingStore.Get(currentBoardID); gErr == nil {
				current = &b
			}
		}
		s.workspaceMu.RUnlock()
	}
	preview := porting.PreviewRecipeImport(current, rec)
	return okResp(preview)
}

// ImportPortingRecipeAsBoard forks a shared recipe into a new persisted local Kanban board.
func (s *Service) ImportPortingRecipeAsBoard(rawText string) Response[porting.Board] {
	rec, err := porting.DecodeRecipeInput(rawText)
	if err != nil {
		return errResp[porting.Board](s.logger, "porting", err)
	}
	forked := porting.MaterializeRecipeAsBoard(rec)
	s.workspaceMu.Lock()
	defer s.workspaceMu.Unlock()
	if s.portingStore == nil {
		return errResp[porting.Board](s.logger, "porting", apperr.New(apperr.CodeInternalError, "移植看板存储未初始化。", ""))
	}
	saved, err := s.portingStore.Save(forked)
	if err != nil {
		return errResp[porting.Board](s.logger, "porting", err)
	}
	s.logger.Info("porting", fmt.Sprintf("已导入移植配方为新看板（Fork）：%s（%d 张卡）", saved.Name, len(saved.Cards)), saved.ID)
	return okResp(saved)
}

// ImportPortingSingleCard decodes a single-card recipe and appends it into targetCol of boardID.
func (s *Service) ImportPortingSingleCard(boardID, rawText, targetCol string) Response[porting.Board] {
	rec, err := porting.DecodeRecipeInput(rawText)
	if err != nil {
		return errResp[porting.Board](s.logger, "porting", err)
	}
	card, err := porting.MaterializeSingleCard(rec, porting.ColumnID(strings.TrimSpace(targetCol)))
	if err != nil {
		return errResp[porting.Board](s.logger, "porting", err)
	}
	s.workspaceMu.Lock()
	defer s.workspaceMu.Unlock()
	if s.portingStore == nil {
		return errResp[porting.Board](s.logger, "porting", apperr.New(apperr.CodeInternalError, "移植看板存储未初始化。", ""))
	}
	board, err := s.portingStore.Get(boardID)
	if err != nil {
		return errResp[porting.Board](s.logger, "porting", err)
	}
	board.Cards = append(board.Cards, card)
	saved, err := s.portingStore.Save(board)
	if err != nil {
		return errResp[porting.Board](s.logger, "porting", err)
	}
	s.logger.Info("porting", fmt.Sprintf("已导入单卡配方到看板：%s -> %s", card.Title, saved.Name), saved.ID)
	return okResp(saved)
}

// GeneratePortingReleaseNotes renders the community/CoolApk markdown release notes for cardID
// and persists generatedText back onto the card.
func (s *Service) GeneratePortingReleaseNotes(boardID, cardID string) Response[string] {
	s.workspaceMu.Lock()
	defer s.workspaceMu.Unlock()
	if s.portingStore == nil {
		return errResp[string](s.logger, "porting", apperr.New(apperr.CodeInternalError, "移植看板存储未初始化。", ""))
	}
	board, err := s.portingStore.Get(boardID)
	if err != nil {
		return errResp[string](s.logger, "porting", err)
	}
	idx := -1
	for i := range board.Cards {
		if board.Cards[i].ID == cardID {
			idx = i
			break
		}
	}
	if idx < 0 {
		return errResp[string](s.logger, "porting", apperr.New(apperr.CodeFileNotFound, "找不到指定的发布说明卡片。", cardID))
	}
	card := board.Cards[idx]
	hasContent := strings.TrimSpace(firstNonEmptyStr(cfgStr(card.Config, "donorModel"), board.DonorModel)) != "" ||
		strings.TrimSpace(firstNonEmptyStr(cfgStr(card.Config, "targetModel"), board.TargetModel)) != "" ||
		strings.TrimSpace(cfgStr(card.Config, "requiredBaseVersion")) != "" ||
		strings.TrimSpace(cfgStr(card.Config, "selinuxMode")) != "" ||
		strings.TrimSpace(cfgStr(card.Config, "knownIssues")) != "" ||
		strings.TrimSpace(cfgStr(card.Config, "wontFix")) != "" ||
		strings.TrimSpace(cfgStr(card.Config, "flashSteps")) != "" ||
		strings.TrimSpace(cfgStr(card.Config, "rollbackNote")) != "" ||
		strings.TrimSpace(cfgStr(card.Config, "extraNotes")) != ""
	if !hasContent {
		var cl []porting.HardwareCheckItem
		_ = decodeConfigField(card.Config["checklist"], &cl)
		for _, it := range cl {
			if it.Status == "ok" || it.Status == "warn" || strings.TrimSpace(it.Note) != "" {
				hasContent = true
				break
			}
		}
	}
	if !hasContent {
		return errResp[string](s.logger, "porting", apperr.New(apperr.CodeInvalidPath, "发布说明卡片尚未填写供体/目标机型、已知问题或勾选任何硬件测试项，请先补充内容后再生成。", cardID))
	}
	md := porting.RenderReleaseNotesMarkdown(board, board.Cards[idx])
	if board.Cards[idx].Config == nil {
		board.Cards[idx].Config = map[string]any{}
	}
	board.Cards[idx].Config["generatedText"] = md
	board.Cards[idx].Status = porting.StatusConfigured
	board.Cards[idx].Subtitle = "已生成发布说明文本，可直接复制到社区发帖"
	saved, err := s.portingStore.Save(board)
	if err != nil {
		return errResp[string](s.logger, "porting", err)
	}
	s.emitEvent("porting:updated", saved)
	return okResp(md)
}
