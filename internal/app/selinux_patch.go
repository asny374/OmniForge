package app

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	wailsruntime "github.com/wailsapp/wails/v2/pkg/runtime"

	"omniforge/internal/core/apperr"
	"omniforge/internal/core/devicelog"
	"omniforge/internal/core/safepath"
)

const maxAVCDeniedLogFileBytes = 32 << 20 // 32 MiB

// SELinuxPatchRequest describes a dry-run preview or snapshot-backed apply of selected avc: denied rules.
type SELinuxPatchRequest struct {
	BoardID       string                       `json:"boardId,omitempty"`
	CardID        string                       `json:"cardId,omitempty"`
	WorkTreeRoot  string                       `json:"workTreeRoot"`
	TargetRelPath string                       `json:"targetRelPath"`
	Format        string                       `json:"format,omitempty"` // "" (auto from ext) | "cil" | "te"
	Rules         []devicelog.SELinuxAllowRule `json:"rules"`
	SelectedIDs   []string                     `json:"selectedIds"`
}

// SELinuxPatchApplyResult summarizes a committed SELinux policy patch and its rollback snapshot handle.
type SELinuxPatchApplyResult struct {
	BoardID               string `json:"boardId"`
	SnapshotID            string `json:"snapshotId"`
	TargetRelPath         string `json:"targetRelPath"`
	TargetAbsPath         string `json:"targetAbsPath"`
	Format                string `json:"format"`
	AddedCount            int    `json:"addedCount"`
	SkippedDuplicateCount int    `json:"skippedDuplicateCount"`
	DiffText              string `json:"diffText"`
	Disclaimer            string `json:"disclaimer"`
}

// SELinuxLogFileImport returns the selected log file path and parsed avc: denied extract.
type SELinuxLogFileImport struct {
	FilePath string                         `json:"filePath"`
	Extract  devicelog.SELinuxPolicyExtract `json:"extract"`
}

// PickAndParseSELinuxDeniedLogFile lets the user pick a logcat/dmesg text file and immediately
// parses & groups all avc: denied lines without modifying any project files.
func (s *Service) PickAndParseSELinuxDeniedLogFile() Response[SELinuxLogFileImport] {
	ctx := s.wailsCtx()
	if ctx == nil {
		return errResp[SELinuxLogFileImport](s.logger, "selinux", apperr.New(apperr.CodeInternalError, "桌面窗口尚未就绪。", "nil wailsCtx"))
	}
	picked, err := wailsruntime.OpenFileDialog(ctx, wailsruntime.OpenDialogOptions{
		Title: "选择 logcat / dmesg 审计日志文件",
		Filters: []wailsruntime.FileFilter{
			{DisplayName: "日志文件 (*.log;*.txt)", Pattern: "*.log;*.txt"},
			{DisplayName: "所有文件 (*.*)", Pattern: "*.*"},
		},
	})
	if err != nil {
		return errResp[SELinuxLogFileImport](s.logger, "selinux", apperr.Wrap(apperr.CodeInvalidPath, "打开日志文件选择器失败。", "", err))
	}
	clean := strings.TrimSpace(picked)
	if clean == "" {
		return okResp(SELinuxLogFileImport{})
	}
	st, err := os.Stat(clean)
	if err != nil || st.IsDir() {
		return errResp[SELinuxLogFileImport](s.logger, "selinux", apperr.New(apperr.CodeFileNotFound, "所选日志文件不存在。", clean))
	}
	if st.Size() > maxAVCDeniedLogFileBytes {
		return errResp[SELinuxLogFileImport](s.logger, "selinux", apperr.New(apperr.CodeInvalidPath, "日志文件超过 32 MiB 上限，请先过滤或截取含 avc: denied 的片段后导入。", clean))
	}
	raw, err := os.ReadFile(clean)
	if err != nil {
		return errResp[SELinuxLogFileImport](s.logger, "selinux", apperr.Wrap(apperr.CodeFileNotFound, "读取日志文件失败。", clean, err))
	}
	ext := devicelog.ParseAVCDeniedText(string(raw))
	s.logger.Info("selinux", fmt.Sprintf("导入审计日志解析完成：%d 条 denied -> %d 条候选规则（相机 %d / 性能 %d / 常规 %d）",
		ext.TotalDenials, ext.UniqueRules, ext.CameraCount, ext.PerfCount, ext.GeneralCount), clean)
	return okResp(SELinuxLogFileImport{FilePath: clean, Extract: ext})
}

// ParseSELinuxDeniedLogText parses pasted logcat/dmesg text into deduplicated, grouped candidate rules.
func (s *Service) ParseSELinuxDeniedLogText(rawText string) Response[devicelog.SELinuxPolicyExtract] {
	if strings.TrimSpace(rawText) == "" {
		return errResp[devicelog.SELinuxPolicyExtract](s.logger, "selinux", apperr.New(apperr.CodeInvalidPath, "请先粘贴或导入包含 avc: denied 的 logcat/dmesg 日志文本。", ""))
	}
	ext := devicelog.ParseAVCDeniedText(rawText)
	if ext.UniqueRules == 0 {
		return errResp[devicelog.SELinuxPolicyExtract](s.logger, "selinux", apperr.New(apperr.CodeFileNotFound, "输入文本中未解析到有效的 avc: denied 审计行（需包含 scontext、tcontext、tclass 与权限列表）。", ""))
	}
	return okResp(ext)
}

// DiscoverSELinuxPolicyFiles scans common .cil/.te locations inside workTreeRoot.
func (s *Service) DiscoverSELinuxPolicyFiles(workTreeRoot string) Response[[]string] {
	return okResp(devicelog.DiscoverSELinuxPolicyFiles(workTreeRoot))
}

// PreviewSELinuxPolicyPatch generates a read-only unified diff preview for the user-checked SELinux rules.
func (s *Service) PreviewSELinuxPolicyPatch(req SELinuxPatchRequest) Response[devicelog.SELinuxPatchPreview] {
	prev, err := devicelog.BuildSELinuxPatchPreview(req.WorkTreeRoot, req.TargetRelPath, req.Format, req.Rules, req.SelectedIDs)
	if err != nil {
		return errResp[devicelog.SELinuxPatchPreview](s.logger, "selinux", err)
	}
	return okResp(prev)
}

// ApplySELinuxPolicyPatch writes ONLY the user-checked SELinux rules into the target policy file
// inside workTreeRoot after recording a porting snapshot so the write can be rolled back cleanly.
func (s *Service) ApplySELinuxPolicyPatch(req SELinuxPatchRequest) Response[SELinuxPatchApplyResult] {
	s.workspaceMu.RLock()
	defer s.workspaceMu.RUnlock()

	cleanRoot := filepath.Clean(strings.TrimSpace(req.WorkTreeRoot))
	if cleanRoot == "" || cleanRoot == "." {
		return errResp[SELinuxPatchApplyResult](s.logger, "selinux", apperr.New(apperr.CodeInvalidPath, "请先选择目标已解包工作树目录。", ""))
	}
	lockTarget := cleanRoot
	if canon, cErr := canonicalDir(cleanRoot); cErr == nil {
		lockTarget = canon
	}
	unlock, lErr := s.lockProjectContext(context.Background(), lockTarget)
	if lErr != nil {
		return errResp[SELinuxPatchApplyResult](s.logger, "selinux", lErr)
	}
	defer unlock()

	prev, err := devicelog.BuildSELinuxPatchPreview(cleanRoot, req.TargetRelPath, req.Format, req.Rules, req.SelectedIDs)
	if err != nil {
		return errResp[SELinuxPatchApplyResult](s.logger, "selinux", err)
	}
	if prev.AddedCount == 0 {
		return errResp[SELinuxPatchApplyResult](s.logger, "selinux", apperr.New(apperr.CodeInvalidPath, "所选规则已全部存在于目标文件中，无需重复写入。", prev.TargetRelPath))
	}

	boardID := strings.TrimSpace(req.BoardID)
	if boardID == "" {
		boardID = "selinux-patches"
	}
	cardID := strings.TrimSpace(req.CardID)
	if cardID == "" {
		cardID = "selinux-avc-patch"
	}

	snap := s.portingSnaps.Begin(boardID, cardID, "SELinux 策略补丁 · "+filepath.Base(prev.TargetRelPath))
	if rErr := s.portingSnaps.RecordBeforeWrite(snap, prev.TargetAbsPath); rErr != nil {
		return errResp[SELinuxPatchApplyResult](s.logger, "selinux", apperr.Wrap(apperr.CodeStateSaveFailed, "记录 SELinux 策略快照失败，已中止写入。", prev.TargetAbsPath, rErr))
	}
	if err := safepath.MkdirAllInRoot(cleanRoot, filepath.Dir(prev.TargetAbsPath), 0o755); err != nil {
		return errResp[SELinuxPatchApplyResult](s.logger, "selinux", apperr.Wrap(apperr.CodeStateSaveFailed, "创建 SELinux 策略目录失败。", prev.TargetAbsPath, err))
	}
	if err := safepath.WriteFileInRoot(cleanRoot, prev.TargetAbsPath, []byte(prev.PatchedContent), 0o644); err != nil {
		if undoErr := s.portingSnaps.RevertPending(snap, []string{cleanRoot}); undoErr != nil {
			return errResp[SELinuxPatchApplyResult](s.logger, "selinux", apperr.Wrap(apperr.CodeStateSaveFailed,
				"写入 SELinux 策略文件失败，且自动回滚也未成功，请立即检查目标文件与快照目录。", prev.TargetAbsPath, fmt.Errorf("%w; rollback: %v", err, undoErr)))
		}
		return errResp[SELinuxPatchApplyResult](s.logger, "selinux", apperr.Wrap(apperr.CodeStateSaveFailed, "写入 SELinux 策略文件失败，已自动回滚到写入前状态。", prev.TargetAbsPath, err))
	}
	snap.Summary = fmt.Sprintf("写入 %d 条 SELinux (%s) 规则到 %s", prev.AddedCount, prev.Format, prev.TargetRelPath)
	if cErr := s.portingSnaps.Commit(snap); cErr != nil {
		if undoErr := s.portingSnaps.RevertPending(snap, []string{cleanRoot}); undoErr != nil {
			return errResp[SELinuxPatchApplyResult](s.logger, "selinux", apperr.Wrap(apperr.CodeStateSaveFailed,
				"提交 SELinux 策略快照失败，且自动回滚未完成，请立即检查目标文件。", prev.TargetAbsPath, fmt.Errorf("%w; rollback: %v", cErr, undoErr)))
		}
		return errResp[SELinuxPatchApplyResult](s.logger, "selinux", apperr.Wrap(apperr.CodeStateSaveFailed, "提交 SELinux 策略快照失败，已自动回滚并还原原策略文件。", prev.TargetAbsPath, cErr))
	}

	s.logger.Info("selinux", fmt.Sprintf("已写入 %d 条 SELinux %s 规则到 %s（快照 %s）", prev.AddedCount, prev.Format, prev.TargetRelPath, snap.ID), prev.TargetAbsPath)
	return okResp(SELinuxPatchApplyResult{
		BoardID:               boardID,
		SnapshotID:            snap.ID,
		TargetRelPath:         prev.TargetRelPath,
		TargetAbsPath:         prev.TargetAbsPath,
		Format:                prev.Format,
		AddedCount:            prev.AddedCount,
		SkippedDuplicateCount: prev.SkippedDuplicateCount,
		DiffText:              prev.DiffText,
		Disclaimer:            prev.Disclaimer,
	})
}

// VerifySELinuxPolicyWithSecilc runs external secilc to compile-verify a target .cil policy inside workTreeRoot.
// Never reports verified when secilc is absent.
func (s *Service) VerifySELinuxPolicyWithSecilc(workTreeRoot, targetRelPath string) Response[devicelog.SELinuxSecilcResult] {
	cleanRoot := filepath.Clean(strings.TrimSpace(workTreeRoot))
	if cleanRoot == "" || cleanRoot == "." {
		return errResp[devicelog.SELinuxSecilcResult](s.logger, "selinux", apperr.New(apperr.CodeInvalidPath, "请先选择目标已解包工作树目录。", ""))
	}
	rel := strings.TrimLeft(strings.ReplaceAll(strings.TrimSpace(targetRelPath), "\\", "/"), "/")
	if rel == "" {
		rel = "etc/selinux/plat_sepolicy.cil"
	}
	relOS := filepath.FromSlash(rel)
	if strings.Contains(rel, "..") || strings.Contains(rel, ":") || !filepath.IsLocal(relOS) {
		return errResp[devicelog.SELinuxSecilcResult](s.logger, "selinux", apperr.New(apperr.CodeInvalidPath, "目标策略文件相对路径非法。", targetRelPath))
	}
	absPath := filepath.Join(cleanRoot, relOS)
	if err := safepath.EnsureSafeTarget(cleanRoot, absPath); err != nil {
		return errResp[devicelog.SELinuxSecilcResult](s.logger, "selinux", err)
	}
	ext := s.externalToolPaths()
	res, err := devicelog.VerifySELinuxWithSecilc(context.Background(), ext.SecilcPath, ext.ToolsWorkDir, absPath)
	if err != nil {
		return errResp[devicelog.SELinuxSecilcResult](s.logger, "selinux", err)
	}
	return okResp(res)
}
