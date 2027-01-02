package samsung

import (
	"archive/tar"
	"bufio"
	"bytes"
	"context"
	"crypto/md5"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"

	"omniforge/internal/core/apperr"
	"omniforge/internal/core/safepath"
)

var (
	// Overridable in unit tests to verify streaming limit enforcement without allocating 64 GiB.
	odinMaxMemberBytes int64 = 64 * 1024 * 1024 * 1024
	odinMaxTotalBytes  int64 = 128 * 1024 * 1024 * 1024
	odinMaxTarEntries        = 100_000
)

func isSparseTarHeader(hdr *tar.Header) bool {
	if hdr == nil {
		return false
	}
	if hdr.Typeflag == tar.TypeGNUSparse || hdr.Typeflag == 'S' {
		return true
	}
	for k := range hdr.PAXRecords {
		if strings.HasPrefix(k, "GNU.sparse.") {
			return true
		}
	}
	return false
}

type odinLimitWriter struct {
	w          io.Writer
	memberRem  int64
	totalRem   *int64
	memberName string
}

func (lw *odinLimitWriter) Write(p []byte) (int, error) {
	if int64(len(p)) > lw.memberRem {
		return 0, apperr.New(apperr.CodeCorruptedInput, "三星归档成员解压/提取输出超过单文件安全上限，已立即中止。", lw.memberName)
	}
	if lw.totalRem != nil && int64(len(p)) > *lw.totalRem {
		return 0, apperr.New(apperr.CodeCorruptedInput, "三星归档累计提取输出超过安全上限，已立即中止。", lw.memberName)
	}
	n, err := lw.w.Write(p)
	lw.memberRem -= int64(n)
	if lw.totalRem != nil {
		*lw.totalRem -= int64(n)
	}
	return n, err
}

const odinManifestFileName = "odin-manifest.json"

var odinMD5TrailerRe = regexp.MustCompile(`^([0-9a-fA-F]{32})[ \t]+\*?(.+?)\r?\n?$`)

// OdinMemberInfo summarizes one member inside a Samsung Odin .tar or .tar.md5 package.
type OdinMemberInfo struct {
	Name            string         `json:"name"`
	SizeBytes       int64          `json:"sizeBytes"`
	IsLZ4           bool           `json:"isLz4"`
	LZ4Header       *LZ4HeaderInfo `json:"lz4Header,omitempty"`
	SHA256          string         `json:"sha256"`
	ExtractedPath   string         `json:"extractedPath,omitempty"`
	ExtractedBytes  int64          `json:"extractedBytes,omitempty"`
	ExtractedSHA256 string         `json:"extractedSha256,omitempty"`
	Decompressed    bool           `json:"decompressed,omitempty"`
}

// OdinInspection is the complete read-only inspection result for a Samsung .tar / .tar.md5 file.
type OdinInspection struct {
	SourcePath      string                      `json:"sourcePath"`
	FileBytes       int64                       `json:"fileBytes"`
	TarBytes        int64                       `json:"tarBytes"`
	FileSHA256      string                      `json:"fileSha256"`
	HasMD5Trailer   bool                        `json:"hasMd5Trailer"`
	DeclaredMD5     string                      `json:"declaredMd5,omitempty"`
	DeclaredTarName string                      `json:"declaredTarName,omitempty"`
	ActualTarMD5    string                      `json:"actualTarMd5"`
	MD5Matched      bool                        `json:"md5Matched"`
	SamsungVersion  SamsungVersionInfo          `json:"samsungVersion"`
	Members         []OdinMemberInfo            `json:"members"`
	InspectedAt     string                      `json:"inspectedAt"`
}

// OdinUnpackResult describes an unpacked Odin workspace directory.
type OdinUnpackResult struct {
	Inspection   OdinInspection `json:"inspection"`
	OutputDir    string         `json:"outputDir"`
	ImagesDir    string         `json:"imagesDir"`
	ManifestPath string         `json:"manifestPath"`
	Members      []OdinMemberInfo `json:"members"`
}

// OdinRepackResult describes a repacked and readback-verified Samsung .tar.md5 archive.
type OdinRepackResult struct {
	OutputPath     string         `json:"outputPath"`
	OutputBytes    int64          `json:"outputBytes"`
	OutputSHA256   string         `json:"outputSha256"`
	TarMD5         string         `json:"tarMd5"`
	TrailerLine    string         `json:"trailerLine"`
	MembersWritten int            `json:"membersWritten"`
	LZ4Recompressed int           `json:"lz4Recompressed"`
	Readback       OdinInspection `json:"readback"`
}

// InspectArchive performs a strictly read-only, streaming inspection of a Samsung .tar or .tar.md5 file,
// verifying the Odin MD5 trailer, computing SHA-256 hashes, and inspecting embedded LZ4 Frame headers.
func InspectArchive(ctx context.Context, sourcePath string) (OdinInspection, error) {
	abs, err := filepath.Abs(filepath.Clean(sourcePath))
	if err != nil {
		return OdinInspection{}, apperr.Wrap(apperr.CodeInvalidPath, "无法解析三星固件包路径。", sourcePath, err)
	}
	f, err := os.Open(abs)
	if err != nil {
		return OdinInspection{}, apperr.Wrap(apperr.CodeFileNotFound, "无法打开三星固件包。", abs, err)
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil {
		return OdinInspection{}, err
	}
	if !st.Mode().IsRegular() {
		return OdinInspection{}, apperr.New(apperr.CodeInvalidPath, "三星固件包必须是普通文件。", abs)
	}
	fileSize := st.Size()

	hasTrailer, tarSize, declaredMD5, declaredName, err := detectOdinMD5Trailer(f, fileSize)
	if err != nil {
		return OdinInspection{}, err
	}

	tarMD5 := md5.New()
	fileSHA := sha256.New()
	tarSection := io.NewSectionReader(f, 0, tarSize)
	tr := tar.NewReader(io.TeeReader(tarSection, io.MultiWriter(tarMD5, fileSHA)))

	members := make([]OdinMemberInfo, 0)
	entryCount := 0
	for {
		select {
		case <-ctx.Done():
			return OdinInspection{}, apperr.Wrap(apperr.CodeTaskCancelled, "三星固件包检查已取消。", abs, ctx.Err())
		default:
		}
		hdr, err := tr.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return OdinInspection{}, apperr.Wrap(apperr.CodeCorruptedInput, "无法解析三星 tar 归档成员。", abs, err)
		}
		entryCount++
		if entryCount > odinMaxTarEntries {
			return OdinInspection{}, apperr.New(apperr.CodeCorruptedInput, "三星 tar 归档条目数超过安全上限（100000）。", abs)
		}
		if isSparseTarHeader(hdr) {
			return OdinInspection{}, apperr.New(apperr.CodeUnsupportedFormat, "不支持 GNU/PAX sparse 格式的三星 tar 成员，已拦截潜在膨胀攻击。", hdr.Name)
		}
		// Accept both standard tar.TypeReg ('0') and legacy NUL ('\x00', formerly tar.TypeRegA).
		if hdr.Typeflag != tar.TypeReg && hdr.Typeflag != 0 {
			continue
		}

		// Peek first 32 bytes to detect standard LZ4 Frame header without buffering the full member.
		var headBuf [32]byte
		headLen, peekErr := io.ReadFull(tr, headBuf[:])
		if peekErr != nil && !errors.Is(peekErr, io.EOF) && !errors.Is(peekErr, io.ErrUnexpectedEOF) {
			return OdinInspection{}, apperr.Wrap(apperr.CodeCorruptedInput, "读取三星归档成员头部失败。", hdr.Name, peekErr)
		}
		head := headBuf[:headLen]

		memberSHA := sha256.New()
		_, _ = memberSHA.Write(head)
		if _, err := io.Copy(memberSHA, tr); err != nil {
			return OdinInspection{}, apperr.Wrap(apperr.CodeCorruptedInput, "流式读取三星归档成员失败。", hdr.Name, err)
		}

		m := OdinMemberInfo{
			Name:      hdr.Name,
			SizeBytes: hdr.Size,
			SHA256:    hex.EncodeToString(memberSHA.Sum(nil)),
		}
		if len(head) >= 4 && binary.LittleEndian.Uint32(head[:4]) == lz4FrameMagic {
			m.IsLZ4 = true
			if lzInfo, lErr := InspectLZ4Header(bytes.NewReader(head)); lErr == nil {
				m.LZ4Header = &lzInfo
			}
		} else if strings.HasSuffix(strings.ToLower(hdr.Name), ".lz4") {
			m.IsLZ4 = true
		}
		members = append(members, m)
	}

	// Drain any remaining zero-padding bytes at the end of the tar section so tarMD5 covers exact [0, tarSize).
	if _, err := io.Copy(io.MultiWriter(tarMD5, fileSHA), tarSection); err != nil {
		return OdinInspection{}, apperr.Wrap(apperr.CodeCorruptedInput, "读取三星 tar 尾部填充失败。", abs, err)
	}
	// Hash trailing Odin MD5 line into fileSHA so FileSHA256 matches the complete file on disk.
	if fileSize > tarSize {
		trailerSection := io.NewSectionReader(f, tarSize, fileSize-tarSize)
		if _, err := io.Copy(fileSHA, trailerSection); err != nil {
			return OdinInspection{}, err
		}
	}

	actualMD5 := hex.EncodeToString(tarMD5.Sum(nil))
	verInfo, _ := ParseSamsungBinaryVersion(filepath.Base(abs))

	return OdinInspection{
		SourcePath:      abs,
		FileBytes:       fileSize,
		TarBytes:        tarSize,
		FileSHA256:      hex.EncodeToString(fileSHA.Sum(nil)),
		HasMD5Trailer:   hasTrailer,
		DeclaredMD5:     strings.ToLower(declaredMD5),
		DeclaredTarName: declaredName,
		ActualTarMD5:    actualMD5,
		MD5Matched:      !hasTrailer || strings.EqualFold(actualMD5, declaredMD5),
		SamsungVersion:  verInfo,
		Members:         members,
		InspectedAt:     time.Now().Format(time.RFC3339),
	}, nil
}

// UnpackArchive verifies the Odin MD5 trailer (if present) and extracts all regular members
// into outputDir/images/, optionally streaming-decompressing .lz4 members to raw images.
func UnpackArchive(
	ctx context.Context,
	sourcePath string,
	outputDir string,
	decompressLZ4 bool,
	onProgress func(pct float64, msg string),
) (OdinUnpackResult, error) {
	if onProgress != nil {
		onProgress(5, "正在校验三星 Odin MD5 尾行与成员清单")
	}
	insp, err := InspectArchive(ctx, sourcePath)
	if err != nil {
		return OdinUnpackResult{}, err
	}
	if insp.HasMD5Trailer && !insp.MD5Matched {
		return OdinUnpackResult{}, apperr.New(
			apperr.CodeCorruptedInput,
			fmt.Sprintf("三星 tar.md5 校验和不匹配（声明 %s，实算 %s），已拒绝解包。", insp.DeclaredMD5, insp.ActualTarMD5),
			insp.SourcePath,
		)
	}

	absOut, err := filepath.Abs(filepath.Clean(outputDir))
	if err != nil {
		return OdinUnpackResult{}, apperr.Wrap(apperr.CodeInvalidPath, "无法解析输出目录。", outputDir, err)
	}
	imagesDir := filepath.Join(absOut, "images")
	if err := os.MkdirAll(imagesDir, 0755); err != nil {
		return OdinUnpackResult{}, apperr.Wrap(apperr.CodeStateSaveFailed, "无法创建解包输出目录。", imagesDir, err)
	}

	f, err := os.Open(insp.SourcePath)
	if err != nil {
		return OdinUnpackResult{}, apperr.Wrap(apperr.CodeFileNotFound, "无法重新打开三星固件包。", insp.SourcePath, err)
	}
	defer f.Close()

	tr := tar.NewReader(io.NewSectionReader(f, 0, insp.TarBytes))
	memberByName := make(map[string]OdinMemberInfo, len(insp.Members))
	for _, m := range insp.Members {
		memberByName[m.Name] = m
	}

	extracted := make([]OdinMemberInfo, 0, len(insp.Members))
	seenRel := make(map[string]bool)
	total := max(len(insp.Members), 1)
	idx := 0
	entryCount := 0
	totalRem := odinMaxTotalBytes

	for {
		select {
		case <-ctx.Done():
			return OdinUnpackResult{}, apperr.Wrap(apperr.CodeTaskCancelled, "三星固件包解包已取消。", insp.SourcePath, ctx.Err())
		default:
		}
		hdr, err := tr.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return OdinUnpackResult{}, apperr.Wrap(apperr.CodeCorruptedInput, "解包三星 tar 成员失败。", insp.SourcePath, err)
		}
		entryCount++
		if entryCount > odinMaxTarEntries {
			return OdinUnpackResult{}, apperr.New(apperr.CodeCorruptedInput, "三星 tar 归档条目数超过安全上限（100000）。", insp.SourcePath)
		}
		if isSparseTarHeader(hdr) {
			return OdinUnpackResult{}, apperr.New(apperr.CodeUnsupportedFormat, "不支持 GNU/PAX sparse 格式的三星 tar 成员，已拦截潜在膨胀攻击。", hdr.Name)
		}
		// Accept both standard tar.TypeReg ('0') and legacy NUL ('\x00', formerly tar.TypeRegA).
		if hdr.Typeflag != tar.TypeReg && hdr.Typeflag != 0 {
			continue
		}

		safeRel, err := sanitizeTarMemberName(hdr.Name)
		if err != nil {
			return OdinUnpackResult{}, err
		}
		meta := memberByName[hdr.Name]
		shouldDecomp := decompressLZ4 && meta.IsLZ4 && strings.HasSuffix(strings.ToLower(safeRel), ".lz4")
		outRel := safeRel
		if shouldDecomp {
			outRel = safeRel[:len(safeRel)-4]
		}
		lowerKey := strings.ToLower(outRel)
		if seenRel[lowerKey] {
			return OdinUnpackResult{}, apperr.New(apperr.CodeCorruptedInput, "三星归档存在 Windows 大小写冲突的同名成员。", outRel)
		}
		seenRel[lowerKey] = true

		if onProgress != nil {
			pct := 15 + float64(idx*75)/float64(total)
			onProgress(pct, fmt.Sprintf("正在提取 (%d/%d)：%s", idx+1, total, outRel))
		}
		idx++

		destPath := filepath.Join(imagesDir, filepath.FromSlash(outRel))
		outFile, err := safepath.OpenWriteFileInRoot(imagesDir, destPath, 0o644)
		if err != nil {
			return OdinUnpackResult{}, apperr.Wrap(apperr.CodeStateSaveFailed, "无法安全创建解包成员文件。", destPath, err)
		}

		outSHA := sha256.New()
		limW := &odinLimitWriter{
			w:          io.MultiWriter(outFile, outSHA),
			memberRem:  odinMaxMemberBytes,
			totalRem:   &totalRem,
			memberName: hdr.Name,
		}
		var outBytes int64
		if shouldDecomp {
			n, lzHdr, dErr := DecompressLZ4Frame(limW, tr)
			closeErr := outFile.Close()
			if dErr != nil {
				_ = os.Remove(destPath)
				return OdinUnpackResult{}, dErr
			}
			if closeErr != nil {
				_ = os.Remove(destPath)
				return OdinUnpackResult{}, apperr.Wrap(apperr.CodeStateSaveFailed, "写入解压成员文件失败。", destPath, closeErr)
			}
			outBytes = n
			meta.LZ4Header = &lzHdr
			meta.Decompressed = true
		} else {
			n, cErr := io.Copy(limW, tr)
			closeErr := outFile.Close()
			if cErr != nil || closeErr != nil {
				_ = os.Remove(destPath)
				if cErr != nil {
					if _, ok := cErr.(*apperr.Error); ok {
						return OdinUnpackResult{}, cErr
					}
					return OdinUnpackResult{}, apperr.Wrap(apperr.CodeCorruptedInput, "提取成员文件失败。", hdr.Name, cErr)
				}
				return OdinUnpackResult{}, closeErr
			}
			outBytes = n
		}

		meta.ExtractedPath = destPath
		meta.ExtractedBytes = outBytes
		meta.ExtractedSHA256 = hex.EncodeToString(outSHA.Sum(nil))
		extracted = append(extracted, meta)
	}

	manifestPath := filepath.Join(absOut, odinManifestFileName)
	result := OdinUnpackResult{
		Inspection:   insp,
		OutputDir:    absOut,
		ImagesDir:    imagesDir,
		ManifestPath: manifestPath,
		Members:      extracted,
	}
	rawManifest, err := json.MarshalIndent(result, "", "  ")
	if err != nil {
		return OdinUnpackResult{}, err
	}
	if err := safepath.WriteFileInRoot(absOut, manifestPath, rawManifest, 0o644); err != nil {
		return OdinUnpackResult{}, apperr.Wrap(apperr.CodeStateSaveFailed, "无法安全写入三星解包清单。", manifestPath, err)
	}
	if onProgress != nil {
		onProgress(100, fmt.Sprintf("三星固件包解包完成，共提取 %d 个成员", len(extracted)))
	}
	return result, nil
}

// RepackFromUnpackedDir repacks an unpacked Odin directory (containing odin-manifest.json or raw files)
// back into a valid Samsung Odin .tar.md5 archive:
//   - Recompresses any member originally marked .lz4 using pure-Go `lz4 -B6 --content-size`
//   - Appends the exact Odin MD5 trailer (`<md5>  <name>.tar\n`)
//   - Performs automatic readback verification via InspectArchive before returning.
func RepackFromUnpackedDir(
	ctx context.Context,
	unpackedDir string,
	outputDir string,
	outputBaseName string,
	onProgress func(pct float64, msg string),
) (OdinRepackResult, error) {
	absIn, err := filepath.Abs(filepath.Clean(unpackedDir))
	if err != nil {
		return OdinRepackResult{}, apperr.Wrap(apperr.CodeInvalidPath, "无法解析三星解包目录。", unpackedDir, err)
	}
	absOut, err := filepath.Abs(filepath.Clean(outputDir))
	if err != nil {
		return OdinRepackResult{}, apperr.Wrap(apperr.CodeInvalidPath, "无法解析回打包输出目录。", outputDir, err)
	}
	if err := os.MkdirAll(absOut, 0755); err != nil {
		return OdinRepackResult{}, apperr.Wrap(apperr.CodeStateSaveFailed, "无法创建回打包输出目录。", absOut, err)
	}

	type packSpec struct {
		tarName     string
		sourcePath  string
		compressLZ4 bool
	}

	var specs []packSpec
	manifestPath := filepath.Join(absIn, odinManifestFileName)
	var defaultName string

	if raw, err := os.ReadFile(manifestPath); err == nil {
		var unpacked OdinUnpackResult
		if err := json.Unmarshal(raw, &unpacked); err != nil {
			return OdinRepackResult{}, apperr.Wrap(apperr.CodeCorruptedInput, "odin-manifest.json 解析失败。", manifestPath, err)
		}
		if unpacked.Inspection.DeclaredTarName != "" {
			defaultName = unpacked.Inspection.DeclaredTarName
		} else if unpacked.Inspection.SourcePath != "" {
			defaultName = strings.TrimSuffix(filepath.Base(unpacked.Inspection.SourcePath), ".md5")
		}
		for _, m := range unpacked.Members {
			safeRel, sErr := sanitizeTarMemberName(m.Name)
			if sErr != nil {
				return OdinRepackResult{}, sErr
			}
			src := strings.TrimSpace(m.ExtractedPath)
			if src == "" {
				imgRel := safeRel
				if m.Decompressed && strings.HasSuffix(strings.ToLower(imgRel), ".lz4") {
					imgRel = imgRel[:len(imgRel)-4]
				}
				src = filepath.Join(absIn, "images", filepath.FromSlash(imgRel))
			}
			if err := safepath.EnsureSafeTarget(absIn, src); err != nil {
				return OdinRepackResult{}, apperr.Wrap(apperr.CodeInvalidPath, "三星清单中的成员源路径越出解包目录或为符号链接，已拒绝打包。", src, err)
			}
			specs = append(specs, packSpec{
				tarName:     safeRel,
				sourcePath:  src,
				compressLZ4: m.Decompressed && strings.HasSuffix(strings.ToLower(safeRel), ".lz4"),
			})
		}
	} else {
		// Fallback: pack all regular files directly under unpackedDir.
		entries, rErr := os.ReadDir(absIn)
		if rErr != nil {
			return OdinRepackResult{}, apperr.Wrap(apperr.CodeInvalidPath, "无法读取待打包目录。", absIn, rErr)
		}
		for _, de := range entries {
			if !de.Type().IsRegular() || strings.EqualFold(de.Name(), odinManifestFileName) {
				continue
			}
			specs = append(specs, packSpec{
				tarName:    de.Name(),
				sourcePath: filepath.Join(absIn, de.Name()),
			})
		}
		slices.SortFunc(specs, func(a, b packSpec) int { return strings.Compare(a.tarName, b.tarName) })
	}

	if len(specs) == 0 {
		return OdinRepackResult{}, apperr.New(apperr.CodeInvalidPath, "待回打包的三星目录内没有可打包的镜像文件。", absIn)
	}

	tarName := strings.TrimSpace(outputBaseName)
	if tarName == "" {
		tarName = defaultName
	}
	if tarName == "" {
		tarName = "OMNIFORGE_ODIN_REPACK.tar"
	}
	tarName, err = sanitizeOdinTarName(tarName)
	if err != nil {
		return OdinRepackResult{}, err
	}
	outPath := filepath.Join(absOut, tarName+".md5")
	relOut, relErr := filepath.Rel(absOut, outPath)
	if relErr != nil || !filepath.IsLocal(relOut) || relOut == "." || strings.ContainsAny(relOut, `/\`) {
		return OdinRepackResult{}, apperr.New(apperr.CodeInvalidPath, "三星回打包输出路径越界。", outPath)
	}

	outFile, err := os.CreateTemp(absOut, ".odin-repack-*.tmp")
	if err != nil {
		return OdinRepackResult{}, apperr.Wrap(apperr.CodeStateSaveFailed, "无法创建三星 tar.md5 临时输出文件。", absOut, err)
	}
	tmpPath := outFile.Name()
	committed := false
	defer func() {
		if !committed {
			_ = outFile.Close()
			_ = os.Remove(tmpPath)
		}
	}()

	bw := bufio.NewWriterSize(outFile, 256<<10)
	tarMD5 := md5.New()
	tw := tar.NewWriter(io.MultiWriter(bw, tarMD5))

	lz4Recompressed := 0
	for i, spec := range specs {
		select {
		case <-ctx.Done():
			return OdinRepackResult{}, apperr.Wrap(apperr.CodeTaskCancelled, "三星 tar.md5 回打包已取消。", outPath, ctx.Err())
		default:
		}
		if onProgress != nil {
			pct := 10 + float64(i*70)/float64(len(specs))
			onProgress(pct, fmt.Sprintf("正在打包 (%d/%d)：%s", i+1, len(specs), spec.tarName))
		}

		st, err := os.Stat(spec.sourcePath)
		if err != nil || !st.Mode().IsRegular() {
			return OdinRepackResult{}, apperr.Wrap(apperr.CodeFileNotFound, "缺少待打包的镜像文件。", spec.sourcePath, err)
		}

		payloadPath := spec.sourcePath
		payloadSize := st.Size()
		var tempLZ4 string

		if spec.compressLZ4 {
			if onProgress != nil {
				pct := 10 + float64(i*70)/float64(len(specs))
				onProgress(pct, fmt.Sprintf("正在以 lz4 -B6 --content-size 压缩：%s", spec.tarName))
			}
			tmpF, tErr := os.CreateTemp(absOut, ".odin-lz4-*.tmp")
			if tErr != nil {
				return OdinRepackResult{}, tErr
			}
			tempLZ4 = tmpF.Name()
			srcF, oErr := os.Open(spec.sourcePath)
			if oErr != nil {
				_ = tmpF.Close()
				_ = os.Remove(tempLZ4)
				return OdinRepackResult{}, oErr
			}
			compBytes, cErr := CompressLZ4FrameB6(tmpF, srcF, uint64(st.Size()))
			_ = srcF.Close()
			closeErr := tmpF.Close()
			if cErr != nil || closeErr != nil {
				_ = os.Remove(tempLZ4)
				if cErr != nil {
					return OdinRepackResult{}, cErr
				}
				return OdinRepackResult{}, closeErr
			}
			payloadPath = tempLZ4
			payloadSize = compBytes
			lz4Recompressed++
		}

		err = func() error {
			if tempLZ4 != "" {
				defer os.Remove(tempLZ4)
			}
			hdr := &tar.Header{
				Typeflag: tar.TypeReg,
				Name:     spec.tarName,
				Size:     payloadSize,
				Mode:     0644,
				ModTime:  time.Unix(1230768000, 0).UTC(),
				Format:   tar.FormatGNU,
			}
			if err := tw.WriteHeader(hdr); err != nil {
				return err
			}
			pf, err := os.Open(payloadPath)
			if err != nil {
				return err
			}
			defer pf.Close()
			_, err = io.Copy(tw, pf)
			return err
		}()
		if err != nil {
			return OdinRepackResult{}, apperr.Wrap(apperr.CodeImageRepackFailed, "写入三星 tar 成员失败。", spec.tarName, err)
		}
	}

	if err := tw.Close(); err != nil {
		return OdinRepackResult{}, apperr.Wrap(apperr.CodeImageRepackFailed, "结束三星 tar 归档失败。", outPath, err)
	}

	md5Hex := hex.EncodeToString(tarMD5.Sum(nil))
	trailerLine := fmt.Sprintf("%s  %s\n", md5Hex, tarName)
	if _, err := bw.WriteString(trailerLine); err != nil {
		return OdinRepackResult{}, apperr.Wrap(apperr.CodeImageRepackFailed, "写入 Odin MD5 尾行失败。", outPath, err)
	}
	if err := bw.Flush(); err != nil {
		return OdinRepackResult{}, err
	}
	if err := outFile.Sync(); err != nil {
		return OdinRepackResult{}, err
	}
	if err := outFile.Close(); err != nil {
		return OdinRepackResult{}, err
	}

	if onProgress != nil {
		onProgress(88, "正在对成品 tar.md5 执行完整回读与 MD5 校验")
	}
	readback, err := InspectArchive(ctx, tmpPath)
	if err != nil {
		return OdinRepackResult{}, apperr.Wrap(apperr.CodeVerifyUnpackFailed, "三星 tar.md5 成品回读校验失败。", outPath, err)
	}
	if !readback.HasMD5Trailer || !readback.MD5Matched || len(readback.Members) != len(specs) {
		return OdinRepackResult{}, apperr.New(apperr.CodeVerifyUnpackFailed, "三星 tar.md5 成品 MD5 尾行或成员数回读不一致。", outPath)
	}
	if err := os.Rename(tmpPath, outPath); err != nil {
		return OdinRepackResult{}, apperr.Wrap(apperr.CodeStateSaveFailed, "无法原子发布三星 tar.md5 成品文件。", outPath, err)
	}
	committed = true
	readback.SourcePath = outPath
	if onProgress != nil {
		onProgress(100, "三星 tar.md5 回打包与回读校验通过")
	}

	return OdinRepackResult{
		OutputPath:      outPath,
		OutputBytes:     readback.FileBytes,
		OutputSHA256:    readback.FileSHA256,
		TarMD5:          md5Hex,
		TrailerLine:     strings.TrimRight(trailerLine, "\r\n"),
		MembersWritten:  len(specs),
		LZ4Recompressed: lz4Recompressed,
		Readback:        readback,
	}, nil
}

func detectOdinMD5Trailer(f *os.File, fileSize int64) (hasTrailer bool, tarSize int64, md5Hex, tarName string, err error) {
	if fileSize < 36 {
		return false, fileSize, "", "", nil
	}
	tailLen := int64(512)
	if fileSize < tailLen {
		tailLen = fileSize
	}
	buf := make([]byte, tailLen)
	if _, err := f.ReadAt(buf, fileSize-tailLen); err != nil {
		return false, 0, "", "", apperr.Wrap(apperr.CodeCorruptedInput, "读取三星固件包尾部失败。", f.Name(), err)
	}

	// Strip trailing newline(s) to find the start of the final ASCII line.
	end := len(buf)
	for end > 0 && (buf[end-1] == '\n' || buf[end-1] == '\r') {
		end--
	}
	start := end
	for start > 0 && buf[start-1] != 0 && buf[start-1] != '\n' {
		start--
	}
	line := string(buf[start:])
	m := odinMD5TrailerRe.FindStringSubmatch(strings.TrimSpace(line))
	if m == nil {
		return false, fileSize, "", "", nil
	}
	declared := strings.TrimSpace(m[2])
	if _, sErr := sanitizeOdinTarName(declared); sErr != nil {
		return false, 0, "", "", apperr.Wrap(apperr.CodeInvalidPath, "三星 Odin MD5 尾行声明的文件名包含非法路径字符。", declared, sErr)
	}
	tarSize = fileSize - tailLen + int64(start)
	return true, tarSize, strings.ToLower(m[1]), declared, nil
}

func isWindowsReservedDeviceName(name string) bool {
	stem := name
	if dot := strings.IndexByte(stem, '.'); dot >= 0 {
		stem = stem[:dot]
	}
	switch strings.ToUpper(strings.TrimSpace(stem)) {
	case "CON", "PRN", "AUX", "NUL",
		"COM1", "COM2", "COM3", "COM4", "COM5", "COM6", "COM7", "COM8", "COM9",
		"LPT1", "LPT2", "LPT3", "LPT4", "LPT5", "LPT6", "LPT7", "LPT8", "LPT9":
		return true
	default:
		return false
	}
}

func sanitizeOdinTarName(raw string) (string, error) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return "", apperr.New(apperr.CodeInvalidPath, "三星回打包输出文件名不能为空。", raw)
	}
	for _, r := range s {
		if r < 0x20 || r == 0x7f {
			return "", apperr.New(apperr.CodeInvalidPath, "三星回打包输出文件名包含控制字符。", raw)
		}
	}
	if strings.ContainsAny(s, `/\:*?"<>|`) || strings.Contains(s, "..") {
		return "", apperr.New(apperr.CodeInvalidPath, "三星回打包输出文件名包含非法路径字符或目录穿越。", raw)
	}
	if strings.HasSuffix(strings.ToLower(s), ".md5") {
		s = s[:len(s)-4]
	}
	if s == "" || strings.HasSuffix(s, ".") || strings.HasSuffix(s, " ") {
		return "", apperr.New(apperr.CodeInvalidPath, "三星回打包输出文件名无效。", raw)
	}
	if !strings.HasSuffix(strings.ToLower(s), ".tar") {
		s += ".tar"
	}
	if s == ".tar" || !filepath.IsLocal(s) || filepath.Base(s) != s || isWindowsReservedDeviceName(s) {
		return "", apperr.New(apperr.CodeInvalidPath, "三星回打包输出文件名不是合法的本地文件名。", raw)
	}
	md5Name := s + ".md5"
	if !filepath.IsLocal(md5Name) || filepath.Base(md5Name) != md5Name {
		return "", apperr.New(apperr.CodeInvalidPath, "三星回打包输出文件名非法。", raw)
	}
	return s, nil
}

func sanitizeTarMemberName(raw string) (string, error) {
	s := strings.ReplaceAll(raw, "\\", "/")
	s = strings.TrimPrefix(s, "./")
	if strings.TrimSpace(s) == "" || strings.HasPrefix(s, "/") || strings.ContainsAny(s, "\x00\r\n<>\"|?*:") {
		return "", apperr.New(apperr.CodeInvalidPath, "三星归档成员路径包含非法字符。", raw)
	}
	for _, seg := range strings.Split(s, "/") {
		if seg == "" || seg == "." {
			continue
		}
		if seg == ".." {
			return "", apperr.New(apperr.CodeInvalidPath, "三星归档成员路径包含目录穿越（..）。", raw)
		}
		trimmed := strings.TrimRight(seg, " .")
		if trimmed == "" || trimmed != seg {
			return "", apperr.New(apperr.CodeInvalidPath, "三星归档成员名包含 Windows 非法末尾空格或句点，已拒绝解包。", raw)
		}
		base := trimmed
		if dot := strings.IndexByte(base, '.'); dot >= 0 {
			base = base[:dot]
		}
		switch strings.ToUpper(base) {
		case "CON", "PRN", "AUX", "NUL",
			"COM1", "COM2", "COM3", "COM4", "COM5", "COM6", "COM7", "COM8", "COM9",
			"LPT1", "LPT2", "LPT3", "LPT4", "LPT5", "LPT6", "LPT7", "LPT8", "LPT9":
			return "", apperr.New(apperr.CodeInvalidPath, "三星归档成员名命中 Windows 保留设备名，已拦截。", raw)
		}
	}
	cleaned := path.Clean(s)
	if cleaned == "." || cleaned == ".." || strings.HasPrefix(cleaned, "../") {
		return "", apperr.New(apperr.CodeInvalidPath, "三星归档成员相对路径无效。", raw)
	}
	return cleaned, nil
}
