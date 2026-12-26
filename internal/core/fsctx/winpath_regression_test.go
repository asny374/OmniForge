package fsctx

import (
	"fmt"
	"strings"
	"testing"
)

func TestHostPathMapperHighCollisionCountUsesValidNTFSNames(t *testing.T) {
	m := NewHostPathMapper()
	// Pre-populate usedLowerByDir with synthetic collisions matching the same candidate stem+hash
	// so allocateHostSegment exercises i >= 10 (where rune('0'+i) previously produced illegal ':' '<' '>' '?').
	orig := "bad:name"
	first := m.Map(orig)
	if NeedsWindowsEscape(first) {
		t.Fatalf("first mapped segment %q must be NTFS-safe", first)
	}
	// Manually occupy candidate slots 2..14 in a fresh mapper to force i=15.
	m2 := NewHostPathMapper()
	m2.usedLowerByDir[""] = map[string]string{
		strings.ToLower(first): "other_0",
	}
	for i := 2; i <= 14; i++ {
		m2.usedLowerByDir[""][strings.ToLower(fmt.Sprintf("%s_%d", first, i))] = fmt.Sprintf("other_%d", i)
	}
	got := m2.allocateHostSegment("", orig)
	if !strings.HasSuffix(got, "_15") {
		t.Fatalf("expected numeric suffix _15, got %q", got)
	}
	if NeedsWindowsEscape(got) {
		t.Fatalf("allocated host segment %q must not contain illegal NTFS characters", got)
	}
}

func TestContextBundleHostPathNestedUnderEscapedDir(t *testing.T) {
	b := &ContextBundle{
		Meta: Metadata{
			HostPathMap: map[string]string{
				"etc/CON__of_deadbeef": "etc/CON",
			},
		},
	}
	if got := b.HostPath("etc/CON"); got != "etc/CON__of_deadbeef" {
		t.Fatalf("exact HostPath = %q, want etc/CON__of_deadbeef", got)
	}
	if got := b.HostPath("etc/CON/sub/file.conf"); got != "etc/CON__of_deadbeef/sub/file.conf" {
		t.Fatalf("nested HostPath = %q, want etc/CON__of_deadbeef/sub/file.conf", got)
	}
	if got := b.OrigPath("etc/CON__of_deadbeef/sub/file.conf"); got != "etc/CON/sub/file.conf" {
		t.Fatalf("nested OrigPath = %q, want etc/CON/sub/file.conf", got)
	}
}
