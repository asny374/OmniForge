package knowledge

import (
	"strings"
	"testing"
)

func TestReq06KnowledgeBaseSearchAndConfidenceMarkers(t *testing.T) {
	// Spec acceptance queries: ro.product.mod_device, audio_policy_configuration.xml, bootprof, 5G-A
	queries := []struct {
		q          string
		wantSubstr string
	}{
		{"ro.product.mod_device", "5G"},
		{"audio_policy_configuration.xml", "无声"},
		{"bootprof", "触摸"},
		{"5G-A", "mod_device"},
	}
	for _, tc := range queries {
		res := Search(tc.q)
		if res.TotalCount == 0 {
			t.Fatalf("query %q returned 0 results", tc.q)
		}
		found := false
		for _, it := range res.Items {
			if strings.Contains(it.Symptom+it.Markdown, tc.wantSubstr) {
				found = true
				if it.Markdown == "" {
					t.Fatalf("entry %s missing pre-rendered markdown", it.ID)
				}
			}
		}
		if !found {
			t.Fatalf("query %q did not match expected substring %q", tc.q, tc.wantSubstr)
		}
	}

	// Verify unverified / 存疑 entries are explicitly labeled
	all := All()
	hasUnverified := false
	hasDubious := false
	for _, e := range all {
		if e.Confidence == ConfidenceUnverified {
			hasUnverified = true
		}
		if e.Confidence == ConfidenceDubious {
			hasDubious = true
		}
	}
	if !hasUnverified || !hasDubious {
		t.Fatalf("expected distinct unverified and 存疑 confidence entries, got unverified=%v dubious=%v", hasUnverified, hasDubious)
	}
}
