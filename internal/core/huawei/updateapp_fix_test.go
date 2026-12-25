package huawei

import (
	"strings"
	"testing"
)

func TestUniqueSafeImageNameNoCollision(t *testing.T) {
	used := make(map[string]int)
	names := []string{
		uniqueSafeImageName("boot", used),
		uniqueSafeImageName("boot_2", used),
		uniqueSafeImageName("boot", used),
		uniqueSafeImageName("BOOT", used),
	}
	want := []string{"boot.img", "boot_2.img", "boot_3.img", "BOOT_4.img"}
	seen := make(map[string]bool)
	for i, got := range names {
		if got != want[i] {
			t.Fatalf("index %d: got %q, want %q (all=%v)", i, got, want[i], names)
		}
		low := strings.ToLower(got)
		if seen[low] {
			t.Fatalf("case-insensitive collision on %q", got)
		}
		seen[low] = true
	}

	// Also verify names that already have an extension.
	usedExt := make(map[string]int)
	extNames := []string{
		uniqueSafeImageName("modem.bin", usedExt),
		uniqueSafeImageName("modem_2.bin", usedExt),
		uniqueSafeImageName("modem.bin", usedExt),
	}
	wantExt := []string{"modem.bin", "modem_2.bin", "modem_3.bin"}
	for i, got := range extNames {
		if got != wantExt[i] {
			t.Fatalf("ext index %d: got %q, want %q", i, got, wantExt[i])
		}
	}
}
