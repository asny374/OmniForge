// Package semantic implements pure-Go offline semantic ROM editing and resource
// thumbnail preview (Spec Section 5 Phase 2):
//   - Image/wallpaper & bootanimation.zip thumbnail preview (PNG/JPEG decoding + scaling)
//   - Boot animation replacement (with automatic Android STORE-mode ZIP enforcement)
//   - Font replacement (TTF/OTF/TTC header validation)
//   - Offline GApps archive inspection, Systemless module ZIP generation, & worktree injection
//   - ART Odex/VDex/ART scanning & verified safe redundant-odex cleanup (never strips dex-less APKs)
//
// Zero GUI/Wails imports. All worktree mutations use os.OpenRoot and never follow symlinks.
package semantic

import (
	"archive/zip"
	"bufio"
	"bytes"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"fmt"
	"image"
	_ "image/jpeg"
	"image/png"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"

	"omniforge/internal/core/apperr"
)

const (
	maxPreviewImageBytes   = 8 << 20  // 8 MiB per raw image for thumbnail generation
	maxBootAnimInspectSize = 64 << 20 // 64 MiB cap when inspecting bootanimation.zip
	maxThumbDimension      = 160
	maxImagePreviews       = 36
	maxBootAnimFrames      = 4
)

// BootAnimDesc summarizes parsed Android bootanimation.zip `desc.txt` metadata.
type BootAnimDesc struct {
	Width      int      `json:"width"`
	Height     int      `json:"height"`
	FPS        int      `json:"fps"`
	PartCount  int      `json:"partCount"`
	FrameCount int      `json:"frameCount"`
	StoreOnly  bool     `json:"storeOnly"`
	RawDesc    string   `json:"rawDesc,omitempty"`
	Thumbnails []string `json:"thumbnails,omitempty"` // data:image/png;base64,...
}

// BootAnimEntry describes a discovered boot animation archive inside an unpacked partition.
type BootAnimEntry struct {
	RelativePath string       `json:"relativePath"`
	SizeBytes    int64        `json:"sizeBytes"`
	SHA256       string       `json:"sha256"`
	Desc         BootAnimDesc `json:"desc"`
}

// ImageResource describes a previewable PNG/JPEG wallpaper or image resource.
type ImageResource struct {
	RelativePath string `json:"relativePath"`
	SizeBytes    int64  `json:"sizeBytes"`
	Width        int    `json:"width"`
	Height       int    `json:"height"`
	Format       string `json:"format"`
	ThumbnailURL string `json:"thumbnailUrl"` // data:image/png;base64,...
}

// FontResource describes a TTF/OTF/TTC font file inside an unpacked partition.
type FontResource struct {
	RelativePath string `json:"relativePath"`
	SizeBytes    int64  `json:"sizeBytes"`
	Format       string `json:"format"` // TTF | OTF | TTC | unknown
	SHA256       string `json:"sha256"`
}

// OdexEntry describes a discovered pre-optimized ART/Dalvik artifact (.odex/.vdex/.art/.oat).
type OdexEntry struct {
	RelativePath   string `json:"relativePath"`
	Kind           string `json:"kind"` // odex | vdex | art | oat
	SizeBytes      int64  `json:"sizeBytes"`
	PairedPackage  string `json:"pairedPackage,omitempty"`
	HasEmbeddedDex bool   `json:"hasEmbeddedDex"`
	SafeToStrip    bool   `json:"safeToStrip"`
	Reason         string `json:"reason"`
}

// WorkTreeResourceScan summarizes all previewable media, fonts, boot animations, and Odex artifacts.
type WorkTreeResourceScan struct {
	WorkTree       string          `json:"workTree"`
	BootAnimations []BootAnimEntry `json:"bootAnimations"`
	Images         []ImageResource `json:"images"`
	Fonts          []FontResource  `json:"fonts"`
	OdexArtifacts  []OdexEntry     `json:"odexArtifacts"`
	TotalImages    int             `json:"totalImages"`
	TruncatedImgs  bool            `json:"truncatedImages"`
}

// MakeThumbnailDataURL decodes a PNG or JPEG byte slice, scales it to fit within maxDim x maxDim
// preserving aspect ratio, and encodes it as a compact `data:image/png;base64,...` URI.
func MakeThumbnailDataURL(raw []byte, maxDim int) (dataURL string, origW, origH int, format string, err error) {
	if maxDim <= 0 {
		maxDim = maxThumbDimension
	}
	img, fmtName, err := image.Decode(bytes.NewReader(raw))
	if err != nil {
		return "", 0, 0, "", err
	}
	bounds := img.Bounds()
	origW = bounds.Dx()
	origH = bounds.Dy()
	if origW <= 0 || origH <= 0 {
		return "", 0, 0, fmtName, fmt.Errorf("empty image bounds")
	}

	targetW, targetH := origW, origH
	if targetW > maxDim || targetH > maxDim {
		if targetW >= targetH {
			targetH = max(1, origH*maxDim/origW)
			targetW = maxDim
		} else {
			targetW = max(1, origW*maxDim/origH)
			targetH = maxDim
		}
	}

	dst := image.NewNRGBA(image.Rect(0, 0, targetW, targetH))
	for y := 0; y < targetH; y++ {
		sy := bounds.Min.Y + y*origH/targetH
		for x := 0; x < targetW; x++ {
			sx := bounds.Min.X + x*origW/targetW
			dst.Set(x, y, img.At(sx, sy))
		}
	}
	var out bytes.Buffer
	if err := png.Encode(&out, dst); err != nil {
		return "", origW, origH, fmtName, err
	}
	return "data:image/png;base64," + base64.StdEncoding.EncodeToString(out.Bytes()), origW, origH, fmtName, nil
}

// InspectBootAnimZipBytes parses `desc.txt`, checks STORE compression compliance, and builds
// up to maxBootAnimFrames sample frame thumbnails from a bootanimation.zip byte stream.
func InspectBootAnimZipBytes(r io.ReaderAt, size int64) (BootAnimDesc, error) {
	var out BootAnimDesc
	zr, err := zip.NewReader(r, size)
	if err != nil {
		return out, apperr.Wrap(apperr.CodeCorruptedInput, "无法解析开机动画 ZIP 归档。", "", err)
	}

	out.StoreOnly = true
	var descBytes []byte
	var frameFiles []*zip.File
	for _, f := range zr.File {
		if f.FileInfo().IsDir() {
			continue
		}
		if f.Method != zip.Store {
			out.StoreOnly = false
		}
		norm := strings.ToLower(strings.TrimPrefix(filepath.ToSlash(f.Name), "./"))
		if norm == "desc.txt" {
			rc, oErr := f.Open()
			if oErr == nil {
				descBytes, _ = io.ReadAll(io.LimitReader(rc, 64<<10))
				_ = rc.Close()
			}
			continue
		}
		if strings.HasSuffix(norm, ".png") || strings.HasSuffix(norm, ".jpg") || strings.HasSuffix(norm, ".jpeg") {
			frameFiles = append(frameFiles, f)
		}
	}
	if len(descBytes) == 0 {
		return out, apperr.New(apperr.CodeCorruptedInput, "开机动画 ZIP 缺少必需的 desc.txt 描述文件。", "")
	}
	out.RawDesc = strings.TrimSpace(string(descBytes))
	if err := parseBootAnimDesc(out.RawDesc, &out); err != nil {
		return out, err
	}
	out.FrameCount = len(frameFiles)
	if out.FrameCount == 0 {
		return out, apperr.New(apperr.CodeCorruptedInput, "开机动画 ZIP 中未发现任何 PNG/JPG 帧图片。", "")
	}

	sort.Slice(frameFiles, func(i, j int) bool { return frameFiles[i].Name < frameFiles[j].Name })
	// Sample evenly across animation frames (up to 4 thumbnails).
	step := max(1, len(frameFiles)/maxBootAnimFrames)
	for i := 0; i < len(frameFiles) && len(out.Thumbnails) < maxBootAnimFrames; i += step {
		ff := frameFiles[i]
		if ff.UncompressedSize64 > maxPreviewImageBytes {
			continue
		}
		rc, oErr := ff.Open()
		if oErr != nil {
			continue
		}
		data, rErr := io.ReadAll(io.LimitReader(rc, maxPreviewImageBytes+1))
		_ = rc.Close()
		if rErr != nil || len(data) > maxPreviewImageBytes {
			continue
		}
		if url, _, _, _, tErr := MakeThumbnailDataURL(data, maxThumbDimension); tErr == nil {
			out.Thumbnails = append(out.Thumbnails, url)
		}
	}
	return out, nil
}

func parseBootAnimDesc(raw string, out *BootAnimDesc) error {
	sc := bufio.NewScanner(strings.NewReader(raw))
	gotHeader := false
	for sc.Scan() {
		line := strings.TrimSpace(strings.TrimPrefix(sc.Text(), "\uFEFF"))
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		fields := strings.Fields(line)
		if !gotHeader {
			if len(fields) < 3 {
				return apperr.New(apperr.CodeCorruptedInput, "开机动画 desc.txt 首行格式无效（应为：宽 高 帧率）。", line)
			}
			w, e1 := strconv.Atoi(fields[0])
			h, e2 := strconv.Atoi(fields[1])
			fps, e3 := strconv.Atoi(fields[2])
			if e1 != nil || e2 != nil || e3 != nil || w <= 0 || h <= 0 || fps <= 0 {
				return apperr.New(apperr.CodeCorruptedInput, "开机动画 desc.txt 分辨率或帧率无效。", line)
			}
			out.Width, out.Height, out.FPS = w, h, fps
			gotHeader = true
			continue
		}
		if len(fields) >= 4 && (fields[0] == "p" || fields[0] == "c" || fields[0] == "f") {
			out.PartCount++
		}
	}
	if !gotHeader {
		return apperr.New(apperr.CodeCorruptedInput, "开机动画 desc.txt 内容为空。", "")
	}
	return nil
}

// DetectFontFormat checks the 4-byte magic signature of a font binary.
func DetectFontFormat(hdr []byte) string {
	if len(hdr) < 4 {
		return "unknown"
	}
	if bytes.Equal(hdr[:4], []byte{0x00, 0x01, 0x00, 0x00}) || string(hdr[:4]) == "true" {
		return "TTF"
	}
	if string(hdr[:4]) == "OTTO" {
		return "OTF"
	}
	if string(hdr[:4]) == "ttcf" {
		return "TTC"
	}
	return "unknown"
}

// ScanWorkTreeResources scans an unpacked partition directory strictly without following symlinks,
// returning boot animations (with thumbnails), wallpapers/images (with thumbnails), fonts, and Odex artifacts.
func ScanWorkTreeResources(workTree string) (*WorkTreeResourceScan, error) {
	cleanDir := filepath.Clean(workTree)
	st, err := os.Stat(cleanDir)
	if err != nil || !st.IsDir() {
		return nil, apperr.Wrap(apperr.CodeFileNotFound, "无法访问已解包分区工作树目录。", cleanDir, err)
	}

	res := &WorkTreeResourceScan{
		WorkTree:       cleanDir,
		BootAnimations: []BootAnimEntry{},
		Images:         []ImageResource{},
		Fonts:          []FontResource{},
		OdexArtifacts:  []OdexEntry{},
	}

	err = filepath.WalkDir(cleanDir, func(fullPath string, d fs.DirEntry, wErr error) error {
		if wErr != nil {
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
		rel, rErr := filepath.Rel(cleanDir, fullPath)
		if rErr != nil {
			return nil
		}
		relSlash := filepath.ToSlash(rel)
		lowRel := strings.ToLower(relSlash)
		lowBase := strings.ToLower(d.Name())
		ext := strings.ToLower(filepath.Ext(lowBase))

		info, iErr := d.Info()
		if iErr != nil {
			return nil
		}
		size := info.Size()

		// 1. Boot animations (*bootanimation*.zip)
		if ext == ".zip" && (strings.Contains(lowBase, "bootanimation") || strings.Contains(lowBase, "shutdownanimation")) && size <= maxBootAnimInspectSize {
			f, oErr := os.Open(fullPath)
			if oErr == nil {
				desc, dErr := InspectBootAnimZipBytes(f, size)
				_ = f.Close()
				if dErr == nil {
					h, _ := fileSHA256(fullPath)
					res.BootAnimations = append(res.BootAnimations, BootAnimEntry{
						RelativePath: relSlash,
						SizeBytes:    size,
						SHA256:       h,
						Desc:         desc,
					})
				}
			}
			return nil
		}

		// 2. Fonts (.ttf / .otf / .ttc)
		if ext == ".ttf" || ext == ".otf" || ext == ".ttc" {
			f, oErr := os.Open(fullPath)
			if oErr == nil {
				var hdr [4]byte
				_, _ = io.ReadFull(f, hdr[:])
				_ = f.Close()
				h, _ := fileSHA256(fullPath)
				res.Fonts = append(res.Fonts, FontResource{
					RelativePath: relSlash,
					SizeBytes:    size,
					Format:       DetectFontFormat(hdr[:]),
					SHA256:       h,
				})
			}
			return nil
		}

		// 3. Previewable wallpaper / image assets (.png / .jpg / .jpeg)
		if (ext == ".png" || ext == ".jpg" || ext == ".jpeg") && size > 0 && size <= maxPreviewImageBytes {
			res.TotalImages++
			if len(res.Images) < maxImagePreviews {
				if raw, rErr := os.ReadFile(fullPath); rErr == nil {
					if url, w, h, fmtName, tErr := MakeThumbnailDataURL(raw, maxThumbDimension); tErr == nil {
						res.Images = append(res.Images, ImageResource{
							RelativePath: relSlash,
							SizeBytes:    size,
							Width:        w,
							Height:       h,
							Format:       fmtName,
							ThumbnailURL: url,
						})
					}
				}
			} else {
				res.TruncatedImgs = true
			}
			return nil
		}

		// 4. ART / Dalvik Odex / VDex / Art / Oat artifacts
		if ext == ".odex" || ext == ".vdex" || ext == ".art" || ext == ".oat" {
			// Skip unrelated files outside typical Android app/framework trees only if empty; inspect paired APK/JAR.
			_ = lowRel
			entry := inspectOdexArtifact(cleanDir, relSlash, strings.TrimPrefix(ext, "."), size)
			res.OdexArtifacts = append(res.OdexArtifacts, entry)
		}
		return nil
	})
	if err != nil {
		return nil, apperr.Wrap(apperr.CodeCorruptedInput, "扫描分区资源失败。", cleanDir, err)
	}

	sort.Slice(res.BootAnimations, func(i, j int) bool { return res.BootAnimations[i].RelativePath < res.BootAnimations[j].RelativePath })
	sort.Slice(res.Fonts, func(i, j int) bool { return res.Fonts[i].RelativePath < res.Fonts[j].RelativePath })
	sort.Slice(res.OdexArtifacts, func(i, j int) bool { return res.OdexArtifacts[i].RelativePath < res.OdexArtifacts[j].RelativePath })
	return res, nil
}

func fileSHA256(path string) (string, error) {
	f, err := os.Open(filepath.Clean(path))
	if err != nil {
		return "", err
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

func zipContainsClassesDex(archivePath string) bool {
	zr, err := zip.OpenReader(archivePath)
	if err != nil {
		return false
	}
	defer zr.Close()
	for _, f := range zr.File {
		if f.Name == "classes.dex" {
			return true
		}
	}
	return false
}

// inspectOdexArtifact locates the paired .apk or .jar for an .odex/.vdex/.art/.oat file and checks
// whether the paired archive already contains an embedded `classes.dex`.
func inspectOdexArtifact(workTree, relSlash, kind string, size int64) OdexEntry {
	entry := OdexEntry{
		RelativePath: relSlash,
		Kind:         kind,
		SizeBytes:    size,
	}
	stem := strings.TrimSuffix(filepath.Base(relSlash), filepath.Ext(relSlash))
	// Typical Android layout:
	//   priv-app/Foo/oat/arm64/Foo.odex -> priv-app/Foo/Foo.apk
	//   framework/oat/arm64/services.odex -> framework/services.jar
	//   framework/arm64/boot-framework.oat -> framework/framework.jar
	dir := filepath.Dir(filepath.FromSlash(relSlash))
	parent1 := filepath.Dir(dir)
	parent2 := filepath.Dir(parent1)
	searchDirs := []string{dir, parent1, parent2}
	for _, sd := range searchDirs {
		if sd == "." || sd == "" {
			continue
		}
		for _, ext := range []string{".apk", ".jar"} {
			candRel := filepath.ToSlash(filepath.Join(sd, stem+ext))
			candFull := filepath.Join(workTree, filepath.FromSlash(candRel))
			if st, err := os.Lstat(candFull); err == nil && st.Mode().IsRegular() {
				entry.PairedPackage = candRel
				entry.HasEmbeddedDex = zipContainsClassesDex(candFull)
				if entry.HasEmbeddedDex {
					entry.SafeToStrip = true
					entry.Reason = fmt.Sprintf("配对包 %s 已内嵌 classes.dex，可安全清理冗余 .%s", filepath.Base(candRel), kind)
				} else {
					entry.SafeToStrip = false
					entry.Reason = fmt.Sprintf("配对包 %s 不含 classes.dex（需先用 baksmali/smali 或 vdexExtractor 离线反编译，禁止直接删除）", filepath.Base(candRel))
				}
				return entry
			}
		}
	}
	entry.SafeToStrip = false
	entry.Reason = "未定位到配对的 .apk/.jar，已阻止直接删除以防系统无法启动"
	return entry
}
