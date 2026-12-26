package executil

import (
	"reflect"
	"testing"
)

func TestRedactSensitiveArgsMasksSecrets(t *testing.T) {
	in := []string{"-p", "-i", "kernel", "-S", "MySuperSecretKey", "--password=abc", "--token", "tok123", "-o", "out.img"}
	got := redactSensitiveArgs(in)
	want := []string{"-p", "-i", "kernel", "-S", "<REDACTED>", "--password=<REDACTED>", "--token", "<REDACTED>", "-o", "out.img"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("redactSensitiveArgs mismatch:\ngot:  %q\nwant: %q", got, want)
	}
	// Original slice must not be mutated
	if in[4] != "MySuperSecretKey" {
		t.Fatalf("redactSensitiveArgs mutated input slice")
	}
}
