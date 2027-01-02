// Package payload implements pure-Go offline A/B OTA `payload.bin` (CrAU v2) inspection,
// concurrent streaming partition extraction (REPLACE / REPLACE_BZ / REPLACE_XZ / ZERO / DISCARD),
// SHA-256 integrity verification, and structural payload.bin generation (with explicit
// vendor release-key signing limitation disclosure per Spec Section 9 & Section 11 item 1).
//
// Zero GUI/Wails imports. Original payload.bin / OTA ZIP inputs are opened strictly read-only.
package payload

import (
	"encoding/binary"
	"fmt"

	"omniforge/internal/core/apperr"
)

// AOSP update_metadata.proto InstallOperation_Type constants.
const (
	OpReplace    uint32 = 0
	OpReplaceBZ  uint32 = 1
	OpMove       uint32 = 2
	OpBSDiff     uint32 = 3
	OpSourceCopy uint32 = 4
	OpSourceBSD  uint32 = 5
	OpZero       uint32 = 6
	OpDiscard    uint32 = 7
	OpReplaceXZ  uint32 = 8
	OpPuffDiff   uint32 = 9
	OpBrotliBSD  uint32 = 10
	OpZucchini   uint32 = 11
	OpLZ4DiffBSD uint32 = 12
	OpLZ4DiffPuf uint32 = 13
	OpZstd       uint32 = 14
)

// OpTypeName returns the canonical AOSP enum name for an InstallOperation type.
func OpTypeName(t uint32) string {
	switch t {
	case OpReplace:
		return "REPLACE"
	case OpReplaceBZ:
		return "REPLACE_BZ"
	case OpMove:
		return "MOVE"
	case OpBSDiff:
		return "BSDIFF"
	case OpSourceCopy:
		return "SOURCE_COPY"
	case OpSourceBSD:
		return "SOURCE_BSDIFF"
	case OpZero:
		return "ZERO"
	case OpDiscard:
		return "DISCARD"
	case OpReplaceXZ:
		return "REPLACE_XZ"
	case OpPuffDiff:
		return "PUFFDIFF"
	case OpBrotliBSD:
		return "BROTLI_BSDIFF"
	case OpZucchini:
		return "ZUCCHINI"
	case OpLZ4DiffBSD:
		return "LZ4DIFF_BSDIFF"
	case OpLZ4DiffPuf:
		return "LZ4DIFF_PUFFDIFF"
	case OpZstd:
		return "ZSTD"
	default:
		return fmt.Sprintf("OP_%d", t)
	}
}

// IsDeltaOpType reports whether an InstallOperation requires a source/baseline partition image.
func IsDeltaOpType(t uint32) bool {
	switch t {
	case OpMove, OpBSDiff, OpSourceCopy, OpSourceBSD, OpPuffDiff, OpBrotliBSD, OpZucchini, OpLZ4DiffBSD, OpLZ4DiffPuf:
		return true
	default:
		return false
	}
}

// Extent corresponds to AOSP chromeos_update_engine.Extent.
type Extent struct {
	StartBlock uint64 `json:"startBlock"`
	NumBlocks  uint64 `json:"numBlocks"`
}

// InstallOperation corresponds to AOSP chromeos_update_engine.InstallOperation.
type InstallOperation struct {
	Type           uint32   `json:"type"`
	DataOffset     uint64   `json:"dataOffset"`
	DataLength     uint64   `json:"dataLength"`
	SrcExtents     []Extent `json:"srcExtents,omitempty"`
	DstExtents     []Extent `json:"dstExtents"`
	DataSHA256Hash []byte   `json:"-"`
}

// PartitionInfoMeta corresponds to AOSP chromeos_update_engine.PartitionInfo.
type PartitionInfoMeta struct {
	Size uint64 `json:"size"`
	Hash []byte `json:"hash"`
}

// PartitionUpdate corresponds to AOSP chromeos_update_engine.PartitionUpdate.
type PartitionUpdate struct {
	PartitionName    string             `json:"partitionName"`
	NewPartitionInfo *PartitionInfoMeta `json:"newPartitionInfo,omitempty"`
	OldPartitionInfo *PartitionInfoMeta `json:"oldPartitionInfo,omitempty"`
	Operations       []InstallOperation `json:"operations"`
}

// DynamicPartitionGroup corresponds to AOSP chromeos_update_engine.DynamicPartitionGroup.
type DynamicPartitionGroup struct {
	Name           string   `json:"name"`
	Size           uint64   `json:"size"`
	PartitionNames []string `json:"partitionNames"`
}

// DynamicPartitionMetadata corresponds to AOSP chromeos_update_engine.DynamicPartitionMetadata.
type DynamicPartitionMetadata struct {
	Groups              []DynamicPartitionGroup `json:"groups"`
	SnapshotEnabled     bool                    `json:"snapshotEnabled"`
	VABCEnabled         bool                    `json:"vabcEnabled"`
	VABCCompressionType string                  `json:"vabcCompressionParam,omitempty"`
}

// DeltaArchiveManifest corresponds to AOSP chromeos_update_engine.DeltaArchiveManifest.
type DeltaArchiveManifest struct {
	BlockSize                uint32                    `json:"blockSize"`
	SignaturesOffset         uint64                    `json:"signaturesOffset"`
	SignaturesSize           uint64                    `json:"signaturesSize"`
	MinorVersion             uint32                    `json:"minorVersion"`
	PartialUpdate            bool                      `json:"partialUpdate,omitempty"`
	Partitions               []PartitionUpdate         `json:"partitions"`
	DynamicPartitionMetadata *DynamicPartitionMetadata `json:"dynamicPartitionMetadata,omitempty"`
	SecurityPatchLevel       string                    `json:"securityPatchLevel,omitempty"`
}

// ---- Minimal Protobuf v2 Wire Format Reader ----

type pbReader struct {
	buf []byte
	pos int
}

func (r *pbReader) eof() bool { return r.pos >= len(r.buf) }

func (r *pbReader) readVarint() (uint64, error) {
	v, n := binary.Uvarint(r.buf[r.pos:])
	if n <= 0 {
		return 0, apperr.New(apperr.CodeCorruptedInput, "payload.bin Protobuf varint 字段损坏。", fmt.Sprintf("pos=%d", r.pos))
	}
	r.pos += n
	return v, nil
}

func (r *pbReader) readBytes() ([]byte, error) {
	ln, err := r.readVarint()
	if err != nil {
		return nil, err
	}
	if ln > uint64(len(r.buf)-r.pos) {
		return nil, apperr.New(apperr.CodeCorruptedInput, "payload.bin Protobuf 字节段长度越界。", fmt.Sprintf("pos=%d len=%d", r.pos, ln))
	}
	out := r.buf[r.pos : r.pos+int(ln)]
	r.pos += int(ln)
	return out, nil
}

func (r *pbReader) skipField(wireType uint64) error {
	switch wireType {
	case 0: // varint
		_, err := r.readVarint()
		return err
	case 1: // 64-bit
		if len(r.buf)-r.pos < 8 {
			return apperr.New(apperr.CodeCorruptedInput, "Protobuf 64 位字段截断。", "")
		}
		r.pos += 8
		return nil
	case 2: // length-delimited
		_, err := r.readBytes()
		return err
	case 5: // 32-bit
		if len(r.buf)-r.pos < 4 {
			return apperr.New(apperr.CodeCorruptedInput, "Protobuf 32 位字段截断。", "")
		}
		r.pos += 4
		return nil
	default:
		return apperr.New(apperr.CodeCorruptedInput, fmt.Sprintf("不支持的 Protobuf wire type: %d", wireType), "")
	}
}

const (
	maxManifestPartitions   = 256
	maxManifestOperations   = 500_000
	maxManifestTotalExtents = 2_000_000
)

type manifestDecodeBudget struct {
	partitions int
	ops        int
	extents    int
}

// UnmarshalManifest decodes an AOSP DeltaArchiveManifest protobuf binary while enforcing
// strict partition, operation, and extent count caps DURING decoding (before memory amplification).
func UnmarshalManifest(raw []byte) (*DeltaArchiveManifest, error) {
	m := &DeltaArchiveManifest{BlockSize: 4096}
	r := &pbReader{buf: raw}
	var budget manifestDecodeBudget
	for !r.eof() {
		tag, err := r.readVarint()
		if err != nil {
			return nil, err
		}
		fieldNum := tag >> 3
		wireType := tag & 7
		switch fieldNum {
		case 3: // block_size (uint32)
			v, err := r.readVarint()
			if err != nil {
				return nil, err
			}
			m.BlockSize = uint32(v)
		case 4: // signatures_offset (uint64)
			v, err := r.readVarint()
			if err != nil {
				return nil, err
			}
			m.SignaturesOffset = v
		case 5: // signatures_size (uint64)
			v, err := r.readVarint()
			if err != nil {
				return nil, err
			}
			m.SignaturesSize = v
		case 12: // minor_version (uint32)
			v, err := r.readVarint()
			if err != nil {
				return nil, err
			}
			m.MinorVersion = uint32(v)
		case 13: // repeated PartitionUpdate partitions
			budget.partitions++
			if budget.partitions > maxManifestPartitions {
				return nil, apperr.New(apperr.CodeCorruptedInput, fmt.Sprintf("payload.bin 分区条目数超过安全上限（%d），已在解析期中止。", maxManifestPartitions), "")
			}
			sub, err := r.readBytes()
			if err != nil {
				return nil, err
			}
			pu, err := unmarshalPartitionUpdate(sub, &budget)
			if err != nil {
				return nil, err
			}
			m.Partitions = append(m.Partitions, pu)
		case 15: // DynamicPartitionMetadata
			sub, err := r.readBytes()
			if err != nil {
				return nil, err
			}
			dpm, err := unmarshalDynamicPartitionMetadata(sub)
			if err != nil {
				return nil, err
			}
			m.DynamicPartitionMetadata = dpm
		case 16: // partial_update (bool)
			v, err := r.readVarint()
			if err != nil {
				return nil, err
			}
			m.PartialUpdate = v != 0
		case 18: // security_patch_level (string)
			b, err := r.readBytes()
			if err != nil {
				return nil, err
			}
			m.SecurityPatchLevel = string(b)
		default:
			if err := r.skipField(wireType); err != nil {
				return nil, err
			}
		}
	}
	if m.BlockSize == 0 {
		m.BlockSize = 4096
	}
	return m, nil
}

func unmarshalPartitionUpdate(raw []byte, budget *manifestDecodeBudget) (PartitionUpdate, error) {
	var pu PartitionUpdate
	r := &pbReader{buf: raw}
	for !r.eof() {
		tag, err := r.readVarint()
		if err != nil {
			return pu, err
		}
		fieldNum := tag >> 3
		wireType := tag & 7
		switch fieldNum {
		case 1: // partition_name (string)
			b, err := r.readBytes()
			if err != nil {
				return pu, err
			}
			pu.PartitionName = string(b)
		case 6: // old_partition_info
			sub, err := r.readBytes()
			if err != nil {
				return pu, err
			}
			pi, err := unmarshalPartitionInfo(sub)
			if err != nil {
				return pu, err
			}
			pu.OldPartitionInfo = &pi
		case 7: // new_partition_info
			sub, err := r.readBytes()
			if err != nil {
				return pu, err
			}
			pi, err := unmarshalPartitionInfo(sub)
			if err != nil {
				return pu, err
			}
			pu.NewPartitionInfo = &pi
		case 8: // repeated InstallOperation operations
			if budget != nil {
				budget.ops++
				if budget.ops > maxManifestOperations {
					return pu, apperr.New(apperr.CodeCorruptedInput, fmt.Sprintf("payload.bin 操作条目总数超过安全上限（%d），已在解析期中止。", maxManifestOperations), pu.PartitionName)
				}
			}
			sub, err := r.readBytes()
			if err != nil {
				return pu, err
			}
			op, err := unmarshalInstallOperation(sub, budget)
			if err != nil {
				return pu, err
			}
			pu.Operations = append(pu.Operations, op)
		default:
			if err := r.skipField(wireType); err != nil {
				return pu, err
			}
		}
	}
	return pu, nil
}

func unmarshalPartitionInfo(raw []byte) (PartitionInfoMeta, error) {
	var pi PartitionInfoMeta
	r := &pbReader{buf: raw}
	for !r.eof() {
		tag, err := r.readVarint()
		if err != nil {
			return pi, err
		}
		switch tag >> 3 {
		case 1:
			v, err := r.readVarint()
			if err != nil {
				return pi, err
			}
			pi.Size = v
		case 2:
			b, err := r.readBytes()
			if err != nil {
				return pi, err
			}
			pi.Hash = append([]byte(nil), b...)
		default:
			if err := r.skipField(tag & 7); err != nil {
				return pi, err
			}
		}
	}
	return pi, nil
}

func unmarshalInstallOperation(raw []byte, budget *manifestDecodeBudget) (InstallOperation, error) {
	var op InstallOperation
	r := &pbReader{buf: raw}
	for !r.eof() {
		tag, err := r.readVarint()
		if err != nil {
			return op, err
		}
		switch tag >> 3 {
		case 1: // type (enum)
			v, err := r.readVarint()
			if err != nil {
				return op, err
			}
			op.Type = uint32(v)
		case 2: // data_offset (uint64)
			v, err := r.readVarint()
			if err != nil {
				return op, err
			}
			op.DataOffset = v
		case 3: // data_length (uint64)
			v, err := r.readVarint()
			if err != nil {
				return op, err
			}
			op.DataLength = v
		case 4: // repeated Extent src_extents
			if budget != nil {
				budget.extents++
				if budget.extents > maxManifestTotalExtents {
					return op, apperr.New(apperr.CodeCorruptedInput, fmt.Sprintf("payload.bin Extent 总数超过安全上限（%d），已在解析期中止。", maxManifestTotalExtents), "")
				}
			}
			sub, err := r.readBytes()
			if err != nil {
				return op, err
			}
			ext, err := unmarshalExtent(sub)
			if err != nil {
				return op, err
			}
			op.SrcExtents = append(op.SrcExtents, ext)
		case 6: // repeated Extent dst_extents
			if budget != nil {
				budget.extents++
				if budget.extents > maxManifestTotalExtents {
					return op, apperr.New(apperr.CodeCorruptedInput, fmt.Sprintf("payload.bin Extent 总数超过安全上限（%d），已在解析期中止。", maxManifestTotalExtents), "")
				}
			}
			sub, err := r.readBytes()
			if err != nil {
				return op, err
			}
			ext, err := unmarshalExtent(sub)
			if err != nil {
				return op, err
			}
			op.DstExtents = append(op.DstExtents, ext)
		case 8: // data_sha256_hash (bytes)
			b, err := r.readBytes()
			if err != nil {
				return op, err
			}
			op.DataSHA256Hash = append([]byte(nil), b...)
		default:
			if err := r.skipField(tag & 7); err != nil {
				return op, err
			}
		}
	}
	return op, nil
}

func unmarshalExtent(raw []byte) (Extent, error) {
	var ext Extent
	r := &pbReader{buf: raw}
	for !r.eof() {
		tag, err := r.readVarint()
		if err != nil {
			return ext, err
		}
		switch tag >> 3 {
		case 1:
			v, err := r.readVarint()
			if err != nil {
				return ext, err
			}
			ext.StartBlock = v
		case 2:
			v, err := r.readVarint()
			if err != nil {
				return ext, err
			}
			ext.NumBlocks = v
		default:
			if err := r.skipField(tag & 7); err != nil {
				return ext, err
			}
		}
	}
	return ext, nil
}

func unmarshalDynamicPartitionMetadata(raw []byte) (*DynamicPartitionMetadata, error) {
	dpm := &DynamicPartitionMetadata{}
	r := &pbReader{buf: raw}
	for !r.eof() {
		tag, err := r.readVarint()
		if err != nil {
			return nil, err
		}
		switch tag >> 3 {
		case 1: // repeated DynamicPartitionGroup groups
			sub, err := r.readBytes()
			if err != nil {
				return nil, err
			}
			g, err := unmarshalDynamicGroup(sub)
			if err != nil {
				return nil, err
			}
			dpm.Groups = append(dpm.Groups, g)
		case 2: // snapshot_enabled
			v, err := r.readVarint()
			if err != nil {
				return nil, err
			}
			dpm.SnapshotEnabled = v != 0
		case 3: // vabc_enabled
			v, err := r.readVarint()
			if err != nil {
				return nil, err
			}
			dpm.VABCEnabled = v != 0
		case 4: // vabc_compression_param
			b, err := r.readBytes()
			if err != nil {
				return nil, err
			}
			dpm.VABCCompressionType = string(b)
		default:
			if err := r.skipField(tag & 7); err != nil {
				return nil, err
			}
		}
	}
	return dpm, nil
}

func unmarshalDynamicGroup(raw []byte) (DynamicPartitionGroup, error) {
	var g DynamicPartitionGroup
	r := &pbReader{buf: raw}
	for !r.eof() {
		tag, err := r.readVarint()
		if err != nil {
			return g, err
		}
		switch tag >> 3 {
		case 1:
			b, err := r.readBytes()
			if err != nil {
				return g, err
			}
			g.Name = string(b)
		case 2:
			v, err := r.readVarint()
			if err != nil {
				return g, err
			}
			g.Size = v
		case 3:
			b, err := r.readBytes()
			if err != nil {
				return g, err
			}
			g.PartitionNames = append(g.PartitionNames, string(b))
		default:
			if err := r.skipField(tag & 7); err != nil {
				return g, err
			}
		}
	}
	return g, nil
}

// ---- Minimal Protobuf v2 Wire Format Writer (for structural payload.bin generation) ----

func appendVarintField(dst []byte, fieldNum uint64, val uint64) []byte {
	dst = binary.AppendUvarint(dst, (fieldNum<<3)|0)
	return binary.AppendUvarint(dst, val)
}

func appendBytesField(dst []byte, fieldNum uint64, val []byte) []byte {
	dst = binary.AppendUvarint(dst, (fieldNum<<3)|2)
	dst = binary.AppendUvarint(dst, uint64(len(val)))
	return append(dst, val...)
}

func marshalExtent(e Extent) []byte {
	var out []byte
	out = appendVarintField(out, 1, e.StartBlock)
	out = appendVarintField(out, 2, e.NumBlocks)
	return out
}

func marshalInstallOperation(op InstallOperation) []byte {
	var out []byte
	out = appendVarintField(out, 1, uint64(op.Type))
	if op.DataLength > 0 || op.DataOffset > 0 {
		out = appendVarintField(out, 2, op.DataOffset)
		out = appendVarintField(out, 3, op.DataLength)
	}
	for _, ext := range op.SrcExtents {
		out = appendBytesField(out, 4, marshalExtent(ext))
	}
	for _, ext := range op.DstExtents {
		out = appendBytesField(out, 6, marshalExtent(ext))
	}
	if len(op.DataSHA256Hash) > 0 {
		out = appendBytesField(out, 8, op.DataSHA256Hash)
	}
	return out
}

func marshalPartitionInfo(pi *PartitionInfoMeta) []byte {
	var out []byte
	out = appendVarintField(out, 1, pi.Size)
	if len(pi.Hash) > 0 {
		out = appendBytesField(out, 2, pi.Hash)
	}
	return out
}

func marshalPartitionUpdate(pu PartitionUpdate) []byte {
	var out []byte
	out = appendBytesField(out, 1, []byte(pu.PartitionName))
	if pu.OldPartitionInfo != nil {
		out = appendBytesField(out, 6, marshalPartitionInfo(pu.OldPartitionInfo))
	}
	if pu.NewPartitionInfo != nil {
		out = appendBytesField(out, 7, marshalPartitionInfo(pu.NewPartitionInfo))
	}
	for _, op := range pu.Operations {
		out = appendBytesField(out, 8, marshalInstallOperation(op))
	}
	return out
}

// MarshalManifest encodes a DeltaArchiveManifest into standard AOSP protobuf wire format.
func MarshalManifest(m *DeltaArchiveManifest) []byte {
	var out []byte
	bs := m.BlockSize
	if bs == 0 {
		bs = 4096
	}
	out = appendVarintField(out, 3, uint64(bs))
	if m.SignaturesOffset > 0 {
		out = appendVarintField(out, 4, m.SignaturesOffset)
	}
	if m.SignaturesSize > 0 {
		out = appendVarintField(out, 5, m.SignaturesSize)
	}
	out = appendVarintField(out, 12, uint64(m.MinorVersion))
	for _, pu := range m.Partitions {
		out = appendBytesField(out, 13, marshalPartitionUpdate(pu))
	}
	if m.PartialUpdate {
		out = appendVarintField(out, 16, 1)
	}
	if m.SecurityPatchLevel != "" {
		out = appendBytesField(out, 18, []byte(m.SecurityPatchLevel))
	}
	return out
}
