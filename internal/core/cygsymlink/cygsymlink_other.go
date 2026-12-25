//go:build !windows

package cygsymlink

func markSystemAttribute(_ string) error   { return nil }
func clearSpecialAttributes(_ string) error { return nil }
func hasSystemAttribute(_ string) bool      { return true }
