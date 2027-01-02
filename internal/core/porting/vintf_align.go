package porting

import (
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"

	"omniforge/internal/core/apperr"
	"omniforge/internal/core/safepath"
)

// VintfAlignedItem represents one aligned HAL entry keyed by (interface, instance, version, format) (REQ-05).
type VintfAlignedItem struct {
	Key                   string `json:"key"`
	Interface             string `json:"interface"`
	Instance              string `json:"instance"`
	Format                string `json:"format,omitempty"`
	DonorFile             string `json:"donorFile,omitempty"`
	BaseFile              string `json:"baseFile,omitempty"`
	DonorVersion          string `json:"donorVersion,omitempty"`
	BaseVersion           string `json:"baseVersion,omitempty"`
	Status                string `json:"status"` // base_only | donor_only | version_diff | matrix_required_missing | matched
	MatrixRequiredMissing bool   `json:"matrixRequiredMissing"`
	MatrixSourceFile      string `json:"matrixSourceFile,omitempty"`
	MatrixRequiredVersion string `json:"matrixRequiredVersion,omitempty"`
	DonorRawBlock         string `json:"donorRawBlock,omitempty"`
	BaseRawBlock          string `json:"baseRawBlock,omitempty"`
}

// VintfAlignReport holds the full alignment comparison across donor & base VINTF XML trees (REQ-05).
type VintfAlignReport struct {
	DonorRoot             string             `json:"donorRoot"`
	BaseRoot              string             `json:"baseRoot"`
	DonorManifestFiles    []string           `json:"donorManifestFiles"`
	BaseManifestFiles     []string           `json:"baseManifestFiles"`
	MatrixFiles           []string           `json:"matrixFiles"`
	Items                 []VintfAlignedItem `json:"items"`
	BaseOnlyCount         int                `json:"baseOnlyCount"`
	DonorOnlyCount        int                `json:"donorOnlyCount"`
	VersionDiffCount      int                `json:"versionDiffCount"`
	MatrixMissingCount    int                `json:"matrixMissingCount"`
	MatchedCount          int                `json:"matchedCount"`
}

// VintfAlignSelection records a user choice ("donor" | "base" | "ignore") for one aligned HAL item.
type VintfAlignSelection struct {
	Key    string `json:"key"`
	Choice string `json:"choice"` // donor | base | ignore
}

// VintfPatchFileDiff holds the minimal text diff for one target VINTF XML file.
type VintfPatchFileDiff struct {
	RelPath      string `json:"relPath"`
	AbsPath      string `json:"absPath"`
	ChangedHals  int    `json:"changedHals"`
	UnifiedDiff  string `json:"unifiedDiff"`
	PatchedXML   string `json:"-"`
}

// VintfAlignPatchPlan is the preview or applied result of minimal VINTF XML edits.
type VintfAlignPatchPlan struct {
	BaseRoot    string               `json:"baseRoot"`
	Files       []VintfPatchFileDiff `json:"files"`
	CombinedDiff string              `json:"combinedDiff"`
	Applied     bool                 `json:"applied"`
	SnapshotID  string               `json:"snapshotId,omitempty"`
}

type parsedVintfHal struct {
	relFile   string
	format    string
	name      string
	version   string
	fqname    string
	iface     string
	instance  string
	optional  bool
	rawBlock  string
}

var (
	vintfFormatAttrRe  = regexp.MustCompile(`format\s*=\s*"([^"]+)"`)
	vintfOptAttrRe     = regexp.MustCompile(`optional\s*=\s*"true"`)
	vintfIfaceBlockRe  = regexp.MustCompile(`(?s)<interface\b[^>]*>.*?</interface>`)
	vintfInstRe        = regexp.MustCompile(`<instance>\s*([^<\s]+)\s*</instance>`)
	vintfFqnameRe      = regexp.MustCompile(`<fqname>\s*([^<\s]+)\s*</fqname>`)
	vintfVerAllRe      = regexp.MustCompile(`<version>\s*([^<\s]+)\s*</version>`)
)

func parseVintfXMLFile(relFile, xmlText string) []parsedVintfHal {
	var out []parsedVintfHal
	blocks := vintfHalBlockRe.FindAllString(xmlText, -1)
	for _, blk := range blocks {
		nm := vintfNameRe.FindStringSubmatch(blk)
		if len(nm) < 2 {
			continue
		}
		halName := strings.TrimSpace(nm[1])
		format := ""
		if fm := vintfFormatAttrRe.FindStringSubmatch(blk); len(fm) >= 2 {
			format = strings.TrimSpace(fm[1])
		}
		optional := vintfOptAttrRe.MatchString(blk)

		vers := vintfVerAllRe.FindAllStringSubmatch(blk, -1)
		verList := make([]string, 0, len(vers))
		for _, v := range vers {
			if len(v) >= 2 && strings.TrimSpace(v[1]) != "" {
				verList = append(verList, strings.TrimSpace(v[1]))
			}
		}
		verStr := strings.Join(verList, ",")

		emitted := false
		// 1. Parse <fqname> entries (e.g., @1.0::IFoo/default or IFoo/default)
		for _, fm := range vintfFqnameRe.FindAllStringSubmatch(blk, -1) {
			if len(fm) < 2 {
				continue
			}
			fq := strings.TrimSpace(fm[1])
			vPart := verStr
			rest := fq
			if strings.HasPrefix(rest, "@") {
				if idx := strings.Index(rest, "::"); idx > 1 {
					vPart = rest[1:idx]
					rest = rest[idx+2:]
				}
			}
			ifaceName := halName
			instName := "default"
			if slash := strings.Index(rest, "/"); slash > 0 {
				ifaceName = halName + "::" + rest[:slash]
				instName = rest[slash+1:]
			} else if rest != "" {
				ifaceName = halName + "::" + rest
			}
			out = append(out, parsedVintfHal{
				relFile:  relFile,
				format:   format,
				name:     halName,
				version:  vPart,
				fqname:   fq,
				iface:    ifaceName,
				instance: instName,
				optional: optional,
				rawBlock: blk,
			})
			emitted = true
		}

		// 2. Parse <interface><name>...</name><instance>...</instance></interface>
		for _, ib := range vintfIfaceBlockRe.FindAllString(blk, -1) {
			inm := vintfNameRe.FindStringSubmatch(ib)
			if len(inm) < 2 {
				continue
			}
			shortIface := strings.TrimSpace(inm[1])
			fullIface := halName + "::" + shortIface
			insts := vintfInstRe.FindAllStringSubmatch(ib, -1)
			if len(insts) == 0 {
				out = append(out, parsedVintfHal{
					relFile:  relFile,
					format:   format,
					name:     halName,
					version:  verStr,
					iface:    fullIface,
					instance: "default",
					optional: optional,
					rawBlock: blk,
				})
				emitted = true
				continue
			}
			for _, im := range insts {
				if len(im) < 2 {
					continue
				}
				out = append(out, parsedVintfHal{
					relFile:  relFile,
					format:   format,
					name:     halName,
					version:  verStr,
					iface:    fullIface,
					instance: strings.TrimSpace(im[1]),
					optional: optional,
					rawBlock: blk,
				})
				emitted = true
			}
		}

		// 3. Fallback when <hal> only has <name> + <version>
		if !emitted {
			out = append(out, parsedVintfHal{
				relFile:  relFile,
				format:   format,
				name:     halName,
				version:  verStr,
				iface:    halName,
				instance: "default",
				optional: optional,
				rawBlock: blk,
			})
		}
	}
	return out
}

func scanVintfXMLFiles(root string) (manifestFiles []string, manifests []parsedVintfHal, matrixFiles []string, matrices []parsedVintfHal) {
	cleanRoot := strings.TrimSpace(root)
	if cleanRoot == "" {
		return nil, nil, nil, nil
	}
	_ = filepath.WalkDir(cleanRoot, func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return nil
		}
		lowerName := strings.ToLower(d.Name())
		if !strings.HasSuffix(lowerName, ".xml") {
			return nil
		}
		rel, rErr := filepath.Rel(cleanRoot, p)
		if rErr != nil {
			return nil
		}
		relSlash := filepath.ToSlash(rel)
		lowerRel := strings.ToLower(relSlash)
		if !strings.Contains(lowerRel, "vintf") && !strings.HasPrefix(lowerName, "manifest") && !strings.HasPrefix(lowerName, "compatibility_matrix") {
			return nil
		}
		raw, rErr := os.ReadFile(p)
		if rErr != nil || len(raw) > 8<<20 {
			return nil
		}
		text := string(raw)
		isMatrix := strings.Contains(lowerName, "compatibility_matrix") || strings.Contains(text, "<compatibility-matrix")
		isManifest := strings.Contains(lowerName, "manifest") || strings.Contains(text, "<manifest")
		if isMatrix {
			matrixFiles = append(matrixFiles, relSlash)
			matrices = append(matrices, parseVintfXMLFile(relSlash, text)...)
		} else if isManifest {
			manifestFiles = append(manifestFiles, relSlash)
			manifests = append(manifests, parseVintfXMLFile(relSlash, text)...)
		}
		return nil
	})
	sort.Strings(manifestFiles)
	sort.Strings(matrixFiles)
	return manifestFiles, manifests, matrixFiles, matrices
}

func vintfAlignKey(iface, instance, format string) string {
	return strings.ToLower(strings.TrimSpace(iface)) + "|" + strings.ToLower(strings.TrimSpace(instance)) + "|" + strings.ToLower(strings.TrimSpace(format))
}

// AlignVintfDiff parses donor and base manifest*.xml / compatibility_matrix*.xml, aligns entries
// by (interface, instance, version, format), flags matrix-required missing items, and optionally
// filters by filename or interface substring (REQ-05).
func AlignVintfDiff(donorRoot, baseRoot, fileFilter, ifaceFilter string) VintfAlignReport {
	dFiles, dHals, dMatFiles, dMatrices := scanVintfXMLFiles(donorRoot)
	bFiles, bHals, bMatFiles, bMatrices := scanVintfXMLFiles(baseRoot)

	rep := VintfAlignReport{
		DonorRoot:          strings.TrimSpace(donorRoot),
		BaseRoot:           strings.TrimSpace(baseRoot),
		DonorManifestFiles: dFiles,
		BaseManifestFiles:  bFiles,
		MatrixFiles:        append(append([]string(nil), dMatFiles...), bMatFiles...),
		Items:              []VintfAlignedItem{},
	}

	donorByKey := make(map[string]parsedVintfHal)
	for _, h := range dHals {
		k := vintfAlignKey(h.iface, h.instance, h.format)
		if _, exists := donorByKey[k]; !exists {
			donorByKey[k] = h
		}
	}
	baseByKey := make(map[string]parsedVintfHal)
	for _, h := range bHals {
		k := vintfAlignKey(h.iface, h.instance, h.format)
		if _, exists := baseByKey[k]; !exists {
			baseByKey[k] = h
		}
	}

	// Collect non-optional framework matrix requirements (prefer donor framework matrices when porting).
	reqMatrix := make(map[string]parsedVintfHal)
	for _, m := range append(append([]parsedVintfHal(nil), dMatrices...), bMatrices...) {
		if m.optional {
			continue
		}
		k := vintfAlignKey(m.iface, m.instance, m.format)
		if _, exists := reqMatrix[k]; !exists {
			reqMatrix[k] = m
		}
	}

	allKeys := make(map[string]struct{})
	for k := range donorByKey {
		allKeys[k] = struct{}{}
	}
	for k := range baseByKey {
		allKeys[k] = struct{}{}
	}
	for k := range reqMatrix {
		if _, inBase := baseByKey[k]; !inBase {
			allKeys[k] = struct{}{}
		}
	}

	sortedKeys := make([]string, 0, len(allKeys))
	for k := range allKeys {
		sortedKeys = append(sortedKeys, k)
	}
	sort.Strings(sortedKeys)

	fFilter := strings.ToLower(strings.TrimSpace(fileFilter))
	iFilter := strings.ToLower(strings.TrimSpace(ifaceFilter))

	for _, k := range sortedKeys {
		dh, hasD := donorByKey[k]
		bh, hasB := baseByKey[k]
		mh, hasM := reqMatrix[k]

		iface := bh.iface
		inst := bh.instance
		format := bh.format
		if iface == "" {
			iface = dh.iface
			inst = dh.instance
			format = dh.format
		}
		if iface == "" {
			iface = mh.iface
			inst = mh.instance
			format = mh.format
		}

		item := VintfAlignedItem{
			Key:           k,
			Interface:     iface,
			Instance:      inst,
			Format:        format,
			DonorFile:     dh.relFile,
			BaseFile:      bh.relFile,
			DonorVersion:  dh.version,
			BaseVersion:   bh.version,
			DonorRawBlock: dh.rawBlock,
			BaseRawBlock:  bh.rawBlock,
		}

		if hasM && !hasB {
			item.MatrixRequiredMissing = true
			item.MatrixSourceFile = mh.relFile
			item.MatrixRequiredVersion = mh.version
		}

		switch {
		case item.MatrixRequiredMissing:
			item.Status = "matrix_required_missing"
			rep.MatrixMissingCount++
		case hasD && !hasB:
			item.Status = "donor_only"
			rep.DonorOnlyCount++
		case hasB && !hasD:
			item.Status = "base_only"
			rep.BaseOnlyCount++
		case strings.TrimSpace(dh.version) != strings.TrimSpace(bh.version):
			item.Status = "version_diff"
			rep.VersionDiffCount++
		default:
			item.Status = "matched"
			rep.MatchedCount++
		}

		if fFilter != "" {
			hay := strings.ToLower(item.DonorFile + " " + item.BaseFile + " " + item.MatrixSourceFile)
			if !strings.Contains(hay, fFilter) {
				continue
			}
		}
		if iFilter != "" {
			hay := strings.ToLower(item.Interface + " " + item.Instance)
			if !strings.Contains(hay, iFilter) {
				continue
			}
		}
		rep.Items = append(rep.Items, item)
	}
	return rep
}

// BuildVintfAlignmentPatchPlan generates minimal XML text diffs on baseRoot manifests
// according to user selections ("donor" | "base" | "ignore"), preserving namespaces & attribute order (REQ-05).
func BuildVintfAlignmentPatchPlan(donorRoot, baseRoot string, selections []VintfAlignSelection) (VintfAlignPatchPlan, error) {
	cleanBase := filepath.Clean(strings.TrimSpace(baseRoot))
	if cleanBase == "" || cleanBase == "." {
		return VintfAlignPatchPlan{}, apperr.New(apperr.CodeInvalidPath, "目标/底包工作树目录不能为空。", "")
	}
	rep := AlignVintfDiff(donorRoot, cleanBase, "", "")
	itemByKey := make(map[string]VintfAlignedItem, len(rep.Items))
	for _, it := range rep.Items {
		itemByKey[it.Key] = it
	}

	// Group edits by target manifest relative file path.
	type fileEdit struct {
		item   VintfAlignedItem
		choice string
	}
	editsByFile := make(map[string][]fileEdit)
	for _, sel := range selections {
		ch := strings.ToLower(strings.TrimSpace(sel.Choice))
		if ch == "" || ch == "ignore" || ch == "base" {
			continue
		}
		if ch != "donor" {
			continue
		}
		it, ok := itemByKey[sel.Key]
		if !ok || strings.TrimSpace(it.DonorRawBlock) == "" {
			continue
		}
		targetRel := it.BaseFile
		if targetRel == "" {
			if it.DonorFile != "" {
				targetRel = it.DonorFile
			} else if len(rep.BaseManifestFiles) > 0 {
				targetRel = rep.BaseManifestFiles[0]
			} else {
				targetRel = "vendor/etc/vintf/manifest.xml"
			}
		}
		editsByFile[targetRel] = append(editsByFile[targetRel], fileEdit{item: it, choice: ch})
	}

	relFiles := make([]string, 0, len(editsByFile))
	for f := range editsByFile {
		relFiles = append(relFiles, f)
	}
	sort.Strings(relFiles)

	plan := VintfAlignPatchPlan{
		BaseRoot: cleanBase,
		Files:    []VintfPatchFileDiff{},
	}
	var combined strings.Builder

	for _, rel := range relFiles {
		absPath := filepath.Join(cleanBase, filepath.FromSlash(rel))
		if err := safepath.EnsureSafeTarget(cleanBase, absPath); err != nil {
			return VintfAlignPatchPlan{}, err
		}
		origBytes, err := os.ReadFile(absPath)
		origText := ""
		if err == nil {
			origText = string(origBytes)
		} else if os.IsNotExist(err) {
			origText = "<manifest version=\"1.0\" type=\"device\">\n</manifest>\n"
		} else {
			return VintfAlignPatchPlan{}, err
		}

		updated := origText
		changed := 0
		seenBlocks := map[string]bool{}
		for _, ed := range editsByFile[rel] {
			donorBlock := strings.TrimSpace(ed.item.DonorRawBlock)
			if donorBlock == "" || seenBlocks[donorBlock] {
				continue
			}
			seenBlocks[donorBlock] = true

			if ed.item.BaseRawBlock != "" && strings.Contains(updated, ed.item.BaseRawBlock) {
				if strings.TrimSpace(ed.item.BaseRawBlock) == donorBlock {
					continue
				}
				updated = strings.Replace(updated, ed.item.BaseRawBlock, donorBlock, 1)
				changed++
			} else {
				// Insert before </manifest> preserving existing formatting/namespaces.
				idx := strings.LastIndex(updated, "</manifest>")
				indented := indentXMLBlock(donorBlock, "    ")
				if idx >= 0 {
					prefix := updated[:idx]
					if !strings.HasSuffix(prefix, "\n") {
						prefix += "\n"
					}
					updated = prefix + indented + "\n" + updated[idx:]
				} else {
					if !strings.HasSuffix(updated, "\n") {
						updated += "\n"
					}
					updated += indented + "\n"
				}
				changed++
			}
		}

		if changed == 0 || updated == origText {
			continue
		}
		udiff := buildSimpleUnifiedDiff(rel, origText, updated)
		plan.Files = append(plan.Files, VintfPatchFileDiff{
			RelPath:     rel,
			AbsPath:     absPath,
			ChangedHals: changed,
			UnifiedDiff: udiff,
			PatchedXML:  updated,
		})
		if combined.Len() > 0 {
			combined.WriteString("\n")
		}
		combined.WriteString(udiff)
	}

	plan.CombinedDiff = combined.String()
	return plan, nil
}

// ApplyVintfAlignmentPatch writes a previewed VINTF alignment patch plan after recording a snapshot (REQ-05).
func ApplyVintfAlignmentPatch(donorRoot, baseRoot string, selections []VintfAlignSelection, snaps *SnapshotStore, boardID, cardID string) (VintfAlignPatchPlan, error) {
	plan, err := BuildVintfAlignmentPatchPlan(donorRoot, baseRoot, selections)
	if err != nil {
		return VintfAlignPatchPlan{}, err
	}
	if len(plan.Files) == 0 {
		plan.Applied = true
		return plan, nil
	}

	var snap *SnapshotManifest
	if snaps != nil {
		snap = snaps.Begin(boardID, cardID, "VINTF HAL 对齐补丁")
	}

	for _, f := range plan.Files {
		if snap != nil {
			if err := snaps.RecordBeforeWrite(snap, f.AbsPath); err != nil {
				return VintfAlignPatchPlan{}, err
			}
		}
		if err := os.MkdirAll(filepath.Dir(f.AbsPath), 0o755); err != nil {
			return VintfAlignPatchPlan{}, err
		}
		if err := safepath.WriteFileInRoot(plan.BaseRoot, f.AbsPath, []byte(f.PatchedXML), 0o644); err != nil {
			return VintfAlignPatchPlan{}, err
		}
	}
	if snap != nil {
		snap.Summary = fmt.Sprintf("VINTF HAL 对齐写入 %d 个 XML 文件", len(plan.Files))
		if err := snaps.Commit(snap); err != nil {
			return VintfAlignPatchPlan{}, err
		}
		plan.SnapshotID = snap.ID
	}
	plan.Applied = true
	return plan, nil
}

func indentXMLBlock(block, indent string) string {
	lines := strings.Split(strings.ReplaceAll(block, "\r\n", "\n"), "\n")
	for i, l := range lines {
		if strings.TrimSpace(l) != "" {
			lines[i] = indent + strings.TrimLeft(l, " \t")
		}
	}
	return strings.Join(lines, "\n")
}

func buildSimpleUnifiedDiff(relPath, before, after string) string {
	bLines := strings.Split(strings.ReplaceAll(before, "\r\n", "\n"), "\n")
	aLines := strings.Split(strings.ReplaceAll(after, "\r\n", "\n"), "\n")
	var sb strings.Builder
	sb.WriteString("--- a/" + relPath + "\n")
	sb.WriteString("+++ b/" + relPath + "\n")
	maxN := len(bLines)
	if len(aLines) > maxN {
		maxN = len(aLines)
	}
	for i := 0; i < maxN; i++ {
		var bl, al string
		hasB, hasA := i < len(bLines), i < len(aLines)
		if hasB {
			bl = bLines[i]
		}
		if hasA {
			al = aLines[i]
		}
		if hasB && hasA && bl == al {
			continue
		}
		sb.WriteString(fmt.Sprintf("@@ -%d +%d @@\n", i+1, i+1))
		if hasB {
			sb.WriteString("-" + bl + "\n")
		}
		if hasA {
			sb.WriteString("+" + al + "\n")
		}
	}
	return sb.String()
}
