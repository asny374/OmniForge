package porting

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestReq09StructuredReleaseNotesPartialExportAndPathStripping(t *testing.T) {
	// Partial notes with local Windows path embedded -> must export without blocking,
	// list missing fields with jumpCardType, and strip local path!
	partial := StructuredReleaseNotes{
		DonorVersion:  "HyperOS 2.0 (C:\\Users\\alice\\Desktop\\rom\\donor.tgz)",
		TargetVersion: "Xiaomi 14",
		SELinuxStatus: "enforcing",
		FlashCommands: []string{"fastboot flash super C:\\Users\\alice\\out\\super.img"},
	}

	bundle := ExportStructuredReleaseNotes(partial)
	if bundle.Audit.Complete {
		t.Fatalf("expected Audit.Complete=false for partial notes, got %+v", bundle.Audit)
	}
	if bundle.Audit.MissingCount == 0 {
		t.Fatalf("expected missing fields count > 0")
	}
	foundBaseMissing := false
	for _, it := range bundle.Audit.Items {
		if it.Field == "baseVersion" && it.Status == "missing" && it.JumpCardType != "" {
			foundBaseMissing = true
		}
	}
	if !foundBaseMissing {
		t.Fatalf("expected baseVersion marked missing with jumpCardType, got %+v", bundle.Audit.Items)
	}
	if !strings.Contains(bundle.Markdown, "[缺失]") {
		t.Fatalf("expected [缺失] placeholder in Markdown:\n%s", bundle.Markdown)
	}
	if strings.Contains(bundle.Markdown, `C:\Users\alice`) || strings.Contains(bundle.JSON, `C:\\Users\\alice`) {
		t.Fatalf("expected local path stripped from Markdown/JSON:\nMD=%s\nJSON=%s", bundle.Markdown, bundle.JSON)
	}

	var parsed StructuredReleaseNotes
	if err := json.Unmarshal([]byte(bundle.JSON), &parsed); err != nil {
		t.Fatalf("exported JSON invalid: %v", err)
	}
	if parsed.SELinuxStatus != "enforcing" {
		t.Fatalf("unexpected selinuxStatus: %s", parsed.SELinuxStatus)
	}

	// SanitizeCardForRecipe must also strip local paths from release notes cards
	card := Card{
		ID:     "rn1",
		Type:   CardOutputReleaseNotes,
		Column: ColOutput,
		Title:  "发布说明",
		Config: map[string]any{
			"donorVersion":  `HyperOS (C:\Users\bob\donor.zip)`,
			"flashCommands": []any{`fastboot flash boot D:\secret\boot.img`},
		},
	}
	sanitized := SanitizeCardForRecipe(card)
	if strings.Contains(stringFromMap(sanitized.Config, "donorVersion"), `C:\Users\bob`) {
		t.Fatalf("SanitizeCardForRecipe leaked local path: %+v", sanitized.Config)
	}
}
