package imgengine

import (
	"context"
	"encoding/binary"
	"os"
	"path/filepath"
	"testing"

	"omniforge/internal/core/apperr"
)

func TestUnpackExt4RejectsOversizedBlockGroupDescriptors(t *testing.T) {
	dir := t.TempDir()
	badImg := filepath.Join(dir, "bad_bgd.img")

	// Craft a 16 KiB image with a valid ext4 magic and huge claimed group count (> 64 MiB BGD table)
	// by setting s_blocks_per_group = 1 and s_blocks_count_lo = 3_000_000 (which also exceeds file size),
	// and also test exact file-sized case with descriptorSize=0 (invalid) and groupBlocks=0 (invalid).
	for _, tc := range []struct {
		name        string
		totalBlocks uint32
		groupBlocks uint32
	}{
		{"zero_group_blocks", 4, 0},
		{"blocks_exceed_file", 3_000_000, 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			buf := make([]byte, 16*1024)
			sb := buf[superblockOff:]
			binary.LittleEndian.PutUint32(sb[4:8], tc.totalBlocks)
			binary.LittleEndian.PutUint32(sb[24:28], 2) // 4096-byte blocks
			binary.LittleEndian.PutUint32(sb[32:36], tc.groupBlocks)
			binary.LittleEndian.PutUint16(sb[56:58], ext4SuperMagic)
			if err := os.WriteFile(badImg, buf, 0o644); err != nil {
				t.Fatal(err)
			}
			eng := New(nil, nil, nil)
			_, err := eng.UnpackImage(context.Background(), UnpackRequest{
				ImagePath:   badImg,
				WorkTreeDir: filepath.Join(dir, "work_"+tc.name),
				ContextDir:  filepath.Join(dir, "ctx_"+tc.name),
			}, nil)
			if err == nil {
				t.Fatalf("expected UnpackImage to reject malformed ext4 superblock (%s)", tc.name)
			}
			if pub := apperr.ToPublic(err); pub.Code != apperr.CodeCorruptedInput {
				t.Fatalf("expected CodeCorruptedInput, got %+v", pub)
			}
		})
	}
}
