package app

import (
	"strings"
	"testing"
	"time"

	"omniforge/internal/core/apperr"
	"omniforge/internal/core/porting"
	"omniforge/internal/core/taskqueue"
)

func TestPortingScriptRevokedDuringLockWait(t *testing.T) {
	for _, change := range []string{"disabled", "command", "directory", "author", "type", "cancel"} {
		t.Run(change, func(t *testing.T) {
			s, err := NewService(t.TempDir())
			if err != nil {
				t.Fatal(err)
			}
			defer s.Shutdown(nil)
			dir := t.TempDir()
			b, err := s.portingStore.Save(porting.Board{Cards: []porting.Card{{
				ID: "script", Type: porting.CardModifyScript, Column: porting.ColModify, Enabled: true,
				Config: map[string]any{"command": "Write-Output original", "workDir": dir},
			}}})
			if err != nil {
				t.Fatal(err)
			}
			release, err := s.lockProjectForWrite(dir)
			if err != nil {
				t.Fatal(err)
			}
			defer release()
			run := s.submitPortingExecution(b.ID, "", false, func(string) (bool, error) { return true, nil })
			if !run.OK {
				t.Fatal(run.Error)
			}
			// Wait for the worker to reach the lock, not just the task queue.
			key := projectLockKey(dir)
			deadline := time.Now().Add(5 * time.Second)
			for {
				s.projectMu.Lock()
				entry := s.projectLocks[key]
				waiting := entry != nil && entry.refs > 1
				s.projectMu.Unlock()
				if waiting {
					break
				}
				if time.Now().After(deadline) {
					t.Fatal("script never reached the project lock")
				}
				time.Sleep(5 * time.Millisecond)
			}
			edited, err := s.portingStore.Get(b.ID)
			if err != nil {
				t.Fatal(err)
			}
			card := &edited.Cards[0]
			switch change {
			case "disabled":
				card.Enabled = false
			case "command":
				card.Config["command"] = "Write-Output edited"
			case "directory":
				card.Config["workDir"] = t.TempDir()
			case "author":
				edited.Author = "edited"
			case "type":
				card.Type = porting.CardModifyFilePatch
			case "cancel":
				if err := s.queue.Cancel(run.Data); err != nil {
					t.Fatal(err)
				}
			}
			if change != "cancel" {
				if _, err := s.portingStore.Save(edited); err != nil {
					t.Fatal(err)
				}
				release()
			}
			task := waitPortingTask(t, s, run.Data)
			if change == "cancel" {
				if task.Status != taskqueue.StatusCancelled {
					t.Fatalf("expected cancellation, got %s", task.Status)
				}
			} else if task.Status != taskqueue.StatusFailed || task.PublicError == nil || task.PublicError.Code != apperr.CodeBlocked {
				t.Fatalf("expected revoked approval, got %s %+v", task.Status, task.PublicError)
			}
			after, err := s.portingStore.Get(b.ID)
			if err != nil {
				t.Fatal(err)
			}
			got := after.Cards[0]
			if after.RunState.Running || got.Status == porting.StatusRunning || got.Enabled != card.Enabled ||
				got.Type != card.Type || after.Author != edited.Author || got.Config["command"] != card.Config["command"] ||
				got.Config["workDir"] != card.Config["workDir"] {
				t.Fatalf("stale running state or lost edit: %+v", got)
			}
		})
	}
}

func TestPortingExplicitDisabledScript(t *testing.T) {
	s, err := NewService(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer s.Shutdown(nil)
	b, err := s.portingStore.Save(porting.Board{Cards: []porting.Card{{
		ID: "script", Type: porting.CardModifyScript, Column: porting.ColModify, Enabled: false,
		Config: map[string]any{"command": "Write-Output test"},
	}}})
	if err != nil {
		t.Fatal(err)
	}
	calls := 0
	decline := func(string) (bool, error) { calls++; return false, nil }
	if s.submitPortingExecution(b.ID, "", false, decline).OK || calls != 0 {
		t.Fatal("board included disabled script")
	}
	if s.submitPortingExecution(b.ID, "script", true, decline).OK || calls != 1 {
		t.Fatal("explicit single-card run must request confirmation")
	}
	dir := s.settingsMgr.Get().Paths.ProjectsDir
	a, err := confirmPlan(&b, b.Cards, dir, func(string) (bool, error) { return true, nil })
	if err != nil || a.checkStored(s.portingStore, b.ID, "script", dir) != nil {
		t.Fatal("unchanged, explicitly selected disabled script lost approval")
	}
}

func TestPortingPersistLockContention(t *testing.T) {
	s, err := NewService(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer s.Shutdown(nil)
	dir := t.TempDir()
	release, err := (&Service{}).lockProjectForWrite(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer release()
	b, err := s.portingStore.Save(porting.Board{Cards: []porting.Card{{
		ID: "patch", Type: porting.CardModifyFilePatch, Column: porting.ColModify, Enabled: true,
		Config: map[string]any{"targetRoot": dir},
	}}})
	if err != nil {
		t.Fatal(err)
	}
	run := s.RunPortingCard(b.ID, "patch")
	if !run.OK {
		t.Fatal(run.Error)
	}
	task := waitPortingTask(t, s, run.Data)
	after, err := s.portingStore.Get(b.ID)
	if err != nil {
		t.Fatal(err)
	}
	if task.Status != taskqueue.StatusFailed || after.RunState.Running || after.Cards[0].Status != porting.StatusFailed ||
		!strings.Contains(after.RunState.LastMessage, "PID") || strings.Contains(after.RunState.LastMessage, "取消") {
		t.Fatalf("incorrect contention state: %+v", after.RunState)
	}
}

func TestPortingMergeProgressPreservesEditsAndGeneratedResults(t *testing.T) {
	before := porting.Card{Type: porting.CardOutputReleaseNotes, Title: "old", Config: map[string]any{"targetModel": "original"}}
	progress := before
	progress.Status = porting.StatusSucceeded
	progress.Config = map[string]any{"targetModel": "original", "generatedText": "result"}
	dest := before
	dest.Title = "new"
	dest.Config = map[string]any{"targetModel": "user edit"}
	a := scriptApprovals{}
	a.mergeProgress(&porting.Board{}, &dest, progress, &before, "")
	if dest.Title != "new" || dest.Config["targetModel"] != "user edit" || dest.Config["generatedText"] != "result" ||
		dest.Status != porting.StatusSucceeded {
		t.Fatalf("lost edit or generated output: %+v", dest)
	}
	dest.Config["generatedText"] = "user override"
	a.mergeProgress(&porting.Board{}, &dest, progress, &before, "")
	if dest.Config["generatedText"] != "user override" {
		t.Fatal("overwrote concurrent edit to the generated field")
	}
}
