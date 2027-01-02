package app

import (
	"context"
	"fmt"
	"path/filepath"
	"time"

	"omniforge/internal/core/bootimg"
	"omniforge/internal/core/devicelog"
	"omniforge/internal/core/imgengine"
)

// SELinuxEnforcingRequest configures REQ-01 candidate evaluation, preview, or verified apply.
type SELinuxEnforcingRequest struct {
	WorkTreeRoot    string                       `json:"workTreeRoot"`
	TargetRelPath   string                       `json:"targetRelPath"`
	Format          string                       `json:"format,omitempty"`
	Rules           []devicelog.SELinuxAllowRule `json:"rules"`
	SelectedIDs     []string                     `json:"selectedIds,omitempty"`
	ActionOverrides map[string]string            `json:"actionOverrides,omitempty"` // ruleID -> allow | dontaudit
	RawAVCText      string                       `json:"rawAvcText,omitempty"`
}

// EvaluateSELinuxEnforcingCandidates classifies each AVC candidate against existing policy and neverallow rules (REQ-01).
func (s *Service) EvaluateSELinuxEnforcingCandidates(req SELinuxEnforcingRequest) Response[[]devicelog.SELinuxEvaluatedCandidate] {
	cands, err := devicelog.EvaluateSELinuxCandidates(req.WorkTreeRoot, req.TargetRelPath, req.Format, req.Rules, req.ActionOverrides)
	if err != nil {
		return errResp[[]devicelog.SELinuxEvaluatedCandidate](s.logger, "selinux", err)
	}
	return okResp(cands)
}

// PreviewSELinuxEnforcingPatch builds a replacement-aware unified diff and blocks neverallow conflicts (REQ-01).
func (s *Service) PreviewSELinuxEnforcingPatch(req SELinuxEnforcingRequest) Response[devicelog.SELinuxEnforcingPatchPlan] {
	plan, err := devicelog.BuildEnforcingPatchPlan(req.WorkTreeRoot, req.TargetRelPath, req.Format, req.Rules, req.SelectedIDs, req.ActionOverrides)
	if err != nil {
		return errResp[devicelog.SELinuxEnforcingPatchPlan](s.logger, "selinux", err)
	}
	return okResp(plan)
}

// ApplySELinuxEnforcingPatch writes the patch with external snapshot, runs policy validator, and rolls back on failure (REQ-01).
func (s *Service) ApplySELinuxEnforcingPatch(req SELinuxEnforcingRequest) Response[devicelog.SELinuxEnforcingSession] {
	s.workspaceMu.RLock()
	defer s.workspaceMu.RUnlock()

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	unlock, lErr := s.lockProjectContext(ctx, req.WorkTreeRoot)
	if lErr != nil {
		return errResp[devicelog.SELinuxEnforcingSession](s.logger, "selinux", lErr)
	}
	defer unlock()

	plan, err := devicelog.BuildEnforcingPatchPlan(req.WorkTreeRoot, req.TargetRelPath, req.Format, req.Rules, req.SelectedIDs, req.ActionOverrides)
	if err != nil {
		return errResp[devicelog.SELinuxEnforcingSession](s.logger, "selinux", err)
	}
	// Store pre-write snapshots strictly outside WorkTreeRoot so unpacked partition images are never polluted.
	plan.SnapshotRoot = filepath.Join(s.dataRoot, ".internal", "snapshots", "selinux")

	unresolved := 0
	for _, c := range plan.Candidates {
		if c.Status == devicelog.SELinuxCandidateNew || c.Status == devicelog.SELinuxCandidateNeverallowConflict || c.Status == devicelog.SELinuxCandidateIndeterminate {
			unresolved++
		}
	}
	unresolvedAfter := unresolved - (plan.AddedCount + plan.ReplacedCount)
	if unresolvedAfter < 0 {
		unresolvedAfter = 0
	}
	cfg := s.settingsMgr.Get()

	sess, err := devicelog.ApplyEnforcingPatchWithVerify(ctx, plan, req.RawAVCText, unresolvedAfter, cfg.Paths.ToolsWorkDir, cfg.Paths.SecilcPath, nil)
	if err != nil {
		return errResp[devicelog.SELinuxEnforcingSession](s.logger, "selinux", err)
	}
	s.logger.Info(
		"selinux",
		fmt.Sprintf("已应用 Enforcing 策略补丁：新增 %d / 替换 %d / 可切 Enforcing=%v", sess.GeneratedCount, sess.ReplacedCount, sess.CanSwitchEnforcing),
		plan.TargetRelPath,
	)
	return okResp(sess)
}

// PreviewSELinuxEnforcingSwitch returns a read-only diff for switching permissive -> enforcing (REQ-01).
func (s *Service) PreviewSELinuxEnforcingSwitch(workTreeRoot string) Response[devicelog.EnforcingSwitchDiffPlan] {
	plan, err := devicelog.BuildEnforcingModeSwitchDiff(workTreeRoot)
	if err != nil {
		return errResp[devicelog.EnforcingSwitchDiffPlan](s.logger, "selinux", err)
	}
	return okResp(plan)
}

// UnshareExt4SharedBlocks removes shared_blocks feature from srcImg into outImg and verifies file inventory digest (REQ-03).
func (s *Service) UnshareExt4SharedBlocks(srcImg, outImg string) Response[imgengine.SharedBlocksRepairResult] {
	s.workspaceMu.RLock()
	defer s.workspaceMu.RUnlock()

	cfg := s.settingsMgr.Get()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()

	unlock, lErr := s.lockProjectContexts(ctx, []string{srcImg, outImg})
	if lErr != nil {
		return errResp[imgengine.SharedBlocksRepairResult](s.logger, "imgengine", lErr)
	}
	defer unlock()

	res, err := imgengine.UnshareExt4SharedBlocks(ctx, srcImg, outImg, cfg.Paths.ToolsWorkDir, s.runner)
	if err != nil {
		return errResp[imgengine.SharedBlocksRepairResult](s.logger, "imgengine", err)
	}
	s.logger.Info("imgengine", fmt.Sprintf("已解除 shared_blocks 并校验通过：%d 文件（%s）", res.AfterFileCount, res.Method), res.OutputImage)
	return okResp(res)
}

// DetectErofsCompressionSupport returns available EROFS compression algorithms with kernel/module provenance (REQ-03).
func (s *Service) DetectErofsCompressionSupport(kernelOrBootDir, manualAlgo string) Response[imgengine.ErofsAlgoReport] {
	return okResp(imgengine.DetectErofsCompressionSupport(kernelOrBootDir, manualAlgo))
}

// ValidateFstabConsistency verifies fstab mount fs_type entries against actual partition image types (REQ-03).
func (s *Service) ValidateFstabConsistency(rootDir, relPath string, actualPartitionFS map[string]string) Response[bootimg.FstabConsistencyReport] {
	rep, err := bootimg.ValidateFstabAgainstPartitionFS(rootDir, relPath, actualPartitionFS)
	if err != nil {
		return errResp[bootimg.FstabConsistencyReport](s.logger, "bootimg", err)
	}
	return okResp(rep)
}

// InspectVendorBootBudget checks v3/v4 vendor_boot ramdisk fragments & partition size headroom (REQ-07).
func (s *Service) InspectVendorBootBudget(workDir string, overrideLimitBytes int64) Response[bootimg.VendorBootBudgetReport] {
	rep, err := bootimg.InspectVendorBootBudget(workDir, overrideLimitBytes)
	if err != nil {
		return errResp[bootimg.VendorBootBudgetReport](s.logger, "bootimg", err)
	}
	return okResp(rep)
}
