package payload

import (
	"archive/zip"
	"bytes"
	"compress/bzip2"
	"container/list"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"omniforge/internal/core/apperr"
)

const (
	remoteChunkSize       = 64 << 10 // 64 KiB read-ahead cache block
	remoteMaxCachedBlocks = 64       // 4 MiB LRU metadata/block cache
)

var defaultRemoteTimeout = 60 * time.Second

// RemoteExtractRequest configures extracting one or more partitions directly from a remote
// HTTP/HTTPS OTA ZIP or raw payload.bin URL via HTTP Range requests.
type RemoteExtractRequest struct {
	URL              string   `json:"url"`
	Partitions       []string `json:"partitions"`
	OutputDir        string   `json:"outputDir"`
	Workers          int      `json:"workers,omitempty"`
	XZToolPath       string   `json:"xzToolPath,omitempty"`
	HTTPTimeoutSec   int      `json:"httpTimeoutSec,omitempty"`
	AllowIncremental bool     `json:"allowIncremental,omitempty"`
}

// ExtractResult summarizes a completed remote HTTP Range payload partition extraction.
type ExtractResult struct {
	URL                  string               `json:"url"`
	ContainerKind        string               `json:"containerKind"` // remote_payload_bin | remote_ota_zip
	OutputDir            string               `json:"outputDir"`
	XZDecoderMode        string               `json:"xzDecoderMode"` // pure_go | external_xz
	Workers              int                  `json:"workers"`
	Partitions           []ExtractedPartition `json:"partitions"`
	TotalBytes           int64                `json:"totalBytes"`
	HTTPBytesTransferred int64                `json:"httpBytesTransferred"`
	HTTPRequests         int64                `json:"httpRequests"`
	ArchiveTotalBytes    int64                `json:"archiveTotalBytes"`
	ElapsedMs            int64                `json:"elapsedMs"`
	ReportJSONPath       string               `json:"reportJsonPath,omitempty"`
	CompletedAt          string               `json:"completedAt"`
}

type cacheBlockEntry struct {
	blockIdx int64
	data     []byte
}

// httpRangeReaderAt implements io.ReaderAt over an HTTP/HTTPS resource supporting
// `Range: bytes=start-end`, backed by a thread-safe 64 KiB LRU chunk cache.
type httpRangeReaderAt struct {
	ctx             context.Context
	client          *http.Client
	rawURL          string
	size            int64
	readIdleTimeout time.Duration
	bytesFetched    atomic.Int64
	reqCount        atomic.Int64

	mu       sync.Mutex
	lruList  *list.List
	lruItems map[int64]*list.Element
}

func validateRemoteURL(rawURL string) (string, error) {
	trimmed := strings.TrimSpace(rawURL)
	if trimmed == "" {
		return "", apperr.New(apperr.CodeInvalidPath, "请提供远程 OTA ZIP 或 payload.bin 的 HTTP/HTTPS 地址。", "")
	}
	u, err := url.Parse(trimmed)
	if err != nil || u.Host == "" {
		return "", apperr.New(apperr.CodeInvalidPath, "远程 URL 格式无效，仅支持标准 http:// 或 https:// 链接。", trimmed)
	}
	scheme := strings.ToLower(u.Scheme)
	if scheme != "http" && scheme != "https" {
		return "", apperr.New(apperr.CodeInvalidPath, fmt.Sprintf("不支持的 URL 协议 %q，出于安全限制仅允许 http:// 或 https://。", u.Scheme), trimmed)
	}
	return u.String(), nil
}

func parseContentRangeTotal(header string) (int64, bool) {
	// Expected format: "bytes 0-0/12345"
	slash := strings.LastIndexByte(header, '/')
	if slash < 0 || slash+1 >= len(header) {
		return 0, false
	}
	totalStr := strings.TrimSpace(header[slash+1:])
	if totalStr == "*" || totalStr == "" {
		return 0, false
	}
	v, err := strconv.ParseInt(totalStr, 10, 64)
	if err != nil || v <= 0 {
		return 0, false
	}
	return v, true
}

func newHTTPRangeReaderAt(ctx context.Context, rawURL string, timeout time.Duration) (*httpRangeReaderAt, error) {
	validURL, err := validateRemoteURL(rawURL)
	if err != nil {
		return nil, err
	}
	if timeout <= 0 {
		timeout = defaultRemoteTimeout
	}
	dialTimeout := timeout
	if dialTimeout > 30*time.Second {
		dialTimeout = 30 * time.Second
	}
	transport := &http.Transport{
		Proxy: http.ProxyFromEnvironment,
		DialContext: (&net.Dialer{
			Timeout:   dialTimeout,
			KeepAlive: 30 * time.Second,
		}).DialContext,
		TLSHandshakeTimeout:   dialTimeout,
		ResponseHeaderTimeout: timeout,
		IdleConnTimeout:       30 * time.Second,
		MaxIdleConns:          16,
		MaxIdleConnsPerHost:   8,
	}
	// Do NOT set http.Client.Timeout so slow CDN downloads of large chunks are bounded by
	// connect/TLS/response-header timeouts and ctx cancellation rather than aborting mid-body.
	client := &http.Client{
		Transport: transport,
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			if len(via) >= 10 {
				return fmt.Errorf("too many HTTP redirects")
			}
			if _, vErr := validateRemoteURL(req.URL.String()); vErr != nil {
				return vErr
			}
			return nil
		},
	}

	// Probe first byte with Range: bytes=0-0 under a bounded total timeout so a server that
	// stalls during headers or after sending headers cannot hang probe indefinitely.
	probeCtx, probeCancel := context.WithTimeout(ctx, timeout)
	defer probeCancel()

	probeReq, err := http.NewRequestWithContext(probeCtx, http.MethodGet, validURL, nil)
	if err != nil {
		return nil, apperr.Wrap(apperr.CodeInvalidPath, "构建远程 HTTP 探测请求失败。", validURL, err)
	}
	probeReq.Header.Set("Range", "bytes=0-0")
	resp, err := client.Do(probeReq)
	if err != nil {
		return nil, apperr.Wrap(apperr.CodeCorruptedInput, "无法连接远程 OTA 服务器。", validURL, err)
	}
	defer resp.Body.Close()

	if resp.StatusCode == http.StatusOK {
		return nil, apperr.New(
			apperr.CodeUnsupportedFormat,
			"远程服务器不支持 HTTP Range 分段下载（返回 200 OK 而非 206 Partial Content），无法按需提取单分区。",
			validURL,
		)
	}
	if resp.StatusCode != http.StatusPartialContent {
		return nil, apperr.New(
			apperr.CodeCorruptedInput,
			fmt.Sprintf("远程服务器返回异常状态码 HTTP %d（期望 206 Partial Content）。", resp.StatusCode),
			validURL,
		)
	}

	totalSize, ok := parseContentRangeTotal(resp.Header.Get("Content-Range"))
	if !ok || totalSize <= 0 {
		// Secondary check on Accept-Ranges & Content-Length via HEAD if Content-Range omitted total.
		return nil, apperr.New(
			apperr.CodeUnsupportedFormat,
			"远程服务器未返回有效的 Content-Range 总字节数，无法定位 payload.bin。",
			resp.Header.Get("Content-Range"),
		)
	}

	// Read 1-byte probe body with bounded idle/total timeout so a server that sends headers
	// and then stalls the body cannot block probe forever.
	var probeBuf [1]byte
	nProbe, probeErr := readFullWithIdleTimeout(probeCtx, resp.Body, probeBuf[:], timeout, probeCancel)
	if probeErr != nil && !errors.Is(probeErr, io.ErrUnexpectedEOF) {
		return nil, apperr.Wrap(apperr.CodeCorruptedInput, "远程服务器探测响应体读取超时或中断。", validURL, probeErr)
	}

	ra := &httpRangeReaderAt{
		ctx:             ctx,
		client:          client,
		rawURL:          validURL,
		size:            totalSize,
		readIdleTimeout: timeout,
		lruList:         list.New(),
		lruItems:        make(map[int64]*list.Element, remoteMaxCachedBlocks),
	}
	ra.reqCount.Add(1)
	ra.bytesFetched.Add(int64(nProbe))
	return ra, nil
}

func readFullWithIdleTimeout(ctx context.Context, body io.ReadCloser, buf []byte, idleTimeout time.Duration, cancelReq context.CancelFunc) (int, error) {
	if idleTimeout <= 0 {
		idleTimeout = defaultRemoteTimeout
	}
	// Cap both per-read idle stall AND overall single-chunk (<=4 MiB) duration so a slow-drip
	// server sending 1 byte per tick cannot hang extraction indefinitely.
	maxTotal := idleTimeout * 4
	if maxTotal < idleTimeout {
		maxTotal = idleTimeout
	}

	var timedOut atomic.Bool
	activityCh := make(chan struct{}, 1)
	doneCh := make(chan struct{})
	go func() {
		idleTimer := time.NewTimer(idleTimeout)
		totalTimer := time.NewTimer(maxTotal)
		defer idleTimer.Stop()
		defer totalTimer.Stop()
		for {
			select {
			case <-doneCh:
				return
			case <-ctx.Done():
				cancelReq()
				_ = body.Close()
				return
			case <-activityCh:
				if !idleTimer.Stop() {
					select {
					case <-idleTimer.C:
					default:
					}
				}
				idleTimer.Reset(idleTimeout)
			case <-idleTimer.C:
				timedOut.Store(true)
				cancelReq()
				_ = body.Close()
				return
			case <-totalTimer.C:
				timedOut.Store(true)
				cancelReq()
				_ = body.Close()
				return
			}
		}
	}()
	defer close(doneCh)

	total := 0
	for total < len(buf) {
		n, err := body.Read(buf[total:])
		if n > 0 {
			total += n
			select {
			case activityCh <- struct{}{}:
			default:
			}
		}
		if err != nil {
			if timedOut.Load() {
				return total, apperr.New(apperr.CodeCorruptedInput, "远程服务器分段读取空闲超时或慢速滴流，已中止提取。", "")
			}
			if err == io.EOF && total == len(buf) {
				return total, nil
			}
			if err == io.EOF {
				return total, io.ErrUnexpectedEOF
			}
			return total, err
		}
	}
	return total, nil
}

func (r *httpRangeReaderAt) fetchRange(start, end int64) ([]byte, error) {
	if err := r.ctx.Err(); err != nil {
		return nil, err
	}
	if end >= r.size {
		end = r.size - 1
	}
	if start > end || start < 0 {
		return nil, io.EOF
	}
	wantLen := end - start + 1
	reqCtx, cancelReq := context.WithCancel(r.ctx)
	defer cancelReq()

	req, err := http.NewRequestWithContext(reqCtx, http.MethodGet, r.rawURL, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Range", fmt.Sprintf("bytes=%d-%d", start, end))
	resp, err := r.client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusPartialContent {
		return nil, apperr.New(
			apperr.CodeUnsupportedFormat,
			fmt.Sprintf("远程服务器拒绝分段读取（HTTP %d，期望 206 Partial Content）。", resp.StatusCode),
			fmt.Sprintf("range=%d-%d", start, end),
		)
	}
	cr := strings.TrimSpace(resp.Header.Get("Content-Range"))
	if cr == "" {
		return nil, apperr.New(apperr.CodeCorruptedInput, "远程服务器响应缺少 Content-Range 响应头，已中止提取以防镜像损坏。", fmt.Sprintf("range=%d-%d", start, end))
	}
	wantPrefix := fmt.Sprintf("bytes %d-%d/", start, end)
	lowerCR := strings.ToLower(cr)
	if !strings.HasPrefix(lowerCR, wantPrefix) {
		return nil, apperr.New(apperr.CodeCorruptedInput, "远程服务器返回的 Content-Range 与请求区间不符，已中止提取以防镜像损坏。", fmt.Sprintf("want=%s got=%s", wantPrefix, cr))
	}
	if totalSuffix := strings.TrimSpace(cr[len(wantPrefix):]); totalSuffix != "*" {
		if gotTotal, pErr := strconv.ParseInt(totalSuffix, 10, 64); pErr != nil || gotTotal != r.size {
			return nil, apperr.New(apperr.CodeCorruptedInput, "远程服务器返回的 Content-Range 总大小与探测值不一致，已中止提取。", fmt.Sprintf("wantTotal=%d got=%s", r.size, cr))
		}
	}

	buf := make([]byte, wantLen)
	n, rErr := readFullWithIdleTimeout(reqCtx, resp.Body, buf, r.readIdleTimeout, cancelReq)
	r.reqCount.Add(1)
	r.bytesFetched.Add(int64(n))
	if rErr != nil {
		return nil, rErr
	}
	return buf, nil
}

func (r *httpRangeReaderAt) getCachedBlock(blockIdx int64) ([]byte, error) {
	r.mu.Lock()
	if elem, ok := r.lruItems[blockIdx]; ok {
		r.lruList.MoveToFront(elem)
		data := elem.Value.(*cacheBlockEntry).data
		r.mu.Unlock()
		return data, nil
	}
	r.mu.Unlock()

	start := blockIdx * remoteChunkSize
	end := start + remoteChunkSize - 1
	data, err := r.fetchRange(start, end)
	if err != nil {
		return nil, err
	}

	r.mu.Lock()
	defer r.mu.Unlock()
	if elem, ok := r.lruItems[blockIdx]; ok {
		r.lruList.MoveToFront(elem)
		return elem.Value.(*cacheBlockEntry).data, nil
	}
	elem := r.lruList.PushFront(&cacheBlockEntry{blockIdx: blockIdx, data: data})
	r.lruItems[blockIdx] = elem
	for r.lruList.Len() > remoteMaxCachedBlocks {
		back := r.lruList.Back()
		if back == nil {
			break
		}
		evicted := back.Value.(*cacheBlockEntry)
		delete(r.lruItems, evicted.blockIdx)
		r.lruList.Remove(back)
	}
	return data, nil
}

func (r *httpRangeReaderAt) ReadAt(p []byte, off int64) (int, error) {
	if off < 0 {
		return 0, fmt.Errorf("negative remote read offset %d", off)
	}
	if len(p) == 0 {
		return 0, nil
	}
	if off >= r.size {
		return 0, io.EOF
	}
	eofHit := false
	readLen := int64(len(p))
	if off+readLen > r.size {
		readLen = r.size - off
		eofHit = true
	}

	// Large sequential reads (> 64 KiB) bypass block cache and issue bounded Range requests (<= 4 MiB each).
	const maxSingleRangeBytes int64 = 4 << 20
	if readLen > remoteChunkSize {
		copied := int64(0)
		for copied < readLen {
			step := readLen - copied
			if step > maxSingleRangeBytes {
				step = maxSingleRangeBytes
			}
			data, err := r.fetchRange(off+copied, off+copied+step-1)
			if err != nil {
				return int(copied), err
			}
			n := copy(p[copied:copied+step], data)
			copied += int64(n)
		}
		if eofHit {
			return int(copied), io.EOF
		}
		return int(copied), nil
	}

	copied := int64(0)
	for copied < readLen {
		curOff := off + copied
		blkIdx := curOff / remoteChunkSize
		inBlkOff := curOff % remoteChunkSize
		blk, err := r.getCachedBlock(blkIdx)
		if err != nil {
			return int(copied), err
		}
		avail := int64(len(blk)) - inBlkOff
		if avail <= 0 {
			return int(copied), io.ErrUnexpectedEOF
		}
		step := readLen - copied
		if step > avail {
			step = avail
		}
		copy(p[copied:copied+step], blk[inBlkOff:inBlkOff+step])
		copied += step
	}
	if eofHit {
		return int(copied), io.EOF
	}
	return int(copied), nil
}

func (r *httpRangeReaderAt) Close() error {
	if r != nil && r.client != nil {
		r.client.CloseIdleConnections()
	}
	return nil
}

func openRemotePayloadSource(ctx context.Context, rawURL string, timeout time.Duration) (*payloadSource, *httpRangeReaderAt, error) {
	ra, err := newHTTPRangeReaderAt(ctx, rawURL, timeout)
	if err != nil {
		return nil, nil, err
	}
	if ra.size < 4 {
		_ = ra.Close()
		return nil, nil, apperr.New(apperr.CodeCorruptedInput, "远程文件体积过小（不足 4 字节）。", rawURL)
	}

	var magic [4]byte
	if _, err := ra.ReadAt(magic[:], 0); err != nil {
		_ = ra.Close()
		return nil, nil, apperr.Wrap(apperr.CodeCorruptedInput, "读取远程文件头魔数失败。", rawURL, err)
	}

	if string(magic[:]) == PayloadMagic {
		return &payloadSource{
			ra:            ra,
			size:          ra.size,
			closeFn:       ra.Close,
			containerKind: "remote_payload_bin",
		}, ra, nil
	}

	if bytes.Equal(magic[:2], []byte{'P', 'K'}) {
		// archive/zip.NewReader reads EOCD, ZIP64 EOCD (if present), Central Directory,
		// and Local File Header via our cached 64 KiB httpRangeReaderAt (~2-4 tiny HTTP requests).
		zr, zErr := zip.NewReader(ra, ra.size)
		if zErr != nil {
			_ = ra.Close()
			return nil, nil, apperr.Wrap(apperr.CodeCorruptedInput, "解析远程 OTA ZIP 中央目录失败。", rawURL, zErr)
		}
		for _, entry := range zr.File {
			if strings.EqualFold(filepath.Base(strings.ReplaceAll(entry.Name, "\\", "/")), "payload.bin") {
				if entry.Method != zip.Store {
					_ = ra.Close()
					return nil, nil, apperr.New(apperr.CodeUnsupportedFormat, "远程 ZIP 内的 payload.bin 未采用 STORE 未压缩存储，不支持 HTTP Range 直接提取。", rawURL)
				}
				dataOff, dErr := entry.DataOffset()
				if dErr != nil {
					_ = ra.Close()
					return nil, nil, apperr.Wrap(apperr.CodeCorruptedInput, "定位远程 ZIP 内 payload.bin 数据偏移失败。", rawURL, dErr)
				}
				if entry.UncompressedSize64 > math.MaxInt64 || dataOff < 0 || dataOff > ra.size || int64(entry.UncompressedSize64) > ra.size-dataOff {
					_ = ra.Close()
					return nil, nil, apperr.New(apperr.CodeCorruptedInput, "远程 ZIP 内 payload.bin 偏移或大小越界。", rawURL)
				}
				entrySize := int64(entry.UncompressedSize64)
				sr := io.NewSectionReader(ra, dataOff, entrySize)
				return &payloadSource{
					ra:            sr,
					size:          entrySize,
					closeFn:       ra.Close,
					containerKind: "remote_ota_zip",
				}, ra, nil
			}
		}
		_ = ra.Close()
		return nil, nil, apperr.New(apperr.CodeUnsupportedFormat, "远程 ZIP 包中未发现 payload.bin 文件。", rawURL)
	}

	_ = ra.Close()
	return nil, nil, apperr.New(apperr.CodeUnsupportedFormat, "远程文件既不是有效的 payload.bin（CrAU）也不是 OTA ZIP 归档。", rawURL)
}

func buildInspectionFromHeader(inputLabel string, src *payloadSource, ph *parsedHeader) PayloadInspection {
	m := ph.manifest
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
	inc := analyzeIncrementalManifest(m)
	return PayloadInspection{
		InputPath:                inputLabel,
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
	}
}

// InspectRemotePayload inspects a remote HTTP/HTTPS OTA ZIP (STORE payload.bin) or raw payload.bin
// using minimal HTTP Range requests to parse the ZIP directory and CrAU v2 protobuf manifest.
func InspectRemotePayload(ctx context.Context, rawURL string) (PayloadInspection, error) {
	if err := ctx.Err(); err != nil {
		return PayloadInspection{}, err
	}
	src, ra, err := openRemotePayloadSource(ctx, rawURL, defaultRemoteTimeout)
	if err != nil {
		return PayloadInspection{}, err
	}
	defer src.Close()

	ph, err := parsePayloadHeader(src)
	if err != nil {
		return PayloadInspection{}, err
	}
	return buildInspectionFromHeader(ra.rawURL, src, ph), nil
}

func extractRemoteSinglePartition(ctx context.Context, ra io.ReaderAt, srcSize, baseDataOffset, blockSize int64, pu PartitionUpdate, safeName, imagesDir, xzBin string, budget *payloadWriteBudget, allowIncremental bool) (ExtractedPartition, error) {
	pStart := time.Now()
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

	finalPath := filepath.Join(imagesDir, safeName+".img")
	tmpFile, err := os.CreateTemp(imagesDir, ".remote-"+safeName+"-*.tmp")
	if err != nil {
		return ExtractedPartition{}, apperr.Wrap(apperr.CodeImageUnpackFailed, "无法创建远程分区临时输出文件。", imagesDir, err)
	}
	tmpPath := tmpFile.Name()
	committed := false
	defer func() {
		_ = tmpFile.Close()
		if !committed {
			_ = os.Remove(tmpPath)
		}
	}()

	var partMaxEnd int64
	if declaredSize > 0 {
		if err := budget.accountSpan(&partMaxEnd, declaredSize); err != nil {
			return ExtractedPartition{}, err
		}
		if err := tmpFile.Truncate(declaredSize); err != nil {
			return ExtractedPartition{}, apperr.Wrap(apperr.CodeImageUnpackFailed, "预分配分区镜像空间失败。", tmpPath, err)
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
			if err := zeroExtentsWithSpan(tmpFile, op.DstExtents, blockSize, budget, &partMaxEnd); err != nil {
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
					fmt.Sprintf("分区 %s 操作 #%d 数据偏移或长度超出 payload.bin 边界。", pu.PartitionName, opIdx),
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

			ew := newExtentWriter(tmpFile, op.DstExtents, blockSize, budget)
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
				return ExtractedPartition{}, apperr.Wrap(apperr.CodeImageUnpackFailed, fmt.Sprintf("解码远程分区 %s 操作 #%d (%s) 失败。", pu.PartitionName, opIdx, OpTypeName(op.Type)), "", decErr)
			}
			if lenErr := ew.validateExactLength(declaredSize); lenErr != nil {
				return ExtractedPartition{}, apperr.Wrap(apperr.CodeCorruptedInput, fmt.Sprintf("远程分区 %s 操作 #%d 输出长度校验失败。", pu.PartitionName, opIdx), "", lenErr)
			}
			if shaChecker.h != nil {
				_, _ = io.Copy(io.Discard, opReader)
				gotOpHash := shaChecker.h.Sum(nil)
				if !bytes.Equal(gotOpHash, op.DataSHA256Hash) {
					return ExtractedPartition{}, apperr.New(apperr.CodeCorruptedInput, fmt.Sprintf("远程分区 %s 操作 #%d 数据块 SHA-256 校验失败。", pu.PartitionName, opIdx), "")
				}
			}

		default:
			if allowIncremental && IsDeltaOpType(op.Type) {
				deltaOpsSkipped++
				continue
			}
			return ExtractedPartition{}, apperr.New(apperr.CodeUnsupportedFormat, fmt.Sprintf("分区 %s 使用了暂不支持的压缩/差分操作类型：%s。", pu.PartitionName, OpTypeName(op.Type)), OpTypeName(op.Type))
		}
	}

	if declaredSize > 0 {
		if err := tmpFile.Truncate(declaredSize); err != nil {
			return ExtractedPartition{}, err
		}
	}
	st, err := tmpFile.Stat()
	if err != nil {
		return ExtractedPartition{}, err
	}
	actualSize := st.Size()

	if _, err := tmpFile.Seek(0, io.SeekStart); err != nil {
		return ExtractedPartition{}, err
	}
	h := sha256.New()
	if _, err := io.CopyBuffer(h, tmpFile, copyBuf); err != nil {
		return ExtractedPartition{}, apperr.Wrap(apperr.CodeImageUnpackFailed, "计算远程提取分区 SHA-256 失败。", tmpPath, err)
	}
	actualHash := hex.EncodeToString(h.Sum(nil))
	verified := false
	if deltaOpsSkipped > 0 {
		partWarnings = append(partWarnings, fmt.Sprintf("远程分区 %s 跳过 %d 个依赖基线原包的差分操作，提取镜像不完整，已跳过严格 SHA-256 拦截。", pu.PartitionName, deltaOpsSkipped))
	} else if declaredHash != "" {
		if !strings.EqualFold(declaredHash, actualHash) {
			return ExtractedPartition{}, apperr.New(
				apperr.CodeCorruptedInput,
				fmt.Sprintf("远程提取分区 %s 的 SHA-256 与清单不符。", pu.PartitionName),
				fmt.Sprintf("want=%s got=%s", declaredHash, actualHash),
			)
		}
		verified = true
	}

	if err := tmpFile.Close(); err != nil {
		return ExtractedPartition{}, err
	}
	if err := os.Rename(tmpPath, finalPath); err != nil {
		return ExtractedPartition{}, apperr.Wrap(apperr.CodeImageUnpackFailed, "原子落盘远程分区镜像失败。", finalPath, err)
	}
	committed = true

	elapsed := time.Since(pStart)
	mbps := 0.0
	if elapsed > 0 {
		mbps = (float64(actualSize) / (1024 * 1024)) / elapsed.Seconds()
	}
	return ExtractedPartition{
		Name:            pu.PartitionName,
		OutputPath:      finalPath,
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

// ExtractRemotePayload fetches ONLY the HTTP byte ranges needed for the selected partitions,
// decodes them through REPLACE / REPLACE_BZ / REPLACE_XZ / ZERO / DISCARD, writes atomically,
// and verifies partition SHA-256 against the payload manifest.
func ExtractRemotePayload(ctx context.Context, req RemoteExtractRequest, progress func(pct float64, stage string)) (ExtractResult, error) {
	started := time.Now()
	if err := ctx.Err(); err != nil {
		return ExtractResult{}, err
	}
	if strings.TrimSpace(req.OutputDir) == "" {
		return ExtractResult{}, apperr.New(apperr.CodeInvalidPath, "请指定远程 payload 提取输出目录。", "")
	}
	timeout := defaultRemoteTimeout
	if req.HTTPTimeoutSec > 0 {
		timeout = time.Duration(req.HTTPTimeoutSec) * time.Second
	}

	if progress != nil {
		progress(2, "正在通过 HTTP Range 解析远程 OTA 清单")
	}
	src, ra, err := openRemotePayloadSource(ctx, req.URL, timeout)
	if err != nil {
		return ExtractResult{}, err
	}
	defer src.Close()

	ph, err := parsePayloadHeader(src)
	if err != nil {
		return ExtractResult{}, err
	}
	inc := analyzeIncrementalManifest(ph.manifest)
	if inc.IsIncremental && !req.AllowIncremental {
		return ExtractResult{}, apperr.New(apperr.CodeUnsupportedFormat, fmt.Sprintf("检测到增量/差分 OTA（%s），远程按需提取结果不保证完整，建议更换全量包；如确认坚持继续请允许增量继续。", strings.Join(inc.Reasons, "；")), ra.rawURL)
	}

	wantSet := make(map[string]struct{}, len(req.Partitions))
	for _, n := range req.Partitions {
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
		return ExtractResult{}, apperr.New(apperr.CodeInvalidPath, "未在远程 payload.bin 中匹配到任何指定分区。", "")
	}

	safeNames := make([]string, len(selected))
	seenNames := make(map[string]string, len(selected))
	for i, pu := range selected {
		sn, sErr := sanitizePartitionFilename(pu.PartitionName)
		if sErr != nil {
			return ExtractResult{}, sErr
		}
		key := strings.ToLower(sn)
		if prev, dup := seenNames[key]; dup {
			return ExtractResult{}, apperr.New(apperr.CodeInvalidPath, fmt.Sprintf("检测到分区输出文件名冲突（%s 与 %s）。", prev, pu.PartitionName), pu.PartitionName)
		}
		seenNames[key] = pu.PartitionName
		safeNames[i] = sn
	}

	if _, err := estimateSelectedPayloadBytes(selected, ph.manifest.BlockSize); err != nil {
		return ExtractResult{}, err
	}

	cleanOut := filepath.Clean(req.OutputDir)
	imagesDir := filepath.Join(cleanOut, "images")
	if err := os.MkdirAll(imagesDir, 0o755); err != nil {
		return ExtractResult{}, apperr.Wrap(apperr.CodeImageUnpackFailed, "无法创建远程提取输出目录。", imagesDir, err)
	}
	budget := newPayloadWriteBudget(maxTotalPayloadExtractBytes)

	workers := req.Workers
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
	xzBin := strings.TrimSpace(req.XZToolPath)
	if xzBin != "" {
		if st, sErr := os.Stat(xzBin); sErr == nil && !st.IsDir() {
			xzMode = "external_xz"
		} else {
			xzBin = ""
		}
	}

	if progress != nil {
		progress(8, fmt.Sprintf("开始远程按需提取 %d 个分区（并发 %d）", len(selected), workers))
	}

	results := make([]ExtractedPartition, len(selected))
	var completedCount atomic.Int32
	var cbMu sync.Mutex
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
				res, eErr := extractRemoteSinglePartition(runCtx, src.ra, src.size, ph.dataOffset, int64(ph.manifest.BlockSize), pu, safeNames[idx], imagesDir, xzBin, budget, req.AllowIncremental)
				if eErr != nil {
					errOnce.Do(func() {
						firstErr = eErr
						cancel()
					})
					return
				}
				results[idx] = res
				done := completedCount.Add(1)
				if progress != nil {
					cbMu.Lock()
					pct := 8 + 88*float64(done)/float64(len(selected))
					progress(pct, fmt.Sprintf("远程提取完成 (%d/%d): %s.img", done, len(selected), pu.PartitionName))
					cbMu.Unlock()
				}
			}
		}()
	}
	wg.Wait()
	if firstErr != nil {
		return ExtractResult{}, firstErr
	}

	var totalBytes int64
	for _, r := range results {
		totalBytes += r.SizeBytes
	}
	elapsed := time.Since(started)
	res := ExtractResult{
		URL:                  ra.rawURL,
		ContainerKind:        src.containerKind,
		OutputDir:            cleanOut,
		XZDecoderMode:        xzMode,
		Workers:              workers,
		Partitions:           results,
		TotalBytes:           totalBytes,
		HTTPBytesTransferred: ra.bytesFetched.Load(),
		HTTPRequests:         ra.reqCount.Load(),
		ArchiveTotalBytes:    ra.size,
		ElapsedMs:            elapsed.Milliseconds(),
		CompletedAt:          time.Now().Format(time.RFC3339),
	}
	reportPath := filepath.Join(cleanOut, "remote-payload-extract-report.json")
	res.ReportJSONPath = reportPath
	if raw, jErr := json.MarshalIndent(res, "", "  "); jErr == nil {
		_ = os.WriteFile(reportPath, raw, 0o644)
	}
	if progress != nil {
		progress(100, fmt.Sprintf("远程按需提取完成（%d 个分区，HTTP 传输 %d 字节）", len(results), res.HTTPBytesTransferred))
	}
	return res, nil
}
