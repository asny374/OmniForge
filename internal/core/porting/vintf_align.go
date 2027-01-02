package porting

import (
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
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
	DonorRoot          string             `json:"donorRoot"`
	BaseRoot           string             `json:"baseRoot"`
	DonorManifestFiles []string           `json:"donorManifestFiles"`
	BaseManifestFiles  []string           `json:"baseManifestFiles"`
	MatrixFiles        []string           `json:"matrixFiles"`
	Items              []VintfAlignedItem `json:"items"`
	BaseOnlyCount      int                `json:"baseOnlyCount"`
	DonorOnlyCount     int                `json:"donorOnlyCount"`
	VersionDiffCount   int                `json:"versionDiffCount"`
	MatrixMissingCount int                `json:"matrixMissingCount"`
	MatchedCount       int                `json:"matchedCount"`
}

// VintfAlignSelection records a user choice ("donor" | "base" | "ignore") for one aligned HAL item.
type VintfAlignSelection struct {
	Key    string `json:"key"`
	Choice string `json:"choice"` // donor | base | ignore
}

// VintfPatchFileDiff holds the minimal text diff for one target VINTF XML file.
type VintfPatchFileDiff struct {
	RelPath     string `json:"relPath"`
	AbsPath     string `json:"absPath"`
	ChangedHals int    `json:"changedHals"`
	UnifiedDiff string `json:"unifiedDiff"`
	PatchedXML  string `json:"-"`
}

// VintfAlignPatchPlan is the preview or applied result of minimal VINTF XML edits.
type VintfAlignPatchPlan struct {
	BaseRoot     string               `json:"baseRoot"`
	Files        []VintfPatchFileDiff `json:"files"`
	CombinedDiff string               `json:"combinedDiff"`
	Applied      bool                 `json:"applied"`
	SnapshotID   string               `json:"snapshotId,omitempty"`
}

type parsedVintfHal struct {
	relFile    string
	format     string
	name       string
	version    string
	fqname     string
	iface      string
	shortIface string
	instance   string
	isRegex    bool
	optional   bool
	rawBlock   string
	fcmLevel   int
}

var (
	vintfXMLCommentRe = regexp.MustCompile(`(?s)<!--.*?-->`)
	vintfFormatAttrRe = regexp.MustCompile(`format\s*=\s*["']([^"']+)["']`)
	vintfOptAttrRe    = regexp.MustCompile(`optional\s*=\s*["']true["']`)
	vintfLevelAttrRe  = regexp.MustCompile(`level\s*=\s*["'](\d+)["']`)
	vintfIfaceBlockRe = regexp.MustCompile(`(?s)<interface\b[^>]*>.*?</interface>`)
	vintfInstRe       = regexp.MustCompile(`<instance>\s*([^<\s]+)\s*</instance>`)
	vintfRegexInstRe  = regexp.MustCompile(`<regex-instance>\s*([^<]+?)\s*</regex-instance>`)
	vintfFqnameRe     = regexp.MustCompile(`<fqname>\s*([^<\s]+)\s*</fqname>`)
	vintfVerAllRe     = regexp.MustCompile(`<version>\s*([^<\s]+)\s*</version>`)
	vintfFileLevelRe  = regexp.MustCompile(`compatibility_matrix\.(\d+)\.xml$`)
)

func stripXMLComments(xmlText string) string {
	return vintfXMLCommentRe.ReplaceAllString(xmlText, "")
}

func detectMatrixFCMLevel(relFile, xmlText string) int {
	if m := vintfLevelAttrRe.FindStringSubmatch(xmlText); len(m) >= 2 {
		if n, err := strconv.Atoi(m[1]); err == nil {
			return n
		}
	}
	if m := vintfFileLevelRe.FindStringSubmatch(strings.ToLower(filepath.Base(relFile))); len(m) >= 2 {
		if n, err := strconv.Atoi(m[1]); err == nil {
			return n
		}
	}
	return 0
}

func parseVintfXMLFile(relFile, xmlText string) []parsedVintfHal {
	cleanXML := stripXMLComments(xmlText)
	fcmLevel := detectMatrixFCMLevel(relFile, cleanXML)

	var out []parsedVintfHal
	blocks := vintfHalBlockRe.FindAllString(cleanXML, -1)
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
			shortIface := ""
			instName := "default"
			if slash := strings.Index(rest, "/"); slash > 0 {
				shortIface = rest[:slash]
				ifaceName = halName + "::" + shortIface
				instName = rest[slash+1:]
			} else if rest != "" {
				shortIface = rest
				ifaceName = halName + "::" + shortIface
			}
			out = append(out, parsedVintfHal{
				relFile:    relFile,
				format:     format,
				name:       halName,
				version:    vPart,
				fqname:     fq,
				iface:      ifaceName,
				shortIface: shortIface,
				instance:   instName,
				optional:   optional,
				rawBlock:   blk,
				fcmLevel:   fcmLevel,
			})
			emitted = true
		}

		// 2. Parse <interface><name>...</name><instance>...</instance>/<regex-instance>...</interface>
		for _, ib := range vintfIfaceBlockRe.FindAllString(blk, -1) {
			inm := vintfNameRe.FindStringSubmatch(ib)
			if len(inm) < 2 {
				continue
			}
			shortIface := strings.TrimSpace(inm[1])
			fullIface := halName + "::" + shortIface
			insts := vintfInstRe.FindAllStringSubmatch(ib, -1)
			rInsts := vintfRegexInstRe.FindAllStringSubmatch(ib, -1)
			if len(insts) == 0 && len(rInsts) == 0 {
				out = append(out, parsedVintfHal{
					relFile:    relFile,
					format:     format,
					name:       halName,
					version:    verStr,
					iface:      fullIface,
					shortIface: shortIface,
					instance:   "default",
					optional:   optional,
					rawBlock:   blk,
					fcmLevel:   fcmLevel,
				})
				emitted = true
				continue
			}
			for _, im := range insts {
				if len(im) < 2 {
					continue
				}
				out = append(out, parsedVintfHal{
					relFile:    relFile,
					format:     format,
					name:       halName,
					version:    verStr,
					iface:      fullIface,
					shortIface: shortIface,
					instance:   strings.TrimSpace(im[1]),
					optional:   optional,
					rawBlock:   blk,
					fcmLevel:   fcmLevel,
				})
				emitted = true
			}
			for _, rm := range rInsts {
				if len(rm) < 2 {
					continue
				}
				out = append(out, parsedVintfHal{
					relFile:    relFile,
					format:     format,
					name:       halName,
					version:    verStr,
					iface:      fullIface,
					shortIface: shortIface,
					instance:   strings.TrimSpace(rm[1]),
					isRegex:    true,
					optional:   optional,
					rawBlock:   blk,
					fcmLevel:   fcmLevel,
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
				fcmLevel: fcmLevel,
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
	type matrixDoc struct {
		rel      string
		fcmLevel int
		hals     []parsedVintfHal
	}
	var matrixDocs []matrixDoc

	_ = filepath.WalkDir(cleanRoot, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		if d.Type()&os.ModeSymlink != 0 {
			if d.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		if d.IsDir() {
			if strings.HasPrefix(d.Name(), ".") && d.Name() != "." {
				return filepath.SkipDir
			}
			return nil
		}
		lowerName := strings.ToLower(d.Name())
		if !strings.HasSuffix(lowerName, ".xml") {
			return nil
		}
		rel, rErr := filepath.Rel(cleanRoot, p)
		if rErr != nil || !filepath.IsLocal(rel) {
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
		clean := stripXMLComments(text)
		isMatrix := strings.Contains(lowerName, "compatibility_matrix") || strings.Contains(clean, "<compatibility-matrix")
		isManifest := strings.Contains(lowerName, "manifest") || strings.Contains(clean, "<manifest")
		if isMatrix {
			lvl := detectMatrixFCMLevel(relSlash, clean)
			matrixDocs = append(matrixDocs, matrixDoc{
				rel:      relSlash,
				fcmLevel: lvl,
				hals:     parseVintfXMLFile(relSlash, text),
			})
		} else if isManifest {
			manifestFiles = append(manifestFiles, relSlash)
			manifests = append(manifests, parseVintfXMLFile(relSlash, text)...)
		}
		return nil
	})

	// Filter historical numbered framework compatibility_matrix.<level>.xml files:
	// keep unnumbered matrices (level == 0) plus only the highest numbered FCM level present,
	// avoiding hundreds of false-positive matrix_required_missing warnings from deprecated FCMs.
	maxLevel := 0
	for _, md := range matrixDocs {
		if md.fcmLevel > maxLevel {
			maxLevel = md.fcmLevel
		}
	}
	for _, md := range matrixDocs {
		if md.fcmLevel > 0 && md.fcmLevel < maxLevel {
			continue
		}
		matrixFiles = append(matrixFiles, md.rel)
		matrices = append(matrices, md.hals...)
	}

	sort.Strings(manifestFiles)
	sort.Strings(matrixFiles)
	return manifestFiles, manifests, matrixFiles, matrices
}

func vintfAlignKey(iface, instance, format string) string {
	return strings.ToLower(strings.TrimSpace(iface)) + "|" + strings.ToLower(strings.TrimSpace(instance)) + "|" + strings.ToLower(strings.TrimSpace(format))
}

func vintfVersionSatisfied(baseVer, matrixReq string) bool {
	req := strings.TrimSpace(matrixReq)
	bv := strings.TrimSpace(baseVer)
	if req == "" || bv == "" {
		return true
	}
	// Check exact match or range "min-max" (e.g. "1-4" or "1.0-2").
	for _, part := range strings.Split(req, ",") {
		part = strings.TrimSpace(part)
		if part == "" {
			continue
		}
		if part == bv {
			return true
		}
		if lo, hi, ok := strings.Cut(part, "-"); ok {
			if strings.Contains(lo, ".") {
				// HIDL minor range like 1.0-2 -> major.minMinor..maxMinor
				lMaj, lMin, _ := strings.Cut(lo, ".")
				bMaj, bMin, hasDot := strings.Cut(bv, ".")
				if hasDot && lMaj == bMaj {
					loN, e1 := strconv.Atoi(lMin)
					hiN, e2 := strconv.Atoi(hi)
					bN, e3 := strconv.Atoi(bMin)
					if e1 == nil && e2 == nil && e3 == nil && bN >= loN && bN <= hiN {
						return true
					}
				}
			} else {
				loN, e1 := strconv.Atoi(lo)
				hiN, e2 := strconv.Atoi(hi)
				bN, e3 := strconv.Atoi(bv)
				if e1 == nil && e2 == nil && e3 == nil && bN >= loN && bN <= hiN {
					return true
				}
			}
		}
	}
	return false
}

// AlignVintfDiff parses donor and base manifest*.xml / compatibility_matrix*.xml, aligns entries
// by (interface, instance, version, format), flags matrix-required missing or version-incompatible items,
// and optionally filters by filename or interface substring (REQ-05).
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
	var reqRegexMatrices []parsedVintfHal
	for _, m := range append(append([]parsedVintfHal(nil), dMatrices...), bMatrices...) {
		if m.optional {
			continue
		}
		if m.isRegex {
			reqRegexMatrices = append(reqRegexMatrices, m)
			continue
		}
		k := vintfAlignKey(m.iface, m.instance, m.format)
		if _, exists := reqMatrix[k]; !exists {
			reqMatrix[k] = m
		}
	}

	// Check regex-instance matrix requirements against base manifests.
	for _, rm := range reqRegexMatrices {
		re, err := regexp.Compile("^(?:" + rm.instance + ")$")
		if err != nil {
			continue
		}
		satisfied := false
		for _, bh := range bHals {
			if strings.EqualFold(bh.iface, rm.iface) && (rm.format == "" || strings.EqualFold(bh.format, rm.format)) &&
				re.MatchString(bh.instance) && vintfVersionSatisfied(bh.version, rm.version) {
				satisfied = true
				break
			}
		}
		if !satisfied {
			k := vintfAlignKey(rm.iface, rm.instance, rm.format)
			if _, exists := reqMatrix[k]; !exists {
				reqMatrix[k] = rm
			}
		}
	}

	allKeys := make(map[string]struct{})
	for k := range donorByKey {
		allKeys[k] = struct{}{}
	}
	for k := range baseByKey {
		allKeys[k] = struct{}{}
	}
	for k, mh := range reqMatrix {
		bh, inBase := baseByKey[k]
		if !inBase || !vintfVersionSatisfied(bh.version, mh.version) {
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

		if hasM && (!hasB || !vintfVersionSatisfied(bh.version, mh.version)) {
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

// buildMinimalSingleItemHalBlock constructs a minimal single-interface <hal> snippet so
// selecting one interface from a multi-interface donor <hal> never injects unselected siblings
// or overwrites unselected base siblings.
func buildMinimalSingleItemHalBlock(it VintfAlignedItem) string {
	halName := it.Interface
	shortIface := ""
	if idx := strings.Index(it.Interface, "::"); idx > 0 {
		halName = it.Interface[:idx]
		shortIface = it.Interface[idx+2:]
	}
	// If donor raw block contains only a single interface/fqname matching this item, preserve it verbatim
	// to keep original attributes (override="true", transport, etc.).
	if strings.TrimSpace(it.DonorRawBlock) != "" {
		parsed := parseVintfXMLFile("", it.DonorRawBlock)
		if len(parsed) == 1 {
			return strings.TrimSpace(it.DonorRawBlock)
		}
	}
	openTag := "<hal>"
	if it.Format != "" {
		openTag = fmt.Sprintf(`<hal format="%s">`, it.Format)
	}
	var sb strings.Builder
	sb.WriteString(openTag + "\n")
	sb.WriteString(fmt.Sprintf("    <name>%s</name>\n", halName))
	if it.DonorVersion != "" {
		sb.WriteString(fmt.Sprintf("    <version>%s</version>\n", it.DonorVersion))
	}
	if shortIface != "" {
		sb.WriteString("    <interface>\n")
		sb.WriteString(fmt.Sprintf("        <name>%s</name>\n", shortIface))
		if it.Instance != "" {
			sb.WriteString(fmt.Sprintf("        <instance>%s</instance>\n", it.Instance))
		}
		sb.WriteString("    </interface>\n")
	}
	sb.WriteString("</hal>")
	return sb.String()
}

// removeInterfaceFromHalBlock surgically removes only the target interface/instance from a
// multi-interface base <hal> block, leaving all sibling interfaces intact.
func removeInterfaceFromHalBlock(baseBlock, targetIface, targetInstance string) (remaining string, removed bool) {
	shortIface := targetIface
	if idx := strings.Index(targetIface, "::"); idx > 0 {
		shortIface = targetIface[idx+2:]
	}
	updated := baseBlock
	// 1. Try removing matching <fqname> line
	updated = vintfFqnameRe.ReplaceAllStringFunc(updated, func(match string) string {
		sm := vintfFqnameRe.FindStringSubmatch(match)
		if len(sm) >= 2 && strings.Contains(sm[1], shortIface+"/"+targetInstance) {
			removed = true
			return ""
		}
		return match
	})
	// 2. Try removing matching <interface> or <instance>
	updated = vintfIfaceBlockRe.ReplaceAllStringFunc(updated, func(ib string) string {
		inm := vintfNameRe.FindStringSubmatch(ib)
		if len(inm) < 2 || !strings.EqualFold(strings.TrimSpace(inm[1]), shortIface) {
			return ib
		}
		insts := vintfInstRe.FindAllStringSubmatch(ib, -1)
		if len(insts) <= 1 {
			removed = true
			return ""
		}
		subUpdated := vintfInstRe.ReplaceAllStringFunc(ib, func(im string) string {
			m := vintfInstRe.FindStringSubmatch(im)
			if len(m) >= 2 && strings.TrimSpace(m[1]) == targetInstance {
				removed = true
				return ""
			}
			return im
		})
		return subUpdated
	})
	return updated, removed
}

// BuildVintfAlignmentPatchPlan generates minimal XML text diffs on baseRoot manifests
// according to user selections ("donor" | "base" | "ignore"), preserving namespaces,
// attribute order, and sibling interfaces inside multi-interface <hal> blocks (REQ-05).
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

	type fileEdit struct {
		item   VintfAlignedItem
		choice string
	}
	editsByFile := make(map[string][]fileEdit)
	for _, sel := range selections {
		ch := strings.ToLower(strings.TrimSpace(sel.Choice))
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
		for _, ed := range editsByFile[rel] {
			singleDonorBlock := buildMinimalSingleItemHalBlock(ed.item)
			if singleDonorBlock == "" {
				continue
			}

			baseParsed := parseVintfXMLFile("", ed.item.BaseRawBlock)
			if ed.item.BaseRawBlock != "" && strings.Contains(updated, ed.item.BaseRawBlock) {
				if len(baseParsed) <= 1 {
					// Single-interface base <hal>: replace in place cleanly.
					if strings.TrimSpace(ed.item.BaseRawBlock) == singleDonorBlock {
						continue
					}
					updated = strings.Replace(updated, ed.item.BaseRawBlock, singleDonorBlock, 1)
					changed++
				} else {
					// Multi-interface base <hal>: surgically remove only the selected interface from the
					// original <hal> block (keeping siblings intact) and insert the donor interface block!
					pruned, didRemove := removeInterfaceFromHalBlock(ed.item.BaseRawBlock, ed.item.Interface, ed.item.Instance)
					if !didRemove {
						continue
					}
					updated = strings.Replace(updated, ed.item.BaseRawBlock, pruned+"\n"+indentXMLBlock(singleDonorBlock, "    "), 1)
					changed++
				}
			} else {
				// Insert before </manifest> preserving existing formatting & namespaces.
				idx := strings.LastIndex(updated, "</manifest>")
				indented := indentXMLBlock(singleDonorBlock, "    ")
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
		udiff := buildLCSUnifiedDiff(rel, origText, updated)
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

// ApplyVintfAlignmentPatch writes a previewed VINTF alignment patch plan after recording a snapshot,
// automatically reverting all written files if any step or snapshot commit fails (REQ-05).
func ApplyVintfAlignmentPatch(donorRoot, baseRoot string, selections []VintfAlignSelection, snaps *SnapshotStore, boardID, cardID string) (VintfAlignPatchPlan, error) {
	plan, err := BuildVintfAlignmentPatchPlan(donorRoot, baseRoot, selections)
	if err != nil {
		return VintfAlignPatchPlan{}, err
	}
	if len(plan.Files) == 0 {
		plan.Applied = true
		return plan, nil
	}

	if snaps != nil {
		if strings.TrimSpace(boardID) == "" {
			boardID = "vintf-manual"
		}
		if strings.TrimSpace(cardID) == "" {
			cardID = "vintf-align"
		}
		if err := validateSnapshotID("boardID", boardID); err != nil {
			return VintfAlignPatchPlan{}, err
		}
		if err := validateSnapshotID("cardID", cardID); err != nil {
			return VintfAlignPatchPlan{}, err
		}
	}

	var snap *SnapshotManifest
	committed := false
	if snaps != nil {
		snap = snaps.Begin(boardID, cardID, "VINTF HAL 对齐补丁")
		defer func() {
			if !committed && snap != nil && len(snap.Entries) > 0 {
				_ = snaps.RevertPending(snap, []string{plan.BaseRoot})
			}
		}()
	}

	for _, f := range plan.Files {
		if snap != nil {
			if err := snaps.RecordBeforeWrite(snap, f.AbsPath); err != nil {
				return VintfAlignPatchPlan{}, err
			}
		}
		if err := safepath.MkdirAllInRoot(plan.BaseRoot, filepath.Dir(f.AbsPath), 0o755); err != nil {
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
	committed = true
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

// buildLCSUnifiedDiff computes a true LCS line diff so inserting a block doesn't mark
// the entire remainder of the XML file as changed.
func buildLCSUnifiedDiff(relPath, before, after string) string {
	bLines := strings.Split(strings.ReplaceAll(before, "\r\n", "\n"), "\n")
	aLines := strings.Split(strings.ReplaceAll(after, "\r\n", "\n"), "\n")
	m, n := len(bLines), len(aLines)

	var sb strings.Builder
	sb.WriteString("--- a/" + relPath + "\n")
	sb.WriteString("+++ b/" + relPath + "\n")

	// Guard DP memory for huge files; fall back to minimal prefix/suffix trim diff if >4000 lines.
	if m*n > 4_000_000 {
		prefix := 0
		for prefix < m && prefix < n && bLines[prefix] == aLines[prefix] {
			prefix++
		}
		bEnd, aEnd := m, n
		for bEnd > prefix && aEnd > prefix && bLines[bEnd-1] == aLines[aEnd-1] {
			bEnd--
			aEnd--
		}
		if bEnd > prefix || aEnd > prefix {
			fmt.Fprintf(&sb, "@@ -%d,%d +%d,%d @@\n", prefix+1, bEnd-prefix, prefix+1, aEnd-prefix)
			for i := prefix; i < bEnd; i++ {
				sb.WriteString("-" + bLines[i] + "\n")
			}
			for i := prefix; i < aEnd; i++ {
				sb.WriteString("+" + aLines[i] + "\n")
			}
		}
		return sb.String()
	}

	dp := make([][]int, m+1)
	for i := range dp {
		dp[i] = make([]int, n+1)
	}
	for i := m - 1; i >= 0; i-- {
		for j := n - 1; j >= 0; j-- {
			if bLines[i] == aLines[j] {
				dp[i][j] = dp[i+1][j+1] + 1
			} else if dp[i+1][j] >= dp[i][j+1] {
				dp[i][j] = dp[i+1][j]
			} else {
				dp[i][j] = dp[i][j+1]
			}
		}
	}

	type diffOp struct {
		op   byte // ' ', '-', '+'
		line string
		oldN int
		newN int
	}
	var ops []diffOp
	i, j := 0, 0
	for i < m && j < n {
		if bLines[i] == aLines[j] {
			ops = append(ops, diffOp{op: ' ', line: bLines[i], oldN: i + 1, newN: j + 1})
			i++
			j++
		} else if dp[i+1][j] >= dp[i][j+1] {
			ops = append(ops, diffOp{op: '-', line: bLines[i], oldN: i + 1, newN: j + 1})
			i++
		} else {
			ops = append(ops, diffOp{op: '+', line: aLines[j], oldN: i + 1, newN: j + 1})
			j++
		}
	}
	for i < m {
		ops = append(ops, diffOp{op: '-', line: bLines[i], oldN: i + 1, newN: j + 1})
		i++
	}
	for j < n {
		ops = append(ops, diffOp{op: '+', line: aLines[j], oldN: i + 1, newN: j + 1})
		j++
	}

	// Emit contiguous changed hunks with 1 line of context.
	idx := 0
	for idx < len(ops) {
		if ops[idx].op == ' ' {
			idx++
			continue
		}
		hStart := idx - 1
		if hStart < 0 {
			hStart = 0
		}
		hEnd := idx
		for hEnd < len(ops) {
			if ops[hEnd].op != ' ' {
				hEnd++
				continue
			}
			// Include up to 2 unchanged lines between close edits
			nextChange := hEnd
			for nextChange < len(ops) && nextChange-hEnd <= 2 && ops[nextChange].op == ' ' {
				nextChange++
			}
			if nextChange < len(ops) && ops[nextChange].op != ' ' {
				hEnd = nextChange
				continue
			}
			if hEnd < len(ops) {
				hEnd++
			}
			break
		}
		oldCnt, newCnt := 0, 0
		for k := hStart; k < hEnd; k++ {
			if ops[k].op != '+' {
				oldCnt++
			}
			if ops[k].op != '-' {
				newCnt++
			}
		}
		fmt.Fprintf(&sb, "@@ -%d,%d +%d,%d @@\n", ops[hStart].oldN, oldCnt, ops[hStart].newN, newCnt)
		for k := hStart; k < hEnd; k++ {
			sb.WriteByte(ops[k].op)
			sb.WriteString(ops[k].line + "\n")
		}
		idx = hEnd
	}
	return sb.String()
}
