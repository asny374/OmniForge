package avb

import "testing"

func TestChainTargetRejectsAmbiguousPolicies(t *testing.T) {
	chain := func(name string, location uint32) Descriptor {
		return Descriptor{Kind: "chain", Partition: name, RollbackLocation: &location, PublicKeySHA256: "fixture"}
	}
	valid := chain("vbmeta_system", 2)
	if got, err := chainTarget(Metadata{Descriptors: []Descriptor{chain("vendor", 1), valid}}, valid.Partition); err != nil || *got.RollbackLocation != 2 {
		t.Fatal(got, err)
	}
	for name, meta := range map[string]Metadata{
		"missing":            {},
		"parent collision":   {RollbackLocation: 2, Descriptors: []Descriptor{valid}},
		"zero":               {Descriptors: []Descriptor{chain(valid.Partition, 0)}},
		"duplicate location": {Descriptors: []Descriptor{valid, chain("vendor", 2)}},
		"duplicate target":   {Descriptors: []Descriptor{valid, chain(valid.Partition, 3)}},
		"mixed":              {Descriptors: []Descriptor{valid, {Partition: valid.Partition, Kind: "hash"}}},
	} {
		t.Run(name, func(t *testing.T) {
			if _, err := chainTarget(meta, valid.Partition); err == nil {
				t.Fatal("accepted invalid chain")
			}
		})
	}
}
