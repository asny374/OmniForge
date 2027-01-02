package app

import (
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"

	"omniforge/internal/core/apperr"
	"omniforge/internal/core/applog"
	"omniforge/internal/core/checkpoint"
	"omniforge/internal/core/safepath"
	"omniforge/internal/core/taskqueue"
	"omniforge/internal/core/updater"
)

const (
	defaultCleanupRetentionDays = 7
	defaultCleanupKeepLatest    = 10
)

// DataCleanupBucket summarizes storage usage and cleanable items for one safe disposable subdirectory of OmniForge_Data.
type DataCleanupBucket struct {
	ID             string `json:"id"`
	Label          string `json:"label"`
	Path           string `json:"path"`
	SizeBytes      int64  `json:"sizeBytes"`
	FileCount      int    `json:"fileCount"`
	CleanableBytes int64  `json:"cleanableBytes"`
	CleanableFiles int    `json:"cleanableFiles"`
	RetentionRule  string `json:"retentionRule"`
}

// DataCleanupSummary aggregates safe cleanup visibility across OmniForge_Data disposable subdirectories.
type DataCleanupSummary struct {
	DataRoot       string              `json:"dataRoot"`
	TotalBytes     int64               `json:"totalBytes"`
	CleanableBytes int64               `json:"cleanableBytes"`
	RetentionDays  int                 `json:"retentionDays"`
	KeepLatest     int                 `json:"keepLatest"`
	ProtectedNote  string              `json:"protectedNote"`
	Buckets        []DataCleanupBucket `json:"buckets"`
	ScannedAt      string              `json:"scannedAt"`
}

// DataCleanupResult summarizes the result of running a safe cleanup pass.
type DataCleanupResult struct {
	FreedBytes   int64              `json:"freedBytes"`
	RemovedCount int                `json:"removedCount"`
	Summary      DataCleanupSummary `json:"summary"`
}

type cleanupCandidate struct {
	path    string
	isDir   bool
	size    int64
	files   int
	modTime time.Time
}

// InspectDataCleanup scans safe disposable subdirectories inside OmniForge_Data (logs, device-logs,
// fastboot-reports, checkpoints, update_staging) and reports both total size and cleanable size.
func (s *Service) InspectDataCleanup() Response[DataCleanupSummary] {
	s.workspaceMu.RLock()
	defer s.workspaceMu.RUnlock()
	summary := s.scanDataCleanupLocked(defaultCleanupRetentionDays, defaultCleanupKeepLatest, false)
	return okResp(summary)
}

// RunDataCleanup safely deletes expired disposable files while strictly preserving projects,
// schemes, recipes, settings, AVB keys, user plugins, active logs, and resumable checkpoints.
func (s *Service) RunDataCleanup(retentionDays, keepLatest int) Response[DataCleanupResult] {
	s.workspaceMu.Lock()
	defer s.workspaceMu.Unlock()

	for _, task := range s.queue.List() {
		if task.Status == taskqueue.StatusQueued || task.Status == taskqueue.StatusRunning {
			return errResp[DataCleanupResult](
				s.logger,
				"cleanup",
				apperr.New(apperr.CodeBlocked, fmt.Sprintf("当前仍有后台任务「%s」在运行，请等待完成后再清理运行数据。", task.Title), task.ID),
			)
		}
	}

	if retentionDays <= 0 {
		retentionDays = defaultCleanupRetentionDays
	}
	if keepLatest <= 0 {
		keepLatest = defaultCleanupKeepLatest
	}

	before := s.scanDataCleanupLocked(retentionDays, keepLatest, false)
	removed, freed := s.executeDataCleanupLocked(retentionDays, keepLatest)
	after := s.scanDataCleanupLocked(retentionDays, keepLatest, false)

	s.logger.Info(
		"cleanup",
		fmt.Sprintf("已完成运行数据安全清理：删除 %d 项，释放 %.2f MiB（保留近 %d 天 / 近 %d 份）", removed, float64(freed)/(1024*1024), retentionDays, keepLatest),
		fmt.Sprintf("beforeCleanable=%d afterCleanable=%d", before.CleanableBytes, after.CleanableBytes),
	)
	return okResp(DataCleanupResult{
		FreedBytes:   freed,
		RemovedCount: removed,
		Summary:      after,
	})
}

func (s *Service) scanDataCleanupLocked(retentionDays, keepLatest int, _ bool) DataCleanupSummary {
	cutoff := time.Now().AddDate(0, 0, -retentionDays)
	logDir := s.settingsMgr.Get().Logging.LogDir
	if strings.TrimSpace(logDir) == "" {
		logDir = filepath.Join(s.dataRoot, "logs")
	}
	devLogsDir := filepath.Join(s.dataRoot, "device-logs")
	reportsDir := filepath.Join(s.dataRoot, "fastboot-reports")
	feedbackDir := filepath.Join(s.dataRoot, "feedback")
	cpDir := filepath.Join(s.dataRoot, checkpointsDir)
	updateStageDir := filepath.Join(s.dataRoot, internalDataDir, "update_staging")

	buckets := []DataCleanupBucket{
		s.inspectLogBucket(logDir, cutoff, retentionDays),
		s.inspectSimpleDirBucket("device_logs", "ADB 设备日志 (device-logs)", devLogsDir, cutoff, keepLatest,
			fmt.Sprintf("保留最近 %d 天或最新 %d 份设备日志", retentionDays, keepLatest), false),
		s.inspectSimpleDirBucket("reports", "历史任务报告 (fastboot-reports)", reportsDir, cutoff, keepLatest,
			fmt.Sprintf("保留最近 %d 天或最新 %d 份报告（保留所有工程基线）", retentionDays, keepLatest), true),
		s.inspectSimpleDirBucket("feedback", "反馈诊断压缩包 (feedback)", feedbackDir, cutoff, keepLatest,
			fmt.Sprintf("保留最近 %d 天或最新 %d 份反馈日志包", retentionDays, keepLatest), true),
		s.inspectCheckpointBucket(cpDir, cutoff, retentionDays),
		s.inspectUpdateStagingBucket(updateStageDir),
		s.inspectBackupArtifactsBucket(cutoff, retentionDays),
	}

	var total, cleanable int64
	for _, b := range buckets {
		total += b.SizeBytes
		cleanable += b.CleanableBytes
	}

	return DataCleanupSummary{
		DataRoot:       s.dataRoot,
		TotalBytes:     total,
		CleanableBytes: cleanable,
		RetentionDays:  retentionDays,
		KeepLatest:     keepLatest,
		ProtectedNote:  "清理绝不删除工程目录 (projects/)、移植看板 (porting-boards/)、方案 (schemes/)、配方 (recipes/)、全局设置 (config/)、AVB 密钥库和自定义插件 (plugins/)；应用日志轮转规则保持不变。",
		Buckets:        buckets,
		ScannedAt:      time.Now().Format("2006-01-02 15:04:05"),
	}
}

func (s *Service) executeDataCleanupLocked(retentionDays, keepLatest int) (removed int, freed int64) {
	cutoff := time.Now().AddDate(0, 0, -retentionDays)
	logDir := s.settingsMgr.Get().Logging.LogDir
	if strings.TrimSpace(logDir) == "" {
		logDir = filepath.Join(s.dataRoot, "logs")
	}

	for _, c := range s.collectLogCleanupCandidates(logDir, cutoff) {
		if s.logger.IsActiveFile(c.path) || safepath.EnsureSafeTarget(logDir, c.path) != nil {
			continue
		}
		if err := applog.RemoveInactiveLog(c.path); err == nil {
			removed++
			freed += c.size
		}
	}
	for _, target := range []struct {
		dir                     string
		protectProjectBaselines bool
	}{
		{dir: filepath.Join(s.dataRoot, "device-logs"), protectProjectBaselines: false},
		{dir: filepath.Join(s.dataRoot, "fastboot-reports"), protectProjectBaselines: true},
		{dir: filepath.Join(s.dataRoot, "feedback"), protectProjectBaselines: true},
	} {
		for _, c := range s.collectRetentionCandidates(target.dir, cutoff, keepLatest, target.protectProjectBaselines) {
			var err error
			if !target.protectProjectBaselines {
				if s.activeCapture(c.path) || !isCapturedLog(filepath.Base(c.path)) {
					continue
				}
				err = applog.RemoveInactiveLog(c.path)
			} else if c.isDir {
				err = os.RemoveAll(c.path)
			} else {
				err = os.Remove(c.path)
			}
			if err == nil {
				removed += max(1, c.files)
				freed += c.size
			}
		}
	}
	for _, c := range s.collectCheckpointCleanupCandidates(filepath.Join(s.dataRoot, checkpointsDir), cutoff) {
		if err := os.Remove(c.path); err == nil {
			removed++
			freed += c.size
		}
	}
	for _, c := range s.collectUpdateStagingCandidatesLocked(filepath.Join(s.dataRoot, internalDataDir, "update_staging")) {
		var err error
		if c.isDir {
			err = os.RemoveAll(c.path)
		} else {
			err = os.Remove(c.path)
		}
		if err == nil {
			removed += max(1, c.files)
			freed += c.size
		}
	}
	for _, c := range s.collectBackupArtifactCandidates(cutoff, 3) {
		var err error
		if c.isDir {
			err = os.RemoveAll(c.path)
		} else {
			err = os.Remove(c.path)
		}
		if err == nil {
			removed += max(1, c.files)
			freed += c.size
		}
	}
	return removed, freed
}

// Count active and retained logs, but never recurse into unrelated user data.
func measureLogUsage(dir string, owned func(string) bool) (int64, int) {
	if safepath.CheckNoLinks(dir) != nil {
		return 0, 0
	}
	var size int64
	var count int
	entries, err := os.ReadDir(dir)
	if err != nil {
		return 0, 0
	}
	for _, entry := range entries {
		if !entry.Type().IsRegular() || !owned(entry.Name()) || safepath.EnsureSafeTarget(dir, filepath.Join(dir, entry.Name())) != nil {
			continue
		}
		if info, err := applog.LogFileInfo(filepath.Join(dir, entry.Name())); err == nil {
			size += info.Size()
			count++
		}
	}
	return size, count
}

func (s *Service) inspectLogBucket(logDir string, cutoff time.Time, retentionDays int) DataCleanupBucket {
	totalBytes, fileCount := measureLogUsage(logDir, applog.IsLogSegment)
	cands := s.collectLogCleanupCandidates(logDir, cutoff)
	var cleanBytes int64
	for _, c := range cands {
		cleanBytes += c.size
	}
	return DataCleanupBucket{
		ID:             "logs",
		Label:          "程序运行日志 (logs)",
		Path:           logDir,
		SizeBytes:      totalBytes,
		FileCount:      fileCount,
		CleanableBytes: cleanBytes,
		CleanableFiles: len(cands),
		RetentionRule:  fmt.Sprintf("保留当前活动日志及最近 %d 天内的历史日志（轮转最多保留 %d 段）", retentionDays, applog.MaxLogSegments),
	}
}

func (s *Service) collectLogCleanupCandidates(logDir string, cutoff time.Time) []cleanupCandidate {
	if safepath.CheckNoLinks(logDir) != nil {
		return nil
	}
	entries, err := os.ReadDir(logDir)
	if err != nil {
		return nil
	}
	todayTag := time.Now().Format("2006-01-02")
	var out []cleanupCandidate
	for _, de := range entries {
		if de.IsDir() {
			continue
		}
		name := de.Name()
		full := filepath.Join(logDir, name)
		if !de.Type().IsRegular() || !applog.IsLogSegment(name) || strings.Contains(name, todayTag) || s.logger.IsActiveFile(full) || safepath.EnsureSafeTarget(logDir, full) != nil {
			continue
		}
		info, iErr := de.Info()
		if iErr != nil {
			continue
		}
		if info.ModTime().Before(cutoff) {
			out = append(out, cleanupCandidate{
				path:    filepath.Join(logDir, name),
				size:    info.Size(),
				files:   1,
				modTime: info.ModTime(),
			})
		}
	}
	return out
}

func (s *Service) inspectSimpleDirBucket(id, label, dir string, cutoff time.Time, keepLatest int, rule string, protectProjectBaselines bool) DataCleanupBucket {
	var totalBytes int64
	var fileCount int
	if protectProjectBaselines {
		totalBytes, fileCount = measureCleanupDirUsage(dir)
	} else {
		totalBytes, fileCount = measureLogUsage(dir, isCapturedLog)
	}
	cands := s.collectRetentionCandidates(dir, cutoff, keepLatest, protectProjectBaselines)
	var cleanBytes int64
	cleanFiles := 0
	for _, c := range cands {
		cleanBytes += c.size
		cleanFiles += max(1, c.files)
	}
	return DataCleanupBucket{
		ID:             id,
		Label:          label,
		Path:           dir,
		SizeBytes:      totalBytes,
		FileCount:      fileCount,
		CleanableBytes: cleanBytes,
		CleanableFiles: cleanFiles,
		RetentionRule:  rule,
	}
}

var capturedLogName = regexp.MustCompile("^logcat-.+-([0-9]{8}-[0-9]{6}\\.[0-9]{3})-[0-9]+\\.log$")

func isCapturedLog(name string) bool {
	parts := capturedLogName.FindStringSubmatch(name)
	if parts == nil {
		return false
	}
	_, err := time.Parse("20060102-150405.000", parts[1])
	return err == nil
}

func (s *Service) activeCapture(path string) bool {
	if s.devLog == nil {
		return false
	}
	s.devLog.mu.Lock()
	defer s.devLog.mu.Unlock()
	// NewService expands Windows 8.3 paths, but the capture can still
	// refer to the same file through its original short name.
	return s.devLog.capturing && isSameFilePath(path, s.devLog.sourceFile)
}

func (s *Service) collectRetentionCandidates(dir string, cutoff time.Time, keepLatest int, protectProjectBaselines bool) []cleanupCandidate {
	if !protectProjectBaselines && safepath.CheckNoLinks(dir) != nil {
		return nil
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil
	}
	items := make([]cleanupCandidate, 0, len(entries))
	for _, de := range entries {
		if !protectProjectBaselines {
			// This bucket only owns raw files created by StartDeviceLogCapture.
			path := filepath.Join(dir, de.Name())
			if !de.Type().IsRegular() || !isCapturedLog(de.Name()) || safepath.EnsureSafeTarget(dir, path) != nil || s.activeCapture(path) {
				continue
			}
		}
		// Never delete archived fastboot project baselines (fastboot-reports/project-<id>/).
		if protectProjectBaselines && de.IsDir() && strings.HasPrefix(strings.ToLower(de.Name()), "project-") {
			continue
		}
		full := filepath.Join(dir, de.Name())
		info, iErr := de.Info()
		if iErr != nil {
			continue
		}
		if de.IsDir() {
			sz, cnt := measureCleanupDirUsage(full)
			items = append(items, cleanupCandidate{
				path:    full,
				isDir:   true,
				size:    sz,
				files:   cnt,
				modTime: info.ModTime(),
			})
		} else {
			items = append(items, cleanupCandidate{
				path:    full,
				isDir:   false,
				size:    info.Size(),
				files:   1,
				modTime: info.ModTime(),
			})
		}
	}
	// Sort newest first; keep the newest `keepLatest` items AND anything newer than `cutoff`.
	sort.Slice(items, func(i, j int) bool {
		return items[i].modTime.After(items[j].modTime)
	})
	var out []cleanupCandidate
	for idx, it := range items {
		if idx < keepLatest {
			continue
		}
		if it.modTime.Before(cutoff) {
			out = append(out, it)
		}
	}
	return out
}

func (s *Service) inspectCheckpointBucket(cpDir string, cutoff time.Time, retentionDays int) DataCleanupBucket {
	totalBytes, fileCount := measureCleanupDirUsage(cpDir)
	cands := s.collectCheckpointCleanupCandidates(cpDir, cutoff)
	var cleanBytes int64
	for _, c := range cands {
		cleanBytes += c.size
	}
	return DataCleanupBucket{
		ID:             "checkpoints",
		Label:          "断点续做记录 (checkpoints)",
		Path:           cpDir,
		SizeBytes:      totalBytes,
		FileCount:      fileCount,
		CleanableBytes: cleanBytes,
		CleanableFiles: len(cands),
		RetentionRule:  fmt.Sprintf("仅清理已完成/已取消且超过 %d 天的历史记录，严格保留所有可续做断点", retentionDays),
	}
}

func (s *Service) collectCheckpointCleanupCandidates(cpDir string, cutoff time.Time) []cleanupCandidate {
	if s.checkpoints == nil {
		return nil
	}
	list, err := s.checkpoints.List()
	if err != nil {
		return nil
	}
	var out []cleanupCandidate
	for _, cp := range list {
		// Never delete resumable (interrupted/failed) or active checkpoints!
		if cp.Status != checkpoint.StatusCompleted {
			continue
		}
		full := filepath.Join(cpDir, cp.ID+".json")
		info, sErr := os.Stat(full)
		if sErr != nil {
			continue
		}
		if info.ModTime().Before(cutoff) {
			out = append(out, cleanupCandidate{
				path:    full,
				size:    info.Size(),
				files:   1,
				modTime: info.ModTime(),
			})
		}
	}
	return out
}

func (s *Service) inspectUpdateStagingBucket(stageDir string) DataCleanupBucket {
	totalBytes, fileCount := measureCleanupDirUsage(stageDir)
	cands := s.collectUpdateStagingCandidatesLocked(stageDir)
	var cleanBytes int64
	cleanFiles := 0
	for _, c := range cands {
		cleanBytes += c.size
		cleanFiles += max(1, c.files)
	}
	return DataCleanupBucket{
		ID:             "update_staging",
		Label:          "更新暂存缓存 (update_staging)",
		Path:           stageDir,
		SizeBytes:      totalBytes,
		FileCount:      fileCount,
		CleanableBytes: cleanBytes,
		CleanableFiles: cleanFiles,
		RetentionRule:  "仅清理已完成/旧更新缓存；保留已就绪待安装更新包及 apply.log 更新日志",
	}
}

func (s *Service) collectUpdateStagingCandidatesLocked(stageDir string) []cleanupCandidate {
	s.updateMu.Lock()
	hasStaged := s.stagedUpdate != nil
	s.updateMu.Unlock()
	if hasStaged {
		return nil
	}
	return collectUpdateStagingCandidates(stageDir)
}

func collectUpdateStagingCandidates(stageDir string) []cleanupCandidate {
	st, _ := updater.ReadUpdateState(updater.StateFilePath(stageDir))
	if st != nil && (st.Phase == updater.PhaseDownloaded ||
		st.Phase == updater.PhaseVerified ||
		st.Phase == updater.PhaseBackedUp ||
		st.Phase == updater.PhaseReplaced ||
		st.Phase == updater.PhasePendingConfirm) {
		return nil // Never clean staging while an update is downloaded/verified/pending install or recovery
	}
	targets := []struct {
		name  string
		isDir bool
	}{
		{"package.zip", false},
		{"extracted", true},
		{"backup", true},
	}
	var out []cleanupCandidate
	for _, t := range targets {
		full := filepath.Join(stageDir, t.name)
		info, err := os.Stat(full)
		if err != nil {
			continue
		}
		if t.isDir && info.IsDir() {
			sz, cnt := measureCleanupDirUsage(full)
			out = append(out, cleanupCandidate{path: full, isDir: true, size: sz, files: cnt, modTime: info.ModTime()})
		} else if !t.isDir && !info.IsDir() {
			out = append(out, cleanupCandidate{path: full, isDir: false, size: info.Size(), files: 1, modTime: info.ModTime()})
		}
	}
	return out
}

func (s *Service) inspectBackupArtifactsBucket(cutoff time.Time, retentionDays int) DataCleanupBucket {
	allItems := s.listBackupArtifactItems()
	var totalBytes int64
	totalFiles := 0
	for _, it := range allItems {
		totalBytes += it.size
		totalFiles += max(1, it.files)
	}
	cands := s.collectBackupArtifactCandidates(cutoff, 3)
	var cleanBytes int64
	cleanFiles := 0
	for _, c := range cands {
		cleanBytes += c.size
		cleanFiles += max(1, c.files)
	}
	return DataCleanupBucket{
		ID:             "backups",
		Label:          "历史配置备份 (migration-backup / settings.yaml.bak)",
		Path:           s.dataRoot,
		SizeBytes:      totalBytes,
		FileCount:      totalFiles,
		CleanableBytes: cleanBytes,
		CleanableFiles: cleanFiles,
		RetentionRule:  fmt.Sprintf("保留最近 %d 天或最新 3 份迁移/自愈备份，绝不动当前生效配置", retentionDays),
	}
}

func (s *Service) listBackupArtifactItems() []cleanupCandidate {
	var items []cleanupCandidate
	if entries, err := os.ReadDir(s.dataRoot); err == nil {
		for _, de := range entries {
			if !de.IsDir() || !strings.HasPrefix(strings.ToLower(de.Name()), "migration-backup-") {
				continue
			}
			full := filepath.Join(s.dataRoot, de.Name())
			info, iErr := de.Info()
			if iErr != nil {
				continue
			}
			sz, cnt := measureCleanupDirUsage(full)
			items = append(items, cleanupCandidate{
				path:    full,
				isDir:   true,
				size:    sz,
				files:   cnt,
				modTime: info.ModTime(),
			})
		}
	}
	cfgDir := filepath.Join(s.dataRoot, "config")
	if entries, err := os.ReadDir(cfgDir); err == nil {
		for _, de := range entries {
			if de.IsDir() || !strings.HasPrefix(strings.ToLower(de.Name()), "settings.yaml.bak-") {
				continue
			}
			full := filepath.Join(cfgDir, de.Name())
			info, iErr := de.Info()
			if iErr != nil {
				continue
			}
			items = append(items, cleanupCandidate{
				path:    full,
				isDir:   false,
				size:    info.Size(),
				files:   1,
				modTime: info.ModTime(),
			})
		}
	}
	sort.Slice(items, func(i, j int) bool {
		return items[i].modTime.After(items[j].modTime)
	})
	return items
}

func (s *Service) collectBackupArtifactCandidates(cutoff time.Time, keepLatest int) []cleanupCandidate {
	items := s.listBackupArtifactItems()
	var out []cleanupCandidate
	for idx, it := range items {
		if idx < keepLatest {
			continue
		}
		if it.modTime.Before(cutoff) {
			out = append(out, it)
		}
	}
	return out
}

func measureCleanupDirUsage(root string) (int64, int) {
	var total int64
	var count int
	_ = filepath.WalkDir(root, func(_ string, d fs.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		if d.IsDir() || d.Type()&fs.ModeSymlink != 0 {
			return nil
		}
		if info, iErr := d.Info(); iErr == nil {
			total += info.Size()
			count++
		}
		return nil
	})
	return total, count
}
