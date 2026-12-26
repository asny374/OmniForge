package app

import (
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"
	"unicode"

	"omniforge/internal/core/rommeta"
)

const (
	internalDataDir    = ".internal"
	workspaceGuideFile = "00-目录说明.txt"

	wsDirRawImages    = "01-原始镜像"
	wsDirSuperLogical = "02-Super逻辑镜像"
	wsDirPartitions   = "03-已解包分区"
	wsDirKernelBoot   = "04-内核与引导"
	wsDirF2FS         = "05-F2FS只读提取"
)

// EnsureInternalDataDir creates <dataRoot>/.internal/<parts...> and marks .internal as hidden on Windows.
func EnsureInternalDataDir(dataRoot string, parts ...string) (string, error) {
	internalRoot := filepath.Join(filepath.Clean(dataRoot), internalDataDir)
	elems := make([]string, 0, len(parts)+1)
	elems = append(elems, internalRoot)
	elems = append(elems, parts...)
	target := filepath.Join(elems...)
	if err := os.MkdirAll(target, 0o755); err != nil {
		return "", err
	}
	hideDirOnPlatform(internalRoot)
	return target, nil
}

func (s *Service) internalRoot() string {
	return filepath.Join(s.dataRoot, internalDataDir)
}

func (s *Service) ensureInternalDir(parts ...string) (string, error) {
	return EnsureInternalDataDir(s.dataRoot, parts...)
}

func (s *Service) projectOutputsDir() string {
	return filepath.Join(s.dataRoot, internalDataDir, "project-outputs")
}

func (s *Service) projectStateRoot() string {
	return filepath.Join(s.dataRoot, internalDataDir, "project-state")
}

func (s *Service) removeProjectOutputRecord(dir string) {
	name := projectOutputRecordName(dir)
	_ = os.Remove(filepath.Join(s.projectOutputsDir(), name))
	_ = os.Remove(filepath.Join(s.dataRoot, "project-outputs", name))
}

func (s *Service) migrateLegacyInternalDirs() {
	if _, err := s.ensureInternalDir(); err != nil && s.logger != nil {
		s.logger.Debug("workspace", "初始化内部隐藏目录失败", err.Error())
	}

	// 1. Migrate legacy top-level project-outputs into .internal/project-outputs
	legacyOutputs := filepath.Join(s.dataRoot, "project-outputs")
	if info, err := os.Lstat(legacyOutputs); err == nil && info.IsDir() {
		if dst, dErr := s.ensureInternalDir("project-outputs"); dErr == nil {
			if migrated := migrateDirContents(legacyOutputs, dst); migrated {
				_ = os.RemoveAll(legacyOutputs)
			} else {
				_ = os.Remove(legacyOutputs)
			}
		}
	}

	// 2. Migrate legacy top-level project-state into .internal/project-state
	legacyState := filepath.Join(s.dataRoot, "project-state")
	if info, err := os.Lstat(legacyState); err == nil && info.IsDir() {
		if dst, dErr := s.ensureInternalDir("project-state"); dErr == nil {
			if migrated := migrateDirContents(legacyState, dst); migrated {
				_ = os.RemoveAll(legacyState)
			} else {
				_ = os.Remove(legacyState)
			}
		}
	}

	// 3. Migrate legacy top-level tools_runtime into .internal/tools_runtime
	legacyToolsRuntime := filepath.Join(s.dataRoot, "tools_runtime")
	newToolsRuntime := filepath.Join(s.dataRoot, internalDataDir, "tools_runtime")
	if info, err := os.Lstat(legacyToolsRuntime); err == nil && info.IsDir() {
		if dst, dErr := s.ensureInternalDir("tools_runtime"); dErr == nil {
			if migrated := migrateDirContents(legacyToolsRuntime, dst); migrated {
				_ = os.RemoveAll(legacyToolsRuntime)
			} else {
				_ = os.Remove(legacyToolsRuntime)
			}
		}
	}
	if s.settingsMgr != nil {
		cfg := s.settingsMgr.Get()
		if pathIdentity(cfg.Paths.ToolsWorkDir) == pathIdentity(legacyToolsRuntime) {
			cfg.Paths.ToolsWorkDir = newToolsRuntime
			if _, err := s.settingsMgr.Update(cfg); err != nil && s.logger != nil {
				s.logger.Debug("workspace", "迁移 tools_runtime 配置路径失败", err.Error())
			}
		}
	}

	// 4. Remove legacy top-level webview2 (the desktop shell now uses .internal/webview2)
	legacyWebView := filepath.Join(s.dataRoot, "webview2")
	if _, err := os.Lstat(legacyWebView); err == nil {
		_ = os.RemoveAll(legacyWebView)
	}

	writeDataRootGuide(s.dataRoot)
}

// migrateDirContents moves or copies entries from srcDir into dstDir, returning true if every entry
// was successfully migrated (or already existed in dstDir) so srcDir can be safely removed.
func migrateDirContents(srcDir, dstDir string) bool {
	entries, err := os.ReadDir(srcDir)
	if err != nil {
		return false
	}
	allOK := true
	for _, entry := range entries {
		srcPath := filepath.Join(srcDir, entry.Name())
		dstPath := filepath.Join(dstDir, entry.Name())
		if _, statErr := os.Lstat(dstPath); os.IsNotExist(statErr) {
			if err := os.Rename(srcPath, dstPath); err == nil {
				continue
			}
			if entry.IsDir() {
				if err := copyInternalDirRecursive(srcPath, dstPath); err != nil {
					allOK = false
					continue
				}
				_ = os.RemoveAll(srcPath)
			} else {
				if err := copyInternalFileAtomic(srcPath, dstPath); err != nil {
					allOK = false
					continue
				}
				_ = os.Remove(srcPath)
			}
			continue
		}
		// Destination already exists: merge subdirectories recursively, keep newer destination file.
		if entry.IsDir() {
			if migrateDirContents(srcPath, dstPath) {
				_ = os.RemoveAll(srcPath)
			} else {
				allOK = false
			}
		} else {
			_ = os.Remove(srcPath)
		}
	}
	return allOK
}

func copyInternalDirRecursive(srcDir, dstDir string) error {
	if err := os.MkdirAll(dstDir, 0o755); err != nil {
		return err
	}
	entries, err := os.ReadDir(srcDir)
	if err != nil {
		return err
	}
	for _, entry := range entries {
		srcPath := filepath.Join(srcDir, entry.Name())
		dstPath := filepath.Join(dstDir, entry.Name())
		if entry.IsDir() {
			if err := copyInternalDirRecursive(srcPath, dstPath); err != nil {
				return err
			}
		} else if entry.Type().IsRegular() {
			if _, statErr := os.Lstat(dstPath); os.IsNotExist(statErr) {
				if err := copyInternalFileAtomic(srcPath, dstPath); err != nil {
					return err
				}
			}
		}
	}
	return nil
}

func copyInternalFileAtomic(srcPath, dstPath string) error {
	in, err := os.Open(srcPath)
	if err != nil {
		return err
	}
	defer in.Close()

	info, err := in.Stat()
	if err != nil {
		return err
	}
	mode := info.Mode().Perm()
	if mode == 0 {
		mode = 0o644
	}
	out, err := os.OpenFile(dstPath, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, mode)
	if err != nil {
		return err
	}
	_, copyErr := io.Copy(out, in)
	closeErr := out.Close()
	if copyErr != nil {
		_ = os.Remove(dstPath)
		return copyErr
	}
	if closeErr != nil {
		_ = os.Remove(dstPath)
		return closeErr
	}
	return nil
}

func writeDataRootGuide(dataRoot string) {
	const content = `OmniForge 数据目录说明
=====================

本目录存放 OmniForge 的用户工程、日志、配置与方案：

- projects\        解包与改包工程（线刷包、Payload、分区镜像、Boot 等所有输出）
- porting-boards\  可视化移植看板与配方数据 (JSON)
- logs\            程序运行日志与诊断记录
- config\          全局设置文件 (settings.yaml)
- plugins\         厂商插件目录
- schemes\         自动化改包方案 (YAML)

注：程序内部状态索引、工具运行缓存与 WebView2 缓存统一保存在隐藏目录 .internal\ 中，日常改包无需手动操作。
`
	guidePath := filepath.Join(dataRoot, workspaceGuideFile)
	_ = os.WriteFile(guidePath, []byte(content), 0o644)
}

var windowsReservedNames = map[string]bool{
	"CON": true, "PRN": true, "AUX": true, "NUL": true,
	"COM1": true, "COM2": true, "COM3": true, "COM4": true, "COM5": true,
	"COM6": true, "COM7": true, "COM8": true, "COM9": true,
	"LPT1": true, "LPT2": true, "LPT3": true, "LPT4": true, "LPT5": true,
	"LPT6": true, "LPT7": true, "LPT8": true, "LPT9": true,
}

func stripKnownArchiveOrImageExt(name string) string {
	s := strings.TrimSpace(name)
	for {
		lower := strings.ToLower(s)
		trimmed := false
		for _, ext := range []string{".tar.gz", ".new.dat.br", ".new.dat", ".transfer.list", ".tgz", ".zip", ".img", ".bin", ".erofs", ".raw", ".br", ".lz4", ".xz"} {
			if strings.HasSuffix(lower, ext) && len(s) > len(ext) {
				s = s[:len(s)-len(ext)]
				trimmed = true
				break
			}
		}
		if !trimmed {
			break
		}
	}
	return s
}

func sanitizeWorkspaceLabel(raw string, maxRunes int) string {
	s := stripKnownArchiveOrImageExt(raw)
	if s == "" {
		return ""
	}
	var b strings.Builder
	prevSep := false
	for _, r := range s {
		switch {
		case unicode.IsLetter(r) || unicode.IsDigit(r):
			b.WriteRune(r)
			prevSep = false
		case r == '_' || r == '-' || r == '.':
			if r == '_' {
				if !prevSep && b.Len() > 0 {
					b.WriteRune('_')
					prevSep = true
				}
			} else {
				b.WriteRune(r)
				prevSep = false
			}
		default:
			if !prevSep && b.Len() > 0 {
				b.WriteRune('_')
				prevSep = true
			}
		}
	}
	cleaned := strings.Trim(b.String(), "_-. ")
	for strings.Contains(cleaned, "..") {
		cleaned = strings.ReplaceAll(cleaned, "..", ".")
	}
	cleaned = strings.Trim(cleaned, "_-. ")
	if maxRunes > 0 {
		runes := []rune(cleaned)
		if len(runes) > maxRunes {
			cleaned = strings.Trim(string(runes[:maxRunes]), "_-. ")
		}
	}
	if cleaned == "" || cleaned == "." || cleaned == ".." {
		return ""
	}
	baseUpper := strings.ToUpper(strings.SplitN(cleaned, ".", 2)[0])
	if windowsReservedNames[baseUpper] {
		cleaned = "dir_" + cleaned
	}
	return cleaned
}

func createReadableDir(parent, prefix, label string) (string, error) {
	if err := os.MkdirAll(parent, 0o755); err != nil {
		return "", err
	}
	cleanPrefix := sanitizeWorkspaceLabel(prefix, 32)
	if cleanPrefix == "" {
		cleanPrefix = "工作目录"
	}
	cleanLabel := sanitizeWorkspaceLabel(label, 42)
	ts := time.Now().Format("20060102-150405")
	base := cleanPrefix + "_" + ts
	if cleanLabel != "" {
		base = cleanPrefix + "_" + cleanLabel + "_" + ts
	}
	return mkdirUniqueAtomic(parent, base)
}

func createNamedSubDir(parent, name string) (string, error) {
	if err := os.MkdirAll(parent, 0o755); err != nil {
		return "", err
	}
	clean := sanitizeWorkspaceLabel(name, 48)
	if clean == "" {
		clean = "item"
	}
	return mkdirUniqueAtomic(parent, clean)
}

func mkdirUniqueAtomic(parent, base string) (string, error) {
	candidate := filepath.Join(parent, base)
	if err := os.Mkdir(candidate, 0o755); err == nil {
		return candidate, nil
	} else if !os.IsExist(err) {
		return "", err
	}
	for i := 2; i <= 1000; i++ {
		candidate = filepath.Join(parent, fmt.Sprintf("%s_%d", base, i))
		if err := os.Mkdir(candidate, 0o755); err == nil {
			return candidate, nil
		} else if !os.IsExist(err) {
			return "", err
		}
	}
	return "", fmt.Errorf("unable to allocate unique directory under %s for %s", parent, base)
}

func romWorkspaceLabel(sourcePath string) string {
	trimmed := strings.TrimSpace(sourcePath)
	if trimmed == "" {
		return ""
	}
	// Strip query/fragment if URL
	inspectTarget := trimmed
	if idx := strings.IndexAny(inspectTarget, "?#"); idx >= 0 {
		inspectTarget = inspectTarget[:idx]
	}
	info := rommeta.Inspect(inspectTarget)
	if info.Recognized {
		ver := info.Version
		if info.VersionCode != "" {
			ver = strings.TrimSuffix(ver, "."+info.VersionCode)
		}
		switch {
		case info.ModelCode != "" && ver != "":
			return sanitizeWorkspaceLabel(info.ModelCode+"_"+ver, 36)
		case info.ModelCode != "":
			return sanitizeWorkspaceLabel(info.ModelCode, 36)
		case ver != "":
			return sanitizeWorkspaceLabel(ver, 36)
		}
	}
	base := inspectTarget
	if strings.Contains(base, "://") {
		if slash := strings.LastIndex(base, "/"); slash >= 0 && slash+1 < len(base) {
			base = base[slash+1:]
		}
	} else {
		base = filepath.Base(base)
	}
	return sanitizeWorkspaceLabel(base, 36)
}

func inferPartitionLabelFromSource(sourcePath string) string {
	base := filepath.Base(strings.TrimSpace(sourcePath))
	return sanitizeWorkspaceLabel(base, 42)
}

func friendlyWorkspaceProjectName(projectDir string) string {
	clean := filepath.Clean(projectDir)
	base := filepath.Base(clean)
	parent := filepath.Dir(clean)
	parentBase := filepath.Base(parent)
	if parentBase == wsDirPartitions || parentBase == wsDirKernelBoot || parentBase == wsDirF2FS {
		wsName := filepath.Base(filepath.Dir(parent))
		if wsName != "" && wsName != "." && wsName != string(filepath.Separator) {
			return wsName + " / " + base
		}
	}
	return base
}

func isStrictSubPath(child, parent string) bool {
	childID := pathIdentity(child)
	parentID := pathIdentity(parent)
	if childID == "" || parentID == "" || childID == parentID {
		return false
	}
	rel, err := filepath.Rel(parentID, childID)
	if err != nil {
		return false
	}
	return rel != "." && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}

func formatHumanBytes(b int64) string {
	const (
		kib = 1024
		mib = 1024 * kib
		gib = 1024 * mib
	)
	switch {
	case b >= gib:
		return fmt.Sprintf("%.2f GiB", float64(b)/float64(gib))
	case b >= mib:
		return fmt.Sprintf("%.2f MiB", float64(b)/float64(mib))
	case b >= kib:
		return fmt.Sprintf("%.1f KiB", float64(b)/float64(kib))
	default:
		return fmt.Sprintf("%d B", b)
	}
}

func smartRoleLabel(role string) string {
	switch role {
	case "filesystem":
		return "文件系统分区"
	case "super":
		return "Super 动态分区容器"
	case "boot":
		return "Boot / init_boot 内核镜像"
	case "vendor_boot":
		return "vendor_boot 厂商引导"
	case "f2fs":
		return "F2FS 只读提取"
	case "vbmeta":
		return "AVB vbmeta 校验头"
	default:
		return "底层二进制固件"
	}
}

func smartStatusLabel(status string) string {
	switch status {
	case "unpacked":
		return "已解包"
	case "extracted_only":
		return "保留原镜像"
	case "skipped":
		return "已跳过"
	case "failed":
		return "失败"
	default:
		return status
	}
}

func writeWorkspaceGuide(workspaceDir string, res SmartUnpackResult) {
	if strings.TrimSpace(workspaceDir) == "" {
		return
	}
	var b strings.Builder
	b.WriteString("OmniForge 解包工作区目录说明\n")
	b.WriteString("============================\n")
	b.WriteString(fmt.Sprintf("来源 ROM / 包 : %s\n", res.SourceLabel))
	b.WriteString(fmt.Sprintf("生成时间      : %s\n", time.Now().Format("2006-01-02 15:04:05")))
	b.WriteString(fmt.Sprintf("处理汇总      : 共 %d 项（已解包 %d / 仅保留原镜像 %d / 失败 %d）\n\n",
		res.Total, res.UnpackedCount, res.ExtractedCount, res.FailedCount))

	b.WriteString("目录结构说明\n")
	b.WriteString("------------\n")
	b.WriteString(fmt.Sprintf("- %s\\      从原包提取的原始 .img 分区镜像\n", wsDirRawImages))
	b.WriteString(fmt.Sprintf("- %s\\  从 super.img 穿透提取出的逻辑分区镜像（若包含并开启穿透）\n", wsDirSuperLogical))
	b.WriteString(fmt.Sprintf("- %s\\    已解包的 EROFS / ext4 文件系统（位于 <分区名>\\work\\<分区名>\\，可直接编辑改包）\n", wsDirPartitions))
	b.WriteString(fmt.Sprintf("- %s\\    已解包的 boot / init_boot / vendor_boot（含 Ramdisk 与 fstab）\n", wsDirKernelBoot))
	b.WriteString(fmt.Sprintf("- %s\\  F2FS 只读提取文件（若包含 F2FS 分区）\n\n", wsDirF2FS))

	b.WriteString("分区明细清单\n")
	b.WriteString("------------\n")
	for _, it := range res.Items {
		targetPath := it.WorkDir
		if targetPath == "" {
			targetPath = it.SourcePath
		}
		relPath := targetPath
		if targetPath != "" {
			if r, err := filepath.Rel(workspaceDir, targetPath); err == nil && r != "" {
				relPath = r
			}
		}
		fsText := it.Filesystem
		if fsText == "" {
			fsText = "-"
		}
		line := fmt.Sprintf("[%s] %s | 类型: %s | 文件系统: %s | 体积: %s",
			smartStatusLabel(it.Status), it.SourceName, smartRoleLabel(it.Role), fsText, formatHumanBytes(it.SizeBytes))
		if it.FileCount > 0 {
			line += fmt.Sprintf(" | 文件数: %d", it.FileCount)
		}
		if relPath != "" {
			line += fmt.Sprintf(" | 路径: %s", relPath)
		}
		if it.Status == "failed" && it.Message != "" {
			line += fmt.Sprintf(" | 原因: %s", it.Message)
		}
		b.WriteString(line + "\n")
	}

	_ = os.WriteFile(filepath.Join(workspaceDir, workspaceGuideFile), []byte(b.String()), 0o644)
}
