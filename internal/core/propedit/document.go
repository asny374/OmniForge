package propedit

import (
	"fmt"
	"strings"
	"unicode/utf8"
)

const maxDocumentBytes = 256 << 10

type Property struct {
	Line  int    `json:"line"`
	Key   string `json:"key"`
	Value string `json:"value"`
}

// Edit targets a specific line, so repeated declarations remain independent.
// Line zero appends a new property.
type Edit struct {
	Line   int    `json:"line"`
	Key    string `json:"key"`
	Value  string `json:"value"`
	Delete bool   `json:"delete"`
}

type propertyLine struct {
	Property
	prefix, suffix string
}

func trimSpace(s string) string { return strings.Trim(s, " \t\v\f\r") }

// ValidKey reports whether the property editor accepts a key.
func ValidKey(key string) bool {
	if key == "" || strings.HasPrefix(key, ".") || strings.HasSuffix(key, ".") || strings.Contains(key, "..") {
		return false
	}
	for _, char := range key {
		if !strings.ContainsRune("._-@:", char) && (char < 'a' || char > 'z') &&
			(char < 'A' || char > 'Z') && (char < '0' || char > '9') {
			return false
		}
	}
	return true
}

func parseLine(raw string, index int) (propertyLine, bool) {
	record := raw
	bomBytes := 0
	if index == 0 {
		record = strings.TrimPrefix(record, "\ufeff")
		bomBytes = len(raw) - len(record)
	}
	record = strings.TrimSuffix(record, "\n")
	trimmed := trimSpace(record)
	if strings.HasPrefix(trimmed, "#") || strings.HasPrefix(trimmed, "import ") || strings.HasPrefix(trimmed, "import\t") {
		return propertyLine{}, false
	}
	left, tail, exists := strings.Cut(record, "=")
	key := trimSpace(left)
	if !exists || !ValidKey(key) {
		return propertyLine{}, false
	}
	value := trimSpace(tail)
	leading := len(tail) - len(strings.TrimLeft(tail, " \t\v\f\r"))
	if value == "" {
		// Preserve spaces before an empty value, but keep CRLF after a new value.
		leading = len(strings.TrimSuffix(tail, "\r"))
	}
	off := bomBytes + len(left) + 1 + leading
	return propertyLine{Property: Property{Line: index + 1, Key: key, Value: value}, prefix: raw[:off], suffix: raw[off+len(value):]}, true
}

func readProperties(doc string) []Property {
	rows := make([]Property, 0)
	for index, line := range strings.SplitAfter(doc, "\n") {
		if parsed, ok := parseLine(line, index); ok {
			rows = append(rows, parsed.Property)
		}
	}
	return rows
}

func validateDocument(doc string) error {
	if len(doc) > maxDocumentBytes {
		return fmt.Errorf("property file exceeds %d bytes", maxDocumentBytes)
	}
	if !utf8.ValidString(doc) || strings.ContainsRune(doc, 0) || strings.HasPrefix(doc, "!<symlink>") {
		return fmt.Errorf("property file is not a UTF-8 text file")
	}
	return nil
}

func applyEdit(doc string, edit Edit) (string, error) {
	if edit.Line < 0 || !ValidKey(edit.Key) || !utf8.ValidString(edit.Value) ||
		strings.ContainsAny(edit.Value, "\r\n\x00") || trimSpace(edit.Value) != edit.Value {
		return "", fmt.Errorf("invalid property key or value")
	}
	if edit.Line == 0 {
		if edit.Delete {
			return "", fmt.Errorf("no line selected for deletion")
		}
		for _, row := range readProperties(doc) {
			if row.Key == edit.Key {
				return "", fmt.Errorf("property %q already exists", edit.Key)
			}
		}
		eol := "\n"
		if strings.Contains(doc, "\r\n") {
			eol = "\r\n"
		}
		if doc != "" && doc != "\ufeff" && !strings.HasSuffix(doc, "\n") {
			doc += eol
		}
		return doc + edit.Key + "=" + edit.Value + eol, nil
	}
	lines := strings.SplitAfter(doc, "\n")
	index := edit.Line - 1
	if index >= len(lines) {
		return "", fmt.Errorf("property line %d is no longer present", edit.Line)
	}
	row, ok := parseLine(lines[index], index)
	if !ok || row.Key != edit.Key {
		return "", fmt.Errorf("property at line %d changed", edit.Line)
	}
	if edit.Delete {
		lines[index] = ""
		if index == 0 && strings.HasPrefix(doc, "\ufeff") {
			lines[index] = "\ufeff"
		}
	} else {
		lines[index] = row.prefix + edit.Value + row.suffix
	}
	return strings.Join(lines, ""), nil
}
