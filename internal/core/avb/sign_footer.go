package avb

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/binary"
	"fmt"
	"hash"
	"io"
	"os"

	"omniforge/internal/core/apperr"
)

const avbRawBlockBytes = int64(4096)

type FooterSigningDetails struct {
	Sparse         bool                `json:"sparse"`
	TemplateSparse bool                `json:"templateSparse"`
	PayloadSparse  bool                `json:"payloadSparse"`
	LogicalBytes   int64               `json:"logicalBytes"`
	LogicalSHA256  string              `json:"logicalSha256"`
	Partition      string              `json:"partition"`
	PayloadSHA256  string              `json:"payloadSha256"`
	Before         Footer              `json:"before"`
	After          Footer              `json:"after"`
	Content        HashResult          `json:"content"`
	Hashtree       *HashtreeDescriptor `json:"hashtree,omitempty"`
}

type hashFooterImage struct {
	sparse     bool
	fileBytes  int64
	logicalSHA string
	standaloneImage
	footer     Footer
	partition  string
	hash       HashDescriptor
	tree       *HashtreeDescriptor
	payloadSHA string
	content    HashResult
}

// SignHashFooter wraps a modified Raw or Sparse payload in the original image's
// partition layout, updating the embedded hash or rebuilding its hash tree.
func SignHashFooter(ctx context.Context, templatePath, payloadPath, keyPath, fingerprint, output string, progress func(float64, string)) (SignResult, error) {
	if progress == nil {
		progress = func(float64, string) {}
	}
	key, err := selectedSigningKey(keyPath, fingerprint)
	if err != nil {
		return SignResult{}, err
	}
	defer clearPrivateKey(key.private)
	progress(5, "正在核对原镜像的 Footer、签名和分区摘要")
	template, err := readHashFooter(ctx, templatePath, func(ratio float64) {
		progress(5+14*ratio, "正在核对原分区的哈希 Footer")
	})
	if err != nil {
		return SignResult{}, apperr.Wrap(apperr.CodeAVBDescriptorFailed, "无法使用该 Footer 模板。"+err.Error(), templatePath, err)
	}
	if err := template.validateSigningKey(key.info, templatePath); err != nil {
		return SignResult{}, err
	}
	payload, err := os.Open(payloadPath)
	if err != nil {
		return SignResult{}, err
	}
	defer payload.Close()
	info, err := payload.Stat()
	if err != nil || !info.Mode().IsRegular() || info.Size() <= 0 {
		return SignResult{}, apperr.Wrap(apperr.CodeInvalidPath, "请选择非空的分区内容。", payloadPath, err)
	}
	input, payloadSparse, err := footerReader(ctx, payload, info.Size())
	if err != nil || input.Size() == 0 {
		return SignResult{}, apperr.Wrap(apperr.CodeUnsupportedFormat, "无法读取分区内容或 Sparse 结构。", payloadPath, err)
	}
	payloadMetadata, err := ReadImageMetadata(input, input.Size())
	if err != nil || payloadMetadata.Kind != "none" {
		return SignResult{}, apperr.Wrap(apperr.CodeInvalidPath, "请选择未附 AVB 元数据的分区内容。", payloadPath, err)
	}
	if input.Size() > template.bytes-2*avbRawBlockBytes {
		return SignResult{}, apperr.New(apperr.CodeAVBSignFailed, "修改后的分区内容超过模板可用容量。", payloadPath)
	}
	metadataOffset := roundAVBBlock(input.Size())

	out, err := os.OpenFile(output, os.O_CREATE|os.O_EXCL|os.O_RDWR, 0644)
	if err != nil {
		return SignResult{}, apperr.Wrap(apperr.CodeAVBSignFailed, "无法新建 Footer 签名成品。", output, err)
	}
	complete := false
	defer func() {
		_ = out.Close()
		if !complete {
			_ = os.Remove(output)
		}
	}()
	rawSHA := sha256.New()
	var salted hash.Hash
	writer := io.MultiWriter(out, rawSHA)
	if template.tree == nil {
		salted = imageHashAlgorithm(template.hash.Algorithm).New()
		_, _ = salted.Write(template.hash.Salt)
		writer = io.MultiWriter(writer, salted)
	}
	progress(20, "正在复制 分区内容并重算 AVB 摘要")
	if err := streamSignedPayload(ctx, input, writer, input.Size(), progress); err != nil {
		return SignResult{}, err
	}
	current, err := os.Stat(payloadPath)
	if err != nil || !os.SameFile(info, current) || current.Size() != info.Size() || !current.ModTime().Equal(info.ModTime()) {
		return SignResult{}, apperr.Wrap(apperr.CodeCorruptedInput, "分区内容在签名期间发生变化。", payloadPath, err)
	}
	updated := template.standaloneImage
	if template.tree != nil {
		tree, err := buildFooterTree(ctx, out, *template.tree, input.Size(), template.bytes, progress)
		if err != nil {
			return SignResult{}, apperr.Wrap(apperr.CodeAVBSignFailed, "生成分区哈希树失败。"+err.Error(), output, err)
		}
		metadataOffset = int64(tree.TreeOffset + tree.TreeBytes)
		updated.descriptors = updateTreeDescriptor(template.descriptors, template.partition, tree)
	} else {
		updated.descriptors = updateHashDescriptor(template.descriptors, template.partition, uint64(input.Size()), salted.Sum(nil))
	}
	progress(75, "正在签名并写入新的分区 Footer")
	signed, err := signBlocks(updated, key)
	if err != nil {
		return SignResult{}, err
	}
	metadataBytes := int64(headerSize + len(signed.auth) + len(signed.aux))
	if roundAVBBlock(metadataBytes) > template.bytes-avbRawBlockBytes-metadataOffset {
		return SignResult{}, apperr.New(apperr.CodeAVBSignFailed, "签名元数据和 Footer 无法放入模板的分区容量。", payloadPath)
	}
	if _, err := out.Seek(metadataOffset, io.SeekStart); err != nil {
		return SignResult{}, err
	}
	if err := writeSigned(out, signed, template.bytes); err != nil {
		return SignResult{}, err
	}
	footer := Footer{OriginalBytes: uint64(input.Size()), VBMetaOffset: uint64(metadataOffset), VBMetaBytes: uint64(metadataBytes)}
	encoded := encodeFooter(footer)
	if _, err := out.WriteAt(encoded[:], template.bytes-footerSize); err != nil {
		return SignResult{}, err
	}
	if err := out.Close(); err != nil {
		return SignResult{}, err
	}
	progress(78, "正在解回核对 Footer、内容摘要和签名")
	verified, err := readHashFooter(ctx, output, func(ratio float64) {
		progress(78+20*ratio, "正在回读成品并核对分区摘要")
	})
	if err != nil || verified.footer != footer || verified.bytes != template.bytes ||
		(template.tree != nil && verified.payloadSHA != fmt.Sprintf("%x", rawSHA.Sum(nil))) ||
		verified.info.SignatureStatus != "valid" || verified.info.PublicKeySHA256 != key.info.SHA256 ||
		!bytes.Equal(verified.blocks.header[112:], template.blocks.header[112:]) ||
		!bytes.Equal(verified.descriptors, updated.descriptors) || !bytes.Equal(verified.keyMetadata, template.keyMetadata) {
		return SignResult{}, apperr.Wrap(apperr.CodeAVBSignFailed, "Footer 签名成品未通过回读核对。", output, err)
	}
	complete = true
	return SignResult{
		SourceSHA256: template.sha256, ImageSHA256: verified.sha256, ImageBytes: verified.bytes,
		DescriptorsSHA256: fmt.Sprintf("%x", sha256.Sum256(verified.descriptors)),
		Key:               key.info, Before: template.info, After: verified.info,
		Footer: &FooterSigningDetails{
			TemplateSparse: template.sparse, PayloadSparse: payloadSparse, LogicalBytes: verified.bytes, LogicalSHA256: verified.logicalSHA,
			Partition: template.partition, PayloadSHA256: fmt.Sprintf("%x", rawSHA.Sum(nil)),
			Before: template.footer, After: verified.footer, Content: verified.content, Hashtree: verified.tree,
		},
	}, nil
}

func streamSignedPayload(ctx context.Context, input io.Reader, output io.Writer, size int64, progress func(float64, string)) error {
	buffer := make([]byte, 256<<10)
	for remaining := size; remaining > 0; {
		if err := ctx.Err(); err != nil {
			return err
		}
		n, err := io.ReadFull(input, buffer[:min(int64(len(buffer)), remaining)])
		if err != nil {
			return err
		}
		if _, err := output.Write(buffer[:n]); err != nil {
			return err
		}
		remaining -= int64(n)
		if remaining == 0 || (size-remaining)%(32<<20) == 0 {
			progress(20+35*float64(size-remaining)/float64(size), "正在流式写入分区内容")
		}
	}
	return nil
}

func readHashFooter(ctx context.Context, path string, progress func(float64)) (hashFooterImage, error) {
	source, err := os.Open(path)
	if err != nil {
		return hashFooterImage{}, err
	}
	defer source.Close()
	st, err := source.Stat()
	if err != nil || !st.Mode().IsRegular() {
		return hashFooterImage{}, fmt.Errorf("需要普通镜像文件")
	}
	file, encoded, err := footerReader(ctx, source, st.Size())
	if err != nil {
		return hashFooterImage{}, err
	}
	if file.Size()%avbRawBlockBytes != 0 || file.Size() < 2*avbRawBlockBytes {
		return hashFooterImage{}, fmt.Errorf("分区文件长度需要按 4096 字节对齐")
	}
	report, err := ReadImageMetadata(file, file.Size())
	if err != nil {
		return hashFooterImage{}, err
	}
	if report.Footer == nil || report.Footer.OriginalBytes == 0 || report.Footer.VBMetaOffset%uint64(avbRawBlockBytes) != 0 {
		return hashFooterImage{}, fmt.Errorf("未读到受支持的 Raw Footer 布局")
	}
	footer := *report.Footer
	offset, metadataBytes := int64(footer.VBMetaOffset), int64(footer.VBMetaBytes)
	if roundAVBBlock(metadataBytes) > file.Size()-avbRawBlockBytes-offset {
		return hashFooterImage{}, fmt.Errorf("vbmeta 与原镜像 Footer 区域重叠")
	}
	blocks, err := readVBMetaBlocks(io.NewSectionReader(file, offset, metadataBytes))
	if err != nil {
		return hashFooterImage{}, err
	}
	image, err := parseSigningImage(blocks)
	if err != nil || image.metadataBytes() != metadataBytes {
		return hashFooterImage{}, fmt.Errorf("Footer 声明的 vbmeta 长度不一致")
	}
	if len(image.info.Descriptors) != 1 {
		return hashFooterImage{}, fmt.Errorf("模板需要一个分区哈希或哈希树描述符")
	}
	desc := image.info.Descriptors[0]
	result := hashFooterImage{footer: footer, partition: desc.Partition, tree: desc.Hashtree}
	h := sha256.New()
	var digest io.Writer = h
	if progress != nil {
		digest = io.MultiWriter(h, &imageDigestProgress{ctx: ctx, total: file.Size(), report: func(ratio float64) {
			if desc.Hashtree != nil {
				ratio = 0.5 + ratio/2
			}
			progress(ratio)
		}})
	}
	stream := io.TeeReader(file, digest)
	switch {
	case desc.Hashtree != nil:
		spec := *desc.Hashtree
		if err := validateTreeTemplate(image.info, footer, spec); err != nil {
			return hashFooterImage{}, err
		}
		result.content, err = checkHashtree(ctx, file, offset, spec, func(ratio float64) {
			if progress != nil {
				progress(ratio / 2)
			}
		})
		if err != nil {
			return hashFooterImage{}, err
		}
		if result.content.Status != "match" {
			return hashFooterImage{}, fmt.Errorf("原有哈希树未通过核对。%s", result.content.Reason)
		}
		payloadHash := sha256.New()
		if _, err := io.CopyN(payloadHash, stream, int64(footer.OriginalBytes)); err != nil {
			return hashFooterImage{}, err
		}
		result.payloadSHA = fmt.Sprintf("%x", payloadHash.Sum(nil))
		if _, err := io.CopyN(paddingWriter{ctx: ctx}, stream, int64(spec.ImageBytes-footer.OriginalBytes)); err != nil {
			return hashFooterImage{}, err
		}
		if _, err := io.CopyN(io.Discard, stream, int64(spec.TreeBytes)); err != nil {
			return hashFooterImage{}, err
		}
	case desc.Hash != nil:
		result.hash = *desc.Hash
		if result.hash.ImageBytes != footer.OriginalBytes {
			return hashFooterImage{}, fmt.Errorf("哈希描述符和 Footer 的原始数据长度不一致")
		}
		content, err := CheckHashes(ctx, stream, int64(footer.OriginalBytes), []HashDescriptor{result.hash})
		if err != nil {
			return hashFooterImage{}, err
		}
		result.content = content[0]
		if result.content.Status != "match" {
			return hashFooterImage{}, fmt.Errorf("分区原有哈希未通过对账")
		}
		if _, err := io.CopyN(paddingWriter{ctx: ctx}, stream, offset-int64(footer.OriginalBytes)); err != nil {
			return hashFooterImage{}, err
		}
	default:
		return hashFooterImage{}, fmt.Errorf("模板缺少分区哈希或哈希树描述符")
	}
	footerStart := file.Size() - footerSize
	if _, err := io.CopyN(io.Discard, stream, metadataBytes); err != nil {
		return hashFooterImage{}, err
	}
	if _, err := io.CopyN(paddingWriter{ctx: ctx}, stream, footerStart-offset-metadataBytes); err != nil {
		return hashFooterImage{}, err
	}
	actual := [footerSize]byte{}
	if _, err := io.ReadFull(stream, actual[:]); err != nil {
		return hashFooterImage{}, err
	}
	if actual != encodeFooter(footer) {
		return hashFooterImage{}, fmt.Errorf("Footer 版本或保留字段暂未支持")
	}
	result.logicalSHA = fmt.Sprintf("%x", h.Sum(nil))
	result.fileBytes = st.Size()
	result.sparse = encoded
	if encoded {
		h.Reset()
		if _, err := io.Copy(io.MultiWriter(h, &imageDigestProgress{ctx: ctx, total: st.Size(), report: func(float64) {}}), source); err != nil {
			return hashFooterImage{}, err
		}
	}
	current, err := os.Stat(path)
	if err != nil || !os.SameFile(st, current) || current.Size() != st.Size() || !current.ModTime().Equal(st.ModTime()) {
		return hashFooterImage{}, fmt.Errorf("分区文件在核对期间发生变化")
	}
	image.bytes, image.sha256 = file.Size(), fmt.Sprintf("%x", h.Sum(nil))
	result.standaloneImage = image
	return result, ctx.Err()
}

type imageDigestProgress struct {
	ctx               context.Context
	total, read, last int64
	report            func(float64)
}

func (p *imageDigestProgress) Write(data []byte) (int, error) {
	if p.ctx != nil && p.ctx.Err() != nil {
		return 0, p.ctx.Err()
	}
	p.read += int64(len(data))
	if p.read-p.last >= 32<<20 || p.read == p.total {
		p.last = p.read
		p.report(float64(p.read) / float64(p.total))
	}
	return len(data), nil
}

func encodeFooter(footer Footer) [footerSize]byte {
	var data [footerSize]byte
	copy(data[:], "AVBf")
	binary.BigEndian.PutUint32(data[4:], 1)
	binary.BigEndian.PutUint64(data[12:], footer.OriginalBytes)
	binary.BigEndian.PutUint64(data[20:], footer.VBMetaOffset)
	binary.BigEndian.PutUint64(data[28:], footer.VBMetaBytes)
	return data
}

func roundAVBBlock(size int64) int64 {
	return (size + avbRawBlockBytes - 1) &^ (avbRawBlockBytes - 1)
}

// AddHashFooterRequest configures `avbtool add_hash_footer`-style signing for a raw partition image
// (such as MTK custom boot.img) without requiring a pre-existing signed footer template.
type AddHashFooterRequest struct {
	ImagePath     string
	PartitionName string
	PartitionSize int64 // Must match target device partition size in bytes (>0, multiple of 4096)
	KeyPath       string
	KeySHA256     string
	OutputPath    string
	Props         map[string]string // Optional AVB prop descriptors, e.g. com.android.build.boot.*
}

func buildPropDescriptorBytes(key, value string) []byte {
	kBytes := []byte(key)
	vBytes := []byte(value)
	bodyLen := 16 + len(kBytes) + 1 + len(vBytes) + 1
	padded := (bodyLen + 7) &^ 7
	desc := make([]byte, 16+padded)
	binary.BigEndian.PutUint64(desc[0:], 0) // AVB_DESCRIPTOR_TAG_PROPERTY
	binary.BigEndian.PutUint64(desc[8:], uint64(padded))
	binary.BigEndian.PutUint64(desc[16:], uint64(len(kBytes)))
	binary.BigEndian.PutUint64(desc[24:], uint64(len(vBytes)))
	pos := 32
	pos += copy(desc[pos:], kBytes)
	pos++ // NUL terminator
	copy(desc[pos:], vBytes)
	return desc
}

func buildHashDescriptorBytes(partition string, imageSize uint64, salt, digest []byte) []byte {
	bodyLen := 116 + len(partition) + len(salt) + len(digest)
	padded := (bodyLen + 7) &^ 7
	desc := make([]byte, 16+padded)
	binary.BigEndian.PutUint64(desc[0:], 2) // AVB_DESCRIPTOR_TAG_HASH
	binary.BigEndian.PutUint64(desc[8:], uint64(padded))
	binary.BigEndian.PutUint64(desc[16:], imageSize)
	copy(desc[24:], "sha256")
	binary.BigEndian.PutUint32(desc[56:], uint32(len(partition)))
	binary.BigEndian.PutUint32(desc[60:], uint32(len(salt)))
	binary.BigEndian.PutUint32(desc[64:], uint32(len(digest)))
	pos := 132
	pos += copy(desc[pos:], partition)
	pos += copy(desc[pos:], salt)
	copy(desc[pos:], digest)
	return desc
}

// AddHashFooter builds and signs an AVB2 hash footer for a raw boot/partition image with the
// exact caller-specified PartitionSize and optional AVB property descriptors.
func AddHashFooter(ctx context.Context, req AddHashFooterRequest, progress func(float64, string)) (SignResult, error) {
	if progress == nil {
		progress = func(float64, string) {}
	}
	if req.PartitionName == "" {
		return SignResult{}, apperr.New(apperr.CodeInvalidPath, "请指定 AVB hash footer 分区名称（如 boot）。", "")
	}
	if req.PartitionSize <= 0 || req.PartitionSize%avbRawBlockBytes != 0 {
		return SignResult{}, apperr.New(apperr.CodeInvalidPath, "boot AVB hash footer 必须指定目标机原厂分区精确大小（大于 0 且为 4096 字节整数倍）。", fmt.Sprintf("partitionSize=%d", req.PartitionSize))
	}
	key, err := selectedSigningKey(req.KeyPath, req.KeySHA256)
	if err != nil {
		return SignResult{}, err
	}
	defer clearPrivateKey(key.private)

	payloadData, err := os.ReadFile(req.ImagePath)
	if err != nil {
		return SignResult{}, apperr.Wrap(apperr.CodeFileNotFound, "无法读取待签名的分区镜像。", req.ImagePath, err)
	}
	if len(payloadData) == 0 {
		return SignResult{}, apperr.New(apperr.CodeInvalidPath, "待签名的分区镜像为空。", req.ImagePath)
	}
	origSize := int64(len(payloadData))
	vbOffset := roundAVBBlock(origSize)
	if vbOffset+2*avbRawBlockBytes > req.PartitionSize {
		return SignResult{}, apperr.New(apperr.CodeAVBSignFailed, fmt.Sprintf("镜像大小（%d 字节）加上 AVB Footer 超过指定分区大小（%d 字节）。", origSize, req.PartitionSize), req.ImagePath)
	}

	progress(20, "正在计算分区内容 SHA-256 与构建 AVB 描述符")
	// Deterministic 32-byte salt derived from partition name + payload digest so signing is reproducible.
	pSum := sha256.Sum256(payloadData)
	saltSum := sha256.Sum256(append([]byte(req.PartitionName+":"), pSum[:]...))
	salt := saltSum[:16]

	h := sha256.New()
	h.Write(salt)
	h.Write(payloadData)
	digest := h.Sum(nil)

	var descs []byte
	descs = append(descs, buildHashDescriptorBytes(req.PartitionName, uint64(origSize), salt, digest)...)
	if len(req.Props) > 0 {
		keys := make([]string, 0, len(req.Props))
		for k := range req.Props {
			if k != "" && req.Props[k] != "" {
				keys = append(keys, k)
			}
		}
		for i := 0; i < len(keys); i++ {
			for j := i + 1; j < len(keys); j++ {
				if keys[j] < keys[i] {
					keys[i], keys[j] = keys[j], keys[i]
				}
			}
		}
		for _, k := range keys {
			descs = append(descs, buildPropDescriptorBytes(k, req.Props[k])...)
		}
	}

	auxLen := (len(descs) + 63) &^ 63
	unsigned := make([]byte, 256+auxLen)
	copy(unsigned[0:4], "AVB0")
	binary.BigEndian.PutUint32(unsigned[4:8], 1)
	binary.BigEndian.PutUint64(unsigned[20:28], uint64(auxLen))
	binary.BigEndian.PutUint64(unsigned[104:112], uint64(len(descs)))
	copy(unsigned[256:], descs)

	tmpUnsigned := req.OutputPath + ".vbmeta.unsigned"
	tmpSigned := req.OutputPath + ".vbmeta.signed"
	defer os.Remove(tmpUnsigned)
	defer os.Remove(tmpSigned)
	if err := os.WriteFile(tmpUnsigned, unsigned, 0o600); err != nil {
		return SignResult{}, apperr.Wrap(apperr.CodeAVBSignFailed, "无法写入临时未签名 VBMeta。", tmpUnsigned, err)
	}
	progress(45, "正在使用自备密钥签名 AVB VBMeta 块")
	signRes, err := SignStandalone(ctx, tmpUnsigned, req.KeyPath, req.KeySHA256, tmpSigned, nil)
	if err != nil {
		return SignResult{}, err
	}
	vbBytes, err := os.ReadFile(tmpSigned)
	if err != nil {
		return SignResult{}, err
	}
	vbBlockLen := roundAVBBlock(int64(len(vbBytes)))
	if vbOffset+vbBlockLen+avbRawBlockBytes > req.PartitionSize {
		return SignResult{}, apperr.New(apperr.CodeAVBSignFailed, fmt.Sprintf("签名后总大小（%d 字节）超过指定分区容量（%d 字节）。", vbOffset+vbBlockLen+avbRawBlockBytes, req.PartitionSize), req.OutputPath)
	}

	progress(75, "正在组装带 AVB Hash Footer 的分区镜像")
	outF, err := os.OpenFile(req.OutputPath, os.O_CREATE|os.O_EXCL|os.O_RDWR, 0o644)
	if err != nil {
		return SignResult{}, apperr.Wrap(apperr.CodeAVBSignFailed, "无法创建带 Footer 的输出镜像。", req.OutputPath, err)
	}
	success := false
	defer func() {
		_ = outF.Close()
		if !success {
			_ = os.Remove(req.OutputPath)
		}
	}()
	if err := outF.Truncate(req.PartitionSize); err != nil {
		return SignResult{}, err
	}
	if _, err := outF.WriteAt(payloadData, 0); err != nil {
		return SignResult{}, err
	}
	if _, err := outF.WriteAt(vbBytes, vbOffset); err != nil {
		return SignResult{}, err
	}
	footer := Footer{
		OriginalBytes: uint64(origSize),
		VBMetaOffset:  uint64(vbOffset),
		VBMetaBytes:   uint64(len(vbBytes)),
	}
	encFooter := encodeFooter(footer)
	if _, err := outF.WriteAt(encFooter[:], req.PartitionSize-footerSize); err != nil {
		return SignResult{}, err
	}
	if err := outF.Sync(); err != nil {
		return SignResult{}, err
	}
	if err := outF.Close(); err != nil {
		return SignResult{}, err
	}
	success = true

	progress(95, "正在回读校验已签名的 AVB Hash Footer")
	insp, err := InspectImage(ctx, req.OutputPath)
	if err != nil || insp.Metadata == nil || insp.Metadata.SignatureStatus != "valid" {
		_ = os.Remove(req.OutputPath)
		return SignResult{}, apperr.Wrap(apperr.CodeAVBSignFailed, "已生成的 AVB Hash Footer 回读校验未通过。", req.OutputPath, err)
	}
	signRes.ImageBytes = req.PartitionSize
	if finalBytes, rErr := os.ReadFile(req.OutputPath); rErr == nil {
		fSum := sha256.Sum256(finalBytes)
		signRes.ImageSHA256 = fmt.Sprintf("%x", fSum[:])
	}
	signRes.After = *insp.Metadata
	progress(100, "boot AVB Hash Footer 签名完成")
	return signRes, nil
}
