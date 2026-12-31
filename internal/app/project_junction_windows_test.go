package app

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// The existing OS lock test covers process exit. Exercise the real filesystem
// alias as well as missing descendants that a writer is about to create.
func TestProjectLockSerializesJunctionAliases(t *testing.T) {
	dir := t.TempDir()
	real, alias := filepath.Join(dir, "real"), filepath.Join(dir, "alias")
	if err := os.Mkdir(real, 0755); err != nil {
		t.Fatal(err)
	}
	if out, err := exec.Command("cmd.exe", "/d", "/c", "mklink", "/J", alias, real).CombinedOutput(); err != nil {
		t.Fatalf("junction: %v %s", err, out)
	}
	a, b := &Service{}, &Service{}
	for _, suffix := range []string{"", filepath.Join("missing", "output")} {
		owner, other := filepath.Join(real, suffix), filepath.Join(alias, suffix)
		if projectLockKey(owner) != projectLockKey(other) {
			t.Fatalf("different lock identities: %q and %q", owner, other)
		}
		release, err := a.lockProjectForWrite(owner)
		if err != nil {
			t.Fatal(err)
		}
		defer release()
		if unlock, err := b.lockProjectForWrite(other); err == nil {
			unlock()
			t.Fatal("two instances obtained the same project through a junction")
		} else if !strings.Contains(err.Error(), "PID") {
			t.Fatal(err)
		}
		release()
		again, err := b.lockProjectForWrite(other)
		if err != nil {
			t.Fatal(err)
		}
		again()
	}
}
