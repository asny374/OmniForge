package payload

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"omniforge/internal/core/apperr"
)

type countingResponseWriter struct {
	http.ResponseWriter
	written *atomic.Int64
}

func (w *countingResponseWriter) Write(p []byte) (int, error) {
	n, err := w.ResponseWriter.Write(p)
	w.written.Add(int64(n))
	return n, err
}

func TestRemotePayloadRangeInspectAndSinglePartitionExtract(t *testing.T) {
	tmp := t.TempDir()

	// Create one small partition ("boot", 16 KiB) and one large dummy partition ("system", 4 MiB).
	bootData := make([]byte, 16<<10)
	for i := range bootData {
		bootData[i] = byte((i*17 + 3) & 0xFF)
	}
	systemData := make([]byte, 4<<20)
	for i := range systemData {
		systemData[i] = byte((i*31 + 11) & 0xFF)
	}

	bootPath := filepath.Join(tmp, "boot.img")
	systemPath := filepath.Join(tmp, "system.img")
	if err := os.WriteFile(bootPath, bootData, 0o644); err != nil {
		t.Fatalf("write boot.img: %v", err)
	}
	if err := os.WriteFile(systemPath, systemData, 0o644); err != nil {
		t.Fatalf("write system.img: %v", err)
	}

	payloadDir := filepath.Join(tmp, "built_payload")
	buildRes, err := BuildStructuralPayload(context.Background(), []string{bootPath, systemPath}, payloadDir, 4096, nil)
	if err != nil {
		t.Fatalf("BuildStructuralPayload: %v", err)
	}
	payloadBytes, err := os.ReadFile(buildRes.OutputPath)
	if err != nil {
		t.Fatalf("read built payload.bin: %v", err)
	}

	// Wrap payload.bin in a STORE-mode OTA ZIP alongside metadata.
	var zipBuf bytes.Buffer
	zw := zip.NewWriter(&zipBuf)
	metaW, err := zw.Create("META-INF/com/android/metadata")
	if err != nil {
		t.Fatalf("create zip metadata: %v", err)
	}
	_, _ = metaW.Write([]byte("ota-type=AB\n"))

	hdr := &zip.FileHeader{
		Name:   "payload.bin",
		Method: zip.Store,
	}
	pw, err := zw.CreateHeader(hdr)
	if err != nil {
		t.Fatalf("create payload.bin zip header: %v", err)
	}
	if _, err := pw.Write(payloadBytes); err != nil {
		t.Fatalf("write payload.bin into zip: %v", err)
	}
	if err := zw.Close(); err != nil {
		t.Fatalf("close zip: %v", err)
	}
	zipBytes := zipBuf.Bytes()

	var serverBytesSent atomic.Int64
	modTime := time.Now()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		cw := &countingResponseWriter{ResponseWriter: w, written: &serverBytesSent}
		switch r.URL.Path {
		case "/ota.zip":
			http.ServeContent(cw, r, "ota.zip", modTime, bytes.NewReader(zipBytes))
		case "/payload.bin":
			http.ServeContent(cw, r, "payload.bin", modTime, bytes.NewReader(payloadBytes))
		case "/no-range.zip":
			// Deliberately ignore Range header and return 200 OK.
			cw.WriteHeader(http.StatusOK)
			_, _ = cw.Write(zipBytes[:1024])
		default:
			http.NotFound(cw, r)
		}
	}))
	defer srv.Close()

	// 1. Inspect remote OTA ZIP.
	insp, err := InspectRemotePayload(context.Background(), srv.URL+"/ota.zip")
	if err != nil {
		t.Fatalf("InspectRemotePayload(ota.zip): %v", err)
	}
	if insp.ContainerKind != "remote_ota_zip" || len(insp.Partitions) != 2 {
		t.Fatalf("unexpected remote inspection: %+v", insp)
	}
	if serverBytesSent.Load() >= 512<<10 {
		t.Fatalf("expected tiny inspect transfer, sent %d bytes out of %d", serverBytesSent.Load(), len(zipBytes))
	}

	// 2. Extract ONLY "boot" partition from remote 4+ MiB OTA ZIP.
	serverBytesSent.Store(0)
	outDir := filepath.Join(tmp, "remote_out")
	extRes, err := ExtractRemotePayload(context.Background(), RemoteExtractRequest{
		URL:        srv.URL + "/ota.zip",
		Partitions: []string{"boot"},
		OutputDir:  outDir,
	}, nil)
	if err != nil {
		t.Fatalf("ExtractRemotePayload(boot): %v", err)
	}
	if len(extRes.Partitions) != 1 || extRes.Partitions[0].Name != "boot" || !extRes.Partitions[0].Verified {
		t.Fatalf("unexpected extract result: %+v", extRes)
	}
	wantBootSum := sha256.Sum256(bootData)
	if extRes.Partitions[0].ActualSHA256 != hex.EncodeToString(wantBootSum[:]) {
		t.Fatalf("boot SHA256 mismatch: got=%s want=%x", extRes.Partitions[0].ActualSHA256, wantBootSum)
	}
	gotBootBytes, err := os.ReadFile(extRes.Partitions[0].OutputPath)
	if err != nil || !bytes.Equal(gotBootBytes, bootData) {
		t.Fatalf("extracted boot.img bytes mismatch (err=%v)", err)
	}

	// Prove we transferred far less than the full 4+ MiB archive!
	sentBytes := serverBytesSent.Load()
	if sentBytes >= int64(len(zipBytes))/4 {
		t.Fatalf("HTTP Range extraction transferred too much data: sent=%d archive=%d", sentBytes, len(zipBytes))
	}
	if extRes.HTTPBytesTransferred <= 0 || extRes.HTTPBytesTransferred >= int64(len(zipBytes))/4 {
		t.Fatalf("unexpected HTTPBytesTransferred=%d (archive=%d)", extRes.HTTPBytesTransferred, len(zipBytes))
	}

	// 3. Direct raw payload.bin URL inspection.
	rawInsp, err := InspectRemotePayload(context.Background(), srv.URL+"/payload.bin")
	if err != nil {
		t.Fatalf("InspectRemotePayload(payload.bin): %v", err)
	}
	if rawInsp.ContainerKind != "remote_payload_bin" || len(rawInsp.Partitions) != 2 {
		t.Fatalf("unexpected raw remote inspection: %+v", rawInsp)
	}

	// 4. Reject server that ignores Range header (returns 200 OK).
	_, err = InspectRemotePayload(context.Background(), srv.URL+"/no-range.zip")
	var ae *apperr.Error
	if !errors.As(err, &ae) || ae.Code != apperr.CodeUnsupportedFormat {
		t.Fatalf("expected OF-1003 CodeUnsupportedFormat for non-Range server, got: %v", err)
	}

	// 5. Reject forbidden URL schemes.
	for _, bad := range []string{"file:///C:/ota.zip", "ftp://example.com/ota.zip", "not-a-url"} {
		_, err = InspectRemotePayload(context.Background(), bad)
		if !errors.As(err, &ae) || ae.Code != apperr.CodeInvalidPath {
			t.Fatalf("expected OF-1001 CodeInvalidPath for %q, got: %v", bad, err)
		}
	}
}
