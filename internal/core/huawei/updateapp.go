// Package huawei implements read-only inspection and streaming extraction for
// Huawei UPDATE.APP firmware archives (Spec Section 9: UPDATE.APP 只读提取).
//
// This package is pure Go with zero GUI/Wails imports and zero external binaries.
package huawei

import (
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"omniforge/internal/core/apperr"
	"omniforge/internal/core/safepath"
)

const (
	// UpdateAppMagic is the 4-byte little-endian entry magic (A5 5A AA 55).
	UpdateAppMagic uint32 = 0x55AA5AA5

	fixedHeaderBytes  = 98
	defaultChunkBytes = 4096
	maxHeaderBytes    = 16 << 20 // 16 MiB defensive cap for per-entry CRC table header
	maxLeadingScan    = 64 << 10 // 64 KiB scan window for standard 92-byte leading padding
)

// EntryInfo describes one firmware partition/component inside a Huawei UPDATE.APP archive.
type EntryInfo struct {
	Index           int    `json:"index"`
	Name            string `json:"name"`
	HardwareID      string `json:"hardwareId,omitempty"`
	FileSequence    uint32 `json:"fileSequence"`
	Date            string `json:"date,omitempty"`
	Time            string `json:"time,omitempty"`
	EntryOffset     int64  `json:"entryOffset"`
	HeaderBytes     uint32 `json:"headerBytes"`
	DataOffset      int64  `json:"dataOffset"`
	DataBytes       uint32 `json:"dataBytes"`
	BlockSize       uint16 `json:"blockSize"`
	CRCChecked      bool   `json:"crcChecked"`
	CRCMatched      bool   `json:"crcMatched"`
	BadCRCChunks    int    `json:"badCrcChunks,omitempty"`
	SHA256          string `json:"sha256"`
	ExtractedPath   string `json:"extractedPath,omitempty"`
	ExtractedSHA256 string `json:"extractedSha256,omitempty"`
}

// Inspection is the read-only inventory of a Huawei UPDATE.APP file.
type Inspection struct {
	SourcePath     string      `json:"sourcePath"`
	FileBytes      int64       `json:"fileBytes"`
	FileSHA256     string      `json:"fileSha256"`
	FirstMagicAt   int64       `json:"firstMagicAt"`
	TotalEntries   int         `json:"totalEntries"`
	CRCFailedCount int         `json:"crcFailedCount"`
	Entries        []EntryInfo `json:"entries"`
	InspectedAt    string      `json:"inspectedAt"`
}

// ExtractResult summarizes a read-only streaming extraction from UPDATE.APP.
type ExtractResult struct {
	Inspection   Inspection  `json:"inspection"`
	OutputDir    string      `json:"outputDir"`
	ImagesDir    string      `json:"imagesDir"`
	ManifestPath string      `json:"manifestPath"`
	Extracted    []EntryInfo `json:"extracted"`
}

// CRC16X25 computes the standard CRC-16/X.25 (reflected poly 0x8408, init 0xFFFF, xorout 0xFFFF)
// used by Huawei UPDATE.APP per-chunk verification tables.
func CRC16X25(data []byte) uint16 {
	crc := uint16(0xFFFF)
	for _, b := range data {
		crc ^= uint16(b)
		for i := 0; i < 8; i++ {
			if (crc & 1) != 0 {
				crc = (crc >> 1) ^ 0x8408
			} else {
				crc >>= 1
			}
		}
	}
	return ^crc
}

// InspectUpdateApp performs a strictly read-only, streaming scan of a Huawei UPDATE.APP file,
// checking every entry's CRC-16/X.25 table (when present) and computing SHA-256 hashes.
func InspectUpdateApp(ctx context.Context, sourcePath string) (Inspection, error) {
	abs, err := filepath.Abs(filepath.Clean(sourcePath))
	if err != nil {
		return Inspection{}, apperr.Wrap(apperr.CodeInvalidPath, "无法解析华为 UPDATE.APP 路径。", sourcePath, err)
	}
	f, err := os.Open(abs)
	if err != nil {
		return Inspection{}, apperr.Wrap(apperr.CodeFileNotFound, "无法打开华为 UPDATE.APP 文件。", abs, err)
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil {
		return Inspection{}, err
	}
	if !st.Mode().IsRegular() {
		return Inspection{}, apperr.New(apperr.CodeInvalidPath, "华为 UPDATE.APP 必须是普通文件。", abs)
	}
	fileSize := st.Size()

	firstOffset, err := findFirstMagic(f, fileSize)
	if err != nil {
		return Inspection{}, err
	}

	entries, err := parseEntries(ctx, f, fileSize, firstOffset, true)
	if err != nil {
		return Inspection{}, err
	}

	fileSHA, err := sha256File(ctx, f)
	if err != nil {
		return Inspection{}, err
	}

	crcFailed := 0
	for _, e := range entries {
		if e.CRCChecked && !e.CRCMatched {
			crcFailed++
		}
	}

	return Inspection{
		SourcePath:     abs,
		FileBytes:      fileSize,
		FileSHA256:     fileSHA,
		FirstMagicAt:   firstOffset,
		TotalEntries:   len(entries),
		CRCFailedCount: crcFailed,
		Entries:        entries,
		InspectedAt:    time.Now().Format(time.RFC3339),
	}, nil
}

// ExtractUpdateApp extracts all or selected partition entries from sourcePath into outputDir/images/
// without modifying sourcePath. When verifyCRC is true, any entry failing CRC-16/X.25 check blocks with OF-1004.
func ExtractUpdateApp(
	ctx context.Context,
	sourcePath string,
	outputDir string,
	filterNames []string,
	verifyCRC bool,
	onProgress func(pct float64, msg string),
) (ExtractResult, error) {
	if onProgress != nil {
		onProgress(5, "正在只读解析华为 UPDATE.APP 分区目录与校验表")
	}
	insp, err := InspectUpdateApp(ctx, sourcePath)
	if err != nil {
		return ExtractResult{}, err
	}

	filterSet := make(map[string]bool, len(filterNames))
	for _, name := range filterNames {
		norm := strings.ToUpper(strings.TrimSpace(name))
		if norm != "" {
			filterSet[norm] = true
		}
	}

	selected := make([]EntryInfo, 0, len(insp.Entries))
	for _, e := range insp.Entries {
		if len(filterSet) > 0 && !filterSet[strings.ToUpper(e.Name)] {
			continue
		}
		if verifyCRC && e.CRCChecked && !e.CRCMatched {
			return ExtractResult{}, apperr.New(
				apperr.CodeCorruptedInput,
				fmt.Sprintf("华为 UPDATE.APP 成员 %s 的 CRC16 校验失败（%d 个块损坏），已拒绝提取。", e.Name, e.BadCRCChunks),
				insp.SourcePath,
			)
		}
		selected = append(selected, e)
	}
	if len(selected) == 0 {
		return ExtractResult{}, apperr.New(apperr.CodeFileNotFound, "在 UPDATE.APP 中未匹配到要提取的分区条目。", sourcePath)
	}

	absOut, err := filepath.Abs(filepath.Clean(outputDir))
	if err != nil {
		return ExtractResult{}, apperr.Wrap(apperr.CodeInvalidPath, "无法解析提取输出目录。", outputDir, err)
	}
	imagesDir := filepath.Join(absOut, "images")
	if err := os.MkdirAll(imagesDir, 0755); err != nil {
		return ExtractResult{}, apperr.Wrap(apperr.CodeStateSaveFailed, "无法创建提取目录。", imagesDir, err)
	}

	f, err := os.Open(insp.SourcePath)
	if err != nil {
		return ExtractResult{}, apperr.Wrap(apperr.CodeFileNotFound, "无法重新打开华为 UPDATE.APP。", insp.SourcePath, err)
	}
	defer f.Close()

	usedNames := make(map[string]int, len(selected))
	extracted := make([]EntryInfo, 0, len(selected))
	for i, entry := range selected {
		select {
		case <-ctx.Done():
			return ExtractResult{}, apperr.Wrap(apperr.CodeTaskCancelled, "华为 UPDATE.APP 提取已取消。", insp.SourcePath, ctx.Err())
		default:
		}
		if onProgress != nil {
			pct := 15 + float64(i*75)/float64(len(selected))
			onProgress(pct, fmt.Sprintf("正在提取 (%d/%d)：%s", i+1, len(selected), entry.Name))
		}

		outFileName := uniqueSafeImageName(entry.Name, usedNames)
		destPath := filepath.Join(imagesDir, outFileName)
		outF, err := safepath.OpenWriteFileInRoot(imagesDir, destPath, 0o644)
		if err != nil {
			return ExtractResult{}, apperr.Wrap(apperr.CodeInvalidPath, "无法安全创建提取输出文件。", destPath, err)
		}

		outSHA := sha256.New()
		sr := io.NewSectionReader(f, entry.DataOffset, int64(entry.DataBytes))
		written, cErr := io.Copy(io.MultiWriter(outF, outSHA), sr)
		closeErr := outF.Close()
		if cErr != nil || closeErr != nil || written != int64(entry.DataBytes) {
			_ = os.Remove(destPath)
			if cErr != nil {
				return ExtractResult{}, apperr.Wrap(apperr.CodeCorruptedInput, "提取分区镜像数据失败。", entry.Name, cErr)
			}
			if closeErr != nil {
				return ExtractResult{}, closeErr
			}
			return ExtractResult{}, apperr.New(apperr.CodeCorruptedInput, "提取文件长度与头部声明不一致。", entry.Name)
		}

		entry.ExtractedPath = destPath
		entry.ExtractedSHA256 = hex.EncodeToString(outSHA.Sum(nil))
		extracted = append(extracted, entry)
	}

	manifestPath := filepath.Join(absOut, "updateapp-extract-manifest.json")
	result := ExtractResult{
		Inspection:   insp,
		OutputDir:    absOut,
		ImagesDir:    imagesDir,
		ManifestPath: manifestPath,
		Extracted:    extracted,
	}
	raw, err := json.MarshalIndent(result, "", "  ")
	if err != nil {
		return ExtractResult{}, err
	}
	if err := safepath.WriteFileInRoot(absOut, manifestPath, raw, 0o644); err != nil {
		return ExtractResult{}, apperr.Wrap(apperr.CodeStateSaveFailed, "无法保存华为提取清单。", manifestPath, err)
	}
	if onProgress != nil {
		onProgress(100, fmt.Sprintf("华为 UPDATE.APP 只读提取完成，共提取 %d 个文件", len(extracted)))
	}
	return result, nil
}

func findFirstMagic(f *os.File, fileSize int64) (int64, error) {
	scanLen := fileSize
	if scanLen > maxLeadingScan {
		scanLen = maxLeadingScan
	}
	if scanLen < fixedHeaderBytes {
		return 0, apperr.New(apperr.CodeUnsupportedFormat, "文件过小，不是有效的华为 UPDATE.APP 归档。", f.Name())
	}
	buf := make([]byte, scanLen)
	if _, err := f.ReadAt(buf, 0); err != nil && err != io.EOF {
		return 0, apperr.Wrap(apperr.CodeCorruptedInput, "读取 UPDATE.APP 文件头失败。", f.Name(), err)
	}
	magicBytes := []byte{0x55, 0xAA, 0x5A, 0xA5}
	// Little-endian 0x55AA5AA5 is bytes A5 5A AA 55.
	binary.LittleEndian.PutUint32(magicBytes, UpdateAppMagic)
	for off := 0; off <= len(buf)-fixedHeaderBytes; off++ {
		if buf[off] == magicBytes[0] && buf[off+1] == magicBytes[1] && buf[off+2] == magicBytes[2] && buf[off+3] == magicBytes[3] {
			return int64(off), nil
		}
	}
	return 0, apperr.New(apperr.CodeUnsupportedFormat, "未检测到华为 UPDATE.APP 魔数（0x55AA5AA5），不是有效的 UPDATE.APP 文件。", f.Name())
}

func parseEntries(ctx context.Context, f *os.File, fileSize, startOffset int64, hashAndVerify bool) ([]EntryInfo, error) {
	entries := make([]EntryInfo, 0)
	offset := startOffset
	var hdrBuf [fixedHeaderBytes]byte

	for offset+fixedHeaderBytes <= fileSize {
		select {
		case <-ctx.Done():
			return nil, apperr.Wrap(apperr.CodeTaskCancelled, "华为 UPDATE.APP 解析已取消。", f.Name(), ctx.Err())
		default:
		}
		if _, err := f.ReadAt(hdrBuf[:], offset); err != nil {
			return nil, apperr.Wrap(apperr.CodeCorruptedInput, "读取 UPDATE.APP 条目头失败。", f.Name(), err)
		}
		magic := binary.LittleEndian.Uint32(hdrBuf[0:4])
		if magic != UpdateAppMagic {
			// Skip trailing zero padding if any; stop if non-zero unexpected garbage after entries.
			if len(entries) > 0 && magic == 0 {
				offset += 4
				continue
			}
			break
		}

		hdrLen := binary.LittleEndian.Uint32(hdrBuf[4:8])
		if hdrLen < fixedHeaderBytes || hdrLen > maxHeaderBytes || offset+int64(hdrLen) > fileSize {
			return nil, apperr.New(apperr.CodeCorruptedInput, "UPDATE.APP 条目头部长度无效或越界。",
				fmt.Sprintf("offset=%d headerLen=%d fileSize=%d", offset, hdrLen, fileSize))
		}
		hwID := trimNullASCII(hdrBuf[12:20])
		fileSeq := binary.LittleEndian.Uint32(hdrBuf[20:24])
		dataSize := binary.LittleEndian.Uint32(hdrBuf[24:28])
		dateStr := trimNullASCII(hdrBuf[28:44])
		timeStr := trimNullASCII(hdrBuf[44:60])
		nameStr := trimNullASCII(hdrBuf[60:92])
		blockSize := binary.LittleEndian.Uint16(hdrBuf[94:96])
		if blockSize == 0 {
			blockSize = defaultChunkBytes
		}

		dataOffset := offset + int64(hdrLen)
		if dataOffset+int64(dataSize) > fileSize {
			return nil, apperr.New(apperr.CodeCorruptedInput, fmt.Sprintf("UPDATE.APP 条目 %s 数据超出文件末尾。", nameStr),
				fmt.Sprintf("dataOffset=%d dataSize=%d fileSize=%d", dataOffset, dataSize, fileSize))
		}
		if nameStr == "" {
			nameStr = fmt.Sprintf("ENTRY_%02d", len(entries)+1)
		}

		info := EntryInfo{
			Index:        len(entries),
			Name:         nameStr,
			HardwareID:   hwID,
			FileSequence: fileSeq,
			Date:         dateStr,
			Time:         timeStr,
			EntryOffset:  offset,
			HeaderBytes:  hdrLen,
			DataOffset:   dataOffset,
			DataBytes:    dataSize,
			BlockSize:    blockSize,
		}

		if hashAndVerify {
			crcTableBytes := int(hdrLen) - fixedHeaderBytes
			expectedChunks := 0
			if dataSize > 0 {
				expectedChunks = int((uint64(dataSize) + uint64(blockSize) - 1) / uint64(blockSize))
			}
			var crcTable []byte
			if expectedChunks > 0 && crcTableBytes >= expectedChunks*2 {
				crcTable = make([]byte, expectedChunks*2)
				if _, err := f.ReadAt(crcTable, offset+fixedHeaderBytes); err != nil {
					return nil, apperr.Wrap(apperr.CodeCorruptedInput, "读取 UPDATE.APP CRC16 校验表失败。", nameStr, err)
				}
				info.CRCChecked = true
				info.CRCMatched = true
			}

			chunkBuf := make([]byte, int(blockSize))
			hasher := sha256.New()
			sr := io.NewSectionReader(f, dataOffset, int64(dataSize))
			chunkIdx := 0
			for {
				n, rErr := io.ReadFull(sr, chunkBuf)
				if n > 0 {
					chunk := chunkBuf[:n]
					_, _ = hasher.Write(chunk)
					if info.CRCChecked && chunkIdx < expectedChunks {
						wantCRC := binary.LittleEndian.Uint16(crcTable[chunkIdx*2 : chunkIdx*2+2])
						if gotCRC := CRC16X25(chunk); gotCRC != wantCRC {
							info.CRCMatched = false
							info.BadCRCChunks++
						}
					}
					chunkIdx++
				}
				if rErr == io.EOF || rErr == io.ErrUnexpectedEOF {
					break
				}
				if rErr != nil {
					return nil, apperr.Wrap(apperr.CodeCorruptedInput, "流式校验 UPDATE.APP 数据失败。", nameStr, rErr)
				}
			}
			info.SHA256 = hex.EncodeToString(hasher.Sum(nil))
		}

		entries = append(entries, info)

		// Advance to the next 4-byte aligned entry boundary.
		nextOffset := dataOffset + int64(dataSize)
		if rem := nextOffset % 4; rem != 0 {
			nextOffset += 4 - rem
		}
		offset = nextOffset
	}

	if len(entries) == 0 {
		return nil, apperr.New(apperr.CodeUnsupportedFormat, "未在 UPDATE.APP 中解析出任何有效条目。", f.Name())
	}
	return entries, nil
}

func sha256File(ctx context.Context, f *os.File) (string, error) {
	if _, err := f.Seek(0, io.SeekStart); err != nil {
		return "", err
	}
	h := sha256.New()
	buf := make([]byte, 256<<10)
	for {
		select {
		case <-ctx.Done():
			return "", apperr.Wrap(apperr.CodeTaskCancelled, "文件摘要计算已取消。", f.Name(), ctx.Err())
		default:
		}
		n, err := f.Read(buf)
		if n > 0 {
			_, _ = h.Write(buf[:n])
		}
		if err == io.EOF {
			break
		}
		if err != nil {
			return "", err
		}
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

func trimNullASCII(b []byte) string {
	if idx := strings.IndexByte(string(b), 0); idx >= 0 {
		b = b[:idx]
	}
	return strings.TrimSpace(string(b))
}

func uniqueSafeImageName(rawName string, used map[string]int) string {
	var b strings.Builder
	for _, r := range strings.TrimSpace(rawName) {
		switch {
		case (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '_' || r == '-' || r == '.':
			b.WriteRune(r)
		default:
			b.WriteByte('_')
		}
	}
	stem := strings.Trim(b.String(), ".")
	if stem == "" {
		stem = "partition"
	}
	ext := ""
	if !strings.Contains(stem, ".") {
		ext = ".img"
	}
	baseStem := stem
	baseExt := ext
	if ext == "" {
		dot := strings.LastIndexByte(stem, '.')
		baseStem = stem[:dot]
		baseExt = stem[dot:]
	}
	switch strings.ToUpper(baseStem) {
	case "CON", "PRN", "AUX", "NUL",
		"COM1", "COM2", "COM3", "COM4", "COM5", "COM6", "COM7", "COM8", "COM9",
		"LPT1", "LPT2", "LPT3", "LPT4", "LPT5", "LPT6", "LPT7", "LPT8", "LPT9":
		baseStem = "_" + baseStem
	}
	candidate := baseStem + baseExt
	if used[strings.ToLower(candidate)] == 0 {
		used[strings.ToLower(candidate)] = 1
		return candidate
	}
	for suffix := 2; ; suffix++ {
		candidate = fmt.Sprintf("%s_%d%s", baseStem, suffix, baseExt)
		if used[strings.ToLower(candidate)] == 0 {
			used[strings.ToLower(candidate)] = 1
			return candidate
		}
	}
}
