package app

import (
	"context"
	"path/filepath"
	"strings"
	"testing"
)

// Older tests use this shorthand for an uncontended lock.
func (s *Service) lockProject(workTree string) func() {
	unlock, err := s.lockProjectForWrite(workTree)
	if err != nil {
		panic(err)
	}
	return unlock
}

func TestProjectWriteLockAcrossServices(t *testing.T) {
	a, b := &Service{}, &Service{}
	root := t.TempDir()
	unlock, err := a.lockProjectForWrite(root)
	if err != nil {
		t.Fatal(err)
	}
	defer unlock()
	if other, err := b.lockProjectContext(context.Background(), root+string(filepath.Separator)+"."); err == nil {
		other()
		t.Fatal("second writer acquired the same path")
	} else if !strings.Contains(err.Error(), "PID") {
		t.Fatal(err)
	}
	if len(b.projectLocks) != 0 {
		t.Fatal("failed acquisition leaked a reference")
	}
	release, err := b.lockProjectForWrite(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	release()
	unlock()
	release, err = b.lockProjectForWrite(root)
	if err != nil {
		t.Fatal(err)
	}
	release()
}
