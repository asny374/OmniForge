package app

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"omniforge/internal/core/apperr"
	"omniforge/internal/core/romdiff"
	"omniforge/internal/core/taskqueue"
)

const comparisonReports = "comparison-reports"

type comparisonResult struct {
	romdiff.Summary
	ReportDir string           `json:"reportDir"`
	Changes   []romdiff.Change `json:"changes"`
}

func (s *Service) CompareFirmware(mode, left, right string) Response[string] {
	s.workspaceMu.RLock()
	defer s.workspaceMu.RUnlock()
	if (mode != "archive" && mode != "directory") || strings.TrimSpace(left) == "" || strings.TrimSpace(right) == "" {
		return errResp[string](s.logger, "compare", apperr.New(apperr.CodeInvalidPath, "请选择基准和对照。", mode))
	}
	id, err := s.queue.Submit("firmware_compare", "双包对比 · "+filepath.Base(left)+" → "+filepath.Base(right), func(ctx context.Context, rep taskqueue.Reporter) (any, error) {
		report, err := romdiff.Compare(ctx, mode, left, right, s.dataRoot, rep.Report)
		if err != nil {
			return nil, err
		}
		rep.Report(96, "正在保存 JSON 和 Markdown 对比报告")
		dir, err := saveComparison(ctx, s.dataRoot, report)
		if err != nil {
			if ctx.Err() != nil {
				return nil, ctx.Err()
			}
			return nil, apperr.Wrap(apperr.CodeStateSaveFailed, "对比报告保存失败，请检查程序数据目录。", s.dataRoot, err)
		}
		count := min(100, report.Added+report.Modified+report.Removed)
		return comparisonResult{Summary: report.Summary, ReportDir: dir, Changes: slices.Clone(report.Entries[:count])}, nil
	})
	if err != nil {
		return errResp[string](s.logger, "compare", err)
	}
	return okResp(id)
}

func saveComparison(ctx context.Context, dataRoot string, report romdiff.Report) (string, error) {
	base := filepath.Join(dataRoot, comparisonReports)
	if err := os.MkdirAll(base, 0700); err != nil {
		return "", err
	}
	dir, err := os.MkdirTemp(base, "对比-")
	if err != nil {
		return "", err
	}
	complete := false
	defer func() {
		if !complete {
			_ = os.Remove(filepath.Join(dir, "compare.json"))
			_ = os.Remove(filepath.Join(dir, "compare.md"))
			_ = os.Remove(dir)
		}
	}()
	jsonFile, err := os.OpenFile(filepath.Join(dir, "compare.json"), os.O_WRONLY|os.O_EXCL|os.O_CREATE, 0600)
	if err != nil {
		return "", err
	}
	markdown, err := os.OpenFile(filepath.Join(dir, "compare.md"), os.O_WRONLY|os.O_EXCL|os.O_CREATE, 0600)
	if err != nil {
		jsonFile.Close()
		return "", err
	}
	writeErr := report.WriteReports(ctx, jsonFile, markdown)
	jsonErr := jsonFile.Close()
	mdErr := markdown.Close()
	for _, err := range []error{writeErr, jsonErr, mdErr, ctx.Err()} {
		if err != nil {
			return "", err
		}
	}
	complete = true
	return dir, nil
}
