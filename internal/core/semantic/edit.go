package semantic

import (
	"archive/zip"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"strings"
	"time"

	"omniforge/internal/core/apperr"
)

const (
	maxBootAnimEntryBytes = 64 << 20  // 64 MiB per uncompressed entry in bootanimation.zip
	maxBootAnimTotalBytes = 256 << 20 // 256 MiB total uncompressed cap for bootanimation.zip
	maxGAppsEntryBytes    = 512 << 20 // 512 MiB per uncompressed entry in GApps ZIP
	maxGAppsTotalBytes    = 2 << 30   // 2 GiB total uncompressed cap for GApps ZIP
)

// ReplaceResult summarizes a verified boot animation or font replacement inside an unpacked worktree.
type ReplaceResult struct {
	Kind           string        `json:"kind"` // bootanimation | font
	WorkTree       string        `json:"workTree"`
	TargetRelPath  string        `json:"targetRelPath"`
	SourcePath     string        `json:"sourcePath"`
	OldSHA256      string        `json:"oldSha256"`
	NewSHA256      string        `json:"newSha256"`
	NewSizeBytes   int64         `json:"newSizeBytes"`
	RepackedStore  bool          `json:"repackedStore,omitempty"`
	FontFormat     string        `json:"fontFormat,omitempty"`
	BootAnimDesc   *BootAnimDesc `json:"bootAnimDesc,omitempty"`
	CompletedAt    string        `json:"completedAt"`
}

// GAppsInspectResult summarizes the contents of an offline GApps ZIP package.
type GAppsInspectResult struct {
	ZipPath          string   `json:"zipPath"`
	ZipSHA256        string   `json:"zipSha256"`
	FileSize         int64    `json:"fileSize"`
	TotalFiles       int      `json:"totalFiles"`
	APKCount         int      `json:"apkCount"`
	PermissionFiles  int      `json:"permissionFiles"`
	FrameworkFiles   int      `json:"frameworkFiles"`
	DetectedRootMode string   `json:"detectedRootMode"` // system_tree | flat_payload
	SampleEntries    []string `json:"sampleEntries"`
}

// GAppsApplyResult summarizes an offline GApps Systemless module generation or worktree injection.
type GAppsApplyResult struct {
	Mode          string   `json:"mode"` // module | inject
	ZipPath       string   `json:"zipPath"`
	TargetPath    string   `json:"targetPath"` // module zip path or workTree
	FilesApplied  int      `json:"filesApplied"`
	OutputSHA256  string   `json:"outputSha256,omitempty"`
	TouchedPaths  []string `json:"touchedPaths"`
	CompletedAt   string   `json:"completedAt"`
}

// OdexStripResult summarizes verified removal of redundant Odex/VDex files for APKs with embedded classes.dex.
type OdexStripResult struct {
	WorkTree     string   `json:"workTree"`
	RemovedPaths []string `json:"removedPaths"`
	FreedBytes   int64    `json:"freedBytes"`
	CompletedAt  string   `json:"completedAt"`
}

func safeRelTarget(rel string) (string, error) {
	norm := strings.TrimLeft(strings.ReplaceAll(strings.TrimSpace(rel), "\\", "/"), "/")
	if norm == "" {
		return "", apperr.New(apperr.CodeInvalidPath, "目标相对路径为空。", "")
	}
	parts := strings.Split(norm, "/")
	clean := make([]string, 0, len(parts))
	for _, p := range parts {
		if p == "" || p == "." {
			continue
		}
		if p == ".." || strings.Contains(p, ":") {
			return "", apperr.New(apperr.CodeInvalidPath, "目标路径包含非法穿越片段："+rel, rel)
		}
		clean = append(clean, p)
	}
	if len(clean) == 0 {
		return "", apperr.New(apperr.CodeInvalidPath, "目标相对路径无效。", rel)
	}
	return strings.Join(clean, "/"), nil
}

// ReplaceBootAnimation validates replacementZipPath as an Android bootanimation.zip, optionally
// repacks it into pure ZIP STORE (uncompressed) mode required by Android's bootanimation binary,
// and atomically replaces targetRelPath inside workTree via os.OpenRoot.
func ReplaceBootAnimation(workTree, targetRelPath, replacementZipPath string, enforceStoreMode bool) (*ReplaceResult, error) {
	cleanTree := filepath.Clean(workTree)
	cleanSrc := filepath.Clean(replacementZipPath)
	rel, err := safeRelTarget(targetRelPath)
	if err != nil {
		return nil, err
	}
	st, err := os.Stat(cleanSrc)
	if err != nil || st.IsDir() {
		return nil, apperr.Wrap(apperr.CodeFileNotFound, "无法读取待替换的开机动画 ZIP 文件。", cleanSrc, err)
	}
	srcFile, err := os.Open(cleanSrc)
	if err != nil {
		return nil, apperr.Wrap(apperr.CodeFileNotFound, "无法打开开机动画 ZIP。", cleanSrc, err)
	}
	desc, err := InspectBootAnimZipBytes(srcFile, st.Size())
	_ = srcFile.Close()
	if err != nil {
		return nil, err
	}

	root, err := os.OpenRoot(cleanTree)
	if err != nil {
		return nil, apperr.Wrap(apperr.CodeFileNotFound, "无法以安全根句柄打开分区工作树。", cleanTree, err)
	}
	defer root.Close()

	oldSHA := ""
	if rf, oErr := root.Open(rel); oErr == nil {
		h := sha256.New()
		_, _ = io.Copy(h, rf)
		_ = rf.Close()
		oldSHA = hex.EncodeToString(h.Sum(nil))
	}

	repackedStore := false
	streamPath := cleanSrc
	if enforceStoreMode && !desc.StoreOnly {
		tmpPath, rErr := repackZipStoreOnlyToTempFile(cleanSrc)
		if rErr != nil {
			return nil, rErr
		}
		defer os.Remove(tmpPath)
		repackedStore = true
		streamPath = tmpPath
		// Re-inspect repacked store-only file directly from disk (streaming, zero full-file RAM copy).
		tmpSt, stErr := os.Stat(tmpPath)
		if stErr != nil {
			return nil, apperr.Wrap(apperr.CodeCorruptedInput, "无法读取重压后的开机动画临时文件。", tmpPath, stErr)
		}
		tmpF, oErr := os.Open(tmpPath)
		if oErr != nil {
			return nil, apperr.Wrap(apperr.CodeCorruptedInput, "无法打开重压后的开机动画临时文件。", tmpPath, oErr)
		}
		desc, err = InspectBootAnimZipBytes(tmpF, tmpSt.Size())
		_ = tmpF.Close()
		if err != nil {
			return nil, err
		}
	}

	inFile, err := os.Open(streamPath)
	if err != nil {
		return nil, apperr.Wrap(apperr.CodeCorruptedInput, "读取开机动画 ZIP 失败。", streamPath, err)
	}
	copyBuf := make([]byte, 128<<10)
	writtenBytes, newSHA, err := copyReaderInRootHashed(root, rel, inFile, copyBuf)
	_ = inFile.Close()
	if err != nil {
		return nil, err
	}
	return &ReplaceResult{
		Kind:          "bootanimation",
		WorkTree:      cleanTree,
		TargetRelPath: rel,
		SourcePath:    cleanSrc,
		OldSHA256:     oldSHA,
		NewSHA256:     newSHA,
		NewSizeBytes:  writtenBytes,
		RepackedStore: repackedStore,
		BootAnimDesc:  &desc,
		CompletedAt:   time.Now().Format(time.RFC3339),
	}, nil
}

func repackZipStoreOnlyToTempFile(srcZipPath string) (string, error) {
	zr, err := zip.OpenReader(srcZipPath)
	if err != nil {
		return "", apperr.Wrap(apperr.CodeCorruptedInput, "重新打包开机动画为无压缩 STORE 模式失败。", srcZipPath, err)
	}
	defer zr.Close()

	tmpFile, err := os.CreateTemp("", "omniforge-bootanim-store-*.zip")
	if err != nil {
		return "", apperr.Wrap(apperr.CodeImageRepackFailed, "无法创建开机动画 STORE 重压临时文件。", "", err)
	}
	tmpPath := tmpFile.Name()
	cleanup := func() {
		_ = tmpFile.Close()
		_ = os.Remove(tmpPath)
	}

	zw := zip.NewWriter(tmpFile)
	copyBuf := make([]byte, 128<<10)
	var totalBytes int64
	for _, f := range zr.File {
		if f.FileInfo().IsDir() {
			continue
		}
		hdr := &zip.FileHeader{
			Name:   f.Name,
			Method: zip.Store,
		}
		w, err := zw.CreateHeader(hdr)
		if err != nil {
			_ = zw.Close()
			cleanup()
			return "", err
		}
		rc, err := f.Open()
		if err != nil {
			_ = zw.Close()
			cleanup()
			return "", err
		}
		entryLimit := int64(maxBootAnimEntryBytes)
		if rem := int64(maxBootAnimTotalBytes) - totalBytes; rem < entryLimit {
			entryLimit = rem
		}
		if entryLimit < 0 {
			entryLimit = 0
		}
		n, cErr := io.CopyBuffer(w, io.LimitReader(rc, entryLimit+1), copyBuf)
		_ = rc.Close()
		if cErr != nil {
			_ = zw.Close()
			cleanup()
			return "", cErr
		}
		if n > entryLimit || totalBytes+n > maxBootAnimTotalBytes {
			_ = zw.Close()
			cleanup()
			return "", apperr.New(apperr.CodeCorruptedInput, "开机动画 ZIP 解压体积超出安全上限，已阻止重压。", f.Name)
		}
		totalBytes += n
	}
	if err := zw.Close(); err != nil {
		cleanup()
		return "", err
	}
	if err := tmpFile.Sync(); err != nil {
		cleanup()
		return "", err
	}
	if err := tmpFile.Close(); err != nil {
		_ = os.Remove(tmpPath)
		return "", err
	}
	return tmpPath, nil
}

// ReplaceImage validates replacementImgPath as PNG or JPEG and streams it into targetRelPath inside workTree via os.OpenRoot.
func ReplaceImage(workTree, targetRelPath, replacementImgPath string) (*ReplaceResult, error) {
	cleanTree := filepath.Clean(workTree)
	cleanSrc := filepath.Clean(replacementImgPath)
	rel, err := safeRelTarget(targetRelPath)
	if err != nil {
		return nil, err
	}
	srcFile, err := os.Open(cleanSrc)
	if err != nil {
		return nil, apperr.Wrap(apperr.CodeFileNotFound, "无法读取待替换的图片文件。", cleanSrc, err)
	}
	defer srcFile.Close()

	var hdr [16]byte
	nHdr, rErr := io.ReadFull(srcFile, hdr[:])
	if rErr != nil && rErr != io.ErrUnexpectedEOF && rErr != io.EOF {
		return nil, apperr.Wrap(apperr.CodeCorruptedInput, "读取图片文件头失败。", cleanSrc, rErr)
	}
	imgFmt := ""
	if nHdr >= 8 && hdr[0] == 0x89 && hdr[1] == 'P' && hdr[2] == 'N' && hdr[3] == 'G' {
		imgFmt = "PNG"
	} else if nHdr >= 3 && hdr[0] == 0xFF && hdr[1] == 0xD8 && hdr[2] == 0xFF {
		imgFmt = "JPEG"
	}
	if imgFmt == "" {
		return nil, apperr.New(apperr.CodeUnsupportedFormat, "待替换文件不是有效的 PNG 或 JPEG 图片。", cleanSrc)
	}
	if _, err := srcFile.Seek(0, io.SeekStart); err != nil {
		return nil, apperr.Wrap(apperr.CodeCorruptedInput, "无法重置图片文件读取偏移。", cleanSrc, err)
	}

	root, err := os.OpenRoot(cleanTree)
	if err != nil {
		return nil, apperr.Wrap(apperr.CodeFileNotFound, "无法打开目标分区工作树。", cleanTree, err)
	}
	defer root.Close()

	rf, oErr := root.Open(rel)
	if oErr != nil {
		return nil, apperr.Wrap(apperr.CodeFileNotFound, "目标图片路径在分区中不存在。", rel, oErr)
	}
	h := sha256.New()
	_, _ = io.Copy(h, rf)
	_ = rf.Close()
	oldSHA := hex.EncodeToString(h.Sum(nil))
	copyBuf := make([]byte, 128<<10)
	writtenBytes, newSHA, err := copyReaderInRootHashed(root, rel, srcFile, copyBuf)
	if err != nil {
		return nil, err
	}
	return &ReplaceResult{
		Kind:          "image",
		WorkTree:      cleanTree,
		TargetRelPath: rel,
		SourcePath:    cleanSrc,
		OldSHA256:     oldSHA,
		NewSHA256:     newSHA,
		NewSizeBytes:  writtenBytes,
		FontFormat:    imgFmt,
		CompletedAt:   time.Now().Format(time.RFC3339),
	}, nil
}

// ReplaceFont validates replacementFontPath as TTF/OTF/TTC and streams it into targetRelPath inside workTree via os.OpenRoot.
func ReplaceFont(workTree, targetRelPath, replacementFontPath string) (*ReplaceResult, error) {
	cleanTree := filepath.Clean(workTree)
	cleanSrc := filepath.Clean(replacementFontPath)
	rel, err := safeRelTarget(targetRelPath)
	if err != nil {
		return nil, err
	}
	srcFile, err := os.Open(cleanSrc)
	if err != nil {
		return nil, apperr.Wrap(apperr.CodeFileNotFound, "无法读取待替换的字体文件。", cleanSrc, err)
	}
	defer srcFile.Close()

	var magicHdr [16]byte
	nHdr, rErr := io.ReadFull(srcFile, magicHdr[:])
	if rErr != nil && rErr != io.ErrUnexpectedEOF && rErr != io.EOF {
		return nil, apperr.Wrap(apperr.CodeCorruptedInput, "读取字体文件头部失败。", cleanSrc, rErr)
	}
	fontFmt := DetectFontFormat(magicHdr[:nHdr])
	if fontFmt == "unknown" {
		return nil, apperr.New(apperr.CodeCorruptedInput, "所选文件不是有效的 TrueType/OpenType 字体（缺少 TTF/OTF/TTC 头部魔数）。", cleanSrc)
	}
	if _, err := srcFile.Seek(0, io.SeekStart); err != nil {
		return nil, apperr.Wrap(apperr.CodeCorruptedInput, "重置字体文件读取偏移失败。", cleanSrc, err)
	}

	root, err := os.OpenRoot(cleanTree)
	if err != nil {
		return nil, apperr.Wrap(apperr.CodeFileNotFound, "无法打开分区工作树。", cleanTree, err)
	}
	defer root.Close()

	oldSHA := ""
	if rf, oErr := root.Open(rel); oErr == nil {
		h := sha256.New()
		_, _ = io.Copy(h, rf)
		_ = rf.Close()
		oldSHA = hex.EncodeToString(h.Sum(nil))
	}
	copyBuf := make([]byte, 128<<10)
	writtenBytes, newSHA, err := copyReaderInRootHashed(root, rel, srcFile, copyBuf)
	if err != nil {
		return nil, err
	}
	return &ReplaceResult{
		Kind:          "font",
		WorkTree:      cleanTree,
		TargetRelPath: rel,
		SourcePath:    cleanSrc,
		OldSHA256:     oldSHA,
		NewSHA256:     newSHA,
		NewSizeBytes:  writtenBytes,
		FontFormat:    fontFmt,
		CompletedAt:   time.Now().Format(time.RFC3339),
	}, nil
}

func ensureParentDirsInRoot(root *os.Root, relSlash string) {
	parent := filepath.ToSlash(filepath.Dir(relSlash))
	if parent != "." && parent != "" {
		// Create intermediate directories step by step inside root.
		parts := strings.Split(parent, "/")
		cur := ""
		for _, p := range parts {
			if cur == "" {
				cur = p
			} else {
				cur += "/" + p
			}
			_ = root.Mkdir(cur, 0o755)
		}
	}
}

func writeFileInRoot(root *os.Root, relSlash string, data []byte) error {
	ensureParentDirsInRoot(root, relSlash)
	f, err := root.OpenFile(relSlash, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o644)
	if err != nil {
		return apperr.Wrap(apperr.CodeImageRepackFailed, "写入分区工作树目标文件失败。", relSlash, err)
	}
	if _, err := f.Write(data); err != nil {
		_ = f.Close()
		return apperr.Wrap(apperr.CodeImageRepackFailed, "写入文件内容失败。", relSlash, err)
	}
	return f.Close()
}

func copyReaderInRoot(root *os.Root, relSlash string, src io.Reader, buf []byte) error {
	_, _, err := copyReaderInRootHashed(root, relSlash, src, buf)
	return err
}

func copyReaderInRootHashed(root *os.Root, relSlash string, src io.Reader, buf []byte) (int64, string, error) {
	return copyBoundedReaderInRootHashed(root, relSlash, src, buf, -1)
}

func copyBoundedReaderInRootHashed(root *os.Root, relSlash string, src io.Reader, buf []byte, maxBytes int64) (int64, string, error) {
	ensureParentDirsInRoot(root, relSlash)
	parent := path.Dir(relSlash)
	tmpName := ".omniforge-" + rand.Text() + ".tmp"
	tmpRel := tmpName
	if parent != "." && parent != "" && parent != "/" {
		tmpRel = parent + "/" + tmpName
	}
	f, err := root.OpenFile(tmpRel, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o644)
	if err != nil {
		return 0, "", apperr.Wrap(apperr.CodeImageRepackFailed, "创建分区工作树临时目标文件失败。", relSlash, err)
	}
	committed := false
	defer func() {
		if !committed {
			_ = f.Close()
			_ = root.Remove(tmpRel)
		}
	}()

	reader := src
	if maxBytes >= 0 {
		reader = io.LimitReader(src, maxBytes+1)
	}
	h := sha256.New()
	n, err := io.CopyBuffer(io.MultiWriter(f, h), reader, buf)
	if err != nil {
		return 0, "", apperr.Wrap(apperr.CodeImageRepackFailed, "流式写入目标文件失败。", relSlash, err)
	}
	if maxBytes >= 0 && n > maxBytes {
		return 0, "", apperr.New(apperr.CodeCorruptedInput, "归档条目解压体积超出安全上限，已中止写入。", relSlash)
	}
	if err := f.Sync(); err != nil {
		return 0, "", apperr.Wrap(apperr.CodeImageRepackFailed, "刷盘目标临时文件失败。", relSlash, err)
	}
	if err := f.Close(); err != nil {
		return 0, "", apperr.Wrap(apperr.CodeImageRepackFailed, "关闭已写入的目标文件失败。", relSlash, err)
	}
	if st, lErr := root.Lstat(relSlash); lErr == nil && st.Mode()&os.ModeSymlink != 0 {
		return 0, "", apperr.New(apperr.CodeInvalidPath, "目标路径为符号链接，已拒绝替换。", relSlash)
	}
	if err := root.Rename(tmpRel, relSlash); err != nil {
		// Fallback for filesystems/sandboxes where NtSetInformationFile(FileRenameInformationEx)
		// is unsupported: re-verify strict containment and non-symlink status before os.Rename.
		rootBase := filepath.Clean(root.Name())
		tmpFull := filepath.Join(rootBase, filepath.FromSlash(tmpRel))
		dstFull := filepath.Join(rootBase, filepath.FromSlash(relSlash))
		relTmp, r1 := filepath.Rel(rootBase, tmpFull)
		relDst, r2 := filepath.Rel(rootBase, dstFull)
		if r1 != nil || r2 != nil || !filepath.IsLocal(relTmp) || !filepath.IsLocal(relDst) {
			return 0, "", apperr.Wrap(apperr.CodeImageRepackFailed, "原子替换分区工作树目标文件失败。", relSlash, err)
		}
		if st, lErr := os.Lstat(dstFull); lErr == nil && st.Mode()&os.ModeSymlink != 0 {
			return 0, "", apperr.New(apperr.CodeInvalidPath, "目标路径为符号链接，已拒绝替换。", relSlash)
		}
		if err2 := os.Rename(tmpFull, dstFull); err2 != nil {
			return 0, "", apperr.Wrap(apperr.CodeImageRepackFailed, "原子替换分区工作树目标文件失败。", relSlash, err2)
		}
	}
	committed = true
	return n, hex.EncodeToString(h.Sum(nil)), nil
}

// InspectGAppsArchive inspects an offline GApps ZIP package strictly read-only.
func InspectGAppsArchive(zipPath string) (*GAppsInspectResult, error) {
	cleanPath := filepath.Clean(zipPath)
	st, err := os.Stat(cleanPath)
	if err != nil || st.IsDir() {
		return nil, apperr.Wrap(apperr.CodeFileNotFound, "无法读取离线 GApps ZIP 压缩包。", cleanPath, err)
	}
	zr, err := zip.OpenReader(cleanPath)
	if err != nil {
		return nil, apperr.Wrap(apperr.CodeCorruptedInput, "GApps 文件不是合法的 ZIP 归档。", cleanPath, err)
	}
	defer zr.Close()

	hash, _ := fileSHA256(cleanPath)
	res := &GAppsInspectResult{
		ZipPath:          cleanPath,
		ZipSHA256:        hash,
		FileSize:         st.Size(),
		DetectedRootMode: "flat_payload",
	}

	for _, f := range zr.File {
		if f.FileInfo().IsDir() {
			continue
		}
		norm := strings.TrimPrefix(filepath.ToSlash(f.Name), "./")
		low := strings.ToLower(norm)
		if strings.HasPrefix(low, "meta-inf/") {
			continue
		}
		rel, ok := mapGAppsRelativePath(norm)
		if !ok {
			continue
		}
		if strings.HasPrefix(low, "system/") || strings.HasPrefix(low, "product/") || strings.HasPrefix(low, "system_ext/") {
			res.DetectedRootMode = "system_tree"
		}
		res.TotalFiles++
		if strings.HasSuffix(low, ".apk") {
			res.APKCount++
		}
		if strings.Contains(low, "/etc/permissions/") || strings.Contains(low, "/etc/sysconfig/") || strings.HasPrefix(low, "etc/permissions/") || strings.HasPrefix(low, "etc/sysconfig/") {
			res.PermissionFiles++
		}
		if strings.Contains(low, "/framework/") || strings.HasPrefix(low, "framework/") {
			res.FrameworkFiles++
		}
		if len(res.SampleEntries) < 20 {
			res.SampleEntries = append(res.SampleEntries, rel)
		}
	}
	if res.TotalFiles == 0 {
		return nil, apperr.New(apperr.CodeCorruptedInput, "所选 GApps ZIP 中未发现可部署的 system / product / priv-app / etc 文件。", cleanPath)
	}
	return res, nil
}

func mapGAppsRelativePath(zipName string) (string, bool) {
	norm := strings.TrimLeft(strings.ReplaceAll(zipName, "\\", "/"), "/")
	if norm == "" || strings.Contains(norm, "..") {
		return "", false
	}
	low := strings.ToLower(norm)
	if strings.HasPrefix(low, "meta-inf/") {
		return "", false
	}
	for _, prefix := range []string{"system/", "product/", "system_ext/", "priv-app/", "app/", "etc/", "framework/", "lib/", "lib64/"} {
		if strings.HasPrefix(low, prefix) {
			return norm, true
		}
	}
	return "", false
}

// ApplyGApps packages an offline GApps ZIP either as a lossless Systemless Magisk/KSU/APatch module ZIP
// (`mode == "module"`) or extracts verified payload files into an unpacked partition worktree (`mode == "inject"`).
func ApplyGApps(ctx context.Context, workTree, zipPath, mode, outDir string) (*GAppsApplyResult, error) {
	mode = strings.ToLower(strings.TrimSpace(mode))
	if mode != "module" && mode != "inject" {
		return nil, apperr.New(apperr.CodeInvalidPath, "GApps 落盘方式仅支持 module（无损模块 ZIP）或 inject（写入工作树）。", mode)
	}
	insp, err := InspectGAppsArchive(zipPath)
	if err != nil {
		return nil, err
	}
	zr, err := zip.OpenReader(insp.ZipPath)
	if err != nil {
		return nil, apperr.Wrap(apperr.CodeCorruptedInput, "无法打开 GApps ZIP。", insp.ZipPath, err)
	}
	defer zr.Close()

	var touched []string
	if mode == "module" {
		cleanOutDir := filepath.Clean(outDir)
		if err := os.MkdirAll(cleanOutDir, 0o755); err != nil {
			return nil, apperr.Wrap(apperr.CodeImageRepackFailed, "无法创建 GApps 模块输出目录。", outDir, err)
		}
		modZipPath := filepath.Join(cleanOutDir, "omniforge-gapps-module.zip")
		outFile, err := os.CreateTemp(cleanOutDir, ".omniforge-gapps-*.zip.tmp")
		if err != nil {
			return nil, apperr.Wrap(apperr.CodeImageRepackFailed, "无法创建 GApps 模块临时 ZIP。", cleanOutDir, err)
		}
		tmpZipPath := outFile.Name()
		committed := false
		defer func() {
			if !committed {
				_ = outFile.Close()
				_ = os.Remove(tmpZipPath)
			}
		}()

		zw := zip.NewWriter(outFile)

		writeText := func(name, content string) error {
			w, wErr := zw.Create(name)
			if wErr != nil {
				return wErr
			}
			_, wErr = w.Write([]byte(content))
			return wErr
		}
		updateBinary := "#!/sbin/sh\n# Standard Magisk / KernelSU / APatch module installer\nOUTFD=$2\nZIPFILE=$3\nmount /data 2>/dev/null\n[ -f /data/adb/magisk/util_functions.sh ] && . /data/adb/magisk/util_functions.sh && install_module && exit 0\necho \"Please install via Magisk / KernelSU / APatch Manager\" >&2\nexit 1\n"
		updaterScript := "#MAGISK\n"
		customizeSh := "# Generated by OmniForge (Offline GApps Systemless Module)\nSKIPUNZIP=0\nui_print \"- OmniForge Offline GApps Module\"\n"
		if err := writeText("META-INF/com/google/android/update-binary", updateBinary); err != nil {
			_ = zw.Close()
			return nil, err
		}
		if err := writeText("META-INF/com/google/android/updater-script", updaterScript); err != nil {
			_ = zw.Close()
			return nil, err
		}
		if err := writeText("customize.sh", customizeSh); err != nil {
			_ = zw.Close()
			return nil, err
		}
		modProp := fmt.Sprintf("id=omniforge_gapps\nname=OmniForge Offline GApps Module\nversion=1.0\nversionCode=1\nauthor=OmniForge\ndescription=Offline GApps Systemless module built from %s\n", filepath.Base(insp.ZipPath))
		if err := writeText("module.prop", modProp); err != nil {
			_ = zw.Close()
			return nil, err
		}

		copyBuf := make([]byte, 128<<10)
		var totalBytes int64
		for _, f := range zr.File {
			if err := ctx.Err(); err != nil {
				_ = zw.Close()
				return nil, err
			}
			if f.FileInfo().IsDir() {
				continue
			}
			rel, ok := mapGAppsRelativePath(f.Name)
			if !ok {
				continue
			}
			modRel := rel
			if !strings.HasPrefix(strings.ToLower(modRel), "system/") {
				modRel = "system/" + modRel
			}
			w, wErr := zw.Create(modRel)
			if wErr != nil {
				_ = zw.Close()
				return nil, wErr
			}
			rc, oErr := f.Open()
			if oErr != nil {
				_ = zw.Close()
				return nil, oErr
			}
			entryLimit := int64(maxGAppsEntryBytes)
			if rem := int64(maxGAppsTotalBytes) - totalBytes; rem < entryLimit {
				entryLimit = rem
			}
			if entryLimit < 0 {
				entryLimit = 0
			}
			n, cErr := io.CopyBuffer(w, io.LimitReader(rc, entryLimit+1), copyBuf)
			_ = rc.Close()
			if cErr != nil {
				_ = zw.Close()
				return nil, cErr
			}
			if n > entryLimit || totalBytes+n > maxGAppsTotalBytes {
				_ = zw.Close()
				return nil, apperr.New(apperr.CodeCorruptedInput, "GApps ZIP 解压体积超出安全上限，已中止模块生成。", f.Name)
			}
			totalBytes += n
			touched = append(touched, modRel)
		}
		manifestJSON, _ := json.MarshalIndent(map[string]any{
			"sourceZip":    filepath.Base(insp.ZipPath),
			"sourceSha256": insp.ZipSHA256,
			"files":        touched,
		}, "", "  ")
		if err := writeText("gapps-manifest.json", string(manifestJSON)); err != nil {
			_ = zw.Close()
			return nil, err
		}
		if err := zw.Close(); err != nil {
			return nil, err
		}
		if err := outFile.Sync(); err != nil {
			return nil, err
		}
		if err := outFile.Close(); err != nil {
			return nil, err
		}

		// Readback verification on temp file before publishing.
		vr, vErr := zip.OpenReader(tmpZipPath)
		if vErr != nil {
			return nil, apperr.Wrap(apperr.CodeImageRepackFailed, "生成的 GApps 模块 ZIP 回读校验失败。", modZipPath, vErr)
		}
		_ = vr.Close()
		if err := os.Rename(tmpZipPath, modZipPath); err != nil {
			return nil, apperr.Wrap(apperr.CodeImageRepackFailed, "无法原子发布 GApps 模块 ZIP。", modZipPath, err)
		}
		committed = true
		modSHA, _ := fileSHA256(modZipPath)
		return &GAppsApplyResult{
			Mode:         "module",
			ZipPath:      insp.ZipPath,
			TargetPath:   modZipPath,
			FilesApplied: len(touched),
			OutputSHA256: modSHA,
			TouchedPaths: touched,
			CompletedAt:  time.Now().Format(time.RFC3339),
		}, nil
	}

	// Direct worktree injection mode via os.OpenRoot.
	cleanTree := filepath.Clean(workTree)
	root, err := os.OpenRoot(cleanTree)
	if err != nil {
		return nil, apperr.Wrap(apperr.CodeFileNotFound, "无法打开目标分区工作树以注入 GApps。", cleanTree, err)
	}
	defer root.Close()

	copyBuf := make([]byte, 128<<10)
	var totalBytes int64
	for _, f := range zr.File {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if f.FileInfo().IsDir() {
			continue
		}
		rel, ok := mapGAppsRelativePath(f.Name)
		if !ok {
			continue
		}
		// Strip leading "system/" if workTree itself is already a system partition root (contains build.prop or priv-app).
		writeRel := rel
		if strings.HasPrefix(strings.ToLower(writeRel), "system/") {
			if _, sErr := root.Stat("system"); sErr != nil {
				writeRel = writeRel[len("system/"):]
			}
		}
		safeRel, sErr := safeRelTarget(writeRel)
		if sErr != nil {
			return nil, sErr
		}
		entryLimit := int64(maxGAppsEntryBytes)
		if rem := int64(maxGAppsTotalBytes) - totalBytes; rem < entryLimit {
			entryLimit = rem
		}
		if entryLimit < 0 {
			entryLimit = 0
		}
		rc, oErr := f.Open()
		if oErr != nil {
			return nil, oErr
		}
		written, _, wErr := copyBoundedReaderInRootHashed(root, safeRel, rc, copyBuf, entryLimit)
		_ = rc.Close()
		if wErr != nil {
			return nil, wErr
		}
		totalBytes += written
		touched = append(touched, safeRel)
	}

	return &GAppsApplyResult{
		Mode:         "inject",
		ZipPath:      insp.ZipPath,
		TargetPath:   cleanTree,
		FilesApplied: len(touched),
		TouchedPaths: touched,
		CompletedAt:  time.Now().Format(time.RFC3339),
	}, nil
}

// StripRedundantOdex safely removes ONLY `.odex`/`.vdex`/`.art`/`.oat` files whose paired APK/JAR
// verifiedly contains an embedded `classes.dex`. Attempting to strip any unsafe artifact is
// strictly blocked with OF-4001 before any file is modified.
func StripRedundantOdex(workTree string, relPaths []string) (*OdexStripResult, error) {
	if len(relPaths) == 0 {
		return nil, apperr.New(apperr.CodeInvalidPath, "请至少勾选一项要清理的冗余 Odex/VDex 文件。", "")
	}
	scan, err := ScanWorkTreeResources(workTree)
	if err != nil {
		return nil, err
	}
	byRel := make(map[string]OdexEntry, len(scan.OdexArtifacts))
	for _, o := range scan.OdexArtifacts {
		byRel[o.RelativePath] = o
	}

	validated := make([]OdexEntry, 0, len(relPaths))
	for _, raw := range relPaths {
		rel, pErr := safeRelTarget(raw)
		if pErr != nil {
			return nil, pErr
		}
		item, ok := byRel[rel]
		if !ok {
			return nil, apperr.New(apperr.CodeFileNotFound, fmt.Sprintf("工作树中不存在所选 Odex 项：%s", rel), rel)
		}
		if !item.SafeToStrip {
			return nil, apperr.New(
				apperr.CodeBlocked,
				fmt.Sprintf("已拦截删除 %s：%s", rel, item.Reason),
				rel,
			)
		}
		validated = append(validated, item)
	}

	root, err := os.OpenRoot(filepath.Clean(workTree))
	if err != nil {
		return nil, apperr.Wrap(apperr.CodeFileNotFound, "无法打开分区工作树执行 Odex 清理。", workTree, err)
	}
	defer root.Close()

	res := &OdexStripResult{
		WorkTree:     filepath.Clean(workTree),
		RemovedPaths: make([]string, 0, len(validated)),
		CompletedAt:  time.Now().Format(time.RFC3339),
	}
	for _, item := range validated {
		if err := root.Remove(item.RelativePath); err != nil {
			return nil, apperr.Wrap(apperr.CodeImageRepackFailed, "删除冗余 Odex 文件失败。", item.RelativePath, err)
		}
		res.RemovedPaths = append(res.RemovedPaths, item.RelativePath)
		res.FreedBytes += item.SizeBytes
	}
	return res, nil
}
