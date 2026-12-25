// Package sysmodule builds universal Magisk / KernelSU / APatch systemless module ZIPs
// from unpacked partition worktree diffs, property overrides, and optional REPLACE paths.
package sysmodule

import (
	"archive/zip"
	"bufio"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"gopkg.in/yaml.v3"

	"omniforge/internal/core/apperr"
	"omniforge/internal/core/cygsymlink"
	"omniforge/internal/core/fsctx"
	"omniforge/internal/core/propedit"
)

// WorkTreeDiffEntry describes one added or modified regular file inside an unpacked worktree.
type WorkTreeDiffEntry struct {
	RelPath        string `json:"relPath"`
	Status         string `json:"status"` // "added" | "modified"
	SizeBytes      int64  `json:"sizeBytes"`
	ModuleDestPath string `json:"moduleDestPath"`
}

// PropOverride represents a single Android system property override written to system.prop.
type PropOverride struct {
	Key        string `json:"key"`
	Value      string `json:"value"`
	SourceFile string `json:"sourceFile,omitempty"`
}

// WorkTreeDiffSummary summarizes detected additions, modifications, and property edits in a worktree.
type WorkTreeDiffSummary struct {
	WorkTree      string              `json:"workTree"`
	Partition     string              `json:"partition"`
	AddedCount    int                 `json:"addedCount"`
	ModifiedCount int                 `json:"modifiedCount"`
	Entries       []WorkTreeDiffEntry `json:"entries"`
	PropChanges   []PropOverride      `json:"propChanges"`
}

// UniversalModuleRequest configures generation of a universal Magisk / KernelSU / APatch module ZIP.
type UniversalModuleRequest struct {
	WorkTree         string         `json:"workTree"`
	ContextDir       string         `json:"contextDir"`
	Partition        string         `json:"partition"`
	SelectedRelPaths []string       `json:"selectedRelPaths"`
	PropOverrides    []PropOverride `json:"propOverrides"`
	ReplacePaths     []string       `json:"replacePaths"`
	ModuleID         string         `json:"moduleId"`
	ModuleName       string         `json:"moduleName"`
	Version          string         `json:"version"`
	VersionCode      int            `json:"versionCode"`
	Author           string         `json:"author"`
	Description      string         `json:"description"`
	OutputDir        string         `json:"outputDir"`
}

// UniversalModuleResult reports the verified output of BuildUniversalModuleZIP.
type UniversalModuleResult struct {
	OutputDir       string `json:"outputDir"`
	ZipPath         string `json:"zipPath"`
	ZipBytes        int64  `json:"zipBytes"`
	ZipSHA256       string `json:"zipSha256"`
	ModuleID        string `json:"moduleId"`
	OverlayFiles    int    `json:"overlayFiles"`
	PropCount       int    `json:"propCount"`
	ReplaceCount    int    `json:"replaceCount"`
	VerifiedEntries int    `json:"verifiedEntries"`
}

var validModuleIDPattern = regexp.MustCompile(`^[a-zA-Z0-9._-]+$`)

// normalizePartitionName strips A/B slot suffixes and normalizes casing.
func normalizePartitionName(partition string) string {
	p := strings.ToLower(strings.TrimSpace(partition))
	p = strings.TrimSuffix(p, "_a")
	p = strings.TrimSuffix(p, "_b")
	p = strings.Trim(p, "/")
	return p
}

// MapModuleDestPath maps a worktree-relative POSIX file path to its target path inside a
// Magisk / KernelSU / APatch module ZIP (e.g. system/..., system/product/..., system/vendor/...).
func MapModuleDestPath(partition, relPath string) string {
	clean := path.Clean(strings.TrimLeft(filepath.ToSlash(strings.TrimSpace(relPath)), "/"))
	if clean == "" || clean == "." {
		return ""
	}
	part := normalizePartitionName(partition)
	switch {
	case strings.HasPrefix(clean, "system/"):
		return clean
	case part == "" || part == "system":
		return "system/" + clean
	case strings.HasPrefix(clean, part+"/"):
		return "system/" + clean
	default:
		return "system/" + part + "/" + clean
	}
}

// loadContextMetaBestEffort reads partition metadata and baseline file paths from contextDir.
// It prefers fsctx.Load, and falls back to reading context.yaml / fs_config directly if optional files are absent.
func loadContextMetaBestEffort(contextDir string) (partition string, baseline map[string]bool, ctxModTime time.Time) {
	baseline = make(map[string]bool)
	dir := strings.TrimSpace(contextDir)
	if dir == "" {
		return "", baseline, time.Time{}
	}
	if st, err := os.Stat(filepath.Join(dir, "context.yaml")); err == nil {
		ctxModTime = st.ModTime()
	}
	if bundle, err := fsctx.Load(dir); err == nil && bundle != nil {
		partition = normalizePartitionName(bundle.Meta.PartitionName)
		for rel := range bundle.FsConfig {
			if rel != "" {
				baseline[strings.Trim(rel, "/")] = true
			}
		}
		for _, node := range bundle.Meta.BaselineNodes {
			norm := strings.Trim(filepath.ToSlash(strings.TrimSpace(node)), "/")
			if norm != "" {
				baseline[norm] = true
			}
		}
		return partition, baseline, ctxModTime
	}

	// Partial fallback when only context.yaml and/or fs_config exist.
	if raw, err := os.ReadFile(filepath.Join(dir, "context.yaml")); err == nil {
		var meta fsctx.Metadata
		if yaml.Unmarshal(raw, &meta) == nil {
			partition = normalizePartitionName(meta.PartitionName)
			for _, node := range meta.BaselineNodes {
				norm := strings.Trim(filepath.ToSlash(strings.TrimSpace(node)), "/")
				if norm != "" {
					baseline[norm] = true
				}
			}
		}
	}
	if raw, err := os.ReadFile(filepath.Join(dir, "fs_config")); err == nil {
		for rel := range fsctx.ParseFsConfig(string(raw), partition) {
			if rel != "" {
				baseline[strings.Trim(rel, "/")] = true
			}
		}
	}
	return partition, baseline, ctxModTime
}

func inferPartitionFromPaths(workTree, contextDir string) string {
	if strings.TrimSpace(contextDir) != "" {
		base := filepath.Base(filepath.Clean(contextDir))
		base = strings.TrimSuffix(base, ".ctx")
		if p := normalizePartitionName(base); p != "" && p != "." && p != "ctx" {
			return p
		}
	}
	if strings.TrimSpace(workTree) != "" {
		base := filepath.Base(filepath.Clean(workTree))
		if p := normalizePartitionName(base); p != "" && p != "." {
			return p
		}
	}
	return "system"
}

// DiffWorkTree scans workTree safely (never following symlinks) against contextDir's baseline
// fs_config/metadata and any propedit revision logs under stateDir/logs/prop/* to detect added
// and modified files as well as exact property key=value overrides.
func DiffWorkTree(workTree, contextDir, stateDir string) (WorkTreeDiffSummary, error) {
	if strings.TrimSpace(workTree) == "" {
		return WorkTreeDiffSummary{}, apperr.New(apperr.CodeInvalidPath, "请指定已解包的分区工作目录。", "")
	}
	absWork, err := filepath.Abs(filepath.Clean(workTree))
	if err != nil {
		return WorkTreeDiffSummary{}, apperr.Wrap(apperr.CodeInvalidPath, "无法解析工作目录路径。", workTree, err)
	}
	st, err := os.Stat(absWork)
	if err != nil || !st.IsDir() {
		return WorkTreeDiffSummary{}, apperr.Wrap(apperr.CodeFileNotFound, "指定的分区工作目录不存在。", absWork, err)
	}

	partition, baseline, ctxModTime := loadContextMetaBestEffort(contextDir)
	if partition == "" {
		partition = inferPartitionFromPaths(absWork, contextDir)
	}
	hasBaseline := len(baseline) > 0

	var entries []WorkTreeDiffEntry
	var propChanges []PropOverride
	var addedCount, modifiedCount int

	walkErr := filepath.WalkDir(absWork, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		if p == absWork {
			return nil
		}
		// Never follow symlinks to prevent symlink escape outside workTree.
		if d.Type()&os.ModeSymlink != 0 {
			if d.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		if d.IsDir() {
			return nil
		}

		relNative, relErr := filepath.Rel(absWork, p)
		if relErr != nil || !filepath.IsLocal(relNative) {
			return nil
		}
		info, infoErr := d.Info()
		if infoErr != nil || !info.Mode().IsRegular() {
			return nil
		}
		// Skip Cygwin symlink cookie files (not regular overlay payloads).
		if _, isCygLink, linkErr := cygsymlink.Read(p); linkErr == nil && isCygLink {
			return nil
		}

		relPosix := strings.Trim(filepath.ToSlash(relNative), "/")
		if relPosix == "" {
			return nil
		}

		var filePropDiffs []PropOverride
		propModified := false
		if strings.TrimSpace(stateDir) != "" && looksLikePropFile(filepath.Base(relPosix)) {
			filePropDiffs, propModified = extractPropDiffFromHistory(absWork, relNative, relPosix, stateDir, p)
			if len(filePropDiffs) > 0 {
				propChanges = append(propChanges, filePropDiffs...)
			}
		}

		status := ""
		if !hasBaseline {
			if propModified {
				status = "modified"
			} else {
				status = "added"
			}
		} else if !baseline[relPosix] {
			status = "added"
		} else if propModified {
			status = "modified"
		} else if !ctxModTime.IsZero() && info.ModTime().After(ctxModTime.Add(time.Second)) {
			status = "modified"
		}

		if status == "" {
			return nil
		}
		if status == "added" {
			addedCount++
		} else {
			modifiedCount++
		}
		entries = append(entries, WorkTreeDiffEntry{
			RelPath:        relPosix,
			Status:         status,
			SizeBytes:      info.Size(),
			ModuleDestPath: MapModuleDestPath(partition, relPosix),
		})
		return nil
	})
	if walkErr != nil {
		return WorkTreeDiffSummary{}, apperr.Wrap(apperr.CodeInvalidPath, "扫描分区工作目录差异失败。", absWork, walkErr)
	}

	slices.SortFunc(entries, func(a, b WorkTreeDiffEntry) int {
		return strings.Compare(a.RelPath, b.RelPath)
	})
	slices.SortFunc(propChanges, func(a, b PropOverride) int {
		if c := strings.Compare(a.SourceFile, b.SourceFile); c != 0 {
			return c
		}
		return strings.Compare(a.Key, b.Key)
	})
	if entries == nil {
		entries = []WorkTreeDiffEntry{}
	}
	if propChanges == nil {
		propChanges = []PropOverride{}
	}

	return WorkTreeDiffSummary{
		WorkTree:      absWork,
		Partition:     partition,
		AddedCount:    addedCount,
		ModifiedCount: modifiedCount,
		Entries:       entries,
		PropChanges:   propChanges,
	}, nil
}

func looksLikePropFile(name string) bool {
	low := strings.ToLower(name)
	return strings.HasSuffix(low, ".prop") || low == "prop.default"
}

type propChangeRecord struct {
	Key    string  `json:"key"`
	Before *string `json:"before"`
	After  *string `json:"after"`
}

type propRevisionRecord struct {
	ID         int                `json:"id"`
	BeforeSHA  string             `json:"beforeSha256"`
	AfterSHA   string             `json:"afterSha256"`
	BeforeText string             `json:"beforeText"`
	AfterText  string             `json:"afterText"`
	Changes    []propChangeRecord `json:"changes"`
}

func sha256HexString(s string) string {
	sum := sha256.Sum256([]byte(s))
	return hex.EncodeToString(sum[:])
}

func extractPropDiffFromHistory(absWork, relNative, relPosix, stateDir, absFilePath string) ([]PropOverride, bool) {
	fullKey := filepath.ToSlash(filepath.Join(absWork, relNative))
	legacyKey := filepath.ToSlash(filepath.Join(filepath.Base(absWork), relNative))
	if runtime.GOOS == "windows" {
		fullKey = strings.ToLower(fullKey)
		legacyKey = strings.ToLower(legacyKey)
	}

	candidates := []string{
		filepath.Join(stateDir, "logs", "prop", sha256HexString(fullKey)),
		filepath.Join(stateDir, "logs", "prop", sha256HexString(legacyKey)),
	}
	var journalDir string
	for _, c := range candidates {
		if st, err := os.Stat(c); err == nil && st.IsDir() {
			journalDir = c
			break
		}
	}
	if journalDir == "" {
		return nil, false
	}

	dirEntries, err := os.ReadDir(journalDir)
	if err != nil {
		return nil, false
	}
	var revisions []propRevisionRecord
	for _, de := range dirEntries {
		if de.IsDir() || !strings.HasSuffix(de.Name(), ".json") || de.Name() == "pending.json" {
			continue
		}
		numStr := strings.TrimSuffix(de.Name(), ".json")
		id, convErr := strconv.Atoi(numStr)
		if convErr != nil || id <= 0 {
			continue
		}
		raw, rErr := os.ReadFile(filepath.Join(journalDir, de.Name()))
		if rErr != nil {
			continue
		}
		var rec propRevisionRecord
		if json.Unmarshal(raw, &rec) != nil || rec.ID <= 0 {
			continue
		}
		revisions = append(revisions, rec)
	}
	if len(revisions) == 0 {
		return nil, false
	}
	slices.SortFunc(revisions, func(a, b propRevisionRecord) int {
		return a.ID - b.ID
	})

	curBytes, err := os.ReadFile(absFilePath)
	if err != nil {
		return nil, false
	}
	curText := string(curBytes)
	curSHA := sha256HexString(curText)
	first := revisions[0]

	// If current content matches original pre-edit bytes exactly, it was fully reverted.
	if first.BeforeSHA != "" && curSHA == first.BeforeSHA {
		return nil, false
	}

	// Prefer accurate diff from earliest BeforeText to current on-disk file text.
	if first.BeforeText != "" {
		beforeMap := parseSimplePropMap(first.BeforeText)
		afterMap := parseSimplePropMap(curText)
		var out []PropOverride
		for k, v := range afterMap {
			if orig, existed := beforeMap[k]; !existed || orig != v {
				out = append(out, PropOverride{
					Key:        k,
					Value:      v,
					SourceFile: relPosix,
				})
			}
		}
		return out, true
	}

	// Fallback: replay structured Changes when BeforeText is absent.
	type keyState struct {
		origSet bool
		origVal string
		curSet  bool
		curVal  string
	}
	states := make(map[string]*keyState)
	for _, rev := range revisions {
		for _, ch := range rev.Changes {
			if !propedit.ValidKey(ch.Key) {
				continue
			}
			ks, exists := states[ch.Key]
			if !exists {
				ks = &keyState{}
				if ch.Before != nil {
					ks.origSet = true
					ks.origVal = *ch.Before
				}
				states[ch.Key] = ks
			}
			if ch.After != nil {
				ks.curSet = true
				ks.curVal = *ch.After
			} else {
				ks.curSet = false
				ks.curVal = ""
			}
		}
	}
	var out []PropOverride
	for k, ks := range states {
		if ks.curSet && (!ks.origSet || ks.curVal != ks.origVal) {
			out = append(out, PropOverride{
				Key:        k,
				Value:      ks.curVal,
				SourceFile: relPosix,
			})
		}
	}
	return out, len(out) > 0 || (first.BeforeSHA != "" && curSHA != first.BeforeSHA)
}

func parseSimplePropMap(content string) map[string]string {
	out := make(map[string]string)
	sc := bufio.NewScanner(strings.NewReader(content))
	sc.Buffer(make([]byte, 16<<10), 512<<10)
	first := true
	for sc.Scan() {
		line := sc.Text()
		if first {
			line = strings.TrimPrefix(line, "\ufeff")
			first = false
		}
		trimmed := strings.TrimSpace(line)
		if trimmed == "" || strings.HasPrefix(trimmed, "#") || strings.HasPrefix(trimmed, "import ") || strings.HasPrefix(trimmed, "import\t") {
			continue
		}
		k, v, ok := strings.Cut(line, "=")
		if !ok {
			continue
		}
		k = strings.TrimSpace(k)
		v = strings.Trim(v, " \t\v\f\r")
		if propedit.ValidKey(k) {
			out[k] = v
		}
	}
	return out
}

// BuildUniversalModuleZIP builds a verified Magisk / KernelSU / APatch systemless module ZIP
// atomically using os.CreateTemp + Sync + readback verification + os.Rename.
func BuildUniversalModuleZIP(ctx context.Context, req UniversalModuleRequest) (UniversalModuleResult, error) {
	if err := ctx.Err(); err != nil {
		return UniversalModuleResult{}, err
	}
	if len(req.SelectedRelPaths) == 0 && len(req.PropOverrides) == 0 && len(req.ReplacePaths) == 0 {
		return UniversalModuleResult{}, apperr.New(apperr.CodeInvalidPath,
			"请至少选择覆盖文件、属性覆盖项或 REPLACE 路径中的一项后再生成模块。", "")
	}
	if strings.TrimSpace(req.OutputDir) == "" {
		return UniversalModuleResult{}, apperr.New(apperr.CodeInvalidPath, "请指定模块 ZIP 输出目录。", "")
	}
	absOutDir, err := filepath.Abs(filepath.Clean(req.OutputDir))
	if err != nil {
		return UniversalModuleResult{}, apperr.Wrap(apperr.CodeInvalidPath, "无法解析模块输出目录路径。", req.OutputDir, err)
	}

	// Determine partition.
	partition := normalizePartitionName(req.Partition)
	if partition == "" && strings.TrimSpace(req.ContextDir) != "" {
		partition, _, _ = loadContextMetaBestEffort(req.ContextDir)
	}
	if partition == "" {
		partition = "system"
	}

	// Validate / sanitize ModuleID.
	moduleID := strings.TrimSpace(req.ModuleID)
	if moduleID == "" {
		moduleID = sanitizeDefaultModuleID("omniforge_mod_" + partition)
	}
	if err := validateModuleID(moduleID); err != nil {
		return UniversalModuleResult{}, err
	}

	// Validate module.prop metadata fields against newline/NUL injection.
	moduleName := strings.TrimSpace(req.ModuleName)
	if moduleName == "" {
		moduleName = "OmniForge 通用 Systemless 模块"
	}
	version := strings.TrimSpace(req.Version)
	if version == "" {
		version = "v1.0"
	}
	versionCode := req.VersionCode
	if versionCode <= 0 {
		versionCode = 1
	}
	author := strings.TrimSpace(req.Author)
	if author == "" {
		author = "OmniForge"
	}
	description := strings.TrimSpace(req.Description)

	for fieldName, val := range map[string]string{
		"moduleName":  moduleName,
		"version":     version,
		"author":      author,
		"description": description,
	} {
		if err := validateSingleLineMeta(fieldName, val); err != nil {
			return UniversalModuleResult{}, err
		}
	}

	// Validate PropOverrides.
	propMap := make(map[string]string, len(req.PropOverrides))
	for _, p := range req.PropOverrides {
		k := strings.TrimSpace(p.Key)
		if !propedit.ValidKey(k) {
			return UniversalModuleResult{}, apperr.New(apperr.CodeInvalidPath,
				fmt.Sprintf("属性名 %q 格式非法，已拒绝写入 system.prop。", p.Key), p.Key)
		}
		if !utf8.ValidString(p.Value) || strings.ContainsAny(p.Value, "\r\n\x00") {
			return UniversalModuleResult{}, apperr.New(apperr.CodeInvalidPath,
				fmt.Sprintf("属性 %q 的值包含非法换行或控制字符，已拒绝写入 system.prop。", k), k)
		}
		propMap[k] = strings.Trim(p.Value, " \t\v\f\r")
	}
	propKeys := make([]string, 0, len(propMap))
	for k := range propMap {
		propKeys = append(propKeys, k)
	}
	slices.Sort(propKeys)

	// Validate ReplacePaths strictly against shell injection and path traversal.
	replaceSet := make(map[string]bool, len(req.ReplacePaths))
	replacePaths := make([]string, 0, len(req.ReplacePaths))
	for _, raw := range req.ReplacePaths {
		if err := validateReplacePath(raw); err != nil {
			return UniversalModuleResult{}, err
		}
		clean := path.Clean(raw)
		if clean == "/" {
			return UniversalModuleResult{}, apperr.New(apperr.CodeInvalidPath, "禁止将根目录 / 列入 REPLACE 路径。", raw)
		}
		if !replaceSet[clean] {
			replaceSet[clean] = true
			replacePaths = append(replacePaths, clean)
		}
	}
	slices.Sort(replacePaths)

	// Validate SelectedRelPaths with os.OpenRoot containment.
	type overlayFileSpec struct {
		relNative string
		relPosix  string
		destPath  string
	}
	var overlays []overlayFileSpec
	var workRoot *os.Root
	if len(req.SelectedRelPaths) > 0 {
		if strings.TrimSpace(req.WorkTree) == "" {
			return UniversalModuleResult{}, apperr.New(apperr.CodeInvalidPath, "选择了覆盖文件时必须提供解包工作目录 workTree。", "")
		}
		absWork, err := filepath.Abs(filepath.Clean(req.WorkTree))
		if err != nil {
			return UniversalModuleResult{}, apperr.Wrap(apperr.CodeInvalidPath, "无法解析工作目录路径。", req.WorkTree, err)
		}
		workRoot, err = os.OpenRoot(absWork)
		if err != nil {
			return UniversalModuleResult{}, apperr.Wrap(apperr.CodeFileNotFound, "无法以安全受控根目录打开解包工作目录。", absWork, err)
		}
		defer workRoot.Close()

		seenDest := make(map[string]bool, len(req.SelectedRelPaths))
		for _, rawRel := range req.SelectedRelPaths {
			relPosix, relNative, err := sanitizeWorkTreeRelPath(rawRel)
			if err != nil {
				return UniversalModuleResult{}, err
			}
			info, err := workRoot.Lstat(relNative)
			if err != nil {
				return UniversalModuleResult{}, apperr.Wrap(apperr.CodeFileNotFound,
					fmt.Sprintf("选中的工作目录文件不存在：%s", relPosix), relPosix, err)
			}
			if info.Mode()&os.ModeSymlink != 0 || !info.Mode().IsRegular() {
				return UniversalModuleResult{}, apperr.New(apperr.CodeInvalidPath,
					fmt.Sprintf("仅支持打包普通文件作为模块覆盖层，已拒绝符号链接或目录：%s", relPosix), relPosix)
			}
			dest := MapModuleDestPath(partition, relPosix)
			if dest == "" || isReservedModuleEntry(dest) {
				return UniversalModuleResult{}, apperr.New(apperr.CodeInvalidPath,
					fmt.Sprintf("映射后的模块路径与保留文件冲突或无效：%s", dest), relPosix)
			}
			if seenDest[dest] {
				continue
			}
			seenDest[dest] = true
			overlays = append(overlays, overlayFileSpec{
				relNative: relNative,
				relPosix:  relPosix,
				destPath:  dest,
			})
		}
		slices.SortFunc(overlays, func(a, b overlayFileSpec) int {
			return strings.Compare(a.destPath, b.destPath)
		})
	}

	if description == "" {
		description = fmt.Sprintf(
			"OmniForge 通用 Systemless 模块（%d 个覆盖文件 / %d 条属性 / %d 个 REPLACE 路径，支持 Magisk / KernelSU / APatch）",
			len(overlays), len(propKeys), len(replacePaths),
		)
	}

	if err := os.MkdirAll(absOutDir, 0o755); err != nil {
		return UniversalModuleResult{}, apperr.Wrap(apperr.CodeStateSaveFailed, "无法创建模块输出目录。", absOutDir, err)
	}

	// Render standard Magisk / KernelSU / APatch metadata files.
	now := time.Now()
	updateBinary := "#!/sbin/sh\n" +
		"# Standard Magisk / KernelSU / APatch module installer\n" +
		"OUTFD=$2\n" +
		"ZIPFILE=$3\n" +
		"mount /data 2>/dev/null\n" +
		"[ -f /data/adb/magisk/util_functions.sh ] && . /data/adb/magisk/util_functions.sh && install_module && exit 0\n" +
		"echo \"Please install via Magisk / KernelSU / APatch Manager\" >&2\n" +
		"exit 1\n"
	updaterScript := "#MAGISK\n"
	moduleProp := fmt.Sprintf(
		"id=%s\nname=%s\nversion=%s\nversionCode=%d\nauthor=%s\ndescription=%s\n",
		moduleID, moduleName, version, versionCode, author, description,
	)

	var customizeBuf strings.Builder
	customizeBuf.WriteString("# Generated by OmniForge Universal Systemless Module Builder\n")
	customizeBuf.WriteString("SKIPUNZIP=0\n")
	if len(replacePaths) > 0 {
		customizeBuf.WriteString("REPLACE='\n")
		for _, rp := range replacePaths {
			customizeBuf.WriteString(rp)
			customizeBuf.WriteByte('\n')
		}
		customizeBuf.WriteString("'\n")
	}
	fmt.Fprintf(&customizeBuf, "ui_print \"- OmniForge Systemless Module: %s\"\n", moduleID)
	fmt.Fprintf(&customizeBuf, "ui_print \"- 覆盖文件: %d | 属性覆盖: %d | REPLACE 路径: %d\"\n",
		len(overlays), len(propKeys), len(replacePaths))
	fmt.Fprintf(&customizeBuf, "ui_print \"- Overlay files: %d | System props: %d | Replace dirs: %d\"\n",
		len(overlays), len(propKeys), len(replacePaths))

	type memEntry struct {
		name string
		data []byte
	}
	memEntries := []memEntry{
		{name: "META-INF/com/google/android/update-binary", data: []byte(updateBinary)},
		{name: "META-INF/com/google/android/updater-script", data: []byte(updaterScript)},
		{name: "module.prop", data: []byte(moduleProp)},
		{name: "customize.sh", data: []byte(customizeBuf.String())},
	}
	if len(propKeys) > 0 {
		var propBuf strings.Builder
		propBuf.WriteString("# Generated by OmniForge Universal Systemless Module Builder\n")
		for _, k := range propKeys {
			propBuf.WriteString(k)
			propBuf.WriteByte('=')
			propBuf.WriteString(propMap[k])
			propBuf.WriteByte('\n')
		}
		memEntries = append(memEntries, memEntry{
			name: "system.prop",
			data: []byte(propBuf.String()),
		})
	}

	// Build overlay path set so .replace markers never collide with explicit overlays.
	overlaySet := make(map[string]bool, len(overlays))
	for _, ov := range overlays {
		overlaySet[ov.destPath] = true
	}
	for _, rp := range replacePaths {
		marker := path.Join(strings.TrimLeft(rp, "/"), ".replace")
		if !overlaySet[marker] && !isReservedModuleEntry(marker) {
			memEntries = append(memEntries, memEntry{name: marker, data: []byte{}})
		}
	}

	// Write atomically via temp file in OutputDir.
	tmpFile, err := os.CreateTemp(absOutDir, ".omniforge-sysmod-*.tmp")
	if err != nil {
		return UniversalModuleResult{}, apperr.Wrap(apperr.CodeStateSaveFailed, "无法创建临时模块 ZIP 文件。", absOutDir, err)
	}
	tmpPath := tmpFile.Name()
	committed := false
	defer func() {
		if !committed {
			_ = os.Remove(tmpPath)
		}
	}()

	zw := zip.NewWriter(tmpFile)
	expectedHashes := make(map[string]string, len(memEntries)+len(overlays))

	writeBytesEntry := func(name string, data []byte) error {
		hdr := &zip.FileHeader{
			Name:     name,
			Method:   zip.Deflate,
			Modified: now,
		}
		w, err := zw.CreateHeader(hdr)
		if err != nil {
			return err
		}
		if _, err := w.Write(data); err != nil {
			return err
		}
		sum := sha256.Sum256(data)
		expectedHashes[name] = hex.EncodeToString(sum[:])
		return nil
	}

	for _, me := range memEntries {
		if err := ctx.Err(); err != nil {
			_ = zw.Close()
			_ = tmpFile.Close()
			return UniversalModuleResult{}, err
		}
		if err := writeBytesEntry(me.name, me.data); err != nil {
			_ = zw.Close()
			_ = tmpFile.Close()
			return UniversalModuleResult{}, apperr.Wrap(apperr.CodeStateSaveFailed, "写入模块元信息条目失败。", me.name, err)
		}
	}

	for _, ov := range overlays {
		if err := ctx.Err(); err != nil {
			_ = zw.Close()
			_ = tmpFile.Close()
			return UniversalModuleResult{}, err
		}
		src, err := workRoot.Open(ov.relNative)
		if err != nil {
			_ = zw.Close()
			_ = tmpFile.Close()
			return UniversalModuleResult{}, apperr.Wrap(apperr.CodeFileNotFound, "无法读取工作目录覆盖文件。", ov.relPosix, err)
		}
		hdr := &zip.FileHeader{
			Name:     ov.destPath,
			Method:   zip.Deflate,
			Modified: now,
		}
		w, err := zw.CreateHeader(hdr)
		if err != nil {
			_ = src.Close()
			_ = zw.Close()
			_ = tmpFile.Close()
			return UniversalModuleResult{}, apperr.Wrap(apperr.CodeStateSaveFailed, "创建模块覆盖文件条目失败。", ov.destPath, err)
		}
		h := sha256.New()
		_, copyErr := io.Copy(io.MultiWriter(w, h), src)
		closeErr := src.Close()
		if copyErr != nil || closeErr != nil {
			_ = zw.Close()
			_ = tmpFile.Close()
			if copyErr != nil {
				return UniversalModuleResult{}, apperr.Wrap(apperr.CodeStateSaveFailed, "复制覆盖文件内容到 ZIP 失败。", ov.relPosix, copyErr)
			}
			return UniversalModuleResult{}, apperr.Wrap(apperr.CodeStateSaveFailed, "关闭覆盖源文件失败。", ov.relPosix, closeErr)
		}
		expectedHashes[ov.destPath] = hex.EncodeToString(h.Sum(nil))
	}

	if err := zw.Close(); err != nil {
		_ = tmpFile.Close()
		return UniversalModuleResult{}, apperr.Wrap(apperr.CodeStateSaveFailed, "封装模块 ZIP 失败。", tmpPath, err)
	}
	if err := tmpFile.Sync(); err != nil {
		_ = tmpFile.Close()
		return UniversalModuleResult{}, apperr.Wrap(apperr.CodeStateSaveFailed, "同步落盘模块 ZIP 失败。", tmpPath, err)
	}
	if err := tmpFile.Close(); err != nil {
		return UniversalModuleResult{}, apperr.Wrap(apperr.CodeStateSaveFailed, "关闭临时模块 ZIP 失败。", tmpPath, err)
	}

	// Independent readback verification of every entry before renaming into place.
	verified, err := verifyZipEntries(tmpPath, expectedHashes)
	if err != nil {
		return UniversalModuleResult{}, err
	}

	zipBytes, zipSHA256, err := hashFile(tmpPath)
	if err != nil {
		return UniversalModuleResult{}, apperr.Wrap(apperr.CodeStateSaveFailed, "计算模块 ZIP 校验和失败。", tmpPath, err)
	}

	finalZipPath := filepath.Join(absOutDir, moduleID+".zip")
	if err := os.Rename(tmpPath, finalZipPath); err != nil {
		return UniversalModuleResult{}, apperr.Wrap(apperr.CodeStateSaveFailed, "原子提交最终模块 ZIP 失败。", finalZipPath, err)
	}
	committed = true

	return UniversalModuleResult{
		OutputDir:       absOutDir,
		ZipPath:         finalZipPath,
		ZipBytes:        zipBytes,
		ZipSHA256:       zipSHA256,
		ModuleID:        moduleID,
		OverlayFiles:    len(overlays),
		PropCount:       len(propKeys),
		ReplaceCount:    len(replacePaths),
		VerifiedEntries: verified,
	}, nil
}

func verifyZipEntries(zipPath string, expectedHashes map[string]string) (int, error) {
	zr, err := zip.OpenReader(zipPath)
	if err != nil {
		return 0, apperr.Wrap(apperr.CodeCorruptedInput, "通用模块 ZIP 回读校验失败。", zipPath, err)
	}
	defer zr.Close()

	verified := 0
	for _, f := range zr.File {
		want, ok := expectedHashes[f.Name]
		if !ok {
			return 0, apperr.New(apperr.CodeCorruptedInput, "通用模块 ZIP 包含预期外条目。", f.Name)
		}
		rc, err := f.Open()
		if err != nil {
			return 0, apperr.Wrap(apperr.CodeCorruptedInput, "无法打开模块 ZIP 条目进行回读。", f.Name, err)
		}
		h := sha256.New()
		_, copyErr := io.Copy(h, rc)
		closeErr := rc.Close()
		if copyErr != nil || closeErr != nil || hex.EncodeToString(h.Sum(nil)) != want {
			return 0, apperr.New(apperr.CodeCorruptedInput, "通用模块 ZIP 条目回读哈希校验不一致。", f.Name)
		}
		verified++
	}
	if verified != len(expectedHashes) {
		return 0, apperr.New(apperr.CodeCorruptedInput, "通用模块 ZIP 条目总数与预期不符。", zipPath)
	}
	return verified, nil
}

func hashFile(filePath string) (int64, string, error) {
	f, err := os.Open(filePath)
	if err != nil {
		return 0, "", err
	}
	defer f.Close()
	h := sha256.New()
	n, err := io.Copy(h, f)
	if err != nil {
		return 0, "", err
	}
	return n, hex.EncodeToString(h.Sum(nil)), nil
}

func sanitizeDefaultModuleID(raw string) string {
	var b strings.Builder
	for _, r := range raw {
		if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '_' || r == '-' || r == '.' {
			b.WriteRune(r)
		} else {
			b.WriteByte('_')
		}
	}
	out := b.String()
	if out == "" || strings.Contains(out, "..") {
		return "omniforge_mod_system"
	}
	return out
}

func validateModuleID(id string) error {
	if id == "" || len(id) > 64 || strings.Contains(id, "..") || !validModuleIDPattern.MatchString(id) {
		return apperr.New(apperr.CodeInvalidPath,
			"模块 ID 仅允许使用字母、数字、点、下划线和短横线（^[a-zA-Z0-9._-]+$），且不得包含 ..。", id)
	}
	return nil
}

func validateSingleLineMeta(field, val string) error {
	if !utf8.ValidString(val) || strings.ContainsAny(val, "\r\n\x00") {
		return apperr.New(apperr.CodeInvalidPath,
			fmt.Sprintf("模块元信息字段 %s 包含非法换行或控制字符。", field), field)
	}
	return nil
}

func sanitizeWorkTreeRelPath(raw string) (relPosix string, relNative string, err error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return "", "", apperr.New(apperr.CodeInvalidPath, "覆盖文件路径不能为空。", raw)
	}
	if strings.ContainsAny(trimmed, "\r\n\x00") {
		return "", "", apperr.New(apperr.CodeInvalidPath, "覆盖文件路径包含非法控制字符。", raw)
	}
	slashed := filepath.ToSlash(trimmed)
	if strings.HasPrefix(slashed, "/") || strings.HasPrefix(trimmed, `\`) {
		return "", "", apperr.New(apperr.CodeInvalidPath, "覆盖文件路径必须为工作目录内的相对路径。", raw)
	}
	native := filepath.Clean(filepath.FromSlash(slashed))
	if !filepath.IsLocal(native) || native == "." {
		return "", "", apperr.New(apperr.CodeInvalidPath, "检测到非法路径穿越，覆盖文件必须严格位于工作目录内。", raw)
	}
	posix := strings.Trim(filepath.ToSlash(native), "/")
	for _, seg := range strings.Split(posix, "/") {
		if seg == ".." || seg == "" {
			return "", "", apperr.New(apperr.CodeInvalidPath, "检测到非法路径段，已拒绝。", raw)
		}
	}
	return posix, native, nil
}

func validateReplacePath(p string) error {
	if p == "" || !strings.HasPrefix(p, "/") {
		return apperr.New(apperr.CodeInvalidPath, "REPLACE 路径必须以 / 开头。", p)
	}
	for _, r := range p {
		if r < 0x20 || r == 0x7f || unicode.IsSpace(r) {
			return apperr.New(apperr.CodeInvalidPath, "REPLACE 路径包含空白或控制字符，已拒绝执行。", p)
		}
	}
	if strings.ContainsAny(p, "'\"`$\\;|&<>()!#*?[]{}") {
		return apperr.New(apperr.CodeInvalidPath, "REPLACE 路径包含不安全的 Shell 元字符，已拒绝生成模块。", p)
	}
	for _, seg := range strings.Split(p, "/") {
		if seg == ".." {
			return apperr.New(apperr.CodeInvalidPath, "REPLACE 路径包含目录穿越（..），已拒绝生成模块。", p)
		}
	}
	return nil
}

func isReservedModuleEntry(dest string) bool {
	low := strings.ToLower(strings.TrimLeft(dest, "/"))
	switch low {
	case "module.prop", "system.prop", "customize.sh", "meta-inf":
		return true
	}
	return strings.HasPrefix(low, "meta-inf/")
}
