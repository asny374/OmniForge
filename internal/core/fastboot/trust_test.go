package fastboot

import (
	"testing"

	"omniforge/internal/core/avb"
)

func TestAVBTrustRequiresSelectedRootAndMatchingChildInItsSlot(t *testing.T) {
	const root = "rom/images/vbmeta_a.img"
	const trustedChild = "rom/images/vbmeta_system_a.img"
	const otherSlot = "rom/images/vbmeta_system_b.img"
	const wrongChild = "rom/images/vbmeta_vendor_a.img"
	const nested = "rom/images/vbmeta_nested_a.img"
	const wrongRoot = "rom/images/vbmeta_b.img"
	location := uint32(7)
	descriptor := func(partition, key string) avb.Descriptor {
		return avb.Descriptor{Kind: "chain", Partition: partition, UsesAB: true, RollbackLocation: &location, PublicKeySHA256: key}
	}
	signed := func(key string, desc ...avb.Descriptor) *avb.Metadata {
		return &avb.Metadata{SignatureStatus: "valid", PublicKeySHA256: key, Descriptors: desc}
	}
	overview := AVBOverview{VBMeta: []VBMetaEntry{
		{Member: root, Metadata: signed("known", descriptor("vbmeta_system", "child"),
			descriptor("vbmeta_vendor", "wrong"), descriptor("vbmeta_nested", "nested"), descriptor("vbmeta_missing", "child"))},
		{Member: trustedChild, Metadata: signed("child")},
		{Member: otherSlot, Metadata: signed("child")},
		{Member: wrongChild, Metadata: signed("child")},
		{Member: nested, Metadata: signed("nested", descriptor("unexpected", "child"))},
		{Member: wrongRoot, Metadata: signed("other-root")},
	}}
	report := AuditTrust(overview, avb.TrustAnchor{SHA256: "known"})
	status := make(map[string]string)
	for _, entry := range report.Entries {
		key := entry.Member
		if key == "" {
			key = entry.Partition
		}
		status[key] = entry.Status
	}
	for member, want := range map[string]string{
		root: "verified", trustedChild: "verified", wrongChild: "mismatch", otherSlot: "unchecked",
		nested: "unchecked", wrongRoot: "mismatch", "vbmeta_missing": "unchecked",
	} {
		if status[member] != want {
			t.Fatalf("%s got %s, want %s: %+v", member, status[member], want, report)
		}
	}
}

func TestAVBTrustDoesNotGuessSlotForUnslottedRoot(t *testing.T) {
	location := uint32(2)
	report := AuditTrust(AVBOverview{VBMeta: []VBMetaEntry{
		{Member: "rom/images/vbmeta.img", Metadata: &avb.Metadata{
			SignatureStatus: "valid", PublicKeySHA256: "anchor",
			Descriptors: []avb.Descriptor{{Kind: "chain", Partition: "vbmeta_system", UsesAB: true,
				RollbackLocation: &location, PublicKeySHA256: "same"}},
		}},
		{Member: "rom/images/vbmeta_system_a.img", Metadata: &avb.Metadata{SignatureStatus: "valid", PublicKeySHA256: "same"}},
	}}, avb.TrustAnchor{SHA256: "anchor"})
	if len(report.Entries) != 3 || report.Entries[0].Status != "verified" ||
		report.Entries[1].Status != "unchecked" || report.Entries[2].Status != "unchecked" {
		t.Fatalf("unconfirmed slot was treated as trusted: %+v", report)
	}
}

func TestUndecodedSlottedMemberStillMakesUnslottedChainAmbiguous(t *testing.T) {
	const root = "rom/images/vbmeta.img"
	const plain = "rom/images/boot.img"
	const slotA = "rom/images/boot_a.img"
	loc := uint32(2)
	overview := buildAVBOverview([]Image{{Member: root}, {Member: plain}, {Member: slotA}}, []VBMetaEntry{
		{Member: root, Metadata: &avb.Metadata{
			SignatureStatus: "valid", PublicKeySHA256: "anchor",
			Descriptors: []avb.Descriptor{{Kind: "chain", Partition: "boot", UsesAB: true, RollbackLocation: &loc, PublicKeySHA256: "child"}},
		}},
		{Member: plain, Metadata: &avb.Metadata{SignatureStatus: "valid", PublicKeySHA256: "child"}},
	})
	trust := AuditTrust(overview, avb.TrustAnchor{SHA256: "anchor"})
	if len(overview.References) != 0 || len(trust.Entries) != 3 || trust.Entries[1].Status != "unchecked" {
		t.Fatalf("slot assignment was guessed: %+v, %+v", overview, trust)
	}
}
