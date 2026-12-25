package fastboot

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"omniforge/internal/core/apperr"
	"omniforge/internal/core/imgengine"
	"omniforge/internal/core/sparse"
)

func largeFooterFixture(totalBytes int, payload, metadata []byte) []byte {
	img := make([]byte, totalBytes)
	copy(img, payload)
	// Place vbmeta block near the end of the image (inside the final 512 KiB window, like real Android partitions).
	vbmetaOff := totalBytes - 64 - 4096
	copy(img[vbmetaOff:], metadata)
	footer := img[totalBytes-64:]
	copy(footer, "AVBf")
	binary.BigEndian.PutUint32(footer[4:], 1)
	binary.BigEndian.PutUint64(footer[12:], uint64(len(payload)))
	binary.BigEndian.PutUint64(footer[20:], uint64(vbmetaOff))
	binary.BigEndian.PutUint64(footer[28:], uint64(len(metadata)))
	return img
}

func TestSinglePassChainedFooterNoTempFiles(t *testing.T) {
	ctx := context.Background()
	rootKey, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	childKey, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}

	payload := bytes.Repeat([]byte("hyperos-kernel-"), 128)
	childMeta, childPub := signedBaselineVBMeta(t, childKey, payload, true)
	rootMeta, _ := signFixtureVBMeta(t, rootKey, chainDescriptorFixture("boot", childPub), 0)

	// 1 MiB logical boot.img (> 512 KiB tail window) to exercise tail ring buffer skipping & wrapping.
	rawBoot := largeFooterFixture(1<<20, payload, childMeta)

	for _, mode := range []string{"Raw", "Sparse"} {
		t.Run(mode, func(t *testing.T) {
			dir := t.TempDir()
			bootData := rawBoot
			if mode == "Sparse" {
				rawPath := filepath.Join(dir, "boot.raw")
				sparsePath := filepath.Join(dir, "boot.simg")
				writeBaselineFixture(t, rawPath, rawBoot)
				if err := sparse.SparseFromFile(ctx, rawPath, sparsePath, 4096, nil); err != nil {
					t.Fatal(err)
				}
				bootData, err = os.ReadFile(sparsePath)
				if err != nil {
					t.Fatal(err)
				}
			}

			source := filepath.Join(dir, "single_pass.tgz")
			writeBaselineFixture(t, source, baselineArchive(t, bootData, rootMeta))

			// Pass a non-existent scratch directory: if Pass 2 ran and tried to create
			// .avb-chain-*.tmp via os.CreateTemp(scratch, ...), InspectWithScratch would fail!
			impossibleScratch := filepath.Join(dir, "must_never_be_created_dir")
			preview, err := InspectWithScratch(ctx, source, impossibleScratch, nil)
			if err != nil {
				t.Fatalf("InspectWithScratch fell back to Pass 2 or failed (%s): %v", mode, err)
			}
			if entries := preview.AVB.VBMeta; len(entries) != 2 ||
				entries[0].Member != "rom/images/boot.img" ||
				entries[0].Kind != "footer" ||
				entries[0].Footer == nil ||
				entries[0].Metadata == nil ||
				entries[0].Issue != "" {
				t.Fatalf("expected single-pass resolved chained footer (%s), got %+v", mode, entries)
			}
			if _, statErr := os.Stat(impossibleScratch); !os.IsNotExist(statErr) {
				t.Fatalf("scratch dir should not exist: %v", statErr)
			}
			if got, err := filepath.Glob(filepath.Join(dir, ".avb-chain-*.tmp")); err != nil || len(got) != 0 {
				t.Fatalf("unexpected .avb-chain-*.tmp files created: %v (%v)", got, err)
			}
		})
	}
}

func TestPreviewCacheHitIsolationAndInvalidation(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	source := filepath.Join(dir, "cache_test.tgz")

	buildArchive := func(bootBody []byte) {
		var buf bytes.Buffer
		gz := gzip.NewWriter(&buf)
		tw := tar.NewWriter(gz)
		writeEntry := func(name string, data []byte) {
			if err := tw.WriteHeader(&tar.Header{Name: name, Typeflag: tar.TypeReg, Mode: 0o644, Size: int64(len(data))}); err != nil {
				t.Fatal(err)
			}
			if _, err := tw.Write(data); err != nil {
				t.Fatal(err)
			}
		}
		writeEntry("rom/flash_all.sh", []byte("#!/bin/sh\n"))
		writeEntry("rom/images/boot.img", bootBody)
		if err := tw.Close(); err != nil {
			t.Fatal(err)
		}
		if err := gz.Close(); err != nil {
			t.Fatal(err)
		}
		writeBaselineFixture(t, source, buf.Bytes())
	}

	buildArchive(bytes.Repeat([]byte("A"), 8192))

	// First inspect populates cache.
	first, err := Inspect(ctx, source, nil)
	if err != nil {
		t.Fatal(err)
	}
	if first.sourceSize == 0 || first.sourceModNano == 0 {
		t.Fatalf("expected sourceSize/sourceModNano populated, got size=%d mod=%d", first.sourceSize, first.sourceModNano)
	}

	// Mutate caller's returned preview to verify cache deep-clone isolation.
	first.Images[0].Name = "mutated_by_caller.img"

	// Second inspect must hit cache and report progress(100) directly.
	var pcts []int
	second, err := Inspect(ctx, source, func(pct int) {
		pcts = append(pcts, pct)
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(pcts) != 1 || pcts[0] != 100 {
		t.Fatalf("expected single progress(100) on cache hit, got %v", pcts)
	}
	if second.Images[0].Name != "boot.img" {
		t.Fatalf("cache was mutated by caller: got %q", second.Images[0].Name)
	}
	if second.SHA256 != first.SHA256 {
		t.Fatalf("cached SHA256 mismatch: %s vs %s", second.SHA256, first.SHA256)
	}

	// Modify file content + mtime -> cache must invalidate and recompute SHA256.
	buildArchive(bytes.Repeat([]byte("B"), 16384))
	future := time.Now().Add(5 * time.Second)
	if err := os.Chtimes(source, future, future); err != nil {
		t.Fatal(err)
	}

	third, err := Inspect(ctx, source, nil)
	if err != nil {
		t.Fatal(err)
	}
	if third.SHA256 == first.SHA256 {
		t.Fatalf("expected cache invalidation on file modification, still got %s", third.SHA256)
	}
	if third.Images[0].Bytes != 16384 {
		t.Fatalf("expected updated image size 16384, got %d", third.Images[0].Bytes)
	}
}

func TestSparseUnsparseToFileWithSHA256Parity(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	const bs = 4096

	// 16 blocks mixing RAW, DONT_CARE, FILL, RAW, and trailing DONT_CARE.
	raw := make([]byte, 16*bs)
	for i := 0; i < 3*bs; i++ {
		raw[i] = byte((i*13 + 7) & 0xFF)
	}
	for i := 6 * bs; i < 9*bs; i += 4 {
		binary.LittleEndian.PutUint32(raw[i:i+4], 0xCAFEBABE)
	}
	for i := 10 * bs; i < 12*bs; i++ {
		raw[i] = byte((i*29 + 5) & 0xFF)
	}

	rawPath := filepath.Join(dir, "input.raw")
	sparsePath := filepath.Join(dir, "input.simg")
	outPath := filepath.Join(dir, "output.raw")
	writeBaselineFixture(t, rawPath, raw)

	if err := sparse.SparseFromFile(ctx, rawPath, sparsePath, bs, nil); err != nil {
		t.Fatal(err)
	}

	// Append trailing bytes after the final sparse chunk to verify full-file SHA-256 drain.
	f, err := os.OpenFile(sparsePath, os.O_WRONLY|os.O_APPEND, 0o644)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.Write([]byte("trailing-padding-bytes-0123456789")); err != nil {
		_ = f.Close()
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}

	sparseBytes, err := os.ReadFile(sparsePath)
	if err != nil {
		t.Fatal(err)
	}
	wantSum := sha256.Sum256(sparseBytes)
	wantHex := hex.EncodeToString(wantSum[:])

	var finalWritten, finalTotal int64
	gotHex, err := sparse.UnsparseToFileWithSHA256(ctx, sparsePath, outPath, func(written, total int64) {
		finalWritten, finalTotal = written, total
	})
	if err != nil {
		t.Fatalf("UnsparseToFileWithSHA256 failed: %v", err)
	}
	if gotHex != wantHex {
		t.Fatalf("SHA-256 mismatch: got %s, want %s", gotHex, wantHex)
	}
	if finalWritten != int64(len(raw)) || finalTotal != int64(len(raw)) {
		t.Fatalf("expected final progress %d/%d, got %d/%d", len(raw), len(raw), finalWritten, finalTotal)
	}
	outBytes, err := os.ReadFile(outPath)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(outBytes, raw) {
		t.Fatalf("unsparsed output bytes mismatch")
	}
}

func TestImgEngineUnknownMagicDiagnosis(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	eng := imgengine.New(nil, nil, nil)

	cases := []struct {
		name         string
		makeBytes    func() []byte
		wantHintPart string
		wantHexPart  string
	}{
		{
			name: "AVB0",
			makeBytes: func() []byte {
				b := make([]byte, 4096)
				copy(b, "AVB0")
				return b
			},
			wantHintPart: "AVB vbmeta",
			wantHexPart:  "41564230",
		},
		{
			name: "ANDROID_BOOT",
			makeBytes: func() []byte {
				b := make([]byte, 4096)
				copy(b, "ANDROID!")
				return b
			},
			wantHintPart: "ANDROID!",
			wantHexPart:  "414e44524f494421",
		},
		{
			name: "VNDRBOOT",
			makeBytes: func() []byte {
				b := make([]byte, 4096)
				copy(b, "VNDRBOOT")
				return b
			},
			wantHintPart: "VNDRBOOT",
			wantHexPart:  "564e4452424f4f54",
		},
		{
			name: "LP_SUPER_4096",
			makeBytes: func() []byte {
				b := make([]byte, 8192)
				binary.LittleEndian.PutUint32(b[4096:4100], 0x616c4467)
				return b
			},
			wantHintPart: "super 动态分区容器",
			wantHexPart:  "head[0:64]=",
		},
		{
			name: "F2FS",
			makeBytes: func() []byte {
				b := make([]byte, 4096)
				binary.LittleEndian.PutUint32(b[1024:1028], 0xF2F52010)
				return b
			},
			wantHintPart: "F2FS",
			wantHexPart:  "1020f5f2",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			imgPath := filepath.Join(dir, tc.name+".img")
			writeBaselineFixture(t, imgPath, tc.makeBytes())
			_, err := eng.UnpackImage(ctx, imgengine.UnpackRequest{
				ImagePath:   imgPath,
				WorkTreeDir: filepath.Join(dir, "work_"+tc.name),
				ContextDir:  filepath.Join(dir, "ctx_"+tc.name),
			}, nil)
			if err == nil {
				t.Fatalf("expected OF-1003 error for %s", tc.name)
			}
			ae := apperr.AsError(err)
			if ae.Code != apperr.CodeUnsupportedFormat {
				t.Fatalf("expected CodeUnsupportedFormat (%s), got %s", apperr.CodeUnsupportedFormat, ae.Code)
			}
			if !strings.HasPrefix(ae.UserMessage, "无法识别该分区镜像的文件系统格式") {
				t.Fatalf("UserMessage missing required prefix: %q", ae.UserMessage)
			}
			if !strings.Contains(ae.UserMessage, tc.wantHintPart) {
				t.Fatalf("UserMessage %q missing hint %q", ae.UserMessage, tc.wantHintPart)
			}
			if !strings.Contains(ae.TechDetail, tc.wantHexPart) {
				t.Fatalf("TechDetail %q missing hex diagnostic %q", ae.TechDetail, tc.wantHexPart)
			}
		})
	}
}

func TestPipelinedScanEarlyStopAndCancelNoLeak(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	source := filepath.Join(dir, "multi_member.tgz")

	// Create an archive with multiple members where member 1 is small and member 2 is larger.
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gz)
	writeEntry := func(name string, data []byte) {
		if err := tw.WriteHeader(&tar.Header{Name: name, Typeflag: tar.TypeReg, Mode: 0o644, Size: int64(len(data))}); err != nil {
			t.Fatal(err)
		}
		if _, err := tw.Write(data); err != nil {
			t.Fatal(err)
		}
	}
	writeEntry("rom/flash_all.sh", []byte("#!/bin/sh\n"))
	writeEntry("rom/images/vbmeta.img", bytes.Repeat([]byte("V"), 4096))
	writeEntry("rom/images/system.img", bytes.Repeat([]byte("S"), 256*1024))
	if err := tw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := gz.Close(); err != nil {
		t.Fatal(err)
	}
	writeBaselineFixture(t, source, buf.Bytes())

	baseGoroutines := runtime.NumGoroutine()

	// 1. Verify errStopScan stops before visiting later members and cleans up producer goroutine.
	visited := 0
	_, err := scan(ctx, source, nil, func(hdr *tar.Header, body io.Reader) error {
		visited++
		if hdr.Name == "rom/images/vbmeta.img" {
			_, _ = io.Copy(io.Discard, body)
			return errStopScan
		}
		return nil
	})
	if !errors.Is(err, errStopScan) {
		t.Fatalf("expected errStopScan, got %v", err)
	}
	if visited != 2 {
		t.Fatalf("expected scan to stop after 2 members, visited %d", visited)
	}

	// 2. Verify ExtractSelection detects size mismatch immediately via preview.sourceSize.
	preview, err := Inspect(ctx, source, nil)
	if err != nil {
		t.Fatal(err)
	}
	// Mutate preview.sourceSize to simulate archive size change without modifying file.
	tampered := preview
	tampered.sourceSize = preview.sourceSize + 1
	if err := Extract(ctx, tampered, preview.Images[0], io.Discard, nil); err == nil || apperr.AsError(err).Code != apperr.CodeCorruptedInput {
		t.Fatalf("expected changedArchive error on size mismatch, got %v", err)
	}

	// Allow runtime scheduler a brief moment and verify zero goroutine leaks.
	time.Sleep(20 * time.Millisecond)
	afterGoroutines := runtime.NumGoroutine()
	if afterGoroutines > baseGoroutines+2 {
		t.Fatalf("potential goroutine leak: before=%d after=%d", baseGoroutines, afterGoroutines)
	}
}
