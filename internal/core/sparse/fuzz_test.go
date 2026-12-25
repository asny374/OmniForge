package sparse

import (
	"bytes"
	"context"
	"encoding/binary"
	"testing"
)

func buildSyntheticSparseSeed() []byte {
	var buf bytes.Buffer
	_ = binary.Write(&buf, binary.LittleEndian, uint32(Magic))
	_ = binary.Write(&buf, binary.LittleEndian, uint16(1))
	_ = binary.Write(&buf, binary.LittleEndian, uint16(0))
	_ = binary.Write(&buf, binary.LittleEndian, uint16(28))
	_ = binary.Write(&buf, binary.LittleEndian, uint16(12))
	_ = binary.Write(&buf, binary.LittleEndian, uint32(4096))
	_ = binary.Write(&buf, binary.LittleEndian, uint32(2))
	_ = binary.Write(&buf, binary.LittleEndian, uint32(2))
	_ = binary.Write(&buf, binary.LittleEndian, uint32(0))
	// FILL chunk: 1 block
	_ = binary.Write(&buf, binary.LittleEndian, uint16(ChunkTypeFill))
	_ = binary.Write(&buf, binary.LittleEndian, uint16(0))
	_ = binary.Write(&buf, binary.LittleEndian, uint32(1))
	_ = binary.Write(&buf, binary.LittleEndian, uint32(16))
	_ = binary.Write(&buf, binary.LittleEndian, uint32(0x11223344))
	// DONT_CARE chunk: 1 block
	_ = binary.Write(&buf, binary.LittleEndian, uint16(ChunkTypeDontCare))
	_ = binary.Write(&buf, binary.LittleEndian, uint16(0))
	_ = binary.Write(&buf, binary.LittleEndian, uint32(1))
	_ = binary.Write(&buf, binary.LittleEndian, uint32(12))
	return buf.Bytes()
}

func FuzzInspectAndOpenSparse(f *testing.F) {
	f.Add([]byte{})
	f.Add([]byte{0x3A, 0xFF, 0x26, 0xED})
	f.Add(buildSyntheticSparseSeed())

	f.Fuzz(func(t *testing.T, data []byte) {
		if len(data) > 256<<10 {
			return
		}
		_, _, _ = InspectReader(bytes.NewReader(data))
		ra, err := OpenReaderAt(context.Background(), bytes.NewReader(data), int64(len(data)))
		if err == nil && ra != nil {
			var probe [64]byte
			_, _ = ra.ReadAt(probe[:], 0)
		}
	})
}
