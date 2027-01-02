package app

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	wailsruntime "github.com/wailsapp/wails/v2/pkg/runtime"

	"omniforge/internal/core/apperr"
	"omniforge/internal/core/devicelog"
	"omniforge/internal/core/porting"
	"omniforge/internal/core/scheme"
	"omniforge/internal/core/sysinfo"
	"omniforge/internal/core/taskqueue"
)

// ===== E1: Export Privacy-Redacted Help Bundle (Markdown) =====

func (s *Service) ExportRedactedHelpBundleDialog(info *devicelog.DeviceInfo) Response[string] {
	s.devLog.mu.Lock()
	lines := append([]devicelog.ParsedLine(nil), s.devLog.lines...)
	s.devLog.mu.Unlock()
	if len(lines) == 0 {
		return errResp[string](s.logger, "devicelog", apperr.New(apperr.CodeInvalidPath, "当前暂无已抓取或回放的设备日志，请先抓取或加载日志文件。", ""))
	}
	analysis := devicelog.AnalyzeLines(lines)
	md := devicelog.BuildRedactedHelpBundleMarkdown(info, analysis)

	ctx := s.wailsCtx()
	if ctx == nil {
		return errResp[string](s.logger, "devicelog", apperr.New(apperr.CodeInternalError, "桌面窗口尚未就绪。", ""))
	}
	dst, err := wailsruntime.SaveFileDialog(ctx, wailsruntime.SaveDialogOptions{
		Title:           "导出脱敏排错求助报告 (Markdown)",
		DefaultFilename: fmt.Sprintf("omniforge-help-bundle-%s.md", time.Now().Format("20060102-150405")),
		Filters:         []wailsruntime.FileFilter{{DisplayName: "Markdown (*.md)", Pattern: "*.md"}},
	})
	if err != nil {
		return errResp[string](s.logger, "devicelog", err)
	}
	if strings.TrimSpace(dst) == "" {
		return okResp("")
	}
	if err := os.WriteFile(dst, []byte(md), 0o644); err != nil {
		return errResp[string](s.logger, "devicelog", err)
	}
	s.logger.Info("devicelog", "已导出脱敏排错求助报告", "path="+dst)
	return okResp(dst)
}

// ===== E3: Read-Only Pull Device Config for Diff =====

func (s *Service) PullDeviceConfigForDiff(backend, adbPath, serverAddr, serial, remotePath string) Response[string] {
	client := s.newADBClient(backend, adbPath, serverAddr)
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	content, err := client.ReadDeviceFileReadOnly(ctx, serial, remotePath)
	if err != nil {
		return errResp[string](s.logger, "devicelog", err)
	}
	outDir := filepath.Join(s.dataRoot, "device-pulled", time.Now().Format("20060102-150405"))
	rel := strings.TrimLeft(strings.ReplaceAll(remotePath, "\\", "/"), "/")
	// Strip single-partition mount prefix (/vendor/, /product/, /odm/, /system_ext/, /mi_ext/)
	// so pulled paths align directly with unpacked partition worktrees (where vendor/build.prop lives at <workTree>/build.prop),
	// while keeping system/build.prop intact for SAR system.img worktrees!
	for _, prefix := range []string{"vendor/", "product/", "odm/", "system_ext/", "mi_ext/"} {
		if strings.HasPrefix(strings.ToLower(rel), prefix) {
			rel = rel[len(prefix):]
			break
		}
	}
	cleanRel := filepath.Clean(filepath.FromSlash(rel))
	if rel == "" || !filepath.IsLocal(cleanRel) || strings.Contains(rel, ":") || strings.ContainsRune(rel, 0) {
		return errResp[string](s.logger, "devicelog", apperr.New(apperr.CodeInvalidPath, "非法的实机文件路径，已拦截潜在路径穿越。", remotePath))
	}
	dst := filepath.Join(outDir, cleanRel)
	if relCheck, rErr := filepath.Rel(outDir, dst); rErr != nil || !filepath.IsLocal(relCheck) {
		return errResp[string](s.logger, "devicelog", apperr.New(apperr.CodeInvalidPath, "目标路径超出允许的输出目录。", remotePath))
	}
	if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
		return errResp[string](s.logger, "devicelog", err)
	}
	if err := os.WriteFile(dst, []byte(content), 0o644); err != nil {
		return errResp[string](s.logger, "devicelog", err)
	}
	s.logger.Info("devicelog", fmt.Sprintf("已只读拉取实机配置 %s (%d B)", remotePath, len(content)), "dir="+outDir)
	return okResp(outDir)
}

// ===== E4: Saved Wireless ADB History =====

type WirelessADBRecord struct {
	Addr     string `json:"addr"`
	Label    string `json:"label"`
	LastUsed string `json:"lastUsed"`
}

const wirelessADBRelPath = "wireless_adb_history.json"

func (s *Service) ListSavedWirelessADB() Response[[]WirelessADBRecord] {
	s.workspaceMu.RLock()
	defer s.workspaceMu.RUnlock()
	s.wirelessADBMu.Lock()
	defer s.wirelessADBMu.Unlock()
	var list []WirelessADBRecord
	if err := s.readDataJSONNoLock(wirelessADBRelPath, &list); err != nil && !errors.Is(err, os.ErrNotExist) {
		return errResp[[]WirelessADBRecord](s.logger, "devicelog", apperr.Wrap(apperr.CodeCorruptedInput, "无线 ADB 历史记录文件已损坏，已保留原文件未覆盖，请检查 wireless_adb_history.json。", wirelessADBRelPath, err))
	}
	if list == nil {
		list = []WirelessADBRecord{}
	}
	return okResp(list)
}

func (s *Service) SaveWirelessADB(addr, label string) Response[[]WirelessADBRecord] {
	addr = strings.TrimSpace(addr)
	if addr == "" {
		return errResp[[]WirelessADBRecord](s.logger, "devicelog", apperr.New(apperr.CodeInvalidPath, "请输入无线 ADB 地址（IP:端口）。", ""))
	}
	s.workspaceMu.RLock()
	defer s.workspaceMu.RUnlock()
	s.wirelessADBMu.Lock()
	defer s.wirelessADBMu.Unlock()
	var list []WirelessADBRecord
	if err := s.readDataJSONNoLock(wirelessADBRelPath, &list); err != nil && !errors.Is(err, os.ErrNotExist) {
		return errResp[[]WirelessADBRecord](s.logger, "devicelog", apperr.Wrap(apperr.CodeCorruptedInput, "无线 ADB 历史记录文件已损坏，已停止写入以免覆盖原文件，请先检查 wireless_adb_history.json。", wirelessADBRelPath, err))
	}
	next := []WirelessADBRecord{{
		Addr:     addr,
		Label:    strings.TrimSpace(label),
		LastUsed: time.Now().Format("2006-01-02 15:04"),
	}}
	for _, it := range list {
		if !strings.EqualFold(it.Addr, addr) {
			next = append(next, it)
		}
		if len(next) >= 12 {
			break
		}
	}
	if err := s.writeDataJSONNoLock(wirelessADBRelPath, next); err != nil {
		return errResp[[]WirelessADBRecord](s.logger, "devicelog", apperr.Wrap(apperr.CodeStateSaveFailed, "保存无线 ADB 收藏地址失败。", wirelessADBRelPath, err))
	}
	return okResp(next)
}

func (s *Service) DeleteWirelessADB(addr string) Response[[]WirelessADBRecord] {
	s.workspaceMu.RLock()
	defer s.workspaceMu.RUnlock()
	s.wirelessADBMu.Lock()
	defer s.wirelessADBMu.Unlock()
	var list []WirelessADBRecord
	if err := s.readDataJSONNoLock(wirelessADBRelPath, &list); err != nil && !errors.Is(err, os.ErrNotExist) {
		return errResp[[]WirelessADBRecord](s.logger, "devicelog", apperr.Wrap(apperr.CodeCorruptedInput, "无线 ADB 历史记录文件已损坏，已停止删除以免覆盖原文件，请先检查 wireless_adb_history.json。", wirelessADBRelPath, err))
	}
	next := make([]WirelessADBRecord, 0, len(list))
	for _, it := range list {
		if !strings.EqualFold(it.Addr, strings.TrimSpace(addr)) {
			next = append(next, it)
		}
	}
	if err := s.writeDataJSONNoLock(wirelessADBRelPath, next); err != nil {
		return errResp[[]WirelessADBRecord](s.logger, "devicelog", apperr.Wrap(apperr.CodeStateSaveFailed, "删除无线 ADB 收藏地址失败。", wirelessADBRelPath, err))
	}
	return okResp(next)
}

// ===== F2 / F3 / F4 / F5: Porting ELF Deps, Cancel Run, Auto Release Audit, Clone Board =====

func (s *Service) CheckPortingELFDependencies(targetRoot, donorRoot string, specificRelPaths []string) Response[porting.ELFDependencyReport] {
	rep, err := porting.CheckELFDependencies(targetRoot, donorRoot, specificRelPaths)
	if err != nil {
		return errResp[porting.ELFDependencyReport](s.logger, "porting", err)
	}
	s.logger.Info("porting", rep.Summary, "target="+targetRoot)
	return okResp(rep)
}

func (s *Service) CancelPortingRun(boardID string) Response[bool] {
	targetBoard := strings.TrimSpace(boardID)
	cancelled := false

	var taskIDsToCancel []string
	s.portingRunMu.Lock()
	if targetBoard != "" {
		if tid, ok := s.portingActiveBoards[targetBoard]; ok {
			// Always persist pending cancel intent until task reaches terminal state,
			// covering both pre-submit and OnBeforeEnqueue->enqueue windows.
			s.portingCancelPending[targetBoard] = true
			cancelled = true
			if tid != "" {
				taskIDsToCancel = append(taskIDsToCancel, tid)
			}
		}
	} else {
		for bid, tid := range s.portingActiveBoards {
			s.portingCancelPending[bid] = true
			cancelled = true
			if tid != "" {
				taskIDsToCancel = append(taskIDsToCancel, tid)
			}
		}
	}
	s.portingRunMu.Unlock()

	for _, tid := range taskIDsToCancel {
		if err := s.queue.Cancel(tid); err == nil {
			cancelled = true
		}
	}
	// Do not mutate Running=false directly here; let the runner goroutine persist terminal state cleanly.
	return okResp(cancelled)
}

func (s *Service) BuildBoardAutoReleaseAudit(boardID string) Response[string] {
	if s.portingStore == nil {
		return errResp[string](s.logger, "porting", apperr.New(apperr.CodeInternalError, "移植看板存储未初始化。", ""))
	}
	b, err := s.portingStore.Get(boardID)
	if err != nil {
		return errResp[string](s.logger, "porting", err)
	}
	var lines []string
	var risks []string
	for _, c := range b.Cards {
		if !c.Enabled {
			continue
		}
		switch c.Type {
		case porting.CardModifyFilePatch:
			if rules, ok := c.Config["rules"].([]any); ok && len(rules) > 0 {
				lines = append(lines, fmt.Sprintf("- 文件补丁（%s）：应用 %d 条规则", c.Title, len(rules)))
			}
		case porting.CardDecisionProps:
			if items, ok := c.Config["items"].([]any); ok && len(items) > 0 {
				lines = append(lines, fmt.Sprintf("- Prop 合并：核对 %d 项属性差异", len(items)))
			}
		case porting.CardDecisionFeatures:
			if items, ok := c.Config["items"].([]any); ok && len(items) > 0 {
				lines = append(lines, fmt.Sprintf("- 系统特性合并：配置 %d 项特性开关", len(items)))
			}
		case porting.CardModifyDebloat:
			if targets, ok := c.Config["targets"].([]any); ok && len(targets) > 0 {
				lines = append(lines, fmt.Sprintf("- 预装精简（%s）：精简 %d 项（模式：%s）", c.Title, len(targets), firstNonEmptyStr(cfgStr(c.Config, "mode"), "module")))
			}
		case porting.CardModifyVintf:
			lines = append(lines, fmt.Sprintf("- VINTF 清单检查与适配（%s）", c.Title))
		case porting.CardModifyFstab:
			lines = append(lines, fmt.Sprintf("- fstab 修补：去 AVB=%v · 去加密=%v · 转换=%s",
				cfgBool(c.Config, "disableAvb", true), cfgBool(c.Config, "disableEnc", false), firstNonEmptyStr(cfgStr(c.Config, "convertFs"), "不变")))
		case porting.CardModifySELinux:
			if cfgBool(c.Config, "permissive", false) {
				risks = append(risks, "⚠️ 已开启 SELinux Permissive（建议稳定后收紧）")
			}
			if selIDs, ok := c.Config["avcSelectedIds"].([]any); ok && len(selIDs) > 0 {
				lines = append(lines, fmt.Sprintf("- SELinux 策略：已勾选 %d 条 avc: denied 候选规则写入策略文件", len(selIDs)))
			}
			if pp := strings.TrimSpace(cfgStr(c.Config, "policyPatchPath")); pp != "" {
				lines = append(lines, fmt.Sprintf("- SELinux 策略：已导入策略补丁 %s", filepath.Base(pp)))
			}
			if cfgBool(c.Config, "verifySecilc", false) {
				lines = append(lines, "- SELinux 策略：已启用 secilc 编译验证")
			}
		case porting.CardModifyForceADB:
			risks = append(risks, "⚠️ 看板启用了强开 ADB 调试卡片（公开发布前请务必关闭或清理 ro.adb.secure=0）")
		case porting.CardModifyRoot:
			lines = append(lines, fmt.Sprintf("- 离线 Root 注入：%s", firstNonEmptyStr(cfgStr(c.Config, "provider"), "magisk")))
		case porting.CardOutputAVB:
			fl := cfgStr(c.Config, "flags")
			lines = append(lines, fmt.Sprintf("- AVB 重签：模式=%s · flags=%s", firstNonEmptyStr(cfgStr(c.Config, "mode"), "vbmeta"), firstNonEmptyStr(fl, "keep")))
			if fl == "2" || fl == "3" {
				risks = append(risks, fmt.Sprintf("⚠️ AVB 输出设置了 flags=%s（已禁用校验），仅限已解锁 Bootloader 设备刷入", fl))
			}
		}
	}
	var sb strings.Builder
	sb.WriteString("### 看板改动自动汇总\n")
	if len(lines) == 0 {
		sb.WriteString("- 当前已启用基础流程卡片（无额外补丁项）\n")
	} else {
		sb.WriteString(strings.Join(lines, "\n") + "\n")
	}
	if len(risks) > 0 {
		sb.WriteString("\n### 发布前风险提醒\n")
		sb.WriteString(strings.Join(risks, "\n") + "\n")
	}
	return okResp(sb.String())
}

func (s *Service) ClonePortingBoard(boardID, newName string) Response[porting.Board] {
	s.workspaceMu.Lock()
	if s.portingStore == nil {
		s.workspaceMu.Unlock()
		return errResp[porting.Board](s.logger, "porting", apperr.New(apperr.CodeInternalError, "移植看板存储未初始化。", ""))
	}
	src, err := s.portingStore.Get(boardID)
	if err != nil {
		s.workspaceMu.Unlock()
		return errResp[porting.Board](s.logger, "porting", err)
	}
	// Deep-clone board preserving ALL local paths & inspections (do NOT route through sanitized recipe export!)
	raw, err := json.Marshal(src)
	if err != nil {
		s.workspaceMu.Unlock()
		return errResp[porting.Board](s.logger, "porting", err)
	}
	var cloned porting.Board
	if err := json.Unmarshal(raw, &cloned); err != nil {
		s.workspaceMu.Unlock()
		return errResp[porting.Board](s.logger, "porting", err)
	}
	nowStr := time.Now().Format(time.RFC3339)
	cloned.ID = ""
	cloned.Revision = 0
	if strings.TrimSpace(newName) != "" {
		cloned.Name = strings.TrimSpace(newName)
	} else {
		cloned.Name = src.Name + " (副本)"
	}
	cloned.CreatedAt = nowStr
	cloned.UpdatedAt = nowStr
	cloned.RunState = nil
	for i := range cloned.Cards {
		cloned.Cards[i].ID = fmt.Sprintf("card-%d-%d", time.Now().UnixNano()%1_000_000, i+1)
		cloned.Cards[i].LastRun = nil
		cloned.Cards[i].SnapshotID = ""
		if cloned.Cards[i].Status == porting.StatusRunning ||
			cloned.Cards[i].Status == porting.StatusFailed ||
			cloned.Cards[i].Status == porting.StatusSucceeded {
			cloned.Cards[i].Status = porting.StatusConfigured
		}
	}
	saved, err := s.portingStore.Save(cloned)
	s.workspaceMu.Unlock()
	if err != nil {
		return errResp[porting.Board](s.logger, "porting", err)
	}
	s.emitEvent("porting:updated", saved)
	return okResp(saved)
}

// ===== G1 / G2: Drop Recommendations & Batch Multi-Folder Scheme Runner =====

type DropRecommendation struct {
	Path            string   `json:"path"`
	MatchedSchemes  []string `json:"matchedSchemes"`
	SuggestedPlugin string   `json:"suggestedPlugin,omitempty"`
	Reason          string   `json:"reason"`
}

func (s *Service) RecommendForDroppedPath(targetPath string) Response[DropRecommendation] {
	base := strings.ToLower(filepath.Base(targetPath))
	rec := DropRecommendation{
		Path:           targetPath,
		MatchedSchemes: []string{},
	}
	isSamsungOdin := strings.HasSuffix(base, ".tar.md5") ||
		((strings.HasSuffix(base, ".tar") || strings.HasSuffix(base, ".md5")) &&
			(strings.HasPrefix(base, "ap_") || strings.HasPrefix(base, "bl_") ||
				strings.HasPrefix(base, "cp_") || strings.HasPrefix(base, "csc_") || strings.HasPrefix(base, "home_csc_")))

	switch {
	case isSamsungOdin:
		rec.SuggestedPlugin = "samsung-odin"
		rec.Reason = "识别为三星 Odin 固件包，推荐使用「厂商插件 → 三星 Odin」体检并自动解压 LZ4。"
	case strings.HasSuffix(base, ".app") || base == "update.app":
		rec.SuggestedPlugin = "huawei-updateapp"
		rec.Reason = "识别为华为 UPDATE.APP，推荐使用「厂商插件 → 华为 UPDATE.APP」只读提取分区。"
	case strings.HasSuffix(base, ".ofp") || strings.HasSuffix(base, ".ops") || strings.HasSuffix(base, ".ozip"):
		rec.SuggestedPlugin = "oppo-ofp"
		rec.Reason = "识别为 OPPO / 一加 / 真我加密包，推荐使用「厂商插件 → OPPO OFP/OPS/OZIP」。"
	default:
		if s.schemeStore != nil {
			if entries, err := s.schemeStore.List(); err == nil {
				var feats []string
				if strings.HasSuffix(base, ".zip") {
					feats = append(feats, "payload_zip", "zip")
				} else if strings.HasSuffix(base, ".tgz") || strings.HasSuffix(base, ".tar.gz") {
					feats = append(feats, "fastboot_tgz", "tgz")
				} else if strings.HasSuffix(base, ".bin") {
					feats = append(feats, "payload_bin")
				}
				matchRes := scheme.MatchSchemes(entries, scheme.MatchInput{
					PackageFeatures: feats,
					Model:           base,
				})
				if matchRes.Selected != nil {
					rec.MatchedSchemes = append(rec.MatchedSchemes, matchRes.Selected.Name)
					rec.Reason = fmt.Sprintf("自动命中方案「%s」，可直接一键运行自动化管线。", matchRes.Selected.Name)
				}
			}
		}
		if rec.Reason == "" {
			rec.Reason = "可根据下方快捷动作进入解包、对比或移植看板。"
		}
	}
	return okResp(rec)
}

type SchemeBatchItemResult struct {
	InputPath string `json:"inputPath"`
	Status    string `json:"status"` // succeeded | failed
	Message   string `json:"message"`
	ElapsedMs int64  `json:"elapsedMs"`
}

type SchemeBatchReport struct {
	SchemeID   string                  `json:"schemeId"`
	Total      int                     `json:"total"`
	Succeeded  int                     `json:"succeeded"`
	Failed     int                     `json:"failed"`
	Items      []SchemeBatchItemResult `json:"items"`
	ReportPath string                  `json:"reportPath"`
}

func (s *Service) PickMultipleSchemeInputs() Response[[]string] {
	ctx := s.wailsCtx()
	if ctx == nil {
		return errResp[[]string](s.logger, "scheme", apperr.New(apperr.CodeInternalError, "桌面窗口尚未就绪。", ""))
	}
	files, err := wailsruntime.OpenMultipleFilesDialog(ctx, wailsruntime.OpenDialogOptions{
		Title: "批量选择多个要执行方案的固件包或镜像",
		Filters: []wailsruntime.FileFilter{
			{DisplayName: "固件包与镜像 (*.img;*.tgz;*.tar.gz;*.zip;*.bin)", Pattern: "*.img;*.tgz;*.tar.gz;*.zip;*.bin"},
			{DisplayName: "所有文件 (*.*)", Pattern: "*.*"},
		},
	})
	if err != nil {
		return errResp[[]string](s.logger, "scheme", err)
	}
	return okResp(files)
}

func (s *Service) RunSchemeBatchFolders(schemeID string, inputPaths []string, outputRoot string) Response[string] {
	return s.RunSchemeBatchFoldersConfirmed(schemeID, inputPaths, outputRoot, false, nil)
}

func (s *Service) RunSchemeBatchFoldersConfirmed(schemeID string, inputPaths []string, outputRoot string, confirmRunCommand bool, approvedCommandHashes []string) Response[string] {
	s.workspaceMu.RLock()
	defer s.workspaceMu.RUnlock()
	if s.schemeStore == nil {
		return errResp[string](s.logger, "scheme", apperr.New(apperr.CodeInternalError, "方案仓库未初始化。", ""))
	}
	if strings.TrimSpace(schemeID) == "" || len(inputPaths) == 0 {
		return errResp[string](s.logger, "scheme", apperr.New(apperr.CodeInvalidPath, "批量方案执行需要指定方案 ID 与至少 1 个固件输入。", ""))
	}
	// Pin the exact scheme YAML and verify REQ-08 command hashes ONCE upfront so mutating the scheme
	// on disk mid-batch can never inject unapproved run_command steps.
	pinnedEntry, gErr := s.schemeStore.Get(schemeID)
	if gErr != nil {
		return errResp[string](s.logger, "scheme", gErr)
	}
	if runCmds := collectStructuredRunCommands(pinnedEntry.Document.Pipeline, pinnedEntry.Source); len(runCmds) > 0 {
		if !confirmRunCommand {
			previews := make([]string, 0, len(runCmds))
			for _, ci := range runCmds {
				previews = append(previews, ci.ExpandedExample)
			}
			return errResp[string](s.logger, "scheme", apperr.New(
				apperr.CodeBlocked,
				fmt.Sprintf("批量方案包含 %d 条外部命令（run_command）：%s。请先确认命令后再执行。", len(runCmds), strings.Join(previews, " ; ")),
				schemeID,
			))
		}
		if vErr := verifyApprovedCommandHashes(runCmds, approvedCommandHashes); vErr != nil {
			return errResp[string](s.logger, "scheme", vErr)
		}
	}
	pinnedRawYAML := pinnedEntry.RawYAML
	pinnedDoc := pinnedEntry.Document
	hashesCopy := append([]string(nil), approvedCommandHashes...)
	if strings.TrimSpace(outputRoot) == "" {
		outputRoot = s.settingsMgr.Get().Paths.ProjectsDir
	}
	normInputs := make([]string, len(inputPaths))
	for i, p := range inputPaths {
		normInputs[i] = projectLockKey(p)
	}
	batchKey := strings.TrimSpace(schemeID) + "\x00" + projectLockKey(outputRoot) + "\x00" + strings.Join(normInputs, "\x00")

	s.batchRunMu.Lock()
	if s.activeSchemeBatches == nil {
		s.activeSchemeBatches = make(map[string]string)
	}
	if _, busy := s.activeSchemeBatches[batchKey]; busy {
		s.batchRunMu.Unlock()
		return errResp[string](s.logger, "scheme", apperr.New(apperr.CodeBlocked, "相同的批量方案任务正在执行中，请等待完成后再提交。", schemeID))
	}
	s.activeSchemeBatches[batchKey] = ""
	s.batchRunMu.Unlock()

	releaseBatch := func(tid string) {
		s.batchRunMu.Lock()
		if cur, ok := s.activeSchemeBatches[batchKey]; ok && (tid == "" || cur == tid || cur == "") {
			delete(s.activeSchemeBatches, batchKey)
		}
		s.batchRunMu.Unlock()
	}

	inputsCopy := append([]string(nil), inputPaths...)
	id, err := s.queue.SubmitWithHooks("scheme_batch", fmt.Sprintf("批量方案执行（%d 份固件）", len(inputsCopy)), func(ctx context.Context, rep taskqueue.Reporter) (any, error) {
		batch := SchemeBatchReport{
			SchemeID: schemeID,
			Total:    len(inputsCopy),
			Items:    make([]SchemeBatchItemResult, 0, len(inputsCopy)),
		}
		for i, inp := range inputsCopy {
			if err := ctx.Err(); err != nil {
				return nil, err
			}
			t0 := time.Now()
			basePct := float64(i) / float64(len(inputsCopy)) * 95
			nextPct := float64(i+1) / float64(len(inputsCopy)) * 95
			rep.Report(basePct, fmt.Sprintf("正在批量执行 (%d/%d)：%s", i+1, len(inputsCopy), filepath.Base(inp)))

			// Execute each child scheme pipeline INLINE using the pinned YAML & approved hashes.
			s.workspaceMu.RLock()
			prep, prepErr := s.prepareSchemePipelineLocked(SchemeRunRequest{
				SchemeID:              schemeID,
				RawYAML:               pinnedRawYAML,
				PackagePath:           inp,
				OutputRoot:            outputRoot,
				ConfirmRunCommand:     confirmRunCommand,
				ApprovedCommandHashes: hashesCopy,
			}, "")
			s.workspaceMu.RUnlock()

			dry := scheme.DryRun(pinnedDoc, scheme.DryRunInput{
				PackagePath: inp,
				OutputDir:   outputRoot,
			})
			if !dry.Valid {
				batch.Failed++
				msg := "方案预检未通过"
				if len(dry.Warnings) > 0 {
					msg = strings.Join(dry.Warnings, "; ")
				}
				batch.Items = append(batch.Items, SchemeBatchItemResult{InputPath: inp, Status: "failed", Message: msg, ElapsedMs: time.Since(t0).Milliseconds()})
				continue
			}
			if prepErr != nil {
				batch.Failed++
				batch.Items = append(batch.Items, SchemeBatchItemResult{
					InputPath: inp,
					Status:    "failed",
					Message:   apperr.ToPublic(prepErr).UserMessage,
					ElapsedMs: time.Since(t0).Milliseconds(),
				})
				continue
			}

			subRep := scaledTaskReporter{parent: rep, minPct: basePct, maxPct: nextPct}
			exp, runErr := s.executeSchemePipelineInline(ctx, subRep, prep, "", 0)
			if runErr != nil {
				if ctx.Err() != nil {
					return nil, ctx.Err()
				}
				batch.Failed++
				batch.Items = append(batch.Items, SchemeBatchItemResult{
					InputPath: inp,
					Status:    "failed",
					Message:   apperr.ToPublic(runErr).UserMessage,
					ElapsedMs: time.Since(t0).Milliseconds(),
				})
				continue
			}
			batch.Succeeded++
			batch.Items = append(batch.Items, SchemeBatchItemResult{
				InputPath: inp,
				Status:    "succeeded",
				Message:   fmt.Sprintf("执行通过（%d 步）", exp.RunReport.SucceededCount),
				ElapsedMs: time.Since(t0).Milliseconds(),
			})
		}

		repDir := filepath.Join(outputRoot, "scheme-batch-reports")
		if err := os.MkdirAll(repDir, 0o755); err != nil {
			return nil, apperr.Wrap(apperr.CodeStateSaveFailed, "无法创建批量方案报告目录。", repDir, err)
		}
		repFile, repPath, cErr := createUniqueFile(repDir, fmt.Sprintf("batch-%s", time.Now().Format("20060102-150405")), ".md")
		if cErr != nil {
			return nil, apperr.Wrap(apperr.CodeStateSaveFailed, "无法创建批量方案对照报告文件。", repDir, cErr)
		}
		var sb strings.Builder
		fmt.Fprintf(&sb, "# OmniForge 批量方案执行对照表\n\n- 方案 ID：`%s`\n- 总计：%d · 成功：%d · 失败：%d\n\n| 输入 | 状态 | 耗时 | 结果 |\n| --- | --- | --- | --- |\n",
			schemeID, batch.Total, batch.Succeeded, batch.Failed)
		for _, it := range batch.Items {
			fmt.Fprintf(&sb, "| `%s` | %s | %d ms | %s |\n", filepath.Base(it.InputPath), it.Status, it.ElapsedMs, it.Message)
		}
		_, wErr := repFile.WriteString(sb.String())
		clErr := repFile.Close()
		if wErr != nil || clErr != nil {
			_ = os.Remove(repPath)
			if wErr != nil {
				return nil, apperr.Wrap(apperr.CodeStateSaveFailed, "写入批量方案对照报告失败。", repPath, wErr)
			}
			return nil, apperr.Wrap(apperr.CodeStateSaveFailed, "关闭批量方案对照报告失败。", repPath, clErr)
		}
		batch.ReportPath = repPath
		rep.Report(100, "批量方案对照表已生成")
		return batch, nil
	}, taskqueue.SubmitHooks{
		OnBeforeEnqueue: func(tid string) {
			s.batchRunMu.Lock()
			s.activeSchemeBatches[batchKey] = tid
			s.batchRunMu.Unlock()
		},
		OnDone: func(tid string, _ taskqueue.Status) {
			releaseBatch(tid)
		},
	})
	if err != nil {
		releaseBatch("")
		return errResp[string](s.logger, "scheme", err)
	}
	return okResp(id)
}

// ===== H3 / H4: Archive Intermediate WorkTrees & Recent Files History =====

type WorkspaceArchiveResult struct {
	ArchivedCount int    `json:"archivedCount"`
	FreedBytes    int64  `json:"freedBytes"`
	Summary       string `json:"summary"`
}

func (s *Service) ArchiveWorkspaceWorkTrees(targetPaths []string) Response[WorkspaceArchiveResult] {
	if len(targetPaths) == 0 {
		return errResp[WorkspaceArchiveResult](s.logger, "workspace", apperr.New(apperr.CodeInvalidPath, "请先选择要归档瘦身的工程工作树目录。", ""))
	}
	s.workspaceMu.Lock()
	defer s.workspaceMu.Unlock()

	for _, task := range s.queue.List() {
		if task.Status == taskqueue.StatusQueued || task.Status == taskqueue.StatusRunning {
			return errResp[WorkspaceArchiveResult](s.logger, "workspace",
				apperr.New(apperr.CodeStateSaveFailed, "请等待后台任务完成或取消后再执行归档瘦身。", task.ID))
		}
	}

	owned, err := s.ownedWorkspaceItemsLocked()
	if err != nil {
		return errResp[WorkspaceArchiveResult](s.logger, "workspace", err)
	}

	var freed int64
	archived := 0
	for _, raw := range targetPaths {
		canonical, cErr := canonicalDir(raw)
		if cErr != nil {
			continue
		}
		// Strictly validate against OmniForge's registered owned workspace items (prevents path-prefix bypass!)
		if _, ok := owned[pathIdentity(canonical)]; !ok {
			continue
		}
		var workDirs []string
		workDirs = append(workDirs, filepath.Join(canonical, "work"))
		// Clean nested smart-unpack partition worktrees (<project>/03-已解包分区/*/work and legacy <project>/partitions/*/work).
		for _, subName := range []string{wsDirPartitions, "partitions"} {
			subParent := filepath.Join(canonical, subName)
			if pst, pErr := os.Lstat(subParent); pErr == nil && pst.IsDir() && pst.Mode()&os.ModeSymlink == 0 {
				if entries, rErr := os.ReadDir(subParent); rErr == nil {
					for _, e := range entries {
						if e.IsDir() {
							workDirs = append(workDirs, filepath.Join(subParent, e.Name(), "work"))
						}
					}
				}
			}
		}
		itemArchived := false
		for _, workSub := range workDirs {
			// Verify via Lstat that target is a real directory, NEVER a symlink or junction!
			st, lErr := os.Lstat(workSub)
			if lErr != nil || !st.IsDir() || st.Mode()&os.ModeSymlink != 0 {
				continue
			}
			sz := dirSizeBytesSimple(workSub)
			if rmErr := os.RemoveAll(workSub); rmErr == nil {
				freed += sz
				itemArchived = true
			}
		}
		if itemArchived {
			archived++
			invalidateWorkspaceStorageCache(canonical)
		}
	}
	res := WorkspaceArchiveResult{
		ArchivedCount: archived,
		FreedBytes:    freed,
		Summary:       fmt.Sprintf("已归档 %d 个工程（清理中间解包工作树，释放 %s；上下文与成品已保留）", archived, sysinfo.FormatBytesHuman(uint64(max(int64(0), freed)))),
	}
	s.logger.Info("workspace", res.Summary, "")
	return okResp(res)
}

func dirSizeBytesSimple(root string) int64 {
	var total int64
	_ = filepath.WalkDir(root, func(_ string, d os.DirEntry, err error) error {
		if err != nil || d.IsDir() || d.Type()&os.ModeSymlink != 0 {
			return nil
		}
		if info, iErr := d.Info(); iErr == nil {
			total += info.Size()
		}
		return nil
	})
	return total
}

type RecentFileItem struct {
	Kind     string `json:"kind"` // archive | image | directory
	Path     string `json:"path"`
	Name     string `json:"name"`
	LastUsed string `json:"lastUsed"`
}

const recentFilesRelPath = "recent_files.json"

func (s *Service) ListRecentFiles() Response[[]RecentFileItem] {
	s.workspaceMu.RLock()
	defer s.workspaceMu.RUnlock()
	s.recentFilesMu.Lock()
	defer s.recentFilesMu.Unlock()
	var list []RecentFileItem
	if err := s.readDataJSONNoLock(recentFilesRelPath, &list); err != nil && !errors.Is(err, os.ErrNotExist) {
		return errResp[[]RecentFileItem](s.logger, "workspace", apperr.Wrap(apperr.CodeCorruptedInput, "最近文件历史已损坏，已保留原文件未覆盖，请检查 recent_files.json。", recentFilesRelPath, err))
	}
	if list == nil {
		list = []RecentFileItem{}
	}
	return okResp(list)
}

func (s *Service) RecordRecentFile(kind, filePath string) Response[[]RecentFileItem] {
	filePath = strings.TrimSpace(filePath)
	if filePath == "" {
		return s.ListRecentFiles()
	}
	s.workspaceMu.RLock()
	defer s.workspaceMu.RUnlock()
	s.recentFilesMu.Lock()
	defer s.recentFilesMu.Unlock()
	var list []RecentFileItem
	if err := s.readDataJSONNoLock(recentFilesRelPath, &list); err != nil && !errors.Is(err, os.ErrNotExist) {
		return errResp[[]RecentFileItem](s.logger, "workspace", apperr.Wrap(apperr.CodeCorruptedInput, "最近文件历史已损坏，已停止写入以免覆盖原文件，请检查 recent_files.json。", recentFilesRelPath, err))
	}
	next := []RecentFileItem{{
		Kind:     firstNonEmptyStr(kind, "file"),
		Path:     filePath,
		Name:     filepath.Base(filePath),
		LastUsed: time.Now().Format("2006-01-02 15:04"),
	}}
	for _, it := range list {
		if !strings.EqualFold(it.Path, filePath) {
			next = append(next, it)
		}
		if len(next) >= 8 {
			break
		}
	}
	if err := s.writeDataJSONNoLock(recentFilesRelPath, next); err != nil {
		return errResp[[]RecentFileItem](s.logger, "workspace", apperr.Wrap(apperr.CodeStateSaveFailed, "记录最近文件历史失败。", recentFilesRelPath, err))
	}
	return okResp(next)
}
