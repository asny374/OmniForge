package imgengine

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"testing"
)

func TestExtractCompositeBatchCrossingBufferAndAdjacent(t *testing.T) {
	dir := t.TempDir()
	source := filepath.Join(dir, "source.img")
	const boundary = 256 << 10
	data := make([]byte, 2*boundary)
	for i := range data {
		data[i] = byte(i % 251)
	}
	if err := os.WriteFile(source, data, 0600); err != nil {
		t.Fatal(err)
	}
	scan := CompositeScan{SourcePath: source, SourceBytes: int64(len(data)), SourceSHA256: fmt.Sprintf("%x", sha256.Sum256(data)),
		Segments: []CompositeSegment{
			{OffsetBytes: boundary - 7, AvailableBytes: 10, ExpectedBytes: 10},
			{OffsetBytes: boundary + 3, AvailableBytes: 8, ExpectedBytes: 8},
			{OffsetBytes: boundary + 20, AvailableBytes: 5, ExpectedBytes: 12},
		}}
	first, second, last := filepath.Join(dir, "first.img"), filepath.Join(dir, "second.img"), filepath.Join(dir, "last.img")
	var done int64
	outputs, err := ExtractCompositeBatch(context.Background(), scan, []CompositeTarget{{Index: 1, OutputPath: second}, {Index: 0, OutputPath: first}},
		func(next, total int64) {
			if next <= done || total != scan.SourceBytes {
				t.Fatalf("input stream progress restarted or total changed: done=%d next=%d total=%d", done, next, total)
			}
			done = next
		})
	if err != nil || len(outputs) != 2 || outputs[0].ImagePath != first || outputs[1].ImagePath != second || done != scan.SourceBytes {
		t.Fatalf("unexpected batch result: %+v, %v", outputs, err)
	}
	for i, output := range outputs {
		seg := scan.Segments[i]
		want := data[seg.OffsetBytes : seg.OffsetBytes+seg.AvailableBytes]
		got, err := os.ReadFile(output.ImagePath)
		if err != nil || !bytes.Equal(got, want) || output.SHA256 != fmt.Sprintf("%x", sha256.Sum256(want)) {
			t.Fatalf("incorrect range output %d: %v", i, err)
		}
	}
	newPath := filepath.Join(dir, "new.img")
	if _, err := ExtractCompositeBatch(context.Background(), scan, []CompositeTarget{{Index: 0, OutputPath: newPath}, {Index: 1, OutputPath: second}}, nil); !os.IsExist(err) {
		t.Fatalf("expected existing output to block the batch: %v", err)
	}
	if _, err := os.Stat(newPath); !os.IsNotExist(err) {
		t.Fatalf("failed batch left its earlier output: %v", err)
	}
	if got, err := os.ReadFile(second); err != nil || !bytes.Equal(got, data[boundary+3:boundary+11]) {
		t.Fatalf("failed batch changed the pre-existing file: %v", err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	if _, err := ExtractCompositeBatch(ctx, scan, []CompositeTarget{{Index: 0, OutputPath: newPath}, {Index: 2, OutputPath: last}},
		func(_, _ int64) { cancel() }); !errors.Is(err, context.Canceled) {
		t.Fatalf("canceled extraction returned %v", err)
	}
	for _, path := range []string{newPath, last} {
		if _, err := os.Stat(path); !os.IsNotExist(err) {
			t.Fatalf("canceled extraction left %s: %v", path, err)
		}
	}
}
