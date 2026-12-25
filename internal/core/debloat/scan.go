package debloat

import (
	"context"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"omniforge/internal/core/apperr"
)

// AppItem describes one preinstalled Android app directory discovered inside an unpacked worktree.
type AppItem struct {
	RelPath         string `json:"relPath" yaml:"rel_path"`
	DirName         string `json:"dirName" yaml:"dir_name"`
	Category        string `json:"category" yaml:"category"` // priv-app | app | data-app
	APKPath         string `json:"apkPath" yaml:"apk_path"`
	APKCount        int    `json:"apkCount" yaml:"apk_count"`
	PackageName     string `json:"packageName,omitempty" yaml:"package_name,omitempty"`
	VersionName     string `json:"versionName,omitempty" yaml:"version_name,omitempty"`
	VersionCode     string `json:"versionCode,omitempty" yaml:"version_code,omitempty"`
	SizeBytes       int64  `json:"sizeBytes" yaml:"size_bytes"`
	FileCount       int    `json:"fileCount" yaml:"file_count"`
	RiskLevel       string   `json:"riskLevel" yaml:"risk_level"` // high | low | unknown
	RiskReason      string   `json:"riskReason" yaml:"risk_reason"`
	SystemMountPath string   `json:"systemMountPath" yaml:"system_mount_path"`
	DisplayName     string   `json:"displayName,omitempty" yaml:"display_name,omitempty"`
	Ecosystem       string   `json:"ecosystem,omitempty" yaml:"ecosystem,omitempty"`
	RemovalSafety   string   `json:"removalSafety,omitempty" yaml:"removal_safety,omitempty"`
	DescriptionZh   string   `json:"descriptionZh,omitempty" yaml:"description_zh,omitempty"`
	ImpactWarningZh string   `json:"impactWarningZh,omitempty" yaml:"impact_warning_zh,omitempty"`
	Dependencies    []string `json:"dependencies,omitempty" yaml:"dependencies,omitempty"`
}

// ScanResult is the read-only inventory of preinstalled apps inside a worktree.
type ScanResult struct {
	WorkTree   string    `json:"workTree"`
	Partition  string    `json:"partition"`
	ScannedAt  string    `json:"scannedAt"`
	TotalApps  int       `json:"totalApps"`
	TotalBytes int64     `json:"totalBytes"`
	Apps       []AppItem `json:"apps"`
}

var recognizedContainerParents = map[string]bool{
	"":                true,
	"system":          true,
	"product":         true,
	"system_ext":      true,
	"vendor":          true,
	"cust":            true,
	"odm":             true,
	"mi_ext":          true,
	"mi_ext/product":  true,
	"system/product":  true,
	"system/vendor":   true,
	"system/system_ext": true,
	"system/odm":      true,
	"system/mi_ext":   true,
	"system/mi_ext/product": true,
}

var appCategoryNames = map[string]bool{
	"app":      true,
	"priv-app": true,
	"data-app": true,
}

var highRiskPackages = map[string]bool{
	"android":                                 true,
	"com.android.systemui":                    true,
	"com.android.settings":                    true,
	"com.android.phone":                       true,
	"com.android.server.telecom":              true,
	"com.android.providers.settings":          true,
	"com.android.providers.media":             true,
	"com.android.providers.media.module":      true,
	"com.android.packageinstaller":            true,
	"com.google.android.packageinstaller":     true,
	"com.android.permissioncontroller":        true,
	"com.google.android.permissioncontroller": true,
	"com.android.shell":                       true,
	"com.android.keychain":                    true,
	"com.android.webview":                     true,
	"com.google.android.webview":              true,
	"com.android.documentsui":                 true,
	"com.google.android.documentsui":          true,
	"com.android.externalstorage":             true,
	"com.miui.securitycenter":                 true,
	"com.miui.home":                           true,
	"com.xiaomi.finddevice":                   true,
	"com.miui.core":                           true,
	"com.miui.rom":                            true,
}

var highRiskDirNames = map[string]bool{
	"systemui":             true,
	"settings":             true,
	"teleservice":          true,
	"telecom":              true,
	"settingsprovider":     true,
	"packageinstaller":     true,
	"permissioncontroller": true,
	"documentsui":          true,
	"externalstorage":      true,
	"shell":                true,
	"keychain":             true,
	"securitycenter":       true,
	"finddevice":           true,
	"miuihome":             true,
}

// ScanWorkTree performs a read-only scan of an unpacked Android partition directory,
// discovering preinstalled app directories, reading APK package names from binary
// AndroidManifest.xml without following symlinks, and calculating disk sizes.
func ScanWorkTree(ctx context.Context, workTree, partition string) (ScanResult, error) {
	if strings.TrimSpace(workTree) == "" {
		return ScanResult{}, apperr.New(apperr.CodeInvalidPath, "请选择已解包的分区目录。", "")
	}
	abs, err := filepath.Abs(filepath.Clean(workTree))
	if err != nil {
		return ScanResult{}, apperr.Wrap(apperr.CodeInvalidPath, "无法解析分区目录路径。", workTree, err)
	}
	st, err := os.Stat(abs)
	if err != nil || !st.IsDir() {
		return ScanResult{}, apperr.Wrap(apperr.CodeFileNotFound, "所选分区解包目录不存在。", abs, err)
	}

	part := normalizePartitionName(partition)
	var apps []AppItem
	var totalBytes int64
	seen := make(map[string]bool)

	// Enumerate recognized container parents in deterministic order.
	parents := make([]string, 0, len(recognizedContainerParents))
	for p := range recognizedContainerParents {
		parents = append(parents, p)
	}
	slices.Sort(parents)

	categories := []string{"priv-app", "app", "data-app"}
	for _, parent := range parents {
		if err := ctx.Err(); err != nil {
			return ScanResult{}, err
		}
		for _, cat := range categories {
			containerRel := cat
			if parent != "" {
				containerRel = parent + "/" + cat
			}
			containerAbs := filepath.Join(abs, filepath.FromSlash(containerRel))
			cInfo, err := os.Lstat(containerAbs)
			if err != nil || !cInfo.IsDir() || cInfo.Mode()&os.ModeSymlink != 0 {
				continue
			}
			children, err := os.ReadDir(containerAbs)
			if err != nil {
				continue
			}
			for _, child := range children {
				if err := ctx.Err(); err != nil {
					return ScanResult{}, err
				}
				if child.Type()&os.ModeSymlink != 0 || !child.IsDir() {
					continue
				}
				appRel := containerRel + "/" + child.Name()
				if seen[appRel] {
					continue
				}
				appAbs := filepath.Join(containerAbs, child.Name())
				item, ok := inspectAppDir(ctx, abs, appAbs, appRel, child.Name(), cat, part)
				if !ok {
					continue
				}
				seen[appRel] = true
				apps = append(apps, item)
				totalBytes += item.SizeBytes
			}
		}
	}

	slices.SortFunc(apps, func(a, b AppItem) int {
		if a.SizeBytes != b.SizeBytes {
			if a.SizeBytes > b.SizeBytes {
				return -1
			}
			return 1
		}
		return strings.Compare(a.RelPath, b.RelPath)
	})

	return ScanResult{
		WorkTree:   abs,
		Partition:  part,
		ScannedAt:  time.Now().Format(time.RFC3339),
		TotalApps:  len(apps),
		TotalBytes: totalBytes,
		Apps:       apps,
	}, nil
}

func inspectAppDir(ctx context.Context, rootAbs, appAbs, appRel, dirName, category, partition string) (AppItem, bool) {
	var totalBytes int64
	var fileCount int
	var apkFiles []string

	_ = filepath.WalkDir(appAbs, func(p string, d fs.DirEntry, err error) error {
		if err != nil || ctx.Err() != nil {
			return nil
		}
		if d.Type()&os.ModeSymlink != 0 {
			if d.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		if d.IsDir() {
			return nil
		}
		info, statErr := d.Info()
		if statErr != nil || !info.Mode().IsRegular() {
			return nil
		}
		totalBytes += info.Size()
		fileCount++
		if strings.HasSuffix(strings.ToLower(d.Name()), ".apk") {
			apkFiles = append(apkFiles, p)
		}
		return nil
	})

	if len(apkFiles) == 0 {
		return AppItem{}, false
	}
	slices.Sort(apkFiles)
	// Prefer an APK directly in the app directory (shallowest path) matching dirName if present.
	primaryAPK := apkFiles[0]
	bestDepth := strings.Count(primaryAPK, string(filepath.Separator))
	for _, candidate := range apkFiles {
		depth := strings.Count(candidate, string(filepath.Separator))
		baseNoExt := strings.TrimSuffix(filepath.Base(candidate), filepath.Ext(candidate))
		if depth < bestDepth || (depth == bestDepth && strings.EqualFold(baseNoExt, dirName)) {
			primaryAPK = candidate
			bestDepth = depth
		}
	}

	apkRel, err := filepath.Rel(rootAbs, primaryAPK)
	if err != nil {
		apkRel = filepath.Base(primaryAPK)
	}
	apkRel = filepath.ToSlash(apkRel)

	manifest := ReadAPKManifestInfo(primaryAPK)
	riskLevel, riskReason := classifyRisk(manifest.PackageName, dirName, category)

	item := AppItem{
		RelPath:         appRel,
		DirName:         dirName,
		Category:        category,
		APKPath:         apkRel,
		APKCount:        len(apkFiles),
		PackageName:     manifest.PackageName,
		VersionName:     manifest.VersionName,
		VersionCode:     manifest.VersionCode,
		SizeBytes:       totalBytes,
		FileCount:       fileCount,
		RiskLevel:       riskLevel,
		RiskReason:      riskReason,
		SystemMountPath: buildSystemMountPath(partition, appRel),
	}
	if kb, ok := LookupPackageKnowledge(manifest.PackageName); ok {
		item.DisplayName = kb.DisplayName
		item.Ecosystem = kb.Ecosystem
		item.RemovalSafety = kb.RemovalSafety
		item.DescriptionZh = kb.DescriptionZh
		item.ImpactWarningZh = kb.ImpactWarningZh
		item.Dependencies = kb.Dependencies

		// Upgrade risk classification when encyclopedia identifies an unsafe or recommended package
		// while preserving high-risk & data-app compatibility for existing callers/tests.
		switch kb.RemovalSafety {
		case SafetyUnsafe:
			if item.RiskLevel != "high" {
				item.RiskLevel = "high"
				if kb.ImpactWarningZh != "" {
					item.RiskReason = kb.ImpactWarningZh
				} else {
					item.RiskReason = kb.DescriptionZh
				}
			}
		case SafetyRecommended:
			if item.RiskLevel == "unknown" {
				item.RiskLevel = "low"
				item.RiskReason = "百科推荐可精简：" + kb.DescriptionZh
			}
		case SafetyAdvanced, SafetyExpert:
			if item.RiskLevel == "unknown" && kb.DescriptionZh != "" {
				item.RiskReason = kb.DescriptionZh
			}
		}
	}
	return item, true
}

func classifyRisk(pkgName, dirName, category string) (string, string) {
	if pkgName != "" && highRiskPackages[strings.ToLower(pkgName)] {
		return "high", "核心系统或安全组件，删除可能导致无法开机、无桌面或权限异常"
	}
	if highRiskDirNames[strings.ToLower(dirName)] {
		return "high", "目录名匹配常见核心系统组件，请谨慎核对切勿盲删"
	}
	if category == "data-app" {
		return "low", "位于 data-app 预装目录，通常为可卸载预装应用（仍请自行核对）"
	}
	return "unknown", "未列入高危核心清单，请结合包名与机型用途自行确认"
}

func normalizePartitionName(partition string) string {
	p := strings.ToLower(strings.TrimSpace(partition))
	p = strings.TrimSuffix(p, "_a")
	p = strings.TrimSuffix(p, "_b")
	return p
}

// buildSystemMountPath computes the standard Android /system/... path expected
// by Magisk / KernelSU / APatch systemless module REPLACE entries.
func buildSystemMountPath(partition, relPath string) string {
	clean := path.Clean(strings.TrimLeft(relPath, "/"))
	switch {
	case strings.HasPrefix(clean, "system/"):
		return "/" + clean
	case strings.HasPrefix(clean, "product/"),
		strings.HasPrefix(clean, "system_ext/"),
		strings.HasPrefix(clean, "vendor/"),
		strings.HasPrefix(clean, "odm/"),
		strings.HasPrefix(clean, "mi_ext/"):
		return "/system/" + clean
	case partition == "product" || partition == "system_ext" || partition == "vendor" || partition == "odm":
		return "/system/" + partition + "/" + clean
	case partition == "mi_ext":
		return "/system/mi_ext/" + clean
	case partition == "cust":
		return "/cust/" + clean
	default:
		return "/system/" + clean
	}
}
