package fastboot

import (
	"testing"

	"omniforge/internal/core/avb"
)

func TestAVBReferencesResolveWithinPackageRootAndSlot(t *testing.T) {
	const base = "rom/images/"
	location := uint32(7)
	images := []Image{
		{Member: base + "vbmeta_a.img"}, {Member: base + "vbmeta_system_a.img"},
		{Member: base + "system_a.img"}, {Member: base + "system_b.img"},
		{Member: "other/images/system_a.img"},
	}
	overview := buildAVBOverview(images, []VBMetaEntry{
		{Member: images[0].Member, Metadata: &avb.Metadata{Descriptors: []avb.Descriptor{
			{Kind: "hash", Partition: "system", UsesAB: true},
			{Kind: "chain", Partition: "vbmeta_system", UsesAB: true, RollbackLocation: &location, PublicKeySHA256: "matches"},
		}}},
		{Member: images[1].Member, Metadata: &avb.Metadata{PublicKeySHA256: "matches"}},
	})
	if len(overview.References) != 2 || overview.References[0].Member != images[2].Member ||
		overview.References[1].Member != images[1].Member || overview.References[1].KeyMatches == nil ||
		!*overview.References[1].KeyMatches {
		t.Fatalf("incorrect AVB references: %+v", overview.References)
	}
	if slot, ok := effectiveLocation(overview, overview.VBMeta[1]); !ok || slot != location {
		t.Fatalf("child position was not derived from the chain: %d, %v", slot, ok)
	}
}
