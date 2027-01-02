package propedit

import (
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"omniforge/internal/core/apperr"
	"omniforge/internal/core/safepath"
)

// PropSourceEntry identifies one file/line definition of a property key in load order.
type PropSourceEntry struct {
	Partition string `json:"partition"`
	RelFile   string `json:"relFile"`
	Line      int    `json:"line"`
	Value     string `json:"value"`
	Rank      int    `json:"rank"`
}

// PropChainItem describes the full override chain for one property key across all scanned partitions.
type PropChainItem struct {
	Key                string            `json:"key"`
	EffectiveValue     string            `json:"effectiveValue"`
	EffectivePartition string            `json:"effectivePartition"`
	EffectiveFile      string            `json:"effectiveFile"`
	EffectiveLine      int               `json:"effectiveLine"`
	Sources            []PropSourceEntry `json:"sources"`
	HasConflict        bool              `json:"hasConflict"`
	RuleTag            string            `json:"ruleTag,omitempty"`
}

// ModelConsistencyItem checks cross-partition consistency for key identity/version props.
type ModelConsistencyItem struct {
	Key               string            `json:"key"`
	ValuesByPartition map[string]string `json:"valuesByPartition"`
	Consistent        bool              `json:"consistent"`
	UniqueValues      []string          `json:"uniqueValues"`
	RuleTag           string            `json:"ruleTag,omitempty"`
}

// PropOverrideChainReport is the REQ-04 analysis output.
type PropOverrideChainReport struct {
	RootDir          string                 `json:"rootDir"`
	FilesScanned     []string               `json:"filesScanned"`
	TotalKeys        int                    `json:"totalKeys"`
	ConflictCount    int                    `json:"conflictCount"`
	Items            []PropChainItem        `json:"items"`
	ModelConsistency []ModelConsistencyItem `json:"modelConsistency"`
	ConsistentAll    bool                   `json:"consistentAll"`
	Markdown         string                 `json:"markdown"`
}

// PropAlignRequest requests dry-run diff or atomic apply for cross-partition prop alignment.
type PropAlignRequest struct {
	TargetRoot   string            `json:"targetRoot"`
	DonorRoot    string            `json:"donorRoot,omitempty"`
	BaseRoot     string            `json:"baseRoot,omitempty"`
	Mode         string            `json:"mode"` // base | donor | manual
	ManualValues map[string]string `json:"manualValues,omitempty"`
	Keys         []string          `json:"keys,omitempty"` // empty = all inconsistent model keys
	DryRun       bool              `json:"dryRun"`
	SnapshotRoot string            `json:"-"` // External snapshot root outside TargetRoot (never pollutes worktree)
}

// PropAlignLineChange records a single line value change inside one prop file.
type PropAlignLineChange struct {
	Key      string `json:"key"`
	Line     int    `json:"line"`
	OldValue string `json:"oldValue"`
	NewValue string `json:"newValue"`
}

// PropAlignFileDiff shows per-file changes and unified diff before/after applying alignment.
type PropAlignFileDiff struct {
	RelFile     string                `json:"relFile"`
	Changes     []PropAlignLineChange `json:"changes"`
	UnifiedDiff string                `json:"unifiedDiff"`
}

// PropAlignResult summarizes the planned or applied consistency alignment.
type PropAlignResult struct {
	DryRun       bool                `json:"dryRun"`
	TouchedFiles int                 `json:"touchedFiles"`
	ChangedKeys  int                 `json:"changedKeys"`
	Diffs        []PropAlignFileDiff `json:"diffs"`
	SnapshotDir  string              `json:"snapshotDir,omitempty"`
}

var propRuleTags = map[string]string{
	"ro.product.mod_device":        "5G 开关",
	"ro.build.version.sdk":         "GSI 兼容",
	"ro.build.version.incremental": "功能/版本对齐",
}

var modelConsistencyKeys = []string{
	"ro.product.model",
	"ro.product.brand",
	"ro.product.device",
	"ro.product.name",
	"ro.product.manufacturer",
	"ro.build.product",
	"ro.build.fingerprint",
	"ro.build.version.sdk",
	"ro.build.version.release",
	"ro.build.version.incremental",
	"ro.build.version.security_patch",
	"ro.product.mod_device",
}

type scannedPropFile struct {
	absPath   string
	relFile   string
	partition string
	rank      int
}

func classifyPropFile(relSlash string) (partition string, rank int) {
	lower := strings.ToLower(relSlash)
	base := filepath.Base(lower)
	isDefaultFile := base == "default.prop" || base == "prop.default"
	isBuildProp := base == "build.prop"
	subRank := 1
	if isDefaultFile {
		subRank = 0
	} else if isBuildProp {
		subRank = 2
	}

	var partRank int
	switch {
	case lower == "default.prop" || lower == "prop.default" || strings.HasPrefix(lower, "ramdisk/") || strings.HasPrefix(lower, "first_stage_ramdisk/"):
		return "default", 10 + subRank
	case strings.HasPrefix(lower, "vendor/"):
		partition, partRank = "vendor", 20
	case strings.HasPrefix(lower, "system/"):
		partition, partRank = "system", 30
	case strings.HasPrefix(lower, "product/"):
		partition, partRank = "product", 40
	case strings.HasPrefix(lower, "system_ext/"):
		partition, partRank = "system_ext", 50
	case strings.HasPrefix(lower, "odm/"):
		partition, partRank = "odm", 60
	case isBuildProp && !strings.Contains(lower, "/"):
		partition, partRank = "root", 30
	default:
		if isDefaultFile {
			return "default", 10
		}
		parts := strings.Split(lower, "/")
		if len(parts) > 1 {
			partition, partRank = parts[0], 70
		} else {
			partition, partRank = "other", 70
		}
	}
	return partition, partRank + subRank
}

func discoverPropFilesInLoadOrder(rootDir string) ([]scannedPropFile, error) {
	cleanRoot := filepath.Clean(strings.TrimSpace(rootDir))
	if cleanRoot == "" || cleanRoot == "." {
		return nil, apperr.New(apperr.CodeInvalidPath, "工作树目录不能为空。", rootDir)
	}
	st, err := os.Stat(cleanRoot)
	if err != nil || !st.IsDir() {
		return nil, apperr.Wrap(apperr.CodeFileNotFound, "工作树目录不存在。", cleanRoot, err)
	}

	var files []scannedPropFile
	err = filepath.WalkDir(cleanRoot, func(p string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return nil
		}
		rel, rErr := filepath.Rel(cleanRoot, p)
		if rErr != nil {
			return nil
		}
		slash := filepath.ToSlash(rel)
		if d.IsDir() {
			base := strings.ToLower(d.Name())
			if strings.HasPrefix(base, ".") && base != "." {
				return filepath.SkipDir
			}
			if strings.Count(slash, "/") > 4 {
				return filepath.SkipDir
			}
			return nil
		}
		baseLower := strings.ToLower(d.Name())
		if !strings.HasSuffix(baseLower, ".prop") && baseLower != "prop.default" {
			return nil
		}
		if d.Type()&os.ModeSymlink != 0 {
			return nil
		}
		if safepath.EnsureSafeTarget(cleanRoot, p) != nil {
			return nil
		}
		part, rank := classifyPropFile(slash)
		files = append(files, scannedPropFile{
			absPath:   p,
			relFile:   slash,
			partition: part,
			rank:      rank,
		})
		return nil
	})
	if err != nil {
		return nil, err
	}

	sort.Slice(files, func(i, j int) bool {
		if files[i].rank != files[j].rank {
			return files[i].rank < files[j].rank
		}
		return files[i].relFile < files[j].relFile
	})
	return files, nil
}

// AnalyzeOverrideChain parses all prop files under rootDir in Android load order
// (default -> vendor -> system -> product -> system_ext -> odm) and returns the
// effective value, conflict status, rule tags, and cross-partition model consistency (REQ-04).
func AnalyzeOverrideChain(rootDir string) (PropOverrideChainReport, error) {
	files, err := discoverPropFilesInLoadOrder(rootDir)
	if err != nil {
		return PropOverrideChainReport{}, err
	}

	report := PropOverrideChainReport{
		RootDir:          filepath.Clean(rootDir),
		FilesScanned:     make([]string, 0, len(files)),
		Items:            []PropChainItem{},
		ModelConsistency: []ModelConsistencyItem{},
		ConsistentAll:    true,
	}

	byKey := map[string][]PropSourceEntry{}
	for _, f := range files {
		raw, rErr := os.ReadFile(f.absPath)
		if rErr != nil || len(raw) > maxDocumentBytes {
			continue
		}
		report.FilesScanned = append(report.FilesScanned, f.relFile)
		props := readProperties(string(raw))
		for _, pr := range props {
			byKey[pr.Key] = append(byKey[pr.Key], PropSourceEntry{
				Partition: f.partition,
				RelFile:   f.relFile,
				Line:      pr.Line,
				Value:     pr.Value,
				Rank:      f.rank,
			})
		}
	}

	keys := make([]string, 0, len(byKey))
	for k := range byKey {
		keys = append(keys, k)
	}
	sort.Strings(keys)

	for _, k := range keys {
		srcs := byKey[k]
		last := srcs[len(srcs)-1]
		valSet := map[string]bool{}
		for _, s := range srcs {
			valSet[s.Value] = true
		}
		conflict := len(srcs) > 1 && len(valSet) > 1
		if conflict {
			report.ConflictCount++
		}
		report.Items = append(report.Items, PropChainItem{
			Key:                k,
			EffectiveValue:     last.Value,
			EffectivePartition: last.Partition,
			EffectiveFile:      last.RelFile,
			EffectiveLine:      last.Line,
			Sources:            srcs,
			HasConflict:        conflict,
			RuleTag:            propRuleTags[k],
		})
	}
	report.TotalKeys = len(report.Items)

	// Cross-partition consistency for core identity & version keys
	for _, mk := range modelConsistencyKeys {
		srcs, exists := byKey[mk]
		if !exists || len(srcs) == 0 {
			continue
		}
		byPart := map[string]string{}
		uniqMap := map[string]bool{}
		for _, s := range srcs {
			byPart[s.Partition] = s.Value
			uniqMap[s.Value] = true
		}
		uniq := make([]string, 0, len(uniqMap))
		for v := range uniqMap {
			uniq = append(uniq, v)
		}
		sort.Strings(uniq)
		consistent := len(uniq) <= 1
		if !consistent {
			report.ConsistentAll = false
		}
		report.ModelConsistency = append(report.ModelConsistency, ModelConsistencyItem{
			Key:               mk,
			ValuesByPartition: byPart,
			Consistent:        consistent,
			UniqueValues:      uniq,
			RuleTag:           propRuleTags[mk],
		})
	}

	report.Markdown = renderOverrideChainMarkdown(report)
	return report, nil
}

// PlanOrApplyConsistencyAlign computes (DryRun=true) or applies with backup snapshot (DryRun=false)
// a minimal per-file diff touching only inconsistent property definitions (REQ-04).
func PlanOrApplyConsistencyAlign(req PropAlignRequest) (PropAlignResult, error) {
	mode := strings.ToLower(strings.TrimSpace(req.Mode))
	if mode != "base" && mode != "donor" && mode != "manual" {
		return PropAlignResult{}, apperr.New(apperr.CodeInvalidPath, "不支持的对齐模式（可选 base / donor / manual）。", req.Mode)
	}
	targetReport, err := AnalyzeOverrideChain(req.TargetRoot)
	if err != nil {
		return PropAlignResult{}, err
	}

	var refMap map[string]string
	switch mode {
	case "base":
		srcRoot := strings.TrimSpace(req.BaseRoot)
		if srcRoot == "" {
			srcRoot = req.TargetRoot
		}
		refRep, rErr := AnalyzeOverrideChain(srcRoot)
		if rErr != nil {
			return PropAlignResult{}, rErr
		}
		refMap = effectiveMapFromChain(refRep)
	case "donor":
		srcRoot := strings.TrimSpace(req.DonorRoot)
		if srcRoot == "" {
			return PropAlignResult{}, apperr.New(apperr.CodeInvalidPath, "按供体值对齐时请提供供体工作树目录。", "")
		}
		refRep, rErr := AnalyzeOverrideChain(srcRoot)
		if rErr != nil {
			return PropAlignResult{}, rErr
		}
		refMap = effectiveMapFromChain(refRep)
	case "manual":
		for k, v := range req.ManualValues {
			if strings.ContainsAny(k, "\r\n\x00=") || strings.ContainsAny(v, "\r\n\x00") {
				return PropAlignResult{}, apperr.New(apperr.CodeInvalidPath, fmt.Sprintf("手动 Prop 对齐参数包含非法换行或空字符（key=%q）。", k), k)
			}
		}
		refMap = req.ManualValues
	}

	selectedKeys := map[string]bool{}
	if len(req.Keys) > 0 {
		for _, k := range req.Keys {
			if tk := strings.TrimSpace(k); tk != "" {
				selectedKeys[tk] = true
			}
		}
	} else {
		// Default: ONLY touch inconsistent model keys!
		for _, mc := range targetReport.ModelConsistency {
			if !mc.Consistent {
				selectedKeys[mc.Key] = true
			}
		}
	}

	// Build per-file line edits ONLY where existing value differs from desired value.
	fileEdits := map[string][]PropAlignLineChange{}
	for _, item := range targetReport.Items {
		if !selectedKeys[item.Key] {
			continue
		}
		desired, ok := refMap[item.Key]
		if !ok || strings.TrimSpace(desired) == "" {
			continue
		}
		for _, src := range item.Sources {
			if src.Value == desired {
				continue
			}
			fileEdits[src.RelFile] = append(fileEdits[src.RelFile], PropAlignLineChange{
				Key:      item.Key,
				Line:     src.Line,
				OldValue: src.Value,
				NewValue: desired,
			})
		}
	}

	relFiles := make([]string, 0, len(fileEdits))
	for rf := range fileEdits {
		relFiles = append(relFiles, rf)
	}
	sort.Strings(relFiles)

	result := PropAlignResult{
		DryRun: req.DryRun,
		Diffs:  make([]PropAlignFileDiff, 0, len(relFiles)),
	}

	var snapshotDir string
	if !req.DryRun && len(relFiles) > 0 {
		snapBase := strings.TrimSpace(req.SnapshotRoot)
		if snapBase == "" {
			// Store snapshot outside TargetRoot so partition worktree is never polluted!
			snapBase = filepath.Join(os.TempDir(), "omniforge-prop-align-snapshots")
		}
		if err := os.MkdirAll(snapBase, 0o755); err != nil {
			return PropAlignResult{}, err
		}
		createdSnap, err := os.MkdirTemp(snapBase, "prop-align-"+time.Now().Format("20060102-150405")+"-*")
		if err != nil {
			return PropAlignResult{}, err
		}
		snapshotDir = createdSnap
	}

	type writtenBackup struct {
		absPath string
		orig    []byte
	}
	var written []writtenBackup
	rollbackWritten := func() {
		for i := len(written) - 1; i >= 0; i-- {
			_ = safepath.WriteFileInRoot(req.TargetRoot, written[i].absPath, written[i].orig, 0o644)
		}
	}

	for _, rel := range relFiles {
		absPath := filepath.Join(filepath.Clean(req.TargetRoot), filepath.FromSlash(rel))
		if err := safepath.EnsureSafeTarget(req.TargetRoot, absPath); err != nil {
			rollbackWritten()
			return PropAlignResult{}, err
		}
		rawBytes, err := os.ReadFile(absPath)
		if err != nil {
			rollbackWritten()
			return PropAlignResult{}, apperr.Wrap(apperr.CodeFileNotFound, "读取待对齐 prop 文件失败。", rel, err)
		}
		if err := validateDocument(string(rawBytes)); err != nil {
			rollbackWritten()
			return PropAlignResult{}, err
		}

		changes := fileEdits[rel]
		for _, ch := range changes {
			if strings.ContainsAny(ch.NewValue, "\r\n\x00") {
				rollbackWritten()
				return PropAlignResult{}, apperr.New(apperr.CodeInvalidPath, fmt.Sprintf("属性 %s 的对齐值不能包含换行符或空字节。", ch.Key), ch.Key)
			}
		}
		sort.Slice(changes, func(i, j int) bool { return changes[i].Line < changes[j].Line })
		byLine := map[int]PropAlignLineChange{}
		for _, ch := range changes {
			byLine[ch.Line] = ch
		}

		origLines := strings.SplitAfter(string(rawBytes), "\n")
		newLines := make([]string, len(origLines))
		var diffBuf strings.Builder
		fmt.Fprintf(&diffBuf, "--- a/%s\n+++ b/%s\n", rel, rel)
		for idx, rawLine := range origLines {
			lineNo := idx + 1
			ch, hit := byLine[lineNo]
			if !hit {
				newLines[idx] = rawLine
				continue
			}
			parsed, ok := parseLine(rawLine, idx)
			if !ok {
				newLines[idx] = rawLine
				continue
			}
			updated := parsed.prefix + ch.NewValue + parsed.suffix
			newLines[idx] = updated
			fmt.Fprintf(&diffBuf, "@@ -%d,1 +%d,1 @@\n-%s\n+%s\n",
				lineNo, lineNo,
				strings.TrimRight(rawLine, "\r\n"),
				strings.TrimRight(updated, "\r\n"),
			)
		}

		result.Diffs = append(result.Diffs, PropAlignFileDiff{
			RelFile:     rel,
			Changes:     changes,
			UnifiedDiff: diffBuf.String(),
		})
		result.ChangedKeys += len(changes)

		if !req.DryRun {
			snapFile := filepath.Join(snapshotDir, filepath.FromSlash(rel))
			if err := os.MkdirAll(filepath.Dir(snapFile), 0o755); err != nil {
				rollbackWritten()
				return PropAlignResult{}, err
			}
			if err := os.WriteFile(snapFile, rawBytes, 0o644); err != nil {
				rollbackWritten()
				return PropAlignResult{}, err
			}
			if err := safepath.WriteFileInRoot(req.TargetRoot, absPath, []byte(strings.Join(newLines, "")), 0o644); err != nil {
				rollbackWritten()
				return PropAlignResult{}, apperr.Wrap(apperr.CodeStateSaveFailed, "写入对齐后的 prop 文件失败，已自动回滚本批更改。", rel, err)
			}
			written = append(written, writtenBackup{absPath: absPath, orig: rawBytes})
		}
	}

	result.TouchedFiles = len(result.Diffs)
	if !req.DryRun && result.TouchedFiles > 0 {
		result.SnapshotDir = snapshotDir
	}
	return result, nil
}

func effectiveMapFromChain(r PropOverrideChainReport) map[string]string {
	m := make(map[string]string, len(r.Items))
	for _, it := range r.Items {
		m[it.Key] = it.EffectiveValue
	}
	return m
}

func renderOverrideChainMarkdown(r PropOverrideChainReport) string {
	var b strings.Builder
	fmt.Fprintf(&b, "## Prop 覆盖链与机型一致性\n\n")
	fmt.Fprintf(&b, "- 扫描文件：%d · 总键数：%d · 冲突键：%d · 机型一致：`%v`\n\n",
		len(r.FilesScanned), r.TotalKeys, r.ConflictCount, r.ConsistentAll)
	if len(r.ModelConsistency) > 0 {
		fmt.Fprintf(&b, "### 机型与版本一致性\n\n| Key | 标签 | 一致 | 分区值 |\n| --- | --- | --- | --- |\n")
		for _, mc := range r.ModelConsistency {
			parts := make([]string, 0, len(mc.ValuesByPartition))
			for p, v := range mc.ValuesByPartition {
				parts = append(parts, fmt.Sprintf("%s=`%s`", p, v))
			}
			sort.Strings(parts)
			status := "OK"
			if !mc.Consistent {
				status = "CONFLICT"
			}
			fmt.Fprintf(&b, "| `%s` | %s | `%s` | %s |\n", mc.Key, mc.RuleTag, status, strings.Join(parts, ", "))
		}
	}
	return b.String()
}
