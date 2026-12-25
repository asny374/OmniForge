package oppo

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/aes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"omniforge/internal/core/apperr"
)

func isOZIPFile(f *os.File) bool {
	var magic [len(OZIPMagic)]byte
	if _, err := f.ReadAt(magic[:], 0); err != nil {
		return false
	}
	return string(magic[:]) == OZIPMagic
}

func candidateOZIPProfiles(opts KeyOptions) ([]OZIPKeyProfile, error) {
	k, _, hasCustom, err := resolveCustomAESKey(opts)
	if err != nil {
		return nil, err
	}
	if hasCustom {
		return []OZIPKeyProfile{{Name: "custom", Key: k}}, nil
	}
	all := builtinOZIPProfiles()
	if prof := strings.TrimSpace(opts.Profile); prof != "" {
		for _, p := range all {
			if strings.EqualFold(p.Name, prof) {
				return []OZIPKeyProfile{p}, nil
			}
		}
		return nil, apperr.New(apperr.CodeInvalidPath, fmt.Sprintf("未找到指定的 OZIP 密钥配置：%s", prof), prof)
	}
	return all, nil
}

func probeOZIPKey(f *os.File, fileSize int64, opts KeyOptions) (OZIPKeyProfile, error) {
	if fileSize < OZIPDataOffset+aes.BlockSize {
		return OZIPKeyProfile{}, apperr.New(apperr.CodeCorruptedInput, "OZIP 文件过小，缺少加密 ZIP 数据区。", "")
	}
	var firstBlock [aes.BlockSize]byte
	if _, err := f.ReadAt(firstBlock[:], OZIPDataOffset); err != nil {
		return OZIPKeyProfile{}, apperr.Wrap(apperr.CodeCorruptedInput, "读取 OZIP 首个加密块失败。", "", err)
	}
	profiles, err := candidateOZIPProfiles(opts)
	if err != nil {
		return OZIPKeyProfile{}, err
	}
	var dec [aes.BlockSize]byte
	for _, p := range profiles {
		blk, cErr := aes.NewCipher(p.Key)
		if cErr != nil {
			continue
		}
		blk.Decrypt(dec[:], firstBlock[:])
		// Valid decrypted ZIP starts with PK\x03\x04 (local file header) or PK\x05\x06 (empty zip).
		if bytes.HasPrefix(dec[:], []byte{'P', 'K', 0x03, 0x04}) || bytes.HasPrefix(dec[:], []byte{'P', 'K', 0x05, 0x06}) {
			return p, nil
		}
	}
	return OZIPKeyProfile{}, apperr.New(apperr.CodeCorruptedInput, "无法使用内置或指定密钥解密 OZIP（首个块解密后不是有效的 PKZIP 头），请提供匹配的 aes_key_hex。", "")
}

// InspectOZIP inspects an OPPO OZIP package strictly read-only.
func InspectOZIP(ctx context.Context, path string, opts KeyOptions) (*InspectResult, error) {
	cleanPath := filepath.Clean(path)
	containerHash, fileSize, err := sha256File(ctx, cleanPath)
	if err != nil {
		return nil, err
	}
	f, err := os.Open(cleanPath)
	if err != nil {
		return nil, apperr.Wrap(apperr.CodeFileNotFound, "无法打开 OZIP 文件。", cleanPath, err)
	}
	defer f.Close()
	if !isOZIPFile(f) {
		return nil, apperr.New(apperr.CodeUnsupportedFormat, "文件头部不是 OPPOENCRYPT! 标识，非标准 OZIP。", cleanPath)
	}
	prof, err := probeOZIPKey(f, fileSize, opts)
	if err != nil {
		return nil, err
	}
	zipName := strings.TrimSuffix(filepath.Base(cleanPath), filepath.Ext(cleanPath)) + ".zip"
	return &InspectResult{
		Format:          FormatOZIP,
		InputPath:       cleanPath,
		FileSize:        fileSize,
		ContainerSHA256: containerHash,
		KeyProfile:      prof.Name,
		Entries: []EntryInfo{
			{
				Section:      "OZIP",
				Label:        "decrypted_ota_zip",
				Filename:     zipName,
				RelativePath: zipName,
				Offset:       OZIPDataOffset,
				StoredSize:   fileSize - OZIPDataOffset,
				FileSize:     fileSize - OZIPDataOffset,
			},
		},
	}, nil
}

// UnpackOZIP streams AES-128-ECB chunk decryption of an OPPO OZIP file into a verified standard `.zip` archive.
func UnpackOZIP(ctx context.Context, inputPath, outDir string, opts KeyOptions, progress ProgressFunc) (*UnpackManifest, error) {
	cleanIn := filepath.Clean(inputPath)
	cleanOut := filepath.Clean(outDir)
	if progress != nil {
		progress(5, "正在校验 OZIP 头部并匹配解密密钥")
	}
	containerHash, fileSize, err := sha256File(ctx, cleanIn)
	if err != nil {
		return nil, err
	}
	f, err := os.Open(cleanIn)
	if err != nil {
		return nil, apperr.Wrap(apperr.CodeFileNotFound, "无法打开 OZIP 文件。", cleanIn, err)
	}
	defer f.Close()
	if !isOZIPFile(f) {
		return nil, apperr.New(apperr.CodeUnsupportedFormat, "文件不是有效的 OPPOENCRYPT! OZIP 固件。", cleanIn)
	}
	prof, err := probeOZIPKey(f, fileSize, opts)
	if err != nil {
		return nil, err
	}
	blk, err := aes.NewCipher(prof.Key)
	if err != nil {
		return nil, apperr.Wrap(apperr.CodeCorruptedInput, "初始化 OZIP AES-ECB 解密器失败。", "", err)
	}

	imagesDir := filepath.Join(cleanOut, "images")
	if err := os.MkdirAll(imagesDir, 0o755); err != nil {
		return nil, apperr.Wrap(apperr.CodeImageUnpackFailed, "无法创建 OZIP 输出目录。", imagesDir, err)
	}
	zipName := strings.TrimSuffix(filepath.Base(cleanIn), filepath.Ext(cleanIn)) + ".zip"
	zipOutPath := filepath.Join(imagesDir, zipName)
	outFile, err := os.OpenFile(zipOutPath, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o644)
	if err != nil {
		return nil, apperr.Wrap(apperr.CodeImageUnpackFailed, "无法创建解密后的 ZIP 输出文件。", zipOutPath, err)
	}
	ok := false
	defer func() {
		_ = outFile.Close()
		if !ok {
			_ = os.Remove(zipOutPath)
		}
	}()

	if _, err := f.Seek(OZIPDataOffset, io.SeekStart); err != nil {
		return nil, apperr.Wrap(apperr.CodeCorruptedInput, "定位 OZIP 数据区失败。", cleanIn, err)
	}

	stride := OZIPChunkEncryptedBytes + OZIPChunkPlainTailBytes
	encBuf := make([]byte, OZIPChunkEncryptedBytes)
	decBuf := make([]byte, OZIPChunkEncryptedBytes)
	tailBuf := make([]byte, OZIPChunkPlainTailBytes)
	hSHA := sha256.New()
	mw := io.MultiWriter(outFile, hSHA)

	totalPayload := fileSize - OZIPDataOffset
	var processed int64
	var outBytes int64
	for processed < totalPayload {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if progress != nil && totalPayload > 0 {
			pct := 10 + 75*float64(processed)/float64(totalPayload)
			progress(pct, "正在流式解密 OZIP 加密块")
		}
		rem := totalPayload - processed
		encWant := int64(OZIPChunkEncryptedBytes)
		if rem < encWant {
			encWant = rem
		}
		n, rErr := io.ReadFull(f, encBuf[:encWant])
		if rErr != nil && rErr != io.EOF && rErr != io.ErrUnexpectedEOF {
			return nil, apperr.Wrap(apperr.CodeCorruptedInput, "读取 OZIP 加密块失败。", cleanIn, rErr)
		}
		if n > 0 {
			aesECBTransform(blk, decBuf[:n], encBuf[:n], false)
			if _, wErr := mw.Write(decBuf[:n]); wErr != nil {
				return nil, apperr.Wrap(apperr.CodeImageUnpackFailed, "写入解密 ZIP 数据失败。", zipOutPath, wErr)
			}
			processed += int64(n)
			outBytes += int64(n)
		}
		if processed >= totalPayload {
			break
		}
		tailWant := int64(OZIPChunkPlainTailBytes)
		if totalPayload-processed < tailWant {
			tailWant = totalPayload - processed
		}
		tn, tErr := io.ReadFull(f, tailBuf[:tailWant])
		if tErr != nil && tErr != io.EOF && tErr != io.ErrUnexpectedEOF {
			return nil, apperr.Wrap(apperr.CodeCorruptedInput, "读取 OZIP 块尾明文段失败。", cleanIn, tErr)
		}
		if tn > 0 {
			if _, wErr := mw.Write(tailBuf[:tn]); wErr != nil {
				return nil, apperr.Wrap(apperr.CodeImageUnpackFailed, "写入解密 ZIP 尾段失败。", zipOutPath, wErr)
			}
			processed += int64(tn)
			outBytes += int64(tn)
		}
		_ = stride
	}
	if err := outFile.Close(); err != nil {
		return nil, apperr.Wrap(apperr.CodeImageUnpackFailed, "关闭解密 ZIP 文件失败。", zipOutPath, err)
	}

	// Verify decrypted output opens cleanly as a valid ZIP archive.
	if progress != nil {
		progress(90, "正在校验解密后的标准 ZIP 结构")
	}
	zr, zErr := zip.OpenReader(zipOutPath)
	if zErr != nil {
		return nil, apperr.Wrap(apperr.CodeCorruptedInput, "OZIP 解密完成但产物不是合法 ZIP 归档（密钥或分块格式不匹配）。", zipOutPath, zErr)
	}
	zipEntries := len(zr.File)
	_ = zr.Close()
	ok = true

	zipSHA := hex.EncodeToString(hSHA.Sum(nil))
	manifestPath := filepath.Join(cleanOut, "ozip-manifest.json")
	manifest := &UnpackManifest{
		SchemaVersion: 1,
		Format:        FormatOZIP,
		SourcePath:    cleanIn,
		SourceName:    filepath.Base(cleanIn),
		SourceSHA256:  containerHash,
		KeyProfile:    prof.Name,
		AESKeyHex:     hex.EncodeToString(prof.Key),
		ImagesDir:     imagesDir,
		ManifestPath:  manifestPath,
		Entries: []EntryInfo{
			{
				Section:       "OZIP",
				Label:         fmt.Sprintf("zip_entries=%d", zipEntries),
				Filename:      zipName,
				RelativePath:  zipName,
				Offset:        OZIPDataOffset,
				StoredSize:    totalPayload,
				FileSize:      outBytes,
				ActualSHA256:  zipSHA,
				ExtractedPath: zipOutPath,
			},
		},
	}
	raw, _ := json.MarshalIndent(manifest, "", "  ")
	if err := os.WriteFile(manifestPath, raw, 0o644); err != nil {
		return nil, apperr.Wrap(apperr.CodeStateSaveFailed, "无法保存 OZIP 解包清单。", manifestPath, err)
	}
	if progress != nil {
		progress(100, fmt.Sprintf("OZIP 解密完成（有效 ZIP，含 %d 个文件条目）", zipEntries))
	}
	return manifest, nil
}

// WriteOZIP encrypts a standard ZIP file into an OPPOENCRYPT! OZIP container (for test fixtures & validation).
func WriteOZIP(ctx context.Context, zipSrcPath string, prof OZIPKeyProfile, outPath string) error {
	blk, err := aes.NewCipher(prof.Key)
	if err != nil {
		return err
	}
	inFile, err := os.Open(filepath.Clean(zipSrcPath))
	if err != nil {
		return err
	}
	defer inFile.Close()
	if err := os.MkdirAll(filepath.Dir(filepath.Clean(outPath)), 0o755); err != nil {
		return err
	}
	outFile, err := os.OpenFile(filepath.Clean(outPath), os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o644)
	if err != nil {
		return err
	}
	defer outFile.Close()

	hdr := make([]byte, OZIPDataOffset)
	copy(hdr, []byte(OZIPMagic))
	if _, err := outFile.Write(hdr); err != nil {
		return err
	}
	plainBuf := make([]byte, OZIPChunkEncryptedBytes)
	encBuf := make([]byte, OZIPChunkEncryptedBytes)
	tailBuf := make([]byte, OZIPChunkPlainTailBytes)
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		n, rErr := io.ReadFull(inFile, plainBuf)
		if n > 0 {
			aesECBTransform(blk, encBuf[:n], plainBuf[:n], true)
			if _, wErr := outFile.Write(encBuf[:n]); wErr != nil {
				return wErr
			}
		}
		if rErr == io.EOF || rErr == io.ErrUnexpectedEOF {
			break
		}
		if rErr != nil {
			return rErr
		}
		tn, tErr := io.ReadFull(inFile, tailBuf)
		if tn > 0 {
			if _, wErr := outFile.Write(tailBuf[:tn]); wErr != nil {
				return wErr
			}
		}
		if tErr == io.EOF || tErr == io.ErrUnexpectedEOF {
			break
		}
		if tErr != nil {
			return tErr
		}
	}
	return nil
}
