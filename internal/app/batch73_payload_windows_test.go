//go:build windows

package app

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"omniforge/internal/core/taskqueue"
)

func TestBatch73PayloadStructureInspectExtractAndFactoryReset(t *testing.T) {
	root := t.TempDir()
	dataRoot := filepath.Join(root, "程序 数据")
	outRoot := filepath.Join(root, "Payload 输出 目录")
	srcDir := filepath.Join(root, "原始 分区")
	_ = os.MkdirAll(srcDir, 0o755)

	svc, err := NewService(dataRoot)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { svc.Shutdown(context.Background()) })

	bootData := bytes.Repeat([]byte("PHASE3_PAYLOAD_BOOT_IMG_"), 2048)
	bootPath := filepath.Join(srcDir, "boot.img")
	if err := os.WriteFile(bootPath, bootData, 0o644); err != nil {
		t.Fatal(err)
	}
	wantSHA := sha256.Sum256(bootData)

	// 1. Generate structural payload.bin via Service
	genTask := waitImageTestTask(t, svc, svc.GeneratePayloadStructure([]string{bootPath}, outRoot))
	if genTask.Status != taskqueue.StatusSucceeded {
		t.Fatalf("GeneratePayloadStructure failed: %+v", genTask.PublicError)
	}
	genExp := genTask.ResultData.(PayloadStructureExport)
	if genExp.Result.SignedByVendorKey || !strings.Contains(genExp.Result.SigningLimitation, "release-key") {
		t.Fatalf("missing explicit signing limitation notice: %+v", genExp.Result)
	}

	// 2. Inspect generated payload.bin via Service
	insp := svc.InspectPayload(genExp.Result.OutputPath)
	if !insp.OK || len(insp.Data.Partitions) != 1 || insp.Data.Partitions[0].Name != "boot" {
		t.Fatalf("InspectPayload failed: %+v", insp)
	}

	// 3. Extract partition via Service & verify SHA-256 matches original boot.img
	extTask := waitImageTestTask(t, svc, svc.ExtractPayloadPartitions(genExp.Result.OutputPath, []string{"boot"}, outRoot, ""))
	if extTask.Status != taskqueue.StatusSucceeded {
		t.Fatalf("ExtractPayloadPartitions failed: %+v", extTask.PublicError)
	}
	extExp := extTask.ResultData.(PayloadExtractExport)
	if len(extExp.Report.Partitions) != 1 || extExp.Report.Partitions[0].ActualSHA256 != hex.EncodeToString(wantSHA[:]) {
		t.Fatalf("extracted boot SHA-256 mismatch: %+v", extExp.Report)
	}

	// 4. Verify WorkspaceStorage & FactoryReset cleans Payload提取-*, Payload结构-*, and payload-reports/
	storage := svc.ListWorkspaceStorage()
	if !storage.OK || storage.Data.ItemCount < 2 {
		t.Fatalf("expected Payload dirs tracked in workspace storage: %+v", storage)
	}
	reset := svc.FactoryReset(factoryResetConfirmation)
	if !reset.OK {
		t.Fatalf("FactoryReset failed: %+v", reset.Error)
	}
	if _, err := os.Stat(genExp.OutputDir); !os.IsNotExist(err) {
		t.Fatalf("expected Payload结构-* removed by FactoryReset")
	}
	if _, err := os.Stat(extExp.OutputDir); !os.IsNotExist(err) {
		t.Fatalf("expected Payload提取-* removed by FactoryReset")
	}
	if _, err := os.Stat(filepath.Join(dataRoot, payloadReportsDir)); !os.IsNotExist(err) {
		t.Fatalf("expected payload-reports/ removed by FactoryReset")
	}
}
