// Package avb inspects and signs Android Verified Boot metadata.
// A signature checked against its included key does not establish device trust.
package avb

import (
	"crypto"
	"crypto/rsa"
	"crypto/sha256"
	_ "crypto/sha512"
	"crypto/subtle"
	"encoding/binary"
	"fmt"
	"io"
	"strings"
	"unicode"
	"unicode/utf8"
)

const (
	headerSize   = 256
	maxImageSize = 64 * 1024
)

type Metadata struct {
	Algorithm        string       `json:"algorithm"`
	SignatureStatus  string       `json:"signatureStatus"`
	PublicKeySHA256  string       `json:"publicKeySha256,omitempty"`
	KnownTestKey     bool         `json:"knownTestKey,omitempty"`
	RollbackIndex    uint64       `json:"rollbackIndex,string"`
	RollbackLocation uint32       `json:"rollbackLocation"`
	Flags            uint32       `json:"flags"`
	Descriptors      []Descriptor `json:"descriptors"`
	// Opaque records such as kernel command lines can embed the old root digest.
	treeUpdateBlocked     bool
	descriptorFingerprint [32]byte
}

type Descriptor struct {
	Kind             string              `json:"kind"`
	Partition        string              `json:"partition"`
	UsesAB           bool                `json:"usesAB"`
	RollbackLocation *uint32             `json:"rollbackLocation,omitempty"`
	PublicKeySHA256  string              `json:"publicKeySha256,omitempty"`
	Hash             *HashDescriptor     `json:"hash,omitempty"`
	Hashtree         *HashtreeDescriptor `json:"hashtree,omitempty"`
}

// ReadVBMeta reads the header and its bounded authentication and auxiliary blocks.
// Data after the metadata, such as normal partition padding, is left unread.
func ReadVBMeta(reader io.Reader) (Metadata, error) {
	blocks, err := readVBMetaBlocks(reader)
	if err != nil {
		return Metadata{}, err
	}
	return blocks.inspect()
}

type vbmetaBlocks struct {
	header [headerSize]byte
	auth   []byte
	aux    []byte
}

func readVBMetaBlocks(reader io.Reader) (vbmetaBlocks, error) {
	var header [headerSize]byte
	if _, err := io.ReadFull(reader, header[:]); err != nil {
		return vbmetaBlocks{}, fmt.Errorf("vbmeta 文件头不完整: %w", err)
	}
	if string(header[:4]) != "AVB0" {
		return vbmetaBlocks{}, fmt.Errorf("没有 AVB0 文件头")
	}
	if u32(header[4:]) != 1 {
		return vbmetaBlocks{}, fmt.Errorf("不支持的 AVB 主版本 %d", u32(header[4:]))
	}
	authSize, auxSize := u64(header[12:]), u64(header[20:])
	if authSize%64 != 0 || auxSize%64 != 0 ||
		authSize > maxImageSize-headerSize || auxSize > maxImageSize-headerSize-authSize {
		return vbmetaBlocks{}, fmt.Errorf("vbmeta 数据块尺寸无效")
	}
	auth := make([]byte, int(authSize))
	aux := make([]byte, int(auxSize))
	if _, err := io.ReadFull(reader, auth); err != nil {
		return vbmetaBlocks{}, fmt.Errorf("vbmeta 认证块不完整: %w", err)
	}
	if _, err := io.ReadFull(reader, aux); err != nil {
		return vbmetaBlocks{}, fmt.Errorf("vbmeta 辅助块不完整: %w", err)
	}
	return vbmetaBlocks{header: header, auth: auth, aux: aux}, nil
}

func (b *vbmetaBlocks) inspect() (Metadata, error) {
	header, auth, aux := b.header[:], b.auth, b.aux
	digest, digestOK := section(auth, u64(header[32:]), u64(header[40:]))
	signature, sigOK := section(auth, u64(header[48:]), u64(header[56:]))
	key, keyOK := section(aux, u64(header[64:]), u64(header[72:]))
	_, keyMetaOK := section(aux, u64(header[80:]), u64(header[88:]))
	descriptors, descOK := section(aux, u64(header[96:]), u64(header[104:]))
	if !digestOK || !sigOK || !keyOK || !keyMetaOK || !descOK {
		return Metadata{}, fmt.Errorf("vbmeta 数据偏移或长度越界")
	}
	meta := Metadata{descriptorFingerprint: sha256.Sum256(descriptors),
		RollbackIndex: u64(header[112:]), Flags: u32(header[120:]),
		RollbackLocation: u32(header[124:]), Descriptors: []Descriptor{},
	}
	if len(key) > 0 {
		meta.PublicKeySHA256 = fmt.Sprintf("%x", sha256.Sum256(key))
		meta.KnownTestKey = KnownAOSPTestKey(meta.PublicKeySHA256)
	}
	meta.Algorithm, meta.SignatureStatus = inspectSignature(u32(header[28:]), header, aux, digest, signature, key)
	for len(descriptors) > 0 {
		if len(descriptors) < 16 {
			return Metadata{}, fmt.Errorf("AVB 描述符头不完整")
		}
		tag, size := u64(descriptors), u64(descriptors[8:])
		if tag != 0 && tag != 1 && tag != 2 && tag != 4 {
			meta.treeUpdateBlocked = true
		}
		if size%8 != 0 || size > uint64(len(descriptors)-16) {
			return Metadata{}, fmt.Errorf("AVB 描述符长度无效")
		}
		end := 16 + int(size)
		desc, err := parseDescriptor(tag, descriptors[16:end])
		if err != nil {
			return Metadata{}, err
		}
		if desc.Kind != "" {
			meta.Descriptors = append(meta.Descriptors, desc)
		}
		descriptors = descriptors[end:]
	}
	return meta, nil
}

var (
	u32 = binary.BigEndian.Uint32
	u64 = binary.BigEndian.Uint64
)

func section(data []byte, offset, size uint64) ([]byte, bool) {
	if offset > uint64(len(data)) || size > uint64(len(data))-offset {
		return nil, false
	}
	return data[offset : offset+size], true
}

func inspectSignature(algorithm uint32, header, aux, digest, signature, key []byte) (string, string) {
	if algorithm == 0 {
		if len(digest)+len(signature)+len(key) != 0 {
			return "NONE", "invalid"
		}
		return "NONE", "unsigned"
	}
	if algorithm > 6 {
		return fmt.Sprintf("AVB %d", algorithm), "unsupported"
	}
	hash := crypto.SHA256
	if algorithm > 3 {
		hash = crypto.SHA512
	}
	bits := 2048 << ((algorithm - 1) % 3)
	alg := fmt.Sprintf("SHA%d_RSA%d", hash.Size()*8, bits)
	keyBytes := int(bits / 8)
	modulus, validKey := avbModulus(key, uint32(bits))
	if len(digest) != hash.Size() || len(signature) != keyBytes || !validKey {
		return alg, "invalid"
	}
	h := hash.New()
	_, _ = h.Write(header)
	_, _ = h.Write(aux)
	calculated := h.Sum(nil)
	if subtle.ConstantTimeCompare(calculated, digest) != 1 ||
		rsa.VerifyPKCS1v15(&rsa.PublicKey{N: modulus, E: 65537}, hash, calculated, signature) != nil {
		return alg, "invalid"
	}
	return alg, "valid"
}

func parseDescriptor(tag uint64, body []byte) (Descriptor, error) {
	var desc Descriptor
	var fixed, nameAt, flagsAt int
	switch tag {
	case 1:
		desc.Kind, fixed, nameAt, flagsAt = "hashtree", 164, 88, 100
	case 2:
		desc.Kind, fixed, nameAt, flagsAt = "hash", 116, 40, 52
	case 4:
		desc.Kind, fixed, nameAt, flagsAt = "chain", 76, 4, 12
	default:
		return desc, nil
	}
	if len(body) < fixed {
		return Descriptor{}, fmt.Errorf("AVB %s 描述符不完整", desc.Kind)
	}
	nameLen := uint64(u32(body[nameAt:]))
	tailLen := uint64(u32(body[nameAt+4:]))
	if tag != 4 {
		tailLen += uint64(u32(body[nameAt+8:]))
	}
	variable := body[fixed:]
	if nameLen == 0 || nameLen+tailLen > uint64(len(variable)) {
		return Descriptor{}, fmt.Errorf("AVB %s 描述符的数据长度无效", desc.Kind)
	}
	name := string(variable[:nameLen])
	if name == "." || name == ".." || !utf8.ValidString(name) ||
		strings.ContainsAny(name, "/\\:") || strings.IndexFunc(name, unicode.IsControl) >= 0 {
		return Descriptor{}, fmt.Errorf("AVB 描述符的分区名无效")
	}
	desc.Partition = name
	desc.UsesAB = u32(body[flagsAt:])&1 == 0
	if tag == 2 {
		saltEnd := nameLen + uint64(u32(body[nameAt+4:]))
		desc.Hash = &HashDescriptor{
			Algorithm:  strings.TrimRight(string(body[8:40]), "\x00"),
			ImageBytes: u64(body),
			Salt:       variable[nameLen:saltEnd],
			Digest:     variable[saltEnd : nameLen+tailLen],
		}
	}
	if tag == 1 {
		saltEnd := nameLen + uint64(u32(body[nameAt+4:]))
		desc.Hashtree = &HashtreeDescriptor{
			HashDescriptor: HashDescriptor{
				Algorithm:  strings.TrimRight(string(body[56:88]), "\x00"),
				ImageBytes: u64(body[4:]), Salt: variable[nameLen:saltEnd],
				Digest: variable[saltEnd : nameLen+tailLen],
			},
			Version: u32(body), TreeOffset: u64(body[12:]), TreeBytes: u64(body[20:]),
			DataBlockSize: u32(body[28:]), HashBlockSize: u32(body[32:]),
			FECRoots: u32(body[36:]), FECOffset: u64(body[40:]), FECBytes: u64(body[48:]),
			Flags: u32(body[100:]),
		}
	}
	if tag == 4 {
		location := u32(body)
		desc.RollbackLocation = &location
		if tailLen > 0 {
			desc.PublicKeySHA256 = fmt.Sprintf("%x", sha256.Sum256(variable[nameLen:nameLen+tailLen]))
		}
	}
	return desc, nil
}
