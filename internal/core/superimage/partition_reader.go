package superimage

import (
	"io"
	"sort"
)

type partitionSpan struct {
	end    int64
	offset int64
	zero   bool
}

type partitionReader struct {
	data  io.ReaderAt
	spans []partitionSpan
}

// OpenPartition exposes a logical partition without writing an extracted image.
// The reader is valid while the parent image is open.
func (i *Image) OpenPartition(name string) (*io.SectionReader, error) {
	part, err := i.Partition(name)
	if err != nil {
		return nil, err
	}
	reader := partitionReader{data: i.data}
	var end int64
	for _, extent := range i.partitions[name] {
		end += int64(extent.sectors * sectorSize)
		reader.spans = append(reader.spans, partitionSpan{end: end, offset: int64(extent.offset * sectorSize), zero: extent.zero})
	}
	return io.NewSectionReader(reader, 0, part.SizeBytes), nil
}

func (r partitionReader) ReadAt(buf []byte, offset int64) (int, error) {
	var read int
	index := sort.Search(len(r.spans), func(j int) bool { return r.spans[j].end > offset })
	for index < len(r.spans) && read < len(buf) {
		span := r.spans[index]
		var start int64
		if index > 0 {
			start = r.spans[index-1].end
		}
		length := int(min(int64(len(buf)-read), span.end-offset))
		if span.zero {
			clear(buf[read : read+length])
		} else {
			n, err := r.data.ReadAt(buf[read:read+length], span.offset+offset-start)
			if err != nil {
				return read + n, err
			}
			if n != length {
				return read + n, io.ErrUnexpectedEOF
			}
		}
		read += length
		offset += int64(length)
		index++
	}
	if read != len(buf) {
		return read, io.EOF
	}
	return read, nil
}
