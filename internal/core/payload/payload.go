package payload

import (
	"archive/zip"
	"bytes"
	"compress/bzip2"
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"omniforge/internal/core/apperr"
	"omniforge/internal/core/sysinfo"
)

const (
	PayloadMagic    = "CrAU"
	PayloadVersion2 = 2
	// Explicit honest disclosure required by Spec Section 9 & Section 11 item 1.
	SigningLimitationNotice = "仅作 payload.bin 结构生成（无厂商 release-key 签名）；官方 Recovery 与系统更新器不会接受未签名的修改版 OTA，不可宣称为官方可刷 OTA 包。"
)

// PartitionSummary describes one partition inside a payload.bin manifest.
type PartitionSummary struct {
	Name           string   `json:"name"`
	SizeBytes      uint64   `json:"sizeBytes"`
	OpCount        int      `json:"opCount"`
	Codecs         []string `json:"codecs"`
	DeclaredSHA256 string   `json:"declaredSha256,omitempty"`
}

// PayloadInspection summarizes read-only inspection of a payload.bin or OTA ZIP containing payload.bin.
type PayloadInspection struct {
	InputPath                string                    `json:"inputPath"`
	ContainerKind            string                    `json:"containerKind"` // payload_bin | ota_zip
	FileSize                 int64                     `json:"fileSize"`
	ManifestSHA256           string                    `json:"manifestSha256,omitempty"`
	FormatVersion            uint64                    `json:"formatVersion"`
	BlockSize                uint32                    `json:"blockSize"`
	MinorVersion             uint32                    `json:"minorVersion"`
	PartialUpdate            bool                      `json:"partialUpdate,omitempty"`
	IsIncremental            bool                      `json:"isIncremental"`
	IncrementalReasons       []string                  `json:"incrementalReasons,omitempty"`
	IncrementalNotice        string                    `json:"incrementalNotice,omitempty"`
	OldPartitionCount        int                       `json:"oldPartitionCount,omitempty"`
	DeltaOpCount             int                       `json:"deltaOpCount,omitempty"`
	DeltaOpTypes             []string                  `json:"deltaOpTypes,omitempty"`
	SecurityPatchLevel       string                    `json:"securityPatchLevel"`
	HasMetadataSignature     bool                      `json:"hasMetadataSignature"`
	HasPayloadSignature      bool                      `json:"hasPayloadSignature"`
	DynamicPartitionMetadata *DynamicPartitionMetadata `json:"dynamicPartitionMetadata,omitempty"`
	Partitions               []PartitionSummary        `json:"partitions"`
	TotalExtractedBytes      uint64                    `json:"totalExtractedBytes"`
}

// ExtractOptions controls partition extraction concurrency, XZ decoder strategy, delta base dir, and checkpoint callbacks.
type ExtractOptions struct {
	Workers          int                        `json:"workers,omitempty"`
	XZToolPath       string                     `json:"xzToolPath,omitempty"`       // Optional external native xz.exe accelerator
	AllowIncremental bool                               `json:"allowIncremental,omitempty"` // Allow continuing after explicit user confirmation on delta payloads
	BaseImagesDir    string                             `json:"baseImagesDir,omitempty"`    // Optional directory of baseline <part>.img files for SOURCE_COPY delta merge (N5)
	OnPartitionDone  func(p ExtractedPartition)         `json:"-"`                          // Optional per-partition completion hook for resumable checkpoints
	OnByteProgress   func(processed, total int64)       `json:"-"`                          // Optional cumulative byte progress hook (REQ-12 MB/s & ETA)
}

// ExtractedPartition summarizes one extracted and SHA-256 verified partition image.
type ExtractedPartition struct {
	Name           string   `json:"name"`
	OutputPath     string   `json:"outputPath"`
	SizeBytes      int64    `json:"sizeBytes"`
	DeclaredSHA256 string   `json:"declaredSha256,omitempty"`
	ActualSHA256   string   `json:"actualSha256"`
	Verified       bool     `json:"verified"`
	DeltaOpsSkipped int     `json:"deltaOpsSkipped,omitempty"`
	Warnings       []string `json:"warnings,omitempty"`
	ElapsedMs      int64    `json:"elapsedMs"`
	ThroughputMBs  float64  `json:"throughputMbs"`
}

// ExtractReport summarizes a completed payload.bin partition extraction run.
type ExtractReport struct {
	InputPath         string               `json:"inputPath"`
	ContainerKind     string               `json:"containerKind"`
	OutputDir         string               `json:"outputDir"`
	XZDecoderMode     string               `json:"xzDecoderMode"` // pure_go | external_xz
	Workers           int                  `json:"workers"`
	Partitions        []ExtractedPartition `json:"partitions"`
	TotalBytes        int64                `json:"totalBytes"`
	ElapsedMs         int64                `json:"elapsedMs"`
	OverallThroughput float64              `json:"overallThroughputMbs"`
	Warnings          []string             `json:"warnings,omitempty"`
	ReportJSONPath    string               `json:"reportJsonPath,omitempty"`
	ReportMDPath      string               `json:"reportMdPath,omitempty"`
	CompletedAt       string               `json:"completedAt"`
}

// StructuralBuildResult summarizes a generated structural payload.bin (Spec Section 9 & Section 11 item 1).
type StructuralBuildResult struct {
	OutputPath        string             `json:"outputPath"`
	OutputSize        int64              `json:"outputSize"`
	OutputSHA256      string             `json:"outputSha256"`
	BlockSize         uint32             `json:"blockSize"`
	PartitionCount    int                `json:"partitionCount"`
	Partitions        []PartitionSummary `json:"partitions"`
	SignedByVendorKey bool               `json:"signedByVendorKey"`
	SigningLimitation string             `json:"signingLimitation"`
	Verified          bool               `json:"verified"`
	ReportJSONPath    string             `json:"reportJsonPath,omitempty"`
	CompletedAt       string             `json:"completedAt"`
}

// ProgressFunc reports percentage (0–100) and human-readable status text.
type ProgressFunc func(percent float64, message string)

type payloadSource struct {
	ra            io.ReaderAt
	size          int64
	containerKind string
	closeFn       func() error
}

func (s *payloadSource) Close() error {
	if s.closeFn != nil {
		return s.closeFn()
	}
	return nil
}

// openPayloadSource opens either a raw `payload.bin` or a `STORE`-mode `payload.bin` inside an OTA `.zip`
// with zero temporary copy (strictly read-only).
func openPayloadSource(path string) (*payloadSource, error) {
	cleanPath := filepath.Clean(path)
	f, err := os.Open(cleanPath)
	if err != nil {
		return nil, sysinfo.FormatSourceIOError("打开 payload.bin / OTA 压缩包", cleanPath, err)
	}
	st, err := f.Stat()
	if err != nil || st.IsDir() {
		_ = f.Close()
		return nil, apperr.New(apperr.CodeInvalidPath, "请选择合法的 payload.bin 或含 payload.bin 的 OTA .zip 文件。", cleanPath)
	}
	var magic [4]byte
	if _, err := f.ReadAt(magic[:], 0); err != nil {
		_ = f.Close()
		return nil, apperr.Wrap(apperr.CodeCorruptedInput, "读取文件头魔数失败。", cleanPath, err)
	}
	if string(magic[:]) == PayloadMagic {
		return &payloadSource{
			ra:            f,
			size:          st.Size(),
			containerKind: "payload_bin",
			closeFn:       f.Close,
		}, nil
	}
	if bytes.Equal(magic[:2], []byte{'P', 'K'}) {
		zr, zErr := zip.NewReader(f, st.Size())
		if zErr != nil {
			_ = f.Close()
			return nil, apperr.Wrap(apperr.CodeCorruptedInput, "无法解析 OTA ZIP 归档。", cleanPath, zErr)
		}
		for _, entry := range zr.File {
			if strings.EqualFold(filepath.Base(entry.Name), "payload.bin") {
				if entry.Method != zip.Store {
					_ = f.Close()
					return nil, apperr.New(apperr.CodeUnsupportedFormat, "该 ZIP 内的 payload.bin 采用了压缩存储（非 Android OTA 标准 STORE 模式），请先解压出 payload.bin 后再提取。", cleanPath)
				}
				dataOff, dErr := entry.DataOffset()
				if dErr != nil {
					_ = f.Close()
					return nil, apperr.Wrap(apperr.CodeCorruptedInput, "无法定位 ZIP 内 payload.bin 数据偏移。", cleanPath, dErr)
				}
				if entry.UncompressedSize64 > math.MaxInt64 || dataOff < 0 || dataOff > st.Size() || int64(entry.UncompressedSize64) > st.Size()-dataOff {
					_ = f.Close()
					return nil, apperr.New(apperr.CodeCorruptedInput, "ZIP 内 payload.bin 偏移或大小越界。", cleanPath)
				}
				entrySize := int64(entry.UncompressedSize64)
				sr := io.NewSectionReader(f, dataOff, entrySize)
				return &payloadSource{
					ra:            sr,
					size:          entrySize,
					containerKind: "ota_zip",
					closeFn:       f.Close,
				}, nil
			}
		}
		_ = f.Close()
		return nil, apperr.New(apperr.CodeUnsupportedFormat, "所选 ZIP 包中未发现 payload.bin 文件。", cleanPath)
	}
	_ = f.Close()
	return nil, apperr.New(apperr.CodeUnsupportedFormat, "文件不是有效的 A/B OTA payload.bin（缺少 CrAU 魔数）或 OTA ZIP。", cleanPath)
}

type parsedHeader struct {
	formatVersion         uint64
	manifestSize          uint64
	manifestSHA256        string
	metadataSignatureSize uint32
	dataOffset            int64
	manifest              *DeltaArchiveManifest
}

func parsePayloadHeader(src *payloadSource) (*parsedHeader, error) {
	if src.size < 24 {
		return nil, apperr.New(apperr.CodeCorruptedInput, "payload.bin 文件过小，缺少标准 24 字节头部。", "")
	}
	var hdr [24]byte
	if _, err := src.ra.ReadAt(hdr[:], 0); err != nil {
		return nil, apperr.Wrap(apperr.CodeCorruptedInput, "读取 payload.bin 头部失败。", "", err)
	}
	if string(hdr[0:4]) != PayloadMagic {
		return nil, apperr.New(apperr.CodeUnsupportedFormat, "payload.bin 魔数不是 CrAU。", "")
	}
	ver := binary.BigEndian.Uint64(hdr[4:12])
	if ver != PayloadVersion2 {
		return nil, apperr.New(apperr.CodeUnsupportedFormat, fmt.Sprintf("不支持的 payload.bin 格式版本 v%d（仅支持 AOSP v2）。", ver), "")
	}
	manifestSize := binary.BigEndian.Uint64(hdr[12:20])
	metaSigSize := binary.BigEndian.Uint32(hdr[20:24])
	if manifestSize == 0 || manifestSize > 128<<20 || int64(24+manifestSize+uint64(metaSigSize)) > src.size {
		return nil, apperr.New(apperr.CodeCorruptedInput, "payload.bin 清单长度或签名长度越界。", fmt.Sprintf("manifest=%d sig=%d size=%d", manifestSize, metaSigSize, src.size))
	}
	manifestRaw := make([]byte, manifestSize)
	if _, err := src.ra.ReadAt(manifestRaw, 24); err != nil {
		return nil, apperr.Wrap(apperr.CodeCorruptedInput, "读取 payload.bin DeltaArchiveManifest 失败。", "", err)
	}
	manifest, err := UnmarshalManifest(manifestRaw)
	if err != nil {
		return nil, err
	}
	if len(manifest.Partitions) > 256 {
		return nil, apperr.New(apperr.CodeCorruptedInput, fmt.Sprintf("payload.bin 分区条目数过多：%d（上限 256）。", len(manifest.Partitions)), "")
	}
	totalOps := 0
	for _, pu := range manifest.Partitions {
		totalOps += len(pu.Operations)
		if totalOps > 500_000 {
			return nil, apperr.New(apperr.CodeCorruptedInput, "payload.bin 操作条目总数超过安全上限（500000）。", pu.PartitionName)
		}
	}
	manifestSum := sha256.Sum256(manifestRaw)
	return &parsedHeader{
		formatVersion:         ver,
		manifestSize:          manifestSize,
		manifestSHA256:        hex.EncodeToString(manifestSum[:]),
		metadataSignatureSize: metaSigSize,
		dataOffset:            int64(24 + manifestSize + uint64(metaSigSize)),
		manifest:              manifest,
	}, nil
}

type incrementalAnalysis struct {
	IsIncremental     bool
	Reasons           []string
	Notice            string
	OldPartitionCount int
	DeltaOpCount      int
	DeltaOpTypes      []string
}

func analyzeIncrementalManifest(m *DeltaArchiveManifest) incrementalAnalysis {
	if m == nil {
		return incrementalAnalysis{}
	}
	var reasons []string
	if m.MinorVersion > 0 {
		reasons = append(reasons, fmt.Sprintf("manifest.minor_version = %d（全量包应为 0，> 0 表示 AOSP 增量/差分格式）", m.MinorVersion))
	}
	var oldParts []string
	deltaOpSet := make(map[string]bool)
	deltaOpCount := 0
	for _, pu := range m.Partitions {
		if pu.OldPartitionInfo != nil && (pu.OldPartitionInfo.Size > 0 || len(pu.OldPartitionInfo.Hash) > 0) {
			oldParts = append(oldParts, pu.PartitionName)
		}
		for _, op := range pu.Operations {
			if IsDeltaOpType(op.Type) {
				deltaOpCount++
				deltaOpSet[OpTypeName(op.Type)] = true
			}
		}
	}
	if len(oldParts) > 0 {
		preview := oldParts
		suffix := ""
		if len(preview) > 6 {
			preview = preview[:6]
			suffix = fmt.Sprintf(" 等共 %d 个分区", len(oldParts))
		}
		reasons = append(reasons, fmt.Sprintf("partition.old_partition_info 非空（依赖原厂基线分区：%s%s）", strings.Join(preview, ", "), suffix))
	}
	deltaTypes := make([]string, 0, len(deltaOpSet))
	for k := range deltaOpSet {
		deltaTypes = append(deltaTypes, k)
	}
	sort.Strings(deltaTypes)
	if deltaOpCount > 0 {
		reasons = append(reasons, fmt.Sprintf("operations 包含差分操作（%s，共 %d 个操作）", strings.Join(deltaTypes, ", "), deltaOpCount))
	}
	// N5 fix: partial_update=true alone does NOT mean incremental/delta (e.g. full partial-partition OTA);
	// only attach it as supplementary info when real delta evidence exists!
	if len(reasons) == 0 {
		return incrementalAnalysis{}
	}
	if m.PartialUpdate {
		reasons = append(reasons, "manifest.partial_update = true（附带信息：清单标记为部分分区更新）")
	}
	return incrementalAnalysis{
		IsIncremental:     true,
		Reasons:           reasons,
		Notice:            "检测到增量/差分 OTA payload.bin：合并与提取结果不保证完整，建议更换全量包；如坚持继续，可继续执行原有流程（不完整风险由使用方自行评估）。",
		OldPartitionCount: len(oldParts),
		DeltaOpCount:      deltaOpCount,
		DeltaOpTypes:      deltaTypes,
	}
}

// Inspect reads metadata and partition清单 from a payload.bin or OTA ZIP strictly read-only.
func Inspect(ctx context.Context, path string) (*PayloadInspection, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	src, err := openPayloadSource(path)
	if err != nil {
		return nil, err
	}
	defer src.Close()

	ph, err := parsePayloadHeader(src)
	if err != nil {
		return nil, err
	}
	m := ph.manifest
	inc := analyzeIncrementalManifest(m)
	parts := make([]PartitionSummary, 0, len(m.Partitions))
	var totalBytes uint64
	for _, pu := range m.Partitions {
		codecSet := make(map[string]struct{})
		for _, op := range pu.Operations {
			codecSet[OpTypeName(op.Type)] = struct{}{}
		}
		codecs := make([]string, 0, len(codecSet))
		for c := range codecSet {
			codecs = append(codecs, c)
		}
		sort.Strings(codecs)
		var sz uint64
		var hashHex string
		if pu.NewPartitionInfo != nil {
			sz = pu.NewPartitionInfo.Size
			if len(pu.NewPartitionInfo.Hash) > 0 {
				hashHex = hex.EncodeToString(pu.NewPartitionInfo.Hash)
			}
		}
		totalBytes += sz
		parts = append(parts, PartitionSummary{
			Name:           pu.PartitionName,
			SizeBytes:      sz,
			OpCount:        len(pu.Operations),
			Codecs:         codecs,
			DeclaredSHA256: hashHex,
		})
	}
	patch := m.SecurityPatchLevel
	if patch == "" {
		patch = "未读到"
	}
	return &PayloadInspection{
		InputPath:                filepath.Clean(path),
		ContainerKind:            src.containerKind,
		FileSize:                 src.size,
		ManifestSHA256:           ph.manifestSHA256,
		FormatVersion:            ph.formatVersion,
		BlockSize:                m.BlockSize,
		MinorVersion:             m.MinorVersion,
		PartialUpdate:            m.PartialUpdate,
		IsIncremental:            inc.IsIncremental,
		IncrementalReasons:       inc.Reasons,
		IncrementalNotice:        inc.Notice,
		OldPartitionCount:        inc.OldPartitionCount,
		DeltaOpCount:             inc.DeltaOpCount,
		DeltaOpTypes:             inc.DeltaOpTypes,
		SecurityPatchLevel:       patch,
		HasMetadataSignature:     ph.metadataSignatureSize > 0,
		HasPayloadSignature:      m.SignaturesSize > 0,
		DynamicPartitionMetadata: m.DynamicPartitionMetadata,
		Partitions:               parts,
		TotalExtractedBytes:      totalBytes,
	}, nil
}

// ExtractPartitions extracts selected (or all, when partitionNames is empty) partitions from payload.bin / OTA ZIP
// concurrently with bounded memory, verifying operation SHA-256 and final partition SHA-256 against the manifest.
func ExtractPartitions(ctx context.Context, inputPath string, partitionNames []string, outDir string, opts ExtractOptions, progress ProgressFunc) (*ExtractReport, error) {
	started := time.Now()
	src, err := openPayloadSource(inputPath)
	if err != nil {
		return nil, err
	}
	defer src.Close()

	ph, err := parsePayloadHeader(src)
	if err != nil {
		return nil, err
	}
	inc := analyzeIncrementalManifest(ph.manifest)
	if inc.IsIncremental && !opts.AllowIncremental {
		return nil, apperr.New(apperr.CodeUnsupportedFormat, fmt.Sprintf("检测到增量/差分 OTA（%s），提取结果不保证完整，建议更换全量包；如确认坚持继续请开启允许增量继续选项。", strings.Join(inc.Reasons, "；")), inputPath)
	}

	wantSet := make(map[string]struct{}, len(partitionNames))
	for _, n := range partitionNames {
		if trimmed := strings.TrimSpace(n); trimmed != "" {
			wantSet[strings.ToLower(trimmed)] = struct{}{}
		}
	}
	selected := make([]PartitionUpdate, 0, len(ph.manifest.Partitions))
	for _, pu := range ph.manifest.Partitions {
		if len(wantSet) > 0 {
			if _, ok := wantSet[strings.ToLower(pu.PartitionName)]; !ok {
				continue
			}
		}
		selected = append(selected, pu)
	}
	if len(selected) == 0 {
		return nil, apperr.New(apperr.CodeInvalidPath, "未匹配到任何可提取的 payload.bin 分区。", "")
	}

	safeNames := make([]string, len(selected))
	seenNames := make(map[string]string, len(selected))
	for i, pu := range selected {
		sn, sErr := sanitizePartitionFilename(pu.PartitionName)
		if sErr != nil {
			return nil, sErr
		}
		key := strings.ToLower(sn)
		if prev, dup := seenNames[key]; dup {
			return nil, apperr.New(apperr.CodeInvalidPath, fmt.Sprintf("检测到分区输出文件名冲突（%s 与 %s 映射到相同文件 %s.img）。", prev, pu.PartitionName, sn), pu.PartitionName)
		}
		seenNames[key] = pu.PartitionName
		safeNames[i] = sn
	}

	cleanOut := filepath.Clean(outDir)
	estimatedBytes, err := estimateSelectedPayloadBytes(selected, ph.manifest.BlockSize)
	if err != nil {
		return nil, err
	}
	if err := sysinfo.CheckRequiredDiskSpace(cleanOut, estimatedBytes, "提取 payload.bin 分区"); err != nil {
		return nil, err
	}
	imagesDir := filepath.Join(cleanOut, "images")
	if err := os.MkdirAll(imagesDir, 0o755); err != nil {
		return nil, apperr.Wrap(apperr.CodeImageUnpackFailed, "无法创建 payload 提取输出目录。", imagesDir, err)
	}
	budget := newPayloadWriteBudget(maxTotalPayloadExtractBytes)

	workers := opts.Workers
	if workers <= 0 {
		workers = runtime.NumCPU()
		if workers > 4 {
			workers = 4
		}
		if workers < 1 {
			workers = 1
		}
	}
	if workers > len(selected) {
		workers = len(selected)
	}

	xzMode := "pure_go"
	xzBin := strings.TrimSpace(opts.XZToolPath)
	if xzBin != "" {
		if st, sErr := os.Stat(xzBin); sErr == nil && !st.IsDir() {
			xzMode = "external_xz"
		} else {
			xzBin = ""
		}
	}

	if progress != nil {
		progress(5, fmt.Sprintf("开始提取 %d 个分区（并发 %d，XZ 解码器：%s）", len(selected), workers, xzMode))
	}

	var totalExpectedBytes int64
	for _, pu := range selected {
		totalExpectedBytes += int64(pu.NewPartitionInfo.Size)
	}
	var extractedBytes atomic.Int64

	results := make([]ExtractedPartition, len(selected))
	var completedCount atomic.Int32
	var callbackMu sync.Mutex
	var firstErr error
	var errOnce sync.Once
	runCtx, cancel := context.WithCancel(ctx)
	defer cancel()

	jobs := make(chan int, len(selected))
	for i := range selected {
		jobs <- i
	}
	close(jobs)

	var wg sync.WaitGroup
	for w := 0; w < workers; w++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for idx := range jobs {
				if runCtx.Err() != nil {
					return
				}
				pu := selected[idx]
				res, eErr := extractSinglePartition(runCtx, src.ra, src.size, ph.dataOffset, int64(ph.manifest.BlockSize), pu, safeNames[idx], imagesDir, xzBin, opts.BaseImagesDir, budget, opts.AllowIncremental)
				if eErr != nil {
					errOnce.Do(func() {
						firstErr = eErr
						cancel()
					})
					return
				}
				results[idx] = res
				done := completedCount.Add(1)
				doneBytes := extractedBytes.Add(res.SizeBytes)
				if opts.OnPartitionDone != nil || opts.OnByteProgress != nil || progress != nil {
					callbackMu.Lock()
					if opts.OnByteProgress != nil {
						opts.OnByteProgress(doneBytes, totalExpectedBytes)
					}
					if opts.OnPartitionDone != nil {
						opts.OnPartitionDone(res)
					}
					if progress != nil {
						pct := 5 + 90*float64(done)/float64(len(selected))
						status := "SHA-256 校验通过"
						if !res.Verified {
							status = "清单未声明 SHA-256，已跳过哈希比对"
						}
						progress(pct, fmt.Sprintf("已完成 (%d/%d): %s.img（%s）", done, len(selected), pu.PartitionName, status))
					}
					callbackMu.Unlock()
				}
			}
		}()
	}
	wg.Wait()
	if firstErr != nil {
		return nil, firstErr
	}

	var totalBytes int64
	var warnings []string
	if inc.IsIncremental {
		warnings = append(warnings, fmt.Sprintf("增量/差分包按用户确认继续提取（判断依据：%s），结果不保证完整。", strings.Join(inc.Reasons, "；")))
	}
	for _, r := range results {
		totalBytes += r.SizeBytes
		warnings = append(warnings, r.Warnings...)
	}
	elapsed := time.Since(started)
	overallMBs := 0.0
	if elapsed > 0 {
		overallMBs = (float64(totalBytes) / (1024 * 1024)) / elapsed.Seconds()
	}
	report := &ExtractReport{
		InputPath:         filepath.Clean(inputPath),
		ContainerKind:     src.containerKind,
		OutputDir:         cleanOut,
		XZDecoderMode:     xzMode,
		Workers:           workers,
		Partitions:        results,
		TotalBytes:        totalBytes,
		ElapsedMs:         elapsed.Milliseconds(),
		OverallThroughput: overallMBs,
		Warnings:          warnings,
		CompletedAt:       time.Now().Format(time.RFC3339),
	}
	jsonPath := filepath.Join(cleanOut, "payload-extract-report.json")
	mdPath := filepath.Join(cleanOut, "payload-extract-report.md")
	report.ReportJSONPath = jsonPath
	report.ReportMDPath = mdPath
	if raw, jErr := json.MarshalIndent(report, "", "  "); jErr == nil {
		_ = os.WriteFile(jsonPath, raw, 0o644)
	}
	_ = os.WriteFile(mdPath, []byte(renderExtractMarkdown(report)), 0o644)
	if progress != nil {
		progress(100, fmt.Sprintf("payload.bin 提取完成（%d 个分区，平均 %.1f MB/s）", len(results), overallMBs))
	}
	return report, nil
}

func isWindowsReservedPartitionName(name string) bool {
	trimmed := strings.TrimRight(name, " .")
	base := trimmed
	if dot := strings.IndexByte(base, '.'); dot >= 0 {
		base = base[:dot]
	}
	switch strings.ToUpper(base) {
	case "CON", "PRN", "AUX", "NUL",
		"COM1", "COM2", "COM3", "COM4", "COM5", "COM6", "COM7", "COM8", "COM9",
		"LPT1", "LPT2", "LPT3", "LPT4", "LPT5", "LPT6", "LPT7", "LPT8", "LPT9":
		return true
	default:
		return false
	}
}

func sanitizePartitionFilename(raw string) (string, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return "", apperr.New(apperr.CodeCorruptedInput, "payload.bin 分区名为空。", "")
	}
	safeName := strings.NewReplacer("/", "_", "\\", "_", "..", "_", ":", "_", "<", "_", ">", "_", "|", "_", "?", "_", "*", "_", "\"", "_").Replace(trimmed)
	safeName = strings.TrimRight(safeName, " .")
	if safeName == "" || safeName == "." || safeName == ".." {
		return "", apperr.New(apperr.CodeInvalidPath, "payload.bin 分区名非法。", raw)
	}
	for _, r := range safeName {
		if r < 0x20 || r == 0x7f {
			return "", apperr.New(apperr.CodeInvalidPath, "payload.bin 分区名包含非法控制字符。", raw)
		}
	}
	if isWindowsReservedPartitionName(safeName) {
		return "", apperr.New(apperr.CodeInvalidPath, fmt.Sprintf("payload.bin 分区名 %q 命中 Windows 保留设备名，已拦截。", raw), raw)
	}
	fileName := safeName + ".img"
	if filepath.Base(fileName) != fileName || !filepath.IsLocal(fileName) {
		return "", apperr.New(apperr.CodeInvalidPath, "payload.bin 分区输出文件名不是合法的本地文件名。", raw)
	}
	return safeName, nil
}

func validateExtentBounds(ext Extent, blockSize, declaredSize int64, budget *payloadWriteBudget) error {
	if blockSize <= 0 {
		return apperr.New(apperr.CodeCorruptedInput, "payload.bin 块大小无效。", "")
	}
	bs := uint64(blockSize)
	maxBlocksInt64 := uint64(math.MaxInt64) / bs
	if ext.StartBlock > maxBlocksInt64 || ext.NumBlocks > maxBlocksInt64 || ext.StartBlock > math.MaxUint64-ext.NumBlocks {
		return apperr.New(apperr.CodeCorruptedInput, "payload.bin 分区操作区段偏移或长度溢出。", fmt.Sprintf("start=%d num=%d bs=%d", ext.StartBlock, ext.NumBlocks, blockSize))
	}
	endBlock := ext.StartBlock + ext.NumBlocks
	if endBlock > maxBlocksInt64 {
		return apperr.New(apperr.CodeCorruptedInput, "payload.bin 分区操作区段结束偏移溢出。", fmt.Sprintf("endBlock=%d bs=%d", endBlock, blockSize))
	}
	endBytes := int64(endBlock) * blockSize
	maxAllowed := maxTotalPayloadExtractBytes
	if budget != nil && budget.limit > 0 {
		maxAllowed = budget.limit
	}
	if maxAllowed > 0 && endBytes > maxAllowed {
		return apperr.New(apperr.CodeCorruptedInput, fmt.Sprintf("payload.bin 分区操作区段目标偏移（%d 字节）超过安全上限（%d 字节），已拒绝稀疏放大。", endBytes, maxAllowed), fmt.Sprintf("endBlock=%d bs=%d", endBlock, blockSize))
	}
	if declaredSize > 0 {
		maxDeclaredBlocks := (uint64(declaredSize) + bs - 1) / bs
		if endBlock > maxDeclaredBlocks {
			return apperr.New(apperr.CodeCorruptedInput, "payload.bin 分区操作区段超出清单声明的分区大小。", fmt.Sprintf("endBlock=%d maxBlocks=%d", endBlock, maxDeclaredBlocks))
		}
	}
	return nil
}

var maxTotalPayloadExtractBytes int64 = 128 * 1024 * 1024 * 1024 // 128 GiB hard cap (overridable in tests)

func addUint64Checked(a, b uint64) (uint64, bool) {
	if a > math.MaxUint64-b {
		return 0, false
	}
	return a + b, true
}

func mulUint64Checked(a, b uint64) (uint64, bool) {
	if a == 0 || b == 0 {
		return 0, true
	}
	if a > math.MaxUint64/b {
		return 0, false
	}
	return a * b, true
}

type payloadWriteBudget struct {
	limit    int64
	used     atomic.Int64
	spanUsed atomic.Int64
}

func newPayloadWriteBudget(limit int64) *payloadWriteBudget {
	if limit <= 0 {
		limit = maxTotalPayloadExtractBytes
	}
	return &payloadWriteBudget{limit: limit}
}

func (b *payloadWriteBudget) consume(n int64) error {
	if b == nil || n <= 0 {
		return nil
	}
	cur := b.used.Add(n)
	if cur < 0 || cur > b.limit {
		return apperr.New(apperr.CodeCorruptedInput, fmt.Sprintf("payload.bin 提取累计写入体积超过安全上限（%d 字节），已立即中止。", b.limit), "")
	}
	return nil
}

// accountSpan enforces that neither an individual file's logical end offset (including sparse holes
// from large StartBlock offsets when declaredSize == 0) nor the cumulative logical size across all
// extracted partitions exceeds the budget limit, checked BEFORE WriteAt/Truncate touches disk.
func (b *payloadWriteBudget) accountSpan(partMaxEnd *int64, endOff int64) error {
	if b == nil || endOff <= 0 {
		return nil
	}
	if endOff > b.limit {
		return apperr.New(apperr.CodeCorruptedInput, fmt.Sprintf("payload.bin 提取目标文件偏移（%d 字节）超过安全上限（%d 字节），已阻止稀疏文件放大。", endOff, b.limit), "")
	}
	if partMaxEnd == nil {
		return nil
	}
	if endOff > *partMaxEnd {
		delta := endOff - *partMaxEnd
		curSpan := b.spanUsed.Add(delta)
		if curSpan < 0 || curSpan > b.limit {
			return apperr.New(apperr.CodeCorruptedInput, fmt.Sprintf("payload.bin 提取累计逻辑文件体积超过安全上限（%d 字节），已立即中止。", b.limit), "")
		}
		*partMaxEnd = endOff
	}
	return nil
}

func estimateSelectedPayloadBytes(selected []PartitionUpdate, blockSize uint32) (uint64, error) {
	if blockSize == 0 {
		return 0, apperr.New(apperr.CodeCorruptedInput, "payload.bin 块大小无效（0）。", "")
	}
	limit := uint64(maxTotalPayloadExtractBytes)
	bs := uint64(blockSize)
	var total uint64
	for _, pu := range selected {
		var extentSum uint64
		var maxEndBytes uint64
		for _, op := range pu.Operations {
			for _, ext := range op.DstExtents {
				extBytes, ok := mulUint64Checked(ext.NumBlocks, bs)
				if !ok {
					return 0, apperr.New(apperr.CodeCorruptedInput, "payload.bin 分区区段大小计算溢出。", pu.PartitionName)
				}
				extentSum, ok = addUint64Checked(extentSum, extBytes)
				if !ok || extentSum > limit {
					return 0, apperr.New(apperr.CodeCorruptedInput, "payload.bin 分区区段累计体积溢出或超过安全上限。", pu.PartitionName)
				}
				endBlock, ok := addUint64Checked(ext.StartBlock, ext.NumBlocks)
				if !ok {
					return 0, apperr.New(apperr.CodeCorruptedInput, "payload.bin 分区区段结束块号溢出。", pu.PartitionName)
				}
				endBytes, ok := mulUint64Checked(endBlock, bs)
				if !ok || endBytes > limit {
					return 0, apperr.New(apperr.CodeCorruptedInput, "payload.bin 分区区段目标偏移溢出或超过安全上限（防止稀疏文件炸弹）。", pu.PartitionName)
				}
				if endBytes > maxEndBytes {
					maxEndBytes = endBytes
				}
			}
		}
		partBytes := extentSum
		if maxEndBytes > partBytes {
			partBytes = maxEndBytes
		}
		if pu.NewPartitionInfo != nil && pu.NewPartitionInfo.Size > partBytes {
			partBytes = pu.NewPartitionInfo.Size
		}
		var ok bool
		total, ok = addUint64Checked(total, partBytes)
		if !ok || total > limit {
			return 0, apperr.New(apperr.CodeCorruptedInput, "payload.bin 待提取分区总大小溢出或超过安全上限（128 GiB）。", pu.PartitionName)
		}
	}
	return total, nil
}

func extractSinglePartition(ctx context.Context, ra io.ReaderAt, srcSize, baseDataOffset, blockSize int64, pu PartitionUpdate, safeName, imagesDir, xzBin, baseImagesDir string, budget *payloadWriteBudget, allowIncremental bool) (ExtractedPartition, error) {
	pStart := time.Now()
	if safeName == "" {
		var sErr error
		safeName, sErr = sanitizePartitionFilename(pu.PartitionName)
		if sErr != nil {
			return ExtractedPartition{}, sErr
		}
	}
	if blockSize <= 0 {
		return ExtractedPartition{}, apperr.New(apperr.CodeCorruptedInput, "payload.bin 块大小无效。", "")
	}

	var declaredSize int64
	var declaredHash string
	if pu.NewPartitionInfo != nil {
		if pu.NewPartitionInfo.Size > math.MaxInt64 {
			return ExtractedPartition{}, apperr.New(apperr.CodeCorruptedInput, fmt.Sprintf("分区 %s 声明的体积超出 int64 上限。", pu.PartitionName), "")
		}
		declaredSize = int64(pu.NewPartitionInfo.Size)
		if len(pu.NewPartitionInfo.Hash) > 0 {
			declaredHash = hex.EncodeToString(pu.NewPartitionInfo.Hash)
		}
	}

	desiredOut := filepath.Join(imagesDir, safeName+".img")
	f, outPath, _, uErr := sysinfo.ReserveUniqueFile(desiredOut, 0o644)
	if uErr != nil {
		return ExtractedPartition{}, apperr.Wrap(apperr.CodeImageUnpackFailed, "无法原子预留分区输出文件。", desiredOut, uErr)
	}
	ok := false
	defer func() {
		_ = f.Close()
		if !ok {
			_ = os.Remove(outPath)
		}
	}()

	var partMaxEnd int64
	if declaredSize > 0 {
		if err := budget.accountSpan(&partMaxEnd, declaredSize); err != nil {
			return ExtractedPartition{}, err
		}
		if err := f.Truncate(declaredSize); err != nil {
			return ExtractedPartition{}, apperr.Wrap(apperr.CodeImageUnpackFailed, "预分配分区镜像空间失败。", outPath, err)
		}
	}

	copyBuf := make([]byte, 1<<20)
	deltaOpsSkipped := 0
	var partWarnings []string
	for opIdx, op := range pu.Operations {
		if err := ctx.Err(); err != nil {
			return ExtractedPartition{}, err
		}
		if len(op.DstExtents) == 0 {
			continue
		}
		for _, ext := range op.DstExtents {
			if err := validateExtentBounds(ext, blockSize, declaredSize, budget); err != nil {
				return ExtractedPartition{}, err
			}
		}
		switch op.Type {
		case OpZero, OpDiscard:
			// Target extents are already zero-filled (or explicitly zeroed for reused regions).
			if err := zeroExtentsWithSpan(f, op.DstExtents, blockSize, budget, &partMaxEnd); err != nil {
				return ExtractedPartition{}, err
			}
			continue

		case OpReplace, OpReplaceBZ, OpReplaceXZ:
			if op.DataOffset > math.MaxInt64 || op.DataLength > math.MaxInt64 ||
				baseDataOffset < 0 || baseDataOffset > srcSize ||
				int64(op.DataOffset) > srcSize-baseDataOffset ||
				int64(op.DataLength) > srcSize-baseDataOffset-int64(op.DataOffset) {
				return ExtractedPartition{}, apperr.New(
					apperr.CodeCorruptedInput,
					fmt.Sprintf("分区 %s 操作 #%d 数据偏移或长度超出 payload.bin 文件边界。", pu.PartitionName, opIdx),
					fmt.Sprintf("base=%d off=%d len=%d srcSize=%d", baseDataOffset, op.DataOffset, op.DataLength, srcSize),
				)
			}
			sr := io.NewSectionReader(ra, baseDataOffset+int64(op.DataOffset), int64(op.DataLength))
			var opReader io.Reader = sr
			var shaChecker hashWrapper
			if len(op.DataSHA256Hash) > 0 {
				shaChecker.h = sha256.New()
				opReader = io.TeeReader(sr, shaChecker.h)
			}

			ew := newExtentWriter(f, op.DstExtents, blockSize, budget)
			ew.partMaxEnd = &partMaxEnd

			var decErr error
			switch op.Type {
			case OpReplace:
				_, decErr = io.CopyBuffer(ew, opReader, copyBuf)
			case OpReplaceBZ:
				_, decErr = io.CopyBuffer(ew, bzip2.NewReader(opReader), copyBuf)
			case OpReplaceXZ:
				if xzBin != "" {
					decErr = decodeXZWithExternal(ctx, xzBin, ew, opReader)
				} else {
					_, decErr = DecodeXZStream(ew, opReader)
				}
			}
			if decErr != nil {
				return ExtractedPartition{}, apperr.Wrap(apperr.CodeImageUnpackFailed, fmt.Sprintf("解码分区 %s 操作 #%d (%s) 失败。", pu.PartitionName, opIdx, OpTypeName(op.Type)), "", decErr)
			}
			if lenErr := ew.validateExactLength(declaredSize); lenErr != nil {
				return ExtractedPartition{}, apperr.Wrap(apperr.CodeCorruptedInput, fmt.Sprintf("分区 %s 操作 #%d 输出长度校验失败。", pu.PartitionName, opIdx), "", lenErr)
			}
			if shaChecker.h != nil {
				// Drain any trailing stream padding bytes so data_sha256_hash matches exact DataLength.
				_, _ = io.Copy(io.Discard, opReader)
				gotOpHash := shaChecker.h.Sum(nil)
				if !bytes.Equal(gotOpHash, op.DataSHA256Hash) {
					return ExtractedPartition{}, apperr.New(apperr.CodeCorruptedInput, fmt.Sprintf("分区 %s 操作 #%d 数据块 SHA-256 校验失败（原包损坏）。", pu.PartitionName, opIdx), "")
				}
			}

		case OpSourceCopy:
			if strings.TrimSpace(baseImagesDir) != "" && len(op.SrcExtents) > 0 {
				basePath := filepath.Join(filepath.Clean(baseImagesDir), safeName+".img")
				baseF, bErr := os.Open(basePath)
				if bErr != nil {
					if allowIncremental {
						deltaOpsSkipped++
						partWarnings = append(partWarnings, fmt.Sprintf("分区 %s 操作 #%d (SOURCE_COPY) 找不到基线镜像 %s，已跳过该操作", pu.PartitionName, opIdx, basePath))
						continue
					}
					return ExtractedPartition{}, apperr.Wrap(apperr.CodeFileNotFound, fmt.Sprintf("增量合并分区 %s 缺少基线镜像：%s", pu.PartitionName, filepath.Base(basePath)), basePath, bErr)
				}
				baseSt, stErr := baseF.Stat()
				if stErr != nil {
					_ = baseF.Close()
					return ExtractedPartition{}, stErr
				}
				ew := newExtentWriter(f, op.DstExtents, blockSize, budget)
				ew.partMaxEnd = &partMaxEnd
				var cpErr error
				for _, sExt := range op.SrcExtents {
					srcOff := int64(sExt.StartBlock) * blockSize
					srcLen := int64(sExt.NumBlocks) * blockSize
					if srcOff < 0 || srcLen < 0 || srcOff+srcLen > baseSt.Size() {
						cpErr = apperr.New(apperr.CodeCorruptedInput, fmt.Sprintf("增量合并分区 %s SOURCE_COPY 源区段超出基线镜像大小。", pu.PartitionName), basePath)
						break
					}
					if _, err := io.CopyBuffer(ew, io.NewSectionReader(baseF, srcOff, srcLen), copyBuf); err != nil {
						cpErr = err
						break
					}
				}
				_ = baseF.Close()
				if cpErr != nil {
					return ExtractedPartition{}, cpErr
				}
				continue
			}
			if allowIncremental {
				deltaOpsSkipped++
				continue
			}
			return ExtractedPartition{}, apperr.New(apperr.CodeUnsupportedFormat, fmt.Sprintf("分区 %s 包含 SOURCE_COPY 差分操作，但未提供基线镜像目录（BaseImagesDir）。", pu.PartitionName), "SOURCE_COPY")

		default:
			if allowIncremental && IsDeltaOpType(op.Type) {
				deltaOpsSkipped++
				continue
			}
			return ExtractedPartition{}, apperr.New(apperr.CodeUnsupportedFormat, fmt.Sprintf("分区 %s 使用了暂不支持的压缩/差分操作类型：%s。", pu.PartitionName, OpTypeName(op.Type)), OpTypeName(op.Type))
		}
	}

	if declaredSize > 0 {
		if err := f.Truncate(declaredSize); err != nil {
			return ExtractedPartition{}, err
		}
	}
	st, err := f.Stat()
	if err != nil {
		return ExtractedPartition{}, err
	}
	actualSize := st.Size()

	// Verify full partition SHA-256 against manifest `new_partition_info.hash`.
	if _, err := f.Seek(0, io.SeekStart); err != nil {
		return ExtractedPartition{}, err
	}
	h := sha256.New()
	if _, err := io.CopyBuffer(h, f, copyBuf); err != nil {
		return ExtractedPartition{}, apperr.Wrap(apperr.CodeImageUnpackFailed, "计算提取分区 SHA-256 失败。", outPath, err)
	}
	actualHash := hex.EncodeToString(h.Sum(nil))
	verified := false
	if deltaOpsSkipped > 0 {
		partWarnings = append(partWarnings, fmt.Sprintf("分区 %s 跳过 %d 个依赖基线原包的差分操作，提取镜像不完整，已跳过严格 SHA-256 拦截。", pu.PartitionName, deltaOpsSkipped))
	} else if declaredHash != "" {
		if !strings.EqualFold(declaredHash, actualHash) {
			return ExtractedPartition{}, apperr.New(
				apperr.CodeCorruptedInput,
				fmt.Sprintf("分区 %s 提取后 SHA-256 与 payload 清单不符（可能原包损坏）。", pu.PartitionName),
				fmt.Sprintf("want=%s got=%s", declaredHash, actualHash),
			)
		}
		verified = true
	}
	ok = true
	elapsed := time.Since(pStart)
	mbps := 0.0
	if elapsed > 0 {
		mbps = (float64(actualSize) / (1024 * 1024)) / elapsed.Seconds()
	}
	return ExtractedPartition{
		Name:            pu.PartitionName,
		OutputPath:      outPath,
		SizeBytes:       actualSize,
		DeclaredSHA256:  declaredHash,
		ActualSHA256:    actualHash,
		Verified:        verified,
		DeltaOpsSkipped: deltaOpsSkipped,
		Warnings:        partWarnings,
		ElapsedMs:       elapsed.Milliseconds(),
		ThroughputMBs:   mbps,
	}, nil
}

type hashWrapper struct {
	h interface {
		io.Writer
		Sum([]byte) []byte
	}
}

func zeroExtents(f *os.File, extents []Extent, blockSize int64, budget *payloadWriteBudget) error {
	var localMaxEnd int64
	return zeroExtentsWithSpan(f, extents, blockSize, budget, &localMaxEnd)
}

func zeroExtentsWithSpan(f *os.File, extents []Extent, blockSize int64, budget *payloadWriteBudget, partMaxEnd *int64) error {
	zeroBuf := make([]byte, 256<<10)
	for _, ext := range extents {
		if err := validateExtentBounds(ext, blockSize, 0, budget); err != nil {
			return err
		}
		off := int64(ext.StartBlock) * blockSize
		rem := int64(ext.NumBlocks) * blockSize
		for rem > 0 {
			step := int64(len(zeroBuf))
			if rem < step {
				step = rem
			}
			if err := budget.accountSpan(partMaxEnd, off+step); err != nil {
				return err
			}
			if err := budget.consume(step); err != nil {
				return err
			}
			if _, err := f.WriteAt(zeroBuf[:step], off); err != nil {
				return err
			}
			off += step
			rem -= step
		}
	}
	return nil
}

// extentWriter streams sequential decoded bytes across one or more non-contiguous DstExtents,
// tracking cumulative bytes written, sparse end-offset high-water marks, and excess bytes so
// both multi-chunk overflow, sparse offset bombs, and short truncated output are caught deterministically.
type extentWriter struct {
	file          *os.File
	extents       []Extent
	blockSize     int64
	budget        *payloadWriteBudget
	partMaxEnd    *int64
	localMaxEnd   int64
	extIdx        int
	extOff        int64
	written       int64
	excess        int64
	totalCapacity int64
}

func newExtentWriter(f *os.File, extents []Extent, blockSize int64, budget *payloadWriteBudget) *extentWriter {
	var capBytes int64
	for _, ext := range extents {
		capBytes += int64(ext.NumBlocks) * blockSize
	}
	return &extentWriter{
		file:          f,
		extents:       extents,
		blockSize:     blockSize,
		budget:        budget,
		totalCapacity: capBytes,
	}
}

func (ew *extentWriter) maxEndPtr() *int64 {
	if ew.partMaxEnd != nil {
		return ew.partMaxEnd
	}
	return &ew.localMaxEnd
}

func (ew *extentWriter) Write(p []byte) (int, error) {
	total := 0
	for len(p) > 0 {
		if ew.extIdx >= len(ew.extents) {
			ew.excess += int64(len(p))
			return total, apperr.New(apperr.CodeCorruptedInput,
				fmt.Sprintf("payload 操作解压输出长度超出目标 extent 容量（容量 %d 字节，超出 %d 字节）。", ew.totalCapacity, ew.excess),
				"")
		}
		ext := ew.extents[ew.extIdx]
		if err := validateExtentBounds(ext, ew.blockSize, 0, ew.budget); err != nil {
			return total, err
		}
		extBytes := int64(ext.NumBlocks) * ew.blockSize
		avail := extBytes - ew.extOff
		if avail <= 0 {
			ew.extIdx++
			ew.extOff = 0
			continue
		}
		step := int64(len(p))
		if step > avail {
			step = avail
		}
		fileOff := int64(ext.StartBlock)*ew.blockSize + ew.extOff
		if err := ew.budget.accountSpan(ew.maxEndPtr(), fileOff+step); err != nil {
			return total, err
		}
		if err := ew.budget.consume(step); err != nil {
			return total, err
		}
		n, err := ew.file.WriteAt(p[:step], fileOff)
		total += n
		ew.written += int64(n)
		ew.extOff += int64(n)
		p = p[n:]
		if err != nil {
			return total, err
		}
		if ew.extOff >= extBytes {
			ew.extIdx++
			ew.extOff = 0
		}
	}
	return total, nil
}

// validateExactLength verifies after an op finishes that neither overflow nor premature
// truncation occurred (accounting for a non-block-aligned final partition extent when
// declaredPartSize > 0).
func (ew *extentWriter) validateExactLength(declaredPartSize int64) error {
	if ew.excess > 0 || ew.written > ew.totalCapacity {
		return apperr.New(apperr.CodeCorruptedInput,
			fmt.Sprintf("payload 操作输出超出目标 extent 容量（容量 %d，已写 %d，溢出 %d）。", ew.totalCapacity, ew.written, ew.excess),
			"")
	}
	minExpected := ew.totalCapacity
	if declaredPartSize > 0 {
		var clipped int64
		for _, ext := range ew.extents {
			extStart := int64(ext.StartBlock) * ew.blockSize
			extBytes := int64(ext.NumBlocks) * ew.blockSize
			extEnd := extStart + extBytes
			if extEnd <= declaredPartSize {
				clipped += extBytes
			} else if extStart < declaredPartSize {
				clipped += declaredPartSize - extStart
			}
		}
		if clipped < minExpected {
			minExpected = clipped
		}
	}
	if ew.written < minExpected {
		return apperr.New(apperr.CodeCorruptedInput,
			fmt.Sprintf("payload 操作输出长度不足（至少需要 %d 字节，实际仅产出 %d 字节）。", minExpected, ew.written),
			"")
	}
	return nil
}

type cappedBuffer struct {
	buf bytes.Buffer
	max int
}

func (c *cappedBuffer) Write(p []byte) (int, error) {
	if c.buf.Len() < c.max {
		rem := c.max - c.buf.Len()
		if len(p) <= rem {
			c.buf.Write(p)
		} else {
			c.buf.Write(p[:rem])
		}
	}
	return len(p), nil
}

type cancelOnErrWriter struct {
	w      io.Writer
	cancel context.CancelFunc
}

func (c *cancelOnErrWriter) Write(p []byte) (int, error) {
	n, err := c.w.Write(p)
	if err != nil && c.cancel != nil {
		c.cancel()
	}
	return n, err
}

func decodeXZWithExternal(ctx context.Context, xzBin string, dst io.Writer, src io.Reader) error {
	subCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	cmd := exec.CommandContext(subCtx, xzBin, "-dc")
	cmd.WaitDelay = 5 * time.Second
	configureHiddenCmd(cmd)
	cmd.Stdin = src
	cmd.Stdout = &cancelOnErrWriter{w: dst, cancel: cancel}
	stderr := &cappedBuffer{max: 16 * 1024}
	cmd.Stderr = stderr
	if err := cmd.Run(); err != nil {
		return apperr.Wrap(apperr.CodeToolNonZeroExit, "外部 xz 解压器返回错误。", stderr.buf.String(), err)
	}
	return nil
}

// BuildStructuralPayload generates a structurally valid AOSP CrAU v2 `payload.bin` from raw partition images
// (using uncompressed REPLACE operations with accurate SHA-256 digests and block-aligned extents),
// performs immediate readback verification, and explicitly flags SigningLimitationNotice (Spec Section 9 & 11.1).
func BuildStructuralPayload(ctx context.Context, partitionPaths []string, outDir string, blockSize uint32, progress ProgressFunc) (*StructuralBuildResult, error) {
	if len(partitionPaths) == 0 {
		return nil, apperr.New(apperr.CodeInvalidPath, "请至少选择一个分区 .img 文件用于 payload.bin 结构生成。", "")
	}
	if blockSize == 0 {
		blockSize = 4096
	}
	cleanOutDir := filepath.Clean(outDir)
	if err := os.MkdirAll(cleanOutDir, 0o755); err != nil {
		return nil, apperr.Wrap(apperr.CodeImageRepackFailed, "无法创建 payload 结构输出目录。", cleanOutDir, err)
	}
	defaultOutPath := filepath.Join(cleanOutDir, "payload.bin")
	absDefaultOut, _ := filepath.Abs(defaultOutPath)
	for _, rawPath := range partitionPaths {
		if absIn, aErr := filepath.Abs(filepath.Clean(rawPath)); aErr == nil && strings.EqualFold(absIn, absDefaultOut) {
			return nil, apperr.New(apperr.CodeInvalidPath, "输出 payload.bin 路径不能与源输入文件相同，已阻止覆盖原文件。", defaultOutPath)
		}
	}
	outPath, err := reserveUniquePayloadOutput(cleanOutDir, "payload", ".bin")
	if err != nil {
		return nil, apperr.Wrap(apperr.CodeImageRepackFailed, "无法原子分配唯一 payload.bin 输出路径。", cleanOutDir, err)
	}
	outReserved := true
	defer func() {
		if outReserved {
			_ = os.Remove(outPath)
		}
	}()

	const maxOpBytes = 2 << 20 // 2 MiB per REPLACE operation for clean streaming chunks
	manifest := &DeltaArchiveManifest{
		BlockSize:          blockSize,
		MinorVersion:       0,
		SecurityPatchLevel: time.Now().Format("2006-01-02"),
	}

	type blobChunk struct {
		srcPath string
		srcOff  int64
		length  int64
		sha256  []byte
	}
	var blobs []blobChunk
	var dataCursor uint64
	partSummaries := make([]PartitionSummary, 0, len(partitionPaths))
	seenPartNames := make(map[string]bool, len(partitionPaths))
	buf := make([]byte, 1<<20)

	for i, rawPath := range partitionPaths {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		cleanPath := filepath.Clean(rawPath)
		f, err := os.Open(cleanPath)
		if err != nil {
			return nil, apperr.Wrap(apperr.CodeFileNotFound, "无法读取分区镜像。", cleanPath, err)
		}
		st, err := f.Stat()
		if err != nil || st.IsDir() {
			_ = f.Close()
			return nil, apperr.New(apperr.CodeInvalidPath, "输入必须是普通分区镜像文件。", cleanPath)
		}
		partName := strings.TrimSuffix(filepath.Base(cleanPath), filepath.Ext(cleanPath))
		if seenPartNames[strings.ToLower(partName)] {
			_ = f.Close()
			return nil, apperr.New(apperr.CodeInvalidPath, fmt.Sprintf("检测到重复的分区名：%s（已拒绝生成冲突的 payload.bin）。", partName), cleanPath)
		}
		seenPartNames[strings.ToLower(partName)] = true
		if progress != nil {
			progress(10+40*float64(i)/float64(len(partitionPaths)), fmt.Sprintf("正在索引分区 %s (%d/%d)", partName, i+1, len(partitionPaths)))
		}

		partHasher := sha256.New()
		var ops []InstallOperation
		var fileCursor int64
		totalSize := st.Size()
		for fileCursor < totalSize {
			chunkLen := int64(maxOpBytes)
			if totalSize-fileCursor < chunkLen {
				chunkLen = totalSize - fileCursor
			}
			// Read & hash this operation chunk
			opHasher := sha256.New()
			rem := chunkLen
			var readBytes int64
			for rem > 0 {
				step := int64(len(buf))
				if rem < step {
					step = rem
				}
				n, rErr := f.ReadAt(buf[:step], fileCursor+readBytes)
				if n > 0 {
					_, _ = opHasher.Write(buf[:n])
					_, _ = partHasher.Write(buf[:n])
					readBytes += int64(n)
					rem -= int64(n)
				}
				if rErr != nil && rErr != io.EOF {
					_ = f.Close()
					return nil, apperr.Wrap(apperr.CodeCorruptedInput, "读取分区镜像失败。", cleanPath, rErr)
				}
				if rErr == io.EOF || n == 0 {
					break
				}
			}
			if readBytes != chunkLen {
				_ = f.Close()
				return nil, apperr.New(apperr.CodeCorruptedInput, "读取分区镜像期间源文件被截断或发生变更。", fmt.Sprintf("path=%s want=%d got=%d", cleanPath, chunkLen, readBytes))
			}
			opSum := opHasher.Sum(nil)
			startBlock := uint64(fileCursor) / uint64(blockSize)
			numBlocks := (uint64(chunkLen) + uint64(blockSize) - 1) / uint64(blockSize)
			ops = append(ops, InstallOperation{
				Type:           OpReplace,
				DataOffset:     dataCursor,
				DataLength:     uint64(chunkLen),
				DstExtents:     []Extent{{StartBlock: startBlock, NumBlocks: numBlocks}},
				DataSHA256Hash: opSum,
			})
			blobs = append(blobs, blobChunk{srcPath: cleanPath, srcOff: fileCursor, length: chunkLen, sha256: opSum})
			dataCursor += uint64(chunkLen)
			fileCursor += chunkLen
		}
		_ = f.Close()

		partHash := partHasher.Sum(nil)
		manifest.Partitions = append(manifest.Partitions, PartitionUpdate{
			PartitionName: partName,
			NewPartitionInfo: &PartitionInfoMeta{
				Size: uint64(totalSize),
				Hash: partHash,
			},
			Operations: ops,
		})
		partSummaries = append(partSummaries, PartitionSummary{
			Name:           partName,
			SizeBytes:      uint64(totalSize),
			OpCount:        len(ops),
			Codecs:         []string{"REPLACE"},
			DeclaredSHA256: hex.EncodeToString(partHash),
		})
	}

	manifestRaw := MarshalManifest(manifest)
	outFile, err := os.CreateTemp(cleanOutDir, ".payload-build-*.tmp")
	if err != nil {
		return nil, apperr.Wrap(apperr.CodeImageRepackFailed, "无法创建临时 payload.bin。", cleanOutDir, err)
	}
	tmpPath := outFile.Name()
	committed := false
	defer func() {
		_ = outFile.Close()
		if !committed {
			_ = os.Remove(tmpPath)
		}
	}()

	outHasher := sha256.New()
	mw := io.MultiWriter(outFile, outHasher)
	var hdr [24]byte
	copy(hdr[0:4], []byte(PayloadMagic))
	binary.BigEndian.PutUint64(hdr[4:12], PayloadVersion2)
	binary.BigEndian.PutUint64(hdr[12:20], uint64(len(manifestRaw)))
	binary.BigEndian.PutUint32(hdr[20:24], 0) // Unsigned structural generation
	if _, err := mw.Write(hdr[:]); err != nil {
		return nil, err
	}
	if _, err := mw.Write(manifestRaw); err != nil {
		return nil, err
	}

	var curFile *os.File
	var curPath string
	defer func() {
		if curFile != nil {
			_ = curFile.Close()
		}
	}()

	for i, b := range blobs {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if progress != nil && i%4 == 0 {
			progress(50+40*float64(i)/float64(max(1, len(blobs))), "正在流式写入 payload.bin 数据段")
		}
		if b.srcPath != curPath || curFile == nil {
			if curFile != nil {
				_ = curFile.Close()
				curFile = nil
			}
			sf, err := os.Open(b.srcPath)
			if err != nil {
				return nil, err
			}
			curFile = sf
			curPath = b.srcPath
		}
		sr := io.NewSectionReader(curFile, b.srcOff, b.length)
		chunkHasher := sha256.New()
		written, cErr := io.CopyBuffer(io.MultiWriter(mw, chunkHasher), sr, buf)
		if cErr != nil {
			return nil, cErr
		}
		if written != b.length || !bytes.Equal(chunkHasher.Sum(nil), b.sha256) {
			return nil, apperr.New(apperr.CodeCorruptedInput, "源分区镜像在流式写入 payload.bin 期间发生变更或被截断。", b.srcPath)
		}
	}
	if curFile != nil {
		_ = curFile.Close()
		curFile = nil
	}
	if err := outFile.Sync(); err != nil {
		return nil, err
	}
	if err := outFile.Close(); err != nil {
		return nil, err
	}

	// Readback verification before publishing: inspect header/manifest and stream-verify full written payload SHA-256.
	if progress != nil {
		progress(93, "正在回读校验生成的 payload.bin 结构与数据完整性")
	}
	expectedSize := int64(24) + int64(len(manifestRaw)) + int64(dataCursor)
	manifestSum := sha256.Sum256(manifestRaw)
	expectedOutSHA := hex.EncodeToString(outHasher.Sum(nil))
	insp, err := Inspect(ctx, tmpPath)
	if err != nil || len(insp.Partitions) != len(partitionPaths) || insp.FileSize != expectedSize || insp.ManifestSHA256 != hex.EncodeToString(manifestSum[:]) {
		return nil, apperr.Wrap(apperr.CodeImageRepackFailed, "生成的 payload.bin 结构回读校验失败。", tmpPath, err)
	}
	rbFile, rbErr := os.Open(tmpPath)
	if rbErr != nil {
		return nil, apperr.Wrap(apperr.CodeImageRepackFailed, "回读校验无法打开临时 payload.bin。", tmpPath, rbErr)
	}
	rbHash := sha256.New()
	rbN, rbCopyErr := io.CopyBuffer(rbHash, rbFile, buf)
	_ = rbFile.Close()
	if rbCopyErr != nil || rbN != expectedSize || hex.EncodeToString(rbHash.Sum(nil)) != expectedOutSHA {
		return nil, apperr.Wrap(apperr.CodeImageRepackFailed, "生成的 payload.bin 全量回读 SHA-256 校验失败。", tmpPath, rbCopyErr)
	}
	if err := os.Rename(tmpPath, outPath); err != nil {
		return nil, err
	}
	committed = true
	outReserved = false

	res := &StructuralBuildResult{
		OutputPath:        outPath,
		OutputSize:        insp.FileSize,
		OutputSHA256:      expectedOutSHA,
		BlockSize:         blockSize,
		PartitionCount:    len(partSummaries),
		Partitions:        partSummaries,
		SignedByVendorKey: false,
		SigningLimitation: SigningLimitationNotice,
		Verified:          true,
		CompletedAt:       time.Now().Format(time.RFC3339),
	}
	stem := strings.TrimSuffix(filepath.Base(outPath), filepath.Ext(outPath))
	reportPath := filepath.Join(cleanOutDir, stem+"-structure-report.json")
	res.ReportJSONPath = reportPath
	if raw, jErr := json.MarshalIndent(res, "", "  "); jErr == nil {
		_ = os.WriteFile(reportPath, raw, 0o644)
	}
	if progress != nil {
		progress(100, "payload.bin 结构生成与回读校验完成（无厂商签名）")
	}
	return res, nil
}

func reserveUniquePayloadOutput(dir, stem, ext string) (string, error) {
	tryClaim := func(name string) (string, bool, error) {
		cand := filepath.Join(dir, name)
		f, err := os.OpenFile(cand, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o644)
		if err == nil {
			_ = f.Close()
			return cand, true, nil
		}
		if os.IsExist(err) {
			return "", false, nil
		}
		return "", false, err
	}
	if p, ok, err := tryClaim(stem + ext); err != nil || ok {
		return p, err
	}
	for n := 2; n < 10000; n++ {
		if p, ok, err := tryClaim(fmt.Sprintf("%s_%d%s", stem, n, ext)); err != nil || ok {
			return p, err
		}
	}
	p, _, err := tryClaim(fmt.Sprintf("%s_%d%s", stem, time.Now().UnixNano(), ext))
	return p, err
}

func renderExtractMarkdown(rep *ExtractReport) string {
	var b strings.Builder
	b.WriteString("# OmniForge OTA `payload.bin` 提取报告\n\n")
	b.WriteString(fmt.Sprintf("- **输入文件**：`%s`（%s）\n", rep.InputPath, rep.ContainerKind))
	b.WriteString(fmt.Sprintf("- **输出目录**：`%s`\n", rep.OutputDir))
	b.WriteString(fmt.Sprintf("- **XZ 解码路径**：`%s` · 并发线程：`%d`\n", rep.XZDecoderMode, rep.Workers))
	b.WriteString(fmt.Sprintf("- **总提取字节**：%d B · 总耗时：%d ms · 综合吞吐：**%.2f MB/s**\n\n", rep.TotalBytes, rep.ElapsedMs, rep.OverallThroughput))
	b.WriteString("| 分区 | 大小 (字节) | SHA-256 | 校验 | 耗时 (ms) | 吞吐 (MB/s) |\n")
	b.WriteString("| --- | ---: | --- | --- | ---: | ---: |\n")
	for _, p := range rep.Partitions {
		b.WriteString(fmt.Sprintf("| `%s` | %d | `%s` | %t | %d | %.2f |\n", p.Name, p.SizeBytes, p.ActualSHA256, p.Verified, p.ElapsedMs, p.ThroughputMBs))
	}
	return b.String()
}
