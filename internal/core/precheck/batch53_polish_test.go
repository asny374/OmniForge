package precheck

import (
	"context"
	"encoding/base64"
	"encoding/binary"
	"testing"
)

func TestBatch53P3SpecialNodesAndVfsCapV1(t *testing.T) {
	work, ctxDir, bundle := setupFixture(t)

	// 1. Valid 12-byte Linux VFS_CAP_REVISION_1 capability xattr on etc/载体 配置.prop.
	const rel = "etc/载体 配置.prop"
	var capV1 [12]byte
	binary.LittleEndian.PutUint32(capV1[0:4], 0x01000001) // VFS_CAP_REVISION_1 | EFFECTIVE
	binary.LittleEndian.PutUint32(capV1[4:8], 0x000000c0) // permitted
	entry := bundle.FsConfig[rel]
	entry.Capabilities = 0xc0
	bundle.FsConfig[rel] = entry
	bundle.SecurityXattrs = map[string]map[string]string{
		rel: {"security.capability": base64.StdEncoding.EncodeToString(capV1[:])},
	}
	if err := bundle.Save(ctxDir); err != nil {
		t.Fatal(err)
	}

	okRep, err := InspectPartition(context.Background(), PartitionRequest{
		WorkTreeDir: work, ContextDir: ctxDir, EnableP2: true, EnableP3: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	if !okRep.Passed {
		t.Fatalf("expected valid 12-byte VFS_CAP_REVISION_1 to pass P3, got %+v", okRep)
	}

	// 2. Ext4SpecialNodes recorded in metadata must trigger blocking P3 finding.
	bundle.Meta.Ext4SpecialNodes = []string{rel}
	if err := bundle.Save(ctxDir); err != nil {
		t.Fatal(err)
	}
	spRep, err := InspectPartition(context.Background(), PartitionRequest{
		WorkTreeDir: work, ContextDir: ctxDir, EnableP2: true, EnableP3: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	if spRep.Passed || spRep.BlockingCount != 1 || spRep.Rules[1].Findings[0].Code != CodeUnsupportedNode {
		t.Fatalf("expected P3 blocking CodeUnsupportedNode for Ext4SpecialNodes, got %+v", spRep)
	}
}
