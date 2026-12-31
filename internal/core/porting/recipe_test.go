package porting

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestNewBoardFromTemplates(t *testing.T) {
	same := NewBoardFromTemplate(PortSameBrand, "")
	if same.PortType != PortSameBrand || len(same.Cards) < 8 {
		t.Fatalf("unexpected same_brand template: type=%s cards=%d", same.PortType, len(same.Cards))
	}
	cross := NewBoardFromTemplate(PortCrossBrand, "自定义跨品牌")
	if cross.Name != "自定义跨品牌" || cross.PortType != PortCrossBrand {
		t.Fatalf("unexpected cross_brand template: %+v", cross)
	}
	hasPermissive := false
	for _, c := range cross.Cards {
		if c.Type == CardModifySELinux {
			if p, _ := c.Config["permissive"].(bool); p {
				hasPermissive = true
			}
		}
	}
	if !hasPermissive {
		t.Fatalf("expected cross_brand template to enable SELinux permissive by default")
	}

	gsi := NewBoardFromTemplate(PortGSI, "")
	hasAVBFlags3 := false
	for _, c := range gsi.Cards {
		if c.Type == CardOutputAVB && c.Config["flags"] == "3" {
			hasAVBFlags3 = true
		}
	}
	if !hasAVBFlags3 {
		t.Fatalf("expected gsi template to configure AVB flags=3 by default")
	}

	blank := NewBoardFromTemplate(PortBlank, "")
	if len(blank.Cards) != 0 {
		t.Fatalf("expected blank template to have 0 cards, got %d", len(blank.Cards))
	}
}

func TestRecipeExportStripsPathsAndRoundTripsAfterBoardDelete(t *testing.T) {
	store, err := NewStore(t.TempDir())
	if err != nil {
		t.Fatalf("NewStore: %v", err)
	}
	board := NewBoardFromTemplate(PortCrossBrand, "K70 移植 HyperOS")
	board.DonorModel = "Xiaomi 14"
	board.TargetModel = "Redmi K70"
	// Populate local paths + prop rules + notes
	for i := range board.Cards {
		switch board.Cards[i].Type {
		case CardInputDonor:
			board.Cards[i].Config["sourcePath"] = `C:\Secret\donor.zip`
			board.Cards[i].Config["unpackedRoot"] = `C:\Secret\unpacked\donor`
		case CardDecisionProps:
			board.Cards[i].Note = "保留目标机型标识"
			board.Cards[i].Config["items"] = []PropDiffItem{
				{Group: "build.prop", Key: "ro.product.model", DonorValue: "23127PN0CC", BaseValue: "23113RKC6C", Choice: "base"},
			}
		case CardModifyFilePatch:
			board.Cards[i].Config["rules"] = []FilePatchRule{
				{Op: "copy_external", SourcePath: `C:\Users\me\overlay.apk`, TargetRel: "product/overlay/fix.apk"},
				{Op: "text_replace", TargetRel: "etc/test.conf", FindText: "old", ReplaceText: "new"},
			}
		}
	}
	saved, err := store.Save(board)
	if err != nil {
		t.Fatalf("Save: %v", err)
	}

	recipe, updatedBoard := BuildBoardRecipe(saved, "asny", "初版跨品牌配方")
	if updatedBoard.Version != 2 || len(updatedBoard.ChangeLog) != 1 {
		t.Fatalf("expected version bump to 2 with 1 changelog entry, got v%d log=%v", updatedBoard.Version, updatedBoard.ChangeLog)
	}
	rawJSON, err := json.Marshal(recipe)
	if err != nil {
		t.Fatalf("marshal recipe: %v", err)
	}
	jsonText := string(rawJSON)
	if strings.Contains(jsonText, `C:\Secret`) || strings.Contains(jsonText, `C:\\Secret`) || strings.Contains(jsonText, `C:\\Users\\me`) {
		t.Fatalf("expected absolute paths to be stripped from recipe JSON: %s", jsonText)
	}

	// Share text round-trip (embedded inside CoolApk post prose!)
	shareText, err := EncodeShareText(recipe)
	if err != nil {
		t.Fatalf("EncodeShareText: %v", err)
	}
	if !strings.HasPrefix(shareText, ShareTextPrefix) {
		t.Fatalf("unexpected shareText prefix: %s", shareText)
	}

	// Delete original board from store, then import from embedded share text.
	if err := store.Delete(saved.ID, saved.Revision, saved.Generation); err != nil {
		t.Fatalf("Delete: %v", err)
	}
	postText := "酷安同款配方分享：\n" + shareText + "\n直接复制导入 OmniForge！"
	decoded, err := DecodeRecipeInput(postText)
	if err != nil {
		t.Fatalf("DecodeRecipeInput: %v", err)
	}
	forked := MaterializeRecipeAsBoard(decoded)
	if forked.ID == saved.ID {
		t.Fatalf("forked board must have a fresh ID")
	}
	reSaved, err := store.Save(forked)
	if err != nil {
		t.Fatalf("Save forked: %v", err)
	}
	if len(reSaved.Cards) != len(saved.Cards) {
		t.Fatalf("expected %d cards after re-import, got %d", len(saved.Cards), len(reSaved.Cards))
	}
	foundPropNote := false
	for _, c := range reSaved.Cards {
		if c.Type == CardDecisionProps && c.Note == "保留目标机型标识" {
			foundPropNote = true
		}
	}
	if !foundPropNote {
		t.Fatalf("expected prop card note to survive export -> delete -> import")
	}
}

func TestDecodeLegacyPartialRecipeAndSingleCard(t *testing.T) {
	// Legacy snake_case JSON missing schema_version, portType, card IDs, and status.
	legacy := `{
		"schema_version": 0,
		"port_type": "same_brand",
		"name": "旧版配方",
		"cards": [
			{"type": "decision_props", "title": "旧版 Prop 规则", "enabled": true, "note": "兼容测试"}
		]
	}`
	rec, err := DecodeRecipeInput(legacy)
	if err != nil {
		t.Fatalf("DecodeRecipeInput legacy failed: %v", err)
	}
	if rec.SchemaVersion != CurrentSchemaVersion || rec.PortType != PortSameBrand || len(rec.Cards) != 1 {
		t.Fatalf("unexpected normalized legacy recipe: %+v", rec)
	}

	// Single card export + import
	single := BuildSingleCardRecipe(rec.Cards[0], "tester")
	text, err := EncodeShareText(single)
	if err != nil {
		t.Fatalf("EncodeShareText single: %v", err)
	}
	decSingle, err := DecodeRecipeInput(text)
	if err != nil {
		t.Fatalf("DecodeRecipeInput single: %v", err)
	}
	card, err := MaterializeSingleCard(decSingle, ColDecision)
	if err != nil {
		t.Fatalf("MaterializeSingleCard: %v", err)
	}
	if card.Type != CardDecisionProps || card.Note != "兼容测试" {
		t.Fatalf("unexpected single card: %+v", card)
	}
}

func TestPreviewRecipeImportDiffAndReleaseNotes(t *testing.T) {
	base := NewBoardFromTemplate(PortSameBrand, "当前看板")
	incomingBoard := NewBoardFromTemplate(PortCrossBrand, "酷安跨品牌配方")
	incomingRec, _ := BuildBoardRecipe(incomingBoard, "authorA", "增加 VINTF 与 SELinux")

	diff := PreviewRecipeImport(&base, incomingRec)
	if len(diff.AddedCards) == 0 || len(diff.PathsToReselect) == 0 {
		t.Fatalf("expected added cards and pathsToReselect in diff preview: %+v", diff)
	}

	// Release notes markdown
	var rnCard Card
	for _, c := range incomingBoard.Cards {
		if c.Type == CardOutputReleaseNotes {
			rnCard = c
			break
		}
	}
	rnCard.Config["checklist"] = []HardwareCheckItem{
		{Key: "fingerprint", Label: "指纹识别", Status: "ok", Note: "屏下正常"},
		{Key: "camera", Label: "相机与录像", Status: "warn", Note: "长焦偶发闪退"},
	}
	rnCard.Config["knownIssues"] = "NFC 暂不可用\n熄屏显示偏暗"
	incomingBoard.DonorModel = "Xiaomi 14"
	incomingBoard.TargetModel = "Redmi K70"
	md := RenderReleaseNotesMarkdown(incomingBoard, rnCard)
	if !strings.Contains(md, "✅ 正常（屏下正常）") || !strings.Contains(md, "⚠️ 异常（长焦偶发闪退）") || !strings.Contains(md, "- NFC 暂不可用") {
		t.Fatalf("unexpected release notes markdown:\n%s", md)
	}
}
