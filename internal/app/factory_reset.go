package app

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"omniforge/internal/core/apperr"
	"omniforge/internal/core/sysinfo"
	"omniforge/internal/core/taskqueue"
)

const factoryResetConfirmation = "恢复出厂设置"

var projectOutputName = regexp.MustCompile(`^(小米线刷包|线刷包解包|线刷包导入|线刷包回打包|线刷包脚本包|分区解包|镜像分段|ext4-opcust|EROFS|super-提取|super-批量提取|super-重组|AVB-重签|精简模块|通用模块|插件产物|方案执行|Root注入|GApps模块|Payload解包|Payload远程解包|Payload提取|Payload结构|Payload远程提取|Boot解包|Boot回打包|VendorBoot解包|VendorBoot回打包|sdat批量|sdat转换|sdat封装|F2FS提取)[-_][^\x00\\/:*?"<>|]+$`)

func (s *Service) FactoryReset(confirmation string) Response[BootstrapState] {
	if confirmation != factoryResetConfirmation {
		return errResp[BootstrapState](s.logger, "factory", apperr.New(apperr.CodeInvalidPath, "请输入「恢复出厂设置」确认清理。", "missing confirmation"))
	}
	s.workspaceMu.Lock()
	defer s.workspaceMu.Unlock()
	for _, task := range s.queue.List() {
		if task.Status == taskqueue.StatusQueued || task.Status == taskqueue.StatusRunning {
			return errResp[BootstrapState](s.logger, "factory", apperr.New(apperr.CodeStateSaveFailed, "请等待后台任务完成或取消任务，再恢复出厂设置。", task.ID))
		}
	}
	// Stop any active live ADB logcat capture and wipe all in-memory device logs, counters,
	// and compiled dictionary translator caches BEFORE deleting OmniForge_Data/device-logs/ & config/.
	if s.devLog != nil {
		s.devLog.reset()
		s.emitEvent("devicelog:status", s.devLog.statusSnapshot())
	}
	if err := s.clearFactoryData(); err != nil {
		return errResp[BootstrapState](s.logger, "factory", apperr.Wrap(apperr.CodeStateSaveFailed, "清理未完成。请关闭占用工程或配置文件的程序后重试，详情见运行日志。", "", err))
	}
	ResetWorkspaceStorageCache()
	s.updateMu.Lock()
	s.stagedUpdate = nil
	s.startupNotices = nil
	s.updateMu.Unlock()
	s.settingsMgr.SetActiveOverrides(nil, nil)
	if s.schemeStore != nil {
		_ = s.schemeStore.EnsureBuiltins()
	}
	s.queue.ClearCompleted()
	result := s.resetSettings()
	if result.OK && s.logger != nil {
		_ = s.logger.ResetLogFiles()
		s.logger.Info("factory", "已恢复出厂设置", "")
	}
	return result
}

func projectOutputRecordName(dir string) string {
	return fmt.Sprintf("%x.json", sha256.Sum256([]byte(pathIdentity(dir))))
}

// Register separately generated EROFS and super projects even if the user
// changes the default projects location afterwards.
func (s *Service) recordProjectOutput(dir string) error {
	canonical, err := canonicalDir(dir)
	if err != nil {
		return err
	}
	root, err := s.ensureInternalDir("project-outputs")
	if err != nil {
		return err
	}
	record, err := json.Marshal(canonical)
	if err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(root, projectOutputRecordName(canonical)), record, 0600)
}

func (s *Service) clearFactoryData() error {
	root, err := os.OpenRoot(s.dataRoot)
	if err != nil {
		return err
	}
	defer root.Close()
	info, err := root.Lstat("config")
	if err != nil || !info.IsDir() {
		return apperr.Wrap(apperr.CodeInvalidPath, "程序配置必须位于普通目录中。", s.dataRoot, err)
	}
	// 1. Remove all external owned projects (preserving strict ownership checks for external ProjectsDir).
	targets, err := s.factoryProjectDirs()
	if err != nil {
		return err
	}
	for _, dir := range targets {
		if err := removeProjectOutput(dir); err != nil {
			return fmt.Errorf("remove project %q: %w", dir, err)
		}
	}

	// 2. Wipe EVERYTHING inside <dataRoot>/projects/, leaving projects/ clean and empty.
	if projInfo, pErr := root.Lstat("projects"); pErr == nil && projInfo.IsDir() {
		projRoot, oErr := root.OpenRoot("projects")
		if oErr != nil {
			return fmt.Errorf("open projects: %w", oErr)
		}
		projDir, dErr := projRoot.Open(".")
		if dErr != nil {
			_ = projRoot.Close()
			return fmt.Errorf("open projects dir: %w", dErr)
		}
		projEntries, rErr := projDir.ReadDir(-1)
		_ = projDir.Close()
		if rErr != nil {
			_ = projRoot.Close()
			return fmt.Errorf("readdir projects: %w", rErr)
		}
		for _, entry := range projEntries {
			if err := projRoot.RemoveAll(entry.Name()); err != nil {
				_ = projRoot.Close()
				return fmt.Errorf("clear projects/%q: %w", entry.Name(), err)
			}
		}
		_ = projRoot.Close()
	}

	// 3. Clear stored encrypted AVB keys, and remove avb-keys/ itself if now empty
	// (leaving unrelated user backup .pem files untouched).
	if err := clearStoredAVBKeys(root); err != nil {
		return fmt.Errorf("clear stored AVB keys: %w", err)
	}
	_ = root.Remove(avbKeyDir)

	// 4. Inside <dataRoot>/.internal/, delete EVERY child entry EXCEPT webview2
	// because WebView2 holds open lockfiles while the desktop UI is running on Windows.
	if internalInfo, iErr := root.Lstat(internalDataDir); iErr == nil && internalInfo.IsDir() {
		internalRoot, oErr := root.OpenRoot(internalDataDir)
		if oErr != nil {
			return fmt.Errorf("open %q: %w", internalDataDir, oErr)
		}
		iDir, dErr := internalRoot.Open(".")
		if dErr != nil {
			_ = internalRoot.Close()
			return fmt.Errorf("open %q dir: %w", internalDataDir, dErr)
		}
		iEntries, rErr := iDir.ReadDir(-1)
		_ = iDir.Close()
		if rErr != nil {
			_ = internalRoot.Close()
			return fmt.Errorf("readdir %q: %w", internalDataDir, rErr)
		}
		for _, entry := range iEntries {
			if strings.EqualFold(entry.Name(), "webview2") {
				continue
			}
			if err := internalRoot.RemoveAll(entry.Name()); err != nil {
				_ = internalRoot.Close()
				return fmt.Errorf("clear %q/%q: %w", internalDataDir, entry.Name(), err)
			}
		}
		_ = internalRoot.Close()
	}

	// 5. Remove EVERY top-level file/directory in dataRoot EXCEPT core managed roots.
	topEntries, err := os.ReadDir(s.dataRoot)
	if err != nil {
		return fmt.Errorf("readdir dataRoot: %w", err)
	}
	for _, entry := range topEntries {
		switch strings.ToLower(entry.Name()) {
		case "config", "logs", internalDataDir, "projects", "plugins", avbKeyDir:
			continue
		}
		if err := root.RemoveAll(entry.Name()); err != nil {
			return fmt.Errorf("clear %q: %w", entry.Name(), err)
		}
	}

	if err := installBuiltinScheme(s.dataRoot); err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Join(s.dataRoot, "projects"), 0o755); err != nil {
		return err
	}
	writeDataRootGuide(s.dataRoot)

	// Leave settings.yaml available until ResetDefaults writes its replacement.
	config, err := root.OpenRoot("config")
	if err != nil {
		return err
	}
	defer config.Close()
	dir, err := config.Open(".")
	if err != nil {
		return err
	}
	entries, err := dir.ReadDir(-1)
	_ = dir.Close()
	if err != nil {
		return err
	}
	for _, entry := range entries {
		if entry.Name() != "settings.yaml" {
			if err := config.RemoveAll(entry.Name()); err != nil {
				return err
			}
		}
	}
	return nil
}

func (s *Service) factoryProjectDirs() ([]string, error) {
	targets := make(map[string]string)
	dataRoot, err := canonicalDir(s.dataRoot)
	if err != nil {
		return nil, err
	}
	add := func(dir string) {
		dir = sysinfo.ExpandLongPath(dir)
		if !filepath.IsAbs(dir) || !projectOutputName.MatchString(filepath.Base(dir)) {
			return
		}
		inside, err := filepath.Rel(dir, dataRoot)
		if err != nil || !filepath.IsLocal(inside) {
			targets[pathIdentity(dir)] = dir
		}
	}
	for _, stateRoot := range []string{s.projectStateRoot(), filepath.Join(s.dataRoot, "project-state")} {
		states, err := os.ReadDir(stateRoot)
		if err != nil {
			if os.IsNotExist(err) {
				continue
			}
			return nil, err
		}
		for _, state := range states {
			if !state.IsDir() {
				continue
			}
			raw, err := os.ReadFile(filepath.Join(stateRoot, state.Name(), partitionProjectFile))
			if os.IsNotExist(err) {
				continue
			}
			if err != nil {
				return nil, err
			}
			var record partitionProjectRecord
			workBase := filepath.Base(record.WorkTree)
			if json.Unmarshal(raw, &record) == nil && record.SchemaVersion == 1 {
				workBase = filepath.Base(record.WorkTree)
				if filepath.Base(s.partitionStateDir(record.WorkTree)) == state.Name() &&
					workBase != "" && workBase != "." && workBase != ".." && !strings.HasSuffix(workBase, ".ctx") &&
					filepath.Base(filepath.Dir(record.WorkTree)) == "work" {
					projDir := filepath.Dir(filepath.Dir(record.WorkTree))
					add(projDir)
					if filepath.Base(filepath.Dir(projDir)) == wsDirPartitions {
						add(filepath.Dir(filepath.Dir(projDir)))
					}
				}
			}
		}
	}
	for _, outputsRoot := range []string{s.projectOutputsDir(), filepath.Join(s.dataRoot, "project-outputs")} {
		outputs, err := os.ReadDir(outputsRoot)
		if err != nil {
			if os.IsNotExist(err) {
				continue
			}
			return nil, err
		}
		for _, entry := range outputs {
			if !entry.Type().IsRegular() || !strings.HasSuffix(entry.Name(), ".json") {
				continue
			}
			raw, err := os.ReadFile(filepath.Join(outputsRoot, entry.Name()))
			if err != nil {
				return nil, err
			}
			var dir string
			if json.Unmarshal(raw, &dir) == nil && projectOutputRecordName(dir) == entry.Name() {
				add(dir)
			}
		}
	}
	for _, path := range []string{filepath.Join(s.dataRoot, "projects"), s.settingsMgr.Get().Paths.ProjectsDir} {
		info, err := os.Stat(path)
		if os.IsNotExist(err) {
			continue
		}
		if err != nil {
			return nil, err
		}
		if !info.IsDir() {
			continue
		}
		root, err := canonicalDir(path)
		if err != nil {
			return nil, err
		}
		entries, err := os.ReadDir(root)
		if err != nil {
			return nil, err
		}
		for _, entry := range entries {
			dir := filepath.Join(root, entry.Name())
			if entry.IsDir() && projectOutputName.MatchString(entry.Name()) && isLegacyProject(dir) {
				add(dir)
			}
		}
	}
	dirs := make([]string, 0, len(targets))
	for _, dir := range targets {
		dirs = append(dirs, dir)
	}
	slices.Sort(dirs)
	slices.Reverse(dirs) // Children precede their parents for nested projects.
	return dirs, nil
}

func isLegacyProject(dir string) bool {
	name := filepath.Base(dir)
	switch {
	case strings.HasPrefix(name, "小米线刷包_"),
		strings.HasPrefix(name, "线刷包解包-"), strings.HasPrefix(name, "线刷包解包_"),
		strings.HasPrefix(name, "Payload解包_"), strings.HasPrefix(name, "Payload远程解包_"),
		strings.HasPrefix(name, "sdat批量-"), strings.HasPrefix(name, "sdat批量_"):
		entries, err := os.ReadDir(dir)
		if err != nil {
			return false
		}
		if len(entries) == 0 {
			return true
		}
		for _, marker := range []string{workspaceGuideFile, wsDirRawImages, wsDirSuperLogical, wsDirPartitions, wsDirKernelBoot, wsDirF2FS} {
			if _, sErr := os.Lstat(filepath.Join(dir, marker)); sErr == nil {
				return true
			}
		}
		return false
	case strings.HasPrefix(name, "EROFS-"), strings.HasPrefix(name, "EROFS_"):
		info, err := os.Lstat(filepath.Join(dir, "实验结果"))
		return err == nil && info.IsDir()
	case strings.HasPrefix(name, "super-重组-"), strings.HasPrefix(name, "super-重组_"):
		info, err := os.Lstat(filepath.Join(dir, "super-repack-report.json"))
		return err == nil && info.Mode().IsRegular()
	case strings.HasPrefix(name, "super-提取-"), strings.HasPrefix(name, "super-提取_"):
		entries, err := os.ReadDir(dir)
		if err != nil {
			return false
		}
		if len(entries) == 0 {
			return true
		}
		return len(entries) == 1 && entries[0].Type().IsRegular() &&
			strings.HasSuffix(entries[0].Name(), ".img")
	case strings.HasPrefix(name, "super-批量提取-"), strings.HasPrefix(name, "super-批量提取_"):
		entries, err := os.ReadDir(dir)
		if err != nil {
			return false
		}
		if len(entries) == 0 {
			return true
		}
		for _, e := range entries {
			if !e.Type().IsRegular() || !strings.HasSuffix(strings.ToLower(e.Name()), ".img") {
				return false
			}
		}
		return true
	case strings.HasPrefix(name, "Boot解包-"), strings.HasPrefix(name, "Boot解包_"):
		info, err := os.Lstat(filepath.Join(dir, "boot-meta.json"))
		return err == nil && info.Mode().IsRegular()
	case strings.HasPrefix(name, "VendorBoot解包-"), strings.HasPrefix(name, "VendorBoot解包_"):
		info, err := os.Lstat(filepath.Join(dir, "vendor-boot-meta.json"))
		return err == nil && info.Mode().IsRegular()
	case strings.HasPrefix(name, "Boot回打包-"), strings.HasPrefix(name, "Boot回打包_"),
		strings.HasPrefix(name, "VendorBoot回打包-"), strings.HasPrefix(name, "VendorBoot回打包_"),
		strings.HasPrefix(name, "sdat转换-"), strings.HasPrefix(name, "sdat转换_"):
		entries, err := os.ReadDir(dir)
		if err != nil {
			return false
		}
		if len(entries) == 0 {
			return true
		}
		for _, e := range entries {
			if !e.Type().IsRegular() || !strings.HasSuffix(strings.ToLower(e.Name()), ".img") {
				return false
			}
		}
		return true
	case strings.HasPrefix(name, "通用模块-"), strings.HasPrefix(name, "通用模块_"):
		entries, err := os.ReadDir(dir)
		if err != nil {
			return false
		}
		if len(entries) == 0 {
			return true
		}
		for _, e := range entries {
			if !e.Type().IsRegular() || !strings.HasSuffix(strings.ToLower(e.Name()), ".zip") {
				return false
			}
		}
		return true
	case strings.HasPrefix(name, "sdat封装-"), strings.HasPrefix(name, "sdat封装_"):
		entries, err := os.ReadDir(dir)
		if err != nil {
			return false
		}
		if len(entries) == 0 {
			return true
		}
		for _, e := range entries {
			low := strings.ToLower(e.Name())
			if !e.Type().IsRegular() || (!strings.HasSuffix(low, ".transfer.list") && !strings.HasSuffix(low, ".new.dat") && !strings.HasSuffix(low, ".new.dat.br") && !strings.HasSuffix(low, ".patch.dat")) {
				return false
			}
		}
		return true
	case strings.HasPrefix(name, "Payload远程提取-"), strings.HasPrefix(name, "Payload远程提取_"):
		info, err := os.Lstat(filepath.Join(dir, "remote-payload-extract-report.json"))
		if err == nil && info.Mode().IsRegular() {
			return true
		}
		imgDir, err := os.Lstat(filepath.Join(dir, "images"))
		return err == nil && imgDir.IsDir()
	case strings.HasPrefix(name, "F2FS提取-"), strings.HasPrefix(name, "F2FS提取_"):
		entries, err := os.ReadDir(dir)
		if err != nil {
			return false
		}
		if len(entries) == 0 {
			return true
		}
		for _, marker := range []string{"f2fs-extract-report.json", "f2fs-symlinks.json"} {
			if info, sErr := os.Lstat(filepath.Join(dir, marker)); sErr == nil && info.Mode().IsRegular() {
				return true
			}
		}
		return false
	default:
		work := filepath.Join(dir, "work")
		info, err := os.Lstat(work)
		if err != nil || !info.IsDir() {
			return false
		}
		entries, _ := os.ReadDir(work)
		for _, entry := range entries {
			if !entry.IsDir() || !strings.HasSuffix(entry.Name(), ".ctx") {
				continue
			}
			if checkPartitionContext(filepath.Join(work, entry.Name())) == nil {
				return true
			}
			// Interrupted older jobs allocated paired directories before writing context.yaml.
			partition := strings.TrimSuffix(entry.Name(), ".ctx")
			if partition != "" && partition != "." && partition != ".." {
				if tree, err := os.Lstat(filepath.Join(work, partition)); err == nil && tree.IsDir() {
					return true
				}
			}
		}
		return false
	}
}

func removeProjectOutput(dir string) error {
	info, err := os.Lstat(dir)
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		return err
	}
	if !info.IsDir() {
		return nil
	}
	actual, err := canonicalDir(dir)
	if err != nil {
		return err
	}
	if pathIdentity(actual) != pathIdentity(dir) {
		return nil
	}
	parent, err := os.OpenRoot(filepath.Dir(actual))
	if err != nil {
		return err
	}
	defer parent.Close()
	return parent.RemoveAll(filepath.Base(actual))
}
