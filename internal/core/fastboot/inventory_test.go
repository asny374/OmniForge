package fastboot

import (
	"archive/tar"
	"context"
	"io"
	"testing"
)

func TestInventoryLinkTargets(t *testing.T) {
	members := map[string]MemberDigest{}
	visit := collectMembers(context.Background(), members, func(*tar.Header, io.Reader) error {
		t.Fatal("unexpected link resolution")
		return nil
	})
	for _, tc := range []struct {
		flag byte
		kind string
	}{{tar.TypeSymlink, "symlink"}, {tar.TypeLink, "hardlink"}} {
		name := "目录/" + tc.kind
		hdr := &tar.Header{Name: name, Typeflag: tc.flag, Linkname: "../missing"}
		if err := visit(hdr, nil); err != nil {
			t.Fatal(err)
		}
		if members[name].Kind != tc.kind || members[name].Target != hdr.Linkname {
			t.Fatal(members)
		}
		if err := visit(hdr, nil); err == nil {
			t.Fatal("duplicate accepted")
		}
	}
}
