package porting

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestStoreBlankBoardAddDragSaveAndReload(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "porting-boards")
	st, err := NewStore(dir)
	if err != nil {
		t.Fatalf("NewStore failed: %v", err)
	}

	b, err := st.CreateBlank("小米 14 移植 HyperOS", PortSameBrand)
	if err != nil {
		t.Fatalf("CreateBlank failed: %v", err)
	}
	if b.SchemaVersion != CurrentSchemaVersion || len(b.Cards) != 0 {
		t.Fatalf("unexpected blank board: %+v", b)
	}

	c1 := NewCard(CardInputDonor, ColInput)
	c2 := NewCard(CardDecisionPartitions, ColDecision)
	c3 := NewCard(CardModifyFilePatch, ColModify)
	c3.Enabled = false
	c4 := NewCard(CardOutputSuper, ColOutput)
	// Simulate cross-column move: move c3 into output column ahead of c4
	c3.Column = ColOutput
	b.Cards = []Card{c4, c1, c3, c2}

	saved, err := st.Save(b)
	if err != nil {
		t.Fatalf("Save failed: %v", err)
	}

	// Re-open store from disk (simulate app restart)
	st2, err := NewStore(dir)
	if err != nil {
		t.Fatalf("reopen NewStore failed: %v", err)
	}
	got, err := st2.Get(saved.ID)
	if err != nil {
		t.Fatalf("Get failed: %v", err)
	}
	if got.Name != "小米 14 移植 HyperOS" || got.PortType != PortSameBrand || len(got.Cards) != 4 {
		t.Fatalf("reloaded board mismatch: %+v", got)
	}

	// ExecutionOrder must follow Input -> Decision -> Modify -> Output x intra-column order
	ordered := got.ExecutionOrder()
	if len(ordered) != 4 {
		t.Fatalf("expected 4 ordered cards, got %d", len(ordered))
	}
	if ordered[0].ID != c1.ID || ordered[1].ID != c2.ID || ordered[2].ID != c4.ID || ordered[3].ID != c3.ID {
		t.Fatalf("unexpected execution order: %+v", ordered)
	}
	if ordered[3].Status != StatusSkipped {
		t.Fatalf("disabled card should normalize to skipped status, got %q", ordered[3].Status)
	}

	yamlPreview := GenerateSchemePreviewYAML(got)
	if !strings.Contains(yamlPreview, "unpack_package") || strings.Contains(yamlPreview, c3.ID) {
		t.Fatalf("scheme preview should include enabled cards and skip disabled cards:\n%s", yamlPreview)
	}
}

func TestStoreBackwardCompatPartialJSONAndCorruptIsolation(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "porting-boards")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	// Older/minimal JSON missing schemaVersion, status, config, updatedAt
	minimalJSON := `{"id":"legacy-1","name":"旧版看板","cards":[{"type":"input_donor","enabled":true}]}`
	if err := os.WriteFile(filepath.Join(dir, "legacy-1.json"), []byte(minimalJSON), 0o644); err != nil {
		t.Fatal(err)
	}
	// Corrupted JSON must be skipped without crashing List()
	if err := os.WriteFile(filepath.Join(dir, "broken.json"), []byte("{not-json"), 0o644); err != nil {
		t.Fatal(err)
	}

	st, err := NewStore(dir)
	if err != nil {
		t.Fatalf("NewStore failed: %v", err)
	}
	list, err := st.List()
	if err != nil {
		t.Fatalf("List failed: %v", err)
	}
	if len(list) != 1 || list[0].ID != "legacy-1" {
		t.Fatalf("expected 1 valid board, got %+v", list)
	}
	if list[0].SchemaVersion != CurrentSchemaVersion || list[0].Cards[0].Column != ColInput || list[0].Cards[0].Config == nil {
		t.Fatalf("minimal JSON was not normalized cleanly: %+v", list[0])
	}
	bad := st.ListCorruptedFiles()
	if len(bad) != 1 || bad[0] != "broken.json" {
		t.Fatalf("expected corrupted file broken.json, got %v", bad)
	}
}
