package superimage

import (
	"context"
	"fmt"
	"io"

	"omniforge/internal/core/apperr"
	"omniforge/internal/core/sparse"
)

type SlotInspection struct {
	Slot   uint32  `json:"slot"`
	Layout *Layout `json:"layout,omitempty"`
	Issue  string  `json:"issue,omitempty"`
}

// MissingData counts nonempty, active partitions whose extents cannot be
// read from the inspected image.
func (l Layout) MissingData() int {
	count := 0
	for _, part := range l.Partitions {
		if part.DataMissing() {
			count++
		}
	}
	return count
}

func (p Partition) DataMissing() bool {
	return p.SizeBytes > 0 && p.Attributes&partDisabled == 0 && p.Unavailable != ""
}

// InspectSlots shares one raw reader or Sparse index across all metadata slots.
// A damaged slot is reported separately so another slot remains inspectable.
// visit can read the current slot's partitions before moving to the next slot.
func InspectSlots(ctx context.Context, source string, visit func(*Image) error) ([]SlotInspection, error) {
	image, err := openSuperData(ctx, source)
	if err != nil {
		return nil, err
	}
	defer image.Close()
	return image.inspectSlots(ctx, visit)
}

// InspectShardSlots uses the merged logical address space without creating
// a raw image. Explicit coverage is required for logical partition reads.
func InspectShardSlots(ctx context.Context, shard *sparse.ShardReader, source string, encodedBytes int64, visit func(*Image) error) ([]SlotInspection, error) {
	image := &Image{data: shard, covered: shard.Covered,
		Layout: Layout{SourcePath: source, FileBytes: encodedBytes, LogicalBytes: shard.Size(), Sparse: true}}
	return image.inspectSlots(ctx, visit)
}

// InspectLogicalSlots reads a bounded logical view, such as an already indexed
// Sparse replacement. The caller retains ownership of the reader.
func InspectLogicalSlots(ctx context.Context, data io.ReaderAt, layout Layout, visit func(*Image) error) ([]SlotInspection, error) {
	image := &Image{data: io.NewSectionReader(data, 0, layout.LogicalBytes), Layout: layout}
	return image.inspectSlots(ctx, visit)
}

func (image *Image) inspectSlots(ctx context.Context, visit func(*Image) error) ([]SlotInspection, error) {
	if err := image.loadGeometry(); err != nil {
		return nil, err
	}
	count := image.Layout.Geometry.SlotCount
	// Bound aggregate reports even when input declares an implausible number
	// of slots. The single-slot inspector remains available for such images.
	const maxAuditSlots = 32
	if count > maxAuditSlots {
		return nil, apperr.New(apperr.CodeUnsupportedFormat, "元数据声明的槽位过多，无法自动体检全部槽位。", fmt.Sprintf("slots=%d", count))
	}
	slots := make([]SlotInspection, 0, count)
	for slot := uint32(0); slot < count; slot++ {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if err := image.loadSlot(ctx, slot); err != nil {
			if ctx.Err() != nil {
				return nil, ctx.Err()
			}
			slots = append(slots, SlotInspection{Slot: slot, Issue: apperr.AsError(err).UserMessage})
			continue
		}
		layout := image.Layout
		slots = append(slots, SlotInspection{Slot: slot, Layout: &layout})
		if visit != nil {
			if err := visit(image); err != nil {
				return nil, err
			}
		}
	}
	return slots, nil
}
