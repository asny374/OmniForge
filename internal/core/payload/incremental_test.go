package payload

import (
	"bytes"
	"context"
	"crypto/sha256"
	"path/filepath"
	"strings"
	"testing"
)

func TestIncrementalPayloadDetectionEvidenceAndUserConfirmedContinuation(t *testing.T) {
	root := t.TempDir()
	ctx := context.Background()

	blockData := bytes.Repeat([]byte("BOOT_FULL_BLOCK_"), 256) // 4096 bytes
	blockHash := sha256.Sum256(blockData)

	// 1. Full OTA payload (minor_version=0, partial_update=false, no old_partition_info, REPLACE only)
	fullManifest := &DeltaArchiveManifest{
		BlockSize:    4096,
		MinorVersion: 0,
		Partitions: []PartitionUpdate{{
			PartitionName:    "boot",
			NewPartitionInfo: &PartitionInfoMeta{Size: uint64(len(blockData)), Hash: blockHash[:]},
			Operations: []InstallOperation{{
				Type:           OpReplace,
				DataOffset:     0,
				DataLength:     uint64(len(blockData)),
				DstExtents:     []Extent{{StartBlock: 0, NumBlocks: 1}},
				DataSHA256Hash: blockHash[:],
			}},
		}},
	}
	fullPath := filepath.Join(root, "full_payload.bin")
	buildCustomPayload(t, fullManifest, blockData, fullPath)

	fullInsp, err := Inspect(ctx, fullPath)
	if err != nil {
		t.Fatalf("Inspect(full) failed: %v", err)
	}
	if fullInsp.IsIncremental || len(fullInsp.IncrementalReasons) != 0 || fullInsp.IncrementalNotice != "" {
		t.Fatalf("full payload must NOT trigger incremental warning: %+v", fullInsp)
	}

	// 2. Delta OTA payload (minor_version=7 + partial_update=true + old_partition_info + SOURCE_COPY op on system + full REPLACE on boot)
	oldHash := sha256.Sum256([]byte("OLD_SYSTEM"))
	deltaManifest := &DeltaArchiveManifest{
		BlockSize:     4096,
		MinorVersion:  7,
		PartialUpdate: true,
		Partitions: []PartitionUpdate{
			{
				PartitionName:    "boot",
				NewPartitionInfo: &PartitionInfoMeta{Size: uint64(len(blockData)), Hash: blockHash[:]},
				Operations: []InstallOperation{{
					Type:           OpReplace,
					DataOffset:     0,
					DataLength:     uint64(len(blockData)),
					DstExtents:     []Extent{{StartBlock: 0, NumBlocks: 1}},
					DataSHA256Hash: blockHash[:],
				}},
			},
			{
				PartitionName:    "system",
				OldPartitionInfo: &PartitionInfoMeta{Size: 4096, Hash: oldHash[:]},
				NewPartitionInfo: &PartitionInfoMeta{Size: 4096, Hash: blockHash[:]},
				Operations: []InstallOperation{{
					Type:       OpSourceCopy,
					DstExtents: []Extent{{StartBlock: 0, NumBlocks: 1}},
				}},
			},
		},
	}
	deltaPath := filepath.Join(root, "delta_payload.bin")
	buildCustomPayload(t, deltaManifest, blockData, deltaPath)

	deltaInsp, err := Inspect(ctx, deltaPath)
	if err != nil {
		t.Fatalf("Inspect(delta) failed: %v", err)
	}
	if !deltaInsp.IsIncremental || !deltaInsp.PartialUpdate || deltaInsp.MinorVersion != 7 {
		t.Fatalf("delta payload not detected properly: %+v", deltaInsp)
	}
	joinedReasons := strings.Join(deltaInsp.IncrementalReasons, "\n")
	for _, want := range []string{"minor_version = 7", "partial_update = true", "old_partition_info", "SOURCE_COPY"} {
		if !strings.Contains(joinedReasons, want) {
			t.Fatalf("missing manifest evidence %q in reasons:\n%s", want, joinedReasons)
		}
	}
	if !strings.Contains(deltaInsp.IncrementalNotice, "增量") || !strings.Contains(deltaInsp.IncrementalNotice, "全量包") {
		t.Fatalf("incremental notice missing guidance: %q", deltaInsp.IncrementalNotice)
	}

	// 3. When user chooses to continue (AllowIncremental=true), full-block boot extracts & verifies,
	// and delta-op system completes with explicit warning instead of hard-blocking.
	rep, err := ExtractPartitions(ctx, deltaPath, nil, filepath.Join(root, "out-delta-continue"), ExtractOptions{
		AllowIncremental: true,
	}, nil)
	if err != nil {
		t.Fatalf("ExtractPartitions(AllowIncremental=true) failed: %v", err)
	}
	if len(rep.Partitions) != 2 || len(rep.Warnings) == 0 {
		t.Fatalf("unexpected delta continue report: %+v", rep)
	}
	var bootRes, sysRes ExtractedPartition
	for _, p := range rep.Partitions {
		if p.Name == "boot" {
			bootRes = p
		} else if p.Name == "system" {
			sysRes = p
		}
	}
	if !bootRes.Verified || bootRes.DeltaOpsSkipped != 0 {
		t.Fatalf("expected full-block boot in delta payload to verify cleanly: %+v", bootRes)
	}
	if sysRes.Verified || sysRes.DeltaOpsSkipped != 1 || len(sysRes.Warnings) == 0 {
		t.Fatalf("expected delta-op system partition to finish with skipped-op warning: %+v", sysRes)
	}

	// 4. Delta detection also triggers when minor_version == 0 but old_partition_info or delta op is present.
	subtleDelta := &DeltaArchiveManifest{
		BlockSize:    4096,
		MinorVersion: 0,
		Partitions: []PartitionUpdate{{
			PartitionName:    "vendor",
			OldPartitionInfo: &PartitionInfoMeta{Size: 4096, Hash: oldHash[:]},
			NewPartitionInfo: &PartitionInfoMeta{Size: 4096, Hash: blockHash[:]},
			Operations: []InstallOperation{{
				Type:       OpBrotliBSD,
				DstExtents: []Extent{{StartBlock: 0, NumBlocks: 1}},
			}},
		}},
	}
	subtlePath := filepath.Join(root, "subtle_delta.bin")
	buildCustomPayload(t, subtleDelta, blockData, subtlePath)
	subtleInsp, err := Inspect(ctx, subtlePath)
	if err != nil {
		t.Fatalf("Inspect(subtleDelta) failed: %v", err)
	}
	if !subtleInsp.IsIncremental || subtleInsp.OldPartitionCount != 1 || subtleInsp.DeltaOpCount != 1 {
		t.Fatalf("subtle delta with minor_version=0 should still be detected via old_partition_info/ops: %+v", subtleInsp)
	}
}
