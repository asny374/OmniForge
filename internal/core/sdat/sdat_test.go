package sdat

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"omniforge/internal/core/apperr"
)

func TestImgToSdatAndSdatToImgRoundtrip(t *testing.T) {
	tmp := t.TempDir()

	// Build a 16-block (64 KiB) raw image with non-zero islands separated by zero gaps.
	const totalBlocks = 16
	raw := make([]byte, totalBlocks*BlockSize)
	for i := 0; i < int(BlockSize); i++ {
		raw[i] = byte((i*7 + 13) & 0xFF)                // block 0: non-zero
		raw[2*int(BlockSize)+i] = byte((i*3 + 5) & 0xFF) // block 2: non-zero
		raw[3*int(BlockSize)+i] = byte((i*11 + 1) & 0xFF)
		raw[10*int(BlockSize)+i] = 0xAB // block 10: non-zero
		raw[15*int(BlockSize)+i] = 0x5A // block 15: non-zero
	}
	wantSum := sha256.Sum256(raw)
	wantHex := hex.EncodeToString(wantSum[:])

	srcImg := filepath.Join(tmp, "system.img")
	if err := os.WriteFile(srcImg, raw, 0o644); err != nil {
		t.Fatalf("write src img: %v", err)
	}

	sdatDir := filepath.Join(tmp, "sdat_out")
	i2sRes, err := ConvertImgToSdat(context.Background(), ImgToSdatRequest{
		InputImagePath: srcImg,
		OutputDir:      sdatDir,
		Partition:      "system",
	}, nil)
	if err != nil {
		t.Fatalf("ConvertImgToSdat failed: %v", err)
	}
	if i2sRes.TotalBlocks != totalBlocks {
		t.Fatalf("TotalBlocks=%d want=%d", i2sRes.TotalBlocks, totalBlocks)
	}
	if i2sRes.NonZeroBlocks != 5 {
		t.Fatalf("NonZeroBlocks=%d want=5", i2sRes.NonZeroBlocks)
	}

	info, err := InspectTransferList(i2sRes.TransferListPath)
	if err != nil {
		t.Fatalf("InspectTransferList failed: %v", err)
	}
	if info.Version != 4 || info.TotalBlocks != totalBlocks || info.NewBlockCount != 5 || info.EraseBlockCount != totalBlocks {
		t.Fatalf("unexpected TransferListInfo: %+v", info)
	}
	if info.DataPath != i2sRes.NewDatPath || info.IsBrotli {
		t.Fatalf("unexpected companion data detection: dataPath=%q isBrotli=%v", info.DataPath, info.IsBrotli)
	}

	restoredPath := filepath.Join(tmp, "restored_system.img")
	s2iRes, err := ConvertSdatToImg(context.Background(), SdatToImgRequest{
		TransferListPath: i2sRes.TransferListPath,
		OutputPath:       restoredPath,
	}, nil)
	if err != nil {
		t.Fatalf("ConvertSdatToImg failed: %v", err)
	}
	if s2iRes.SHA256 != wantHex {
		t.Fatalf("roundtrip SHA256 mismatch: got=%s want=%s", s2iRes.SHA256, wantHex)
	}
	if s2iRes.OutputBytes != uint64(len(raw)) || s2iRes.BlocksWritten != 5 || s2iRes.UsedBrotli {
		t.Fatalf("unexpected SdatToImgResult: %+v", s2iRes)
	}
	gotBytes, err := os.ReadFile(restoredPath)
	if err != nil {
		t.Fatalf("read restored img: %v", err)
	}
	if !bytes.Equal(gotBytes, raw) {
		t.Fatalf("restored image bytes differ from original")
	}
}

func TestZipEmbeddedSdatToImg(t *testing.T) {
	tmp := t.TempDir()

	// Create two small images and convert them to sdat.
	makeImg := func(seed byte, blocks int) []byte {
		b := make([]byte, blocks*int(BlockSize))
		for i := 0; i < int(BlockSize); i++ {
			b[int(BlockSize)+i] = seed ^ byte(i)
		}
		return b
	}
	sysRaw := makeImg(0x33, 4)
	venRaw := makeImg(0x77, 3)

	sysSrc := filepath.Join(tmp, "system.img")
	venSrc := filepath.Join(tmp, "vendor.img")
	_ = os.WriteFile(sysSrc, sysRaw, 0o644)
	_ = os.WriteFile(venSrc, venRaw, 0o644)

	sdatDir := filepath.Join(tmp, "sdat")
	sysSdat, err := ConvertImgToSdat(context.Background(), ImgToSdatRequest{InputImagePath: sysSrc, OutputDir: sdatDir, Partition: "system"}, nil)
	if err != nil {
		t.Fatalf("img2sdat system: %v", err)
	}
	venSdat, err := ConvertImgToSdat(context.Background(), ImgToSdatRequest{InputImagePath: venSrc, OutputDir: sdatDir, Partition: "vendor"}, nil)
	if err != nil {
		t.Fatalf("img2sdat vendor: %v", err)
	}

	zipPath := filepath.Join(tmp, "recovery-ota.zip")
	zf, err := os.Create(zipPath)
	if err != nil {
		t.Fatalf("create zip: %v", err)
	}
	zw := zip.NewWriter(zf)
	addFile := func(name, src string) {
		data, err := os.ReadFile(src)
		if err != nil {
			t.Fatalf("read %s: %v", src, err)
		}
		w, err := zw.Create(name)
		if err != nil {
			t.Fatalf("zip create %s: %v", name, err)
		}
		if _, err := w.Write(data); err != nil {
			t.Fatalf("zip write %s: %v", name, err)
		}
	}
	addFile("system.transfer.list", sysSdat.TransferListPath)
	addFile("system.new.dat", sysSdat.NewDatPath)
	addFile("vendor.transfer.list", venSdat.TransferListPath)
	addFile("vendor.new.dat", venSdat.NewDatPath)
	if err := zw.Close(); err != nil {
		t.Fatalf("close zip writer: %v", err)
	}
	_ = zf.Close()

	parts, err := InspectZipSdatPartitions(zipPath)
	if err != nil {
		t.Fatalf("InspectZipSdatPartitions failed: %v", err)
	}
	if len(parts) != 2 || parts[0] != "system" || parts[1] != "vendor" {
		t.Fatalf("unexpected zip partitions: %v", parts)
	}

	outSys := filepath.Join(tmp, "out_system.img")
	res, err := ConvertSdatToImg(context.Background(), SdatToImgRequest{
		ZipPath:    zipPath,
		Partition:  "system",
		OutputPath: outSys,
	}, nil)
	if err != nil {
		t.Fatalf("ConvertSdatToImg from zip failed: %v", err)
	}
	wantSum := sha256.Sum256(sysRaw)
	if res.SHA256 != hex.EncodeToString(wantSum[:]) {
		t.Fatalf("zip sdat2img SHA256 mismatch: got=%s want=%x", res.SHA256, wantSum)
	}
}

func TestMalformedAndIncrementalTransferListRejection(t *testing.T) {
	tmp := t.TempDir()

	cases := []struct {
		name    string
		content string
	}{
		{"unsupported_version", "9\n10\n0\n0\nnew 2,0,1\n"},
		{"odd_range_count", "4\n10\n0\n0\nnew 3,0,1,2\n"},
		{"inverted_range", "4\n10\n0\n0\nnew 2,5,3\n"},
		{"unknown_op", "4\n10\n0\n0\nfoobar 2,0,1\n"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			p := filepath.Join(tmp, tc.name+".transfer.list")
			_ = os.WriteFile(p, []byte(tc.content), 0o644)
			if _, err := InspectTransferList(p); err == nil {
				t.Fatalf("expected error for malformed transfer list %s", tc.name)
			}
		})
	}

	// Incremental transfer list should parse during inspect (reporting UnsupportedOps)
	// and be cleanly rejected during ConvertSdatToImg.
	incList := filepath.Join(tmp, "inc.transfer.list")
	incDat := filepath.Join(tmp, "inc.new.dat")
	_ = os.WriteFile(incList, []byte("4\n10\n1\n2\nstash deadbeef 2,0,2\nbsdiff 0 100 abc def 2,0,2 2,0,2\nnew 2,2,3\n"), 0o644)
	_ = os.WriteFile(incDat, make([]byte, BlockSize), 0o644)

	info, err := InspectTransferList(incList)
	if err != nil {
		t.Fatalf("InspectTransferList should parse incremental list: %v", err)
	}
	if len(info.UnsupportedOps) != 2 {
		t.Fatalf("expected 2 unsupported ops, got %v", info.UnsupportedOps)
	}
	_, err = ConvertSdatToImg(context.Background(), SdatToImgRequest{
		TransferListPath: incList,
		DataPath:         incDat,
		OutputPath:       filepath.Join(tmp, "inc.img"),
	}, nil)
	if err == nil {
		t.Fatal("expected ConvertSdatToImg to reject incremental transfer list")
	}

	// Missing brotli binary returns CodeToolNotFound
	brList := filepath.Join(tmp, "br.transfer.list")
	brDat := filepath.Join(tmp, "br.new.dat.br")
	_ = os.WriteFile(brList, []byte("4\n1\n0\n0\nerase 2,0,1\nnew 2,0,1\n"), 0o644)
	_ = os.WriteFile(brDat, []byte("fake-br"), 0o644)
	_, err = ConvertSdatToImg(context.Background(), SdatToImgRequest{
		TransferListPath: brList,
		DataPath:         brDat,
		OutputPath:       filepath.Join(tmp, "br.img"),
		BrotliToolPath:   filepath.Join(tmp, "nonexistent-brotli.exe"),
	}, nil)
	var ae *apperr.Error
	if !errors.As(err, &ae) || ae.Code != apperr.CodeToolNotFound {
		t.Fatalf("expected OF-5001 CodeToolNotFound for missing brotli, got: %v", err)
	}
}
