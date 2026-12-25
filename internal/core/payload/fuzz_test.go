package payload

import (
	"bytes"
	"encoding/binary"
	"testing"
)

func buildSyntheticPayloadSeed() []byte {
	manifest := MarshalManifest(&DeltaArchiveManifest{
		BlockSize: 4096,
		Partitions: []PartitionUpdate{
			{
				PartitionName: "boot",
				NewPartitionInfo: &PartitionInfoMeta{
					Size: 4096,
				},
				Operations: []InstallOperation{
					{
						Type:       OpZero,
						DstExtents: []Extent{{StartBlock: 0, NumBlocks: 1}},
					},
				},
			},
		},
	})
	var buf bytes.Buffer
	buf.WriteString("CrAU")
	_ = binary.Write(&buf, binary.BigEndian, uint64(2))
	_ = binary.Write(&buf, binary.BigEndian, uint64(len(manifest)))
	_ = binary.Write(&buf, binary.BigEndian, uint32(0))
	buf.Write(manifest)
	return buf.Bytes()
}

func FuzzParsePayloadHeaderAndManifest(f *testing.F) {
	f.Add([]byte{})
	f.Add([]byte("CrAU"))
	f.Add(buildSyntheticPayloadSeed())
	f.Add(MarshalManifest(&DeltaArchiveManifest{BlockSize: 4096}))

	f.Fuzz(func(t *testing.T, data []byte) {
		if len(data) > 256<<10 {
			return
		}
		_, _ = UnmarshalManifest(data)
		src := &payloadSource{
			ra:   bytes.NewReader(data),
			size: int64(len(data)),
		}
		_, _ = parsePayloadHeader(src)
	})
}
