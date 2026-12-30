package oppo

import (
	"bytes"
	"context"
	"crypto/aes"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"hash/crc32"
	"io"
	"math"
	"os"
	"path/filepath"
	"strings"

	"omniforge/internal/core/apperr"
	"omniforge/internal/core/safepath"
)

const (
	mtkHeaderSize     = 0x6C
	mtkEntrySize      = 0x60
	mtkHeaderMagicTag = "MMM\x01" // 4-byte signature in OmniForge/MTK footer header verification
)

type mtkHeader struct {
	ProjectName    string
	EntryCount     uint16
	HeaderSize     uint16
	EntryTableSize uint32
}

func candidateMTKProfiles(opts KeyOptions) ([]MTKKeyProfile, error) {
	k, iv, hasCustom, err := resolveCustomAESKey(opts)
	if err != nil {
		return nil, err
	}
	all := builtinMTKProfiles()
	if hasCustom {
		if len(iv) != aes.BlockSize {
			return nil, apperr.New(apperr.CodeInvalidPath, "联发科 OFP 自定义密钥需要同时提供 16 字节 AES IV。", "missing aes_iv_hex")
		}
		out := make([]MTKKeyProfile, 0, len(all))
		for _, p := range all {
			out = append(out, MTKKeyProfile{
				Name:       "custom-" + p.Name,
				ShuffleKey: p.ShuffleKey,
				AESKey:     k,
				AESIV:      iv,
			})
		}
		return out, nil
	}
	if prof := strings.TrimSpace(opts.Profile); prof != "" {
		for _, p := range all {
			if strings.EqualFold(p.Name, prof) {
				return []MTKKeyProfile{p}, nil
			}
		}
		return nil, apperr.New(apperr.CodeInvalidPath, fmt.Sprintf("未找到指定的联发科 OFP 密钥配置：%s", prof), prof)
	}
	return all, nil
}

func parseMTKFooterAndEntries(f *os.File, fileSize int64, opts KeyOptions) (*mtkHeader, []EntryInfo, MTKKeyProfile, error) {
	if fileSize < mtkHeaderSize+mtkEntrySize {
		return nil, nil, MTKKeyProfile{}, apperr.New(apperr.CodeUnsupportedFormat, "文件体积小于联发科 OFP 最小尾部长度。", "")
	}
	rawHdr := make([]byte, mtkHeaderSize)
	if _, err := f.ReadAt(rawHdr, fileSize-mtkHeaderSize); err != nil {
		return nil, nil, MTKKeyProfile{}, apperr.Wrap(apperr.CodeCorruptedInput, "读取联发科 OFP 尾部头失败。", "", err)
	}
	profiles, err := candidateMTKProfiles(opts)
	if err != nil {
		return nil, nil, MTKKeyProfile{}, err
	}
	for _, prof := range profiles {
		decHdr := MtkUnshuffle(prof.ShuffleKey, rawHdr)
		// Layout matching bkerler/oppo_decrypt ofp_mtk_decrypt.py (0x6C bytes):
		// [0:46]   project name (null-terminated ASCII)
		// [46:54]  unknown / tag (8 bytes)
		// [54:58]  magic tag ("MMM\x01" or reserved)
		// [58:60]  header_size (uint16 LE == 0x6C)
		// [60:62]  entry_count (uint16 LE)
		// [62:66]  entry_table_size (uint32 LE == entry_count * 0x60)
		hdrSize := binary.LittleEndian.Uint16(decHdr[58:60])
		entryCount := binary.LittleEndian.Uint16(decHdr[60:62])
		tableSize := binary.LittleEndian.Uint32(decHdr[62:66])
		if hdrSize != mtkHeaderSize || entryCount == 0 || entryCount > 512 {
			continue
		}
		if uint64(tableSize) != uint64(entryCount)*mtkEntrySize {
			continue
		}
		tableOff := fileSize - mtkHeaderSize - int64(tableSize)
		if tableOff < 0 {
			continue
		}
		rawTable := make([]byte, tableSize)
		if _, rErr := f.ReadAt(rawTable, tableOff); rErr != nil {
			continue
		}
		decTable := MtkUnshuffle(prof.ShuffleKey, rawTable)
		entries := make([]EntryInfo, 0, entryCount)
		valid := true
		for i := 0; i < int(entryCount); i++ {
			rec := decTable[i*mtkEntrySize : (i+1)*mtkEntrySize]
			// 0x60-byte entry record:
			// [0:32]  label / partition name (NUL-padded ASCII)
			// [32:40] start offset (uint64 LE)
			// [40:48] file length (uint64 LE)
			// [48:56] encrypt length (uint64 LE)
			// [56:88] filename (NUL-padded ASCII)
			// [88:96] crc (uint64 LE)
			label := strings.TrimSpace(string(bytes.TrimRight(rec[0:32], "\x00")))
			startOff := binary.LittleEndian.Uint64(rec[32:40])
			length := binary.LittleEndian.Uint64(rec[40:48])
			encLen := binary.LittleEndian.Uint64(rec[48:56])
			fname := strings.TrimSpace(string(bytes.TrimRight(rec[56:88], "\x00")))
			crcVal := binary.LittleEndian.Uint64(rec[88:96])
			if fname == "" {
				fname = label
			}
			if fname == "" || startOff > uint64(tableOff) || length > uint64(tableOff)-startOff || encLen > length ||
				startOff > math.MaxInt64 || length > math.MaxInt64 || encLen > math.MaxInt64 {
				valid = false
				break
			}
			rel, pErr := safeRelativeEntryPath(fname)
			if pErr != nil {
				valid = false
				break
			}
			entries = append(entries, EntryInfo{
				Section:       "MTK",
				Label:         label,
				Filename:      filepath.Base(rel),
				RelativePath:  filepath.ToSlash(rel),
				Offset:        int64(startOff),
				StoredSize:    int64(length),
				FileSize:      int64(length),
				EncryptLength: int64(encLen),
				CRC:           crcVal,
			})
		}
		if !valid || len(entries) == 0 {
			continue
		}
		proj := strings.TrimSpace(string(bytes.TrimRight(decHdr[0:46], "\x00")))
		return &mtkHeader{
			ProjectName:    proj,
			EntryCount:     entryCount,
			HeaderSize:     hdrSize,
			EntryTableSize: tableSize,
		}, entries, prof, nil
	}
	return nil, nil, MTKKeyProfile{}, apperr.New(apperr.CodeUnsupportedFormat, "未检测到有效的 OPPO 联发科 MTK OFP 尾部结构。", "")
}

// InspectOFPMTK inspects a MediaTek OFP archive strictly read-only.
func InspectOFPMTK(ctx context.Context, path string, opts KeyOptions) (*InspectResult, error) {
	cleanPath := filepath.Clean(path)
	containerHash, fileSize, err := sha256File(ctx, cleanPath)
	if err != nil {
		return nil, err
	}
	f, err := os.Open(cleanPath)
	if err != nil {
		return nil, apperr.Wrap(apperr.CodeFileNotFound, "无法打开联发科 OFP 文件。", cleanPath, err)
	}
	defer f.Close()

	hdr, entries, prof, err := parseMTKFooterAndEntries(f, fileSize, opts)
	if err != nil {
		return nil, err
	}
	hasSuperMap := false
	for _, e := range entries {
		if strings.EqualFold(filepath.Base(e.RelativePath), "super_map.csv.txt") {
			hasSuperMap = true
			break
		}
	}
	return &InspectResult{
		Format:          FormatOFPMTK,
		InputPath:       cleanPath,
		FileSize:        fileSize,
		ContainerSHA256: containerHash,
		KeyProfile:      prof.Name,
		ProjectName:     hdr.ProjectName,
		HasSuperMap:     hasSuperMap,
		Entries:         entries,
	}, nil
}

// UnpackOFPMTK streams every entry out of a MediaTek OFP archive into outDir/images/.
func UnpackOFPMTK(ctx context.Context, inputPath, outDir string, opts KeyOptions, progress ProgressFunc) (*UnpackManifest, error) {
	cleanIn := filepath.Clean(inputPath)
	cleanOut := filepath.Clean(outDir)
	if progress != nil {
		progress(5, "正在解析联发科 OFP 条目表")
	}
	containerHash, fileSize, err := sha256File(ctx, cleanIn)
	if err != nil {
		return nil, err
	}
	f, err := os.Open(cleanIn)
	if err != nil {
		return nil, apperr.Wrap(apperr.CodeFileNotFound, "无法打开联发科 OFP 文件。", cleanIn, err)
	}
	defer f.Close()

	hdr, entries, prof, err := parseMTKFooterAndEntries(f, fileSize, opts)
	if err != nil {
		return nil, err
	}
	if err := validateEntrySpans(ctx, entries, -1, "联发科 OFP"); err != nil {
		return nil, err
	}
	imagesDir := filepath.Join(cleanOut, "images")
	if err := os.MkdirAll(imagesDir, 0o755); err != nil {
		return nil, apperr.Wrap(apperr.CodeImageUnpackFailed, "无法创建输出目录。", imagesDir, err)
	}
	hasSuperMap := false
	seenRel := make(map[string]bool, len(entries))
	var totalBytes int64
	const maxExtractBytes int64 = 128 * 1024 * 1024 * 1024
	for i := range entries {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		e := &entries[i]
		if progress != nil {
			pct := 10 + 85*float64(i)/float64(max(1, len(entries)))
			progress(pct, fmt.Sprintf("正在解密提取联发科 OFP (%d/%d): %s", i+1, len(entries), e.RelativePath))
		}
		lowRel := strings.ToLower(e.RelativePath)
		if seenRel[lowRel] {
			return nil, apperr.New(apperr.CodeCorruptedInput, fmt.Sprintf("联发科 OFP 成员存在大小写冲突的重复路径：%s", e.RelativePath), e.RelativePath)
		}
		seenRel[lowRel] = true
		if totalBytes > maxExtractBytes-e.FileSize {
			return nil, apperr.New(apperr.CodeCorruptedInput, "联发科 OFP 解压总大小超过安全上限（128 GiB）。", e.RelativePath)
		}
		totalBytes += e.FileSize
		dest := filepath.Join(imagesDir, filepath.FromSlash(e.RelativePath))
		shaHex, md5Hex, sErr := streamDecryptEntry(ctx, f, e.Offset, e.FileSize, e.EncryptLength, prof.AESKey, prof.AESIV, imagesDir, dest)
		if sErr != nil {
			return nil, sErr
		}
		if e.CRC != 0 {
			gotCRC, cErr := crc32File(dest)
			if cErr != nil {
				return nil, cErr
			}
			if uint64(gotCRC) != e.CRC {
				return nil, apperr.New(apperr.CodeCorruptedInput, fmt.Sprintf("联发科 OFP 成员 %s CRC32 校验不匹配。", e.RelativePath), fmt.Sprintf("want=%#x got=%#x", e.CRC, gotCRC))
			}
		}
		e.ActualSHA256 = shaHex
		e.ActualMD5 = md5Hex
		e.ExtractedPath = dest
		if strings.EqualFold(filepath.Base(e.RelativePath), "super_map.csv.txt") {
			hasSuperMap = true
		}
	}

	manifestPath := filepath.Join(cleanOut, "ofp-manifest.json")
	// Omit built-in keys from disk; only custom user-supplied keys are written (0600; on Windows
	// Unix perm bits do not alter NTFS ACLs, so built-in profiles resolve by name at repack time).
	var persistKeyHex, persistIVHex, persistShufHex string
	if strings.HasPrefix(strings.ToLower(prof.Name), "custom-") || strings.EqualFold(prof.Name, "custom") {
		persistKeyHex = hex.EncodeToString(prof.AESKey)
		persistIVHex = hex.EncodeToString(prof.AESIV)
		persistShufHex = hex.EncodeToString(prof.ShuffleKey)
	}
	manifest := &UnpackManifest{
		SchemaVersion: 1,
		Format:        FormatOFPMTK,
		SourcePath:    cleanIn,
		SourceName:    filepath.Base(cleanIn),
		SourceSHA256:  containerHash,
		KeyProfile:    prof.Name,
		AESKeyHex:     persistKeyHex,
		AESIVHex:      persistIVHex,
		ShuffleKeyHex: persistShufHex,
		ProjectName:   hdr.ProjectName,
		ImagesDir:     imagesDir,
		ManifestPath:  manifestPath,
		HasSuperMap:   hasSuperMap,
		Entries:       entries,
	}
	raw, _ := json.MarshalIndent(manifest, "", "  ")
	if err := safepath.WriteFileInRoot(cleanOut, manifestPath, raw, 0o600); err != nil {
		return nil, apperr.Wrap(apperr.CodeStateSaveFailed, "无法保存联发科 OFP 解包清单。", manifestPath, err)
	}
	if progress != nil {
		progress(100, fmt.Sprintf("联发科 OFP 解包完成（共 %d 项）", len(entries)))
	}
	return manifest, nil
}

func crc32File(path string) (uint32, error) {
	f, err := os.Open(filepath.Clean(path))
	if err != nil {
		return 0, apperr.Wrap(apperr.CodeFileNotFound, "无法读取文件计算 CRC32。", path, err)
	}
	defer f.Close()
	h := crc32.NewIEEE()
	buf := make([]byte, streamBufSize)
	for {
		n, rErr := f.Read(buf)
		if n > 0 {
			_, _ = h.Write(buf[:n])
		}
		if rErr != nil {
			if rErr == io.EOF {
				break
			}
			return 0, apperr.Wrap(apperr.CodeCorruptedInput, "计算 CRC32 失败。", path, rErr)
		}
	}
	return h.Sum32(), nil
}

// WriteOFPMTK builds a valid MediaTek OFP container and performs automatic readback verification.
func WriteOFPMTK(ctx context.Context, projectName string, prof MTKKeyProfile, entries []EntryInfo, srcPaths []string, outPath string, progress ProgressFunc) (*RepackResult, error) {
	if len(entries) == 0 || len(entries) != len(srcPaths) {
		return nil, apperr.New(apperr.CodeInvalidPath, "回打包联发科 OFP 缺少有效的条目清单。", "")
	}
	cleanOut := filepath.Clean(outPath)
	if err := os.MkdirAll(filepath.Dir(cleanOut), 0o755); err != nil {
		return nil, apperr.Wrap(apperr.CodeImageRepackFailed, "无法创建输出目录。", cleanOut, err)
	}
	f, err := os.CreateTemp(filepath.Dir(cleanOut), ".ofp-mtk-repack-*.tmp")
	if err != nil {
		return nil, apperr.Wrap(apperr.CodeImageRepackFailed, "无法创建临时联发科 OFP 文件。", cleanOut, err)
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
	tablePlain := make([]byte, len(entries)*mtkEntrySize)
	var cursor int64
	for i, e := range entries {
		if progress != nil {
			pct := 10 + 70*float64(i)/float64(len(entries))
			progress(pct, fmt.Sprintf("正在加密写入联发科 OFP (%d/%d): %s", i+1, len(entries), e.RelativePath))
		}
		fCRC, cErr := crc32File(srcPaths[i])
		if cErr != nil {
			return nil, cErr
		}
		encLen := e.EncryptLength
		fSize, sSize, shaHex, md5Hex, wErr := streamEncryptEntry(ctx, srcPaths[i], f, encLen, 1, prof.AESKey, prof.AESIV)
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
		e.ActualMD5 = md5Hex
		e.CRC = uint64(fCRC)
		updated[i] = e

		rec := tablePlain[i*mtkEntrySize : (i+1)*mtkEntrySize]
		copy(rec[0:32], []byte(e.Label))
		binary.LittleEndian.PutUint64(rec[32:40], uint64(cursor))
		binary.LittleEndian.PutUint64(rec[40:48], uint64(fSize))
		binary.LittleEndian.PutUint64(rec[48:56], uint64(encLen))
		copy(rec[56:88], []byte(e.RelativePath))
		binary.LittleEndian.PutUint64(rec[88:96], uint64(fCRC))
		cursor += sSize
	}

	hdrPlain := make([]byte, mtkHeaderSize)
	copy(hdrPlain[0:46], []byte(projectName))
	copy(hdrPlain[54:58], []byte(mtkHeaderMagicTag))
	binary.LittleEndian.PutUint16(hdrPlain[58:60], uint16(mtkHeaderSize))
	binary.LittleEndian.PutUint16(hdrPlain[60:62], uint16(len(updated)))
	binary.LittleEndian.PutUint32(hdrPlain[62:66], uint32(len(tablePlain)))

	if _, err := f.Write(MtkShuffle(prof.ShuffleKey, tablePlain)); err != nil {
		return nil, apperr.Wrap(apperr.CodeImageRepackFailed, "写入联发科 OFP 条目表失败。", tmpPath, err)
	}
	if _, err := f.Write(MtkShuffle(prof.ShuffleKey, hdrPlain)); err != nil {
		return nil, apperr.Wrap(apperr.CodeImageRepackFailed, "写入联发科 OFP 尾部头失败。", tmpPath, err)
	}
	if err := f.Sync(); err != nil {
		return nil, apperr.Wrap(apperr.CodeImageRepackFailed, "刷盘临时联发科 OFP 失败。", tmpPath, err)
	}
	if err := f.Close(); err != nil {
		return nil, apperr.Wrap(apperr.CodeImageRepackFailed, "关闭临时联发科 OFP 失败。", tmpPath, err)
	}

	if progress != nil {
		progress(88, "正在对回打包联发科 OFP 执行回读校验")
	}
	insp, err := InspectOFPMTK(ctx, tmpPath, KeyOptions{
		AESKeyHex: hex.EncodeToString(prof.AESKey),
		AESIVHex:  hex.EncodeToString(prof.AESIV),
	})
	if err != nil {
		return nil, apperr.Wrap(apperr.CodeImageRepackFailed, "回打包联发科 OFP 回读校验失败。", tmpPath, err)
	}
	if len(insp.Entries) != len(updated) {
		return nil, apperr.New(apperr.CodeImageRepackFailed, "回打包联发科 OFP 条目数与预期不符。", "")
	}
	if err := os.Rename(tmpPath, cleanOut); err != nil {
		return nil, apperr.Wrap(apperr.CodeImageRepackFailed, "无法发布最终联发科 OFP 文件。", cleanOut, err)
	}
	committed = true
	if progress != nil {
		progress(100, "联发科 OFP 回打包并回读校验通过")
	}
	return &RepackResult{
		Format:         FormatOFPMTK,
		OutputPath:     cleanOut,
		OutputSize:     insp.FileSize,
		OutputSHA256:   insp.ContainerSHA256,
		KeyProfile:     prof.Name,
		EntriesWritten: len(updated),
		Verified:       true,
		Entries:        updated,
	}, nil
}

// RepackOFPMTKFromManifest repacks an unpacked MediaTek OFP directory into a new verified `.ofp`.
func RepackOFPMTKFromManifest(ctx context.Context, unpackedDir string, manifest *UnpackManifest, outDir, outName string, progress ProgressFunc) (*RepackResult, error) {
	var key, iv, shuf []byte
	if manifest.AESKeyHex != "" || manifest.AESIVHex != "" || manifest.ShuffleKeyHex != "" {
		var err error
		key, err = hex.DecodeString(manifest.AESKeyHex)
		if err != nil || len(key) == 0 {
			return nil, apperr.New(apperr.CodeCorruptedInput, "解包清单中缺少联发科 AES Key。", manifest.ManifestPath)
		}
		iv, err = hex.DecodeString(manifest.AESIVHex)
		if err != nil || len(iv) != aes.BlockSize {
			return nil, apperr.New(apperr.CodeCorruptedInput, "解包清单中缺少联发科 AES IV。", manifest.ManifestPath)
		}
		shuf, err = hex.DecodeString(manifest.ShuffleKeyHex)
		if err != nil || len(shuf) == 0 {
			return nil, apperr.New(apperr.CodeCorruptedInput, "解包清单中缺少联发科头部混淆密钥。", manifest.ManifestPath)
		}
	} else {
		for _, p := range builtinMTKProfiles() {
			if strings.EqualFold(p.Name, manifest.KeyProfile) {
				key, iv, shuf = p.AESKey, p.AESIV, p.ShuffleKey
				break
			}
		}
		if len(key) == 0 || len(iv) != aes.BlockSize || len(shuf) == 0 {
			return nil, apperr.New(apperr.CodeCorruptedInput, "解包清单中缺少有效的内置或自定义联发科密钥。", manifest.ManifestPath)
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
	outPath, err := resolveContainedOutputPath(outDir, outName, manifest.SourceName, "repacked-mtk", ".ofp")
	if err != nil {
		return nil, err
	}
	prof := MTKKeyProfile{Name: manifest.KeyProfile, ShuffleKey: shuf, AESKey: key, AESIV: iv}
	res, err := WriteOFPMTK(ctx, manifest.ProjectName, prof, manifest.Entries, srcPaths, outPath, progress)
	if err != nil {
		return nil, err
	}
	res.SourceDir = filepath.Clean(unpackedDir)
	return res, nil
}
