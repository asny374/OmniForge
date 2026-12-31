package app

import (
	"errors"
	"omniforge/internal/core/porting"
	"strings"
	"testing"
)

func TestScriptConsentScopedToOnePlan(t *testing.T) {
	b := porting.Board{ID: "test", Name: "Example", Author: "source"}
	c := porting.Card{ID: "c", Type: porting.CardModifyScript, Config: map[string]any{"command": "Write-Output demo", "workDir": "old"}}
	var calls int
	ask := func(msg string) (bool, error) {
		calls++
		for _, part := range []string{"source", "PowerShell", "old", "Write-Output demo", "环境变量"} {
			if !strings.Contains(msg, part) {
				t.Fatalf("missing warning %s", part)
			}
		}
		return true, nil
	}
	if _, err := confirmPlan(&b, []porting.Card{{ID: "plain"}}, "", ask); err != nil || calls != 0 {
		t.Fatal("prompt for ordinary card")
	}
	a, err := confirmPlan(&b, []porting.Card{c}, "", ask)
	if err != nil || a.check(&b, &c, "") != nil || calls != 1 {
		t.Fatal("valid script rejected")
	}
	if _, err := confirmPlan(&b, []porting.Card{c}, "", ask); err != nil || calls != 2 {
		t.Fatal("approval persisted")
	}
	if err := (scriptApprovals{}).check(&b, &c, ""); err == nil {
		t.Fatal("new card accepted without consent")
	}
	for _, key := range []string{"command", "workDir"} {
		old := c.Config[key]
		c.Config[key] = "changed"
		if a.check(&b, &c, "") == nil {
			t.Fatalf("approval survived change to %s", key)
		}
		c.Config[key] = old
	}
	for _, e := range []error{nil, errors.New("no dialog")} {
		got, err := confirmPlan(&b, []porting.Card{c}, "", func(string) (bool, error) { return false, e })
		if err == nil || got != nil {
			t.Fatal("decline or dialog failure approved")
		}
	}
}

func TestScriptConsentDeclineBeforeBoardSubmission(t *testing.T) {
	svc, err := NewService(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer svc.Shutdown(nil)
	st := svc.portingStore
	b, err := st.CreateBlank("test", porting.PortBlank)
	if err != nil {
		t.Fatal(err)
	}
	b.Cards = []porting.Card{
		{ID: "first", Type: porting.CardModifyFilePatch, Column: porting.ColModify, Enabled: true},
		{ID: "second", Type: porting.CardModifyScript, Column: porting.ColModify, Enabled: true, Config: map[string]any{"command": "Write-Output demo"}},
	}
	b, err = st.Save(b)
	if err != nil {
		t.Fatal(err)
	}
	if got := svc.RunPortingBoard(b.ID, ""); got.OK {
		t.Fatal("submitted a board without consent")
	}
	if got := svc.RunPortingCard(b.ID, "second"); got.OK {
		t.Fatal("submitted a card without consent")
	}
	after, err := st.Get(b.ID)
	if err != nil || after.RunState != nil || len(svc.portingActiveBoards) != 0 {
		t.Fatalf("decline changed board: %+v %v", after.RunState, err)
	}
}

func TestScriptEditWhileWaitingForProjectLock(t *testing.T) {
	store, err := porting.NewStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	card := porting.Card{ID: "card", Column: porting.ColModify, Type: porting.CardModifyScript, Enabled: true, Config: map[string]any{"command": "Write-Output original"}}
	b, err := store.Save(porting.Board{Name: "test", Cards: []porting.Card{card}})
	if err != nil {
		t.Fatal(err)
	}
	a, err := confirmPlan(&b, b.Cards, "", func(string) (bool, error) { return true, nil })
	if err != nil {
		t.Fatal(err)
	}
	if err := a.checkStored(store, b.ID, card.ID, ""); err != nil {
		t.Fatal(err)
	}
	edited, err := store.Get(b.ID)
	if err != nil {
		t.Fatal(err)
	}
	edited.Cards[0].Config["command"] = "Write-Output changed"
	edited, err = store.Save(edited)
	if err != nil {
		t.Fatal(err)
	}
	if err := a.checkStored(store, b.ID, card.ID, ""); err == nil {
		t.Fatal("accepted a command edited after approval")
	}
	a.mergeProgress(&edited, &edited.Cards[0], card, &card, "")
	if edited.Cards[0].Config["command"] != "Write-Output changed" {
		t.Fatal("progress clobbered command")
	}
	if err := store.Delete(b.ID, edited.Revision, edited.Generation); err != nil {
		t.Fatal(err)
	}
	if err := a.checkStored(store, b.ID, card.ID, ""); err == nil {
		t.Fatal("accepted a deleted board")
	}
}
