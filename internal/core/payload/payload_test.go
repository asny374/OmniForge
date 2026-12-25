package payload

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"hash/crc32"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"omniforge/internal/core/apperr"
)

func buildCustomPayload(t *testing.T, m *DeltaArchiveManifest, blob []byte, outPath string) {
	t.Helper()
	mRaw := MarshalManifest(m)
	var hdr [24]byte
	copy(hdr[0:4], []byte(PayloadMagic))
	binary.BigEndian.PutUint64(hdr[4:12], PayloadVersion2)
	binary.BigEndian.PutUint64(hdr[12:20], uint64(len(mRaw)))
	binary.BigEndian.PutUint32(hdr[20:24], 0)
	full := append(hdr[:], mRaw...)
	full = append(full, blob...)
	if err := os.MkdirAll(filepath.Dir(outPath), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(outPath, full, 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestBuildStructuralPayloadAndOTAZipExtraction(t *testing.T) {
	ctx := context.Background()
	root := t.TempDir()
	imgDir := filepath.Join(root, "原始 分区 镜像")
	_ = os.MkdirAll(imgDir, 0o755)

	bootBytes := bytes.Repeat([]byte("ANDROID_BOOT_PAYLOAD_SAMPLE_0123"), 4096) // 128 KiB
	vbmetaBytes := bytes.Repeat([]byte("AVB0_VBMETA_PART"), 512)               // 8 KiB
	bootPath := filepath.Join(imgDir, "boot.img")
	vbPath := filepath.Join(imgDir, "vbmeta.img")
	_ = os.WriteFile(bootPath, bootBytes, 0o644)
	_ = os.WriteFile(vbPath, vbmetaBytes, 0o644)

	structDir := filepath.Join(root, "结构 生成 目录")
	built, err := BuildStructuralPayload(ctx, []string{bootPath, vbPath}, structDir, 4096, nil)
	if err != nil {
		t.Fatalf("BuildStructuralPayload failed: %v", err)
	}
	if built.SignedByVendorKey || !built.Verified || built.PartitionCount != 2 || !strings.Contains(built.SigningLimitation, "release-key") {
		t.Fatalf("unexpected structural build result: %+v", built)
	}

	// Wrap payload.bin inside a standard STORE-mode OTA ZIP (zero-copy extraction path).
	otaZipPath := filepath.Join(root, "OTA 压缩包", "ota_update.zip")
	_ = os.MkdirAll(filepath.Dir(otaZipPath), 0o755)
	zf, err := os.Create(otaZipPath)
	if err != nil {
		t.Fatal(err)
	}
	zw := zip.NewWriter(zf)
	pw, err := zw.CreateHeader(&zip.FileHeader{Name: "payload.bin", Method: zip.Store})
	if err != nil {
		t.Fatal(err)
	}
	rawPayload, err := os.ReadFile(built.OutputPath)
	if err != nil {
		t.Fatal(err)
	}
	_, _ = pw.Write(rawPayload)
	_ = zw.Close()
	_ = zf.Close()

	insp, err := Inspect(ctx, otaZipPath)
	if err != nil {
		t.Fatalf("Inspect(ota_zip) failed: %v", err)
	}
	if insp.ContainerKind != "ota_zip" || len(insp.Partitions) != 2 || insp.IsIncremental {
		t.Fatalf("unexpected OTA zip inspect: %+v", insp)
	}

	// Selective extraction of only boot.img from OTA ZIP
	extDir := filepath.Join(root, "提取 输出 目录")
	rep, err := ExtractPartitions(ctx, otaZipPath, []string{"boot"}, extDir, ExtractOptions{}, nil)
	if err != nil {
		t.Fatalf("ExtractPartitions failed: %v", err)
	}
	if len(rep.Partitions) != 1 || !rep.Partitions[0].Verified {
		t.Fatalf("unexpected extract report: %+v", rep)
	}
	gotBoot, err := os.ReadFile(rep.Partitions[0].OutputPath)
	if err != nil || !bytes.Equal(gotBoot, bootBytes) {
		t.Fatalf("extracted boot.img bytes mismatch")
	}
}

func TestPayloadZeroTamperAndIncrementalGuard(t *testing.T) {
	ctx := context.Background()
	root := t.TempDir()

	// 1. ZERO + REPLACE combined partition
	block1 := bytes.Repeat([]byte("A"), 4096)
	expected := append(make([]byte, 4096), block1...) // block 0 = ZERO, block 1 = REPLACE
	expHash := sha256.Sum256(expected)
	opHash := sha256.Sum256(block1)

	manifest := &DeltaArchiveManifest{
		BlockSize:    4096,
		MinorVersion: 0,
		Partitions: []PartitionUpdate{
			{
				PartitionName:    "dtbo",
				NewPartitionInfo: &PartitionInfoMeta{Size: uint64(len(expected)), Hash: expHash[:]},
				Operations: []InstallOperation{
					{Type: OpZero, DstExtents: []Extent{{StartBlock: 0, NumBlocks: 1}}},
					{Type: OpReplace, DataOffset: 0, DataLength: uint64(len(block1)), DstExtents: []Extent{{StartBlock: 1, NumBlocks: 1}}, DataSHA256Hash: opHash[:]},
				},
			},
		},
	}
	okPath := filepath.Join(root, "zero_replace.bin")
	buildCustomPayload(t, manifest, block1, okPath)
	rep, err := ExtractPartitions(ctx, okPath, nil, filepath.Join(root, "out-ok"), ExtractOptions{}, nil)
	if err != nil {
		t.Fatalf("ZERO+REPLACE extract failed: %v", err)
	}
	got, _ := os.ReadFile(rep.Partitions[0].OutputPath)
	if !bytes.Equal(got, expected) {
		t.Fatalf("ZERO+REPLACE output mismatch")
	}

	// 2. Tamper one byte in blob -> must fail with OF-1004
	tampered := append([]byte(nil), block1...)
	tampered[10] ^= 0xFF
	badPath := filepath.Join(root, "tampered.bin")
	buildCustomPayload(t, manifest, tampered, badPath)
	if _, err := ExtractPartitions(ctx, badPath, nil, filepath.Join(root, "out-bad"), ExtractOptions{}, nil); err == nil {
		t.Fatalf("expected tampered payload extraction to fail")
	} else if pub := apperr.ToPublic(err); pub.Code != apperr.CodeCorruptedInput {
		t.Fatalf("expected OF-1004 on tampered op, got %+v", pub)
	}

	// 3. Incremental OTA (minor_version = 7) -> must fail with OF-1003
	incManifest := &DeltaArchiveManifest{BlockSize: 4096, MinorVersion: 7, Partitions: manifest.Partitions}
	incPath := filepath.Join(root, "incremental.bin")
	buildCustomPayload(t, incManifest, block1, incPath)
	if _, err := ExtractPartitions(ctx, incPath, nil, filepath.Join(root, "out-inc"), ExtractOptions{}, nil); err == nil {
		t.Fatalf("expected incremental OTA extraction to be rejected")
	} else if pub := apperr.ToPublic(err); pub.Code != apperr.CodeUnsupportedFormat {
		t.Fatalf("expected OF-1003 on incremental OTA, got %+v", pub)
	}
}

func TestPureGoXZDecoderAgainstRealLibLZMAAndBenchmark(t *testing.T) {
	ctx := context.Background()
	root := t.TempDir()

	// Locate bundled golden Python (with C liblzma) to cross-verify our pure-Go XZ/LZMA2 decoder against real liblzma!
	repoRoot, _ := filepath.Abs(filepath.Join("..", "..", ".."))
	pyExe := filepath.Join(repoRoot, ".toolchain", "avb-golden46", "python", "python.exe")
	if _, err := os.Stat(pyExe); err != nil {
		t.Skipf("bundled golden python with liblzma not present at %s", pyExe)
	}

	// Generate a realistic 2 MiB mixed-entropy partition image and compress it with C liblzma (CRC32 & CRC64 & SHA256 checks)
	plainPath := filepath.Join(root, "system_sample.img")
	xzCRC64Path := filepath.Join(root, "system_sample_crc64.xz")
	xzSHA256Path := filepath.Join(root, "system_sample_sha256.xz")

	pyScript := `
import lzma, os, hashlib, sys
plain_path, xz64_path, xz256_path = sys.argv[1], sys.argv[2], sys.argv[3]
# Build 2 MiB image: repetitive ext4-like text + binary pseudo-random blocks + zero gaps
chunks = []
for i in range(512):
    if i % 8 == 0:
        chunks.append(b"\x00" * 4096)
    elif i % 3 == 0:
        chunks.append((f"ro.omniforge.block={i:04d}\n" * 170).encode()[:4096].ljust(4096, b"\x00"))
    else:
        # Deterministic mixed entropy via sha256 expansion
        b = bytearray()
        seed = f"blk-{i}".encode()
        while len(b) < 4096:
            seed = hashlib.sha256(seed).digest()
            b.extend(seed)
        chunks.append(bytes(b[:4096]))
data = b"".join(chunks)
with open(plain_path, "wb") as f:
    f.write(data)
with open(xz64_path, "wb") as f:
    f.write(lzma.compress(data, format=lzma.FORMAT_XZ, check=lzma.CHECK_CRC64, preset=3))
with open(xz256_path, "wb") as f:
    f.write(lzma.compress(data, format=lzma.FORMAT_XZ, check=lzma.CHECK_SHA256, preset=3))
`
	cmd := exec.Command(pyExe, "-c", pyScript, plainPath, xzCRC64Path, xzSHA256Path)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("python liblzma fixture generation failed: %v\n%s", err, string(out))
	}

	plainBytes, err := os.ReadFile(plainPath)
	if err != nil {
		t.Fatal(err)
	}
	plainHash := sha256.Sum256(plainBytes)

	for _, tc := range []struct {
		name string
		path string
	}{
		{"CRC64", xzCRC64Path},
		{"SHA256", xzSHA256Path},
	} {
		xzBytes, err := os.ReadFile(tc.path)
		if err != nil {
			t.Fatal(err)
		}
		xzHash := sha256.Sum256(xzBytes)

		manifest := &DeltaArchiveManifest{
			BlockSize:    4096,
			MinorVersion: 0,
			Partitions: []PartitionUpdate{
				{
					PartitionName:    "vendor_" + strings.ToLower(tc.name),
					NewPartitionInfo: &PartitionInfoMeta{Size: uint64(len(plainBytes)), Hash: plainHash[:]},
					Operations: []InstallOperation{
						{
							Type:           OpReplaceXZ,
							DataOffset:     0,
							DataLength:     uint64(len(xzBytes)),
							DstExtents:     []Extent{{StartBlock: 0, NumBlocks: uint64(len(plainBytes) / 4096)}},
							DataSHA256Hash: xzHash[:],
						},
					},
				},
			},
		}
		payloadPath := filepath.Join(root, "payload_"+tc.name+".bin")
		buildCustomPayload(t, manifest, xzBytes, payloadPath)

		t0 := time.Now()
		rep, err := ExtractPartitions(ctx, payloadPath, nil, filepath.Join(root, "out_"+tc.name), ExtractOptions{}, nil)
		elapsed := time.Since(t0)
		if err != nil {
			t.Fatalf("REPLACE_XZ (%s) extraction failed: %v", tc.name, err)
		}
		gotBytes, err := os.ReadFile(rep.Partitions[0].OutputPath)
		if err != nil {
			t.Fatal(err)
		}
		if !bytes.Equal(gotBytes, plainBytes) {
			t.Fatalf("REPLACE_XZ (%s) decoded bytes mismatch against C liblzma!", tc.name)
		}
		if rep.Partitions[0].ActualSHA256 != hex.EncodeToString(plainHash[:]) {
			t.Fatalf("SHA-256 mismatch")
		}
		mbps := (float64(len(plainBytes)) / (1024 * 1024)) / elapsed.Seconds()
		t.Logf("[Spec 11.7 Benchmark] Pure-Go XZ (%s): %d bytes compressed -> %d bytes raw in %v (%.2f MB/s)", tc.name, len(xzBytes), len(plainBytes), elapsed, mbps)
	}
}

func buildMinimalXZStream(payload []byte) []byte {
	var out bytes.Buffer
	// 12-byte Stream Header (check=CRC32 = 0x01)
	hdr := []byte{0xFD, '7', 'z', 'X', 'Z', 0x00, 0x00, 0x01}
	out.Write(hdr)
	var crcBuf [4]byte
	binary.LittleEndian.PutUint32(crcBuf[:], crc32.ChecksumIEEE(hdr[6:8]))
	out.Write(crcBuf[:])

	// Block Header: size=12 bytes (firstByte=0x02), flags=0x00 (1 filter), filterID=0x21 (LZMA2), propsSize=1, dict=0x00 (4KiB), 3B pad, 4B CRC32
	blockHdr := []byte{0x02, 0x00, 0x21, 0x01, 0x00, 0x00, 0x00, 0x00, 0, 0, 0, 0}
	binary.LittleEndian.PutUint32(blockHdr[8:12], crc32.ChecksumIEEE(blockHdr[0:8]))
	out.Write(blockHdr)

	// LZMA2 uncompressed chunk (control=0x01, size-1 big-endian 2B, raw data, end marker 0x00)
	var lzma2 bytes.Buffer
	if len(payload) > 0 {
		lzma2.WriteByte(0x01)
		lzma2.WriteByte(byte((len(payload) - 1) >> 8))
		lzma2.WriteByte(byte(len(payload) - 1))
		lzma2.Write(payload)
	}
	lzma2.WriteByte(0x00)
	out.Write(lzma2.Bytes())
	for pad := (4 - (lzma2.Len() % 4)) % 4; pad > 0; pad-- {
		out.WriteByte(0x00)
	}
	// Block Check: CRC32 of uncompressed payload
	binary.LittleEndian.PutUint32(crcBuf[:], crc32.ChecksumIEEE(payload))
	out.Write(crcBuf[:])

	// Index: 0x00 + numRecords(1) + unpaddedSize + uncompressedSize + padding + CRC32
	unpadded := uint64(len(blockHdr) + lzma2.Len() + 4)
	var idx bytes.Buffer
	idx.WriteByte(0x00)
	idx.WriteByte(0x01)
	var vbuf [10]byte
	n := binary.PutUvarint(vbuf[:], unpadded)
	idx.Write(vbuf[:n])
	n = binary.PutUvarint(vbuf[:], uint64(len(payload)))
	idx.Write(vbuf[:n])
	for idx.Len()%4 != 0 {
		idx.WriteByte(0x00)
	}
	binary.LittleEndian.PutUint32(crcBuf[:], crc32.ChecksumIEEE(idx.Bytes()))
	idx.Write(crcBuf[:])
	out.Write(idx.Bytes())

	// 12-byte Footer: CRC32(4) + BackwardSize(4) + StreamFlags(2) + 'YZ'(2)
	var footer [12]byte
	binary.LittleEndian.PutUint32(footer[4:8], uint32(idx.Len()/4-1))
	footer[8] = 0x00
	footer[9] = 0x01
	binary.LittleEndian.PutUint32(footer[0:4], crc32.ChecksumIEEE(footer[4:10]))
	footer[10] = 'Y'
	footer[11] = 'Z'
	out.Write(footer[:])
	return out.Bytes()
}

func TestDecodeXZConcatenatedStreamsAndIndexValidation(t *testing.T) {
	partA := []byte("OmniForge-XZ-Stream-A-")
	partB := []byte("OmniForge-XZ-Stream-B")
	sA := buildMinimalXZStream(partA)
	sB := buildMinimalXZStream(partB)

	// Concatenated with 4-byte zero stream padding between streams and after second stream
	var combined bytes.Buffer
	combined.Write(sA)
	combined.Write([]byte{0, 0, 0, 0})
	combined.Write(sB)
	combined.Write([]byte{0, 0, 0, 0})

	var decoded bytes.Buffer
	n, err := DecodeXZStream(&decoded, bytes.NewReader(combined.Bytes()))
	if err != nil {
		t.Fatalf("DecodeXZStream concatenated failed: %v", err)
	}
	want := append(append([]byte{}, partA...), partB...)
	if n != int64(len(want)) || !bytes.Equal(decoded.Bytes(), want) {
		t.Fatalf("decoded mismatch: got %q, want %q", decoded.String(), string(want))
	}

	// Corrupt Index CRC32 (just before 12-byte footer) and verify strict rejection
	bad := append([]byte{}, sA...)
	bad[len(bad)-13] ^= 0xFF
	var badOut bytes.Buffer
	if _, err := DecodeXZStream(&badOut, bytes.NewReader(bad)); err == nil {
		t.Fatalf("expected error on corrupted XZ index CRC32")
	}
}
