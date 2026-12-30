// Package sdat implements pure-Go Android block-based OTA `sdat2img` and `img2sdat`
// conversion, transfer list v1–v4 inspection, OTA ZIP partition discovery, and optional
// `.new.dat.br` Brotli streaming via an external brotli executable.
//
// Zero GUI/Wails imports. All input files are opened strictly read-only.
package sdat

import (
	"archive/zip"
	"bufio"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"math"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"

	"omniforge/internal/core/apperr"
	"omniforge/internal/core/sysinfo"
)

// Hard safety caps on sdat2img output allocation and cumulative writes (overridable in tests).
var (
	maxSdatOutputBytes     uint64 = 128 << 30 // 128 GiB max output image size
	maxSdatTotalWriteBytes uint64 = 128 << 30 // 128 GiB max cumulative write budget across new/zero/erase
)

const (
	// BlockSize is the standard Android block-based OTA block size (4096 bytes).
	BlockSize uint64 = 4096
)

// TransferListInfo summarizes a parsed Android block-based OTA `.transfer.list` file.
type TransferListInfo struct {
	Version          int      `json:"version"`
	TotalBlocks      uint64   `json:"totalBlocks"`
	OutputBytes      uint64   `json:"outputBytes"`
	CommandCount     int      `json:"commandCount"`
	NewBlockCount    uint64   `json:"newBlockCount"`
	ZeroBlockCount   uint64   `json:"zeroBlockCount"`
	EraseBlockCount  uint64   `json:"eraseBlockCount"`
	UnsupportedOps   []string `json:"unsupportedOps,omitempty"`
	TransferListPath string   `json:"transferListPath"`
	DataPath         string   `json:"dataPath,omitempty"`
	IsBrotli         bool     `json:"isBrotli"`
}

// SdatToImgRequest configures converting Android block-based OTA data into a raw `.img`.
type SdatToImgRequest struct {
	TransferListPath string `json:"transferListPath"`
	DataPath         string `json:"dataPath"`
	ZipPath          string `json:"zipPath,omitempty"`
	Partition        string `json:"partition,omitempty"`
	OutputPath       string `json:"outputPath"`
	BrotliToolPath   string `json:"brotliToolPath,omitempty"`
}

// SdatToImgResult summarizes a completed `sdat2img` conversion.
type SdatToImgResult struct {
	Partition     string `json:"partition"`
	OutputPath    string `json:"outputPath"`
	OutputBytes   uint64 `json:"outputBytes"`
	BlocksWritten uint64 `json:"blocksWritten"`
	SHA256        string `json:"sha256"`
	UsedBrotli    bool   `json:"usedBrotli"`
}

// ImgToSdatRequest configures converting a raw `.img` into Android v4 `.transfer.list` + `.new.dat[.br]`.
type ImgToSdatRequest struct {
	InputImagePath string `json:"inputImagePath"`
	OutputDir      string `json:"outputDir"`
	Partition      string `json:"partition"`
	CompressBrotli bool   `json:"compressBrotli"`
	BrotliToolPath string `json:"brotliToolPath,omitempty"`
}

// ImgToSdatResult summarizes a completed `img2sdat` conversion.
type ImgToSdatResult struct {
	Partition        string `json:"partition"`
	TransferListPath string `json:"transferListPath"`
	NewDatPath       string `json:"newDatPath"`
	BrotliPath       string `json:"brotliPath,omitempty"`
	TotalBlocks      uint64 `json:"totalBlocks"`
	NonZeroBlocks    uint64 `json:"nonZeroBlocks"`
	OutputBytes      uint64 `json:"outputBytes"`
}

type blockRange struct {
	start uint64
	end   uint64
}

type transferCmd struct {
	op     string
	ranges []blockRange
}

type parsedTransferList struct {
	info     TransferListInfo
	commands []transferCmd
}

func parseRangeSet(raw string) ([]blockRange, error) {
	parts := strings.Split(strings.TrimSpace(raw), ",")
	if len(parts) < 3 {
		return nil, apperr.New(apperr.CodeCorruptedInput, "transfer.list 块范围集合格式无效（至少需要 count,start,end）。", raw)
	}
	count, err := strconv.Atoi(strings.TrimSpace(parts[0]))
	if err != nil || count <= 0 || count%2 != 0 {
		return nil, apperr.New(apperr.CodeCorruptedInput, "transfer.list 块范围数量字段无效（必须为正偶数）。", raw)
	}
	if len(parts)-1 != count {
		return nil, apperr.New(apperr.CodeCorruptedInput, "transfer.list 块范围元素数量与声明计数不匹配。", fmt.Sprintf("declared=%d actual=%d", count, len(parts)-1))
	}
	ranges := make([]blockRange, 0, count/2)
	for i := 1; i < len(parts); i += 2 {
		s, err1 := strconv.ParseUint(strings.TrimSpace(parts[i]), 10, 64)
		e, err2 := strconv.ParseUint(strings.TrimSpace(parts[i+1]), 10, 64)
		if err1 != nil || err2 != nil || s >= e {
			return nil, apperr.New(apperr.CodeCorruptedInput, "transfer.list 块范围起止值无效（start 必须小于 end）。", fmt.Sprintf("%s,%s", parts[i], parts[i+1]))
		}
		if e > math.MaxInt64/BlockSize {
			return nil, apperr.New(apperr.CodeCorruptedInput, "transfer.list 块范围超出允许的镜像体积上限。", fmt.Sprintf("end=%d", e))
		}
		ranges = append(ranges, blockRange{start: s, end: e})
	}
	return ranges, nil
}

// sdatRenameFn allows tests to deterministically simulate rename failures on pair commit.
var sdatRenameFn = os.Rename

func parseTransferListReader(r io.Reader, label string) (*parsedTransferList, error) {
	const (
		maxTransferListBytes = 64 << 20 // 64 MiB inclusive safety cap
		maxTransferListLines = 500_000
	)
	limited := &io.LimitedReader{R: r, N: maxTransferListBytes + 1}
	scanner := bufio.NewScanner(limited)
	// Allow very large single-line range sets (up to 16 MiB).
	scanner.Buffer(make([]byte, 64<<10), 16<<20)

	var lines []string
	for scanner.Scan() {
		if (maxTransferListBytes+1)-limited.N > maxTransferListBytes {
			return nil, apperr.New(apperr.CodeCorruptedInput, "transfer.list 文件体积超过安全上限（64 MiB）。", label)
		}
		line := strings.TrimSpace(scanner.Text())
		if line == "" {
			continue
		}
		if len(lines) >= maxTransferListLines {
			return nil, apperr.New(apperr.CodeCorruptedInput, "transfer.list 指令行数超过安全上限（500000）。", label)
		}
		lines = append(lines, line)
	}
	if (maxTransferListBytes+1)-limited.N > maxTransferListBytes {
		return nil, apperr.New(apperr.CodeCorruptedInput, "transfer.list 文件体积超过安全上限（64 MiB）。", label)
	}
	if err := scanner.Err(); err != nil {
		return nil, apperr.Wrap(apperr.CodeCorruptedInput, "读取 transfer.list 失败。", label, err)
	}
	if len(lines) < 2 {
		return nil, apperr.New(apperr.CodeCorruptedInput, "transfer.list 内容不完整（缺少版本或块数头）。", label)
	}

	version, err := strconv.Atoi(lines[0])
	if err != nil || version < 1 || version > 4 {
		return nil, apperr.New(apperr.CodeUnsupportedFormat, fmt.Sprintf("不支持的 transfer.list 版本号：%q（仅支持 v1–v4）。", lines[0]), label)
	}
	declaredBlocks, err := strconv.ParseUint(lines[1], 10, 64)
	if err != nil {
		return nil, apperr.New(apperr.CodeCorruptedInput, "transfer.list 总块数格式无效。", lines[1])
	}

	cmdStart := 2
	if version >= 2 {
		if len(lines) < 4 {
			return nil, apperr.New(apperr.CodeCorruptedInput, fmt.Sprintf("transfer.list v%d 缺少 stash 头部字段。", version), label)
		}
		if _, err := strconv.ParseUint(lines[2], 10, 64); err != nil {
			return nil, apperr.New(apperr.CodeCorruptedInput, "transfer.list stash 条目数字段无效。", lines[2])
		}
		if _, err := strconv.ParseUint(lines[3], 10, 64); err != nil {
			return nil, apperr.New(apperr.CodeCorruptedInput, "transfer.list 最大 stash 块数字段无效。", lines[3])
		}
		cmdStart = 4
	}

	out := &parsedTransferList{
		info: TransferListInfo{
			Version:          version,
			TransferListPath: label,
		},
	}
	unsupportedSet := make(map[string]struct{})
	var maxEndBlock uint64

	for i := cmdStart; i < len(lines); i++ {
		fields := strings.Fields(lines[i])
		if len(fields) == 0 {
			continue
		}
		op := strings.ToLower(fields[0])
		out.info.CommandCount++
		switch op {
		case "erase", "new", "zero":
			if len(fields) < 2 {
				return nil, apperr.New(apperr.CodeCorruptedInput, fmt.Sprintf("transfer.list 第 %d 行 %s 指令缺少块范围参数。", i+1, op), lines[i])
			}
			ranges, rErr := parseRangeSet(fields[1])
			if rErr != nil {
				return nil, rErr
			}
			var blockCount uint64
			for _, rg := range ranges {
				blockCount += rg.end - rg.start
				if rg.end > maxEndBlock {
					maxEndBlock = rg.end
				}
			}
			switch op {
			case "new":
				out.info.NewBlockCount += blockCount
			case "zero":
				out.info.ZeroBlockCount += blockCount
			case "erase":
				out.info.EraseBlockCount += blockCount
			}
			out.commands = append(out.commands, transferCmd{op: op, ranges: ranges})

		case "stash", "free", "move", "bsdiff", "imgdiff":
			unsupportedSet[op] = struct{}{}
			out.commands = append(out.commands, transferCmd{op: op})

		default:
			return nil, apperr.New(apperr.CodeCorruptedInput, fmt.Sprintf("transfer.list 包含无法识别的指令：%q。", op), lines[i])
		}
	}

	totalBlocks := maxEndBlock
	if declaredBlocks > totalBlocks {
		totalBlocks = declaredBlocks
	}
	if totalBlocks > math.MaxInt64/BlockSize {
		return nil, apperr.New(apperr.CodeCorruptedInput, "transfer.list 计算出的输出镜像体积溢出。", fmt.Sprintf("totalBlocks=%d", totalBlocks))
	}
	out.info.TotalBlocks = totalBlocks
	out.info.OutputBytes = totalBlocks * BlockSize

	if len(unsupportedSet) > 0 {
		ops := make([]string, 0, len(unsupportedSet))
		for k := range unsupportedSet {
			ops = append(ops, k)
		}
		sort.Strings(ops)
		out.info.UnsupportedOps = ops
	}
	return out, nil
}

// InspectTransferList parses an Android block-based OTA `.transfer.list` file (v1–v4)
// and detects the companion `.new.dat` or `.new.dat.br` payload if present beside it.
func InspectTransferList(transferListPath string) (TransferListInfo, error) {
	cleanPath := filepath.Clean(transferListPath)
	f, err := os.Open(cleanPath)
	if err != nil {
		return TransferListInfo{}, apperr.Wrap(apperr.CodeFileNotFound, "无法打开 transfer.list 文件。", cleanPath, err)
	}
	defer f.Close()

	parsed, err := parseTransferListReader(f, cleanPath)
	if err != nil {
		return TransferListInfo{}, err
	}

	dataPath, isBrotli := detectCompanionDataPath(cleanPath)
	parsed.info.DataPath = dataPath
	parsed.info.IsBrotli = isBrotli
	return parsed.info, nil
}

func detectCompanionDataPath(transferListPath string) (string, bool) {
	lower := strings.ToLower(transferListPath)
	const suffix = ".transfer.list"
	if !strings.HasSuffix(lower, suffix) {
		return "", false
	}
	prefix := transferListPath[:len(transferListPath)-len(suffix)]
	brPath := prefix + ".new.dat.br"
	if st, err := os.Stat(brPath); err == nil && !st.IsDir() {
		return brPath, true
	}
	datPath := prefix + ".new.dat"
	if st, err := os.Stat(datPath); err == nil && !st.IsDir() {
		return datPath, false
	}
	return "", false
}

type zipSdatPair struct {
	partition string
	listEntry *zip.File
	dataEntry *zip.File
	isBrotli  bool
}

func findZipSdatPairs(zr *zip.ReadCloser) []zipSdatPair {
	entryByLower := make(map[string]*zip.File, len(zr.File))
	for _, f := range zr.File {
		if f.FileInfo().IsDir() {
			continue
		}
		norm := strings.TrimPrefix(path.Clean(strings.ReplaceAll(f.Name, "\\", "/")), "/")
		entryByLower[strings.ToLower(norm)] = f
	}

	const listSuffix = ".transfer.list"
	var pairs []zipSdatPair
	seen := make(map[string]bool)

	for lowerName, listFile := range entryByLower {
		if !strings.HasSuffix(lowerName, listSuffix) {
			continue
		}
		prefix := lowerName[:len(lowerName)-len(listSuffix)]
		var dataFile *zip.File
		isBrotli := false
		if br, ok := entryByLower[prefix+".new.dat.br"]; ok {
			dataFile = br
			isBrotli = true
		} else if dat, ok := entryByLower[prefix+".new.dat"]; ok {
			dataFile = dat
			isBrotli = false
		} else {
			continue
		}
		base := path.Base(strings.ReplaceAll(listFile.Name, "\\", "/"))
		partName := base[:len(base)-len(listSuffix)]
		if partName == "" {
			continue
		}
		key := strings.ToLower(partName)
		if seen[key] {
			continue
		}
		seen[key] = true
		pairs = append(pairs, zipSdatPair{
			partition: partName,
			listEntry: listFile,
			dataEntry: dataFile,
			isBrotli:  isBrotli,
		})
	}
	sort.Slice(pairs, func(i, j int) bool {
		return strings.ToLower(pairs[i].partition) < strings.ToLower(pairs[j].partition)
	})
	return pairs
}

// InspectZipSdatPartitions scans a recovery OTA ZIP for `<partition>.transfer.list` +
// `<partition>.new.dat` / `.new.dat.br` pairs and returns their partition names.
func InspectZipSdatPartitions(zipPath string) ([]string, error) {
	cleanZip := filepath.Clean(zipPath)
	zr, err := zip.OpenReader(cleanZip)
	if err != nil {
		return nil, apperr.Wrap(apperr.CodeCorruptedInput, "无法打开或解析 Recovery OTA ZIP 包。", cleanZip, err)
	}
	defer zr.Close()

	pairs := findZipSdatPairs(zr)
	out := make([]string, 0, len(pairs))
	for _, p := range pairs {
		out = append(out, p.partition)
	}
	return out, nil
}

func resolveBrotliBinary(configuredPath string) (string, error) {
	if p := strings.TrimSpace(configuredPath); p != "" {
		clean := filepath.Clean(p)
		st, err := os.Stat(clean)
		if err != nil || st.IsDir() {
			return "", apperr.NewToolError(
				apperr.CodeToolNotFound,
				"brotli",
				nil,
				fmt.Sprintf("未找到配置的 brotli 工具：%s（处理 .new.dat.br 需要安装或配置 brotli.exe）。", clean),
				fmt.Sprintf("configured=%s", clean),
				err,
			)
		}
		return clean, nil
	}
	if exePath, exeErr := os.Executable(); exeErr == nil {
		exeDir := filepath.Dir(exePath)
		for _, rel := range []string{"brotli.exe", filepath.Join("tools", "brotli.exe")} {
			cand := filepath.Join(exeDir, rel)
			if st, sErr := os.Stat(cand); sErr == nil && !st.IsDir() {
				return cand, nil
			}
		}
	}
	for _, name := range []string{"brotli", "brotli.exe"} {
		if found, err := exec.LookPath(name); err == nil && found != "" {
			return found, nil
		}
	}
	return "", apperr.NewToolError(
		apperr.CodeToolNotFound,
		"brotli",
		nil,
		"未找到 brotli 工具（处理 .new.dat.br 需要安装或配置 brotli.exe）。",
		"brotli not found in PATH or request BrotliToolPath",
		nil,
	)
}

type sdatCappedBuffer struct {
	buf bytes.Buffer
	max int
}

func (c *sdatCappedBuffer) Write(p []byte) (int, error) {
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

func (c *sdatCappedBuffer) String() string {
	return c.buf.String()
}

type brotliStreamReader struct {
	cmd    *exec.Cmd
	stdout io.ReadCloser
	stderr sdatCappedBuffer
	closed bool
}

func startBrotliDecompressStream(ctx context.Context, brotliBin string, src io.Reader) (*brotliStreamReader, error) {
	cmd := exec.CommandContext(ctx, brotliBin, "-dc")
	configureHiddenCmd(cmd)
	bsr := &brotliStreamReader{
		cmd:    cmd,
		stderr: sdatCappedBuffer{max: 16 * 1024},
	}
	cmd.Stdin = src
	cmd.Stderr = &bsr.stderr
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return nil, apperr.Wrap(apperr.CodeToolOutputBroken, "无法建立 brotli 解压输出管道。", brotliBin, err)
	}
	bsr.stdout = stdout
	if err := cmd.Start(); err != nil {
		return nil, apperr.NewToolError(apperr.CodeToolNotFound, filepath.Base(brotliBin), nil, "启动 brotli 解压进程失败。", bsr.stderr.String(), err)
	}
	return bsr, nil
}

func (b *brotliStreamReader) Read(p []byte) (int, error) {
	return b.stdout.Read(p)
}

// brotliCloseTimeout bounds trailing stdout drain and cmd.Wait() during Close()
// so a stalled/hung brotli subprocess cannot hang extraction indefinitely. Overridable in tests.
var brotliCloseTimeout = 5 * time.Second

func (b *brotliStreamReader) Close() error {
	if b.closed {
		return nil
	}
	b.closed = true

	timeout := brotliCloseTimeout
	if timeout <= 0 {
		timeout = 5 * time.Second
	}

	const maxDrainBytes = 64 << 10
	waitCh := make(chan error, 1)
	go func() {
		n, _ := io.CopyN(io.Discard, b.stdout, maxDrainBytes+1)
		_ = b.stdout.Close()
		if n > maxDrainBytes && b.cmd != nil && b.cmd.Process != nil {
			_ = b.cmd.Process.Kill()
		}
		if b.cmd != nil {
			waitCh <- b.cmd.Wait()
		} else {
			waitCh <- nil
		}
	}()

	timer := time.NewTimer(timeout)
	defer timer.Stop()

	select {
	case err := <-waitCh:
		if err != nil {
			return apperr.NewToolError(
				apperr.CodeToolNonZeroExit,
				filepath.Base(b.cmd.Path),
				nil,
				"brotli 解压 .new.dat.br 失败（可能原包损坏）。",
				b.stderr.String(),
				err,
			)
		}
		return nil
	case <-timer.C:
		if b.cmd != nil && b.cmd.Process != nil {
			_ = b.cmd.Process.Kill()
		}
		_ = b.stdout.Close()
		// Wait briefly for the reaping goroutine after forced kill so no zombie process leaks.
		reapTimer := time.NewTimer(2 * time.Second)
		defer reapTimer.Stop()
		select {
		case <-waitCh:
		case <-reapTimer.C:
		}
		toolName := "brotli"
		if b.cmd != nil && b.cmd.Path != "" {
			toolName = filepath.Base(b.cmd.Path)
		}
		return apperr.NewToolError(
			apperr.CodeToolNonZeroExit,
			toolName,
			nil,
			fmt.Sprintf("brotli 解压进程在关闭阶段超时（%v）未退出，已强制终止。", timeout),
			b.stderr.String(),
			context.DeadlineExceeded,
		)
	}
}

// Abort terminates the brotli subprocess immediately on error/cancellation paths
// without draining potentially multi-GB remaining stream bytes.
func (b *brotliStreamReader) Abort() {
	if b.closed {
		return
	}
	b.closed = true
	if b.cmd != nil && b.cmd.Process != nil {
		_ = b.cmd.Process.Kill()
	}
	_ = b.stdout.Close()
	if b.cmd != nil {
		_ = b.cmd.Wait()
	}
}

// ConvertSdatToImg converts an Android `.transfer.list` + `.new.dat[.br]` pair (standalone files or inside an OTA ZIP)
// into a raw `.img` file via streaming 4096-byte block writes, atomic rename, and SHA-256 verification.
func ConvertSdatToImg(ctx context.Context, req SdatToImgRequest, progress func(pct float64, stage string)) (SdatToImgResult, error) {
	if err := ctx.Err(); err != nil {
		return SdatToImgResult{}, err
	}
	if strings.TrimSpace(req.OutputPath) == "" {
		return SdatToImgResult{}, apperr.New(apperr.CodeInvalidPath, "请指定 sdat2img 输出镜像路径。", "")
	}

	var (
		parsed     *parsedTransferList
		dataReader io.ReadCloser
		isBrotli   bool
		partition  = strings.TrimSpace(req.Partition)
		zipCloser  *zip.ReadCloser
	)
	defer func() {
		if dataReader != nil {
			_ = dataReader.Close()
		}
		if zipCloser != nil {
			_ = zipCloser.Close()
		}
	}()

	if strings.TrimSpace(req.ZipPath) != "" {
		cleanZip := filepath.Clean(req.ZipPath)
		zr, err := zip.OpenReader(cleanZip)
		if err != nil {
			return SdatToImgResult{}, apperr.Wrap(apperr.CodeCorruptedInput, "无法打开 Recovery OTA ZIP 包。", cleanZip, err)
		}
		zipCloser = zr
		pairs := findZipSdatPairs(zr)
		if len(pairs) == 0 {
			return SdatToImgResult{}, apperr.New(apperr.CodeUnsupportedFormat, "所选 ZIP 包中未发现有效的 <partition>.transfer.list 与 .new.dat/.new.dat.br 配对文件。", cleanZip)
		}
		var chosen *zipSdatPair
		if partition == "" {
			if len(pairs) == 1 {
				chosen = &pairs[0]
				partition = chosen.partition
			} else {
				names := make([]string, 0, len(pairs))
				for _, p := range pairs {
					names = append(names, p.partition)
				}
				return SdatToImgResult{}, apperr.New(apperr.CodeInvalidPath, fmt.Sprintf("ZIP 包中包含多个块级 OTA 分区（%s），请指定要转换的分区名。", strings.Join(names, ", ")), cleanZip)
			}
		} else {
			for i := range pairs {
				if strings.EqualFold(pairs[i].partition, partition) {
					chosen = &pairs[i]
					partition = chosen.partition
					break
				}
			}
			if chosen == nil {
				return SdatToImgResult{}, apperr.New(apperr.CodeFileNotFound, fmt.Sprintf("ZIP 包中未找到分区 %q 对应的 transfer.list 与 .new.dat 文件。", partition), cleanZip)
			}
		}

		listRC, err := chosen.listEntry.Open()
		if err != nil {
			return SdatToImgResult{}, apperr.Wrap(apperr.CodeCorruptedInput, "读取 ZIP 内 transfer.list 失败。", chosen.listEntry.Name, err)
		}
		parsed, err = parseTransferListReader(listRC, chosen.listEntry.Name)
		_ = listRC.Close()
		if err != nil {
			return SdatToImgResult{}, err
		}
		dataRC, err := chosen.dataEntry.Open()
		if err != nil {
			return SdatToImgResult{}, apperr.Wrap(apperr.CodeCorruptedInput, "读取 ZIP 内 .new.dat 数据失败。", chosen.dataEntry.Name, err)
		}
		dataReader = dataRC
		isBrotli = chosen.isBrotli
	} else {
		if strings.TrimSpace(req.TransferListPath) == "" {
			return SdatToImgResult{}, apperr.New(apperr.CodeInvalidPath, "请提供 transfer.list 文件路径或包含它的 OTA ZIP 路径。", "")
		}
		cleanList := filepath.Clean(req.TransferListPath)
		lf, err := os.Open(cleanList)
		if err != nil {
			return SdatToImgResult{}, apperr.Wrap(apperr.CodeFileNotFound, "无法打开 transfer.list 文件。", cleanList, err)
		}
		parsed, err = parseTransferListReader(lf, cleanList)
		_ = lf.Close()
		if err != nil {
			return SdatToImgResult{}, err
		}

		dataPath := strings.TrimSpace(req.DataPath)
		if dataPath == "" {
			detected, br := detectCompanionDataPath(cleanList)
			dataPath = detected
			isBrotli = br
		} else {
			dataPath = filepath.Clean(dataPath)
			isBrotli = strings.HasSuffix(strings.ToLower(dataPath), ".br")
		}
		if dataPath == "" {
			return SdatToImgResult{}, apperr.New(apperr.CodeFileNotFound, "未找到对应的 .new.dat 或 .new.dat.br 数据文件。", cleanList)
		}
		df, err := os.Open(dataPath)
		if err != nil {
			return SdatToImgResult{}, apperr.Wrap(apperr.CodeFileNotFound, "无法打开 .new.dat / .new.dat.br 数据文件。", dataPath, err)
		}
		dataReader = df

		if partition == "" {
			base := filepath.Base(cleanList)
			lower := strings.ToLower(base)
			if strings.HasSuffix(lower, ".transfer.list") {
				partition = base[:len(base)-len(".transfer.list")]
			} else {
				partition = strings.TrimSuffix(base, filepath.Ext(base))
			}
		}
	}

	if len(parsed.info.UnsupportedOps) > 0 {
		return SdatToImgResult{}, apperr.New(
			apperr.CodeUnsupportedFormat,
			fmt.Sprintf("该 transfer.list 包含增量差分指令（%s），当前 sdat2img 仅支持全量块级 OTA 还原。", strings.Join(parsed.info.UnsupportedOps, ", ")),
			parsed.info.TransferListPath,
		)
	}

	var streamReader io.Reader = dataReader
	var brotliStream *brotliStreamReader
	if isBrotli {
		brotliBin, err := resolveBrotliBinary(req.BrotliToolPath)
		if err != nil {
			return SdatToImgResult{}, err
		}
		if progress != nil {
			progress(2, "正在启动 brotli 流式解压 .new.dat.br")
		}
		bs, err := startBrotliDecompressStream(ctx, brotliBin, dataReader)
		if err != nil {
			return SdatToImgResult{}, err
		}
		brotliStream = bs
		streamReader = bs
		defer func() {
			if brotliStream != nil && !brotliStream.closed {
				brotliStream.Abort()
			}
		}()
	}

	cleanOut := filepath.Clean(req.OutputPath)
	absOut, _ := filepath.Abs(cleanOut)
	for _, srcCandidate := range []string{req.TransferListPath, req.DataPath, req.ZipPath} {
		if strings.TrimSpace(srcCandidate) == "" {
			continue
		}
		if absSrc, aErr := filepath.Abs(filepath.Clean(srcCandidate)); aErr == nil && absOut != "" && strings.EqualFold(absSrc, absOut) {
			return SdatToImgResult{}, apperr.New(apperr.CodeInvalidPath, "输出镜像路径不能与输入源文件相同，避免覆盖原包。", cleanOut)
		}
	}
	outDir := filepath.Dir(cleanOut)
	if maxSdatOutputBytes > 0 && parsed.info.OutputBytes > maxSdatOutputBytes {
		return SdatToImgResult{}, apperr.New(
			apperr.CodeCorruptedInput,
			fmt.Sprintf("transfer.list 声明的输出镜像体积（%d 字节）超过安全上限（%d 字节），已拒绝分配。", parsed.info.OutputBytes, maxSdatOutputBytes),
			req.TransferListPath,
		)
	}
	if err := os.MkdirAll(outDir, 0o755); err != nil {
		return SdatToImgResult{}, apperr.Wrap(apperr.CodeImageUnpackFailed, "无法创建输出镜像目录。", outDir, err)
	}
	if parsed.info.OutputBytes > 0 {
		if dsErr := sysinfo.CheckRequiredDiskSpace(outDir, parsed.info.OutputBytes, "sdat2img 输出镜像"); dsErr != nil {
			return SdatToImgResult{}, dsErr
		}
	}

	tmpFile, err := os.CreateTemp(outDir, ".sdat2img-*.tmp")
	if err != nil {
		return SdatToImgResult{}, apperr.Wrap(apperr.CodeImageUnpackFailed, "无法创建临时输出镜像文件。", outDir, err)
	}
	tmpPath := tmpFile.Name()
	committed := false
	defer func() {
		_ = tmpFile.Close()
		if !committed {
			_ = os.Remove(tmpPath)
		}
	}()

	if parsed.info.OutputBytes > 0 {
		if err := tmpFile.Truncate(int64(parsed.info.OutputBytes)); err != nil {
			return SdatToImgResult{}, apperr.Wrap(apperr.CodeImageUnpackFailed, "预分配输出镜像空间失败。", tmpPath, err)
		}
	}

	const chunkBlocks uint64 = 64 // 256 KiB per streaming I/O buffer
	buf := make([]byte, chunkBlocks*BlockSize)
	zeroBuf := make([]byte, chunkBlocks*BlockSize)

	var blocksWritten uint64
	var totalBytesWritten uint64
	chargeSdatWrite := func(n uint64) error {
		if maxSdatTotalWriteBytes > 0 && (n > maxSdatTotalWriteBytes || totalBytesWritten > maxSdatTotalWriteBytes-n) {
			return apperr.New(apperr.CodeCorruptedInput, fmt.Sprintf("sdat2img 累计写入字节超过安全上限（%d 字节），已立即中止。", maxSdatTotalWriteBytes), tmpPath)
		}
		totalBytesWritten += n
		return nil
	}
	totalNewBlocks := parsed.info.NewBlockCount
	hasWrittenNew := false

	for _, cmd := range parsed.commands {
		if err := ctx.Err(); err != nil {
			return SdatToImgResult{}, err
		}
		switch cmd.op {
		case "erase", "zero":
			if !hasWrittenNew {
				// Output file was freshly truncated to zero; pre-new erase/zero is already zero-filled.
				continue
			}
			for _, rg := range cmd.ranges {
				rem := rg.end - rg.start
				curBlk := rg.start
				for rem > 0 {
					if err := ctx.Err(); err != nil {
						return SdatToImgResult{}, err
					}
					step := rem
					if step > chunkBlocks {
						step = chunkBlocks
					}
					nBytes := int(step * BlockSize)
					if err := chargeSdatWrite(uint64(nBytes)); err != nil {
						return SdatToImgResult{}, err
					}
					if _, err := tmpFile.WriteAt(zeroBuf[:nBytes], int64(curBlk*BlockSize)); err != nil {
						return SdatToImgResult{}, apperr.Wrap(apperr.CodeImageUnpackFailed, "写入零填充块失败。", tmpPath, err)
					}
					curBlk += step
					rem -= step
				}
			}

		case "new":
			hasWrittenNew = true
			for _, rg := range cmd.ranges {
				rem := rg.end - rg.start
				curBlk := rg.start
				for rem > 0 {
					if err := ctx.Err(); err != nil {
						return SdatToImgResult{}, err
					}
					step := rem
					if step > chunkBlocks {
						step = chunkBlocks
					}
					if err := chargeSdatWrite(step * BlockSize); err != nil {
						return SdatToImgResult{}, err
					}
					if step > chunkBlocks {
						step = chunkBlocks
					}
					nBytes := int(step * BlockSize)
					if _, err := io.ReadFull(streamReader, buf[:nBytes]); err != nil {
						return SdatToImgResult{}, apperr.Wrap(apperr.CodeCorruptedInput, "读取 .new.dat 数据块提前结束或损坏。", fmt.Sprintf("block=%d len=%d", curBlk, nBytes), err)
					}
					if _, err := tmpFile.WriteAt(buf[:nBytes], int64(curBlk*BlockSize)); err != nil {
						return SdatToImgResult{}, apperr.Wrap(apperr.CodeImageUnpackFailed, "写入还原镜像块失败。", tmpPath, err)
					}
					curBlk += step
					rem -= step
					blocksWritten += step
					if progress != nil && totalNewBlocks > 0 {
						pct := 5 + 85*float64(blocksWritten)/float64(totalNewBlocks)
						progress(pct, fmt.Sprintf("正在还原 %s 镜像块（%d/%d）", partition, blocksWritten, totalNewBlocks))
					}
				}
			}
		}
	}

	if brotliStream != nil {
		if err := brotliStream.Close(); err != nil {
			return SdatToImgResult{}, err
		}
	}

	if progress != nil {
		progress(92, "正在计算还原镜像 SHA-256 校验值")
	}
	if _, err := tmpFile.Seek(0, io.SeekStart); err != nil {
		return SdatToImgResult{}, apperr.Wrap(apperr.CodeImageUnpackFailed, "重置临时镜像读取偏移失败。", tmpPath, err)
	}
	h := sha256.New()
	if _, err := io.CopyBuffer(h, tmpFile, buf); err != nil {
		return SdatToImgResult{}, apperr.Wrap(apperr.CodeImageUnpackFailed, "计算还原镜像 SHA-256 失败。", tmpPath, err)
	}
	shaHex := hex.EncodeToString(h.Sum(nil))

	if err := tmpFile.Close(); err != nil {
		return SdatToImgResult{}, apperr.Wrap(apperr.CodeImageUnpackFailed, "关闭临时输出镜像失败。", tmpPath, err)
	}
	if err := os.Rename(tmpPath, cleanOut); err != nil {
		return SdatToImgResult{}, apperr.Wrap(apperr.CodeImageUnpackFailed, "原子落盘输出镜像失败。", cleanOut, err)
	}
	committed = true

	if progress != nil {
		progress(100, fmt.Sprintf("sdat2img 还原完成：%s", filepath.Base(cleanOut)))
	}
	return SdatToImgResult{
		Partition:     partition,
		OutputPath:    cleanOut,
		OutputBytes:   parsed.info.OutputBytes,
		BlocksWritten: blocksWritten,
		SHA256:        shaHex,
		UsedBrotli:    isBrotli,
	}, nil
}

func isAllZero(b []byte) bool {
	for _, v := range b {
		if v != 0 {
			return false
		}
	}
	return true
}

func formatRangeSet(ranges []blockRange) string {
	var b strings.Builder
	b.WriteString(strconv.Itoa(len(ranges) * 2))
	for _, rg := range ranges {
		b.WriteByte(',')
		b.WriteString(strconv.FormatUint(rg.start, 10))
		b.WriteByte(',')
		b.WriteString(strconv.FormatUint(rg.end, 10))
	}
	return b.String()
}

func sanitizePartitionBase(raw string) (string, error) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return "", apperr.New(apperr.CodeInvalidPath, "请指定分区名称（如 system / vendor）。", "")
	}
	if strings.ContainsAny(s, `/\:<>|?*"`) || strings.Contains(s, "..") {
		return "", apperr.New(apperr.CodeInvalidPath, "分区名称包含非法路径字符。", raw)
	}
	if !filepath.IsLocal(s) || filepath.Base(s) != s {
		return "", apperr.New(apperr.CodeInvalidPath, "分区名称不是合法的本地单级名称。", raw)
	}
	return s, nil
}

func compressFileWithBrotli(ctx context.Context, brotliBin, srcPath, dstPath string) error {
	srcFile, err := os.Open(srcPath)
	if err != nil {
		return apperr.Wrap(apperr.CodeFileNotFound, "无法打开待压缩的 .new.dat 文件。", srcPath, err)
	}
	defer srcFile.Close()

	tmpFile, err := os.CreateTemp(filepath.Dir(dstPath), ".img2sdat-br-*.tmp")
	if err != nil {
		return apperr.Wrap(apperr.CodeImageRepackFailed, "无法创建临时 .new.dat.br 文件。", dstPath, err)
	}
	tmpPath := tmpFile.Name()
	committed := false
	defer func() {
		_ = tmpFile.Close()
		if !committed {
			_ = os.Remove(tmpPath)
		}
	}()

	cmd := exec.CommandContext(ctx, brotliBin, "-c", "-q", "6")
	configureHiddenCmd(cmd)
	cmd.Stdin = srcFile
	cmd.Stdout = tmpFile
	stderr := &sdatCappedBuffer{max: 16 * 1024}
	cmd.Stderr = stderr
	if err := cmd.Run(); err != nil {
		return apperr.NewToolError(apperr.CodeToolNonZeroExit, filepath.Base(brotliBin), nil, "brotli 压缩 .new.dat.br 失败。", stderr.String(), err)
	}
	if err := tmpFile.Close(); err != nil {
		return err
	}
	if err := os.Rename(tmpPath, dstPath); err != nil {
		return apperr.Wrap(apperr.CodeImageRepackFailed, "原子落盘 .new.dat.br 文件失败。", dstPath, err)
	}
	committed = true
	return nil
}

// ConvertImgToSdat scans 4096-byte blocks of a raw image, writes contiguous non-zero
// blocks into `<partition>.new.dat`, emits a valid Android v4 `<partition>.transfer.list`,
// and optionally compresses `.new.dat` into `.new.dat.br`.
func ConvertImgToSdat(ctx context.Context, req ImgToSdatRequest, progress func(pct float64, stage string)) (ImgToSdatResult, error) {
	if err := ctx.Err(); err != nil {
		return ImgToSdatResult{}, err
	}
	cleanIn := filepath.Clean(req.InputImagePath)
	inFile, err := os.Open(cleanIn)
	if err != nil {
		return ImgToSdatResult{}, apperr.Wrap(apperr.CodeFileNotFound, "无法打开源镜像文件。", cleanIn, err)
	}
	defer inFile.Close()

	st, err := inFile.Stat()
	if err != nil || st.IsDir() {
		return ImgToSdatResult{}, apperr.New(apperr.CodeInvalidPath, "输入路径不是有效的镜像文件。", cleanIn)
	}
	if st.Size() == 0 {
		return ImgToSdatResult{}, apperr.New(apperr.CodeCorruptedInput, "源镜像文件为空（0 字节）。", cleanIn)
	}

	partName := strings.TrimSpace(req.Partition)
	if partName == "" {
		partName = strings.TrimSuffix(filepath.Base(cleanIn), filepath.Ext(cleanIn))
	}
	partName, err = sanitizePartitionBase(partName)
	if err != nil {
		return ImgToSdatResult{}, err
	}

	if strings.TrimSpace(req.OutputDir) == "" {
		return ImgToSdatResult{}, apperr.New(apperr.CodeInvalidPath, "请指定 img2sdat 输出目录。", "")
	}
	cleanOutDir := filepath.Clean(req.OutputDir)
	if err := os.MkdirAll(cleanOutDir, 0o755); err != nil {
		return ImgToSdatResult{}, apperr.Wrap(apperr.CodeImageRepackFailed, "无法创建 img2sdat 输出目录。", cleanOutDir, err)
	}

	var brotliBin string
	if req.CompressBrotli {
		brotliBin, err = resolveBrotliBinary(req.BrotliToolPath)
		if err != nil {
			return ImgToSdatResult{}, err
		}
	}

	totalBlocks := (uint64(st.Size()) + BlockSize - 1) / BlockSize
	newDatPath := filepath.Join(cleanOutDir, partName+".new.dat")
	transferListPath := filepath.Join(cleanOutDir, partName+".transfer.list")
	brotliTargetPath := filepath.Join(cleanOutDir, partName+".new.dat.br")
	absIn, _ := filepath.Abs(cleanIn)
	for _, outCand := range []string{newDatPath, transferListPath, brotliTargetPath} {
		if absOut, aErr := filepath.Abs(outCand); aErr == nil && strings.EqualFold(absIn, absOut) {
			return ImgToSdatResult{}, apperr.New(apperr.CodeInvalidPath, "输出路径不能覆盖源输入镜像，请更换输出目录或分区名。", outCand)
		}
	}

	tmpDat, err := os.CreateTemp(cleanOutDir, ".img2sdat-dat-*.tmp")
	if err != nil {
		return ImgToSdatResult{}, apperr.Wrap(apperr.CodeImageRepackFailed, "无法创建临时 .new.dat 文件。", cleanOutDir, err)
	}
	tmpDatPath := tmpDat.Name()
	datCommitted := false
	defer func() {
		_ = tmpDat.Close()
		if !datCommitted {
			_ = os.Remove(tmpDatPath)
		}
	}()

	bw := bufio.NewWriterSize(tmpDat, 256<<10)
	blockBuf := make([]byte, BlockSize)
	var nonZeroRanges []blockRange
	var nonZeroBlocks uint64
	inRange := false
	var rangeStart uint64

	for blk := uint64(0); blk < totalBlocks; blk++ {
		if blk%1024 == 0 {
			if err := ctx.Err(); err != nil {
				return ImgToSdatResult{}, err
			}
			if progress != nil && totalBlocks > 0 {
				pct := 80 * float64(blk) / float64(totalBlocks)
				progress(pct, fmt.Sprintf("正在扫描 %s 非零块（%d/%d）", partName, blk, totalBlocks))
			}
		}
		clear(blockBuf)
		n, rErr := io.ReadFull(inFile, blockBuf)
		if rErr != nil && rErr != io.EOF && rErr != io.ErrUnexpectedEOF {
			return ImgToSdatResult{}, apperr.Wrap(apperr.CodeCorruptedInput, "读取源镜像数据块失败。", cleanIn, rErr)
		}
		if n == 0 && rErr == io.EOF {
			if blk < totalBlocks {
				return ImgToSdatResult{}, apperr.New(apperr.CodeCorruptedInput, "源镜像读取提前结束（文件大小可能在读取期间发生变化）。", cleanIn)
			}
			break
		}
		if !isAllZero(blockBuf) {
			if _, wErr := bw.Write(blockBuf); wErr != nil {
				return ImgToSdatResult{}, apperr.Wrap(apperr.CodeImageRepackFailed, "写入 .new.dat 非零块失败。", tmpDatPath, wErr)
			}
			nonZeroBlocks++
			if !inRange {
				inRange = true
				rangeStart = blk
			}
		} else if inRange {
			nonZeroRanges = append(nonZeroRanges, blockRange{start: rangeStart, end: blk})
			inRange = false
		}
	}
	if inRange {
		nonZeroRanges = append(nonZeroRanges, blockRange{start: rangeStart, end: totalBlocks})
	}

	if err := bw.Flush(); err != nil {
		return ImgToSdatResult{}, apperr.Wrap(apperr.CodeImageRepackFailed, "刷新 .new.dat 缓冲区失败。", tmpDatPath, err)
	}
	if err := tmpDat.Sync(); err != nil {
		return ImgToSdatResult{}, apperr.Wrap(apperr.CodeImageRepackFailed, "同步落盘 .new.dat 失败。", tmpDatPath, err)
	}
	if err := tmpDat.Close(); err != nil {
		return ImgToSdatResult{}, err
	}

	var tl strings.Builder
	tl.WriteString("4\n")
	tl.WriteString(strconv.FormatUint(totalBlocks, 10))
	tl.WriteString("\n0\n0\n")
	if totalBlocks > 0 {
		tl.WriteString("erase ")
		tl.WriteString(formatRangeSet([]blockRange{{start: 0, end: totalBlocks}}))
		tl.WriteByte('\n')
	}
	if len(nonZeroRanges) > 0 {
		tl.WriteString("new ")
		tl.WriteString(formatRangeSet(nonZeroRanges))
		tl.WriteByte('\n')
	}

	tmpList, err := os.CreateTemp(cleanOutDir, ".img2sdat-list-*.tmp")
	if err != nil {
		return ImgToSdatResult{}, apperr.Wrap(apperr.CodeImageRepackFailed, "无法创建临时 transfer.list 文件。", cleanOutDir, err)
	}
	tmpListPath := tmpList.Name()
	listCommitted := false
	defer func() {
		_ = tmpList.Close()
		if !listCommitted {
			_ = os.Remove(tmpListPath)
		}
	}()
	if _, err := tmpList.WriteString(tl.String()); err != nil {
		return ImgToSdatResult{}, err
	}
	if err := tmpList.Sync(); err != nil {
		return ImgToSdatResult{}, apperr.Wrap(apperr.CodeImageRepackFailed, "同步落盘 transfer.list 失败。", tmpListPath, err)
	}
	if err := tmpList.Close(); err != nil {
		return ImgToSdatResult{}, err
	}
	// Transactional pair commit: if an existing .new.dat is present, move it aside into a temporary
	// backup before publishing the new pair so a failure on the 2nd rename rolls back cleanly and
	// preserves the original paired (.new.dat + .transfer.list) files intact.
	var oldDatBak string
	if _, statErr := os.Lstat(newDatPath); statErr == nil {
		bakFile, bErr := os.CreateTemp(cleanOutDir, ".img2sdat-olddat-*.bak")
		if bErr != nil {
			return ImgToSdatResult{}, apperr.Wrap(apperr.CodeImageRepackFailed, "无法创建旧 .new.dat 回滚备份位。", cleanOutDir, bErr)
		}
		oldDatBak = bakFile.Name()
		_ = bakFile.Close()
		_ = os.Remove(oldDatBak)
		if rErr := sdatRenameFn(newDatPath, oldDatBak); rErr != nil {
			return ImgToSdatResult{}, apperr.Wrap(apperr.CodeImageRepackFailed, "无法暂存既有 .new.dat 以保护事务提交。", newDatPath, rErr)
		}
	}
	restoreOldDat := func() error {
		if oldDatBak == "" {
			return nil
		}
		if rmErr := os.Remove(newDatPath); rmErr != nil && !os.IsNotExist(rmErr) {
			return fmt.Errorf("remove partial %s: %w", newDatPath, rmErr)
		}
		if rnErr := sdatRenameFn(oldDatBak, newDatPath); rnErr != nil {
			return fmt.Errorf("rename backup %s -> %s: %w", oldDatBak, newDatPath, rnErr)
		}
		return nil
	}

	if err := sdatRenameFn(tmpDatPath, newDatPath); err != nil {
		if rbErr := restoreOldDat(); rbErr != nil {
			return ImgToSdatResult{}, apperr.Wrap(
				apperr.CodeImageRepackFailed,
				fmt.Sprintf("原子落盘 .new.dat 失败，且回滚恢复旧文件失败（%v）；旧 .new.dat 备份位于 %s。", rbErr, oldDatBak),
				newDatPath,
				err,
			)
		}
		return ImgToSdatResult{}, apperr.Wrap(apperr.CodeImageRepackFailed, "原子落盘 .new.dat 失败，已回滚恢复旧 .new.dat。", newDatPath, err)
	}
	datCommitted = true
	if err := sdatRenameFn(tmpListPath, transferListPath); err != nil {
		if rbErr := restoreOldDat(); rbErr != nil {
			return ImgToSdatResult{}, apperr.Wrap(
				apperr.CodeImageRepackFailed,
				fmt.Sprintf("原子落盘 transfer.list 失败，且回滚恢复旧 .new.dat 失败（%v）；原旧备份位于 %s，请勿覆盖并手动恢复。", rbErr, oldDatBak),
				transferListPath,
				err,
			)
		}
		if oldDatBak == "" {
			if rmErr := os.Remove(newDatPath); rmErr != nil && !os.IsNotExist(rmErr) {
				return ImgToSdatResult{}, apperr.Wrap(
					apperr.CodeImageRepackFailed,
					fmt.Sprintf("原子落盘 transfer.list 失败，且清理新写出的 .new.dat 失败（%v），请手动删除 %s。", rmErr, newDatPath),
					transferListPath,
					err,
				)
			}
			return ImgToSdatResult{}, apperr.Wrap(apperr.CodeImageRepackFailed, "原子落盘 transfer.list 失败，已清理未配对的新 .new.dat。", transferListPath, err)
		}
		return ImgToSdatResult{}, apperr.Wrap(apperr.CodeImageRepackFailed, "原子落盘 transfer.list 失败，已回滚恢复旧 .new.dat 保持配对完好。", transferListPath, err)
	}
	listCommitted = true
	if oldDatBak != "" {
		_ = os.Remove(oldDatBak)
	}

	brotliPath := ""
	if req.CompressBrotli {
		if progress != nil {
			progress(85, "正在调用 brotli 压缩生成 .new.dat.br")
		}
		brotliPath = filepath.Join(cleanOutDir, partName+".new.dat.br")
		if err := compressFileWithBrotli(ctx, brotliBin, newDatPath, brotliPath); err != nil {
			return ImgToSdatResult{}, err
		}
	}

	if progress != nil {
		progress(100, fmt.Sprintf("img2sdat 转换完成：%s", partName))
	}
	return ImgToSdatResult{
		Partition:        partName,
		TransferListPath: transferListPath,
		NewDatPath:       newDatPath,
		BrotliPath:       brotliPath,
		TotalBlocks:      totalBlocks,
		NonZeroBlocks:    nonZeroBlocks,
		OutputBytes:      totalBlocks * BlockSize,
	}, nil
}
