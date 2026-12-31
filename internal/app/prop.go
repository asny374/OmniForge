package app

import (
	"encoding/json"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"

	wailsruntime "github.com/wailsapp/wails/v2/pkg/runtime"

	"omniforge/internal/core/apperr"
	"omniforge/internal/core/propedit"
)

// ListPropFiles discovers all *.prop and prop.default files inside an unpacked partition worktree.
func (s *Service) ListPropFiles(workTree string) Response[[]string] {
	s.workspaceMu.RLock()
	defer s.workspaceMu.RUnlock()
	project, err := s.resolvePartitionProject(workTree)
	if err != nil {
		return errResp[[]string](s.logger, "prop", err)
	}
	var found []string
	_ = filepath.WalkDir(project.WorkTree, func(p string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil || d.IsDir() {
			return nil
		}
		if !d.Type().IsRegular() {
			return nil
		}
		name := strings.ToLower(d.Name())
		if !strings.HasSuffix(name, ".prop") && name != "prop.default" {
			return nil
		}
		if rel, rErr := filepath.Rel(project.WorkTree, p); rErr == nil {
			found = append(found, filepath.ToSlash(rel))
		}
		return nil
	})
	priority := func(rel string) int {
		low := strings.ToLower(rel)
		switch low {
		case "build.prop", "system/build.prop":
			return 0
		case "etc/build.prop", "system/etc/build.prop":
			return 1
		case "prop.default", "etc/prop.default", "default.prop":
			return 2
		default:
			if strings.HasSuffix(low, "/build.prop") {
				return 3
			}
			return 10
		}
	}
	sort.Slice(found, func(i, j int) bool {
		pi, pj := priority(found[i]), priority(found[j])
		if pi != pj {
			return pi < pj
		}
		return found[i] < found[j]
	})
	return okResp(found)
}

func (s *Service) PickPropFile(workTree string) Response[string] {
	ctx := s.wailsCtx()
	if ctx == nil {
		return errResp[string](s.logger, "gui", apperr.New(apperr.CodeInternalError, "桌面窗口上下文尚未就绪。", ""))
	}
	file, err := wailsruntime.OpenFileDialog(ctx, wailsruntime.OpenDialogOptions{
		Title: "选择解包目录中的属性文件", DefaultDirectory: workTree,
		Filters: []wailsruntime.FileFilter{{DisplayName: "Android 属性文件", Pattern: "*.prop;prop.default"}},
	})
	if err != nil {
		return errResp[string](s.logger, "prop", apperr.Wrap(apperr.CodeInvalidPath, "无法选择属性文件。", workTree, err))
	}
	return okResp(file)
}

func (s *Service) ReadProp(workTree, filePath string) Response[propedit.Snapshot] {
	return s.withPropFile(workTree, filePath, (*propedit.File).Snapshot)
}

func (s *Service) EditProp(workTree, filePath, expected string, edit propedit.Edit) Response[propedit.Snapshot] {
	return s.withPropFile(workTree, filePath, func(file *propedit.File) (propedit.Snapshot, error) {
		result, err := file.Apply(expected, edit)
		if err == nil && result.SHA256 != expected {
			s.logger.Info("prop", "已保存工程属性修改", fmt.Sprintf("path=%s revision=%d", filePath, result.History[len(result.History)-1].ID))
		}
		return result, err
	})
}

func (s *Service) RestoreProp(workTree, filePath, expected string, revision int) Response[propedit.Snapshot] {
	return s.withPropFile(workTree, filePath, func(file *propedit.File) (propedit.Snapshot, error) {
		result, err := file.Restore(expected, revision)
		if err == nil && result.SHA256 != expected {
			s.logger.Info("prop", "已恢复工程属性版本", fmt.Sprintf("path=%s restore=%d", filePath, revision))
		}
		return result, err
	})
}

func (s *Service) withPropFile(workTree, filePath string, action func(*propedit.File) (propedit.Snapshot, error)) Response[propedit.Snapshot] {
	s.workspaceMu.RLock()
	defer s.workspaceMu.RUnlock()
	project, err := s.resolvePartitionProject(workTree)
	if err != nil {
		return errResp[propedit.Snapshot](s.logger, "prop", err)
	}
	unlock, writeErr := s.lockProjectForWrite(project.WorkTree)
	if writeErr != nil {
		return errResp[propedit.Snapshot](s.logger, "project", writeErr)
	}
	defer unlock()
	if !filepath.IsAbs(filePath) {
		if !filepath.IsLocal(filePath) {
			return errResp[propedit.Snapshot](s.logger, "prop", apperr.New(apperr.CodeInvalidPath, "请选择工程内的属性文件。", filePath))
		}
		filePath = filepath.Join(project.WorkTree, filePath)
	} else if relative, err := filepath.Rel(workTree, filePath); err == nil && filepath.IsLocal(relative) {
		filePath = filepath.Join(project.WorkTree, relative)
	}
	file, err := propedit.Open(project.WorkTree, project.ContextDir, project.StateDir, filePath)
	if err != nil {
		return errResp[propedit.Snapshot](s.logger, "prop", err)
	}
	defer file.Close()
	snapshot, err := action(file)
	if err != nil {
		return errResp[propedit.Snapshot](s.logger, "prop", err)
	}
	return okResp(snapshot)
}

func (s *Service) ExportPropHistory(workTree, filePath string) Response[string] {
	snapshot := s.ReadProp(workTree, filePath)
	if !snapshot.OK {
		return Response[string]{Error: snapshot.Error}
	}
	ctx := s.wailsCtx()
	if ctx == nil {
		return errResp[string](s.logger, "gui", apperr.New(apperr.CodeInternalError, "桌面窗口上下文尚未就绪。", ""))
	}
	dest, err := wailsruntime.SaveFileDialog(ctx, wailsruntime.SaveDialogOptions{
		Title: "导出属性修改记录", DefaultFilename: filepath.Base(filePath) + "-history.json",
		Filters: []wailsruntime.FileFilter{{DisplayName: "JSON 修改记录", Pattern: "*.json"}},
	})
	if err != nil {
		return errResp[string](s.logger, "prop", apperr.Wrap(apperr.CodeInvalidPath, "无法选择导出位置。", "", err))
	}
	if dest == "" {
		return okResp("")
	}
	if err := writePropExport(dest, snapshot.Data); err != nil {
		return errResp[string](s.logger, "prop", apperr.Wrap(apperr.CodeStateSaveFailed, "无法导出修改记录，请选择可写的新文件名。", dest, err))
	}
	return okResp(dest)
}

func writePropExport(dest string, snapshot propedit.Snapshot) error {
	report := struct {
		Path    string              `json:"path"`
		History []propedit.Revision `json:"history"`
	}{filepath.Base(snapshot.Path), snapshot.History}
	out, err := os.OpenFile(dest, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0644)
	if err != nil {
		return err
	}
	encoder := json.NewEncoder(out)
	encoder.SetIndent("", "  ")
	err = encoder.Encode(report)
	closeErr := out.Close()
	if err != nil || closeErr != nil {
		_ = os.Remove(dest)
		if err != nil {
			return err
		}
	}
	return closeErr
}
