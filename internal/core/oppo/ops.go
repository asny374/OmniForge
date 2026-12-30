package oppo

import (
	"bytes"
	"context"
	"crypto/md5"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"encoding/xml"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"omniforge/internal/core/apperr"
	"omniforge/internal/core/safepath"
)

const opsPageSize int64 = 0x200

type opsFooter struct {
	XMLLength int64
	XMLOffset int64
	ProjectID string
}

func parseOPSFooter(f *os.File, fileSize int64) (*opsFooter, error) {
	if fileSize < opsPageSize*2 {
		return nil, apperr.New(apperr.CodeUnsupportedFormat, "文件体积小于一加 OPS 最小尾部长度。", "")
	}
	trailer := make([]byte, opsPageSize)
	if _, err := f.ReadAt(trailer, fileSize-opsPageSize); err != nil {
		return nil, apperr.Wrap(apperr.CodeCorruptedInput, "读取 OPS 尾部头失败。", "", err)
	}
	// OPS trailer: magic 0x7CEF at offset 0x00 (uint32 LE) or 0x10 (aligned with bkerler/ops_crypto),
	// xml_length immediately following, project_id string in trailer[0x20:0x40].
	var xmlLen int64
	if binary.LittleEndian.Uint32(trailer[0x00:0x04]) == MagicOFPFooter {
		xmlLen = int64(binary.LittleEndian.Uint32(trailer[0x04:0x08]))
	} else if binary.LittleEndian.Uint32(trailer[0x10:0x14]) == MagicOFPFooter {
		xmlLen = int64(binary.LittleEndian.Uint32(trailer[0x14:0x18]))
	} else {
		return nil, apperr.New(apperr.CodeUnsupportedFormat, "未检测到有效的一加 OPS 尾部标识（0x7CEF）。", "")
	}
	if xmlLen <= 0 || xmlLen > 16<<20 {
		return nil, apperr.New(apperr.CodeCorruptedInput, "OPS XML 长度字段异常。", fmt.Sprintf("xmlLen=%d", xmlLen))
	}
	xmlRegion := alignUp(xmlLen, opsPageSize)
	xmlOff := fileSize - opsPageSize - xmlRegion
	if xmlOff < 0 {
		return nil, apperr.New(apperr.CodeCorruptedInput, "OPS XML 偏移越界。", "")
	}
	projID := strings.TrimSpace(string(bytes.TrimRight(trailer[0x20:0x40], "\x00")))
	return &opsFooter{
		XMLLength: xmlLen,
		XMLOffset: xmlOff,
		ProjectID: projID,
	}, nil
}

func decryptOPSXML(f *os.File, footer *opsFooter, opts KeyOptions) ([]byte, opsMBox, error) {
	encLen := alignUp(footer.XMLLength, 4)
	encBuf := make([]byte, encLen)
	if _, err := f.ReadAt(encBuf, footer.XMLOffset); err != nil {
		return nil, opsMBox{}, apperr.Wrap(apperr.CodeCorruptedInput, "读取 OPS 加密索引 XML 失败。", "", err)
	}
	boxes := builtinOPSMBoxes
	if opts.MBoxIndex > 0 {
		found := false
		for _, b := range builtinOPSMBoxes {
			if b.Index == opts.MBoxIndex {
				boxes = []opsMBox{b}
				found = true
				break
			}
		}
		if !found {
			return nil, opsMBox{}, apperr.New(apperr.CodeInvalidPath, fmt.Sprintf("不支持的 OPS MBOX 编号：%d（仅支持 1–6）。", opts.MBoxIndex), "")
		}
	}
	for _, b := range boxes {
		dec := DecryptOPSMBox(b, encBuf)
		if int64(len(dec)) > footer.XMLLength {
			dec = dec[:footer.XMLLength]
		}
		s := strings.TrimSpace(string(bytes.TrimRight(dec, "\x00")))
		if strings.HasPrefix(s, "<?xml") || strings.Contains(s, "<Ops") || strings.Contains(s, "<BasicInfo") {
			return []byte(s), b, nil
		}
	}
	return nil, opsMBox{}, apperr.New(apperr.CodeUnsupportedFormat, "无法使用 OPS MBOX 解密索引 XML（该文件可能不是 OPS 格式）。", "")
}

func parseOPSXML(ctx context.Context, xmlBytes []byte) (*ofpXMLDoc, error) {
	dec := xml.NewDecoder(bytes.NewReader(xmlBytes))
	doc := &ofpXMLDoc{}
	var sectionStack []string
	var tokenCount int
	for {
		tokenCount++
		if tokenCount&1023 == 0 {
			if err := ctx.Err(); err != nil {
				return nil, err
			}
		}
		tok, err := dec.Token()
		if err == io.EOF {
			break
		}
		if err != nil {
			return nil, apperr.Wrap(apperr.CodeCorruptedInput, "解析 OPS settings.xml 失败。", "", err)
		}
		switch t := tok.(type) {
		case xml.StartElement:
			name := t.Name.Local
			sectionStack = append(sectionStack, name)
			attrs := make(map[string]string, len(t.Attr))
			for _, a := range t.Attr {
				attrs[strings.ToLower(a.Name.Local)] = strings.TrimSpace(a.Value)
			}
			if strings.EqualFold(name, "BasicInfo") || strings.EqualFold(name, "Ops") {
				if v := firstNonEmpty(attrs["project"], attrs["projectid"], attrs["version"]); v != "" && doc.ProjectName == "" {
					doc.ProjectName = v
				}
			}
			fn := firstNonEmpty(attrs["filename"], attrs["path"])
			if fn == "" {
				continue
			}
			offStr := firstNonEmpty(attrs["fileoffsetinops"], attrs["fileoffsetinsrc"], attrs["offset"])
			if offStr == "" {
				continue
			}
			offVal, oErr := parseInt64Auto(offStr)
			if oErr != nil {
				continue
			}
			sizeStr := firstNonEmpty(attrs["sizeinbyteinops"], attrs["filesizeinbyte"], attrs["size"])
			fileSize, _ := parseInt64Auto(sizeStr)
			if fileSize <= 0 {
				continue
			}
			rel, pErr := safeRelativeEntryPath(fn)
			if pErr != nil {
				return nil, pErr
			}
			section := "OPS"
			if len(sectionStack) >= 2 {
				section = sectionStack[len(sectionStack)-2]
			}
			if len(doc.Entries) >= maxOPPOEntries {
				return nil, apperr.New(apperr.CodeCorruptedInput, fmt.Sprintf("OPS settings.xml 条目数超过安全上限（%d）。", maxOPPOEntries), "")
			}
			doc.Entries = append(doc.Entries, EntryInfo{
				Section:        section,
				Label:          attrs["label"],
				Filename:       filepath.Base(rel),
				RelativePath:   filepath.ToSlash(rel),
				Offset:         offVal,
				StoredSize:     alignUp(fileSize, opsPageSize),
				FileSize:       fileSize,
				ExpectedSHA256: strings.ToLower(attrs["sha256"]),
				ExpectedMD5:    strings.ToLower(attrs["md5"]),
			})
		case xml.EndElement:
			if len(sectionStack) > 0 {
				sectionStack = sectionStack[:len(sectionStack)-1]
			}
		}
	}
	if len(doc.Entries) == 0 {
		return nil, apperr.New(apperr.CodeCorruptedInput, "OPS XML 中未发现可提取条目。", "")
	}
	return doc, nil
}

// InspectOPS inspects a OnePlus OPS package strictly read-only.
func InspectOPS(ctx context.Context, path string, opts KeyOptions) (*InspectResult, error) {
	cleanPath := filepath.Clean(path)
	containerHash, fileSize, err := sha256File(ctx, cleanPath)
	if err != nil {
		return nil, err
	}
	f, err := os.Open(cleanPath)
	if err != nil {
		return nil, apperr.Wrap(apperr.CodeFileNotFound, "无法打开 OPS 文件。", cleanPath, err)
	}
	defer f.Close()

	footer, err := parseOPSFooter(f, fileSize)
	if err != nil {
		return nil, err
	}
	xmlBytes, box, err := decryptOPSXML(f, footer, opts)
	if err != nil {
		return nil, err
	}
	doc, err := parseOPSXML(ctx, xmlBytes)
	if err != nil {
		return nil, err
	}
	proj := doc.ProjectName
	if proj == "" {
		proj = footer.ProjectID
	}
	return &InspectResult{
		Format:          FormatOPS,
		InputPath:       cleanPath,
		FileSize:        fileSize,
		ContainerSHA256: containerHash,
		PageSize:        opsPageSize,
		KeyProfile:      box.Name,
		ProjectName:     proj,
		XMLLength:       int64(len(xmlBytes)),
		Entries:         doc.Entries,
	}, nil
}

// UnpackOPS extracts all entries from a OnePlus OPS package, verifies SHA-256/MD5, and writes `ops-manifest.json`.
func UnpackOPS(ctx context.Context, inputPath, outDir string, opts KeyOptions, progress ProgressFunc) (*UnpackManifest, error) {
	cleanIn := filepath.Clean(inputPath)
	cleanOut := filepath.Clean(outDir)
	if progress != nil {
		progress(5, "正在解密一加 OPS 索引配置")
	}
	containerHash, fileSize, err := sha256File(ctx, cleanIn)
	if err != nil {
		return nil, err
	}
	f, err := os.Open(cleanIn)
	if err != nil {
		return nil, apperr.Wrap(apperr.CodeFileNotFound, "无法打开 OPS 文件。", cleanIn, err)
	}
	defer f.Close()

	footer, err := parseOPSFooter(f, fileSize)
	if err != nil {
		return nil, err
	}
	xmlBytes, box, err := decryptOPSXML(f, footer, opts)
	if err != nil {
		return nil, err
	}
	doc, err := parseOPSXML(ctx, xmlBytes)
	if err != nil {
		return nil, err
	}
	if err := validateEntrySpans(ctx, doc.Entries, footer.XMLOffset, "OPS"); err != nil {
		return nil, err
	}

	imagesDir := filepath.Join(cleanOut, "images")
	if err := os.MkdirAll(imagesDir, 0o755); err != nil {
		return nil, apperr.Wrap(apperr.CodeImageUnpackFailed, "无法创建 OPS 输出目录。", imagesDir, err)
	}
	xmlPath := filepath.Join(cleanOut, "settings.xml")
	if err := safepath.WriteFileInRoot(cleanOut, xmlPath, xmlBytes, 0o644); err != nil {
		return nil, apperr.Wrap(apperr.CodeImageUnpackFailed, "无法保存解密后的 OPS settings.xml。", xmlPath, err)
	}

	seenRel := make(map[string]bool, len(doc.Entries))
	var totalBytes int64
	const maxExtractBytes int64 = 128 * 1024 * 1024 * 1024
	for i := range doc.Entries {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		e := &doc.Entries[i]
		if progress != nil {
			pct := 10 + 85*float64(i)/float64(max(1, len(doc.Entries)))
			progress(pct, fmt.Sprintf("正在提取一加 OPS (%d/%d): %s", i+1, len(doc.Entries), e.RelativePath))
		}
		lowRel := strings.ToLower(e.RelativePath)
		if seenRel[lowRel] {
			return nil, apperr.New(apperr.CodeCorruptedInput, fmt.Sprintf("OPS 成员存在大小写冲突的重复路径：%s", e.RelativePath), e.RelativePath)
		}
		seenRel[lowRel] = true
		if totalBytes > maxExtractBytes-e.FileSize {
			return nil, apperr.New(apperr.CodeCorruptedInput, "OPS 解压总大小超过安全上限（128 GiB）。", e.RelativePath)
		}
		totalBytes += e.FileSize
		dest := filepath.Join(imagesDir, filepath.FromSlash(e.RelativePath))
		shaHex, md5Hex, sErr := streamDecryptEntry(ctx, f, e.Offset, e.FileSize, 0, nil, nil, imagesDir, dest)
		if sErr != nil {
			return nil, sErr
		}
		e.ActualSHA256 = shaHex
		e.ActualMD5 = md5Hex
		e.ExtractedPath = dest
		if e.ExpectedSHA256 != "" && !strings.EqualFold(e.ExpectedSHA256, shaHex) {
			return nil, apperr.New(apperr.CodeCorruptedInput, fmt.Sprintf("OPS 成员 %s SHA-256 校验失败。", e.RelativePath), fmt.Sprintf("want=%s got=%s", e.ExpectedSHA256, shaHex))
		}
		if e.ExpectedMD5 != "" && !strings.EqualFold(e.ExpectedMD5, md5Hex) {
			return nil, apperr.New(apperr.CodeCorruptedInput, fmt.Sprintf("OPS 成员 %s MD5 校验失败。", e.RelativePath), fmt.Sprintf("want=%s got=%s", e.ExpectedMD5, md5Hex))
		}
	}

	proj := doc.ProjectName
	if proj == "" {
		proj = footer.ProjectID
	}
	manifestPath := filepath.Join(cleanOut, "ops-manifest.json")
	manifest := &UnpackManifest{
		SchemaVersion:   1,
		Format:          FormatOPS,
		SourcePath:      cleanIn,
		SourceName:      filepath.Base(cleanIn),
		SourceSHA256:    containerHash,
		PageSize:        opsPageSize,
		KeyProfile:      box.Name,
		MBoxIndex:       box.Index,
		ProjectName:     proj,
		XMLRelativePath: "settings.xml",
		ImagesDir:       imagesDir,
		ManifestPath:    manifestPath,
		Entries:         doc.Entries,
	}
	raw, _ := json.MarshalIndent(manifest, "", "  ")
	if err := safepath.WriteFileInRoot(cleanOut, manifestPath, raw, 0o600); err != nil {
		return nil, apperr.Wrap(apperr.CodeStateSaveFailed, "无法保存 OPS 解包清单。", manifestPath, err)
	}
	if progress != nil {
		progress(100, fmt.Sprintf("一加 OPS 解包完成（共 %d 项）", len(doc.Entries)))
	}
	return manifest, nil
}

func buildOPSXML(projectName string, entries []EntryInfo) []byte {
	var b strings.Builder
	b.WriteString(`<?xml version="1.0" encoding="utf-8"?>` + "\n")
	b.WriteString(fmt.Sprintf(`<Ops project="%s">`+"\n", xmlEscapeAttr(projectName)))
	b.WriteString(fmt.Sprintf(`  <BasicInfo Project="%s" />`+"\n", xmlEscapeAttr(projectName)))
	b.WriteString("  <Program>\n")
	for _, e := range entries {
		b.WriteString(fmt.Sprintf(
			`    <Img label="%s" filename="%s" FileOffsetInOps="%d" SizeInByteInOps="%d" Sha256="%s" Md5="%s" />`+"\n",
			xmlEscapeAttr(e.Label),
			xmlEscapeAttr(e.RelativePath),
			e.Offset,
			e.FileSize,
			e.ActualSHA256,
			e.ActualMD5,
		))
	}
	b.WriteString("  </Program>\n</Ops>\n")
	return []byte(b.String())
}

// WriteOPS constructs a verified OnePlus OPS container using the selected MBOX cipher.
func WriteOPS(ctx context.Context, projectName string, mboxIndex int, entries []EntryInfo, srcPaths []string, outPath string, progress ProgressFunc) (*RepackResult, error) {
	if len(entries) == 0 || len(entries) != len(srcPaths) {
		return nil, apperr.New(apperr.CodeInvalidPath, "回打包 OPS 缺少有效的条目清单。", "")
	}
	box := builtinOPSMBoxes[0]
	if mboxIndex > 0 {
		for _, b := range builtinOPSMBoxes {
			if b.Index == mboxIndex {
				box = b
				break
			}
		}
	}
	cleanOut := filepath.Clean(outPath)
	if err := os.MkdirAll(filepath.Dir(cleanOut), 0o755); err != nil {
		return nil, apperr.Wrap(apperr.CodeImageRepackFailed, "无法创建 OPS 输出目录。", cleanOut, err)
	}
	f, err := os.CreateTemp(filepath.Dir(cleanOut), ".ops-repack-*.tmp")
	if err != nil {
		return nil, apperr.Wrap(apperr.CodeImageRepackFailed, "无法创建临时 OPS 文件。", cleanOut, err)
	}
	tmpPath := f.Name()
	committed := false
	defer func() {
		_ = f.Close()
		if !committed {
			_ = os.Remove(tmpPath)
		}
	}()

	updated := make([]EntryInfo, len(entries))
	buf := make([]byte, streamBufSize)
	var cursor int64
	for i, e := range entries {
		if progress != nil {
			pct := 10 + 70*float64(i)/float64(len(entries))
			progress(pct, fmt.Sprintf("正在写入 OPS 成员 (%d/%d): %s", i+1, len(entries), e.RelativePath))
		}
		inFile, oErr := os.Open(filepath.Clean(srcPaths[i]))
		if oErr != nil {
			return nil, apperr.Wrap(apperr.CodeFileNotFound, "无法打开待回打包的 OPS 成员。", srcPaths[i], oErr)
		}
		hSHA := sha256.New()
		hMD5 := md5.New()
		mw := io.MultiWriter(f, hSHA, hMD5)
		var fSize int64
		for {
			if err := ctx.Err(); err != nil {
				_ = inFile.Close()
				return nil, err
			}
			n, rErr := inFile.Read(buf)
			if n > 0 {
				if _, wErr := mw.Write(buf[:n]); wErr != nil {
					_ = inFile.Close()
					return nil, apperr.Wrap(apperr.CodeImageRepackFailed, "写入 OPS 成员数据失败。", tmpPath, wErr)
				}
				fSize += int64(n)
			}
			if rErr == io.EOF {
				break
			}
			if rErr != nil {
				_ = inFile.Close()
				return nil, apperr.Wrap(apperr.CodeCorruptedInput, "读取 OPS 成员数据失败。", srcPaths[i], rErr)
			}
		}
		_ = inFile.Close()
		stored := alignUp(fSize, opsPageSize)
		if pad := stored - fSize; pad > 0 {
			if _, wErr := f.Write(make([]byte, pad)); wErr != nil {
				return nil, apperr.Wrap(apperr.CodeImageRepackFailed, "写入 OPS 对齐字节失败。", tmpPath, wErr)
			}
		}
		shaHex := hex.EncodeToString(hSHA.Sum(nil))
		md5Hex := hex.EncodeToString(hMD5.Sum(nil))
		e.Offset = cursor
		e.FileSize = fSize
		e.StoredSize = stored
		e.ActualSHA256 = shaHex
		e.ExpectedSHA256 = shaHex
		e.ActualMD5 = md5Hex
		e.ExpectedMD5 = md5Hex
		updated[i] = e
		cursor += stored
	}

	xmlPlain := buildOPSXML(projectName, updated)
	xmlEnc := EncryptOPSMBox(box, xmlPlain)
	xmlRegion := make([]byte, alignUp(int64(len(xmlEnc)), opsPageSize))
	copy(xmlRegion, xmlEnc)
	if _, err := f.Write(xmlRegion); err != nil {
		return nil, apperr.Wrap(apperr.CodeImageRepackFailed, "写入加密 OPS settings.xml 失败。", tmpPath, err)
	}

	trailer := make([]byte, opsPageSize)
	binary.LittleEndian.PutUint32(trailer[0x00:0x04], MagicOFPFooter)
	binary.LittleEndian.PutUint32(trailer[0x04:0x08], uint32(len(xmlPlain)))
	copy(trailer[0x20:0x40], []byte(projectName))
	if _, err := f.Write(trailer); err != nil {
		return nil, apperr.Wrap(apperr.CodeImageRepackFailed, "写入 OPS 尾部头失败。", tmpPath, err)
	}
	if err := f.Sync(); err != nil {
		return nil, apperr.Wrap(apperr.CodeImageRepackFailed, "刷盘临时 OPS 文件失败。", tmpPath, err)
	}
	if err := f.Close(); err != nil {
		return nil, apperr.Wrap(apperr.CodeImageRepackFailed, "关闭临时 OPS 文件失败。", tmpPath, err)
	}

	if progress != nil {
		progress(88, "正在对回打包 OPS 执行回读校验")
	}
	insp, err := InspectOPS(ctx, tmpPath, KeyOptions{MBoxIndex: box.Index})
	if err != nil {
		return nil, apperr.Wrap(apperr.CodeImageRepackFailed, "回打包 OPS 回读校验失败。", tmpPath, err)
	}
	if len(insp.Entries) != len(updated) {
		return nil, apperr.New(apperr.CodeImageRepackFailed, "回打包 OPS 条目数量与预期不符。", "")
	}
	if err := os.Rename(tmpPath, cleanOut); err != nil {
		return nil, apperr.Wrap(apperr.CodeImageRepackFailed, "无法发布最终 OPS 文件。", cleanOut, err)
	}
	committed = true
	if progress != nil {
		progress(100, "一加 OPS 再加密回打包并回读校验通过")
	}
	return &RepackResult{
		Format:         FormatOPS,
		OutputPath:     cleanOut,
		OutputSize:     insp.FileSize,
		OutputSHA256:   insp.ContainerSHA256,
		KeyProfile:     box.Name,
		EntriesWritten: len(updated),
		Verified:       true,
		Entries:        updated,
	}, nil
}

// RepackOPSFromManifest repacks an unpacked OPS directory into a new verified `.ops` package.
func RepackOPSFromManifest(ctx context.Context, unpackedDir string, manifest *UnpackManifest, outDir, outName string, progress ProgressFunc) (*RepackResult, error) {
	imagesDir, err := resolveContainedImagesDir(unpackedDir, manifest.ImagesDir)
	if err != nil {
		return nil, err
	}
	srcPaths := make([]string, len(manifest.Entries))
	for i, e := range manifest.Entries {
		rel, pErr := safeRelativeEntryPath(e.RelativePath)
		if pErr != nil {
			return nil, pErr
		}
		p := filepath.Join(imagesDir, rel)
		if err := safepath.EnsureSafeTarget(imagesDir, p); err != nil {
			return nil, apperr.Wrap(apperr.CodeInvalidPath, fmt.Sprintf("回打包 OPS 成员路径越界或为符号链接/联接点：%s", e.RelativePath), p, err)
		}
		if _, sErr := os.Stat(p); sErr != nil {
			return nil, apperr.Wrap(apperr.CodeFileNotFound, fmt.Sprintf("回打包缺少 OPS 成员文件：%s", e.RelativePath), p, sErr)
		}
		srcPaths[i] = p
	}
	outPath, err := resolveContainedOutputPath(outDir, outName, manifest.SourceName, "repacked", ".ops")
	if err != nil {
		return nil, err
	}
	res, err := WriteOPS(ctx, manifest.ProjectName, manifest.MBoxIndex, manifest.Entries, srcPaths, outPath, progress)
	if err != nil {
		return nil, err
	}
	res.SourceDir = filepath.Clean(unpackedDir)
	return res, nil
}
