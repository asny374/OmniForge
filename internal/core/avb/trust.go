package avb

import (
	"bytes"
	"crypto/rsa"
	"crypto/sha256"
	"fmt"
	"io"
	"math/big"
	"os"
	"path/filepath"
)

type TrustAnchor struct {
	Path   string `json:"path"`
	SHA256 string `json:"sha256"`
	Bits   uint32 `json:"bits"`
}

// ReadTrustAnchor reads an AVB-format public key. It returns only its location
// and fingerprint, and does not import it into any device or key store.
func ReadTrustAnchor(source string) (TrustAnchor, error) {
	const maxKeyBytes = 8 + 2*(8192/8)
	path, err := filepath.Abs(source)
	if err != nil {
		return TrustAnchor{}, err
	}
	file, err := os.Open(path)
	if err != nil {
		return TrustAnchor{}, err
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil {
		return TrustAnchor{}, err
	}
	if !info.Mode().IsRegular() || info.Size() < 8 || info.Size() > maxKeyBytes {
		return TrustAnchor{}, fmt.Errorf("请选择 AVB 格式的 RSA 公钥文件")
	}
	key, err := io.ReadAll(io.LimitReader(file, maxKeyBytes+1))
	if err != nil {
		return TrustAnchor{}, err
	}
	if len(key) < 8 {
		return TrustAnchor{}, fmt.Errorf("AVB 公钥头不完整")
	}
	bits := u32(key)
	if bits != 2048 && bits != 4096 && bits != 8192 {
		return TrustAnchor{}, fmt.Errorf("不支持的 AVB RSA 公钥位数 %d", bits)
	}
	if _, ok := avbModulus(key, bits); !ok {
		return TrustAnchor{}, fmt.Errorf("AVB 公钥尺寸、RSA 模数或蒙哥马利参数无效")
	}
	return TrustAnchor{Path: path, SHA256: fmt.Sprintf("%x", sha256.Sum256(key)), Bits: bits}, nil
}

func avbModulus(data []byte, bits uint32) (*big.Int, bool) {
	keyBytes := int(bits / 8)
	if len(data) != 8+2*keyBytes || u32(data) != bits {
		return nil, false
	}
	modulus := new(big.Int).SetBytes(data[8 : 8+keyBytes])
	if modulus.BitLen() != int(bits) || modulus.Bit(0) != 1 {
		return nil, false
	}
	expected := encodePublicKey(&rsa.PublicKey{N: modulus, E: 65537})
	if !bytes.Equal(data, expected) {
		return nil, false
	}
	return modulus, true
}
