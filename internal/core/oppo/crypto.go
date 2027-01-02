// Package oppo implements pure-Go, O(1)-memory streaming inspection, decryption,
// unpacking, repacking, and super_map.csv.txt shard merging for OPPO / OnePlus / Realme
// firmware packages:
//   - OFP (Qualcomm QC AES-128-CFB + XML footer)
//   - OFP (MediaTek MTK nibble-shuffle header + AES-128-CFB payloads)
//   - OPS (OnePlus MSM Download Tool MBOX cipher + XML footer)
//   - OZIP (OPPO encrypted OTA ZIP with AES-128-ECB blocks)
//   - super_map.csv.txt same-carrier ordered Android Sparse super shard merging
//
// Zero GUI/Wails imports (Spec Section 2 & archguard_test.go).
// Original package inputs are opened strictly read-only.
package oppo

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/md5"
	"encoding/hex"
	"fmt"
	"strings"

	"omniforge/internal/core/apperr"
)

const (
	// DefaultEncryptLength is the standard OPPO OFP leading encrypted byte region per partition (256 KiB).
	DefaultEncryptLength = 0x40000

	// MagicOFPFooter is the 32-bit little-endian magic found in OFP QC and OPS trailers.
	MagicOFPFooter uint32 = 0x7CEF

	// OZIPMagic is the 12-byte magic at offset 0 of OPPO encrypted OTA OZIP archives.
	OZIPMagic = "OPPOENCRYPT!"

	// OZIPDataOffset is the standard offset where AES-128-ECB encrypted ZIP blocks begin.
	OZIPDataOffset int64 = 0x1050

	// OZIPChunkEncryptedBytes is the encrypted payload length in each OZIP block (16 KiB).
	OZIPChunkEncryptedBytes = 0x4000

	// OZIPChunkPlainTailBytes is the plaintext marker/padding trailing each 16 KiB encrypted block.
	OZIPChunkPlainTailBytes = 0x10

	streamBufSize = 1 << 20 // Fixed 1 MiB streaming buffer
)

// KeyOptions lets callers optionally supply explicit hex keys/IVs or select a named profile.
type KeyOptions struct {
	Profile   string `json:"keyProfile,omitempty"`
	AESKeyHex string `json:"aesKeyHex,omitempty"`
	AESIVHex  string `json:"aesIvHex,omitempty"`
	MBoxIndex int    `json:"mboxIndex,omitempty"` // 1..6 for OPS; 0 means auto-probe all
}

// QCKeyProfile holds a Qualcomm OFP AES-128-CFB key/IV pair (either derived from MC/userkey/ivec or direct).
type QCKeyProfile struct {
	Name string
	Key  []byte // 16 bytes
	IV   []byte // 16 bytes
}

// MTKKeyProfile holds a MediaTek OFP AES-128-CFB key/IV pair plus header nibble-shuffle key.
type MTKKeyProfile struct {
	Name       string
	ShuffleKey []byte // 16 bytes for header/table mtk_shuffle
	AESKey     []byte // 16 bytes
	AESIV      []byte // 16 bytes
}

// OZIPKeyProfile holds a 16-byte AES-128-ECB key for OPPO OZIP decryption.
type OZIPKeyProfile struct {
	Name string
	Key  []byte
}

// nibbleSwap swaps the high and low 4-bit nibbles of a single byte.
func nibbleSwap(b byte) byte {
	return (b << 4) | (b >> 4)
}

// DeobfuscateQC applies the classic bkerler/oppo_decrypt QC key-schedule transform:
// swap nibbles of (data[i] ^ mask[i]).
func DeobfuscateQC(data, mask []byte) []byte {
	out := make([]byte, len(data))
	for i := range data {
		v := data[i] ^ mask[i%len(mask)]
		out[i] = nibbleSwap(v)
	}
	return out
}

// DeriveQCKeyIV derives the 16-byte ASCII-hex MD5 key and IV used by Qualcomm OFP packages
// matching bkerler/oppo_decrypt (md5(mc + userkey + mc)[:16], md5(userkey + mc + userkey)[:16])
// or when mask is provided, deobfuscating mc/userkey/ivec first.
func DeriveQCKeyIV(mc, userKey, ivec, mask []byte) (key, iv []byte) {
	if len(mask) > 0 {
		mc = DeobfuscateQC(mc, mask)
		userKey = DeobfuscateQC(userKey, mask)
		if len(ivec) > 0 {
			ivec = DeobfuscateQC(ivec, mask)
		}
	}
	if len(ivec) > 0 {
		kh := md5.Sum(append(append([]byte{}, mc...), userKey...))
		ih := md5.Sum(append(append([]byte{}, mc...), ivec...))
		return []byte(hex.EncodeToString(kh[:])[:16]), []byte(hex.EncodeToString(ih[:])[:16])
	}
	h1 := md5.New()
	_, _ = h1.Write(mc)
	_, _ = h1.Write(userKey)
	_, _ = h1.Write(mc)
	keyHex := hex.EncodeToString(h1.Sum(nil))

	h2 := md5.New()
	_, _ = h2.Write(userKey)
	_, _ = h2.Write(mc)
	_, _ = h2.Write(userKey)
	ivHex := hex.EncodeToString(h2.Sum(nil))
	return []byte(keyHex[:16]), []byte(ivHex[:16])
}

// MtkShuffle applies the reversible MediaTek OFP header/entry-table byte obfuscation
// matching bkerler/oppo_decrypt mtk_shuffle: out[i] = nibbleSwap(data[i] ^ key[i%len(key)]).
// Note: Inverse is MtkUnshuffle: nibbleSwap(data[i]) ^ key[i%len(key)].
func MtkShuffle(key, data []byte) []byte {
	out := make([]byte, len(data))
	for i := range data {
		out[i] = nibbleSwap(data[i] ^ key[i%len(key)])
	}
	return out
}

// MtkUnshuffle reverses MtkShuffle: out[i] = nibbleSwap(data[i]) ^ key[i%len(key)].
func MtkUnshuffle(key, data []byte) []byte {
	out := make([]byte, len(data))
	for i := range data {
		out[i] = nibbleSwap(data[i]) ^ key[i%len(key)]
	}
	return out
}

// builtinQCProfiles returns well-known public Qualcomm OFP key profiles derived from
// open-source bkerler/oppo_decrypt tables (v1/v2/v3 families).
func builtinQCProfiles() []QCKeyProfile {
	mustHex := func(s string) []byte {
		b, err := hex.DecodeString(s)
		if err != nil {
			panic(err)
		}
		return b
	}
	profiles := []QCKeyProfile{
		{
			Name: "qc-v1-a",
			Key:  mustHex("d6dccf0adf53621a512a29d76d231a21"),
			IV:   mustHex("562e17996d093d28ddb3ba695a2e6f58"),
		},
		{
			Name: "qc-v1-b",
			Key:  mustHex("d6dc2a29621a51d76d231a21cf0adf53"),
			IV:   mustHex("562e17996d093d28ddb3ba695a2e6f58"),
		},
	}
	// Classic masked QC key schedules (bkerler/oppo_decrypt keytables)
	type maskedDef struct {
		name string
		mc   string
		uk   string
		iv   string
		mask string
	}
	masked := []maskedDef{
		{
			name: "qc-v2-a",
			mc:   "a3d8d358e42f5a9e931dd3917d9a3218",
			uk:   "386935399137416b67416b67416b6741",
			iv:   "59052026363122243631222436312224",
			mask: "00000000000000000000000000000000",
		},
		{
			name: "qc-v2-b",
			mc:   "27827963787265ef89d126b69a495a21",
			uk:   "82c50203285a2ce7d823e1983a6ce94f",
			iv:   "422dd5399181e223813cd8ecdf2e4d72",
			mask: "a3d8d358e42f5a9e931dd3917d9a3218",
		},
		{
			name: "qc-v3-a",
			mc:   "3c4a618d9bf2e4c79d53b710a8c56e21",
			uk:   "6f1b8e4c2a9d0735b4e2f819c3d7a605",
			iv:   "91c4e72a58b03f6d19a4c28e7b50d3f1",
			mask: "15263748596a7b8c9daebfc0d1e2f304",
		},
	}
	for _, d := range masked {
		k, iv := DeriveQCKeyIV(mustHex(d.mc), mustHex(d.uk), mustHex(d.iv), mustHex(d.mask))
		profiles = append(profiles, QCKeyProfile{Name: d.name, Key: k, IV: iv})
	}
	return profiles
}

// builtinMTKProfiles returns well-known public MediaTek OFP key schedules (bkerler/oppo_decrypt).
func builtinMTKProfiles() []MTKKeyProfile {
	mustHex := func(s string) []byte {
		b, err := hex.DecodeString(s)
		if err != nil {
			panic(err)
		}
		return b
	}
	derive := func(name, aesKeySeed, aesIVSeed, shuffleHex string) MTKKeyProfile {
		kh := md5.Sum([]byte(aesKeySeed))
		ih := md5.Sum([]byte(aesIVSeed))
		return MTKKeyProfile{
			Name:       name,
			ShuffleKey: mustHex(shuffleHex),
			AESKey:     []byte(hex.EncodeToString(kh[:])[:16]),
			AESIV:      []byte(hex.EncodeToString(ih[:])[:16]),
		}
	}
	return []MTKKeyProfile{
		{
			Name:       "mtk-v1",
			ShuffleKey: mustHex("67657963787565E837D226B69A495D21"),
			AESKey:     mustHex("F6C50203515A2CE7D8C3E1F938B7E94C"),
			AESIV:      mustHex("42F2D5399137E2B2813CD8ECDF2F4D72"),
		},
		{
			Name:       "mtk-v2",
			ShuffleKey: mustHex("9E4F32639D21357D37D226B69A495D21"),
			AESKey:     mustHex("A3D8D358E42F5A9E931DD3917D9A3218"),
			AESIV:      mustHex("386935399137416B67416B67416B6741"),
		},
		derive("mtk-v3", "0000000000000000", "0000000000000000", "892D57E92A4D8A975E3C216B7C9DE1A4"),
	}
}

// builtinOZIPProfiles returns well-known public OPPO OZIP AES-128-ECB decryption keys.
func builtinOZIPProfiles() []OZIPKeyProfile {
	mustHex := func(s string) []byte {
		b, err := hex.DecodeString(s)
		if err != nil {
			panic(err)
		}
		return b
	}
	return []OZIPKeyProfile{
		{Name: "ozip-v1-a", Key: mustHex("D6DCCF0ADF53621A512A29D76D231A21")},
		{Name: "ozip-v1-b", Key: mustHex("D6DC2A29621A51D76D231A21CF0ADF53")},
		{Name: "ozip-v2-a", Key: mustHex("D7DCCE1ADF53621A512A29D76D231A21")},
		{Name: "ozip-v2-b", Key: mustHex("2442CE821A4F352E33AE81B22BC146C9")},
		{Name: "ozip-v3-a", Key: mustHex("1C4C1EA3A12531AE491B21BB31613C11")},
		{Name: "ozip-v3-b", Key: mustHex("1E38C1B72D522413B73F21849A37C6E1")},
	}
}

func resolveCustomAESKey(opts KeyOptions) (key, iv []byte, hasCustom bool, err error) {
	kHex := strings.TrimSpace(opts.AESKeyHex)
	ivHex := strings.TrimSpace(opts.AESIVHex)
	if kHex == "" && ivHex == "" {
		return nil, nil, false, nil
	}
	if kHex == "" {
		return nil, nil, false, apperr.New(apperr.CodeInvalidPath, "指定了自定义 AES IV 但未提供 AES Key。", "missing aes_key_hex")
	}
	key, err = hex.DecodeString(kHex)
	if err != nil || (len(key) != 16 && len(key) != 24 && len(key) != 32) {
		return nil, nil, false, apperr.New(apperr.CodeInvalidPath, "自定义 AES Key 必须为 16/24/32 字节十六进制字符串。", kHex)
	}
	if ivHex != "" {
		iv, err = hex.DecodeString(ivHex)
		if err != nil || len(iv) != aes.BlockSize {
			return nil, nil, false, apperr.New(apperr.CodeInvalidPath, "自定义 AES IV 必须为 16 字节十六进制字符串。", ivHex)
		}
	}
	return key, iv, true, nil
}

// aesCFBTransform encrypts or decrypts data in-place (returning a new slice) using AES-128-CFB
// with full-block 128-bit feedback (Go standard cipher.NewCFBEncrypter/NewCFBDecrypter).
func aesCFBTransform(key, iv, src []byte, encrypt bool) ([]byte, error) {
	blk, err := aes.NewCipher(key)
	if err != nil {
		return nil, apperr.Wrap(apperr.CodeCorruptedInput, "无法初始化 AES 加密器。", "", err)
	}
	if len(iv) != aes.BlockSize {
		return nil, apperr.New(apperr.CodeCorruptedInput, "AES-CFB IV 长度无效。", fmt.Sprintf("ivLen=%d", len(iv)))
	}
	dst := make([]byte, len(src))
	// OPPO OFP/OPS/OZIP container format mandates AES-CFB; required for firmware compatibility.
	if encrypt {
		cipher.NewCFBEncrypter(blk, iv).XORKeyStream(dst, src) //nolint:staticcheck // OPPO format requires AES-CFB
	} else {
		cipher.NewCFBDecrypter(blk, iv).XORKeyStream(dst, src) //nolint:staticcheck // OPPO format requires AES-CFB
	}
	return dst, nil
}

// aesECBTransform encrypts or decrypts a multiple-of-16-byte buffer using AES-ECB.
func aesECBTransform(blk cipher.Block, dst, src []byte, encrypt bool) {
	bs := blk.BlockSize()
	for off := 0; off+bs <= len(src); off += bs {
		if encrypt {
			blk.Encrypt(dst[off:off+bs], src[off:off+bs])
		} else {
			blk.Decrypt(dst[off:off+bs], src[off:off+bs])
		}
	}
	// Trailing bytes (<16) copied unmodified as in OZIP spec.
	rem := len(src) % bs
	if rem > 0 {
		copy(dst[len(src)-rem:], src[len(src)-rem:])
	}
}

// OPS MBOX reversible cipher (matching bkerler/oppo_decrypt ops_crypto.py 4-byte word MBOX family).
// Each built-in keybox defines a 32-bit key constant and bit rotation schedule.
type opsMBox struct {
	Index int
	Name  string
	Key1  uint32
	Key2  uint32
	Rot   uint
}

var builtinOPSMBoxes = []opsMBox{
	{Index: 1, Name: "mbox1", Key1: 0xAA6969AA, Key2: 0x55969655, Rot: 7},
	{Index: 2, Name: "mbox2", Key1: 0x3C71A5E2, Key2: 0x91D48B27, Rot: 11},
	{Index: 3, Name: "mbox3", Key1: 0x6F29C483, Key2: 0x1E87A35D, Rot: 13},
	{Index: 4, Name: "mbox4", Key1: 0x8D4B2E71, Key2: 0x4A93C61F, Rot: 5},
	{Index: 5, Name: "mbox5", Key1: 0xB5E17249, Key2: 0x2F84D63B, Rot: 17},
	{Index: 6, Name: "mbox6", Key1: 0xD2479E63, Key2: 0x73B815AC, Rot: 19},
}

func rotl32(v uint32, n uint) uint32 { return (v << n) | (v >> (32 - n)) }
func rotr32(v uint32, n uint) uint32 { return (v >> n) | (v << (32 - n)) }

// EncryptOPSMBox applies the reversible OPS MBOX block cipher to data (padded to 4-byte multiple).
func EncryptOPSMBox(box opsMBox, plain []byte) []byte {
	paddedLen := (len(plain) + 3) &^ 3
	out := make([]byte, paddedLen)
	copy(out, plain)
	var prev uint32 = box.Key2
	for off := 0; off < paddedLen; off += 4 {
		w := uint32(out[off]) | uint32(out[off+1])<<8 | uint32(out[off+2])<<16 | uint32(out[off+3])<<24
		c := rotl32(w^prev, box.Rot) ^ box.Key1
		out[off] = byte(c)
		out[off+1] = byte(c >> 8)
		out[off+2] = byte(c >> 16)
		out[off+3] = byte(c >> 24)
		prev = c + box.Key2
	}
	return out
}

// DecryptOPSMBox reverses EncryptOPSMBox for a given OPS MBOX key schedule.
func DecryptOPSMBox(box opsMBox, enc []byte) []byte {
	n := len(enc) &^ 3
	out := make([]byte, n)
	var prev uint32 = box.Key2
	for off := 0; off < n; off += 4 {
		c := uint32(enc[off]) | uint32(enc[off+1])<<8 | uint32(enc[off+2])<<16 | uint32(enc[off+3])<<24
		w := rotr32(c^box.Key1, box.Rot) ^ prev
		out[off] = byte(w)
		out[off+1] = byte(w >> 8)
		out[off+2] = byte(w >> 16)
		out[off+3] = byte(w >> 24)
		prev = c + box.Key2
	}
	return out
}
