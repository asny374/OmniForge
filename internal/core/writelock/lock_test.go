package writelock

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestCrashReleasesOSLock(t *testing.T) {
	if path := os.Getenv("OMNIFORGE_TEST_LOCK"); path != "" {
		unlock, err := Acquire(path, "project")
		if err != nil {
			t.Fatal(err)
		}
		if _, err := Acquire(path, "project"); err == nil || !strings.Contains(err.Error(), "PID") {
			t.Fatalf("expected owner details: %v", err)
		}
		_ = unlock // Terminate without releasing or deleting metadata.
		os.Exit(0)
	}
	path := filepath.Join(t.TempDir(), "project.lock")
	cmd := exec.Command(os.Args[0], "-test.run=^TestCrashReleasesOSLock$")
	cmd.Env = append(os.Environ(), "OMNIFORGE_TEST_LOCK="+path)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("child: %v %s", err, out)
	}
	if data, err := os.ReadFile(path); err != nil || len(data) == 0 {
		t.Fatal("expected stale owner information")
	}
	unlock, err := Acquire(path, "project")
	if err != nil {
		t.Fatal(err)
	}
	unlock()
	unlock()
	again, err := Acquire(path, "project")
	if err != nil {
		t.Fatal(err)
	}
	again()
}
