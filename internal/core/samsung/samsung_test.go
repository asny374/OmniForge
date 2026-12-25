package samsung

import (
	"archive/tar"
	"bytes"
	"context"
	"crypto/md5"
	"encoding/hex"
	"fmt"
	"math/rand"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"omniforge/internal/core/apperr"
)

func TestXXH32OfficialVectors(t *testing.T) {
	cases := []struct {
		in   string
		want uint32
	}{
		{"", 0x02CC5D05},
		{"a", 0x550D7456},
		{"abc", 0x32D153FF},
		{"abcdefghijklmnopqrstuvwxyz", 0x63A14D5F},
	}
	for _, tc := range cases {
		if got := xxh32Bytes([]byte(tc.in), 0); got != tc.want {
			t.Fatalf("xxh32(%q) = 0x%08x, want 0x%08x", tc.in, got, tc.want)
		}
		// Verify streaming byte-by-byte produces identical digest.
		var st xxh32State
		st.Reset(0)
		for i := 0; i < len(tc.in); i++ {
			st.Write([]byte{tc.in[i]})
		}
		if got := st.Sum32(); got != tc.want {
			t.Fatalf("streaming xxh32(%q) = 0x%08x, want 0x%08x", tc.in, got, tc.want)
		}
	}
}

func TestLZ4FrameB6ContentSizeRoundTrip(t *testing.T) {
	// 1. Repetitive compressible payload (> 2.5 MiB, crosses multiple 1 MiB -B6 blocks).
	var multiBlock bytes.Buffer
	pattern := []byte("SAMSUNG-ODIN-LZ4-B6-CONTENT-SIZE-PATTERN-0123456789ABCDEF")
	for multiBlock.Len() < (2<<20)+(512<<10) {
		multiBlock.Write(pattern)
	}
	// 2. Pseudo-random incompressible payload (64 KiB) to test uncompressed-block fallback.
	rng := rand.New(rand.NewSource(42))
	randomBuf := make([]byte, 64<<10)
	_, _ = rng.Read(randomBuf)

	payloads := []struct {
		name string
		data []byte
	}{
		{"empty", []byte{}},
		{"tiny", []byte("hello samsung odin")},
		{"incompressible_64k", randomBuf},
		{"multi_block_2.5m", multiBlock.Bytes()},
	}

	for _, tc := range payloads {
		t.Run(tc.name, func(t *testing.T) {
			var comp bytes.Buffer
			n, err := CompressLZ4FrameB6(&comp, bytes.NewReader(tc.data), uint64(len(tc.data)))
			if err != nil {
				t.Fatalf("CompressLZ4FrameB6 failed: %v", err)
			}
			if int64(comp.Len()) != n {
				t.Fatalf("written mismatch: %d vs %d", n, comp.Len())
			}

			// Verify exact Samsung `lz4 -B6 --content-size` frame header bytes.
			hdr, err := InspectLZ4Header(bytes.NewReader(comp.Bytes()))
			if err != nil {
				t.Fatalf("InspectLZ4Header failed: %v", err)
			}
			if !hdr.Valid || !hdr.HasContentSize || !hdr.ContentChecksum || hdr.BlockMaxID != 6 || hdr.BlockMaxBytes != (1<<20) || hdr.ContentSize != uint64(len(tc.data)) {
				t.Fatalf("unexpected LZ4 header: %+v", hdr)
			}
			if tc.name == "multi_block_2.5m" && comp.Len() >= len(tc.data)/4 {
				t.Fatalf("expected strong compression on repetitive 2.5 MiB payload, got %d bytes", comp.Len())
			}

			var decomp bytes.Buffer
			outN, _, err := DecompressLZ4Frame(&decomp, bytes.NewReader(comp.Bytes()))
			if err != nil {
				t.Fatalf("DecompressLZ4Frame failed: %v", err)
			}
			if outN != int64(len(tc.data)) || !bytes.Equal(decomp.Bytes(), tc.data) {
				t.Fatalf("round-trip mismatch: got %d bytes, want %d", outN, len(tc.data))
			}

			// Corrupt last byte (content XXH32 checksum) -> must be rejected with OF-1004.
			corrupted := append([]byte(nil), comp.Bytes()...)
			corrupted[len(corrupted)-1] ^= 0xFF
			var sink bytes.Buffer
			if _, _, err := DecompressLZ4Frame(&sink, bytes.NewReader(corrupted)); err == nil || apperr.ToPublic(err).Code != apperr.CodeCorruptedInput {
				t.Fatalf("expected OF-1004 on corrupted checksum, got %v", err)
			}
		})
	}
}

func makeSyntheticOdinTarMD5(t *testing.T, dest string, members map[string][]byte) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(dest), 0755); err != nil {
		t.Fatal(err)
	}
	var tarBuf bytes.Buffer
	tw := tar.NewWriter(&tarBuf)
	for name, body := range members {
		if err := tw.WriteHeader(&tar.Header{
			Typeflag: tar.TypeReg,
			Name:     name,
			Size:     int64(len(body)),
			Mode:     0644,
			Format:   tar.FormatUSTAR,
		}); err != nil {
			t.Fatal(err)
		}
		if _, err := tw.Write(body); err != nil {
			t.Fatal(err)
		}
	}
	if err := tw.Close(); err != nil {
		t.Fatal(err)
	}
	sum := md5.Sum(tarBuf.Bytes())
	tarName := strings.TrimSuffix(filepath.Base(dest), ".md5")
	trailer := fmt.Sprintf("%s  %s\n", hex.EncodeToString(sum[:]), tarName)
	full := append(tarBuf.Bytes(), []byte(trailer)...)
	if err := os.WriteFile(dest, full, 0644); err != nil {
		t.Fatal(err)
	}
}

func TestOdinTarMD5UnpackModifyRepackClosedLoop(t *testing.T) {
	root := filepath.Join(t.TempDir(), "三星 固件 闭环测试")
	origBoot := bytes.Repeat([]byte("ANDROID!SAMSUNG_BOOT_V1_"), 2048)
	var bootLZ4 bytes.Buffer
	if _, err := CompressLZ4FrameB6(&bootLZ4, bytes.NewReader(origBoot), uint64(len(origBoot))); err != nil {
		t.Fatal(err)
	}
	origVBMeta := bytes.Repeat([]byte("AVB0_VBMETA_TEST"), 256)

	srcArchive := filepath.Join(root, "原包 目录", "AP_G998BXXS9EWH1_CL12345.tar.md5")
	makeSyntheticOdinTarMD5(t, srcArchive, map[string][]byte{
		"boot.img.lz4": bootLZ4.Bytes(),
		"vbmeta.img":   origVBMeta,
	})
	origArchiveBytes, err := os.ReadFile(srcArchive)
	if err != nil {
		t.Fatal(err)
	}

	// 1. InspectArchive validates MD5 trailer, Samsung binary version, and embedded LZ4 header.
	insp, err := InspectArchive(context.Background(), srcArchive)
	if err != nil {
		t.Fatalf("InspectArchive failed: %v", err)
	}
	if !insp.HasMD5Trailer || !insp.MD5Matched || insp.SamsungVersion.BinaryLevel != 9 || len(insp.Members) != 2 {
		t.Fatalf("unexpected inspection: %+v", insp)
	}

	// 2. UnpackArchive extracts & decompresses boot.img.lz4 -> images/boot.img without mutating source.
	unpackDir := filepath.Join(root, "解包 工作区")
	unpacked, err := UnpackArchive(context.Background(), srcArchive, unpackDir, true, nil)
	if err != nil {
		t.Fatalf("UnpackArchive failed: %v", err)
	}
	gotBoot, err := os.ReadFile(filepath.Join(unpacked.ImagesDir, "boot.img"))
	if err != nil || !bytes.Equal(gotBoot, origBoot) {
		t.Fatalf("unpacked boot.img mismatch: err=%v len=%d", err, len(gotBoot))
	}

	// 3. Modify boot.img in unpacked workspace and repack with pure-Go lz4 -B6 --content-size + Odin MD5 trailer.
	modBoot := append([]byte("PATCHED_BOOT_HEADER_"), origBoot...)
	if err := os.WriteFile(filepath.Join(unpacked.ImagesDir, "boot.img"), modBoot, 0644); err != nil {
		t.Fatal(err)
	}
	repackDir := filepath.Join(root, "回打包 成品")
	repacked, err := RepackFromUnpackedDir(context.Background(), unpackDir, repackDir, "", nil)
	if err != nil {
		t.Fatalf("RepackFromUnpackedDir failed: %v", err)
	}
	if repacked.MembersWritten != 2 || repacked.LZ4Recompressed != 1 || !repacked.Readback.MD5Matched {
		t.Fatalf("unexpected repack result: %+v", repacked)
	}

	// 4. Re-unpack repacked archive to prove modified boot.img & untouched vbmeta.img round-trip cleanly.
	verifyDir := filepath.Join(root, "二次 解包 核验")
	verified, err := UnpackArchive(context.Background(), repacked.OutputPath, verifyDir, true, nil)
	if err != nil {
		t.Fatalf("re-unpack failed: %v", err)
	}
	gotModBoot, err := os.ReadFile(filepath.Join(verified.ImagesDir, "boot.img"))
	if err != nil || !bytes.Equal(gotModBoot, modBoot) {
		t.Fatalf("repacked boot.img mismatch")
	}
	gotVB, err := os.ReadFile(filepath.Join(verified.ImagesDir, "vbmeta.img"))
	if err != nil || !bytes.Equal(gotVB, origVBMeta) {
		t.Fatalf("repacked vbmeta.img mismatch")
	}

	// Original source archive strictly untouched.
	afterSrc, err := os.ReadFile(srcArchive)
	if err != nil || !bytes.Equal(afterSrc, origArchiveBytes) {
		t.Fatalf("original tar.md5 was mutated")
	}

	// 5. Tampered tar.md5 rejected by UnpackArchive with OF-1004.
	tampered := filepath.Join(root, "tampered.tar.md5")
	bad := append([]byte(nil), origArchiveBytes...)
	bad[10] ^= 0x01
	if err := os.WriteFile(tampered, bad, 0644); err != nil {
		t.Fatal(err)
	}
	if _, err := UnpackArchive(context.Background(), tampered, filepath.Join(root, "badout"), true, nil); err == nil || apperr.ToPublic(err).Code != apperr.CodeCorruptedInput {
		t.Fatalf("expected OF-1004 on tampered tar.md5, got %v", err)
	}
}
