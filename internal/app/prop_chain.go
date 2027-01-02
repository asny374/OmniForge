package app

import (
	"context"
	"fmt"
	"path/filepath"
	"time"

	"omniforge/internal/core/propedit"
)

// AnalyzePropOverrideChain parses all prop files under rootDir in Android load order
// and reports effective values, conflicts, rule tags, and cross-partition model consistency (REQ-04).
func (s *Service) AnalyzePropOverrideChain(rootDir string) Response[propedit.PropOverrideChainReport] {
	report, err := propedit.AnalyzeOverrideChain(rootDir)
	if err != nil {
		return errResp[propedit.PropOverrideChainReport](s.logger, "propedit", err)
	}
	return okResp(report)
}

// PreviewPropConsistencyAlign returns a per-file unified diff for aligning inconsistent prop keys (REQ-04).
func (s *Service) PreviewPropConsistencyAlign(req propedit.PropAlignRequest) Response[propedit.PropAlignResult] {
	req.DryRun = true
	res, err := propedit.PlanOrApplyConsistencyAlign(req)
	if err != nil {
		return errResp[propedit.PropAlignResult](s.logger, "propedit", err)
	}
	return okResp(res)
}

// ApplyPropConsistencyAlign atomically applies prop consistency alignment with external snapshot backup (REQ-04).
func (s *Service) ApplyPropConsistencyAlign(req propedit.PropAlignRequest) Response[propedit.PropAlignResult] {
	s.workspaceMu.RLock()
	defer s.workspaceMu.RUnlock()

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	unlock, lErr := s.lockProjectContext(ctx, req.TargetRoot)
	if lErr != nil {
		return errResp[propedit.PropAlignResult](s.logger, "propedit", lErr)
	}
	defer unlock()

	req.DryRun = false
	req.SnapshotRoot = filepath.Join(s.dataRoot, ".internal", "snapshots", "propedit")
	res, err := propedit.PlanOrApplyConsistencyAlign(req)
	if err != nil {
		return errResp[propedit.PropAlignResult](s.logger, "propedit", err)
	}
	s.logger.Info(
		"propedit",
		fmt.Sprintf("已应用 Prop 一致性对齐：%d 文件 / %d 键", res.TouchedFiles, res.ChangedKeys),
		res.SnapshotDir,
	)
	return okResp(res)
}
