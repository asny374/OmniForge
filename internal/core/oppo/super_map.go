package oppo

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"omniforge/internal/core/apperr"
	"omniforge/internal/core/sparse"
)

// SuperCarrierGroup describes one operator/NV-ID group of ordered Android Sparse super shards
// parsed from an OPPO OFP `super_map.csv.txt` manifest (Spec Section 11 item 10).
type SuperCarrierGroup struct {
	NVID    string   `json:"nvId"`
	Carrier string   `json:"carrier,omitempty"`
	Shards  []string `json:"shards"`
}

// SuperMapPlan represents all carrier groups discovered in `super_map.csv.txt`.
type SuperMapPlan struct {
	MapPath string              `json:"mapPath"`
	Groups  []SuperCarrierGroup `json:"groups"`
}

// SuperMergeResult summarizes an ordered, same-carrier super shard merge operation.
type SuperMergeResult struct {
	MapPath        string   `json:"mapPath"`
	NVID           string   `json:"nvId"`
	Carrier        string   `json:"carrier,omitempty"`
	OrderedShards  []string `json:"orderedShards"`
	OutputPath     string   `json:"outputPath"`
	OutputSize     int64    `json:"outputSize"`
	OutputSHA256   string   `json:"outputSha256"`
	ReportPath     string   `json:"reportPath,omitempty"`
}

// ParseSuperMap parses an OPPO OFP `super_map.csv.txt` file into strictly separated carrier/nv_id
// groups while preserving the exact shard sequence declared in the file.
//
// Supported real-world formats:
//  1. Single-row multi-shard CSV: `10010111,CN_OPEN,super.0.aaa.img,super.1.bbb.img,super.2.ccc.img`
//  2. Two-column / three-column per-shard rows sharing the same nv_id:
//     `10010111,CN_OPEN,super.0.aaa.img`
//     `10010111,CN_OPEN,super.1.bbb.img`
func ParseSuperMap(mapPath string) (*SuperMapPlan, error) {
	cleanPath := filepath.Clean(mapPath)
	f, err := os.Open(cleanPath)
	if err != nil {
		return nil, apperr.Wrap(apperr.CodeFileNotFound, "无法打开 super_map.csv.txt 文件。", cleanPath, err)
	}
	defer f.Close()

	groupOrder := make([]string, 0)
	groupByNV := make(map[string]*SuperCarrierGroup)

	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 64<<10), 4<<20)
	lineNo := 0
	for sc.Scan() {
		lineNo++
		line := strings.TrimSpace(strings.TrimPrefix(sc.Text(), "\uFEFF"))
		if line == "" || strings.HasPrefix(line, "#") || strings.HasPrefix(line, "//") {
			continue
		}
		// Split by comma or tab.
		sep := ","
		if !strings.Contains(line, ",") && strings.Contains(line, "\t") {
			sep = "\t"
		}
		rawCols := strings.Split(line, sep)
		cols := make([]string, 0, len(rawCols))
		for _, c := range rawCols {
			c = strings.Trim(strings.TrimSpace(c), `"'`)
			if c != "" {
				cols = append(cols, c)
			}
		}
		if len(cols) < 2 {
			continue
		}
		// Skip header rows such as `nv_id,region,super_0,...`
		firstLow := strings.ToLower(cols[0])
		if firstLow == "nv_id" || firstLow == "nvid" || firstLow == "operator" || firstLow == "carrier" || firstLow == "id" {
			continue
		}

		nvID := cols[0]
		carrier := ""
		shards := make([]string, 0, len(cols)-1)
		for idx := 1; idx < len(cols); idx++ {
			col := cols[idx]
			low := strings.ToLower(col)
			if strings.HasSuffix(low, ".img") || strings.HasSuffix(low, ".bin") {
				shards = append(shards, col)
			} else if idx == 1 && carrier == "" {
				carrier = col
			}
		}
		if len(shards) == 0 {
			continue
		}
		g, exists := groupByNV[nvID]
		if !exists {
			g = &SuperCarrierGroup{NVID: nvID, Carrier: carrier}
			groupByNV[nvID] = g
			groupOrder = append(groupOrder, nvID)
		} else if g.Carrier == "" && carrier != "" {
			g.Carrier = carrier
		}
		for _, sh := range shards {
			// Avoid accidental duplicate adjacent entry if repeated in map.
			dup := false
			for _, existing := range g.Shards {
				if strings.EqualFold(existing, sh) {
					dup = true
					break
				}
			}
			if !dup {
				g.Shards = append(g.Shards, sh)
			}
		}
	}
	if err := sc.Err(); err != nil {
		return nil, apperr.Wrap(apperr.CodeCorruptedInput, "读取 super_map.csv.txt 失败。", cleanPath, err)
	}
	if len(groupOrder) == 0 {
		return nil, apperr.New(apperr.CodeCorruptedInput, "super_map.csv.txt 中未解析到任何运营商 super 分片映射条目。", cleanPath)
	}
	groups := make([]SuperCarrierGroup, 0, len(groupOrder))
	for _, nv := range groupOrder {
		groups = append(groups, *groupByNV[nv])
	}
	return &SuperMapPlan{
		MapPath: cleanPath,
		Groups:  groups,
	}, nil
}

// MergeSuperFromMap merges same-carrier Android Sparse super shards strictly in the order
// declared by `super_map.csv.txt` using pure-Go streaming `sparse.UnsparseMultiToFile`
// (Spec Section 11 item 10: never mix carriers or reorder shards).
func MergeSuperFromMap(ctx context.Context, inputPath, outDir, targetNVID string, progress ProgressFunc) (*SuperMergeResult, error) {
	cleanIn := filepath.Clean(inputPath)
	mapPath := cleanIn
	searchDir := filepath.Dir(cleanIn)
	if st, err := os.Stat(cleanIn); err == nil && st.IsDir() {
		searchDir = cleanIn
		candidates := []string{
			filepath.Join(cleanIn, "super_map.csv.txt"),
			filepath.Join(cleanIn, "images", "super_map.csv.txt"),
		}
		found := ""
		for _, c := range candidates {
			if _, sErr := os.Stat(c); sErr == nil {
				found = c
				searchDir = filepath.Dir(c)
				break
			}
		}
		if found == "" {
			return nil, apperr.New(apperr.CodeFileNotFound, "目录中未找到 super_map.csv.txt，无法按运营商顺序合并 super 分片。", cleanIn)
		}
		mapPath = found
	}

	if progress != nil {
		progress(5, "正在解析 super_map.csv.txt 运营商分片映射")
	}
	plan, err := ParseSuperMap(mapPath)
	if err != nil {
		return nil, err
	}

	var chosen *SuperCarrierGroup
	nvFilter := strings.TrimSpace(targetNVID)
	if nvFilter != "" {
		for i := range plan.Groups {
			g := &plan.Groups[i]
			if strings.EqualFold(g.NVID, nvFilter) || (g.Carrier != "" && strings.EqualFold(g.Carrier, nvFilter)) {
				chosen = g
				break
			}
		}
		if chosen == nil {
			avail := make([]string, 0, len(plan.Groups))
			for _, g := range plan.Groups {
				if g.Carrier != "" {
					avail = append(avail, fmt.Sprintf("%s(%s)", g.NVID, g.Carrier))
				} else {
					avail = append(avail, g.NVID)
				}
			}
			sort.Strings(avail)
			return nil, apperr.New(apperr.CodeCorruptedInput, fmt.Sprintf("super_map.csv.txt 中不存在运营商/NV-ID %q（可选：%s）。", nvFilter, strings.Join(avail, ", ")), mapPath)
		}
	} else if len(plan.Groups) == 1 {
		chosen = &plan.Groups[0]
	} else {
		avail := make([]string, 0, len(plan.Groups))
		for _, g := range plan.Groups {
			if g.Carrier != "" {
				avail = append(avail, fmt.Sprintf("%s(%s)", g.NVID, g.Carrier))
			} else {
				avail = append(avail, g.NVID)
			}
		}
		return nil, apperr.New(
			apperr.CodeCorruptedInput,
			fmt.Sprintf("super_map.csv.txt 包含 %d 组不同运营商分片（%s）；为防止跨运营商混拼损坏镜像，请在参数 nv_id 中明确指定唯一运营商。", len(plan.Groups), strings.Join(avail, ", ")),
			mapPath,
		)
	}

	// Resolve and validate every shard strictly in map order before merging.
	resolvedPaths := make([]string, 0, len(chosen.Shards))
	for _, rawShard := range chosen.Shards {
		rel, pErr := safeRelativeEntryPath(rawShard)
		if pErr != nil {
			return nil, pErr
		}
		full := filepath.Join(searchDir, rel)
		if _, sErr := os.Stat(full); sErr != nil {
			// Also check `<searchDir>/images/<rel>` if super_map lived at unpacked root.
			alt := filepath.Join(searchDir, "images", rel)
			if _, aErr := os.Stat(alt); aErr == nil {
				full = alt
			} else {
				return nil, apperr.Wrap(apperr.CodeFileNotFound, fmt.Sprintf("缺少运营商 %s 声明的 super 分片：%s", chosen.NVID, rawShard), full, sErr)
			}
		}
		hdr, isSparse, iErr := sparse.Inspect(full)
		if iErr != nil {
			return nil, iErr
		}
		if !isSparse || hdr == nil {
			return nil, apperr.New(apperr.CodeCorruptedInput, fmt.Sprintf("super 分片 %s 不是有效的 Android Sparse 镜像，拒绝合并。", rawShard), full)
		}
		resolvedPaths = append(resolvedPaths, full)
	}

	if err := os.MkdirAll(filepath.Clean(outDir), 0o755); err != nil {
		return nil, apperr.Wrap(apperr.CodeImageUnpackFailed, "无法创建 super 合并输出目录。", outDir, err)
	}
	safeNV := sanitizeFileToken(chosen.NVID)
	cleanOutDir := filepath.Clean(outDir)
	outPath := filepath.Join(cleanOutDir, fmt.Sprintf("super.%s.raw.img", safeNV))
	tmpFile, tErr := os.CreateTemp(cleanOutDir, ".super-merge-*.tmp")
	if tErr != nil {
		return nil, apperr.Wrap(apperr.CodeImageUnpackFailed, "无法创建 super 合并临时文件。", cleanOutDir, tErr)
	}
	tmpPath := tmpFile.Name()
	_ = tmpFile.Close()
	_ = os.Remove(tmpPath)
	committed := false
	defer func() {
		if !committed {
			_ = os.Remove(tmpPath)
		}
	}()

	if progress != nil {
		progress(15, fmt.Sprintf("正在按 super_map.csv.txt 顺序流式合并运营商 %s 的 %d 个 Sparse 分片", chosen.NVID, len(resolvedPaths)))
	}
	err = sparse.UnsparseMultiToFile(ctx, resolvedPaths, tmpPath, func(written, total int64) {
		if progress != nil && total > 0 {
			pct := 15 + 75*float64(written)/float64(total)
			progress(pct, fmt.Sprintf("正在流式合并 super.raw.img (%d / %d MiB)", written>>20, total>>20))
		}
	})
	if err != nil {
		return nil, err
	}

	if progress != nil {
		progress(93, "正在计算合并后 super.raw.img 的 SHA-256 指纹")
	}
	outSHA, outSize, err := sha256File(ctx, tmpPath)
	if err != nil {
		return nil, err
	}
	if err := os.Rename(tmpPath, outPath); err != nil {
		_ = os.Remove(outPath)
		if err2 := os.Rename(tmpPath, outPath); err2 != nil {
			return nil, apperr.Wrap(apperr.CodeImageRepackFailed, "原子落盘合并后的 super.raw.img 失败。", outPath, err2)
		}
	}
	committed = true
	res := &SuperMergeResult{
		MapPath:       mapPath,
		NVID:          chosen.NVID,
		Carrier:       chosen.Carrier,
		OrderedShards: append([]string{}, chosen.Shards...),
		OutputPath:    outPath,
		OutputSize:    outSize,
		OutputSHA256:  outSHA,
	}
	reportPath := filepath.Join(filepath.Clean(outDir), "super-merge-report.json")
	res.ReportPath = reportPath
	raw, _ := json.MarshalIndent(res, "", "  ")
	if wErr := os.WriteFile(reportPath, raw, 0o644); wErr != nil {
		return nil, apperr.Wrap(apperr.CodeStateSaveFailed, "无法保存 super 合并报告。", reportPath, wErr)
	}
	if progress != nil {
		progress(100, fmt.Sprintf("已按 %s 顺序合并 %d 个 super 分片", chosen.NVID, len(resolvedPaths)))
	}
	return res, nil
}

// sanitizeFileToken restricts an nv_id token to safe cross-platform filename characters ([A-Za-z0-9._-])
// and eliminates traversal sequences (`..`) or Windows forbidden chars (`* ? " < > | : / \`).
func sanitizeFileToken(raw string) string {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return "default"
	}
	var b strings.Builder
	b.Grow(len(raw))
	for i := 0; i < len(raw); i++ {
		c := raw[i]
		if (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9') || c == '-' || c == '_' || c == '.' {
			b.WriteByte(c)
		} else {
			b.WriteByte('_')
		}
	}
	out := b.String()
	for strings.Contains(out, "..") {
		out = strings.ReplaceAll(out, "..", "_")
	}
	out = strings.Trim(out, "._")
	if out == "" {
		return "default"
	}
	return out
}
