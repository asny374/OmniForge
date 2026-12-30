//go:build windows

package sysinfo

import "testing"

// TestV2015_13_4_FindWindowCallbackDoesNotExhaustTable verifies that repeated calls to
// findWindowByTitleAndPID reuse a single syscall.NewCallback entry instead of leaking a new
// Windows callback slot on every call (which previously panicked at ~2000 calls).
func TestV2015_13_4_FindWindowCallbackDoesNotExhaustTable(t *testing.T) {
	const iterations = 2500
	for i := 0; i < iterations; i++ {
		_ = findWindowByTitleAndPID("OmniForge-NonExistent-Window-Title-V2015", 0xFFFFFFFE)
	}
}
