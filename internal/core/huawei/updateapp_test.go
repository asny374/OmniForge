package huawei

import (
	"bytes"
	"context"
	"encoding/binary"
	"os"
	"path/filepath"
	"testing"

	"omniforge/internal/core/apperr"
)

func TestCRC16X25OfficialVector(t *testing.T) {
	if got := CRC16X25([]byte("123456789")); got != 0x906E {
		t.Fatalf("CRC16X25(\"123456789\") = 0x%04X, want 0x906E", got)
	}
}

type syntheticEntry struct {
	name    string
	hwID    string
	date    string
	timeStr string
	data    []byte
}

func buildSyntheticUpdateApp(t *testing.T, dest string, leadingZeros int, entries []syntheticEntry) {
	t.Helper()
	var buf bytes.Buffer
	if leadingZeros > 0 {
		buf.Write(make([]byte, leadingZeros))
	}
	const blockSize = 4096
	for seq, e := range entries {
		chunkCount := 0
		if len(e.data) > 0 {
			chunkCount = (len(e.data) + blockSize - 1) / blockSize
		}
		hdrLen := uint32(fixedHeaderBytes + chunkCount*2)
		var hdr [fixedHeaderBytes]byte
		binary.LittleEndian.PutUint32(hdr[0:4], UpdateAppMagic)
		binary.LittleEndian.PutUint32(hdr[4:8], hdrLen)
		binary.LittleEndian.PutUint32(hdr[8:12], 1)
		copy(hdr[12:20], e.hwID)
		binary.LittleEndian.PutUint32(hdr[20:24], uint32(seq+1))
		binary.LittleEndian.PutUint32(hdr[24:28], uint32(len(e.data)))
		copy(hdr[28:44], e.date)
		copy(hdr[44:60], e.timeStr)
		copy(hdr[60:92], e.name)
		binary.LittleEndian.PutUint16(hdr[94:96], blockSize)
		buf.Write(hdr[:])

		for c := 0; c < chunkCount; c++ {
			start := c * blockSize
			end := start + blockSize
			if end > len(e.data) {
				end = len(e.data)
			}
			var crcLE [2]byte
			binary.LittleEndian.PutUint16(crcLE[:], CRC16X25(e.data[start:end]))
			buf.Write(crcLE[:])
		}
		buf.Write(e.data)
		if rem := buf.Len() % 4; rem != 0 {
			buf.Write(make([]byte, 4-rem))
		}
	}
	if err := os.MkdirAll(filepath.Dir(dest), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(dest, buf.Bytes(), 0644); err != nil {
		t.Fatal(err)
	}
}

func TestInspectAndExtractUpdateApp(t *testing.T) {
	root := filepath.Join(t.TempDir(), "华为 UPDATE 样本")
	bootPayload := bytes.Repeat([]byte("HUAWEI_BOOT_BLOCK_"), 600) // ~10.8 KiB (>2 CRC chunks)
	custPayload := []byte("CUST_UNALIGNED_12345")                   // non-4-byte aligned size (20? make 21!)
	custPayload = append(custPayload, 'X')
	crc1 := []byte("CRC-BLOCK-ONE")
	crc2 := []byte("CRC-BLOCK-TWO")

	srcPath := filepath.Join(root, "原包 目录", "UPDATE.APP")
	buildSyntheticUpdateApp(t, srcPath, 92, []syntheticEntry{
		{name: "BOOT", hwID: "HW7X", date: "2024.08.15", timeStr: "10:20:30", data: bootPayload},
		{name: "CUST", hwID: "HW7X", date: "2024.08.15", timeStr: "10:20:31", data: custPayload},
		{name: "CRC", hwID: "HW7X", date: "2024.08.15", timeStr: "10:20:32", data: crc1},
		{name: "CRC", hwID: "HW7X", date: "2024.08.15", timeStr: "10:20:33", data: crc2},
	})
	origRaw, err := os.ReadFile(srcPath)
	if err != nil {
		t.Fatal(err)
	}

	// 1. Inspect validates 92-byte offset, all 4 entries, and per-chunk CRC16.
	insp, err := InspectUpdateApp(context.Background(), srcPath)
	if err != nil {
		t.Fatalf("InspectUpdateApp failed: %v", err)
	}
	if insp.FirstMagicAt != 92 || insp.TotalEntries != 4 || insp.CRCFailedCount != 0 {
		t.Fatalf("unexpected inspection: %+v", insp)
	}
	if insp.Entries[0].Name != "BOOT" || !insp.Entries[0].CRCChecked || !insp.Entries[0].CRCMatched {
		t.Fatalf("unexpected BOOT entry: %+v", insp.Entries[0])
	}

	// 2. Full extraction handles duplicate CRC names safely without overwrite.
	outAll := filepath.Join(root, "全量 提取")
	resAll, err := ExtractUpdateApp(context.Background(), srcPath, outAll, nil, true, nil)
	if err != nil {
		t.Fatalf("ExtractUpdateApp full failed: %v", err)
	}
	if len(resAll.Extracted) != 4 {
		t.Fatalf("expected 4 extracted files, got %d", len(resAll.Extracted))
	}
	gotBoot, err := os.ReadFile(filepath.Join(resAll.ImagesDir, "BOOT.img"))
	if err != nil || !bytes.Equal(gotBoot, bootPayload) {
		t.Fatalf("BOOT.img mismatch: err=%v", err)
	}
	gotCRC2, err := os.ReadFile(filepath.Join(resAll.ImagesDir, "CRC_2.img"))
	if err != nil || !bytes.Equal(gotCRC2, crc2) {
		t.Fatalf("duplicate CRC_2.img mismatch: err=%v", err)
	}

	// 3. Selective extraction extracts only requested partitions.
	outSub := filepath.Join(root, "单选 提取")
	resSub, err := ExtractUpdateApp(context.Background(), srcPath, outSub, []string{"cust"}, true, nil)
	if err != nil || len(resSub.Extracted) != 1 || resSub.Extracted[0].Name != "CUST" {
		t.Fatalf("selective extract failed: res=%+v err=%v", resSub, err)
	}

	// Source strictly untouched.
	afterRaw, _ := os.ReadFile(srcPath)
	if !bytes.Equal(afterRaw, origRaw) {
		t.Fatalf("source UPDATE.APP was modified")
	}

	// 4. Corrupting 1 payload byte triggers CRC16 mismatch and blocks extraction with OF-1004.
	badPath := filepath.Join(root, "corrupt_UPDATE.APP")
	corrupt := append([]byte(nil), origRaw...)
	corrupt[insp.Entries[0].DataOffset+100] ^= 0x80
	if err := os.WriteFile(badPath, corrupt, 0644); err != nil {
		t.Fatal(err)
	}
	badInsp, err := InspectUpdateApp(context.Background(), badPath)
	if err != nil || badInsp.CRCFailedCount != 1 {
		t.Fatalf("expected 1 CRC failure on corrupted UPDATE.APP, got %+v err=%v", badInsp, err)
	}
	if _, err := ExtractUpdateApp(context.Background(), badPath, filepath.Join(root, "bad_out"), nil, true, nil); err == nil || apperr.ToPublic(err).Code != apperr.CodeCorruptedInput {
		t.Fatalf("expected OF-1004 on corrupted UPDATE.APP extraction, got %v", err)
	}
}
