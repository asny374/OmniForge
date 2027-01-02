package porting

import (
	iofs "io/fs"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"

	"omniforge/internal/core/apperr"
	"omniforge/internal/core/safepath"
)

// VintfHALEntry represents one parsed <hal> block from Android VINTF XML.
type VintfHALEntry struct {
	Name       string `json:"name"`
	Format     string `json:"format,omitempty"`
	Version    string `json:"version,omitempty"`
	SourceFile string `json:"sourceFile,omitempty"`
	RawXML     string `json:"-"`
}

// VintfDiffItem compares one HAL between donor and base VINTF manifests/matrices.
type VintfDiffItem struct {
	Name         string `json:"name"`
	DonorVersion string `json:"donorVersion,omitempty"`
	BaseVersion  string `json:"baseVersion,omitempty"`
	Kind         string `json:"kind"` // conflict | donor_only | base_only
}

// VintfDiffReport summarizes VINTF XML files and HAL differences.
type VintfDiffReport struct {
	DonorFiles []string        `json:"donorFiles"`
	BaseFiles  []string        `json:"baseFiles"`
	Items      []VintfDiffItem `json:"items"`
}

var (
	vintfHalBlockRe = regexp.MustCompile(`(?s)<hal\b[^>]*>.*?</hal>`)
	vintfNameRe     = regexp.MustCompile(`<name>\s*([^<\s]+)\s*</name>`)
	vintfVerRe      = regexp.MustCompile(`<version>\s*([^<\s]+)\s*</version>`)
)

// ScanVintfDiff scans etc/vintf/*.xml in donorRoot and baseRoot and compares HAL entries.
func ScanVintfDiff(donorRoot, baseRoot string) VintfDiffReport {
	donorFiles, donorHals := scanVintfTree(donorRoot)
	baseFiles, baseHals := scanVintfTree(baseRoot)

	allNames := make(map[string]bool)
	for n := range donorHals {
		allNames[n] = true
	}
	for n := range baseHals {
		allNames[n] = true
	}
	names := make([]string, 0, len(allNames))
	for n := range allNames {
		names = append(names, n)
	}
	sort.Strings(names)

	items := make([]VintfDiffItem, 0, len(names))
	for _, n := range names {
		dh, hasD := donorHals[n]
		bh, hasB := baseHals[n]
		if hasD && hasB && dh.Version == bh.Version {
			continue
		}
		kind := "conflict"
		if hasD && !hasB {
			kind = "donor_only"
		} else if !hasD && hasB {
			kind = "base_only"
		}
		items = append(items, VintfDiffItem{
			Name:         n,
			DonorVersion: dh.Version,
			BaseVersion:  bh.Version,
			Kind:         kind,
		})
	}
	return VintfDiffReport{
		DonorFiles: donorFiles,
		BaseFiles:  baseFiles,
		Items:      items,
	}
}

func scanVintfTree(root string) ([]string, map[string]VintfHALEntry) {
	hals := make(map[string]VintfHALEntry)
	var files []string
	cleanRoot := filepath.Clean(strings.TrimSpace(root))
	if cleanRoot == "" || cleanRoot == "." {
		return files, hals
	}
	_ = filepath.WalkDir(cleanRoot, func(p string, d iofs.DirEntry, err error) error {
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
			return nil
		}
		slash := strings.ToLower(filepath.ToSlash(p))
		if !strings.HasSuffix(slash, ".xml") || !strings.Contains(slash, "/vintf/") {
			return nil
		}
		if safepath.EnsureSafeTarget(cleanRoot, p) != nil {
			return nil
		}
		raw, rErr := os.ReadFile(p)
		if rErr != nil {
			return nil
		}
		rel, _ := filepath.Rel(cleanRoot, p)
		files = append(files, filepath.ToSlash(rel))
		for _, blk := range vintfHalBlockRe.FindAllString(string(raw), -1) {
			nm := vintfNameRe.FindStringSubmatch(blk)
			if len(nm) < 2 {
				continue
			}
			ver := ""
			if vm := vintfVerRe.FindStringSubmatch(blk); len(vm) >= 2 {
				ver = vm[1]
			}
			hals[nm[1]] = VintfHALEntry{
				Name:       nm[1],
				Version:    ver,
				SourceFile: filepath.ToSlash(rel),
				RawXML:     blk,
			}
		}
		return nil
	})
	sort.Strings(files)
	return files, hals
}

// ApplyVintfMerge applies VINTF merge/relaxation options onto targetRoot with snapshot protection.
func ApplyVintfMerge(donorRoot, targetRoot string, mergeMissingHals, relaxMatrix bool, snaps *SnapshotStore, snap *SnapshotManifest) ([]string, error) {
	cleanTarget := filepath.Clean(strings.TrimSpace(targetRoot))
	if cleanTarget == "" || cleanTarget == "." {
		return nil, apperr.New(apperr.CodeInvalidPath, "VINTF 处理未指定目标工作树目录。", "")
	}
	var changed []string
	_, donorHals := scanVintfTree(donorRoot)
	targetFiles, targetHals := scanVintfTree(cleanTarget)

	if mergeMissingHals && len(donorHals) > 0 {
		// Append missing donor HAL blocks into the first target manifest.xml (or create fragment)
		var missingBlocks []string
		for name, dh := range donorHals {
			if _, exists := targetHals[name]; !exists && dh.RawXML != "" {
				missingBlocks = append(missingBlocks, "    "+strings.TrimSpace(dh.RawXML))
			}
		}
		sort.Strings(missingBlocks)
		if len(missingBlocks) > 0 {
			manifestPath := ""
			for _, rel := range targetFiles {
				if strings.Contains(strings.ToLower(rel), "manifest") {
					manifestPath = filepath.Join(cleanTarget, filepath.FromSlash(rel))
					break
				}
			}
			if manifestPath == "" {
				manifestPath = filepath.Join(cleanTarget, "etc", "vintf", "manifest", "omniforge_porting_hals.xml")
			}
			if err := safepath.EnsureSafeTarget(cleanTarget, manifestPath); err != nil {
				return changed, apperr.Wrap(apperr.CodeInvalidPath, "VINTF manifest 路径越界或命中符号链接/联接点。", manifestPath, err)
			}
			if err := snaps.RecordBeforeWrite(snap, manifestPath); err != nil {
				return changed, err
			}
			raw, rErr := os.ReadFile(manifestPath)
			var nextText string
			if rErr == nil && strings.Contains(string(raw), "</manifest>") {
				nextText = strings.Replace(string(raw), "</manifest>", strings.Join(missingBlocks, "\n")+"\n</manifest>", 1)
			} else {
				nextText = "<manifest version=\"1.0\" type=\"framework\">\n" + strings.Join(missingBlocks, "\n") + "\n</manifest>\n"
			}
			if err := safepath.MkdirAllInRoot(cleanTarget, filepath.Dir(manifestPath), 0o755); err != nil {
				return changed, err
			}
			if err := safepath.WriteFileInRoot(cleanTarget, manifestPath, []byte(nextText), 0o644); err != nil {
				return changed, err
			}
			changed = append(changed, manifestPath)
		}
	}

	if relaxMatrix {
		for _, rel := range targetFiles {
			if !strings.Contains(strings.ToLower(rel), "matrix") {
				continue
			}
			full := filepath.Join(cleanTarget, filepath.FromSlash(rel))
			if err := safepath.EnsureSafeTarget(cleanTarget, full); err != nil {
				return changed, apperr.Wrap(apperr.CodeInvalidPath, "VINTF matrix 路径越界或命中符号链接/联接点。", full, err)
			}
			raw, err := os.ReadFile(full)
			if err != nil {
				continue
			}
			text := string(raw)
			updated := regexp.MustCompile(`<hal\s+format="([^"]+)"(\s*)>`).ReplaceAllString(text, `<hal format="$1" optional="true">`)
			if updated != text {
				if err := snaps.RecordBeforeWrite(snap, full); err != nil {
					return changed, err
				}
				if err := safepath.WriteFileInRoot(cleanTarget, full, []byte(updated), 0o644); err != nil {
					return changed, err
				}
				changed = append(changed, full)
			}
		}
	}
	return changed, nil
}

// InspectVintfHals compares donor and base VINTF HAL entries for all HALs matching any substring in filters
// (or all HALs when filters is empty), including same-version matches so read-only checks (C4) show both sides.
func InspectVintfHals(donorRoot, baseRoot string, filters []string) VintfDiffReport {
	donorFiles, donorHals := scanVintfTree(donorRoot)
	baseFiles, baseHals := scanVintfTree(baseRoot)

	allNames := make(map[string]bool)
	for n := range donorHals {
		allNames[n] = true
	}
	for n := range baseHals {
		allNames[n] = true
	}
	names := make([]string, 0, len(allNames))
	for n := range allNames {
		if len(filters) > 0 {
			matched := false
			low := strings.ToLower(n)
			for _, f := range filters {
				ft := strings.ToLower(strings.TrimSpace(f))
				if ft != "" && strings.Contains(low, ft) {
					matched = true
					break
				}
			}
			if !matched {
				continue
			}
		}
		names = append(names, n)
	}
	sort.Strings(names)

	items := make([]VintfDiffItem, 0, len(names))
	for _, n := range names {
		dh, hasD := donorHals[n]
		bh, hasB := baseHals[n]
		kind := "match"
		if hasD && !hasB {
			kind = "donor_only"
		} else if !hasD && hasB {
			kind = "base_only"
		} else if dh.Version != bh.Version {
			kind = "conflict"
		}
		items = append(items, VintfDiffItem{
			Name:         n,
			DonorVersion: dh.Version,
			BaseVersion:  bh.Version,
			Kind:         kind,
		})
	}
	return VintfDiffReport{
		DonorFiles: donorFiles,
		BaseFiles:  baseFiles,
		Items:      items,
	}
}
