package sdat

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"omniforge/internal/core/apperr"
)

func TestV2015_14_3_SdatRejectsOutputSizeAndZeroFillBomb(t *testing.T) {
	origOutCap := maxSdatOutputBytes
	origWriteCap := maxSdatTotalWriteBytes
	maxSdatOutputBytes = 64 * 1024
	maxSdatTotalWriteBytes = 32 * 1024
	t.Cleanup(func() {
		maxSdatOutputBytes = origOutCap
		maxSdatTotalWriteBytes = origWriteCap
	})

	tmp := t.TempDir()
	datPath := filepath.Join(tmp, "system.new.dat")
	if err := os.WriteFile(datPath, make([]byte, 4096), 0o644); err != nil {
		t.Fatal(err)
	}

	// Case 1: transfer.list declares 1000 blocks (4 MiB > 64 KiB cap).
	tlBig := filepath.Join(tmp, "big.transfer.list")
	if err := os.WriteFile(tlBig, []byte("4\n1000\n0\n0\nnew 2,0,1\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	outImg1 := filepath.Join(tmp, "out1.img")
	if _, err := ConvertSdatToImg(context.Background(), SdatToImgRequest{
		TransferListPath: tlBig,
		DataPath:         datPath,
		OutputPath:       outImg1,
	}, nil); err == nil {
		t.Fatalf("expected ConvertSdatToImg to reject output size > maxSdatOutputBytes")
	} else if apperr.ToPublic(err).Code != apperr.CodeCorruptedInput {
		t.Fatalf("expected CodeCorruptedInput, got %v", err)
	}

	// Case 2: Small output (16 KiB) with repeated zero commands exceeding cumulative write cap (32 KiB).
	tlZeroBomb := filepath.Join(tmp, "zerobomb.transfer.list")
	content := "4\n4\n0\n0\nnew 2,0,1\nzero 2,0,4\nzero 2,0,4\nzero 2,0,4\n"
	if err := os.WriteFile(tlZeroBomb, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
	outImg2 := filepath.Join(tmp, "out2.img")
	if _, err := ConvertSdatToImg(context.Background(), SdatToImgRequest{
		TransferListPath: tlZeroBomb,
		DataPath:         datPath,
		OutputPath:       outImg2,
	}, nil); err == nil {
		t.Fatalf("expected ConvertSdatToImg to reject cumulative zero-fill loop exceeding write budget")
	} else if apperr.ToPublic(err).Code != apperr.CodeCorruptedInput {
		t.Fatalf("expected CodeCorruptedInput, got %v", err)
	}
}
