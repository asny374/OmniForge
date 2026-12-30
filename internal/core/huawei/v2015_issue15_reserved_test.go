package huawei

import "testing"

func TestV2015_15_UniqueSafeImageNameEscapesWindowsReservedNames(t *testing.T) {
	used := map[string]int{}
	for _, raw := range []string{"CON", "AUX", "NUL", "PRN", "COM1", "LPT9"} {
		got := uniqueSafeImageName(raw, used)
		if got == raw+".img" {
			t.Fatalf("uniqueSafeImageName(%q) failed to escape Windows reserved name: got %q", raw, got)
		}
		if got != "_"+raw+".img" {
			t.Fatalf("unexpected escaped name for %q: got %q", raw, got)
		}
	}
}
