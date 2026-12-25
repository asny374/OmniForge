// Package fastboot reads Xiaomi fastboot archives without running bundled scripts.
package fastboot

import (
	"archive/tar"
	"bufio"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"io"
	"maps"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"sync"

	"omniforge/internal/core/apperr"
	"omniforge/internal/core/avb"
	"omniforge/internal/core/imgengine"
	"omniforge/internal/core/rommeta"
	"omniforge/internal/core/sparse"
)

const (
	fastbootReadBufBytes     = 4 << 20  // 4 MiB pipelined read chunk
	fastbootPipelineChunks   = 3        // 3 chunks in flight between disk/SHA-256 and gzip/tar
	earlyStopMinArchiveBytes = 32 << 20 // 32 MiB threshold for early-stop extraction
	maxPreviewCacheEntries   = 8
)

var errStopScan = errors.New("stop scan early")

type previewCacheKey struct {
	path    string
	size    int64
	modNano int64
}

type previewCacheEntry struct {
	key     previewCacheKey
	preview Preview
}

var (
	previewCacheMu sync.Mutex
	previewCache   []previewCacheEntry
)

func getCachedPreview(key previewCacheKey) (Preview, bool) {
	previewCacheMu.Lock()
	defer previewCacheMu.Unlock()
	for i, entry := range previewCache {
		if entry.key == key {
			if i > 0 {
				copy(previewCache[1:i+1], previewCache[0:i])
				previewCache[0] = entry
			}
			return clonePreview(entry.preview), true
		}
	}
	return Preview{}, false
}

func putCachedPreview(key previewCacheKey, p Preview) {
	cloned := clonePreview(p)
	previewCacheMu.Lock()
	defer previewCacheMu.Unlock()
	// Evict any existing entry for the same path (including stale size/mtime) to keep LRU fresh.
	filtered := previewCache[:0]
	for _, entry := range previewCache {
		if entry.key.path != key.path {
			filtered = append(filtered, entry)
		}
	}
	previewCache = append([]previewCacheEntry{{key: key, preview: cloned}}, filtered...)
	if len(previewCache) > maxPreviewCacheEntries {
		previewCache = previewCache[:maxPreviewCacheEntries]
	}
}

func clonePreview(p Preview) Preview {
	cp := p
	cp.Images = slices.Clone(p.Images)
	cp.AVB = cloneAVBOverview(p.AVB)
	if p.ROMInfo != nil {
		info := *p.ROMInfo
		info.Notes = slices.Clone(p.ROMInfo.Notes)
		cp.ROMInfo = &info
	}
	if p.superMaps != nil {
		cp.superMaps = maps.Clone(p.superMaps)
	}
	if p.checksumFiles != nil {
		cp.checksumFiles = make(map[string][]byte, len(p.checksumFiles))
		for k, v := range p.checksumFiles {
			cp.checksumFiles[k] = bytes.Clone(v)
		}
	}
	if p.preScannedFooters != nil {
		cp.preScannedFooters = make(map[string]preScannedFooter, len(p.preScannedFooters))
		for k, v := range p.preScannedFooters {
			cp.preScannedFooters[k] = preScannedFooter{
				resolved: v.resolved,
				entry:    cloneVBMetaEntry(v.entry),
			}
		}
	}
	return cp
}

func cloneAVBOverview(o AVBOverview) AVBOverview {
	cp := AVBOverview{
		imageMembers: slices.Clone(o.imageMembers),
	}
	if o.VBMeta != nil {
		cp.VBMeta = make([]VBMetaEntry, len(o.VBMeta))
		for i, e := range o.VBMeta {
			cp.VBMeta[i] = cloneVBMetaEntry(e)
		}
	}
	if o.References != nil {
		cp.References = make([]AVBReference, len(o.References))
		for i, ref := range o.References {
			r := ref
			if ref.RollbackLocation != nil {
				v := *ref.RollbackLocation
				r.RollbackLocation = &v
			}
			if ref.KeyMatches != nil {
				v := *ref.KeyMatches
				r.KeyMatches = &v
			}
			if ref.hash != nil {
				h := cloneHashDescriptor(*ref.hash)
				r.hash = &h
			}
			if ref.hashtree != nil {
				ht := cloneHashtreeDescriptor(*ref.hashtree)
				r.hashtree = &ht
			}
			cp.References[i] = r
		}
	}
	return cp
}

func cloneVBMetaEntry(e VBMetaEntry) VBMetaEntry {
	cp := e
	if e.Footer != nil {
		f := *e.Footer
		cp.Footer = &f
	}
	if e.Metadata != nil {
		m := *e.Metadata
		if e.Metadata.Descriptors != nil {
			m.Descriptors = make([]avb.Descriptor, len(e.Metadata.Descriptors))
			for i, d := range e.Metadata.Descriptors {
				dc := d
				if d.RollbackLocation != nil {
					v := *d.RollbackLocation
					dc.RollbackLocation = &v
				}
				if d.Hash != nil {
					h := cloneHashDescriptor(*d.Hash)
					dc.Hash = &h
				}
				if d.Hashtree != nil {
					ht := cloneHashtreeDescriptor(*d.Hashtree)
					dc.Hashtree = &ht
				}
				m.Descriptors[i] = dc
			}
		}
		cp.Metadata = &m
	}
	return cp
}

func cloneHashDescriptor(h avb.HashDescriptor) avb.HashDescriptor {
	cp := h
	cp.Salt = bytes.Clone(h.Salt)
	cp.Digest = bytes.Clone(h.Digest)
	return cp
}

func cloneHashtreeDescriptor(ht avb.HashtreeDescriptor) avb.HashtreeDescriptor {
	cp := ht
	cp.HashDescriptor = cloneHashDescriptor(ht.HashDescriptor)
	return cp
}

type Image struct {
	Member       string `json:"member"`
	Name         string `json:"name"`
	Bytes        int64  `json:"bytes"`
	LogicalBytes int64  `json:"logicalBytes"`
	Sparse       bool   `json:"sparse"`
	FormatIssue  bool   `json:"formatIssue,omitempty"`
	Filesystem   string `json:"filesystem,omitempty"`
}

type Preview struct {
	Source            string        `json:"source"`
	SHA256            string        `json:"sha256"`
	Images            []Image       `json:"images"`
	AVB               AVBOverview   `json:"avb"`
	ROMInfo           *rommeta.Info `json:"romInfo,omitempty"`
	superMaps         map[string]bool
	checksumFiles     map[string][]byte
	sourceSize        int64
	sourceModNano     int64
	preScannedFooters map[string]preScannedFooter
}

func Inspect(ctx context.Context, source string, progress func(int)) (Preview, error) {
	return InspectWithScratch(ctx, source, "", progress)
}

func InspectWithScratch(ctx context.Context, source, scratch string, progress func(int)) (Preview, error) {
	return inspectArchive(ctx, source, scratch, progress, nil)
}

func inspectArchive(ctx context.Context, source, scratch string, progress func(int), inventory map[string]MemberDigest) (Preview, error) {
	abs, err := filepath.Abs(source)
	if err != nil {
		return Preview{}, err
	}
	if err := ctx.Err(); err != nil {
		return Preview{}, err
	}
	var preKey previewCacheKey
	var hasPreStat bool
	if st, stErr := os.Stat(abs); stErr == nil && st.Mode().IsRegular() {
		preKey = previewCacheKey{path: abs, size: st.Size(), modNano: st.ModTime().UnixNano()}
		hasPreStat = true
		if inventory == nil {
			if cached, hit := getCachedPreview(preKey); hit {
				if progress != nil {
					progress(100)
				}
				return cached, nil
			}
		}
	}
	scripts := make(map[string]bool)
	images := make(map[string][]Image)
	vbmeta := make(map[string][]VBMetaEntry)
	seen := make(map[string]bool)
	preScannedFooters := make(map[string]preScannedFooter)
	tailRing := newTailRingBuffer(tailWindowBytes)
	scratchBuf := make([]byte, 256<<10)
	var superMaps map[string]bool
	const (
		maxChecksumFileBytes  = 1 << 20
		maxChecksumFilesTotal = 64
		maxChecksumBytesTotal = 8 << 20
	)
	checksums := make(map[string][]byte)
	var checksumBytes int64
	visit := func(hdr *tar.Header, body io.Reader) error {
		member, ok := regularMember(hdr)
		if !ok {
			return nil
		}
		folder, name := path.Split(member)
		folder = strings.TrimSuffix(folder, "/")
		lower := strings.ToLower(name)
		switch {
		case strings.HasPrefix(lower, "flash_all") &&
			(strings.HasSuffix(lower, ".bat") || strings.HasSuffix(lower, ".sh")):
			scripts[folder] = true
		case lower == "super_map.csv.txt" || lower == "super_map.csv":
			if superMaps == nil {
				superMaps = make(map[string]bool)
			}
			superMaps[path.Dir(member)] = true
		case lower == "md5sum.xml" || lower == "crclist.txt" || lower == "sparsecrclist.txt" || lower == "flash_gen_crc_list.py":
			_, duplicate := checksums[member]
			if duplicate {
				checksumBytes -= int64(len(checksums[member]))
				checksums[member] = nil
				break
			}
			if len(checksums) >= maxChecksumFilesTotal {
				break
			}
			checksums[member] = nil
			if hdr.Size > 0 && hdr.Size <= maxChecksumFileBytes && checksumBytes+hdr.Size <= maxChecksumBytesTotal {
				data, err := io.ReadAll(io.LimitReader(body, hdr.Size))
				if err != nil {
					return err
				}
				checksums[member] = data
				checksumBytes += int64(len(data))
			}
		case path.Base(folder) == "images" && (strings.HasSuffix(lower, ".img") && hdr.Size > 0 || superShardName.MatchString(lower)):
			if seen[member] {
				return apperr.New(apperr.CodeCorruptedInput, "线刷包包含重复的镜像路径。", member)
			}
			seen[member] = true
			root := path.Dir(folder)
			if root == "." {
				root = ""
			}
			img := Image{Member: member, Name: name, Bytes: hdr.Size, LogicalBytes: hdr.Size}
			isVBMeta := isVBMetaName(name)
			if isVBMeta {
				probe := bufio.NewReaderSize(body, 4)
				magic, _ := probe.Peek(4)
				entry := VBMetaEntry{Member: member, Kind: "vbmeta"}
				if len(magic) == 4 && binary.LittleEndian.Uint32(magic) == sparse.Magic {
					entry.Issue = "包内 Sparse vbmeta 尚未展开"
					body = probe
				} else {
					meta, err := avb.ReadVBMeta(probe)
					if err != nil {
						entry.Issue = err.Error()
					} else {
						entry.Metadata = &meta
					}
					vbmeta[root] = append(vbmeta[root], entry)
					images[root] = append(images[root], img)
					return nil
				}
				vbmeta[root] = append(vbmeta[root], entry)
			}
			probe := bufio.NewReaderSize(body, 1536)
			prefix, probeErr := probe.Peek(1536)
			if probeErr != nil && probeErr != io.EOF {
				return probeErr
			}
			img.Filesystem = imgengine.FilesystemInHeader(prefix)
			sparseHeader, isSparse, err := sparse.InspectReader(bytes.NewReader(prefix))
			img.Sparse, img.FormatIssue = isSparse, err != nil
			if isSparse {
				img.Filesystem = ""
			}
			if sparseHeader != nil {
				img.LogicalBytes = sparseHeader.UncompressedBytes
			}
			images[root] = append(images[root], img)
			if !isVBMeta && lower != "super.img" && !superShardName.MatchString(lower) {
				if err := preScanMemberFooter(ctx, member, hdr.Size, img, bytes.Clone(prefix), probe, &tailRing, scratchBuf, preScannedFooters); err != nil {
					return err
				}
			}
		}
		return nil
	}
	if inventory != nil {
		visit = collectMembers(ctx, inventory, visit)
	}
	digest, err := scan(ctx, abs, func(percent int) {
		if progress != nil {
			progress(percent * 3 / 4)
		}
	}, visit)
	if err != nil {
		return Preview{}, err
	}
	var selected []Image
	var entries []VBMetaEntry
	for root, group := range images {
		if scripts[root] {
			selected = append(selected, group...)
			entries = append(entries, vbmeta[root]...)
		}
	}
	if len(selected) == 0 {
		return Preview{}, apperr.New(apperr.CodeUnsupportedFormat, "未找到同级 images 目录和 flash_all 脚本，请选择小米线刷包。", abs)
	}
	// Retain only checksum manifests belonging to recognized ROM roots (or their images dir).
	scopedChecksums := make(map[string][]byte, len(checksums))
	for member, data := range checksums {
		dir := path.Dir(member)
		if dir == "." {
			dir = ""
		}
		parent := path.Dir(dir)
		if parent == "." {
			parent = ""
		}
		if scripts[dir] || (path.Base(dir) == "images" && scripts[parent]) {
			scopedChecksums[member] = data
		}
	}
	checksums = scopedChecksums
	slices.SortFunc(selected, func(a, b Image) int { return strings.Compare(a.Member, b.Member) })

	// Retain only pre-scanned footers belonging to selected ROM images.
	scopedFooters := make(map[string]preScannedFooter, len(selected))
	for _, img := range selected {
		if ps, ok := preScannedFooters[img.Member]; ok {
			scopedFooters[img.Member] = ps
		}
	}

	entries, err = readChainedMetadata(ctx, abs, digest, scratch, selected, entries, nil, scopedFooters, progress)
	if err != nil {
		return Preview{}, err
	}
	if progress != nil {
		progress(100)
	}
	var romInfoPtr *rommeta.Info
	if info := rommeta.Inspect(abs); info.Recognized {
		romInfoPtr = &info
	}
	preview := Preview{
		Source:            abs,
		Images:            selected,
		SHA256:            digest,
		AVB:               buildAVBOverview(selected, entries),
		ROMInfo:           romInfoPtr,
		superMaps:         superMaps,
		checksumFiles:     checksums,
		preScannedFooters: scopedFooters,
	}
	if hasPreStat {
		if postSt, stErr := os.Stat(abs); stErr == nil && postSt.Mode().IsRegular() &&
			postSt.Size() == preKey.size && postSt.ModTime().UnixNano() == preKey.modNano {
			preview.sourceSize = postSt.Size()
			preview.sourceModNano = postSt.ModTime().UnixNano()
			if inventory == nil {
				putCachedPreview(preKey, preview)
			}
		}
	}
	return preview, nil
}

// Extract writes a single verified image to a caller-owned staging stream.
// The caller publishes this stream only after Extract succeeds.
func Extract(ctx context.Context, preview Preview, image Image, dest io.Writer, progress func(int)) error {
	return ExtractSelection(ctx, preview, []Image{image}, progress, func(_ Image, body io.Reader) error {
		_, err := io.Copy(dest, body)
		return err
	})
}

// ExtractSelection visits marked regular image members in one archive pass.
// The caller stages all results until the original archive fingerprint matches.
func ExtractSelection(ctx context.Context, preview Preview, selected []Image, progress func(int), extract func(Image, io.Reader) error) error {
	if len(selected) == 0 {
		return apperr.New(apperr.CodeInvalidPath, "请至少选择一个镜像。", "")
	}
	known := make(map[string]Image, len(preview.Images))
	for _, image := range preview.Images {
		known[image.Member] = image
	}
	wanted := make(map[string]Image, len(selected))
	for _, image := range selected {
		if original, ok := known[image.Member]; !ok || original != image {
			return apperr.New(apperr.CodeInvalidPath, "请选择预览中的镜像。", image.Member)
		}
		if _, duplicate := wanted[image.Member]; duplicate {
			return apperr.New(apperr.CodeInvalidPath, "所选镜像重复。", image.Member)
		}
		wanted[image.Member] = image
	}
	earlyStop := false
	if st, stErr := os.Stat(preview.Source); stErr == nil {
		if preview.sourceSize > 0 && st.Size() != preview.sourceSize {
			return changedArchive(preview.Source)
		}
		if st.Size() >= earlyStopMinArchiveBytes && preview.sourceSize == st.Size() && preview.sourceModNano == st.ModTime().UnixNano() {
			earlyStop = true
		}
	}

	found := make(map[string]bool, len(wanted))
	digest, err := scan(ctx, preview.Source, progress, func(hdr *tar.Header, body io.Reader) error {
		member, ok := regularMember(hdr)
		image, selected := wanted[member]
		if !ok || !selected {
			return nil
		}
		if found[member] || hdr.Size != image.Bytes {
			return changedArchive(preview.Source)
		}
		found[member] = true
		if err := extract(image, body); err != nil {
			return err
		}
		if earlyStop && len(found) == len(wanted) {
			return errStopScan
		}
		return nil
	})
	if earlyStop && errors.Is(err, errStopScan) {
		latest, stErr := os.Stat(preview.Source)
		if stErr != nil || latest.Size() != preview.sourceSize || latest.ModTime().UnixNano() != preview.sourceModNano || len(found) != len(wanted) {
			return changedArchive(preview.Source)
		}
		if progress != nil {
			progress(100)
		}
		return nil
	}
	if err != nil {
		return err
	}
	if len(found) != len(wanted) || digest != preview.SHA256 {
		return changedArchive(preview.Source)
	}
	return nil
}

func changedArchive(source string) error {
	return apperr.New(apperr.CodeCorruptedInput, "原线刷包已变化，请重新预览后再操作。", source)
}

// Archive paths are only identifiers. No directory or link from the archive is created.
func regularMember(hdr *tar.Header) (string, bool) {
	name := hdr.Name
	if hdr.Typeflag != tar.TypeReg && hdr.Typeflag != tar.TypeRegA && hdr.Typeflag != tar.TypeGNUSparse ||
		path.IsAbs(name) || strings.ContainsAny(name, "\\:") || slices.Contains(strings.Split(name, "/"), "..") {
		return "", false
	}
	clean := path.Clean(name)
	return clean, clean != "." && filepath.IsLocal(path.Base(clean))
}

type scanReader struct {
	ctx      context.Context
	source   io.Reader
	total    int64
	read     int64
	last     int
	progress func(int)
}

func (r *scanReader) Read(p []byte) (int, error) {
	if err := r.ctx.Err(); err != nil {
		return 0, err
	}
	n, err := r.source.Read(p)
	r.read += int64(n)
	if r.progress != nil && r.total > 0 {
		percent := min(99, int(100*float64(r.read)/float64(r.total)))
		if percent > r.last {
			r.last = percent
			r.progress(percent)
		}
	}
	return n, err
}

type pipeChunk struct {
	buf []byte
	n   int
	err error
}

// pipelinedHashReader decouples disk I/O + SHA-256 hashing onto a dedicated
// producer goroutine with recycled 4 MiB buffers so gzip + tar run concurrently.
type pipelinedHashReader struct {
	ctx       context.Context
	dataCh    chan pipeChunk
	freeCh    chan []byte
	doneCh    chan struct{}
	closeOnce sync.Once
	wg        sync.WaitGroup

	cur    []byte
	curOff int
	curLen int
	eofErr error

	digest   string
	total    int64
	read     int64
	lastPct  int
	progress func(int)
}

func newPipelinedHashReader(ctx context.Context, file *os.File, total int64, progress func(int)) *pipelinedHashReader {
	chunkSize := fastbootReadBufBytes
	if total > 0 && total < int64(chunkSize) {
		chunkSize = max(32<<10, int(total))
	}
	p := &pipelinedHashReader{
		ctx:      ctx,
		dataCh:   make(chan pipeChunk, fastbootPipelineChunks),
		freeCh:   make(chan []byte, fastbootPipelineChunks),
		doneCh:   make(chan struct{}),
		total:    total,
		progress: progress,
	}
	for range fastbootPipelineChunks {
		p.freeCh <- make([]byte, chunkSize)
	}
	p.wg.Add(1)
	go p.produce(file)
	return p
}

func (p *pipelinedHashReader) produce(file *os.File) {
	h := sha256.New()
	defer func() {
		p.digest = hex.EncodeToString(h.Sum(nil))
		close(p.dataCh)
		p.wg.Done()
	}()
	for {
		var buf []byte
		select {
		case <-p.doneCh:
			return
		case <-p.ctx.Done():
			select {
			case p.dataCh <- pipeChunk{err: p.ctx.Err()}:
			case <-p.doneCh:
			}
			return
		case buf = <-p.freeCh:
		}

		n, rErr := io.ReadFull(file, buf)
		if rErr == io.ErrUnexpectedEOF {
			rErr = io.EOF
		}
		if n > 0 {
			_, _ = h.Write(buf[:n])
		}
		select {
		case p.dataCh <- pipeChunk{buf: buf, n: n, err: rErr}:
		case <-p.doneCh:
			return
		}
		if rErr != nil {
			return
		}
	}
}

func (p *pipelinedHashReader) recycleCurrent() {
	if p.cur == nil {
		return
	}
	buf := p.cur
	p.cur = nil
	p.curOff = 0
	p.curLen = 0
	select {
	case p.freeCh <- buf:
	case <-p.doneCh:
	}
}

func (p *pipelinedHashReader) Read(dst []byte) (int, error) {
	if err := p.ctx.Err(); err != nil {
		return 0, err
	}
	for p.curOff >= p.curLen {
		p.recycleCurrent()
		if p.eofErr != nil {
			return 0, p.eofErr
		}
		select {
		case <-p.ctx.Done():
			return 0, p.ctx.Err()
		case chunk, ok := <-p.dataCh:
			if !ok {
				return 0, io.EOF
			}
			p.cur = chunk.buf
			p.curOff = 0
			p.curLen = chunk.n
			p.eofErr = chunk.err
			if p.curLen == 0 && p.eofErr != nil {
				p.recycleCurrent()
				return 0, p.eofErr
			}
		}
	}
	n := copy(dst, p.cur[p.curOff:p.curLen])
	p.curOff += n
	p.read += int64(n)
	if p.progress != nil && p.total > 0 {
		percent := min(99, int(100*float64(p.read)/float64(p.total)))
		if percent > p.lastPct {
			p.lastPct = percent
			p.progress(percent)
		}
	}
	if p.curOff >= p.curLen {
		p.recycleCurrent()
		if p.eofErr != nil {
			return n, p.eofErr
		}
	}
	return n, nil
}

func (p *pipelinedHashReader) Close() {
	p.closeOnce.Do(func() {
		close(p.doneCh)
	})
	p.wg.Wait()
}

func (p *pipelinedHashReader) Digest() string {
	p.Close()
	return p.digest
}

func scan(ctx context.Context, source string, progress func(int), visit func(*tar.Header, io.Reader) error) (string, error) {
	file, err := os.Open(source)
	if err != nil {
		return "", apperr.Wrap(apperr.CodeFileNotFound, "无法打开线刷包。", source, err)
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil || !info.Mode().IsRegular() {
		return "", apperr.Wrap(apperr.CodeInvalidPath, "请选择线刷包文件。", source, err)
	}
	pipe := newPipelinedHashReader(ctx, file, info.Size(), progress)
	defer pipe.Close()
	stream, err := gzip.NewReader(pipe)
	if err != nil {
		if ctx.Err() != nil {
			return "", ctx.Err()
		}
		return "", apperr.Wrap(apperr.CodeUnsupportedFormat, "无法读取 gzip 线刷包，请选择 .tgz 或 .tar.gz 文件。", source, err)
	}
	defer stream.Close()
	raw := &scanReader{ctx: ctx, source: stream}
	reader := tar.NewReader(raw)
	for {
		header, err := reader.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			if ctx.Err() != nil {
				return "", ctx.Err()
			}
			return "", apperr.Wrap(apperr.CodeCorruptedInput, "线刷包的 tar 数据不完整。", source, err)
		}
		if err := visit(header, reader); err != nil {
			if errors.Is(err, errStopScan) {
				return "", errStopScan
			}
			return "", err
		}
	}
	// Read to the gzip trailer to check its checksum and finish the source hash.
	if _, err := io.Copy(tarPadding{}, raw); err != nil {
		if ctx.Err() != nil {
			return "", ctx.Err()
		}
		return "", apperr.Wrap(apperr.CodeCorruptedInput, "线刷包压缩数据校验失败。", source, err)
	}
	return pipe.Digest(), nil
}

type tarPadding struct{}

func (tarPadding) Write(data []byte) (int, error) {
	for _, b := range data {
		if b != 0 {
			return 0, errors.New("unexpected data after tar end marker")
		}
	}
	return len(data), nil
}
