package app

import (
	"fmt"

	"omniforge/internal/core/apperr"
	"omniforge/internal/core/porting"
)

// GetPortingCatalog returns the built-in Kanban card catalog for the visual porting board.
func (s *Service) GetPortingCatalog() Response[[]porting.CatalogEntry] {
	return okResp(porting.BuiltinCatalog())
}

// ListPortingBoards lists all saved porting Kanban boards ordered newest first.
func (s *Service) ListPortingBoards() Response[[]porting.Board] {
	s.workspaceMu.RLock()
	defer s.workspaceMu.RUnlock()
	if s.portingStore == nil {
		return okResp([]porting.Board{})
	}
	boards, err := s.portingStore.List()
	if err != nil {
		return errResp[[]porting.Board](s.logger, "porting", err)
	}
	return okResp(boards)
}

// GetPortingBoard loads one saved porting Kanban board by ID.
func (s *Service) GetPortingBoard(id string) Response[porting.Board] {
	s.workspaceMu.RLock()
	defer s.workspaceMu.RUnlock()
	if s.portingStore == nil {
		return errResp[porting.Board](s.logger, "porting", apperr.New(apperr.CodeInternalError, "移植看板存储未初始化。", ""))
	}
	board, err := s.portingStore.Get(id)
	if err != nil {
		return errResp[porting.Board](s.logger, "porting", err)
	}
	return okResp(board)
}

// CreatePortingBoard creates and persists a new blank porting Kanban board.
func (s *Service) CreatePortingBoard(name, portType string) Response[porting.Board] {
	s.workspaceMu.Lock()
	defer s.workspaceMu.Unlock()
	if s.portingStore == nil {
		return errResp[porting.Board](s.logger, "porting", apperr.New(apperr.CodeInternalError, "移植看板存储未初始化。", ""))
	}
	board, err := s.portingStore.CreateBlank(name, porting.PortType(portType))
	if err != nil {
		return errResp[porting.Board](s.logger, "porting", err)
	}
	s.logger.Info("porting", fmt.Sprintf("已创建移植看板：%s", board.Name), fmt.Sprintf("id=%s type=%s", board.ID, board.PortType))
	return okResp(board)
}

// SavePortingBoard normalizes and persists a porting Kanban board JSON file.
func (s *Service) SavePortingBoard(board porting.Board) Response[porting.Board] {
	s.workspaceMu.Lock()
	defer s.workspaceMu.Unlock()
	if s.portingStore == nil {
		return errResp[porting.Board](s.logger, "porting", apperr.New(apperr.CodeInternalError, "移植看板存储未初始化。", ""))
	}
	saved, err := s.portingStore.Save(board)
	if err != nil {
		return errResp[porting.Board](s.logger, "porting", err)
	}
	s.logger.Debug("porting", fmt.Sprintf("已保存移植看板：%s（%d 张卡）", saved.Name, len(saved.Cards)), fmt.Sprintf("id=%s", saved.ID))
	return okResp(saved)
}

// DeletePortingBoard deletes a saved porting Kanban board by ID.
func (s *Service) DeletePortingBoard(id string, revision uint64, generation string) Response[bool] {
	s.workspaceMu.Lock()
	defer s.workspaceMu.Unlock()
	if s.portingStore == nil {
		return errResp[bool](s.logger, "porting", apperr.New(apperr.CodeInternalError, "移植看板存储未初始化。", ""))
	}
	s.portingRunMu.Lock()
	_, running := s.portingActiveBoards[id]
	s.portingRunMu.Unlock()
	if running {
		return errResp[bool](s.logger, "porting", apperr.New(apperr.CodeBlocked, "该移植看板正在执行中，请先取消任务再删除。", id))
	}
	if err := s.portingStore.Delete(id, revision, generation); err != nil {
		return errResp[bool](s.logger, "porting", err)
	}
	s.logger.Info("porting", "已删除移植看板", fmt.Sprintf("id=%s", id))
	return okResp(true)
}
