package app

import (
	"fmt"
	"path/filepath"
	"strings"

	"omniforge/internal/core/apperr"
	"omniforge/internal/core/imgengine"
	"omniforge/internal/core/porting"
)

// ListPortingPresets returns all built-in porting/modding presets grouped by category.
// Presets are opt-in (default unchecked) and never gate or lock board execution.
func (s *Service) ListPortingPresets() Response[[]porting.PortingPreset] {
	return okResp(porting.BuiltinPortingPresets())
}

// ApplyPortingPresetsToBoard inserts the selected preset cards/rules into an existing Kanban board
// and persists the updated board. Every inserted card remains editable, reorderable, and deletable.
func (s *Service) ApplyPortingPresetsToBoard(boardID string, presetIDs []string) Response[porting.PresetApplyResult] {
	s.workspaceMu.RLock()
	defer s.workspaceMu.RUnlock()
	if s.portingStore == nil {
		return errResp[porting.PresetApplyResult](s.logger, "porting", apperr.New(apperr.CodeInternalError, "移植看板存储未初始化。", ""))
	}
	if len(presetIDs) == 0 {
		return errResp[porting.PresetApplyResult](s.logger, "porting", apperr.New(apperr.CodeInvalidPath, "请先勾选至少一条预设后再插入看板。", ""))
	}
	board, err := s.portingStore.Get(boardID)
	if err != nil {
		return errResp[porting.PresetApplyResult](s.logger, "porting", err)
	}
	res := porting.ApplyPresetsToBoard(board, presetIDs)
	if len(res.InsertedCardIDs) > 0 {
		saved, sErr := s.portingStore.Save(res.Board)
		if sErr != nil {
			return errResp[porting.PresetApplyResult](s.logger, "porting", sErr)
		}
		res.Board = saved
		s.emitEvent("porting:updated", saved)
	}
	s.logger.Info("porting", fmt.Sprintf("套用移植预设到看板 %s：%s", board.Name, res.Summary), strings.Join(res.AppliedIDs, ","))
	return okResp(res)
}

// SearchPortingWorkTreeFiles searches an unpacked partition worktree for files matching fileName
// (e.g. audio_policy_configuration.xml / audio_device.xml for preset B1) without guessing paths.
func (s *Service) SearchPortingWorkTreeFiles(rootDir, fileName string) Response[[]string] {
	if strings.TrimSpace(rootDir) == "" || strings.TrimSpace(fileName) == "" {
		return errResp[[]string](s.logger, "porting", apperr.New(apperr.CodeInvalidPath, "请指定要搜索的工作树目录与目标文件名。", ""))
	}
	return okResp(porting.SearchWorkTreeFilesByName(rootDir, fileName))
}

// InspectPartitionSharedBlocks inspects a partition image to report whether EXT4_FEATURE_RO_COMPAT_SHARED_BLOCKS is set.
func (s *Service) InspectPartitionSharedBlocks(imagePath string) Response[imgengine.ImageSummary] {
	clean := filepath.Clean(strings.TrimSpace(imagePath))
	if clean == "" || clean == "." {
		return errResp[imgengine.ImageSummary](s.logger, "porting", apperr.New(apperr.CodeInvalidPath, "请先选择要检测 shared_blocks 的分区镜像。", ""))
	}
	sum, err := imgengine.InspectImage(clean)
	if err != nil {
		return errResp[imgengine.ImageSummary](s.logger, "porting", err)
	}
	return okResp(sum)
}

// BuildPortingDependencyAutofill scans missing ELF libraries in targetRoot and builds copy_from_donor rules from donorRoot (N7).
func (s *Service) BuildPortingDependencyAutofill(targetRoot, donorRoot string, specificRelPaths []string) Response[porting.DependencyAutofillPlan] {
	plan, err := porting.BuildDependencyAutofillPlan(targetRoot, donorRoot, specificRelPaths)
	if err != nil {
		return errResp[porting.DependencyAutofillPlan](s.logger, "porting", err)
	}
	return okResp(plan)
}

// ApplyPortingDependencyAutofillToBoard builds an ELF dependency autofill plan and inserts a ready-to-review
// CardModifyFilePatch card into the specified porting board (N7, G1 complete form).
func (s *Service) ApplyPortingDependencyAutofillToBoard(boardID, targetRoot, donorRoot string, specificRelPaths []string) Response[porting.DependencyAutofillPlan] {
	s.workspaceMu.RLock()
	defer s.workspaceMu.RUnlock()
	if s.portingStore == nil {
		return errResp[porting.DependencyAutofillPlan](s.logger, "porting", apperr.New(apperr.CodeInternalError, "移植看板存储未初始化。", ""))
	}
	board, err := s.portingStore.Get(boardID)
	if err != nil {
		return errResp[porting.DependencyAutofillPlan](s.logger, "porting", err)
	}
	plan, err := porting.BuildDependencyAutofillPlan(targetRoot, donorRoot, specificRelPaths)
	if err != nil {
		return errResp[porting.DependencyAutofillPlan](s.logger, "porting", err)
	}
	if len(plan.Rules) > 0 {
		card := porting.NewCard(porting.CardModifyFilePatch, porting.ColModify)
		card.Title = fmt.Sprintf("文件补丁：自动补齐供体缺失依赖（%d 项）", len(plan.Rules))
		card.Subtitle = plan.Summary
		card.Status = porting.StatusConfigured
		card.Note = "由 ELF 依赖扫描（N7）自动生成，可逐条增删改；执行走快照并支持单项回滚。"
		card.Config["targetRoot"] = targetRoot
		card.Config["rules"] = plan.Rules
		board.Cards = append(board.Cards, card)
		saved, sErr := s.portingStore.Save(board)
		if sErr != nil {
			return errResp[porting.DependencyAutofillPlan](s.logger, "porting", sErr)
		}
		s.emitEvent("porting:updated", saved)
	}
	return okResp(plan)
}
