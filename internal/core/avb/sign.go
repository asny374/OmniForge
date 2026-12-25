package avb

import (
	"bytes"
	"context"
	"crypto"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	"encoding/binary"
	"encoding/pem"
	"fmt"
	"io"
	"math/big"
	"os"
	"path/filepath"
	"strings"

	"omniforge/internal/core/apperr"
)

const (
	FlagNone                 uint32 = 0
	FlagHashtreeDisabled     uint32 = 1 << 0
	FlagVerificationDisabled uint32 = 1 << 1
	FlagDisableAll           uint32 = FlagHashtreeDisabled | FlagVerificationDisabled
)

// DescribeFlags returns a human-readable explanation of the AVB vbmeta header flags bits
// (Spec Section 11.2: bit0=1 hashtree disabled, bit1=2 verification disabled).
func DescribeFlags(flags uint32) string {
	switch flags {
	case FlagNone:
		return "0（启用全部校验）"
	case FlagHashtreeDisabled:
		return "1（禁用 hashtree / dm-verity）"
	case FlagVerificationDisabled:
		return "2（禁用 verification）"
	case FlagDisableAll:
		return "3（同时禁用 hashtree 与 verification）"
	default:
		return fmt.Sprintf("%d（未定义的验证标志）", flags)
	}
}

type FlagsSigningDetails struct {
	Before               uint32 `json:"before"`
	After                uint32 `json:"after"`
	HashtreeDisabled     bool   `json:"hashtreeDisabled"`
	VerificationDisabled bool   `json:"verificationDisabled"`
	FstabUntouched       bool   `json:"fstabUntouched"`
}

type SigningKeyInfo struct {
	SHA256       string `json:"sha256"`
	Bits         int    `json:"bits"`
	KnownTestKey bool   `json:"knownTestKey"`
}

type SignResult struct {
	SourceSHA256      string                `json:"sourceSha256"`
	ImageSHA256       string                `json:"imageSha256"`
	ImageBytes        int64                 `json:"imageBytes"`
	DescriptorsSHA256 string                `json:"descriptorsSha256"`
	Key               SigningKeyInfo        `json:"key"`
	Before            Metadata              `json:"before"`
	After             Metadata              `json:"after"`
	Footer            *FooterSigningDetails `json:"footer,omitempty"`
	HashUpdate        *PartitionHashDetails `json:"hashUpdate,omitempty"`
	FlagsUpdate       *FlagsSigningDetails  `json:"flagsUpdate,omitempty"`
}

type signingKey struct {
	private *rsa.PrivateKey
	public  []byte
	info    SigningKeyInfo
}

func clearBigInt(v *big.Int) {
	if v != nil {
		clear(v.Bits())
		v.SetInt64(0)
	}
}

func clearPrivateKey(key *rsa.PrivateKey) {
	if key == nil {
		return
	}
	clearBigInt(key.D)
	for _, p := range key.Primes {
		clearBigInt(p)
	}
	clearBigInt(key.Precomputed.Dp)
	clearBigInt(key.Precomputed.Dq)
	clearBigInt(key.Precomputed.Qinv)
	for i := range key.Precomputed.CRTValues {
		clearBigInt(key.Precomputed.CRTValues[i].Exp)
		clearBigInt(key.Precomputed.CRTValues[i].Coeff)
		clearBigInt(key.Precomputed.CRTValues[i].R)
	}
}

func InspectSigningKey(path string) (SigningKeyInfo, error) {
	key, err := loadSigningKey(path)
	defer clearPrivateKey(key.private)
	return key.info, err
}

func selectedSigningKey(path, fingerprint string) (signingKey, error) {
	key, err := loadSigningKey(path)
	if err != nil {
		return signingKey{}, err
	}
	if fingerprint != key.info.SHA256 {
		clearPrivateKey(key.private)
		return signingKey{}, apperr.New(apperr.CodeKeyInvalid, "所选私钥的公钥指纹已变化，请重新选择。", "")
	}
	return key, nil
}

func loadSigningKey(path string) (signingKey, error) {
	const maxPEMBytes = 32 << 10
	invalid := apperr.New(apperr.CodeKeyInvalid, "请选择未加密的 PKCS#1 或 PKCS#8 RSA PEM 私钥。", "")
	file, err := os.Open(path)
	if err != nil {
		return signingKey{}, invalid
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil || !info.Mode().IsRegular() || info.Size() <= 0 || info.Size() > maxPEMBytes {
		return signingKey{}, invalid
	}
	raw, err := io.ReadAll(io.LimitReader(file, maxPEMBytes+1))
	if err != nil || len(raw) > maxPEMBytes {
		return signingKey{}, invalid
	}
	defer clear(raw)
	if strings.EqualFold(filepath.Ext(path), ".ofkey") {
		decoded, err := unprotectSigningKey(raw)
		if err != nil {
			return signingKey{}, apperr.New(apperr.CodeKeyInvalid, "无法解密本地密钥。请使用导入时的 Windows 账户，或从原始 PEM 重新导入。", "")
		}
		defer clear(decoded)
		raw = decoded
	}
	block, rest := pem.Decode(raw)
	if block == nil {
		return signingKey{}, invalid
	}
	defer clear(block.Bytes)
	if len(bytes.TrimSpace(rest)) != 0 || len(block.Headers) != 0 {
		return signingKey{}, invalid
	}
	var private *rsa.PrivateKey
	switch block.Type {
	case "RSA PRIVATE KEY":
		private, err = x509.ParsePKCS1PrivateKey(block.Bytes)
	case "PRIVATE KEY":
		var parsed any
		parsed, err = x509.ParsePKCS8PrivateKey(block.Bytes)
		private, _ = parsed.(*rsa.PrivateKey)
	}
	if err != nil || private == nil || private.N == nil {
		return signingKey{}, invalid
	}
	bits := private.N.BitLen()
	if private.E != 65537 || (bits != 2048 && bits != 4096 && bits != 8192) {
		return signingKey{}, apperr.New(apperr.CodeKeyInvalid, "AVB 签名需要指数为 65537 的 RSA 2048、4096 或 8192 位私钥。", "")
	}
	if private.N.Bit(0) == 0 || private.Validate() != nil {
		return signingKey{}, invalid
	}
	public := encodePublicKey(&private.PublicKey)
	fingerprint := fmt.Sprintf("%x", sha256.Sum256(public))
	return signingKey{private: private, public: public, info: SigningKeyInfo{
		SHA256: fingerprint, Bits: bits, KnownTestKey: KnownAOSPTestKey(fingerprint),
	}}, nil
}

// EncodePublicKey encodes an RSA public key (e=65537, odd modulus) into the AOSP AVB binary format
// including its Montgomery parameters n0inv and rr.
func EncodePublicKey(key *rsa.PublicKey) []byte {
	return encodePublicKey(key)
}

func encodePublicKey(key *rsa.PublicKey) []byte {
	bits := key.N.BitLen()
	width := bits / 8
	public := make([]byte, 8+2*width)
	radix := new(big.Int).Lsh(big.NewInt(1), 32)
	inverse := new(big.Int).ModInverse(key.N, radix)
	if inverse == nil {
		panic("avb: RSA modulus must be odd")
	}
	rr := new(big.Int).Lsh(big.NewInt(1), uint(2*bits))
	rr.Mod(rr, key.N)
	binary.BigEndian.PutUint32(public, uint32(bits))
	binary.BigEndian.PutUint32(public[4:], uint32(radix.Sub(radix, inverse).Uint64()))
	key.N.FillBytes(public[8 : 8+width])
	rr.FillBytes(public[8+width:])
	return public
}

// KnownAOSPTestKey recognizes the AVB public key fingerprint without opening a private key.
func KnownAOSPTestKey(fingerprint string) bool {
	// SHA-256 of the AVB-encoded public keys in AOSP external/avb/test/data.
	switch fingerprint {
	case "22de3994532196f61c039e90260d78a93a4c57362c7e789be928036e80b77c8c",
		"7728e30f50bfa5cea165f473175a08803f6a8346642b5aa10913e9d9e6defef6",
		"e15e2365469ce672a91d02cc8d9c2f29b787481e574d3b56ac774153d7ced614":
		return true
	}
	return false
}

// SignStandalone changes the signing key of existing vbmeta metadata. It
// preserves exact descriptor bytes, including opaque descriptors and properties.
func SignStandalone(ctx context.Context, source, keyPath, expectedKeySHA256, output string, report func(float64, string)) (SignResult, error) {
	return signStandaloneCore(ctx, source, keyPath, expectedKeySHA256, output, nil, nil, report)
}

// SignStandaloneWithFlags updates only the AVB header flags field (offset 120..124,
// bit0=hashtree disabled, bit1=verification disabled) and re-signs the standalone
// Raw vbmeta without altering descriptors, rollback parameters, or any partition fstab.
func SignStandaloneWithFlags(ctx context.Context, source, keyPath, expectedKeySHA256 string, flags uint32, output string, report func(float64, string)) (SignResult, error) {
	if flags > FlagDisableAll {
		return SignResult{}, apperr.New(apperr.CodeAVBDescriptorFailed,
			"AVB flags 仅支持 0（启用校验）、1（禁用 hashtree）、2（禁用 verification）或 3（同时禁用）。",
			fmt.Sprintf("flags=%d", flags))
	}
	return signStandaloneCore(ctx, source, keyPath, expectedKeySHA256, output, nil, &flags, report)
}

func signStandalone(ctx context.Context, source, keyPath, expectedKeySHA256, output string, update *partitionHashUpdate, report func(float64, string)) (SignResult, error) {
	return signStandaloneCore(ctx, source, keyPath, expectedKeySHA256, output, update, nil, report)
}

func signStandaloneCore(ctx context.Context, source, keyPath, expectedKeySHA256, output string, update *partitionHashUpdate, flagsOverride *uint32, report func(float64, string)) (SignResult, error) {
	if report == nil {
		report = func(float64, string) {}
	}
	key, err := selectedSigningKey(keyPath, expectedKeySHA256)
	if err != nil {
		return SignResult{}, err
	}
	defer clearPrivateKey(key.private)
	report(15, "正在读取独立 vbmeta 并锁定原有描述符")
	original, err := readStandalone(ctx, source)
	if err != nil {
		return SignResult{}, apperr.Wrap(apperr.CodeAVBDescriptorFailed, "请选择完整的 Raw 独立 vbmeta 镜像。", source, err)
	}
	if err := original.validateSigningKey(key.info, source); err != nil {
		return SignResult{}, err
	}
	expected := original
	var details *PartitionHashDetails
	if update != nil && update.childSHA != "" {
		details, expected.descriptors, err = prepareChain(ctx, original, *update, key.info.SHA256)
		if err != nil {
			return SignResult{}, err
		}
	} else if update != nil {
		details, expected.descriptors, err = preparePartitionHash(ctx, original, *update, report)
		if err != nil {
			return SignResult{}, err
		}
	}
	if flagsOverride != nil {
		binary.BigEndian.PutUint32(expected.blocks.header[120:], *flagsOverride)
		report(57, fmt.Sprintf("正在按 flags=%d 重签独立 vbmeta（不修改 fstab）", *flagsOverride))
	} else {
		report(57, "正在签名并保留原有验证策略")
	}
	signed, err := signBlocks(expected, key)
	if err != nil {
		return SignResult{}, err
	}
	metadataSize := int64(headerSize + len(signed.auth) + len(signed.aux))
	outputSize := metadataSize
	if original.bytes > original.metadataBytes() {
		if metadataSize > original.bytes {
			return SignResult{}, apperr.New(apperr.CodeAVBSignFailed, "新签名超出原镜像的填充容量。", source)
		}
		outputSize = original.bytes
	}
	if err := ctx.Err(); err != nil {
		return SignResult{}, err
	}
	file, err := os.OpenFile(output, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0644)
	if err != nil {
		return SignResult{}, apperr.Wrap(apperr.CodeAVBSignFailed, "无法新建签名成品。", output, err)
	}
	complete := false
	defer func() {
		if !complete {
			_ = os.Remove(output)
		}
	}()
	writeErr := writeSigned(file, signed, outputSize)
	closeErr := file.Close()
	if writeErr != nil {
		return SignResult{}, writeErr
	}
	if closeErr != nil {
		return SignResult{}, closeErr
	}
	report(80, "正在回读核对签名、描述符与回滚参数")
	got, err := readStandalone(ctx, output)
	if err != nil || got.info.SignatureStatus != "valid" || got.info.PublicKeySHA256 != key.info.SHA256 ||
		got.bytes != outputSize || !bytes.Equal(got.descriptors, expected.descriptors) ||
		!bytes.Equal(got.keyMetadata, original.keyMetadata) ||
		!bytes.Equal(got.blocks.header[112:120], original.blocks.header[112:120]) ||
		!bytes.Equal(got.blocks.header[120:124], expected.blocks.header[120:124]) ||
		!bytes.Equal(got.blocks.header[124:], original.blocks.header[124:]) {
		return SignResult{}, apperr.Wrap(apperr.CodeAVBSignFailed, "签名成品未通过回读核对。", output, err)
	}
	var flagsDetails *FlagsSigningDetails
	if flagsOverride != nil {
		if got.info.Flags != *flagsOverride {
			return SignResult{}, apperr.New(apperr.CodeAVBSignFailed, "成品 vbmeta flags 回读不一致。", output)
		}
		flagsDetails = &FlagsSigningDetails{
			Before:               original.info.Flags,
			After:                got.info.Flags,
			HashtreeDisabled:     got.info.Flags&FlagHashtreeDisabled != 0,
			VerificationDisabled: got.info.Flags&FlagVerificationDisabled != 0,
			FstabUntouched:       true,
		}
	}
	if details != nil && details.Kind == "chain" {
		d, err := chainTarget(got.info, details.Partition)
		if err != nil || d.PublicKeySHA256 != details.ReplacementDigest {
			return SignResult{}, apperr.Wrap(apperr.CodeAVBSignFailed, "链公钥回读不一致。", output, err)
		}
	} else if details != nil && details.Kind == "hashtree" {
		tree, err := partitionTree(got.info, details.Partition)
		if err != nil || tree.ImageBytes != details.ReplacementBytes || tree.TreeBytes != details.ReplacementTreeBytes ||
			fmt.Sprintf("%x", tree.Digest) != details.ReplacementDigest {
			return SignResult{}, apperr.Wrap(apperr.CodeAVBSignFailed, "上级 vbmeta 的哈希树布局或根摘要未通过回读核对。", output, err)
		}
	} else if details != nil {
		spec, err := findPartitionHash(got.info, details.Partition)
		if err != nil || spec.ImageBytes != details.ReplacementBytes || fmt.Sprintf("%x", spec.Digest) != details.ReplacementDigest {
			return SignResult{}, apperr.Wrap(apperr.CodeAVBSignFailed, "成品中更新的分区摘要未通过回读核对。", output, err)
		}
	}
	complete = true
	return SignResult{
		SourceSHA256: original.sha256, ImageSHA256: got.sha256, ImageBytes: got.bytes,
		DescriptorsSHA256: fmt.Sprintf("%x", sha256.Sum256(got.descriptors)),
		Key:               key.info, Before: original.info, After: got.info, HashUpdate: details, FlagsUpdate: flagsDetails,
	}, nil
}

type standaloneImage struct {
	blocks      vbmetaBlocks
	info        Metadata
	descriptors []byte
	keyMetadata []byte
	bytes       int64
	sha256      string
}

func (i standaloneImage) validateSigningKey(key SigningKeyInfo, source string) error {
	if i.info.SignatureStatus != "valid" && i.info.SignatureStatus != "unsigned" {
		return apperr.New(apperr.CodeAVBSignFailed, "原 vbmeta 的签名无效或算法暂不支持。", source)
	}
	if len(i.keyMetadata) > 0 && i.info.PublicKeySHA256 != key.SHA256 {
		return apperr.New(apperr.CodeAVBSignFailed, "原 vbmeta 含有与原公钥关联的元数据，当前无法随换钥重建。", source)
	}
	return nil
}

func parseSigningImage(blocks vbmetaBlocks) (standaloneImage, error) {
	info, err := blocks.inspect()
	if err != nil {
		return standaloneImage{}, err
	}
	image := standaloneImage{blocks: blocks, info: info}
	image.descriptors, _ = section(blocks.aux, u64(blocks.header[96:]), u64(blocks.header[104:]))
	image.keyMetadata, _ = section(blocks.aux, u64(blocks.header[80:]), u64(blocks.header[88:]))
	return image, nil
}

func (i standaloneImage) metadataBytes() int64 {
	return int64(headerSize + len(i.blocks.auth) + len(i.blocks.aux))
}

func readStandalone(ctx context.Context, path string) (standaloneImage, error) {
	file, err := os.Open(path)
	if err != nil {
		return standaloneImage{}, err
	}
	defer file.Close()
	st, err := file.Stat()
	if err != nil || !st.Mode().IsRegular() {
		return standaloneImage{}, fmt.Errorf("无法读取普通文件")
	}
	hash := sha256.New()
	reader := io.TeeReader(file, hash)
	blocks, err := readVBMetaBlocks(reader)
	if err != nil {
		return standaloneImage{}, err
	}
	image, err := parseSigningImage(blocks)
	if err != nil {
		return standaloneImage{}, err
	}
	image.bytes = st.Size()
	n, err := io.CopyBuffer(paddingWriter{ctx: ctx}, reader, make([]byte, 64<<10))
	if err != nil {
		return standaloneImage{}, err
	}
	if n != st.Size()-image.metadataBytes() {
		return standaloneImage{}, fmt.Errorf("vbmeta 文件在读取期间大小发生变化")
	}
	image.sha256 = fmt.Sprintf("%x", hash.Sum(nil))
	return image, ctx.Err()
}

type paddingWriter struct{ ctx context.Context }

func (w paddingWriter) Write(data []byte) (int, error) {
	if err := w.ctx.Err(); err != nil {
		return 0, err
	}
	for _, b := range data {
		if b != 0 {
			return 0, fmt.Errorf("vbmeta 元数据之后含有非零内容")
		}
	}
	return len(data), nil
}

func signBlocks(source standaloneImage, key signingKey) (vbmetaBlocks, error) {
	hash := crypto.SHA256
	index := uint32(1)
	if strings.HasPrefix(source.info.Algorithm, "SHA512_") {
		hash, index = crypto.SHA512, 4
	}
	switch key.info.Bits {
	case 4096:
		index++
	case 8192:
		index += 2
	}
	width := key.private.Size()
	descriptorBytes := len(source.descriptors)
	keyEnd := descriptorBytes + len(key.public)
	authSize := (hash.Size() + width + 63) &^ 63
	auxSize := (keyEnd + len(source.keyMetadata) + 63) &^ 63
	if headerSize+authSize+auxSize > maxImageSize {
		return vbmetaBlocks{}, apperr.New(apperr.CodeAVBSignFailed, "签名后的 vbmeta 元数据超过支持的大小。", "")
	}
	result := vbmetaBlocks{header: source.blocks.header, auth: make([]byte, authSize), aux: make([]byte, auxSize)}
	header := result.header[:]
	put64 := binary.BigEndian.PutUint64
	put64(header[12:], uint64(authSize))
	put64(header[20:], uint64(auxSize))
	binary.BigEndian.PutUint32(header[28:], index)
	put64(header[32:], 0)
	put64(header[40:], uint64(hash.Size()))
	put64(header[48:], uint64(hash.Size()))
	put64(header[56:], uint64(width))
	put64(header[64:], uint64(descriptorBytes))
	put64(header[72:], uint64(len(key.public)))
	put64(header[80:], uint64(keyEnd))
	put64(header[88:], uint64(len(source.keyMetadata)))
	put64(header[96:], 0)
	put64(header[104:], uint64(descriptorBytes))
	copy(result.aux, source.descriptors)
	copy(result.aux[descriptorBytes:], key.public)
	copy(result.aux[keyEnd:], source.keyMetadata)

	digest := hash.New()
	_, _ = digest.Write(header)
	_, _ = digest.Write(result.aux)
	sum := digest.Sum(nil)
	signature, err := rsa.SignPKCS1v15(rand.Reader, key.private, hash, sum)
	if err != nil {
		return vbmetaBlocks{}, apperr.Wrap(apperr.CodeAVBSignFailed, "无法完成 vbmeta RSA 签名。", "", err)
	}
	copy(result.auth, sum)
	copy(result.auth[len(sum):], signature)
	return result, nil
}

func writeSigned(file *os.File, blocks vbmetaBlocks, total int64) error {
	for _, block := range [][]byte{blocks.header[:], blocks.auth, blocks.aux} {
		if _, err := file.Write(block); err != nil {
			return err
		}
	}
	return file.Truncate(total)
}
