package f2fs

import "testing"

func TestV2015_14_4_IsSafeF2FSChildNameRejectsTrailingDotAndSpace(t *testing.T) {
	for _, bad := range []string{"foo.", "foo ", "bar..", "CON", "NUL.txt", "a/b", ".."} {
		if isSafeF2FSChildName(bad) {
			t.Fatalf("isSafeF2FSChildName(%q) must return false", bad)
		}
	}
	for _, ok := range []string{"build.prop", "lib64", ".hidden", "file_1.so"} {
		if !isSafeF2FSChildName(ok) {
			t.Fatalf("isSafeF2FSChildName(%q) must return true", ok)
		}
	}
}
