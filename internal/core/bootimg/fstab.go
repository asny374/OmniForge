package bootimg

import (
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"omniforge/internal/core/apperr"
)

const maxFstabFileBytes = 1 << 20 // 1 MiB safety cap for fstab text files

func readBoundedFstabFile(filePath string) ([]byte, error) {
	st, err := os.Lstat(filePath)
	if err != nil {
		return nil, err
	}
	if !st.Mode().IsRegular() {
		return nil, fmt.Errorf("not a regular file: %s", filePath)
	}
	if st.Size() > maxFstabFileBytes {
		return nil, apperr.New(apperr.CodeCorruptedInput, "fstab 文件超过 1 MiB 文本安全上限。", filePath)
	}
	f, err := os.Open(filePath)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, maxFstabFileBytes+1))
	if err != nil {
		return nil, err
	}
	if int64(len(data)) > maxFstabFileBytes {
		return nil, apperr.New(apperr.CodeCorruptedInput, "fstab 文件超过 1 MiB 文本安全上限。", filePath)
	}
	return data, nil
}

// FstabEntry represents a parsed data row from an Android fstab file.
type FstabEntry struct {
	Line          int    `json:"line"`
	Src           string `json:"src"`
	MountPoint    string `json:"mountPoint"`
	FsType        string `json:"fsType"`
	MountFlags    string `json:"mountFlags"`
	FsMgrFlags    string `json:"fsMgrFlags"`
	HasAVB        bool   `json:"hasAvb"`
	HasEncryption bool   `json:"hasEncryption"`
}

// FstabFileInfo summarizes one discovered Android fstab file under a root directory.
type FstabFileInfo struct {
	Path            string       `json:"path"`
	RelPath         string       `json:"relPath"`
	Entries         []FstabEntry `json:"entries"`
	AVBCount        int          `json:"avbCount"`
	EncryptionCount int          `json:"encryptionCount"`
	ErofsCount      int          `json:"erofsCount"`
	Ext4Count       int          `json:"ext4Count"`
}

// FstabPatchOptions configures visual/automated patching of an Android fstab file.
type FstabPatchOptions struct {
	DisableAVB        bool     `json:"disableAvb"`
	DisableEncryption bool     `json:"disableEncryption"`
	ConvertFsFrom     string   `json:"convertFsFrom,omitempty"`
	ConvertFsTo       string   `json:"convertFsTo,omitempty"`
	TargetMountPoints []string `json:"targetMountPoints,omitempty"`
}

// FstabPatchResult summarizes applied patches, backup path, and human-readable diff lines.
type FstabPatchResult struct {
	Path           string       `json:"path"`
	ChangedLines   int          `json:"changedLines"`
	BackupPath     string       `json:"backupPath"`
	DiffPreview    []string     `json:"diffPreview"`
	UpdatedEntries []FstabEntry `json:"updatedEntries"`
}

func isFstabFilename(base string) bool {
	lower := strings.ToLower(base)
	if strings.HasSuffix(lower, ".bak") {
		return false
	}
	return lower == "fstab" || strings.HasPrefix(lower, "fstab.")
}

func isAVBToken(tok string) bool {
	low := strings.ToLower(strings.TrimSpace(tok))
	return low == "avb" ||
		strings.HasPrefix(low, "avb=") ||
		strings.HasPrefix(low, "avb_keys=") ||
		low == "verify" ||
		strings.HasPrefix(low, "verify=")
}

func isEncryptionToken(tok string) bool {
	low := strings.ToLower(strings.TrimSpace(tok))
	return strings.HasPrefix(low, "fileencryption=") ||
		strings.HasPrefix(low, "forceencrypt=") ||
		strings.HasPrefix(low, "encryptable=") ||
		strings.HasPrefix(low, "forcefdeorfbe=") ||
		strings.HasPrefix(low, "metadata_encryption=")
}

func hasTokenMatching(csvFlags string, pred func(string) bool) bool {
	for _, tok := range strings.Split(csvFlags, ",") {
		if pred(tok) {
			return true
		}
	}
	return false
}

func parseFstabLines(content string) (entries []FstabEntry, avbCnt, encCnt, erofsCnt, ext4Cnt int) {
	norm := strings.ReplaceAll(content, "\r\n", "\n")
	lines := strings.Split(norm, "\n")
	for idx, rawLine := range lines {
		trimmed := strings.TrimSpace(rawLine)
		if trimmed == "" || strings.HasPrefix(trimmed, "#") {
			continue
		}
		fields := strings.Fields(trimmed)
		if len(fields) < 5 {
			continue
		}
		fsMgr := strings.Join(fields[4:], " ")
		hasAVB := hasTokenMatching(fields[4], isAVBToken)
		hasEnc := hasTokenMatching(fields[4], isEncryptionToken)
		entry := FstabEntry{
			Line:          idx + 1,
			Src:           fields[0],
			MountPoint:    fields[1],
			FsType:        fields[2],
			MountFlags:    fields[3],
			FsMgrFlags:    fsMgr,
			HasAVB:        hasAVB,
			HasEncryption: hasEnc,
		}
		if hasAVB {
			avbCnt++
		}
		if hasEnc {
			encCnt++
		}
		switch strings.ToLower(entry.FsType) {
		case "erofs":
			erofsCnt++
		case "ext4":
			ext4Cnt++
		}
		entries = append(entries, entry)
	}
	return entries, avbCnt, encCnt, erofsCnt, ext4Cnt
}

// ScanFstabFiles safely walks rootDir (refusing symlink escapes) and inspects all Android fstab.* files.
func ScanFstabFiles(rootDir string) ([]FstabFileInfo, error) {
	absRoot, err := filepath.Abs(filepath.Clean(rootDir))
	if err != nil {
		return nil, apperr.Wrap(apperr.CodeInvalidPath, "无法解析 fstab 扫描根目录。", rootDir, err)
	}
	st, err := os.Stat(absRoot)
	if err != nil || !st.IsDir() {
		return nil, apperr.Wrap(apperr.CodeInvalidPath, "fstab 扫描根目录不存在或不是目录。", absRoot, err)
	}
	realRoot, _ := filepath.EvalSymlinks(absRoot)

	var found []FstabFileInfo
	walkErr := filepath.WalkDir(absRoot, func(p string, d fs.DirEntry, wErr error) error {
		if wErr != nil {
			return wErr
		}
		if d.Type()&os.ModeSymlink != 0 {
			if d.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		if d.IsDir() || !d.Type().IsRegular() {
			return nil
		}
		if !isFstabFilename(d.Name()) {
			return nil
		}
		if realRoot != "" {
			if realP, eErr := filepath.EvalSymlinks(p); eErr == nil {
				relReal, rErr := filepath.Rel(realRoot, realP)
				if rErr != nil || !filepath.IsLocal(relReal) {
					return nil
				}
			}
		}
		rel, rErr := filepath.Rel(absRoot, p)
		if rErr != nil || !filepath.IsLocal(rel) {
			return nil
		}
		raw, rErr := readBoundedFstabFile(p)
		if rErr != nil {
			return nil
		}
		entries, avbCnt, encCnt, erofsCnt, ext4Cnt := parseFstabLines(string(raw))
		found = append(found, FstabFileInfo{
			Path:            p,
			RelPath:         filepath.ToSlash(rel),
			Entries:         entries,
			AVBCount:        avbCnt,
			EncryptionCount: encCnt,
			ErofsCount:      erofsCnt,
			Ext4Count:       ext4Cnt,
		})
		return nil
	})
	if walkErr != nil {
		return nil, apperr.Wrap(apperr.CodeInvalidPath, "扫描 fstab 文件失败。", absRoot, walkErr)
	}
	sort.Slice(found, func(i, j int) bool { return found[i].RelPath < found[j].RelPath })
	return found, nil
}

func resolveSafeFstabTarget(rootDir, relPath string) (string, error) {
	absRoot, err := filepath.Abs(filepath.Clean(rootDir))
	if err != nil {
		return "", apperr.Wrap(apperr.CodeInvalidPath, "无法解析 fstab 根目录。", rootDir, err)
	}
	realRoot, err := filepath.EvalSymlinks(absRoot)
	if err != nil {
		realRoot = absRoot
	}
	cleanRel, err := sanitizeRamdiskRelPath(relPath)
	if err != nil || cleanRel == "" {
		if err != nil {
			return "", err
		}
		return "", apperr.New(apperr.CodeInvalidPath, "fstab 相对路径为空。", relPath)
	}
	target := filepath.Join(absRoot, filepath.FromSlash(cleanRel))
	relCheck, rErr := filepath.Rel(absRoot, target)
	if rErr != nil || !filepath.IsLocal(relCheck) {
		return "", apperr.New(apperr.CodeInvalidPath, "fstab 目标路径越出根目录范围。", relPath)
	}
	st, err := os.Lstat(target)
	if err != nil {
		return "", apperr.Wrap(apperr.CodeFileNotFound, "目标 fstab 文件不存在。", target, err)
	}
	if st.Mode()&os.ModeSymlink != 0 {
		return "", apperr.New(apperr.CodeInvalidPath, "目标 fstab 为符号链接，已拦截防止目录逃逸。", relPath)
	}
	if !st.Mode().IsRegular() {
		return "", apperr.New(apperr.CodeInvalidPath, "目标 fstab 不是普通文件。", relPath)
	}
	if realTarget, eErr := filepath.EvalSymlinks(target); eErr == nil {
		realRel, rrErr := filepath.Rel(realRoot, realTarget)
		if rrErr != nil || !filepath.IsLocal(realRel) {
			return "", apperr.New(apperr.CodeInvalidPath, "目标 fstab 实际路径越出根目录范围。", relPath)
		}
	}
	return target, nil
}

func isIncompatibleWithErofs(flag string) bool {
	low := strings.ToLower(strings.TrimSpace(flag))
	return strings.HasPrefix(low, "errors=") ||
		strings.HasPrefix(low, "barrier=") ||
		low == "barrier" ||
		low == "nobarrier" ||
		low == "discard" ||
		low == "nomblk_io_submit" ||
		strings.HasPrefix(low, "data=") ||
		low == "journal_checksum" ||
		low == "noauto_da_alloc" ||
		low == "rw"
}

func isIncompatibleWithExt4(flag string) bool {
	low := strings.ToLower(strings.TrimSpace(flag))
	return strings.HasPrefix(low, "cache_strategy=") ||
		low == "dax"
}

func adjustMountFlagsForFs(mountFlags, targetFs string) string {
	tokens := strings.Split(mountFlags, ",")
	kept := make([]string, 0, len(tokens))
	hasRO := false
	for _, raw := range tokens {
		tok := strings.TrimSpace(raw)
		if tok == "" {
			continue
		}
		if strings.EqualFold(targetFs, "erofs") && isIncompatibleWithErofs(tok) {
			continue
		}
		if strings.EqualFold(targetFs, "ext4") && isIncompatibleWithExt4(tok) {
			continue
		}
		if strings.EqualFold(tok, "ro") {
			hasRO = true
		}
		kept = append(kept, tok)
	}
	if strings.EqualFold(targetFs, "erofs") && !hasRO {
		kept = append([]string{"ro"}, kept...)
	}
	if len(kept) == 0 {
		if strings.EqualFold(targetFs, "erofs") {
			return "ro"
		}
		return "defaults"
	}
	return strings.Join(kept, ",")
}

// PatchFstabFile applies requested AVB/encryption stripping and erofs<->ext4 conversions
// to an fstab file inside rootDir, saving a one-time `.bak` backup and writing atomically.
func PatchFstabFile(rootDir, relPath string, opts FstabPatchOptions) (FstabPatchResult, error) {
	targetPath, err := resolveSafeFstabTarget(rootDir, relPath)
	if err != nil {
		return FstabPatchResult{}, err
	}
	rawBytes, err := readBoundedFstabFile(targetPath)
	if err != nil {
		return FstabPatchResult{}, apperr.Wrap(apperr.CodeFileNotFound, "读取 fstab 文件失败。", targetPath, err)
	}
	rawStr := string(rawBytes)
	lineEnding := "\n"
	if strings.Contains(rawStr, "\r\n") {
		lineEnding = "\r\n"
	}
	normStr := strings.ReplaceAll(rawStr, "\r\n", "\n")
	lines := strings.Split(normStr, "\n")

	targetMntSet := make(map[string]struct{}, len(opts.TargetMountPoints))
	for _, mp := range opts.TargetMountPoints {
		if trimmed := strings.TrimSpace(mp); trimmed != "" {
			targetMntSet[trimmed] = struct{}{}
		}
	}

	convertFrom := strings.ToLower(strings.TrimSpace(opts.ConvertFsFrom))
	convertTo := strings.ToLower(strings.TrimSpace(opts.ConvertFsTo))

	changedLines := 0
	var diffPreview []string
	outLines := make([]string, len(lines))

	for idx, line := range lines {
		outLines[idx] = line
		trimmed := strings.TrimSpace(line)
		if trimmed == "" || strings.HasPrefix(trimmed, "#") {
			continue
		}
		fields := strings.Fields(trimmed)
		if len(fields) < 5 {
			continue
		}
		mntPoint := fields[1]
		if len(targetMntSet) > 0 {
			if _, ok := targetMntSet[mntPoint]; !ok {
				continue
			}
		}

		fsType := fields[2]
		mntFlags := fields[3]
		fsMgrFlags := fields[4]
		trailing := fields[5:]

		lineChanged := false

		// 1. Strip AVB / encryption flags from fs_mgr_flags
		if opts.DisableAVB || opts.DisableEncryption {
			origTokens := strings.Split(fsMgrFlags, ",")
			kept := make([]string, 0, len(origTokens))
			removedAny := false
			for _, tok := range origTokens {
				t := strings.TrimSpace(tok)
				if t == "" {
					continue
				}
				if opts.DisableAVB && isAVBToken(t) {
					removedAny = true
					continue
				}
				if opts.DisableEncryption && isEncryptionToken(t) {
					removedAny = true
					continue
				}
				kept = append(kept, t)
			}
			if removedAny {
				if len(kept) == 0 {
					fsMgrFlags = "defaults"
				} else {
					fsMgrFlags = strings.Join(kept, ",")
				}
				lineChanged = true
			}
		}

		// 2. Convert filesystem type erofs <-> ext4
		if convertFrom != "" && convertTo != "" && convertFrom != convertTo && strings.EqualFold(fsType, convertFrom) {
			fsType = convertTo
			mntFlags = adjustMountFlagsForFs(mntFlags, convertTo)
			lineChanged = true
		}

		if lineChanged {
			// Preserve leading whitespace if any.
			leadingLen := len(line) - len(strings.TrimLeft(line, " \t"))
			leading := line[:leadingLen]
			parts := []string{fields[0], fields[1], fsType, mntFlags, fsMgrFlags}
			parts = append(parts, trailing...)
			newLine := leading + strings.Join(parts, "\t")
			outLines[idx] = newLine
			changedLines++
			diffPreview = append(diffPreview,
				fmt.Sprintf("L%d - %s", idx+1, line),
				fmt.Sprintf("L%d + %s", idx+1, newLine),
			)
		}
	}

	backupPath := targetPath + ".bak"
	if changedLines > 0 {
		if _, err := os.Stat(backupPath); os.IsNotExist(err) {
			if wErr := os.WriteFile(backupPath, rawBytes, 0o644); wErr != nil {
				return FstabPatchResult{}, apperr.Wrap(apperr.CodeImageRepackFailed, "保存 fstab 原始备份 (.bak) 失败。", backupPath, wErr)
			}
		}
		patchedContent := strings.Join(outLines, lineEnding)
		tmpFile, err := os.CreateTemp(filepath.Dir(targetPath), ".fstab-patch-*.tmp")
		if err != nil {
			return FstabPatchResult{}, apperr.Wrap(apperr.CodeImageRepackFailed, "创建临时 fstab 文件失败。", targetPath, err)
		}
		tmpPath := tmpFile.Name()
		committed := false
		defer func() {
			_ = tmpFile.Close()
			if !committed {
				_ = os.Remove(tmpPath)
			}
		}()
		if _, err := tmpFile.WriteString(patchedContent); err != nil {
			return FstabPatchResult{}, err
		}
		if err := tmpFile.Sync(); err != nil {
			return FstabPatchResult{}, apperr.Wrap(apperr.CodeImageRepackFailed, "同步落盘修补后的 fstab 文件失败。", tmpPath, err)
		}
		if err := tmpFile.Close(); err != nil {
			return FstabPatchResult{}, err
		}
		if err := os.Rename(tmpPath, targetPath); err != nil {
			return FstabPatchResult{}, apperr.Wrap(apperr.CodeImageRepackFailed, "原子落盘修补后的 fstab 文件失败。", targetPath, err)
		}
		committed = true
	} else {
		if _, err := os.Stat(backupPath); os.IsNotExist(err) {
			backupPath = ""
		}
	}

	updatedRaw, err := os.ReadFile(targetPath)
	if err != nil {
		return FstabPatchResult{}, err
	}
	updatedEntries, _, _, _, _ := parseFstabLines(string(updatedRaw))

	return FstabPatchResult{
		Path:           targetPath,
		ChangedLines:   changedLines,
		BackupPath:     backupPath,
		DiffPreview:    diffPreview,
		UpdatedEntries: updatedEntries,
	}, nil
}
