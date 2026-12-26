package app

import (
	"encoding/json"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	wailsruntime "github.com/wailsapp/wails/v2/pkg/runtime"

	"omniforge/internal/core/apperr"
	"omniforge/internal/core/applog"
)

// GetProjectAuditEntries aggregates per-project operation audit records (prop revision history,
// fastboot/AVB/recipe/scheme/root/payload/semantic reports, and task checkpoints) into unified
// applog.Entry items (Source: "audit") so the Projects zone strictly reuses ReusableLogViewer
// per Spec Section 7 ("设备日志、程序运行日志、工程操作留痕共用同一个日志查看器组件").
func (s *Service) GetProjectAuditEntries() Response[[]applog.Entry] {
	type rawRecord struct {
		sortKey string
		entry   applog.Entry
	}
	var records []rawRecord

	addRecord := func(ts time.Time, level applog.Level, tag, code, msg, detail string) {
		records = append(records, rawRecord{
			sortKey: ts.UTC().Format(time.RFC3339Nano),
			entry: applog.Entry{
				Timestamp: ts.Format("2006-01-02 15:04:05"),
				Level:     level,
				Tag:       tag,
				ErrorCode: code,
				Message:   msg,
				Detail:    detail,
				Source:    "audit",
			},
		})
	}

	// 1. Scan persisted checkpoints
	if s.checkpoints != nil {
		if cps, err := s.checkpoints.List(); err == nil {
			for _, cp := range cps {
				ts, _ := time.Parse(time.RFC3339, cp.UpdatedAt)
				if ts.IsZero() {
					ts = time.Now()
				}
				lvl := applog.LevelInfo
				if cp.Status == "interrupted" {
					lvl = applog.LevelWarn
				} else if cp.Status == "failed" {
					lvl = applog.LevelError
				}
				addRecord(
					ts,
					lvl,
					"checkpoint",
					"",
					fmt.Sprintf("检查点 [%s] %s · 状态=%s (%d/%d 步, 续做 %d 次)", cp.Kind, cp.Title, cp.Status, cp.CompletedCnt, cp.TotalCnt, cp.ResumedTimes),
					fmt.Sprintf("id=%s input=%s out=%s err=%s", cp.ID, cp.InputPath, cp.OutputDir, cp.LastError),
				)
			}
		}
	}

	// 2. Scan managed report directories across all OmniForge engineering workflows
	reportDirs := []struct {
		dir string
		tag string
	}{
		{"fastboot-reports", "fastboot"},
		{"avb-signing-reports", "avb"},
		{comparisonReports, "compare"},
		{debloatReportsDir, "debloat"},
		{recipeReportsDir, "recipe"},
		{pluginReportsDir, "plugin"},
		{schemeReportsDir, "scheme"},
		{rootInjectReportsDir, "root"},
		{semanticReportsDir, "semantic"},
		{payloadReportsDir, "payload"},
	}

	for _, rd := range reportDirs {
		fullRoot := filepath.Join(s.dataRoot, rd.dir)
		_ = filepath.WalkDir(fullRoot, func(path string, d fs.DirEntry, err error) error {
			if err != nil || d.IsDir() {
				return nil
			}
			if !strings.HasSuffix(strings.ToLower(d.Name()), ".json") {
				return nil
			}
			info, iErr := d.Info()
			if iErr != nil {
				return nil
			}
			detail := path
			summary := fmt.Sprintf("工程操作报告：%s / %s", filepath.Base(filepath.Dir(path)), d.Name())
			if info.Size() <= 256<<10 {
				if raw, rErr := os.ReadFile(path); rErr == nil {
					var obj map[string]any
					if json.Unmarshal(raw, &obj) == nil {
						if sMsg := extractAuditHeadline(obj); sMsg != "" {
							summary = fmt.Sprintf("[%s] %s", filepath.Base(filepath.Dir(path)), sMsg)
						}
					}
				}
			}
			addRecord(info.ModTime(), applog.LevelInfo, rd.tag, "", summary, detail)
			return nil
		})
	}

	// 3. Scan partition project-state histories (Prop edits / unpack audit trail)
	stateRoot := s.projectStateRoot()
	if dirs, err := os.ReadDir(stateRoot); err == nil {
		for _, d := range dirs {
			if !d.IsDir() {
				continue
			}
			recPath := filepath.Join(stateRoot, d.Name(), partitionProjectFile)
			if raw, rErr := os.ReadFile(recPath); rErr == nil {
				var rec partitionProjectRecord
				if json.Unmarshal(raw, &rec) == nil {
					if fi, sErr := os.Stat(recPath); sErr == nil && rec.WorkTree != "" {
						addRecord(fi.ModTime(), applog.LevelInfo, "partition", "", fmt.Sprintf("分区工程工作树：%s (%s)", filepath.Base(rec.WorkTree), filepath.Base(filepath.Dir(rec.WorkTree))), rec.WorkTree)
					}
				}
			}
		}
	}

	sort.Slice(records, func(i, j int) bool {
		return records[i].sortKey < records[j].sortKey
	})
	entries := make([]applog.Entry, 0, len(records))
	for i, r := range records {
		e := r.entry
		e.ID = uint64(i + 1)
		entries = append(entries, e)
	}
	return okResp(entries)
}

func extractAuditHeadline(obj map[string]any) string {
	for _, key := range []string{"schemeName", "recipeName", "modeDescription", "pluginName", "outputPath", "targetPath", "workTree", "inputPath"} {
		if v, ok := obj[key].(string); ok && strings.TrimSpace(v) != "" {
			return fmt.Sprintf("%s=%s", key, strings.TrimSpace(v))
		}
	}
	return ""
}

// ExportProjectAuditDialog exports all unified project operation audit records as a human-readable log file.
func (s *Service) ExportProjectAuditDialog() Response[string] {
	return s.ExportProjectAuditFilteredDialog(applog.Filter{MinLevel: applog.LevelDebug})
}

// ExportProjectAuditFilteredDialog exports project operation audit records matching the active LogViewer filter.
func (s *Service) ExportProjectAuditFilteredDialog(filter applog.Filter) Response[string] {
	ctx := s.wailsCtx()
	if ctx == nil {
		return errResp[string](s.logger, "audit", apperr.New(apperr.CodeInternalError, "桌面窗口尚未就绪。", "nil wailsCtx"))
	}
	// Pre-check before opening Save dialog so empty workspaces never produce 0-byte "success" exports.
	probeRes := s.GetProjectAuditEntries()
	if !probeRes.OK {
		return errResp[string](s.logger, "audit", apperr.New(apperr.CodeLogPersistFailed, "采集工程操作留痕失败。", ""))
	}
	exportFilter := filter
	exportFilter.Limit = 0
	if filtered, fErr := applog.FilterEntries(probeRes.Data, exportFilter); fErr != nil {
		return errResp[string](s.logger, "audit", fErr)
	} else if len(filtered) == 0 {
		return errResp[string](s.logger, "audit", apperr.New(apperr.CodeFileNotFound, "当前没有可导出的工程操作留痕记录。", ""))
	}
	dst, err := wailsruntime.SaveFileDialog(ctx, wailsruntime.SaveDialogOptions{
		Title:           "导出工程操作留痕记录",
		DefaultFilename: fmt.Sprintf("omniforge-project-audit-%s.log", time.Now().Format("20060102-150405")),
		Filters:         []wailsruntime.FileFilter{{DisplayName: "日志文件 (*.log)", Pattern: "*.log"}},
	})
	if err != nil {
		return errResp[string](s.logger, "audit", apperr.Wrap(apperr.CodeInvalidPath, "打开留痕导出框失败。", "", err))
	}
	if strings.TrimSpace(dst) == "" {
		return okResp("")
	}
	return s.ExportProjectAuditToFile(dst, filter)
}

// ExportProjectAuditToFile writes project operation audit entries matching filter to dst.
func (s *Service) ExportProjectAuditToFile(dst string, filter applog.Filter) Response[string] {
	trimmedDst := strings.TrimSpace(dst)
	if trimmedDst == "" {
		return errResp[string](s.logger, "audit", apperr.New(apperr.CodeInvalidPath, "导出目标文件路径不能为空。", ""))
	}
	res := s.GetProjectAuditEntries()
	if !res.OK {
		return errResp[string](s.logger, "audit", apperr.New(apperr.CodeLogPersistFailed, "采集工程操作留痕失败。", ""))
	}
	exportFilter := filter
	exportFilter.Limit = 0
	filtered, fErr := applog.FilterEntries(res.Data, exportFilter)
	if fErr != nil {
		return errResp[string](s.logger, "audit", fErr)
	}
	if len(filtered) == 0 {
		return errResp[string](s.logger, "audit", apperr.New(apperr.CodeFileNotFound, "当前没有可导出的工程操作留痕记录。", ""))
	}
	var b strings.Builder
	for _, e := range filtered {
		b.WriteString(e.FormatLine())
		b.WriteByte('\n')
	}
	cleanDst := filepath.Clean(trimmedDst)
	if err := os.MkdirAll(filepath.Dir(cleanDst), 0o755); err != nil {
		return errResp[string](s.logger, "audit", apperr.Wrap(apperr.CodeLogPersistFailed, "创建留痕导出目录失败。", cleanDst, err))
	}
	if err := os.WriteFile(cleanDst, []byte(b.String()), 0o644); err != nil {
		return errResp[string](s.logger, "audit", apperr.Wrap(apperr.CodeLogPersistFailed, "导出工程操作留痕失败。", cleanDst, err))
	}
	return okResp(cleanDst)
}
