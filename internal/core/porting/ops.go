package porting

import (
	"archive/zip"
	"bufio"
	"fmt"
	"io"
	iofs "io/fs"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"

	"omniforge/internal/core/apperr"
	"omniforge/internal/core/sysinfo"
)

// ValidationIssue reports a pre-run configuration completeness problem (never flashability guesses).
type ValidationIssue struct {
	CardID   string `json:"cardId"`
	CardName string `json:"cardName"`
	Severity string `json:"severity"` // "error" | "warn"
	Message  string `json:"message"`
}

// ValidateBoardBeforeRun checks ONLY configuration completeness (missing paths, nonexistent files).
func ValidateBoardBeforeRun(b Board) []ValidationIssue {
	var issues []ValidationIssue
	ordered := b.ExecutionOrder()
	hasInput := false
	for _, c := range ordered {
		if !c.Enabled {
			continue
		}
		if strings.HasPrefix(string(c.Type), "input_") {
			hasInput = true
			if c.Type == CardInputExternal {
				files, _ := c.Config["files"].([]any)
				if len(files) == 0 {
					issues = append(issues, ValidationIssue{CardID: c.ID, CardName: c.Title, Severity: "warn", Message: "尚未添加任何外部文件"})
				}
				continue
			}
			src := strings.TrimSpace(stringFromMap(c.Config, "sourcePath"))
			if src == "" {
				issues = append(issues, ValidationIssue{CardID: c.ID, CardName: c.Title, Severity: "error", Message: "未选择输入文件或工程目录"})
			} else if _, err := os.Stat(src); err != nil {
				issues = append(issues, ValidationIssue{CardID: c.ID, CardName: c.Title, Severity: "error", Message: fmt.Sprintf("输入路径不存在：%s", src)})
			}
		}
		if c.Type == CardModifyScript {
			cmd := strings.TrimSpace(stringFromMap(c.Config, "command"))
			if cmd == "" {
				issues = append(issues, ValidationIssue{CardID: c.ID, CardName: c.Title, Severity: "error", Message: "自定义脚本/命令内容为空"})
			}
		}
		if strings.HasPrefix(string(c.Type), "output_") && c.Type != CardOutputReleaseNotes && !hasInput {
			issues = append(issues, ValidationIssue{CardID: c.ID, CardName: c.Title, Severity: "warn", Message: "前置列中未启用任何输入卡片（不拦截，请确认已手动指定源路径）"})
		}
	}
	return issues
}

func stringFromMap(m map[string]any, key string) string {
	if m == nil {
		return ""
	}
	v, ok := m[key]
	if !ok || v == nil {
		return ""
	}
	if s, ok := v.(string); ok {
		return s
	}
	return fmt.Sprint(v)
}

// FilePatchRule describes one file-level modification rule in the modify_file_patch card.
type FilePatchRule struct {
	Op          string `json:"op"` // copy_from_donor | copy_external | text_replace | write_text | delete_file
	SourcePath  string `json:"sourcePath,omitempty"`
	TargetRel   string `json:"targetRel"`
	FindText    string `json:"findText,omitempty"`
	ReplaceText string `json:"replaceText,omitempty"`
	Content     string `json:"content,omitempty"`
}

// ApplyFilePatches applies a list of FilePatchRules onto targetRoot with full snapshot tracking.
func ApplyFilePatches(donorRoot, targetRoot string, rules []FilePatchRule, snaps *SnapshotStore, snap *SnapshotManifest) ([]string, error) {
	if strings.TrimSpace(targetRoot) == "" {
		return nil, apperr.New(apperr.CodeInvalidPath, "文件补丁未指定目标工作树目录。", "")
	}
	cleanTarget := filepath.Clean(targetRoot)
	var changed []string

	for idx, r := range rules {
		rel := strings.TrimLeft(strings.ReplaceAll(strings.TrimSpace(r.TargetRel), "\\", "/"), "/")
		if rel == "" || strings.Contains(rel, "..") {
			return changed, apperr.New(apperr.CodeInvalidPath, fmt.Sprintf("补丁规则 #%d 目标相对路径无效：%q", idx+1, r.TargetRel), r.TargetRel)
		}
		dst := filepath.Join(cleanTarget, filepath.FromSlash(rel))
		if err := snaps.RecordBeforeWrite(snap, dst); err != nil {
			return changed, err
		}

		switch strings.ToLower(strings.TrimSpace(r.Op)) {
		case "copy_from_donor":
			if strings.TrimSpace(donorRoot) == "" {
				return changed, apperr.New(apperr.CodeInvalidPath, "从供体复制需要指定供体已解包目录。", "")
			}
			srcRel := strings.TrimLeft(strings.ReplaceAll(strings.TrimSpace(r.SourcePath), "\\", "/"), "/")
			if srcRel == "" {
				srcRel = rel
			}
			if strings.Contains(srcRel, "..") {
				return changed, apperr.New(apperr.CodeInvalidPath, "供体源路径不允许路径穿越。", srcRel)
			}
			src := filepath.Join(filepath.Clean(donorRoot), filepath.FromSlash(srcRel))
			if err := copyFileSimple(src, dst); err != nil {
				return changed, apperr.Wrap(apperr.CodeFileNotFound, fmt.Sprintf("从供体复制文件失败：%s", srcRel), src, err)
			}
			changed = append(changed, dst)

		case "copy_external":
			src := filepath.Clean(strings.TrimSpace(r.SourcePath))
			if src == "" || src == "." {
				return changed, apperr.New(apperr.CodeInvalidPath, fmt.Sprintf("补丁规则 #%d 缺少外部源文件路径。", idx+1), "")
			}
			if err := copyFileSimple(src, dst); err != nil {
				return changed, apperr.Wrap(apperr.CodeFileNotFound, fmt.Sprintf("复制外部文件失败：%s", src), src, err)
			}
			changed = append(changed, dst)

		case "text_replace":
			raw, err := os.ReadFile(dst)
			if err != nil {
				return changed, apperr.Wrap(apperr.CodeFileNotFound, fmt.Sprintf("文本替换找不到目标文件：%s", rel), dst, err)
			}
			if r.FindText == "" {
				return changed, apperr.New(apperr.CodeInvalidPath, fmt.Sprintf("补丁规则 #%d 查找内容不能为空。", idx+1), rel)
			}
			next := strings.ReplaceAll(string(raw), r.FindText, r.ReplaceText)
			if err := os.WriteFile(dst, []byte(next), 0o644); err != nil {
				return changed, apperr.Wrap(apperr.CodeStateSaveFailed, "写入文本替换结果失败。", dst, err)
			}
			changed = append(changed, dst)

		case "write_text":
			if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
				return changed, err
			}
			if err := os.WriteFile(dst, []byte(r.Content), 0o644); err != nil {
				return changed, apperr.Wrap(apperr.CodeStateSaveFailed, "写入文件内容失败。", dst, err)
			}
			changed = append(changed, dst)

		case "delete_file":
			if err := os.Remove(dst); err != nil && !os.IsNotExist(err) {
				return changed, apperr.Wrap(apperr.CodeStateSaveFailed, "删除目标文件失败。", dst, err)
			}
			changed = append(changed, dst)

		default:
			return changed, apperr.New(apperr.CodeUnsupportedFormat, fmt.Sprintf("不支持的补丁操作类型：%q", r.Op), r.Op)
		}
	}
	return changed, nil
}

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
	if strings.TrimSpace(root) == "" {
		return files, hals
	}
	_ = filepath.WalkDir(root, func(p string, d iofs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return nil
		}
		slash := strings.ToLower(filepath.ToSlash(p))
		if !strings.HasSuffix(slash, ".xml") || !strings.Contains(slash, "/vintf/") {
			return nil
		}
		raw, rErr := os.ReadFile(p)
		if rErr != nil {
			return nil
		}
		rel, _ := filepath.Rel(root, p)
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
	if strings.TrimSpace(targetRoot) == "" {
		return nil, apperr.New(apperr.CodeInvalidPath, "VINTF 处理未指定目标工作树目录。", "")
	}
	var changed []string
	_, donorHals := scanVintfTree(donorRoot)
	targetFiles, targetHals := scanVintfTree(targetRoot)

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
					manifestPath = filepath.Join(targetRoot, filepath.FromSlash(rel))
					break
				}
			}
			if manifestPath == "" {
				manifestPath = filepath.Join(targetRoot, "etc", "vintf", "manifest", "omniforge_porting_hals.xml")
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
			if err := os.MkdirAll(filepath.Dir(manifestPath), 0o755); err != nil {
				return changed, err
			}
			if err := os.WriteFile(manifestPath, []byte(nextText), 0o644); err != nil {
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
			full := filepath.Join(targetRoot, filepath.FromSlash(rel))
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
				if err := os.WriteFile(full, []byte(updated), 0o644); err != nil {
					return changed, err
				}
				changed = append(changed, full)
			}
		}
	}
	return changed, nil
}

// ApplyPropDecisions writes user-selected PropDiffItem choices onto targetRoot's .prop files.
func ApplyPropDecisions(targetRoot string, items []PropDiffItem, snaps *SnapshotStore, snap *SnapshotManifest) ([]string, error) {
	if strings.TrimSpace(targetRoot) == "" {
		return nil, apperr.New(apperr.CodeInvalidPath, "Prop 合并未指定目标工作树目录。", "")
	}
	// Discover actual .prop file paths keyed by normalized group
	groupToFiles := make(map[string][]string)
	_ = filepath.WalkDir(targetRoot, func(p string, d iofs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return nil
		}
		if !strings.HasSuffix(strings.ToLower(d.Name()), ".prop") {
			return nil
		}
		rel, rErr := filepath.Rel(targetRoot, p)
		if rErr != nil {
			return nil
		}
		g := normalizePropGroup(filepath.ToSlash(rel))
		groupToFiles[g] = append(groupToFiles[g], p)
		return nil
	})

	byGroup := make(map[string][]PropDiffItem)
	for _, it := range items {
		byGroup[it.Group] = append(byGroup[it.Group], it)
	}

	var changed []string
	for group, groupItems := range byGroup {
		files := groupToFiles[group]
		if len(files) == 0 {
			continue
		}
		propFile := files[0]
		raw, err := os.ReadFile(propFile)
		if err != nil {
			continue
		}
		lines := splitLines(string(raw))
		desired := make(map[string]struct {
			delete bool
			val    string
		})
		for _, it := range groupItems {
			switch it.Choice {
			case "donor":
				if it.DonorValue != "" {
					desired[it.Key] = struct {
						delete bool
						val    string
					}{val: it.DonorValue}
				}
			case "base":
				if it.BaseValue != "" {
					desired[it.Key] = struct {
						delete bool
						val    string
					}{val: it.BaseValue}
				}
			case "custom":
				desired[it.Key] = struct {
					delete bool
					val    string
				}{val: it.CustomValue}
			case "delete":
				desired[it.Key] = struct {
					delete bool
					val    string
				}{delete: true}
			}
		}

		applied := make(map[string]bool)
		outLines := make([]string, 0, len(lines)+len(desired))
		modified := false
		for _, line := range lines {
			trim := strings.TrimSpace(line)
			if trim == "" || strings.HasPrefix(trim, "#") {
				outLines = append(outLines, line)
				continue
			}
			eq := strings.IndexByte(trim, '=')
			if eq <= 0 {
				outLines = append(outLines, line)
				continue
			}
			k := strings.TrimSpace(trim[:eq])
			if rule, ok := desired[k]; ok {
				applied[k] = true
				if rule.delete {
					modified = true
					continue
				}
				newLine := k + "=" + rule.val
				if newLine != trim {
					modified = true
				}
				outLines = append(outLines, newLine)
				continue
			}
			outLines = append(outLines, line)
		}
		// Append new keys that did not exist in the file yet
		var appendKeys []string
		for k, rule := range desired {
			if !applied[k] && !rule.delete {
				appendKeys = append(appendKeys, k)
			}
		}
		sort.Strings(appendKeys)
		for _, k := range appendKeys {
			outLines = append(outLines, k+"="+desired[k].val)
			modified = true
		}

		if modified {
			if err := snaps.RecordBeforeWrite(snap, propFile); err != nil {
				return changed, err
			}
			if err := os.WriteFile(propFile, []byte(strings.Join(outLines, "\n")+"\n"), 0o644); err != nil {
				return changed, apperr.Wrap(apperr.CodeStateSaveFailed, "写回 Prop 文件失败。", propFile, err)
			}
			changed = append(changed, propFile)
		}
	}
	return changed, nil
}

func splitLines(s string) []string {
	var out []string
	sc := bufio.NewScanner(strings.NewReader(strings.ReplaceAll(s, "\r\n", "\n")))
	for sc.Scan() {
		out = append(out, sc.Text())
	}
	return out
}

// ExportDSUZip packages selected partition .img files into a DSU-compatible zip archive
// without ever overwriting existing output archives.
func ExportDSUZip(imagePaths []string, desiredZipPath string) (string, error) {
	if len(imagePaths) == 0 {
		return "", apperr.New(apperr.CodeInvalidPath, "导出 DSU 包至少需要一个分区镜像（如 system.img）。", "")
	}
	outPath, _, err := sysinfo.ResolveUniqueOutputPath(desiredZipPath)
	if err != nil {
		return "", err
	}
	if err := os.MkdirAll(filepath.Dir(outPath), 0o755); err != nil {
		return "", err
	}
	f, err := os.OpenFile(outPath, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o644)
	if err != nil {
		return "", apperr.Wrap(apperr.CodeStateSaveFailed, "创建 DSU 压缩包失败。", outPath, err)
	}
	zw := zip.NewWriter(f)
	for _, img := range imagePaths {
		if err := addFileToZip(zw, img, filepath.Base(img), zip.Store); err != nil {
			_ = zw.Close()
			_ = f.Close()
			_ = os.Remove(outPath)
			return "", err
		}
	}
	if err := zw.Close(); err != nil {
		_ = f.Close()
		_ = os.Remove(outPath)
		return "", err
	}
	if err := f.Close(); err != nil {
		_ = os.Remove(outPath)
		return "", err
	}
	return outPath, nil
}

// ExportRecoveryZip packages selected partition images + updater-script into a Recovery flashable zip.
func ExportRecoveryZip(imagePaths []string, desiredZipPath, boardName string) (string, error) {
	if len(imagePaths) == 0 {
		return "", apperr.New(apperr.CodeInvalidPath, "导出卡刷包至少需要一个分区镜像。", "")
	}
	outPath, _, err := sysinfo.ResolveUniqueOutputPath(desiredZipPath)
	if err != nil {
		return "", err
	}
	if err := os.MkdirAll(filepath.Dir(outPath), 0o755); err != nil {
		return "", err
	}
	f, err := os.OpenFile(outPath, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o644)
	if err != nil {
		return "", apperr.Wrap(apperr.CodeStateSaveFailed, "创建卡刷包失败。", outPath, err)
	}
	zw := zip.NewWriter(f)

	var script strings.Builder
	fmt.Fprintf(&script, "ui_print(\"OmniForge Porting Package: %s\");\n", strings.ReplaceAll(boardName, `"`, `'`))
	for _, img := range imagePaths {
		base := filepath.Base(img)
		part := normalizePartName(base)
		if err := addFileToZip(zw, img, "images/"+base, zip.Store); err != nil {
			_ = zw.Close()
			_ = f.Close()
			_ = os.Remove(outPath)
			return "", err
		}
		fmt.Fprintf(&script, "ui_print(\"Flashing %s...\");\n", part)
		fmt.Fprintf(&script, "package_extract_file(\"images/%s\", \"/dev/block/by-name/%s\");\n", base, part)
	}
	script.WriteString("ui_print(\"Done.\");\n")

	if w, wErr := zw.Create("META-INF/com/google/android/updater-script"); wErr == nil {
		_, _ = w.Write([]byte(script.String()))
	}
	if w, wErr := zw.Create("META-INF/com/google/android/update-binary"); wErr == nil {
		_, _ = w.Write([]byte("#!/sbin/sh\n# OmniForge generated recovery installer stub\nOUTFD=$2\nZIPFILE=$3\necho \"ui_print OmniForge package ready\" > /proc/self/fd/$OUTFD\n"))
	}

	if err := zw.Close(); err != nil {
		_ = f.Close()
		_ = os.Remove(outPath)
		return "", err
	}
	if err := f.Close(); err != nil {
		_ = os.Remove(outPath)
		return "", err
	}
	return outPath, nil
}

// ExportFastbootFolder creates a fastboot-flashable directory containing images/ + flash_all.bat + flash_all.sh.
func ExportFastbootFolder(imagePaths []string, desiredDir, boardName string) (string, error) {
	if len(imagePaths) == 0 {
		return "", apperr.New(apperr.CodeInvalidPath, "导出线刷包至少需要一个分区镜像。", "")
	}
	outDir, _, err := sysinfo.ResolveUniqueOutputPath(desiredDir)
	if err != nil {
		return "", err
	}
	imgDir := filepath.Join(outDir, "images")
	if err := os.MkdirAll(imgDir, 0o755); err != nil {
		return "", apperr.Wrap(apperr.CodeStateSaveFailed, "无法创建线刷包输出目录。", imgDir, err)
	}

	var bat, sh strings.Builder
	bat.WriteString("@echo off\r\n")
	fmt.Fprintf(&bat, "echo OmniForge Porting Fastboot Package: %s\r\n", boardName)
	sh.WriteString("#!/usr/bin/env sh\nset -e\n")
	fmt.Fprintf(&sh, "echo \"OmniForge Porting Fastboot Package: %s\"\n", strings.ReplaceAll(boardName, `"`, `'`))

	for _, img := range imagePaths {
		base := filepath.Base(img)
		part := normalizePartName(base)
		if err := copyFileSimple(img, filepath.Join(imgDir, base)); err != nil {
			return "", err
		}
		fmt.Fprintf(&bat, "fastboot flash %s \"%%~dp0images\\%s\" || exit /b 1\r\n", part, base)
		fmt.Fprintf(&sh, "fastboot flash %s \"$(dirname \"$0\")/images/%s\"\n", part, base)
	}
	bat.WriteString("fastboot reboot\r\n")
	sh.WriteString("fastboot reboot\n")

	if err := os.WriteFile(filepath.Join(outDir, "flash_all.bat"), []byte(bat.String()), 0o644); err != nil {
		return "", err
	}
	if err := os.WriteFile(filepath.Join(outDir, "flash_all.sh"), []byte(sh.String()), 0o755); err != nil {
		return "", err
	}
	return outDir, nil
}

func addFileToZip(zw *zip.Writer, srcPath, zipName string, method uint16) error {
	f, err := os.Open(srcPath)
	if err != nil {
		return apperr.Wrap(apperr.CodeFileNotFound, "打包时无法读取源文件。", srcPath, err)
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return err
	}
	hdr, err := zip.FileInfoHeader(info)
	if err != nil {
		return err
	}
	hdr.Name = zipName
	hdr.Method = method
	w, err := zw.CreateHeader(hdr)
	if err != nil {
		return err
	}
	_, err = io.Copy(w, f)
	return err
}
