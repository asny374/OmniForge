package avb

import (
	"context"
	"crypto"
	"crypto/subtle"
	"encoding/hex"
	"hash"
	"io"
)

type HashDescriptor struct {
	Algorithm  string `json:"algorithm"`
	ImageBytes uint64 `json:"imageBytes,string"`
	Salt       []byte `json:"salt"`
	Digest     []byte `json:"digest"`
}

type HashResult struct {
	Status   string `json:"status"`
	Reason   string `json:"reason,omitempty"`
	Expected string `json:"expected,omitempty"`
	Actual   string `json:"actual,omitempty"`
}

func imageHashAlgorithm(name string) crypto.Hash {
	switch name {
	case "sha256":
		return crypto.SHA256
	case "sha512":
		return crypto.SHA512
	default:
		return 0
	}
}

// CheckHashes reads a logical image prefix once for all descriptors. Each
// digest includes that descriptor's salt followed by its declared image bytes.
func CheckHashes(ctx context.Context, image io.Reader, size int64, specs []HashDescriptor) ([]HashResult, error) {
	results := make([]HashResult, len(specs))
	calculators := make([]hash.Hash, len(specs))
	var longest uint64
	for i, spec := range specs {
		result := HashResult{Status: "unchecked", Expected: hex.EncodeToString(spec.Digest)}
		algorithm := imageHashAlgorithm(spec.Algorithm)
		switch {
		case len(spec.Digest) == 0:
			result.Reason = "描述符使用设备端持久化摘要"
		case algorithm == 0:
			result.Reason = "摘要算法暂未支持"
		case len(spec.Digest) != algorithm.Size():
			result.Status, result.Reason = "mismatch", "描述符的摘要长度无效"
		case size < 0 || spec.ImageBytes > uint64(size):
			result.Status, result.Reason = "mismatch", "镜像逻辑长度小于描述符声明的长度"
		default:
			calculators[i] = algorithm.New()
			_, _ = calculators[i].Write(spec.Salt)
			longest = max(longest, spec.ImageBytes)
		}
		results[i] = result
	}
	if longest > 0 {
		buf := make([]byte, 256*1024)
		for offset := uint64(0); offset < longest; {
			if err := ctx.Err(); err != nil {
				return nil, err
			}
			n := min(uint64(len(buf)), longest-offset)
			if _, err := io.ReadFull(image, buf[:n]); err != nil {
				return nil, err
			}
			for i, calculator := range calculators {
				if calculator != nil && specs[i].ImageBytes > offset {
					_, _ = calculator.Write(buf[:min(n, specs[i].ImageBytes-offset)])
				}
			}
			offset += n
		}
	}
	for i, calculator := range calculators {
		if calculator == nil {
			continue
		}
		sum := calculator.Sum(nil)
		results[i].Actual = hex.EncodeToString(sum)
		results[i].Status = "mismatch"
		if subtle.ConstantTimeCompare(sum, specs[i].Digest) == 1 {
			results[i].Status = "match"
		}
	}
	return results, nil
}
