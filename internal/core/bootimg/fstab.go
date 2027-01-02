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
	"omniforge/internal/core/safepath"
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
	DisableAVB         bool     `json:"disableAvb"`
	DisableEncryption  bool     `json:"disableEncryption"`
	ConvertFsFrom      string   `json:"convertFsFrom,omitempty"`
	ConvertFsTo        string   `json:"convertFsTo,omitempty"`
	InsertExt4Fallback bool     `json:"insertExt4Fallback,omitempty"` // REQ-03: insert/preserve ext4 fallback mount line on cross-FS conversion
	TargetMountPoints  []string `json:"targetMountPoints,omitempty"`
}

// FstabConsistencyIssue reports a mismatch between fstab fs_type and actual partition image filesystem (REQ-03).
type FstabConsistencyIssue struct {
	Line       int    `json:"line"`
	MountPoint string `json:"mountPoint"`
	FstabType  string `json:"fstabType"`
	ActualType string `json:"actualType"`
}

// FstabConsistencyReport summarizes fstab vs actual partition filesystem verification.
type FstabConsistencyReport struct {
	Path       string                  `json:"path"`
	Checked    int                     `json:"checked"`
	Consistent bool                    `json:"consistent"`
	Issues     []FstabConsistencyIssue `json:"issues"`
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
	cleanRel, err := sanitizeRamdiskRelPath(relPath)
	if err != nil || cleanRel == "" {
		if err != nil {
			return "", err
		}
		return "", apperr.New(apperr.CodeInvalidPath, "fstab 相对路径为空。", relPath)
	}
	target := filepath.Join(absRoot, filepath.FromSlash(cleanRel))
	if err := safepath.EnsureSafeTarget(absRoot, target); err != nil {
		return "", apperr.Wrap(apperr.CodeInvalidPath, "fstab 目标路径越界或命中符号链接/联接点。", relPath, err)
	}
	st, err := os.Lstat(target)
	if err != nil {
		return "", apperr.Wrap(apperr.CodeFileNotFound, "目标 fstab 文件不存在。", target, err)
	}
	if !st.Mode().IsRegular() {
		return "", apperr.New(apperr.CodeInvalidPath, "目标 fstab 不是普通文件。", relPath)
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
		low == "auto_da_alloc" ||
		low == "inlinecrypt" ||
		low == "nodelalloc" ||
		low == "delalloc" ||
		low == "block_validity" ||
		low == "dioread_nolock" ||
		low == "quota" ||
		low == "usrquota" ||
		low == "grpquota" ||
		low == "prjquota" ||
		strings.HasPrefix(low, "commit=") ||
		strings.HasPrefix(low, "resgid=") ||
		strings.HasPrefix(low, "resuid=") ||
		strings.HasPrefix(low, "inode_readahead_blks=") ||
		strings.HasPrefix(low, "stripe=") ||
		strings.HasPrefix(low, "max_batch_time=") ||
		strings.HasPrefix(low, "min_batch_time=") ||
		strings.HasPrefix(low, "journal_ioprio=") ||
		strings.HasPrefix(low, "jqfmt=") ||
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
	outLines := make([]string, 0, len(lines)+4)

	ext4CountByMount := map[string]int{}
	erofsCountByMount := map[string]int{}
	for _, line := range lines {
		trimmed := strings.TrimSpace(line)
		if trimmed == "" || strings.HasPrefix(trimmed, "#") {
			continue
		}
		f := strings.Fields(trimmed)
		if len(f) >= 3 {
			if strings.EqualFold(f[2], "ext4") {
				ext4CountByMount[f[1]]++
			} else if strings.EqualFold(f[2], "erofs") {
				erofsCountByMount[f[1]]++
			}
		}
	}

	for idx, line := range lines {
		trimmed := strings.TrimSpace(line)
		if trimmed == "" || strings.HasPrefix(trimmed, "#") {
			outLines = append(outLines, line)
			continue
		}
		fields := strings.Fields(trimmed)
		if len(fields) < 5 {
			outLines = append(outLines, line)
			continue
		}
		mntPoint := fields[1]
		if len(targetMntSet) > 0 {
			if _, ok := targetMntSet[mntPoint]; !ok {
				outLines = append(outLines, line)
				continue
			}
		}

		fsType := fields[2]
		origFsType := fsType
		mntFlags := fields[3]
		origMntFlags := mntFlags
		fsMgrFlags := fields[4]
		trailing := fields[5:]

		lineChanged := false
		convertedToErofs := false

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
		// Skip converting an ext4 fallback line to erofs if an erofs entry already exists for the same mountpoint.
		skipDupErofs := convertFrom == "ext4" && convertTo == "erofs" && erofsCountByMount[mntPoint] > 0
		if !skipDupErofs && convertFrom != "" && convertTo != "" && convertFrom != convertTo && strings.EqualFold(fsType, convertFrom) {
			fsType = convertTo
			mntFlags = adjustMountFlagsForFs(mntFlags, convertTo)
			lineChanged = true
			if convertTo == "erofs" {
				convertedToErofs = true
				erofsCountByMount[mntPoint]++
				if strings.EqualFold(origFsType, "ext4") {
					ext4CountByMount[mntPoint]--
				}
			}
		}

		if lineChanged {
			leadingLen := len(line) - len(strings.TrimLeft(line, " \t"))
			leading := line[:leadingLen]
			parts := []string{fields[0], fields[1], fsType, mntFlags, fsMgrFlags}
			parts = append(parts, trailing...)
			newLine := leading + strings.Join(parts, "\t")
			outLines = append(outLines, newLine)
			changedLines++
			diffPreview = append(diffPreview,
				fmt.Sprintf("L%d - %s", idx+1, line),
				fmt.Sprintf("L%d + %s", idx+1, newLine),
			)
			if opts.InsertExt4Fallback && convertedToErofs && ext4CountByMount[mntPoint] <= 0 {
				fbFlags := adjustMountFlagsForFs(origMntFlags, "ext4")
				fbParts := []string{fields[0], fields[1], "ext4", fbFlags, fsMgrFlags}
				fbParts = append(fbParts, trailing...)
				fbLine := leading + strings.Join(fbParts, "\t")
				outLines = append(outLines, fbLine)
				ext4CountByMount[mntPoint]++
				changedLines++
				diffPreview = append(diffPreview, fmt.Sprintf("L%d+ + %s", idx+1, fbLine))
			}
		} else {
			outLines = append(outLines, line)
		}
	}

	backupPath := targetPath + ".bak"
	if changedLines > 0 {
		if _, err := os.Stat(backupPath); os.IsNotExist(err) {
			if wErr := safepath.WriteFileInRoot(rootDir, backupPath, rawBytes, 0o644); wErr != nil {
				return FstabPatchResult{}, apperr.Wrap(apperr.CodeImageRepackFailed, "安全保存 fstab 原始备份 (.bak) 失败。", backupPath, wErr)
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

// ValidateFstabAgainstPartitionFS verifies that each partition in actualPartitionFS (e.g. "system":"erofs")
// has a matching fs_type entry in the given fstab file (REQ-03).
func ValidateFstabAgainstPartitionFS(rootDir, relPath string, actualPartitionFS map[string]string) (FstabConsistencyReport, error) {
	targetPath, err := resolveSafeFstabTarget(rootDir, relPath)
	if err != nil {
		return FstabConsistencyReport{}, err
	}
	rawBytes, err := readBoundedFstabFile(targetPath)
	if err != nil {
		return FstabConsistencyReport{}, apperr.Wrap(apperr.CodeFileNotFound, "读取 fstab 文件失败。", targetPath, err)
	}
	entries, _, _, _, _ := parseFstabLines(string(rawBytes))

	normActual := map[string]string{}
	for k, v := range actualPartitionFS {
		mk := strings.TrimPrefix(strings.ToLower(strings.TrimSpace(k)), "/")
		if mk != "" && strings.TrimSpace(v) != "" {
			normActual[mk] = strings.ToLower(strings.TrimSpace(v))
		}
	}

	mountTypes := map[string]map[string]bool{}
	mountFirstLine := map[string]int{}
	mountOrigPath := map[string]string{}
	for _, e := range entries {
		rawMP := strings.ToLower(strings.TrimSpace(e.MountPoint))
		mp := strings.TrimPrefix(rawMP, "/")
		// Android 10+ System-as-Root mounts `system` at `/`.
		if rawMP == "/" {
			srcName := strings.ToLower(strings.TrimSpace(e.Src))
			if srcName == "system" || strings.HasSuffix(srcName, "/system") || strings.Contains(srcName, "system") {
				mp = "system"
			} else if srcName != "" {
				mp = filepath.Base(strings.ReplaceAll(srcName, `\`, "/"))
			}
		}
		if mp == "" {
			continue
		}
		if mountTypes[mp] == nil {
			mountTypes[mp] = map[string]bool{}
			mountFirstLine[mp] = e.Line
			mountOrigPath[mp] = e.MountPoint
		}
		mountTypes[mp][strings.ToLower(strings.TrimSpace(e.FsType))] = true
	}

	rep := FstabConsistencyReport{
		Path:       targetPath,
		Consistent: true,
		Issues:     []FstabConsistencyIssue{},
	}
	parts := make([]string, 0, len(normActual))
	for part := range normActual {
		parts = append(parts, part)
	}
	sort.Strings(parts)
	for _, part := range parts {
		actualFS := normActual[part]
		types, ok := mountTypes[part]
		if !ok {
			continue
		}
		rep.Checked++
		if !types[actualFS] {
			listed := make([]string, 0, len(types))
			for t := range types {
				listed = append(listed, t)
			}
			sort.Strings(listed)
			mpLabel := mountOrigPath[part]
			if mpLabel == "" {
				mpLabel = "/" + part
			}
			rep.Consistent = false
			rep.Issues = append(rep.Issues, FstabConsistencyIssue{
				Line:       mountFirstLine[part],
				MountPoint: mpLabel,
				FstabType:  strings.Join(listed, "/"),
				ActualType: actualFS,
			})
		}
	}
	return rep, nil
}
