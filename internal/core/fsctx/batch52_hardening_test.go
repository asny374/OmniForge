package fsctx

import (
	"path/filepath"
	"regexp"
	"testing"
)

func TestBatch52FileContextsEscapeUnescapeRoundTripAndRegexPreservation(t *testing.T) {
	specialPaths := []string{
		"etc/price$100",
		"etc/brace{a,b}",
		"etc/star*q?",
		"etc/caret^pipe|back\\slash",
		"etc/with\ttab and space.prop",
	}
	for _, rel := range specialPaths {
		escaped := EscapeFileContextPath("/" + rel)
		lit, ok := UnescapeFileContextPattern(escaped)
		if !ok || lit != "/"+rel {
			t.Fatalf("round-trip failed for %q -> %q -> (%q, %v)", rel, escaped, lit, ok)
		}
	}

	ctxDir := filepath.Join(t.TempDir(), "特殊 字符.ctx")
	regexPat := `/vendor/app/.*\.apk`
	bundle := &ContextBundle{
		Meta: Metadata{
			PartitionName:  "vendor",
			FilesystemType: "ext4",
			BlockSize:      4096,
		},
		FsConfig: map[string]FsConfigEntry{
			"":              {RelPath: "", UID: 0, GID: 0, Mode: 0o755},
			"etc/price$100": {RelPath: "etc/price$100", UID: 0, GID: 0, Mode: 0o644},
		},
		FileContexts: map[string]string{
			"":              "u:object_r:vendor_file:s0",
			"etc/price$100": "u:object_r:vendor_configs_file:s0",
		},
		RawRegexCtx: []RawContextLine{
			{Pattern: regexPat, Label: "u:object_r:vendor_app_file:s0", re: regexp.MustCompile("^" + regexPat + "$")},
		},
	}
	if err := bundle.Save(ctxDir); err != nil {
		t.Fatal(err)
	}
	loaded, err := Load(ctxDir)
	if err != nil {
		t.Fatal(err)
	}
	if got := loaded.FileContexts["etc/price$100"]; got != "u:object_r:vendor_configs_file:s0" {
		t.Fatalf("lost literal label for special path after Save->Load: got %q", got)
	}
	lbl, exact := loaded.LookupSELinuxLabel("vendor/app/Demo.apk")
	if !exact || lbl != "u:object_r:vendor_app_file:s0" {
		t.Fatalf("lost RawRegexCtx rule after Save->Load: got (%q, %v)", lbl, exact)
	}
}
