package settings

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"omniforge/internal/core/apperr"
	"omniforge/internal/core/sysinfo"
)

// RecoveryNotice reports automatic self-healing or path-relocation actions taken at startup.
type RecoveryNotice struct {
	RecoveredFromCorrupt bool
	BackupPath           string
	RelocatedFields      []string
	Message              string
}

// LoadOrRecover loads settings.yaml with automatic self-healing:
//  1. If settings.yaml is corrupted (invalid YAML, bad values, or incompatible schema),
//     it backs up the broken file to settings.yaml.bak-<timestamp> and initializes defaults
//     so OmniForge always starts cleanly.
//  2. If ProjectsDir / LogDir / ToolsWorkDir point inside a moved OmniForge_Data directory
//     that no longer exists on disk, it automatically relocates them to baseDataDir.
func LoadOrRecover(configPath, baseDataDir string) (*Manager, *RecoveryNotice, error) {
	mgr, err := LoadOrCreate(configPath, baseDataDir)
	if err != nil {
		ae := apperr.AsError(err)
		if ae.Code == apperr.CodeConfigParseFailed || ae.Code == apperr.CodeSchemaIncompatible {
			bakPath, bakErr := backupCorruptSettingsFile(configPath)
			if bakErr != nil {
				return nil, nil, err
			}
			freshMgr, freshErr := LoadOrCreate(configPath, baseDataDir)
			if freshErr != nil {
				return nil, nil, freshErr
			}
			return freshMgr, &RecoveryNotice{
				RecoveredFromCorrupt: true,
				BackupPath:           bakPath,
				Message:              fmt.Sprintf("设置文件损坏，已备份为 %s 并恢复默认设置。", filepath.Base(bakPath)),
			}, nil
		}
		return nil, nil, err
	}

	cur := mgr.Get()
	relocated := RelocateMovedDataPaths(&cur, baseDataDir, true)
	if len(relocated) > 0 {
		if _, updErr := mgr.Update(cur); updErr == nil {
			return mgr, &RecoveryNotice{
				RelocatedFields: relocated,
				Message:         fmt.Sprintf("检测到程序数据目录已移动，已自动将 %s 重定位到当前 OmniForge_Data 目录。", strings.Join(relocated, "、")),
			}, nil
		}
	}
	return mgr, nil, nil
}

func backupCorruptSettingsFile(configPath string) (string, error) {
	ts := time.Now().Format("20060102-150405")
	bakPath := fmt.Sprintf("%s.bak-%s", configPath, ts)
	for i := 2; ; i++ {
		if _, err := os.Stat(bakPath); os.IsNotExist(err) {
			break
		}
		bakPath = fmt.Sprintf("%s.bak-%s-%d", configPath, ts, i)
	}
	if err := os.Rename(configPath, bakPath); err != nil {
		// Fallback copy + remove if rename fails
		raw, readErr := os.ReadFile(configPath)
		if readErr != nil {
			return "", err
		}
		if writeErr := os.WriteFile(bakPath, raw, 0o644); writeErr != nil {
			return "", writeErr
		}
		_ = os.Remove(configPath)
	}
	return bakPath, nil
}

// RelocateMovedDataPaths rewrites ProjectsDir, LogDir, and ToolsWorkDir when they point
// inside a previous OmniForge_Data directory that differs from currentBaseDataDir.
// Paths explicitly configured outside OmniForge_Data (e.g. D:\MyROMs) are NEVER modified.
// When onlyIfMissing is true, existing paths on disk are left untouched.
func RelocateMovedDataPaths(s *GlobalSettings, currentBaseDataDir string, onlyIfMissing bool) []string {
	if s == nil {
		return nil
	}
	curBase := sysinfo.ExpandLongPath(filepath.Clean(strings.TrimSpace(currentBaseDataDir)))
	if curBase == "" {
		return nil
	}

	var relocated []string
	tryRelocate := func(fieldPtr *string, label string) {
		if fieldPtr == nil {
			return
		}
		orig := strings.TrimSpace(*fieldPtr)
		if orig == "" {
			return
		}
		if onlyIfMissing {
			if _, err := os.Stat(orig); err == nil {
				return
			}
		}
		rewritten, ok := relocateIfInsideOtherDataDir(orig, curBase)
		if ok && !strings.EqualFold(filepath.Clean(rewritten), filepath.Clean(orig)) {
			*fieldPtr = rewritten
			relocated = append(relocated, label)
		}
	}

	tryRelocate(&s.Paths.ProjectsDir, "工程目录")
	tryRelocate(&s.Logging.LogDir, "日志目录")
	tryRelocate(&s.Paths.ToolsWorkDir, "工具目录")
	tryRelocate(&s.Paths.MagiskbootPath, "magiskboot 路径")
	tryRelocate(&s.Paths.Aapt2Path, "aapt2 路径")
	tryRelocate(&s.Paths.ApksignerPath, "apksigner 路径")
	tryRelocate(&s.Paths.ZipalignPath, "zipalign 路径")
	tryRelocate(&s.Paths.SecilcPath, "secilc 路径")
	return relocated
}

// RelocatePathInsideDataDir rewrites rawPath onto currentBaseDataDir ONLY when rawPath
// was anchored inside another OmniForge_Data directory. Paths outside OmniForge_Data are never touched.
func RelocatePathInsideDataDir(rawPath, currentBaseDataDir string) (string, bool) {
	return relocateIfInsideOtherDataDir(rawPath, currentBaseDataDir)
}

func relocateIfInsideOtherDataDir(rawPath, currentBaseDataDir string) (string, bool) {
	norm := strings.ReplaceAll(strings.TrimSpace(rawPath), "\\", "/")
	parts := strings.Split(norm, "/")
	dataIdx := -1
	for i := len(parts) - 1; i >= 0; i-- {
		if strings.EqualFold(parts[i], "OmniForge_Data") {
			dataIdx = i
			break
		}
	}
	if dataIdx < 0 {
		// Explicit path outside OmniForge_Data: never touch!
		return rawPath, false
	}

	oldDataRoot := strings.Join(parts[:dataIdx+1], "/")
	oldDataRootClean := sysinfo.ExpandLongPath(filepath.Clean(filepath.FromSlash(oldDataRoot)))
	curBaseClean := sysinfo.ExpandLongPath(filepath.Clean(currentBaseDataDir))
	if strings.EqualFold(oldDataRootClean, curBaseClean) {
		return rawPath, false
	}

	tailParts := make([]string, 0, len(parts)-dataIdx-1)
	for _, seg := range parts[dataIdx+1:] {
		if seg == "" || seg == "." {
			continue
		}
		if seg == ".." {
			return rawPath, false
		}
		tailParts = append(tailParts, seg)
	}
	if len(tailParts) == 0 {
		return curBaseClean, true
	}
	elems := append([]string{curBaseClean}, tailParts...)
	return filepath.Join(elems...), true
}
