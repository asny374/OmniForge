package scheme

import (
	"reflect"
	"strings"
	"testing"
)

func TestPropLinks(t *testing.T) {
	parse := func(group string) (Document, error) {
		return ParseYAML([]byte("prop_links: " + group + "\n" + sampleBuiltinYAML))
	}
	d, err := parse("[[ro.a, ro.b], [ro.b, ro.c]]")
	if err != nil {
		t.Fatal(err)
	}
	b, err := RenderYAML(d)
	if err != nil {
		t.Fatal(err)
	}
	got, err := ParseYAML(b)
	if err != nil || len(got.PropLinks) != 2 || !reflect.DeepEqual(got.PropLinks, d.PropLinks) {
		t.Fatal(err, got.PropLinks)
	}
	for _, input := range []string{"[[ro.a]]", "[[ro.a,ro.a]]", "[[a, ro..b]]", "[[a, 'ro.*']]", "[[a, " + strings.Repeat("b", 257) + "]]", "[" + strings.Repeat("[a,b],", 65) + "]"} {
		if _, err = parse(input); err == nil {
			t.Fatal(input)
		}
	}
}
