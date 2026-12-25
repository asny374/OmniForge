package propedit

import "testing"

func TestFileCloseIdempotent(t *testing.T) {
	unlockCalls := 0
	f := &File{
		unlock: func() {
			unlockCalls++
		},
	}
	f.Close()
	f.Close()
	if unlockCalls != 1 {
		t.Fatalf("expected unlock to be called exactly once across repeated Close(), got %d", unlockCalls)
	}
	if f.unlock != nil || f.lock != nil || f.journal != nil || f.project != nil || f.tree != nil {
		t.Fatalf("expected all handles to be nil after Close()")
	}
}
