package app

import (
	"encoding/json"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"omniforge/internal/core/apperr"
	"omniforge/internal/core/rommeta"
	"omniforge/internal/core/sysinfo"
	"omniforge/internal/core/taskqueue"
)

// WorkspaceStorageItem describes one managed OmniForge project or output directory on disk.
type WorkspaceStorageItem struct {
	Path      string `json:"path"`
	Name      string `json:"name"`
	Kind      string `json:"kind"`
	KindLabel string `json:"kindLabel"`
	SizeBytes int64  `json:"sizeBytes"`
	FileCount int    `json:"fileCount"`
	ModTime   string `json:"modTime"`
	ProjectID string `json:"projectId,omitempty"`
}

// WorkspaceStorageSummary aggregates space usage across all managed OmniForge directories.
type WorkspaceStorageSummary struct {
	TotalBytes int64                  `json:"totalBytes"`
	ItemCount  int                    `json:"itemCount"`
	Disk       *sysinfo.DiskSpaceInfo `json:"disk,omitempty"`
	Items      []WorkspaceStorageItem `json:"items"`
}

// InspectROMIdentifier decodes a ROM filename, version string, or 7-char suffix offline.
func (s *Service) InspectROMIdentifier(input string) Response[rommeta.Info] {
	return okResp(rommeta.Inspect(input))
}

// PreviewOutputNameTemplate renders a live preview of Settings.Paths.OutputNameTemplate.
func (s *Service) PreviewOutputNameTemplate(template, sampleInput, format string) Response[string] {
	sample := strings.TrimSpace(sampleInput)
	if sample == "" {
		sample = "polaris_images_V12.5.1.0.QDGCNXM_20210707.0000.00_10.0_cn_fccb4b63b7.tgz"
	}
	info := rommeta.Inspect(sample)
	fmtTag := strings.TrimSpace(format)
	if fmtTag == "" {
		fmtTag = "tgz"
	}
	rendered := rommeta.RenderOutputName(template, rommeta.OutputNameVars{
		Model:        info.ModelCode,
		Version:      info.Version,
		Region:       info.RegionCode,
		Format:       fmtTag,
		FallbackStem: filepath.Base(sample),
	}, time.Now())
	return okResp(rendered)
}

// ListWorkspaceStorage enumerates all owned OmniForge project/output directories with
// exact non-symlink-following disk usage so users can manage space safely (Spec Section 5).
func (s *Service) ListWorkspaceStorage() Response[WorkspaceStorageSummary] {
	s.workspaceMu.RLock()
	defer s.workspaceMu.RUnlock()
	summary, err := s.scanWorkspaceStorageLocked()
	if err != nil {
		return errResp[WorkspaceStorageSummary](s.logger, "storage", err)
	}
	return okResp(summary)
}

// DeleteWorkspaceItem safely deletes one owned OmniForge project/output directory and
// cleans up its registry metadata, logging exact freed bytes (Spec Section 5).
func (s *Service) DeleteWorkspaceItem(targetPath string) Response[WorkspaceStorageSummary] {
	s.workspaceMu.Lock()
	defer s.workspaceMu.Unlock()
	for _, task := range s.queue.List() {
		if task.Status == taskqueue.StatusQueued || task.Status == taskqueue.StatusRunning {
			return errResp[WorkspaceStorageSummary](s.logger, "storage",
				apperr.New(apperr.CodeStateSaveFailed, "请等待后台任务完成或取消后再删除工程目录。", task.ID))
		}
	}
	if strings.TrimSpace(targetPath) == "" {
		return errResp[WorkspaceStorageSummary](s.logger, "storage",
			apperr.New(apperr.CodeInvalidPath, "请指定要删除的工程或产物目录。", ""))
	}
	owned, err := s.ownedWorkspaceItemsLocked()
	if err != nil {
		return errResp[WorkspaceStorageSummary](s.logger, "storage", err)
	}
	canonical, err := canonicalDir(targetPath)
	if err != nil {
		return errResp[WorkspaceStorageSummary](s.logger, "storage",
			apperr.Wrap(apperr.CodeFileNotFound, "目标工程目录不存在或无法访问。", targetPath, err))
	}
	item, ok := owned[pathIdentity(canonical)]
	if !ok {
		return errResp[WorkspaceStorageSummary](s.logger, "storage",
			apperr.New(apperr.CodePrecheckBlocked, "仅允许删除 OmniForge 登记管理的工程或产物目录，已拒绝删除外部路径。", targetPath))
	}

	if err := removeProjectOutput(canonical); err != nil {
		return errResp[WorkspaceStorageSummary](s.logger, "storage",
			apperr.Wrap(apperr.CodeStateSaveFailed, "删除工程目录失败，请关闭占用其中文件的程序后重试。", canonical, err))
	}
	invalidateWorkspaceStorageCache(canonical)
	s.cleanupDeletedWorkspaceMetadataLocked(canonical, item.ProjectID)
	s.logger.Info("storage", "已删除工程/产物目录",
		fmt.Sprintf("path=%s kind=%s freedBytes=%d files=%d", canonical, item.Kind, item.SizeBytes, item.FileCount))

	summary, err := s.scanWorkspaceStorageLocked()
	if err != nil {
		return errResp[WorkspaceStorageSummary](s.logger, "storage", err)
	}
	return okResp(summary)
}

func (s *Service) scanWorkspaceStorageLocked() (WorkspaceStorageSummary, error) {
	owned, err := s.ownedWorkspaceItemsLocked()
	if err != nil {
		return WorkspaceStorageSummary{}, err
	}
	items := make([]WorkspaceStorageItem, 0, len(owned))
	var total int64
	for _, item := range owned {
		items = append(items, item)
		total += item.SizeBytes
	}
	slices.SortFunc(items, func(a, b WorkspaceStorageItem) int {
		if a.SizeBytes != b.SizeBytes {
			if a.SizeBytes > b.SizeBytes {
				return -1
			}
			return 1
		}
		return strings.Compare(a.Path, b.Path)
	})
	var diskPtr *sysinfo.DiskSpaceInfo
	if ds, err := sysinfo.QueryDiskSpace(s.settingsMgr.Get().Paths.ProjectsDir); err == nil {
		diskPtr = &ds
	}
	return WorkspaceStorageSummary{
		TotalBytes: total,
		ItemCount:  len(items),
		Disk:       diskPtr,
		Items:      items,
	}, nil
}

func (s *Service) ownedWorkspaceItemsLocked() (map[string]WorkspaceStorageItem, error) {
	dirs, err := s.factoryProjectDirs()
	if err != nil {
		return nil, err
	}
	fbProjectByDir := s.fastbootProjectIDByDirLocked()
	// Also include fastboot project directories directly if present and matching allowlist.
	dataRoot, err := canonicalDir(s.dataRoot)
	if err != nil {
		return nil, err
	}
	candidates := make(map[string]string, len(dirs))
	addCandidate := func(dir string) {
		dir = sysinfo.ExpandLongPath(dir)
		if !filepath.IsAbs(dir) || !projectOutputName.MatchString(filepath.Base(dir)) {
			return
		}
		inside, relErr := filepath.Rel(dir, dataRoot)
		if relErr == nil && filepath.IsLocal(inside) {
			return
		}
		candidates[pathIdentity(dir)] = dir
	}
	for _, d := range dirs {
		addCandidate(d)
	}
	for _, meta := range fbProjectByDir {
		addCandidate(meta.dir)
	}

	existing := make(map[string]string, len(candidates))
	existingStat := make(map[string]os.FileInfo, len(candidates))
	for id, dir := range candidates {
		st, err := os.Lstat(dir)
		if err != nil || !st.IsDir() {
			continue
		}
		existing[id] = dir
		existingStat[id] = st
	}

	// Exclude nested child directories when their parent ROM/fastboot workspace is already owned,
	// avoiding double-counting storage usage or fragmenting unified workspaces.
	items := make(map[string]WorkspaceStorageItem, len(existing))
	for id, dir := range existing {
		nested := false
		for otherID, otherDir := range existing {
			if otherID != id && isStrictSubPath(dir, otherDir) {
				nested = true
				break
			}
		}
		if nested {
			continue
		}
		st := existingStat[id]
		sizeBytes, fileCount := measureDirUsage(dir)
		kind, label := classifyWorkspaceDir(filepath.Base(dir))
		var projID string
		if meta, ok := fbProjectByDir[id]; ok {
			projID = meta.id
		}
		items[id] = WorkspaceStorageItem{
			Path:      dir,
			Name:      filepath.Base(dir),
			Kind:      kind,
			KindLabel: label,
			SizeBytes: sizeBytes,
			FileCount: fileCount,
			ModTime:   st.ModTime().Format(time.RFC3339),
			ProjectID: projID,
		}
	}
	return items, nil
}

type fbDirMeta struct {
	id  string
	dir string
}

func (s *Service) fastbootProjectIDByDirLocked() map[string]fbDirMeta {
	result := make(map[string]fbDirMeta)
	recordsDir := filepath.Join(s.dataRoot, fastbootProjectsDir)
	entries, err := os.ReadDir(recordsDir)
	if err != nil {
		return result
	}
	for _, entry := range entries {
		if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".json") {
			continue
		}
		raw, err := os.ReadFile(filepath.Join(recordsDir, entry.Name()))
		if err != nil {
			continue
		}
		var rec fastbootProjectRecord
		if json.Unmarshal(raw, &rec) == nil && rec.ID != "" && rec.Directory != "" {
			if canon, err := canonicalDir(rec.Directory); err == nil {
				result[pathIdentity(canon)] = fbDirMeta{id: rec.ID, dir: canon}
			} else {
				result[pathIdentity(rec.Directory)] = fbDirMeta{id: rec.ID, dir: rec.Directory}
			}
		}
	}
	return result
}

func (s *Service) cleanupDeletedWorkspaceMetadataLocked(canonicalDirPath, fastbootProjID string) {
	targetKey := pathIdentity(canonicalDirPath)

	// 1. Remove project-outputs registration records equal to OR nested inside this deleted directory.
	s.removeProjectOutputRecord(canonicalDirPath)
	for _, outputsRoot := range []string{s.projectOutputsDir(), filepath.Join(s.dataRoot, "project-outputs")} {
		entries, err := os.ReadDir(outputsRoot)
		if err != nil {
			continue
		}
		for _, entry := range entries {
			if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".json") {
				continue
			}
			recPath := filepath.Join(outputsRoot, entry.Name())
			raw, err := os.ReadFile(recPath)
			if err != nil {
				continue
			}
			var dir string
			if json.Unmarshal(raw, &dir) == nil && dir != "" {
				if pathIdentity(dir) == targetKey || isStrictSubPath(dir, canonicalDirPath) {
					_ = os.Remove(recPath)
				}
			}
		}
	}

	// 2. Remove fastboot-projects record if this directory belonged to an imported fastboot project.
	if fastbootProjID != "" {
		_ = os.Remove(filepath.Join(s.dataRoot, fastbootProjectsDir, fastbootProjID+".json"))
	}

	// 3. Remove partition project-state entries pointing anywhere inside this deleted directory.
	for _, stateRoot := range []string{s.projectStateRoot(), filepath.Join(s.dataRoot, "project-state")} {
		states, err := os.ReadDir(stateRoot)
		if err != nil {
			continue
		}
		for _, state := range states {
			if !state.IsDir() {
				continue
			}
			stateDir := filepath.Join(stateRoot, state.Name())
			raw, err := os.ReadFile(filepath.Join(stateDir, partitionProjectFile))
			if err != nil {
				continue
			}
			var rec partitionProjectRecord
			if json.Unmarshal(raw, &rec) == nil && rec.WorkTree != "" {
				parent := filepath.Dir(filepath.Dir(rec.WorkTree))
				if pathIdentity(parent) == targetKey || isStrictSubPath(rec.WorkTree, canonicalDirPath) {
					_ = os.RemoveAll(stateDir)
				}
			}
		}
	}
}

type cachedDirUsage struct {
	dirModNano  int64
	childCount  int
	maxChildMod int64
	cachedAt    time.Time
	sizeBytes   int64
	fileCount   int
}

const workspaceStorageCacheTTL = 30 * time.Second

var (
	storageUsageCacheMu sync.RWMutex
	storageUsageCache   = make(map[string]cachedDirUsage)
)

func invalidateWorkspaceStorageCache(dir string) {
	if strings.TrimSpace(dir) == "" {
		return
	}
	key := pathIdentity(dir)
	storageUsageCacheMu.Lock()
	delete(storageUsageCache, key)
	storageUsageCacheMu.Unlock()
}

// ResetWorkspaceStorageCache clears all cached directory usage measurements.
func ResetWorkspaceStorageCache() {
	storageUsageCacheMu.Lock()
	clear(storageUsageCache)
	storageUsageCacheMu.Unlock()
}

func measureDirUsage(root string) (int64, int) {
	st, err := os.Stat(root)
	if err != nil || !st.IsDir() {
		invalidateWorkspaceStorageCache(root)
		return 0, 0
	}
	dirModNano := st.ModTime().UnixNano()

	var childCount int
	var maxChildMod int64
	if entries, rdErr := os.ReadDir(root); rdErr == nil {
		childCount = len(entries)
		for _, ent := range entries {
			if info, iErr := ent.Info(); iErr == nil {
				if mt := info.ModTime().UnixNano(); mt > maxChildMod {
					maxChildMod = mt
				}
			}
		}
	}

	key := pathIdentity(root)
	storageUsageCacheMu.RLock()
	cached, ok := storageUsageCache[key]
	storageUsageCacheMu.RUnlock()
	if ok &&
		time.Since(cached.cachedAt) < workspaceStorageCacheTTL &&
		cached.dirModNano == dirModNano &&
		cached.childCount == childCount &&
		cached.maxChildMod == maxChildMod {
		return cached.sizeBytes, cached.fileCount
	}

	var total int64
	var files int
	_ = filepath.WalkDir(root, func(_ string, d fs.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		if d.Type()&os.ModeSymlink != 0 {
			return nil
		}
		if d.IsDir() {
			return nil
		}
		info, err := d.Info()
		if err == nil && info.Mode().IsRegular() {
			total += info.Size()
			files++
		}
		return nil
	})

	storageUsageCacheMu.Lock()
	storageUsageCache[key] = cachedDirUsage{
		dirModNano:  dirModNano,
		childCount:  childCount,
		maxChildMod: maxChildMod,
		cachedAt:    time.Now(),
		sizeBytes:   total,
		fileCount:   files,
	}
	storageUsageCacheMu.Unlock()
	return total, files
}

func classifyWorkspaceDir(baseName string) (string, string) {
	hasPrefix := func(p string) bool {
		return strings.HasPrefix(baseName, p+"-") || strings.HasPrefix(baseName, p+"_")
	}
	switch {
	case hasPrefix("小米线刷包"), hasPrefix("线刷包解包"):
		return "fastboot_smart_unpack", "小米线刷包工作区"
	case hasPrefix("线刷包导入"):
		return "fastboot_project", "线刷包工程 / 提取镜像"
	case hasPrefix("线刷包回打包"):
		return "fastboot_repack", "线刷包回打包 (.tgz)"
	case hasPrefix("线刷包脚本包"):
		return "fastboot_script", "Fastboot 脚本包"
	case hasPrefix("分区解包"):
		return "partition_unpack", "单分区解包工程"
	case hasPrefix("镜像分段"):
		return "composite", "复合镜像分段导出"
	case hasPrefix("ext4-opcust"):
		return "ext4_layout", "保留布局 ext4 导出"
	case hasPrefix("EROFS"):
		return "erofs", "EROFS 验证实验"
	case hasPrefix("super-提取"):
		return "super_extract", "super 分区提取"
	case hasPrefix("super-批量提取"):
		return "super_extract_batch", "super 分区批量提取"
	case hasPrefix("super-重组"):
		return "super_repack", "super 镜像重组"
	case hasPrefix("AVB-重签"):
		return "avb_sign", "AVB 离线重签产物"
	case hasPrefix("精简模块"):
		return "debloat_module", "预装精简模块 (ZIP)"
	case hasPrefix("通用模块"):
		return "sysmodule_zip", "通用 Systemless 模块 (ZIP)"
	case hasPrefix("插件产物"):
		return "plugin_output", "插件任务产物"
	case hasPrefix("方案执行"):
		return "scheme_run", "方案管线执行产物"
	case hasPrefix("Root注入"):
		return "root_inject", "离线 Root 注入产物"
	case hasPrefix("GApps模块"):
		return "gapps_module", "离线 GApps 模块 (ZIP)"
	case hasPrefix("Payload解包"):
		return "payload_smart_unpack", "Payload 提取与智能解包"
	case hasPrefix("Payload远程解包"):
		return "payload_remote_smart_unpack", "远程 Payload 智能解包"
	case hasPrefix("Payload提取"):
		return "payload_extract", "OTA payload.bin 提取产物"
	case hasPrefix("Payload结构"):
		return "payload_structure", "payload.bin 结构生成（无签名）"
	case hasPrefix("Payload远程提取"):
		return "payload_remote_extract", "远程 OTA Payload 提取产物"
	case hasPrefix("Boot解包"):
		return "boot_unpack", "Boot / init_boot 解包工程"
	case hasPrefix("Boot回打包"):
		return "boot_repack", "Boot / init_boot 回打包产物"
	case hasPrefix("VendorBoot解包"):
		return "vendor_boot_unpack", "vendor_boot 解包工程"
	case hasPrefix("VendorBoot回打包"):
		return "vendor_boot_repack", "vendor_boot 回打包产物"
	case hasPrefix("sdat批量"):
		return "sdat_batch", "sdat 批量还原"
	case hasPrefix("sdat转换"):
		return "sdat_to_img", "sdat2img 还原镜像"
	case hasPrefix("sdat封装"):
		return "img_to_sdat", "img2sdat 封装产物"
	case hasPrefix("F2FS提取"):
		return "f2fs_extract", "F2FS 只读提取产物"
	default:
		return "workspace", "OmniForge 工作目录"
	}
}
