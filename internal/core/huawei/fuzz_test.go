package huawei

import (
	"bytes"
	"context"
	"encoding/binary"
	"os"
	"path/filepath"
	"testing"
)

func buildSyntheticUpdateAppBytes() []byte {
	var buf bytes.Buffer
	buf.Write(make([]byte, 92))
	payload := []byte("HUAWEI_FUZZ_SEED")
	const blockSize = 4096
	hdrLen := uint32(fixedHeaderBytes + 2)
	var hdr [fixedHeaderBytes]byte
	binary.LittleEndian.PutUint32(hdr[0:4], UpdateAppMagic)
	binary.LittleEndian.PutUint32(hdr[4:8], hdrLen)
	binary.LittleEndian.PutUint32(hdr[8:12], 1)
	copy(hdr[12:20], "HW7X")
	binary.LittleEndian.PutUint32(hdr[20:24], 1)
	binary.LittleEndian.PutUint32(hdr[24:28], uint32(len(payload)))
	copy(hdr[28:44], "2024.08.15")
	copy(hdr[44:60], "10:20:30")
	copy(hdr[60:92], "BOOT")
	binary.LittleEndian.PutUint16(hdr[94:96], blockSize)
	buf.Write(hdr[:])
	var crcLE [2]byte
	binary.LittleEndian.PutUint16(crcLE[:], CRC16X25(payload))
	buf.Write(crcLE[:])
	buf.Write(payload)
	return buf.Bytes()
}

func FuzzInspectUpdateApp(f *testing.F) {
	f.Add([]byte{})
	f.Add([]byte{0xA5, 0x5A, 0xAA, 0x55})
	f.Add(buildSyntheticUpdateAppBytes())

	f.Fuzz(func(t *testing.T, data []byte) {
		if len(data) > 64<<10 {
			return
		}
		tmpPath := filepath.Join(t.TempDir(), "UPDATE.APP")
		if err := os.WriteFile(tmpPath, data, 0o644); err != nil {
			return
		}
		_, _ = InspectUpdateApp(context.Background(), tmpPath)
	})
}
