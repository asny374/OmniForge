package app

import (
	"strings"
	"testing"

	"omniforge/internal/core/porting"
	"omniforge/internal/core/sysinfo"
)

func TestServicePortingTemplatesRecipesAndReleaseNotes(t *testing.T) {
	baseDir := sysinfo.ExpandLongPath(t.TempDir())
	svc, err := NewService(baseDir)
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}
	defer svc.Shutdown(nil)

	// 1. Create from all 3 non-blank templates
	for _, tpl := range []string{"same_brand", "cross_brand", "gsi"} {
		res := svc.CreatePortingBoardFromTemplate(tpl, "")
		if !res.OK {
			t.Fatalf("CreatePortingBoardFromTemplate(%s) failed: %+v", tpl, res.Error)
		}
		if len(res.Data.Cards) < 6 {
			t.Fatalf("expected starter cards for %s, got %d", tpl, len(res.Data.Cards))
		}
	}

	// 2. Customize a same_brand board, export recipe, delete board, preview diff, re-import!
	created := svc.CreatePortingBoardFromTemplate("same_brand", "红米 K70 移植板")
	if !created.OK {
		t.Fatalf("create: %+v", created.Error)
	}
	board := created.Data
	board.DonorModel = "Xiaomi 14"
	board.TargetModel = "Redmi K70"
	var propCardID, releaseCardID string
	for i := range board.Cards {
		switch board.Cards[i].Type {
		case porting.CardInputDonor:
			board.Cards[i].Config["sourcePath"] = `D:\Private\xiaomi14_donor.zip`
		case porting.CardDecisionProps:
			propCardID = board.Cards[i].ID
			board.Cards[i].Note = "机型 prop 全部保留目标"
		case porting.CardOutputReleaseNotes:
			releaseCardID = board.Cards[i].ID
			board.Cards[i].Config["checklist"] = []porting.HardwareCheckItem{
				{Key: "fingerprint", Label: "指纹识别", Status: "ok", Note: "秒解"},
				{Key: "nfc", Label: "NFC", Status: "warn", Note: "需补齐 libnfc"},
			}
			board.Cards[i].Config["knownIssues"] = "NFC 刷卡暂不可用"
		}
	}
	if saveRes := svc.SavePortingBoard(board); !saveRes.OK {
		t.Fatalf("SavePortingBoard: %+v", saveRes.Error)
	}

	// Generate release notes
	rnRes := svc.GeneratePortingReleaseNotes(board.ID, releaseCardID)
	if !rnRes.OK || !strings.Contains(rnRes.Data, "指纹识别：✅ 正常（秒解）") || !strings.Contains(rnRes.Data, "NFC 刷卡暂不可用") {
		t.Fatalf("GeneratePortingReleaseNotes unexpected: ok=%v data=%s err=%+v", rnRes.OK, rnRes.Data, rnRes.Error)
	}

	// Export single card
	singleRes := svc.ExportPortingSingleCard(board.ID, propCardID, "tester")
	if !singleRes.OK || !strings.HasPrefix(singleRes.Data.ShareText, porting.ShareTextPrefix) {
		t.Fatalf("ExportPortingSingleCard failed: %+v", singleRes.Error)
	}

	// Export full board recipe
	expRes := svc.ExportPortingRecipe(board.ID, "asny", "首次整理红米 K70 同品牌配方")
	if !expRes.OK {
		t.Fatalf("ExportPortingRecipe failed: %+v", expRes.Error)
	}
	if expRes.Data.Recipe.Version != 2 || strings.Contains(expRes.Data.JSON, `D:\Private`) || strings.Contains(expRes.Data.JSON, `D:\\Private`) {
		t.Fatalf("unexpected recipe export: v=%d json=%s", expRes.Data.Recipe.Version, expRes.Data.JSON)
	}

	// Delete board, preview diff, then import back from ShareText
	if delRes := svc.DeletePortingBoard(board.ID, expRes.Data.Board.Revision, expRes.Data.Board.Generation); !delRes.OK {
		t.Fatalf("DeletePortingBoard failed: %+v", delRes.Error)
	}
	prevRes := svc.PreviewPortingRecipeImport("", expRes.Data.ShareText)
	if !prevRes.OK || prevRes.Data.CardCount != len(board.Cards) || len(prevRes.Data.PathsToReselect) == 0 {
		t.Fatalf("PreviewPortingRecipeImport unexpected: %+v", prevRes)
	}
	impRes := svc.ImportPortingRecipeAsBoard(expRes.Data.ShareText)
	if !impRes.OK || impRes.Data.ID == board.ID || len(impRes.Data.Cards) != len(board.Cards) {
		t.Fatalf("ImportPortingRecipeAsBoard unexpected: %+v", impRes)
	}

	// Import single card into the forked board
	impCardRes := svc.ImportPortingSingleCard(impRes.Data.ID, singleRes.Data.ShareText, "decision")
	if !impCardRes.OK || len(impCardRes.Data.Cards) != len(board.Cards)+1 {
		t.Fatalf("ImportPortingSingleCard unexpected: %+v", impCardRes)
	}
}
