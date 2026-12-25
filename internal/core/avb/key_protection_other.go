//go:build !windows

package avb

import "omniforge/internal/core/apperr"

func ProtectSigningKey(path, fingerprint string) ([]byte, error) {
	return nil, apperr.New(apperr.CodeKeyInvalid, "本地密钥库需要 Windows 数据保护服务。", "")
}

func unprotectSigningKey(sealed []byte) ([]byte, error) {
	return nil, apperr.New(apperr.CodeKeyInvalid, "本地密钥库需要 Windows 数据保护服务。", "")
}
