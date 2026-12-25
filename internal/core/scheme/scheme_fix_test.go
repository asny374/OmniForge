package scheme

import "testing"

func TestSubstituteSinglePassDeterministic(t *testing.T) {
	vars := map[string]string{
		"model":   "Mi-${version}",
		"version": "OS2.0",
	}
	got := SubstituteString("${model}_${version}", vars)
	want := "Mi-${version}_OS2.0"
	if got != want {
		t.Fatalf("SubstituteString double-substituted: got %q, want %q", got, want)
	}

	resolved := resolveParams(map[string]any{"out": "${model}_${version}"}, vars)
	if resolved["out"] != want {
		t.Fatalf("resolveParams double-substituted: got %q, want %q", resolved["out"], want)
	}
}
