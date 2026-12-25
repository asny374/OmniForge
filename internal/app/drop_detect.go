package app

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"omniforge/internal/core/apperr"
	"omniforge/internal/core/avb"
	"omniforge/internal/core/bootimg"
	"omniforge/internal/core/f2fs"
	"omniforge/internal/core/imgengine"
	"omniforge/internal/core/payload"
	"omniforge/internal/core/sdat"
	"omniforge/internal/core/superimage"
)

// DroppedFileAction represents one suggested workflow action for a file/directory dropped onto the window.
type DroppedFileAction struct {
	ActionID string `json:"actionId"`
	Label    string `json:"label"`
	Primary  bool   `json:"primary,omitempty"`
}

// DroppedFileAnalysis summarizes smart offline detection results for a dropped file or directory.
type DroppedFileAnalysis struct {
	Path         string              `json:"path"`
	FileName     string              `json:"fileName"`
	IsDir        bool                `json:"isDir"`
	SizeBytes    int64               `json:"sizeBytes"`
	DetectedKind string              `json:"detectedKind"`
	PluginHint   string              `json:"pluginHint,omitempty"`
	Summary      string              `json:"summary"`
	Actions      []DroppedFileAction `json:"actions"`
}

func (s *Service) handleDroppedFiles(paths []string) {
	if len(paths) == 0 {
		return
	}
	var first string
	for _, p := range paths {
		if trimmed := strings.TrimSpace(p); trimmed != "" {
			first = trimmed
			break
		}
	}
	if first == "" {
		return
	}
	analysis, err := s.inspectDroppedPathInternal(first)
	if err != nil {
		s.logger.Warn("drop", apperr.ToPublic(err).Code, "拖入路径智能识别失败", fmt.Sprintf("path=%s err=%s", first, err.Error()))
		return
	}
	s.logger.Info("drop", fmt.Sprintf("已识别拖入对象: %s (%s)", analysis.FileName, analysis.DetectedKind),
		fmt.Sprintf("path=%s isDir=%t size=%d summary=%s", analysis.Path, analysis.IsDir, analysis.SizeBytes, analysis.Summary))
	s.emitEvent("omniforge:file-dropped", analysis)
}

// InspectDroppedPath inspects a local file or directory strictly read-only and recommends matching OmniForge actions.
func (s *Service) InspectDroppedPath(path string) Response[DroppedFileAnalysis] {
	s.workspaceMu.RLock()
	defer s.workspaceMu.RUnlock()
	analysis, err := s.inspectDroppedPathInternal(path)
	if err != nil {
		return errResp[DroppedFileAnalysis](s.logger, "drop", err)
	}
	return okResp(analysis)
}

func (s *Service) inspectDroppedPathInternal(rawPath string) (DroppedFileAnalysis, error) {
	trimmed := strings.TrimSpace(rawPath)
	if trimmed == "" {
		return DroppedFileAnalysis{}, apperr.New(apperr.CodeInvalidPath, "拖入的路径为空。", "")
	}
	cleanPath, err := filepath.Abs(filepath.Clean(trimmed))
	if err != nil {
		return DroppedFileAnalysis{}, apperr.Wrap(apperr.CodeInvalidPath, "无法解析拖入路径。", rawPath, err)
	}
	st, err := os.Stat(cleanPath)
	if err != nil {
		return DroppedFileAnalysis{}, apperr.Wrap(apperr.CodeFileNotFound, "无法访问拖入的文件或目录。", cleanPath, err)
	}

	base := filepath.Base(cleanPath)
	analysis := DroppedFileAnalysis{
		Path:         cleanPath,
		FileName:     base,
		IsDir:        st.IsDir(),
		SizeBytes:    st.Size(),
		DetectedKind: "unknown",
		Summary:      "未匹配到内置专用格式，可在对应工作区手动打开。",
		Actions:      []DroppedFileAction{},
	}

	if st.IsDir() {
		analysis.SizeBytes = 0
		if resolvedTree, ok := s.resolveWorkTreeDirectory(cleanPath); ok {
			analysis.Path = resolvedTree
			analysis.DetectedKind = "worktree_dir"
			if pathIdentity(resolvedTree) != pathIdentity(cleanPath) {
				analysis.Summary = fmt.Sprintf("已解包分区工作目录（已自动定位至 work/%s）", filepath.Base(resolvedTree))
			} else {
				analysis.Summary = "已解包分区工作目录（检测到 context.yaml 上下文）"
			}
			analysis.Actions = []DroppedFileAction{
				{ActionID: "repack_worktree", Label: "回打包 / 跨文件系统转换", Primary: true},
				{ActionID: "prop_edit", Label: "编辑属性 (.prop)"},
				{ActionID: "debloat_scan", Label: "扫描预装应用精简"},
				{ActionID: "sysmodule_diff", Label: "导出通用 Systemless 模块"},
			}
			return analysis, nil
		}
		if fi, fErr := os.Stat(filepath.Join(cleanPath, bootimg.VendorBootMetaFileName)); fErr == nil && !fi.IsDir() {
			analysis.DetectedKind = "vendor_boot_workdir"
			analysis.Summary = "已解包 vendor_boot 工作目录（含 vendor-boot-meta.json）"
			analysis.Actions = []DroppedFileAction{
				{ActionID: "vendor_boot_unpack", Label: "打开 vendor_boot 与 fstab 修补", Primary: true},
			}
			return analysis, nil
		}
		if fi, fErr := os.Stat(filepath.Join(cleanPath, "boot-meta.json")); fErr == nil && !fi.IsDir() {
			analysis.DetectedKind = "boot_workdir"
			analysis.Summary = "已解包 Boot / init_boot 工作目录（含 boot-meta.json）"
			analysis.Actions = []DroppedFileAction{
				{ActionID: "boot_unpack", Label: "打开 Boot 回打包工程", Primary: true},
			}
			return analysis, nil
		}
		analysis.DetectedKind = "directory"
		analysis.Summary = "普通目录（未检测到 context.yaml 分区上下文）"
		return analysis, nil
	}

	lower := strings.ToLower(base)

	// 1. Xiaomi fastboot .tgz / .tar.gz
	if strings.HasSuffix(lower, ".tgz") || strings.HasSuffix(lower, ".tar.gz") {
		analysis.DetectedKind = "xiaomi_tgz"
		analysis.Summary = "小米 Fastboot 线刷压缩包 (.tgz / .tar.gz)"
		analysis.Actions = []DroppedFileAction{
			{ActionID: "fastboot_preview", Label: "预览并导入小米线刷包", Primary: true},
		}
		return analysis, nil
	}

	// 2. Block-based OTA standalone files (.transfer.list / .new.dat / .new.dat.br)
	if strings.HasSuffix(lower, ".transfer.list") || strings.HasSuffix(lower, ".new.dat") || strings.HasSuffix(lower, ".new.dat.br") {
		analysis.DetectedKind = "sdat_transfer"
		analysis.Summary = "Android 块级 OTA 分区文件（sdat2img）"
		analysis.Actions = []DroppedFileAction{
			{ActionID: "sdat_inspect", Label: "解析并还原为原始 .img (sdat2img)", Primary: true},
		}
		return analysis, nil
	}

	// 3. Vendor proprietary archive formats
	if strings.HasSuffix(lower, ".tar.md5") || strings.HasSuffix(lower, ".app") ||
		strings.HasSuffix(lower, ".ofp") || strings.HasSuffix(lower, ".ops") || strings.HasSuffix(lower, ".ozip") {
		analysis.DetectedKind = "vendor_plugin"
		switch {
		case strings.HasSuffix(lower, ".tar.md5"):
			analysis.PluginHint = "samsung-odin"
		case strings.HasSuffix(lower, ".app"):
			analysis.PluginHint = "huawei-updateapp"
		default:
			analysis.PluginHint = "oppo-ofp"
		}
		analysis.Summary = "厂商专用固件封装格式（支持通过厂商插件处理）"
		analysis.Actions = []DroppedFileAction{
			{ActionID: "plugin_input", Label: "交给厂商插件解析", Primary: true},
		}
		return analysis, nil
	}

	// 4. ZIP container: OTA payload.bin -> sdat block OTA -> vendor plugin fallback
	if strings.HasSuffix(lower, ".zip") {
		if insp, pErr := payload.Inspect(context.Background(), cleanPath); pErr == nil && insp != nil {
			analysis.DetectedKind = "ota_zip_payload"
			analysis.Summary = fmt.Sprintf("A/B OTA 卡刷包 ZIP（内含 payload.bin，共 %d 个分区）", len(insp.Partitions))
			analysis.Actions = []DroppedFileAction{
				{ActionID: "payload_inspect", Label: "解析 / 提取 payload.bin 分区", Primary: true},
			}
			return analysis, nil
		}
		if parts, sErr := sdat.InspectZipSdatPartitions(cleanPath); sErr == nil && len(parts) > 0 {
			analysis.DetectedKind = "ota_zip_sdat"
			analysis.Summary = fmt.Sprintf("块级 Recovery OTA ZIP（发现 %d 个 sdat 分区：%s）", len(parts), strings.Join(parts, ", "))
			analysis.Actions = []DroppedFileAction{
				{ActionID: "sdat_inspect", Label: "使用 sdat2img 提取原始分区镜像", Primary: true},
			}
			return analysis, nil
		}
		analysis.DetectedKind = "vendor_plugin"
		analysis.Summary = "ZIP 固件压缩包（未检测到 payload.bin 或 sdat，可交由厂商插件识别）"
		analysis.Actions = []DroppedFileAction{
			{ActionID: "plugin_input", Label: "使用厂商插件处理", Primary: true},
		}
		return analysis, nil
	}

	// 5. Standalone payload.bin (CrAU magic)
	if strings.HasSuffix(lower, ".bin") {
		if hasMagicAt(cleanPath, 0, []byte(payload.PayloadMagic)) {
			summary := "A/B OTA payload.bin 文件（CrAU 魔数）"
			if insp, pErr := payload.Inspect(context.Background(), cleanPath); pErr == nil && insp != nil {
				summary = fmt.Sprintf("A/B OTA payload.bin（v%d，共 %d 个分区）", insp.FormatVersion, len(insp.Partitions))
			}
			analysis.DetectedKind = "payload_bin"
			analysis.Summary = summary
			analysis.Actions = []DroppedFileAction{
				{ActionID: "payload_inspect", Label: "解析 / 提取 payload.bin 分区", Primary: true},
			}
			return analysis, nil
		}
		// Fall through to raw image probe in case user dropped a .bin partition image.
	}

	// 6. Partition / boot / super / f2fs / vbmeta images (.img / .raw / .erofs / fallback .bin)
	if strings.HasSuffix(lower, ".img") || strings.HasSuffix(lower, ".raw") || strings.HasSuffix(lower, ".erofs") || strings.HasSuffix(lower, ".bin") {
		if bootimg.IsVendorBoot(cleanPath) {
			summary := "Android vendor_boot 镜像（VNDRBOOT）"
			if pv, vErr := bootimg.ParseVendorBootFile(cleanPath); vErr == nil && pv != nil {
				summary = fmt.Sprintf("Android vendor_boot v%d 镜像（页大小 %d，Ramdisk 片段 %d 个）",
					pv.Info.HeaderVersion, pv.Info.PageSize, max(1, len(pv.Info.RamdiskFragments)))
			}
			analysis.DetectedKind = "vendor_boot_img"
			analysis.Summary = summary
			analysis.Actions = []DroppedFileAction{
				{ActionID: "vendor_boot_unpack", Label: "解包 vendor_boot 与修补 fstab", Primary: true},
			}
			return analysis, nil
		}

		if pb, bErr := bootimg.ParseFile(cleanPath); bErr == nil && pb != nil {
			analysis.DetectedKind = "boot_img"
			analysis.Summary = fmt.Sprintf("Android Boot / init_boot v%d 镜像（内核 %d B，Ramdisk %d B）",
				pb.Info.HeaderVersion, pb.Info.KernelSize, pb.Info.RamdiskSize)
			analysis.Actions = []DroppedFileAction{
				{ActionID: "boot_unpack", Label: "解包 Boot / init_boot 镜像", Primary: true},
				{ActionID: "root_inject", Label: "离线 Root 注入 (Magisk / KSU / APatch)"},
				{ActionID: "avb_inspect", Label: "AVB 签名与结构体检"},
			}
			return analysis, nil
		}

		if sup, sErr := superimage.Open(context.Background(), cleanPath, 0); sErr == nil && sup != nil {
			partCount := len(sup.Layout.Partitions)
			sparseTag := "Raw"
			if sup.Layout.Sparse {
				sparseTag = "Sparse"
			}
			_ = sup.Close()
			analysis.DetectedKind = "super_img"
			analysis.Summary = fmt.Sprintf("Android 动态分区 super.img（%s，共 %d 个逻辑分区）", sparseTag, partCount)
			analysis.Actions = []DroppedFileAction{
				{ActionID: "super_preview", Label: "预览 / 拆解 / 重组 super 镜像", Primary: true},
			}
			return analysis, nil
		}

		if f2fs.IsF2FSFile(cleanPath) {
			summary := "F2FS 文件系统分区镜像（支持纯 Go 无 Root 只读提取）"
			if info, fErr := f2fs.InspectF2FS(cleanPath); fErr == nil {
				if info.VolumeLabel != "" {
					summary = fmt.Sprintf("F2FS 文件系统镜像（卷标 %s，块大小 %d B）", info.VolumeLabel, info.BlockSize)
				} else {
					summary = fmt.Sprintf("F2FS 文件系统镜像（%d 块，块大小 %d B）", info.BlockCount, info.BlockSize)
				}
			}
			analysis.DetectedKind = "f2fs_img"
			analysis.Summary = summary
			analysis.Actions = []DroppedFileAction{
				{ActionID: "f2fs_extract", Label: "只读提取 F2FS 文件内容", Primary: true},
			}
			return analysis, nil
		}

		if sum, iErr := imgengine.InspectImage(cleanPath); iErr == nil {
			fsType := strings.ToLower(strings.TrimSpace(sum.Filesystem))
			if fsType == "ext4" || fsType == "erofs" {
				kind := fsType + "_img"
				sparseLabel := "Raw"
				if sum.IsSparse {
					sparseLabel = "Sparse"
				}
				analysis.DetectedKind = kind
				analysis.Summary = fmt.Sprintf("%s 分区镜像（%s，逻辑体积 %d 字节）", strings.ToUpper(fsType), sparseLabel, sum.LogicalBytes)
				analysis.Actions = []DroppedFileAction{
					{ActionID: "partition_unpack", Label: "解包分区镜像", Primary: true},
					{ActionID: "browse_partition", Label: "只读浏览分区内容"},
					{ActionID: "avb_inspect", Label: "AVB 签名与结构体检"},
				}
				return analysis, nil
			}
		}

		if avbInfo, aErr := avb.InspectImage(context.Background(), cleanPath); aErr == nil && avbInfo.Kind != "none" {
			analysis.DetectedKind = "vbmeta_img"
			analysis.Summary = fmt.Sprintf("AVB / vbmeta 验证镜像（类型：%s）", avbInfo.Kind)
			analysis.Actions = []DroppedFileAction{
				{ActionID: "avb_inspect", Label: "检查 / 重签 AVB vbmeta", Primary: true},
			}
			return analysis, nil
		}
	}

	return analysis, nil
}

func (s *Service) resolveWorkTreeDirectory(dir string) (string, bool) {
	if proj, err := s.resolvePartitionProject(dir); err == nil {
		return proj.WorkTree, true
	}
	if len(dir) > 4 && strings.EqualFold(dir[len(dir)-4:], ".ctx") {
		sibling := dir[:len(dir)-4]
		if proj, err := s.resolvePartitionProject(sibling); err == nil {
			return proj.WorkTree, true
		}
		if st, sErr := os.Stat(sibling); sErr == nil && st.IsDir() {
			if fi, fErr := os.Stat(filepath.Join(dir, "context.yaml")); fErr == nil && !fi.IsDir() {
				return sibling, true
			}
		}
	}
	workDir := filepath.Join(dir, "work")
	if entries, err := os.ReadDir(workDir); err == nil {
		for _, entry := range entries {
			if !entry.IsDir() || strings.HasSuffix(strings.ToLower(entry.Name()), ".ctx") {
				continue
			}
			cand := filepath.Join(workDir, entry.Name())
			if proj, err := s.resolvePartitionProject(cand); err == nil {
				return proj.WorkTree, true
			}
			if fi, fErr := os.Stat(filepath.Join(cand+".ctx", "context.yaml")); fErr == nil && !fi.IsDir() {
				return cand, true
			}
		}
	}
	if fi, err := os.Stat(filepath.Join(dir+".ctx", "context.yaml")); err == nil && !fi.IsDir() {
		return dir, true
	}
	if fi, err := os.Stat(filepath.Join(dir, "context.yaml")); err == nil && !fi.IsDir() {
		return dir, true
	}
	return "", false
}

func hasMagicAt(path string, offset int64, magic []byte) bool {
	f, err := os.Open(filepath.Clean(path))
	if err != nil {
		return false
	}
	defer f.Close()
	buf := make([]byte, len(magic))
	n, err := f.ReadAt(buf, offset)
	if err != nil || n != len(magic) {
		return false
	}
	for i := range magic {
		if buf[i] != magic[i] {
			return false
		}
	}
	return true
}
