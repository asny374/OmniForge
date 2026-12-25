package sparse

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"omniforge/internal/core/apperr"
)

func TestBatch52ResparseCountAccountsForLeadingDontCareHeader(t *testing.T) {
	// run starts after a 4096-byte DONT_CARE hole (run.start > end == 0).
	// Total cost = 12 (DONT_CARE) + 12 (RAW) + 8192 = 8216 bytes.
	// Capacity = 8212 bytes falls in [8192+12, 8192+23]: only 1 block (4096) fits with 24-byte overhead.
	// Previously, omitting the DONT_CARE header computed available=8200 -> split=8192 == run.length -> false error.
	runs := []backedRun{
		{kind: ChunkTypeRaw, start: 4096, length: 8192},
	}
	count, err := resparseCount(context.Background(), runs, 4096, 8212+28+12)
	if err != nil {
		t.Fatalf("unexpected resparseCount error at DONT_CARE boundary: %v", err)
	}
	if count != 2 {
		t.Fatalf("expected 2 fragments, got %d", count)
	}
}

func TestBatch52SparseFromFileRejectsOversizedBlockSize(t *testing.T) {
	dir := t.TempDir()
	raw := filepath.Join(dir, "in.raw")
	if err := os.WriteFile(raw, make([]byte, 4096), 0o644); err != nil {
		t.Fatal(err)
	}
	err := SparseFromFile(context.Background(), raw, filepath.Join(dir, "out.img"), 2<<20, nil)
	if err == nil || apperr.AsError(err).Code != apperr.CodeInvalidPath {
		t.Fatalf("expected CodeInvalidPath for >1 MiB SparseBlockSize, got %v", err)
	}
}
