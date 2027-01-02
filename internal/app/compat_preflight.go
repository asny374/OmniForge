package app

import (
	"context"
	"strings"
	"time"

	"omniforge/internal/core/apperr"
	"omniforge/internal/core/porting"
)

// RunPortingCompatPreflight executes REQ-02 read-only donor/base compatibility preflight
// and returns structured metadata, pass/warn/fail checks, and copyable Markdown.
func (s *Service) RunPortingCompatPreflight(donorPath, basePath string) Response[porting.CompatPreflightReport] {
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()

	report, err := porting.RunCompatPreflight(ctx, donorPath, basePath)
	if err != nil {
		return errResp[porting.CompatPreflightReport](s.logger, "compat", err)
	}
	s.logger.Info(
		"compat",
		"兼容性预检完成",
		strings.Join([]string{
			"donor=" + strings.TrimSpace(donorPath),
			"base=" + strings.TrimSpace(basePath),
		}, " "),
	)
	return okResp(report)
}

// RunBoardCompatPreflight runs REQ-02 preflight using the active donor & base input cards of a porting board.
func (s *Service) RunBoardCompatPreflight(boardID string) Response[porting.CompatPreflightReport] {
	s.workspaceMu.RLock()
	if s.portingStore == nil {
		s.workspaceMu.RUnlock()
		return errResp[porting.CompatPreflightReport](s.logger, "compat", apperr.New(apperr.CodeInternalError, "移植看板存储未初始化。", ""))
	}
	board, err := s.portingStore.Get(boardID)
	s.workspaceMu.RUnlock()
	if err != nil {
		return errResp[porting.CompatPreflightReport](s.logger, "compat", err)
	}
	var donorPath, basePath string
	for _, c := range board.Cards {
		if !c.Enabled {
			continue
		}
		src := ""
		if c.Config != nil {
			if ur, ok := c.Config["unpackedRoot"].(string); ok && strings.TrimSpace(ur) != "" {
				src = strings.TrimSpace(ur)
			} else if sp, ok := c.Config["sourcePath"].(string); ok && strings.TrimSpace(sp) != "" {
				src = strings.TrimSpace(sp)
			}
		}
		if src == "" {
			continue
		}
		if c.Type == porting.CardInputDonor && donorPath == "" {
			donorPath = src
		} else if c.Type == porting.CardInputBase && basePath == "" {
			basePath = src
		}
	}
	return s.RunPortingCompatPreflight(donorPath, basePath)
}
