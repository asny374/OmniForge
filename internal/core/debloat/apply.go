package debloat

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"gopkg.in/yaml.v3"

	"omniforge/internal/core/apperr"
)

const (
	ModeRemove = "remove"
	ModeModule = "module"
)

// ChecklistDocument is the exported YAML/JSON debloat plan aligned with Spec Section 4 (`debloat`).
type ChecklistDocument struct {
	SchemaVersion int       `json:"schemaVersion" yaml:"schema_version"`
	GeneratedAt   string    `json:"generatedAt" yaml:"generated_at"`
	WorkTree      string    `json:"workTree" yaml:"work_tree"`
	Partition     string    `json:"partition,omitempty" yaml:"partition,omitempty"`
	Mode          string    `json:"mode" yaml:"mode"` // remove | module
	TotalApps     int       `json:"totalApps" yaml:"total_apps"`
	TotalBytes    int64     `json:"totalBytes" yaml:"total_bytes"`
	List          []string  `json:"list" yaml:"list"` // package names (fallback to relPath when unreadable)
	Apps          []AppItem `json:"apps" yaml:"apps"`
}

// ModuleResult describes a verified Magisk/KernelSU/APatch Systemless Debloat Module ZIP.
type ModuleResult struct {
	ZipPath       string    `json:"zipPath"`
	ZipSHA256     string    `json:"zipSha256"`
	ZipBytes      int64     `json:"zipBytes"`
	ModuleID      string    `json:"moduleId"`
	VerifiedFiles int       `json:"verifiedFiles"`
	ReplacePaths  []string  `json:"replacePaths"`
	Apps          []AppItem `json:"apps"`
	TotalBytes    int64     `json:"totalBytes"`
}

// RemoveResult describes the outcome of removing selected apps directly from a worktree.
type RemoveResult struct {
	WorkTree       string    `json:"workTree"`
	RemovedCount   int       `json:"removedCount"`
	FreedBytes     int64     `json:"freedBytes"`
	RemovedApps    []AppItem `json:"removedApps"`
	RemainingApps  int       `json:"remainingApps"`
	HighRiskCount  int       `json:"highRiskCount"`
	WorkTreeEdited bool      `json:"workTreeEdited"`
}

// ValidateMode ensures mode is either "remove" or "module".
func ValidateMode(mode string) (string, error) {
	m := strings.ToLower(strings.TrimSpace(mode))
	switch m {
	case ModeRemove, ModeModule:
		return m, nil
	default:
		return "", apperr.New(apperr.CodeInvalidPath, "精简方式仅支持 remove（删本体）或 module（模块方式）。", mode)
	}
}

// SelectApps resolves requested relative paths against a fresh read-only scan of workTree.
// Any path not discovered as a genuine preinstalled app directory is rejected.
func SelectApps(ctx context.Context, workTree, partition string, relPaths []string) (ScanResult, []AppItem, error) {
	if len(relPaths) == 0 {
		return ScanResult{}, nil, apperr.New(apperr.CodeInvalidPath, "请至少勾选一个要处理的预装应用。", "")
	}
	scan, err := ScanWorkTree(ctx, workTree, partition)
	if err != nil {
		return ScanResult{}, nil, err
	}
	byRel := make(map[string]AppItem, len(scan.Apps))
	for _, app := range scan.Apps {
		byRel[app.RelPath] = app
	}
	seen := make(map[string]bool, len(relPaths))
	selected := make([]AppItem, 0, len(relPaths))
	for _, raw := range relPaths {
		norm := path.Clean(strings.TrimLeft(filepath.ToSlash(strings.TrimSpace(raw)), "/"))
		if seen[norm] {
			continue
		}
		item, ok := byRel[norm]
		if !ok {
			return ScanResult{}, nil, apperr.New(apperr.CodeInvalidPath,
				"所选路径不在已识别的预装应用目录清单内，已拒绝操作。", raw)
		}
		seen[norm] = true
		selected = append(selected, item)
	}
	slices.SortFunc(selected, func(a, b AppItem) int { return strings.Compare(a.RelPath, b.RelPath) })
	return scan, selected, nil
}

// BuildChecklist builds a structured ChecklistDocument for selected apps.
func BuildChecklist(scan ScanResult, selected []AppItem, mode string) (ChecklistDocument, error) {
	m, err := ValidateMode(mode)
	if err != nil {
		return ChecklistDocument{}, err
	}
	var totalBytes int64
	list := make([]string, 0, len(selected))
	for _, item := range selected {
		totalBytes += item.SizeBytes
		if item.PackageName != "" {
			list = append(list, item.PackageName)
		} else {
			list = append(list, item.RelPath)
		}
	}
	return ChecklistDocument{
		SchemaVersion: 1,
		GeneratedAt:   time.Now().Format(time.RFC3339),
		WorkTree:      scan.WorkTree,
		Partition:     scan.Partition,
		Mode:          m,
		TotalApps:     len(selected),
		TotalBytes:    totalBytes,
		List:          list,
		Apps:          selected,
	}, nil
}

// RenderChecklistYAML serializes ChecklistDocument into readable YAML.
func RenderChecklistYAML(doc ChecklistDocument) ([]byte, error) {
	var buf bytes.Buffer
	buf.WriteString("# OmniForge 预装应用精简清单 (schema_version: 1)\n")
	enc := yaml.NewEncoder(&buf)
	enc.SetIndent(2)
	if err := enc.Encode(&doc); err != nil {
		return nil, err
	}
	if err := enc.Close(); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

// BuildModuleZIP creates a Magisk / KernelSU / APatch Systemless Debloat Module ZIP
// without modifying the original worktree, then verifies every ZIP entry by readback.
func BuildModuleZIP(ctx context.Context, scan ScanResult, selected []AppItem, outputZip string) (ModuleResult, error) {
	if len(selected) == 0 {
		return ModuleResult{}, apperr.New(apperr.CodeInvalidPath, "请至少勾选一个要生成精简模块的应用。", "")
	}
	if strings.TrimSpace(outputZip) == "" {
		return ModuleResult{}, apperr.New(apperr.CodeInvalidPath, "请指定模块 ZIP 输出路径。", "")
	}
	now := time.Now()
	moduleID := fmt.Sprintf("omniforge_debloat_%s", now.Format("20060102_150405"))

	var totalBytes int64
	replacePaths := make([]string, 0, len(selected))
	for _, app := range selected {
		if err := validateReplaceMountPath(app.SystemMountPath); err != nil {
			return ModuleResult{}, err
		}
		totalBytes += app.SizeBytes
		if !slices.Contains(replacePaths, app.SystemMountPath) {
			replacePaths = append(replacePaths, app.SystemMountPath)
		}
	}
	slices.Sort(replacePaths)

	checklist, err := BuildChecklist(scan, selected, ModeModule)
	if err != nil {
		return ModuleResult{}, err
	}
	manifestJSON, err := json.MarshalIndent(checklist, "", "  ")
	if err != nil {
		return ModuleResult{}, err
	}

	moduleProp := fmt.Sprintf(
		"id=%s\nname=OmniForge 预装应用精简模块\nversion=v1.0 (%s)\nversionCode=1\nauthor=OmniForge\ndescription=Systemless 精简 %d 个预装应用（不修改原分区镜像，支持 Magisk / KernelSU / APatch）\n",
		moduleID, now.Format("2006-01-02"), len(selected),
	)
	var replaceLines strings.Builder
	for _, p := range replacePaths {
		replaceLines.WriteString(p)
		replaceLines.WriteByte('\n')
	}
	customizeSh := fmt.Sprintf(
		"# Generated by OmniForge (Systemless Debloat Module)\nSKIPUNZIP=0\nREPLACE='\n%s'\nui_print \"- OmniForge Systemless 精简模块：共处理 %d 个应用目录\"\n",
		replaceLines.String(), len(replacePaths),
	)
	updateBinary := "#!/sbin/sh\n# Standard Magisk / KernelSU / APatch module installer\nOUTFD=$2\nZIPFILE=$3\nmount /data 2>/dev/null\n[ -f /data/adb/magisk/util_functions.sh ] && . /data/adb/magisk/util_functions.sh && install_module && exit 0\necho \"Please install via Magisk / KernelSU / APatch Manager\" >&2\nexit 1\n"
	updaterScript := "#MAGISK\n"

	type zipEntry struct {
		name string
		data []byte
	}
	entries := []zipEntry{
		{name: "META-INF/com/google/android/update-binary", data: []byte(updateBinary)},
		{name: "META-INF/com/google/android/updater-script", data: []byte(updaterScript)},
		{name: "module.prop", data: []byte(moduleProp)},
		{name: "customize.sh", data: []byte(customizeSh)},
		{name: "debloat-manifest.json", data: manifestJSON},
	}
	for _, mp := range replacePaths {
		rel := strings.TrimLeft(mp, "/")
		if rel == "" || strings.Contains(rel, "..") {
			continue
		}
		entries = append(entries, zipEntry{
			name: path.Join(rel, ".replace"),
			data: []byte{},
		})
	}

	file, err := os.OpenFile(outputZip, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0644)
	if err != nil {
		return ModuleResult{}, apperr.Wrap(apperr.CodeStateSaveFailed, "无法新建精简模块 ZIP 文件。", outputZip, err)
	}
	complete := false
	defer func() {
		if !complete {
			_ = os.Remove(outputZip)
		}
	}()

	zw := zip.NewWriter(file)
	expectedHashes := make(map[string]string, len(entries))
	for _, e := range entries {
		if err := ctx.Err(); err != nil {
			_ = zw.Close()
			_ = file.Close()
			return ModuleResult{}, err
		}
		hdr := &zip.FileHeader{
			Name:     e.name,
			Method:   zip.Deflate,
			Modified: now,
		}
		w, err := zw.CreateHeader(hdr)
		if err != nil {
			_ = zw.Close()
			_ = file.Close()
			return ModuleResult{}, err
		}
		if _, err := w.Write(e.data); err != nil {
			_ = zw.Close()
			_ = file.Close()
			return ModuleResult{}, err
		}
		sum := sha256.Sum256(e.data)
		expectedHashes[e.name] = hex.EncodeToString(sum[:])
	}
	if err := zw.Close(); err != nil {
		_ = file.Close()
		return ModuleResult{}, err
	}
	if err := file.Close(); err != nil {
		return ModuleResult{}, err
	}

	// Independent readback verification of the generated ZIP archive.
	zr, err := zip.OpenReader(outputZip)
	if err != nil {
		return ModuleResult{}, apperr.Wrap(apperr.CodeCorruptedInput, "精简模块 ZIP 回读失败。", outputZip, err)
	}
	verified := 0
	for _, f := range zr.File {
		want, ok := expectedHashes[f.Name]
		if !ok {
			_ = zr.Close()
			return ModuleResult{}, apperr.New(apperr.CodeCorruptedInput, "精简模块 ZIP 含有预期外条目。", f.Name)
		}
		rc, err := f.Open()
		if err != nil {
			_ = zr.Close()
			return ModuleResult{}, err
		}
		h := sha256.New()
		_, copyErr := io.Copy(h, rc)
		closeErr := rc.Close()
		if copyErr != nil || closeErr != nil || hex.EncodeToString(h.Sum(nil)) != want {
			_ = zr.Close()
			return ModuleResult{}, apperr.New(apperr.CodeCorruptedInput, "精简模块 ZIP 条目回读校验不一致。", f.Name)
		}
		verified++
	}
	_ = zr.Close()
	if verified != len(entries) {
		return ModuleResult{}, apperr.New(apperr.CodeCorruptedInput, "精简模块 ZIP 条目数量与预期不符。", outputZip)
	}

	st, err := os.Stat(outputZip)
	if err != nil {
		return ModuleResult{}, err
	}
	zf, err := os.Open(outputZip)
	if err != nil {
		return ModuleResult{}, err
	}
	zh := sha256.New()
	_, hashErr := io.Copy(zh, zf)
	_ = zf.Close()
	if hashErr != nil {
		return ModuleResult{}, hashErr
	}

	complete = true
	return ModuleResult{
		ZipPath:       outputZip,
		ZipSHA256:     hex.EncodeToString(zh.Sum(nil)),
		ZipBytes:      st.Size(),
		ModuleID:      moduleID,
		VerifiedFiles: verified,
		ReplacePaths:  replacePaths,
		Apps:          selected,
		TotalBytes:    totalBytes,
	}, nil
}

func validateReplaceMountPath(p string) error {
	if p == "" || !strings.HasPrefix(p, "/") {
		return apperr.New(apperr.CodeInvalidPath, "模块 REPLACE 挂载路径必须以 / 开头。", p)
	}
	for _, r := range p {
		if r < 0x20 || r == 0x7f {
			return apperr.New(apperr.CodeInvalidPath, "模块 REPLACE 挂载路径包含非法控制字符。", p)
		}
	}
	if strings.ContainsAny(p, "'\"`$\\;|&<>") {
		return apperr.New(apperr.CodeInvalidPath, "模块 REPLACE 挂载路径包含不安全的 Shell 字符，已拒绝生成模块。", p)
	}
	for _, seg := range strings.Split(p, "/") {
		if seg == ".." {
			return apperr.New(apperr.CodeInvalidPath, "模块 REPLACE 挂载路径包含目录穿越（..）。", p)
		}
	}
	return nil
}

// RemoveFromWorkTree permanently removes selected preinstalled app directories from
// an unpacked partition worktree using os.OpenRoot containment (mode: "remove").
func RemoveFromWorkTree(ctx context.Context, workTree, partition string, relPaths []string) (RemoveResult, error) {
	scan, selected, err := SelectApps(ctx, workTree, partition, relPaths)
	if err != nil {
		return RemoveResult{}, err
	}
	root, err := os.OpenRoot(scan.WorkTree)
	if err != nil {
		return RemoveResult{}, apperr.Wrap(apperr.CodeStateSaveFailed, "无法以受控根目录打开解包工作树。", scan.WorkTree, err)
	}
	defer root.Close()

	var freed int64
	var highRisk int
	removed := make([]AppItem, 0, len(selected))
	for _, app := range selected {
		if err := ctx.Err(); err != nil {
			return RemoveResult{}, err
		}
		if app.RiskLevel == "high" {
			highRisk++
		}
		if err := root.RemoveAll(app.RelPath); err != nil {
			return RemoveResult{}, apperr.Wrap(apperr.CodeStateSaveFailed,
				fmt.Sprintf("删除预装应用目录 %s 失败。", app.RelPath), app.RelPath, err)
		}
		freed += app.SizeBytes
		removed = append(removed, app)
	}
	return RemoveResult{
		WorkTree:       scan.WorkTree,
		RemovedCount:   len(removed),
		FreedBytes:     freed,
		RemovedApps:    removed,
		RemainingApps:  scan.TotalApps - len(removed),
		HighRiskCount:  highRisk,
		WorkTreeEdited: true,
	}, nil
}
