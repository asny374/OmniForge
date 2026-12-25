package applog

import (
	"path/filepath"
	"testing"
)

func TestBatch53QueryCaseInsensitiveRegexAndOnlyIDs(t *testing.T) {
	l, err := New(Config{LogDir: filepath.Join(t.TempDir(), "日志 测试"), MinLevel: LevelDebug})
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()

	l.Warn("precheck", "OF-4001", "P2 拦截项", "path=/etc/a.prop")
	l.Info("boot", "系统已启动", "")

	matched, err := l.Query(Filter{MinLevel: LevelDebug, Keyword: "of-4001", UseRegex: true})
	if err != nil {
		t.Fatal(err)
	}
	if len(matched) != 1 || matched[0].ErrorCode != "OF-4001" {
		t.Fatalf("expected case-insensitive regex match on OF-4001, got %+v", matched)
	}

	all, err := l.Query(Filter{MinLevel: LevelDebug})
	if err != nil || len(all) != 2 {
		t.Fatalf("expected 2 entries, got %d (%v)", len(all), err)
	}
	bookmarked, err := l.Query(Filter{MinLevel: LevelDebug, OnlyIDs: []uint64{all[1].ID}})
	if err != nil {
		t.Fatal(err)
	}
	if len(bookmarked) != 1 || bookmarked[0].ID != all[1].ID {
		t.Fatalf("expected OnlyIDs to filter to bookmarked entry, got %+v", bookmarked)
	}
}
