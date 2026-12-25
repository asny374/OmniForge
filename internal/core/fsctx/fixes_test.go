package fsctx

import (
	"archive/tar"
	"bytes"
	"encoding/base64"
	"encoding/binary"
	"io"
	"os"
	"path/filepath"
	"testing"
)

func TestParseFileContextsTypeTokensAndConsecutiveSpaces(t *testing.T) {
	raw := `
# Standard SELinux file_contexts with optional file-type tokens and consecutive spaces
/ -d u:object_r:rootfs:s0
/system/bin/sh -- u:object_r:shell_exec:s0
/dev/null -c u:object_r:null_device:s0
/dev/block/sda -b u:object_r:block_device:s0
/etc/link -l u:object_r:vendor_link:s0
/dev/sock -s u:object_r:socket_device:s0
/dev/pipe -p u:object_r:fifo_file:s0
/etc/my  spaced  file -- u:object_r:spaced_type_file:s0
/etc/two  spaces u:object_r:spaced_plain_file:s0
`
	lits, _ := ParseFileContexts(raw, "")
	cases := map[string]string{
		"":                    "u:object_r:rootfs:s0",
		"system/bin/sh":       "u:object_r:shell_exec:s0",
		"dev/null":            "u:object_r:null_device:s0",
		"dev/block/sda":       "u:object_r:block_device:s0",
		"etc/link":            "u:object_r:vendor_link:s0",
		"dev/sock":            "u:object_r:socket_device:s0",
		"dev/pipe":            "u:object_r:fifo_file:s0",
		"etc/my  spaced  file": "u:object_r:spaced_type_file:s0",
		"etc/two  spaces":     "u:object_r:spaced_plain_file:s0",
	}
	for rel, want := range cases {
		if got := lits[rel]; got != want {
			t.Fatalf("ParseFileContexts[%q]: got %q, want %q", rel, got, want)
		}
	}
}

func TestWritePAXTarPreservesRawSecurityXattrs(t *testing.T) {
	workDir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(workDir, "bin"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(workDir, "bin", "capv3"), []byte("bin1"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(workDir, "bin", "capv2fallback"), []byte("bin2"), 0o755); err != nil {
		t.Fatal(err)
	}

	// Build a 24-byte VFS_CAP_REVISION_3 xattr with inheritable bits and non-zero rootid.
	var capV3 [24]byte
	binary.LittleEndian.PutUint32(capV3[0:4], 0x03000001)
	binary.LittleEndian.PutUint32(capV3[4:8], 0x000000c0)  // permitted lo
	binary.LittleEndian.PutUint32(capV3[8:12], 0x00000010) // inheritable lo
	binary.LittleEndian.PutUint32(capV3[20:24], 1000)      // rootid

	bundle := &ContextBundle{
		Meta: Metadata{PartitionName: "vendor", FixedTimestamp: 1700000000},
		FsConfig: map[string]FsConfigEntry{
			"":                  {RelPath: "", UID: 0, GID: 0, Mode: 0o755},
			"bin":               {RelPath: "bin", UID: 0, GID: 2000, Mode: 0o755},
			"bin/capv3":         {RelPath: "bin/capv3", UID: 0, GID: 2000, Mode: 0o755, Capabilities: 0xc0},
			"bin/capv2fallback": {RelPath: "bin/capv2fallback", UID: 0, GID: 2000, Mode: 0o755, Capabilities: 0xc0},
		},
		FileContexts: map[string]string{
			"bin/capv3":         "u:object_r:vendor_exec:s0",
			"bin/capv2fallback": "u:object_r:vendor_exec:s0",
		},
		SecurityXattrs: map[string]map[string]string{
			"bin/capv3": {
				"security.capability": base64.StdEncoding.EncodeToString(capV3[:]),
				"security.selinux":    base64.StdEncoding.EncodeToString([]byte("u:object_r:vendor_exec:s0\x00")),
			},
		},
	}

	var buf bytes.Buffer
	if err := bundle.WritePAXTar(workDir, &buf); err != nil {
		t.Fatalf("WritePAXTar failed: %v", err)
	}
	tr := tar.NewReader(&buf)
	sawV3, sawV2 := false, false
	for {
		hdr, err := tr.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			t.Fatal(err)
		}
		switch hdr.Name {
		case "bin/capv3":
			sawV3 = true
			got := []byte(hdr.PAXRecords["SCHILY.xattr.security.capability"])
			if !bytes.Equal(got, capV3[:]) {
				t.Fatalf("expected raw 24-byte V3 capability preserved, got len=%d (%x)", len(got), got)
			}
		case "bin/capv2fallback":
			sawV2 = true
			got := []byte(hdr.PAXRecords["SCHILY.xattr.security.capability"])
			if !bytes.Equal(got, EncodeVfsCapV2(0xc0)) {
				t.Fatalf("expected V2 fallback capability, got len=%d (%x)", len(got), got)
			}
		}
	}
	if !sawV3 || !sawV2 {
		t.Fatalf("missing tar entries: sawV3=%v sawV2=%v", sawV3, sawV2)
	}
}
