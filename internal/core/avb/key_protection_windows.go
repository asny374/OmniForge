package avb

import (
	"bytes"
	"crypto/x509"
	"encoding/pem"
	"unsafe"

	"golang.org/x/sys/windows"

	"omniforge/internal/core/apperr"
)

// ProtectSigningKey seals only the verified RSA key, excluding any extra text
// in the source file. DPAPI is scoped to the current Windows user.
func ProtectSigningKey(path, fingerprint string) ([]byte, error) {
	key, err := selectedSigningKey(path, fingerprint)
	if err != nil {
		return nil, err
	}
	defer clearPrivateKey(key.private)
	der := x509.MarshalPKCS1PrivateKey(key.private)
	defer clear(der)
	raw := pem.EncodeToMemory(&pem.Block{Type: "RSA PRIVATE KEY", Bytes: der})
	defer clear(raw)
	sealed, err := transformKeyBlob(raw, true)
	if err != nil {
		return nil, apperr.Wrap(apperr.CodeStateSaveFailed, "Windows 无法为当前账户加密 AVB 密钥。", "", err)
	}
	return sealed, nil
}

func unprotectSigningKey(sealed []byte) ([]byte, error) {
	return transformKeyBlob(sealed, false)
}

func transformKeyBlob(data []byte, protect bool) ([]byte, error) {
	domain := []byte("OmniForge/AVB/key/v1")
	entropy := windows.DataBlob{Size: uint32(len(domain)), Data: &domain[0]}
	if len(data) == 0 {
		return nil, windows.ERROR_INVALID_DATA
	}
	input := windows.DataBlob{Size: uint32(len(data)), Data: &data[0]}
	var output windows.DataBlob
	var err error
	if protect {
		err = windows.CryptProtectData(&input, nil, &entropy, 0, nil, windows.CRYPTPROTECT_UI_FORBIDDEN, &output)
	} else {
		err = windows.CryptUnprotectData(&input, nil, &entropy, 0, nil, windows.CRYPTPROTECT_UI_FORBIDDEN, &output)
	}
	if err != nil {
		return nil, err
	}
	defer windows.LocalFree(windows.Handle(uintptr(unsafe.Pointer(output.Data))))
	buf := unsafe.Slice(output.Data, output.Size)
	defer clear(buf)
	return bytes.Clone(buf), nil
}
