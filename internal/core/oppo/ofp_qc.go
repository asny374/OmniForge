package oppo

import (
	"bytes"
	"context"
	"crypto/aes"
	"crypto/cipher"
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
	"sort"
	"strconv"
	"strings"

	"omniforge/internal/core/apperr"
	"omniforge/internal/core/safepath"
)

// maxOPPOEntries bounds parsed XML/footer entries to prevent memory/CPU amplification on crafted packages.
var maxOPPOEntries = 50_000

type oppoByteSpan struct {
	start int64
	end   int64
	rel   string
}

// validateEntrySpans checks entry bounds and detects overlapping byte spans in O(n log n) time
// while honoring ctx cancellation.
func validateEntrySpans(ctx context.Context, entries []EntryInfo, maxEnd int64, label string) error {
	spans := make([]oppoByteSpan, 0, len(entries))
	for i := range entries {
		if i&1023 == 0 {
			if err := ctx.Err(); err != nil {
				return err
			}
		}
		e := &entries[i]
		if e.Offset < 0 || e.FileSize < 0 || (maxEnd >= 0 && (e.Offset > maxEnd || e.FileSize > maxEnd-e.Offset)) {
			return apperr.New(apperr.CodeCorruptedInput, fmt.Sprintf("%s 成员 %s 偏移越界。", label, e.RelativePath), fmt.Sprintf("off=%d size=%d max=%d", e.Offset, e.FileSize, maxEnd))
		}
		if e.FileSize > 0 {
			spans = append(spans, oppoByteSpan{start: e.Offset, end: e.Offset + e.FileSize, rel: e.RelativePath})
		}
	}
	if len(spans) <= 1 {
		return nil
	}
	sort.Slice(spans, func(i, j int) bool {
		if spans[i].start != spans[j].start {
			return spans[i].start < spans[j].start
		}
		return spans[i].end < spans[j].end
	})
	for i := 1; i < len(spans); i++ {
		if i&1023 == 0 {
			if err := ctx.Err(); err != nil {
				return err
			}
		}
		if spans[i].start < spans[i-1].end {
			return apperr.New(apperr.CodeCorruptedInput, fmt.Sprintf("%s 成员 %s 与 %s 数据区间重叠。", label, spans[i].rel, spans[i-1].rel), spans[i].rel)
		}
	}
	return nil
}

// Format constants for OPPO / OnePlus packages.
const (
	FormatOFPQC  = "ofp_qc"
	FormatOFPMTK = "ofp_mtk"
	FormatOPS    = "ops"
	FormatOZIP   = "ozip"
)

// EntryInfo describes a single extracted or inspected member inside an OFP / OPS package.
type EntryInfo struct {
	Section        string `json:"section"`
	Label          string `json:"label,omitempty"`
	Filename       string `json:"filename"`
	RelativePath   string `json:"relativePath"`
	Offset         int64  `json:"offset"`
	StoredSize     int64  `json:"storedSize"`
	FileSize       int64  `json:"fileSize"`
	EncryptLength  int64  `json:"encryptLength"`
	ExpectedSHA256 string `json:"expectedSha256,omitempty"`
	ExpectedMD5    string `json:"expectedMd5,omitempty"`
	ActualSHA256   string `json:"actualSha256,omitempty"`
	ActualMD5      string `json:"actualMd5,omitempty"`
	ExtractedPath  string `json:"extractedPath,omitempty"`
	CRC            uint64 `json:"crc,omitempty"`
}

// InspectResult summarizes read-only inspection of any OPPO / OnePlus package.
type InspectResult struct {
	Format          string      `json:"format"`
	InputPath       string      `json:"inputPath"`
	FileSize        int64       `json:"fileSize"`
	ContainerSHA256 string      `json:"containerSha256"`
	PageSize        int64       `json:"pageSize,omitempty"`
	KeyProfile      string      `json:"keyProfile"`
	ProjectName     string      `json:"projectName,omitempty"`
	XMLLength       int64       `json:"xmlLength,omitempty"`
	HasSuperMap     bool        `json:"hasSuperMap"`
	Entries         []EntryInfo `json:"entries"`
}

// UnpackManifest is persisted as `ofp-manifest.json` / `ops-manifest.json` / `ozip-manifest.json`
// inside the unpacked output directory so subsequent `repack` tasks can rebuild accurately.
type UnpackManifest struct {
	SchemaVersion   int         `json:"schemaVersion"`
	Format          string      `json:"format"`
	SourcePath      string      `json:"sourcePath"`
	SourceName      string      `json:"sourceName"`
	SourceSHA256    string      `json:"sourceSha256"`
	PageSize        int64       `json:"pageSize,omitempty"`
	KeyProfile      string      `json:"keyProfile"`
	AESKeyHex       string      `json:"aesKeyHex,omitempty"`
	AESIVHex        string      `json:"aesIvHex,omitempty"`
	ShuffleKeyHex   string      `json:"shuffleKeyHex,omitempty"`
	MBoxIndex       int         `json:"mboxIndex,omitempty"`
	ProjectName     string      `json:"projectName,omitempty"`
	XMLRelativePath string      `json:"xmlRelativePath,omitempty"`
	ImagesDir       string      `json:"imagesDir"`
	ManifestPath    string      `json:"manifestPath"`
	HasSuperMap     bool        `json:"hasSuperMap"`
	Entries         []EntryInfo `json:"entries"`
}

// RepackResult summarizes a verified OFP or OPS repack operation.
type RepackResult struct {
	Format         string      `json:"format"`
	SourceDir      string      `json:"sourceDir"`
	OutputPath     string      `json:"outputPath"`
	OutputSize     int64       `json:"outputSize"`
	OutputSHA256   string      `json:"outputSha256"`
	KeyProfile     string      `json:"keyProfile"`
	EntriesWritten int         `json:"entriesWritten"`
	Verified       bool        `json:"verified"`
	Entries        []EntryInfo `json:"entries"`
}

// ProgressFunc reports percentage (0-100) and human-readable status.
type ProgressFunc func(percent float64, message string)

// safeRelativeEntryPath normalizes and validates a relative path extracted from a firmware manifest,
// rejecting absolute paths and `..` directory traversal escapes with OF-1004.
func safeRelativeEntryPath(raw string) (string, error) {
	norm := strings.ReplaceAll(raw, "\\", "/")
	norm = strings.TrimLeft(norm, "/")
	if strings.TrimSpace(norm) == "" {
		return "", apperr.New(apperr.CodeCorruptedInput, "固件条目文件名为空。", "empty entry filename")
	}
	parts := strings.Split(norm, "/")
	cleanParts := make([]string, 0, len(parts))
	for _, p := range parts {
		if p == "" || p == "." {
			continue
		}
		if p == ".." || strings.Contains(p, ":") {
			return "", apperr.New(apperr.CodeCorruptedInput, fmt.Sprintf("固件条目包含非法路径穿越片段：%s", raw), raw)
		}
		trimmed := strings.TrimRight(p, " .")
		if trimmed == "" || trimmed != p {
			return "", apperr.New(apperr.CodeCorruptedInput, fmt.Sprintf("固件条目包含 Windows 非法末尾空格或句点：%s", raw), raw)
		}
		cleanParts = append(cleanParts, p)
	}
	if len(cleanParts) == 0 {
		return "", apperr.New(apperr.CodeCorruptedInput, "固件条目路径无效。", raw)
	}
	return filepath.Join(cleanParts...), nil
}

func sha256File(ctx context.Context, path string) (string, int64, error) {
	f, err := os.Open(filepath.Clean(path))
	if err != nil {
		return "", 0, apperr.Wrap(apperr.CodeFileNotFound, "无法打开固件文件。", path, err)
	}
	defer f.Close()
	h := sha256.New()
	buf := make([]byte, streamBufSize)
	var total int64
	for {
		if err := ctx.Err(); err != nil {
			return "", total, err
		}
		n, rErr := f.Read(buf)
		if n > 0 {
			_, _ = h.Write(buf[:n])
			total += int64(n)
		}
		if rErr == io.EOF {
			break
		}
		if rErr != nil {
			return "", total, apperr.Wrap(apperr.CodeCorruptedInput, "读取固件文件计算校验和失败。", path, rErr)
		}
	}
	return hex.EncodeToString(h.Sum(nil)), total, nil
}

func alignUp(v, align int64) int64 {
	if align <= 1 {
		return v
	}
	rem := v % align
	if rem == 0 {
		return v
	}
	return v + (align - rem)
}

// ofpQCFooter holds parsed fields from the aligned EOF trailer of a Qualcomm OFP archive.
type ofpQCFooter struct {
	PageSize  int64
	XMLLength int64
	XMLOffset int64
}

func parseOFPQCFooter(f *os.File, fileSize int64) (*ofpQCFooter, error) {
	for _, pageSize := range []int64{0x200, 0x1000} {
		if fileSize < pageSize*2 {
			continue
		}
		trailer := make([]byte, pageSize)
		if _, err := f.ReadAt(trailer, fileSize-pageSize); err != nil {
			continue
		}
		// Standard bkerler/oppo_decrypt trailer: magic 0x7CEF at offset 0x10 (uint32 LE), xml_len at 0x14 (uint32 LE).
		magic := binary.LittleEndian.Uint32(trailer[0x10:0x14])
		if magic != MagicOFPFooter {
			continue
		}
		xmlLen := int64(binary.LittleEndian.Uint32(trailer[0x14:0x18]))
		if xmlLen <= 0 || xmlLen > 16<<20 {
			continue
		}
		xmlRegion := alignUp(xmlLen, pageSize)
		xmlOff := fileSize - pageSize - xmlRegion
		if xmlOff < 0 {
			continue
		}
		return &ofpQCFooter{
			PageSize:  pageSize,
			XMLLength: xmlLen,
			XMLOffset: xmlOff,
		}, nil
	}
	return nil, apperr.New(apperr.CodeUnsupportedFormat, "未检测到有效的 OPPO 高通 OFP 尾部结构（0x7CEF）。", "")
}

func candidateQCProfiles(opts KeyOptions) ([]QCKeyProfile, error) {
	k, iv, hasCustom, err := resolveCustomAESKey(opts)
	if err != nil {
		return nil, err
	}
	if hasCustom {
		if len(iv) != aes.BlockSize {
			return nil, apperr.New(apperr.CodeInvalidPath, "高通 OFP 自定义密钥需要同时提供 16 字节 AES IV。", "missing aes_iv_hex")
		}
		return []QCKeyProfile{{Name: "custom", Key: k, IV: iv}}, nil
	}
	all := builtinQCProfiles()
	if prof := strings.TrimSpace(opts.Profile); prof != "" {
		for _, p := range all {
			if strings.EqualFold(p.Name, prof) {
				return []QCKeyProfile{p}, nil
			}
		}
		return nil, apperr.New(apperr.CodeInvalidPath, fmt.Sprintf("未找到指定的高通 OFP 密钥配置：%s", prof), prof)
	}
	return all, nil
}

func decryptOFPQCXML(f *os.File, footer *ofpQCFooter, opts KeyOptions) ([]byte, QCKeyProfile, error) {
	encLen := alignUp(footer.XMLLength, 16)
	if footer.XMLOffset+encLen > footer.XMLOffset+alignUp(footer.XMLLength, footer.PageSize) {
		encLen = footer.XMLLength
	}
	encBuf := make([]byte, encLen)
	if _, err := f.ReadAt(encBuf, footer.XMLOffset); err != nil {
		return nil, QCKeyProfile{}, apperr.Wrap(apperr.CodeCorruptedInput, "读取 OFP XML 索引区失败。", "", err)
	}
	profiles, err := candidateQCProfiles(opts)
	if err != nil {
		return nil, QCKeyProfile{}, err
	}
	for _, p := range profiles {
		dec, dErr := aesCFBTransform(p.Key, p.IV, encBuf, false)
		if dErr != nil {
			continue
		}
		trimmed := dec
		if int64(len(trimmed)) > footer.XMLLength {
			trimmed = trimmed[:footer.XMLLength]
		}
		trimmed = bytes.TrimRight(trimmed, "\x00")
		s := strings.TrimSpace(string(trimmed))
		if strings.HasPrefix(s, "<?xml") || strings.Contains(s, "<Profile") || strings.Contains(s, "<Program") {
			return []byte(s), p, nil
		}
	}
	return nil, QCKeyProfile{}, apperr.New(apperr.CodeCorruptedInput, "无法使用内置或指定密钥解密高通 OFP 的 ProFile.xml，请提供匹配的 aes_key_hex / aes_iv_hex。", "")
}

// ofpXMLDoc represents the parsed ProFile.xml structure from Qualcomm OFP packages.
type ofpXMLDoc struct {
	ProjectName string
	Entries     []EntryInfo
}

func parseOFPQCXML(ctx context.Context, xmlBytes []byte, pageSize int64) (*ofpXMLDoc, error) {
	dec := xml.NewDecoder(bytes.NewReader(xmlBytes))
	doc := &ofpXMLDoc{}
	var sectionStack []string
	seen := make(map[string]int)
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
			return nil, apperr.Wrap(apperr.CodeCorruptedInput, "解析高通 OFP ProFile.xml 失败。", "", err)
		}
		switch t := tok.(type) {
		case xml.StartElement:
			name := t.Name.Local
			sectionStack = append(sectionStack, name)
			attrs := make(map[string]string, len(t.Attr))
			for _, a := range t.Attr {
				attrs[strings.ToLower(a.Name.Local)] = strings.TrimSpace(a.Value)
			}
			if strings.EqualFold(name, "BasicInfo") || strings.EqualFold(name, "Profile") {
				if v := firstNonEmpty(attrs["project"], attrs["name"], attrs["version"]); v != "" && doc.ProjectName == "" {
					doc.ProjectName = v
				}
			}
			fn := firstNonEmpty(attrs["filename"], attrs["path"])
			if fn == "" {
				continue
			}
			offStr := firstNonEmpty(attrs["fileoffsetinsrc"], attrs["startsector"], attrs["offset"])
			if offStr == "" {
				continue
			}
			offVal, oErr := parseInt64Auto(offStr)
			if oErr != nil {
				continue
			}
			// If attribute came from StartSector, scale by pageSize.
			if attrs["fileoffsetinsrc"] == "" && attrs["offset"] == "" && attrs["startsector"] != "" {
				offVal *= pageSize
			}
			var storedSize int64
			if s := attrs["sizeinbyteinsrc"]; s != "" {
				storedSize, _ = parseInt64Auto(s)
			} else if s := attrs["sizeinsectorinsrc"]; s != "" {
				if sec, sErr := parseInt64Auto(s); sErr == nil {
					storedSize = sec * pageSize
				}
			}
			var fileSize int64
			if s := attrs["filesizeinbyte"]; s != "" {
				fileSize, _ = parseInt64Auto(s)
			}
			if fileSize <= 0 {
				fileSize = storedSize
			}
			if storedSize <= 0 {
				storedSize = fileSize
			}
			var encLen int64 = DefaultEncryptLength
			if s := firstNonEmpty(attrs["encsize"], attrs["encryptlength"], attrs["encrypt"]); s != "" {
				if strings.EqualFold(s, "false") || s == "0" {
					encLen = 0
				} else if strings.EqualFold(s, "true") {
					encLen = DefaultEncryptLength
				} else if v, eErr := parseInt64Auto(s); eErr == nil && v >= 0 {
					encLen = v
				}
			}
			if encLen > fileSize {
				encLen = fileSize
			}
			relPath, pErr := safeRelativeEntryPath(fn)
			if pErr != nil {
				return nil, pErr
			}
			// Deduplicate identical offset+filename entries (OFP XML sometimes lists same image in multiple LUN tags).
			dedupKey := fmt.Sprintf("%d:%s", offVal, strings.ToLower(relPath))
			if _, exists := seen[dedupKey]; exists {
				continue
			}
			if len(doc.Entries) >= maxOPPOEntries {
				return nil, apperr.New(apperr.CodeCorruptedInput, fmt.Sprintf("ProFile.xml 条目数超过安全上限（%d）。", maxOPPOEntries), "")
			}
			seen[dedupKey] = len(doc.Entries)
			section := "Program"
			if len(sectionStack) >= 2 {
				section = sectionStack[len(sectionStack)-2]
			}
			doc.Entries = append(doc.Entries, EntryInfo{
				Section:        section,
				Label:          attrs["label"],
				Filename:       filepath.Base(relPath),
				RelativePath:   filepath.ToSlash(relPath),
				Offset:         offVal,
				StoredSize:     storedSize,
				FileSize:       fileSize,
				EncryptLength:  encLen,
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
		return nil, apperr.New(apperr.CodeCorruptedInput, "ProFile.xml 中未找到任何可提取的分区或文件条目。", "")
	}
	return doc, nil
}

func firstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if strings.TrimSpace(v) != "" {
			return strings.TrimSpace(v)
		}
	}
	return ""
}

func parseInt64Auto(s string) (int64, error) {
	s = strings.TrimSpace(s)
	if strings.HasPrefix(s, "0x") || strings.HasPrefix(s, "0X") {
		return strconv.ParseInt(s[2:], 16, 64)
	}
	return strconv.ParseInt(s, 10, 64)
}

// InspectOFPQC inspects a Qualcomm OFP archive strictly read-only.
func InspectOFPQC(ctx context.Context, path string, opts KeyOptions) (*InspectResult, error) {
	cleanPath := filepath.Clean(path)
	containerHash, fileSize, err := sha256File(ctx, cleanPath)
	if err != nil {
		return nil, err
	}
	f, err := os.Open(cleanPath)
	if err != nil {
		return nil, apperr.Wrap(apperr.CodeFileNotFound, "无法打开 OFP 文件。", cleanPath, err)
	}
	defer f.Close()

	footer, err := parseOFPQCFooter(f, fileSize)
	if err != nil {
		return nil, err
	}
	xmlBytes, prof, err := decryptOFPQCXML(f, footer, opts)
	if err != nil {
		return nil, err
	}
	doc, err := parseOFPQCXML(ctx, xmlBytes, footer.PageSize)
	if err != nil {
		return nil, err
	}
	hasSuperMap := false
	for _, e := range doc.Entries {
		if strings.EqualFold(filepath.Base(e.RelativePath), "super_map.csv.txt") {
			hasSuperMap = true
			break
		}
	}
	return &InspectResult{
		Format:          FormatOFPQC,
		InputPath:       cleanPath,
		FileSize:        fileSize,
		ContainerSHA256: containerHash,
		PageSize:        footer.PageSize,
		KeyProfile:      prof.Name,
		ProjectName:     doc.ProjectName,
		XMLLength:       int64(len(xmlBytes)),
		HasSuperMap:     hasSuperMap,
		Entries:         doc.Entries,
	}, nil
}

// streamDecryptEntry extracts one entry from r at [offset, offset+fileSize), decrypting the
// leading encryptLen bytes with AES-128-CFB and streaming the remainder in fixed 1 MiB chunks.
// rootDir confines all parent directory creation and file writes against symlink/junction escapes.
func streamDecryptEntry(ctx context.Context, r io.ReaderAt, offset, fileSize, encryptLen int64, key, iv []byte, rootDir, outPath string) (shaHex, md5Hex string, err error) {
	outFile, err := safepath.OpenWriteFileInRoot(rootDir, outPath, 0o644)
	if err != nil {
		return "", "", apperr.Wrap(apperr.CodeInvalidPath, "无法安全创建提取输出文件（目标或其父目录非法）。", outPath, err)
	}
	ok := false
	defer func() {
		_ = outFile.Close()
		if !ok {
			_ = os.Remove(outPath)
		}
	}()

	var cfbStream cipher.Stream
	if encryptLen > 0 {
		blk, cErr := aes.NewCipher(key)
		if cErr != nil {
			return "", "", apperr.Wrap(apperr.CodeCorruptedInput, "初始化 AES 解密器失败。", "", cErr)
		}
		// OPPO QC OFP format mandates AES-CFB decryption for encrypted partition prefixes.
		cfbStream = cipher.NewCFBDecrypter(blk, iv) //nolint:staticcheck // OPPO format requires AES-CFB
	}

	hSHA := sha256.New()
	hMD5 := md5.New()
	mw := io.MultiWriter(outFile, hSHA, hMD5)
	buf := make([]byte, streamBufSize)
	encBuf := make([]byte, streamBufSize)

	var written int64
	for written < fileSize {
		if err := ctx.Err(); err != nil {
			return "", "", err
		}
		want := fileSize - written
		if want > int64(len(buf)) {
			want = int64(len(buf))
		}
		// Split boundary cleanly at encryptLen so encrypted and plaintext segments never mix in one chunk.
		if written < encryptLen && written+want > encryptLen {
			want = encryptLen - written
		}
		n, rErr := r.ReadAt(buf[:want], offset+written)
		if n > 0 {
			chunk := buf[:n]
			if written < encryptLen && cfbStream != nil {
				cfbStream.XORKeyStream(encBuf[:n], chunk)
				chunk = encBuf[:n]
			}
			if _, wErr := mw.Write(chunk); wErr != nil {
				return "", "", apperr.Wrap(apperr.CodeImageUnpackFailed, "写入解包文件失败。", outPath, wErr)
			}
			written += int64(n)
		}
		if rErr != nil && rErr != io.EOF {
			return "", "", apperr.Wrap(apperr.CodeCorruptedInput, "读取 OFP 成员数据失败。", outPath, rErr)
		}
		if n == 0 && written < fileSize {
			return "", "", apperr.New(apperr.CodeCorruptedInput, "OFP 文件意外截断，成员数据不完整。", outPath)
		}
	}
	ok = true
	return hex.EncodeToString(hSHA.Sum(nil)), hex.EncodeToString(hMD5.Sum(nil)), nil
}

// UnpackOFPQC streams every entry out of a Qualcomm OFP package into outDir/images/,
// verifying declared hashes and writing `ofp-manifest.json` + decrypted `ProFile.xml`.
func UnpackOFPQC(ctx context.Context, inputPath, outDir string, opts KeyOptions, progress ProgressFunc) (*UnpackManifest, error) {
	cleanIn := filepath.Clean(inputPath)
	cleanOut := filepath.Clean(outDir)
	if progress != nil {
		progress(5, "正在计算高通 OFP 文件指纹并解密索引")
	}
	containerHash, fileSize, err := sha256File(ctx, cleanIn)
	if err != nil {
		return nil, err
	}
	f, err := os.Open(cleanIn)
	if err != nil {
		return nil, apperr.Wrap(apperr.CodeFileNotFound, "无法打开高通 OFP 文件。", cleanIn, err)
	}
	defer f.Close()

	footer, err := parseOFPQCFooter(f, fileSize)
	if err != nil {
		return nil, err
	}
	xmlBytes, prof, err := decryptOFPQCXML(f, footer, opts)
	if err != nil {
		return nil, err
	}
	doc, err := parseOFPQCXML(ctx, xmlBytes, footer.PageSize)
	if err != nil {
		return nil, err
	}
	if err := validateEntrySpans(ctx, doc.Entries, footer.XMLOffset, "OFP"); err != nil {
		return nil, err
	}

	imagesDir := filepath.Join(cleanOut, "images")
	if err := os.MkdirAll(imagesDir, 0o755); err != nil {
		return nil, apperr.Wrap(apperr.CodeImageUnpackFailed, "无法创建解包输出目录。", imagesDir, err)
	}
	xmlPath := filepath.Join(cleanOut, "ProFile.xml")
	if err := safepath.WriteFileInRoot(cleanOut, xmlPath, xmlBytes, 0o644); err != nil {
		return nil, apperr.Wrap(apperr.CodeImageUnpackFailed, "无法保存解密后的 ProFile.xml。", xmlPath, err)
	}

	hasSuperMap := false
	seenRel := make(map[string]bool, len(doc.Entries))
	var totalBytes int64
	const maxExtractBytes int64 = 128 * 1024 * 1024 * 1024 // 128 GiB hard cap
	for i := range doc.Entries {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		e := &doc.Entries[i]
		if progress != nil {
			pct := 10 + 85*float64(i)/float64(max(1, len(doc.Entries)))
			progress(pct, fmt.Sprintf("正在流式解密提取 (%d/%d): %s", i+1, len(doc.Entries), e.RelativePath))
		}
		lowRel := strings.ToLower(e.RelativePath)
		if seenRel[lowRel] {
			return nil, apperr.New(apperr.CodeCorruptedInput, fmt.Sprintf("OFP 成员存在大小写冲突的重复路径：%s", e.RelativePath), e.RelativePath)
		}
		seenRel[lowRel] = true
		if totalBytes > maxExtractBytes-e.FileSize {
			return nil, apperr.New(apperr.CodeCorruptedInput, "OFP 解压总大小超过安全上限（128 GiB）。", e.RelativePath)
		}
		totalBytes += e.FileSize
		destPath := filepath.Join(imagesDir, filepath.FromSlash(e.RelativePath))
		shaHex, md5Hex, sErr := streamDecryptEntry(ctx, f, e.Offset, e.FileSize, e.EncryptLength, prof.Key, prof.IV, imagesDir, destPath)
		if sErr != nil {
			return nil, sErr
		}
		e.ActualSHA256 = shaHex
		e.ActualMD5 = md5Hex
		e.ExtractedPath = destPath

		if e.ExpectedSHA256 != "" && !strings.EqualFold(e.ExpectedSHA256, shaHex) {
			return nil, apperr.New(apperr.CodeCorruptedInput, fmt.Sprintf("OFP 成员 %s 解密后 SHA-256 校验不匹配（可能密钥错误或原包损坏）。", e.RelativePath), fmt.Sprintf("want=%s got=%s", e.ExpectedSHA256, shaHex))
		}
		if e.ExpectedMD5 != "" && !strings.EqualFold(e.ExpectedMD5, md5Hex) {
			return nil, apperr.New(apperr.CodeCorruptedInput, fmt.Sprintf("OFP 成员 %s 解密后 MD5 校验不匹配。", e.RelativePath), fmt.Sprintf("want=%s got=%s", e.ExpectedMD5, md5Hex))
		}
		if strings.EqualFold(filepath.Base(e.RelativePath), "super_map.csv.txt") {
			hasSuperMap = true
		}
	}

	manifestPath := filepath.Join(cleanOut, "ofp-manifest.json")
	// Avoid persisting built-in AES keys on disk; only custom user-supplied keys are stored (0600;
	// note: on Windows NTFS, Unix mode bits do not rewrite DACLs, so built-in keys are omitted entirely).
	var persistKeyHex, persistIVHex string
	if strings.EqualFold(prof.Name, "custom") {
		persistKeyHex = hex.EncodeToString(prof.Key)
		persistIVHex = hex.EncodeToString(prof.IV)
	}
	manifest := &UnpackManifest{
		SchemaVersion:   1,
		Format:          FormatOFPQC,
		SourcePath:      cleanIn,
		SourceName:      filepath.Base(cleanIn),
		SourceSHA256:    containerHash,
		PageSize:        footer.PageSize,
		KeyProfile:      prof.Name,
		AESKeyHex:       persistKeyHex,
		AESIVHex:        persistIVHex,
		ProjectName:     doc.ProjectName,
		XMLRelativePath: "ProFile.xml",
		ImagesDir:       imagesDir,
		ManifestPath:    manifestPath,
		HasSuperMap:     hasSuperMap,
		Entries:         doc.Entries,
	}
	raw, _ := json.MarshalIndent(manifest, "", "  ")
	if err := safepath.WriteFileInRoot(cleanOut, manifestPath, raw, 0o600); err != nil {
		return nil, apperr.Wrap(apperr.CodeStateSaveFailed, "无法保存 OFP 解包清单。", manifestPath, err)
	}
	if progress != nil {
		progress(100, fmt.Sprintf("高通 OFP 解包完成（共 %d 项）", len(doc.Entries)))
	}
	return manifest, nil
}

// buildOFPQCXML builds a clean, deterministic ProFile.xml reflecting updated entry offsets/sizes/hashes.
func buildOFPQCXML(projectName string, pageSize int64, entries []EntryInfo) []byte {
	var b strings.Builder
	b.WriteString(`<?xml version="1.0" encoding="utf-8"?>` + "\n")
	b.WriteString(fmt.Sprintf(`<Profile name="%s" pagesize="%d">`+"\n", xmlEscapeAttr(projectName), pageSize))
	b.WriteString("  <Program>\n")
	for _, e := range entries {
		sectors := alignUp(e.StoredSize, pageSize) / pageSize
		b.WriteString(fmt.Sprintf(
			`    <image label="%s" filename="%s" FileOffsetInSrc="%d" SizeInSectorInSrc="%d" SizeInByteInSrc="%d" FileSizeInByte="%d" encSize="%d" Sha256="%s" Md5="%s" />`+"\n",
			xmlEscapeAttr(e.Label),
			xmlEscapeAttr(e.RelativePath),
			e.Offset,
			sectors,
			e.StoredSize,
			e.FileSize,
			e.EncryptLength,
			e.ActualSHA256,
			e.ActualMD5,
		))
	}
	b.WriteString("  </Program>\n</Profile>\n")
	return []byte(b.String())
}

func xmlEscapeAttr(s string) string {
	var buf bytes.Buffer
	_ = xml.EscapeText(&buf, []byte(s))
	return buf.String()
}

// streamEncryptEntry streams srcPath into dstFile at current offset, AES-128-CFB encrypting
// the first encryptLen bytes and writing the remainder verbatim, then zero-pads to align.
func streamEncryptEntry(ctx context.Context, srcPath string, dstFile *os.File, encryptLen, align int64, key, iv []byte) (fileSize, storedSize int64, shaHex, md5Hex string, err error) {
	inFile, err := os.Open(filepath.Clean(srcPath))
	if err != nil {
		return 0, 0, "", "", apperr.Wrap(apperr.CodeFileNotFound, "无法读取待回打包的分区文件。", srcPath, err)
	}
	defer inFile.Close()
	st, err := inFile.Stat()
	if err != nil {
		return 0, 0, "", "", apperr.Wrap(apperr.CodeCorruptedInput, "无法读取文件大小。", srcPath, err)
	}
	fileSize = st.Size()
	if encryptLen > fileSize {
		encryptLen = fileSize
	}

	var cfbStream cipher.Stream
	if encryptLen > 0 {
		blk, cErr := aes.NewCipher(key)
		if cErr != nil {
			return 0, 0, "", "", apperr.Wrap(apperr.CodeCorruptedInput, "初始化 AES 加密器失败。", "", cErr)
		}
		// OPPO QC OFP format mandates AES-CFB encryption for encrypted partition prefixes.
		cfbStream = cipher.NewCFBEncrypter(blk, iv) //nolint:staticcheck // OPPO format requires AES-CFB
	}

	hSHA := sha256.New()
	hMD5 := md5.New()
	buf := make([]byte, streamBufSize)
	encBuf := make([]byte, streamBufSize)
	var written int64
	for written < fileSize {
		if err := ctx.Err(); err != nil {
			return 0, 0, "", "", err
		}
		want := fileSize - written
		if want > int64(len(buf)) {
			want = int64(len(buf))
		}
		if written < encryptLen && written+want > encryptLen {
			want = encryptLen - written
		}
		n, rErr := inFile.Read(buf[:want])
		if n > 0 {
			plain := buf[:n]
			_, _ = hSHA.Write(plain)
			_, _ = hMD5.Write(plain)
			toWrite := plain
			if written < encryptLen && cfbStream != nil {
				cfbStream.XORKeyStream(encBuf[:n], plain)
				toWrite = encBuf[:n]
			}
			if _, wErr := dstFile.Write(toWrite); wErr != nil {
				return 0, 0, "", "", apperr.Wrap(apperr.CodeImageRepackFailed, "写入回打包 OFP 数据失败。", srcPath, wErr)
			}
			written += int64(n)
		}
		if rErr == io.EOF {
			break
		}
		if rErr != nil {
			return 0, 0, "", "", apperr.Wrap(apperr.CodeCorruptedInput, "读取源分区文件失败。", srcPath, rErr)
		}
	}
	if written != fileSize {
		return 0, 0, "", "", apperr.New(apperr.CodeCorruptedInput, fmt.Sprintf("源分区文件读取长度与预期不一致（预期 %d 字节，实读 %d 字节）。", fileSize, written), srcPath)
	}
	storedSize = alignUp(fileSize, align)
	if pad := storedSize - fileSize; pad > 0 {
		if _, err := dstFile.Write(make([]byte, pad)); err != nil {
			return 0, 0, "", "", apperr.Wrap(apperr.CodeImageRepackFailed, "写入页对齐填充字节失败。", srcPath, err)
		}
	}
	return fileSize, storedSize, hex.EncodeToString(hSHA.Sum(nil)), hex.EncodeToString(hMD5.Sum(nil)), nil
}

// WriteOFPQC constructs a valid Qualcomm OFP container from a list of input files and performs
// an immediate readback inspection check before publishing.
func WriteOFPQC(ctx context.Context, projectName string, pageSize int64, prof QCKeyProfile, entries []EntryInfo, srcPaths []string, outPath string, progress ProgressFunc) (*RepackResult, error) {
	if pageSize != 0x200 && pageSize != 0x1000 {
		pageSize = 0x200
	}
	if len(entries) == 0 || len(entries) != len(srcPaths) {
		return nil, apperr.New(apperr.CodeInvalidPath, "回打包高通 OFP 缺少有效的条目清单。", "")
	}
	cleanOut := filepath.Clean(outPath)
	if err := os.MkdirAll(filepath.Dir(cleanOut), 0o755); err != nil {
		return nil, apperr.Wrap(apperr.CodeImageRepackFailed, "无法创建输出目录。", cleanOut, err)
	}
	f, err := os.CreateTemp(filepath.Dir(cleanOut), ".ofp-qc-repack-*.tmp")
	if err != nil {
		return nil, apperr.Wrap(apperr.CodeImageRepackFailed, "无法创建临时 OFP 文件。", cleanOut, err)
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
	var cursor int64
	for i, e := range entries {
		if progress != nil {
			pct := 10 + 70*float64(i)/float64(len(entries))
			progress(pct, fmt.Sprintf("正在加密写入 (%d/%d): %s", i+1, len(entries), e.RelativePath))
		}
		encLen := e.EncryptLength
		fSize, sSize, shaHex, md5Hex, wErr := streamEncryptEntry(ctx, srcPaths[i], f, encLen, pageSize, prof.Key, prof.IV)
		if wErr != nil {
			return nil, wErr
		}
		if encLen > fSize {
			encLen = fSize
		}
		e.Offset = cursor
		e.FileSize = fSize
		e.StoredSize = sSize
		e.EncryptLength = encLen
		e.ActualSHA256 = shaHex
		e.ExpectedSHA256 = shaHex
		e.ActualMD5 = md5Hex
		e.ExpectedMD5 = md5Hex
		updated[i] = e
		cursor += sSize
	}

	// Build, pad, encrypt, and append ProFile.xml.
	xmlPlain := buildOFPQCXML(projectName, pageSize, updated)
	xmlRegionLen := alignUp(int64(len(xmlPlain)), pageSize)
	xmlPadded := make([]byte, xmlRegionLen)
	copy(xmlPadded, xmlPlain)
	xmlEnc, err := aesCFBTransform(prof.Key, prof.IV, xmlPadded, true)
	if err != nil {
		return nil, err
	}
	if _, err := f.Write(xmlEnc); err != nil {
		return nil, apperr.Wrap(apperr.CodeImageRepackFailed, "写入加密 ProFile.xml 失败。", tmpPath, err)
	}

	// Write page-sized trailer with magic 0x7CEF at 0x10 and xml_length at 0x14.
	trailer := make([]byte, pageSize)
	binary.LittleEndian.PutUint32(trailer[0x10:0x14], MagicOFPFooter)
	binary.LittleEndian.PutUint32(trailer[0x14:0x18], uint32(len(xmlPlain)))
	if _, err := f.Write(trailer); err != nil {
		return nil, apperr.Wrap(apperr.CodeImageRepackFailed, "写入 OFP 尾部头失败。", tmpPath, err)
	}
	if err := f.Sync(); err != nil {
		return nil, apperr.Wrap(apperr.CodeImageRepackFailed, "刷盘临时 OFP 文件失败。", tmpPath, err)
	}
	if err := f.Close(); err != nil {
		return nil, apperr.Wrap(apperr.CodeImageRepackFailed, "刷盘关闭临时 OFP 文件失败。", tmpPath, err)
	}

	// Readback verification before publishing.
	if progress != nil {
		progress(88, "正在对回打包高通 OFP 执行回读校验")
	}
	verifyOpts := KeyOptions{
		AESKeyHex: hex.EncodeToString(prof.Key),
		AESIVHex:  hex.EncodeToString(prof.IV),
	}
	insp, err := InspectOFPQC(ctx, tmpPath, verifyOpts)
	if err != nil {
		return nil, apperr.Wrap(apperr.CodeImageRepackFailed, "回打包高通 OFP 回读校验失败。", tmpPath, err)
	}
	if len(insp.Entries) != len(updated) {
		return nil, apperr.New(apperr.CodeImageRepackFailed, "回打包高通 OFP 条目数与预期不符。", fmt.Sprintf("want=%d got=%d", len(updated), len(insp.Entries)))
	}
	// Replace destination atomically without pre-removing target.
	if err := os.Rename(tmpPath, cleanOut); err != nil {
		return nil, apperr.Wrap(apperr.CodeImageRepackFailed, "无法发布最终 OFP 文件。", cleanOut, err)
	}
	committed = true
	if progress != nil {
		progress(100, "高通 OFP 回打包并回读校验通过")
	}
	return &RepackResult{
		Format:         FormatOFPQC,
		OutputPath:     cleanOut,
		OutputSize:     insp.FileSize,
		OutputSHA256:   insp.ContainerSHA256,
		KeyProfile:     prof.Name,
		EntriesWritten: len(updated),
		Verified:       true,
		Entries:        updated,
	}, nil
}

// RepackOFPQCFromManifest repacks an unpacked Qualcomm OFP directory into a new verified `.ofp`.
func RepackOFPQCFromManifest(ctx context.Context, unpackedDir string, manifest *UnpackManifest, outDir, outName string, progress ProgressFunc) (*RepackResult, error) {
	var key, iv []byte
	if manifest.AESKeyHex != "" || manifest.AESIVHex != "" {
		var err error
		key, err = hex.DecodeString(manifest.AESKeyHex)
		if err != nil || len(key) == 0 {
			return nil, apperr.New(apperr.CodeCorruptedInput, "解包清单中缺少有效的 AES Key。", manifest.ManifestPath)
		}
		iv, err = hex.DecodeString(manifest.AESIVHex)
		if err != nil || len(iv) != aes.BlockSize {
			return nil, apperr.New(apperr.CodeCorruptedInput, "解包清单中缺少有效的 AES IV。", manifest.ManifestPath)
		}
	} else {
		for _, p := range builtinQCProfiles() {
			if strings.EqualFold(p.Name, manifest.KeyProfile) {
				key, iv = p.Key, p.IV
				break
			}
		}
		if len(key) == 0 || len(iv) != aes.BlockSize {
			return nil, apperr.New(apperr.CodeCorruptedInput, "解包清单中缺少有效的内置或自定义 AES 密钥。", manifest.ManifestPath)
		}
	}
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
			return nil, apperr.Wrap(apperr.CodeInvalidPath, fmt.Sprintf("回打包成员路径越界或为符号链接/联接点：%s", e.RelativePath), p, err)
		}
		if _, sErr := os.Stat(p); sErr != nil {
			return nil, apperr.Wrap(apperr.CodeFileNotFound, fmt.Sprintf("回打包缺少解包成员文件：%s", e.RelativePath), p, sErr)
		}
		srcPaths[i] = p
	}
	outPath, err := resolveContainedOutputPath(outDir, outName, manifest.SourceName, "repacked", ".ofp")
	if err != nil {
		return nil, err
	}
	prof := QCKeyProfile{Name: manifest.KeyProfile, Key: key, IV: iv}
	res, err := WriteOFPQC(ctx, manifest.ProjectName, manifest.PageSize, prof, manifest.Entries, srcPaths, outPath, progress)
	if err != nil {
		return nil, err
	}
	res.SourceDir = filepath.Clean(unpackedDir)
	return res, nil
}

func isWindowsReservedName(name string) bool {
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

func sanitizeLocalFileName(raw string) (string, error) {
	s := strings.TrimSpace(raw)
	if s == "" || s == "." || s == ".." {
		return "", apperr.New(apperr.CodeInvalidPath, "输出文件名无效。", raw)
	}
	for _, r := range s {
		if r < 0x20 || r == 0x7f {
			return "", apperr.New(apperr.CodeInvalidPath, "输出文件名包含控制字符。", raw)
		}
	}
	if strings.ContainsAny(s, `/\:*?"<>|`) || strings.Contains(s, "..") || strings.HasSuffix(s, ".") || strings.HasSuffix(s, " ") {
		return "", apperr.New(apperr.CodeInvalidPath, "输出文件名包含非法路径字符或目录穿越。", raw)
	}
	if !filepath.IsLocal(s) || filepath.Base(s) != s || isWindowsReservedName(s) {
		return "", apperr.New(apperr.CodeInvalidPath, "输出文件名不是合法的本地文件名。", raw)
	}
	return s, nil
}

func resolveContainedOutputPath(outDir, outName, manifestSourceName, fallbackStem, requiredExt string) (string, error) {
	absOut, err := filepath.Abs(filepath.Clean(outDir))
	if err != nil {
		return "", apperr.Wrap(apperr.CodeInvalidPath, "无法解析回打包输出目录。", outDir, err)
	}
	name := strings.TrimSpace(outName)
	if name == "" {
		srcName := strings.TrimSpace(manifestSourceName)
		if srcName != "" {
			cleanSrc, sErr := sanitizeLocalFileName(srcName)
			if sErr != nil {
				return "", sErr
			}
			base := strings.TrimSuffix(cleanSrc, filepath.Ext(cleanSrc))
			if base == "" {
				base = fallbackStem
			}
			name = base + ".repacked" + requiredExt
		} else {
			name = fallbackStem + ".repacked" + requiredExt
		}
	}
	cleanName, err := sanitizeLocalFileName(name)
	if err != nil {
		return "", err
	}
	if !strings.HasSuffix(strings.ToLower(cleanName), requiredExt) {
		cleanName += requiredExt
	}
	if _, err := sanitizeLocalFileName(cleanName); err != nil {
		return "", err
	}
	outPath := filepath.Join(absOut, cleanName)
	rel, err := filepath.Rel(absOut, outPath)
	if err != nil || !filepath.IsLocal(rel) || rel == "." || strings.ContainsAny(rel, `/\`) {
		return "", apperr.New(apperr.CodeInvalidPath, "输出文件路径超出目标目录范围。", outPath)
	}
	return outPath, nil
}

func resolveContainedImagesDir(unpackedDir, manifestImagesDir string) (string, error) {
	absUnpacked, err := filepath.Abs(filepath.Clean(unpackedDir))
	if err != nil {
		return "", apperr.Wrap(apperr.CodeInvalidPath, "无法解析解包目录路径。", unpackedDir, err)
	}
	canonUnpacked := absUnpacked
	if eval, eErr := filepath.EvalSymlinks(absUnpacked); eErr == nil {
		canonUnpacked = eval
	}
	defaultImages := filepath.Join(absUnpacked, "images")
	rawImages := strings.TrimSpace(manifestImagesDir)
	if rawImages == "" {
		return defaultImages, nil
	}
	cand := rawImages
	if !filepath.IsAbs(cand) {
		cand = filepath.Join(absUnpacked, cand)
	}
	absCand, err := filepath.Abs(filepath.Clean(cand))
	if err != nil {
		return "", apperr.Wrap(apperr.CodeInvalidPath, "解包清单 imagesDir 路径无效。", rawImages, err)
	}
	rel, err := filepath.Rel(absUnpacked, absCand)
	if err != nil || !filepath.IsLocal(rel) {
		return "", apperr.New(apperr.CodeInvalidPath, "解包清单 imagesDir 超出解包工作目录范围，已拒绝访问。", rawImages)
	}
	if evalCand, eErr := filepath.EvalSymlinks(absCand); eErr == nil {
		relCanon, rErr := filepath.Rel(canonUnpacked, evalCand)
		if rErr != nil || !filepath.IsLocal(relCanon) {
			return "", apperr.New(apperr.CodeInvalidPath, "解包清单 imagesDir 符号链接指向工作目录外部，已拒绝访问。", rawImages)
		}
	}
	if !dirExists(absCand) {
		return defaultImages, nil
	}
	return absCand, nil
}

func dirExists(p string) bool {
	st, err := os.Stat(p)
	return err == nil && st.IsDir()
}
