package samsung

import (
	"regexp"
	"strings"
)

// Samsung PDA/Bootloader version pattern:
// <Model(4-7)><CSC/Region(2-3)><UpdateType U|S><Binary 0-9A-Z><OS/Year/Month/Rev(4 chars: e.g. EWH1, CXH7)>
var samsungVerRe = regexp.MustCompile(`(?i)(?:^|[_/\-\s])([A-Z][0-9]{3,4}[A-Z0-9]{0,2})([A-Z]{2,3})([US])([0-9A-Z])([A-Z]{2}[A-L][0-9A-Z])(?:$|[_.\-\s])`)

// SamsungVersionInfo describes a parsed Samsung firmware version and its Binary / SW REV bit.
type SamsungVersionInfo struct {
	Found       bool   `json:"found"`
	RawInput    string `json:"rawInput,omitempty"`
	VersionCode string `json:"versionCode,omitempty"`
	ModelPrefix string `json:"modelPrefix,omitempty"`
	RegionCode  string `json:"regionCode,omitempty"`
	UpdateType  string `json:"updateType,omitempty"` // "U" | "S"
	BinaryChar  string `json:"binaryChar,omitempty"` // "1"-"9", "A"-"Z"
	BinaryLevel int    `json:"binaryLevel,omitempty"`
}

// ParseSamsungBinaryVersion parses Samsung PDA/BL/AP/CP/CSC version strings or filenames
// and extracts the Bootloader Binary / SW REV bit (0-9 => 0..9, A-Z => 10..35).
func ParseSamsungBinaryVersion(input string) (SamsungVersionInfo, bool) {
	trimmed := strings.TrimSpace(input)
	out := SamsungVersionInfo{RawInput: trimmed}
	if trimmed == "" {
		return out, false
	}
	m := samsungVerRe.FindStringSubmatch(trimmed)
	if m == nil {
		return out, false
	}
	binChar := strings.ToUpper(m[4])
	level, ok := decodeSamsungBinaryChar(binChar[0])
	if !ok {
		return out, false
	}
	out.Found = true
	out.ModelPrefix = strings.ToUpper(m[1])
	out.RegionCode = strings.ToUpper(m[2])
	out.UpdateType = strings.ToUpper(m[3])
	out.BinaryChar = binChar
	out.BinaryLevel = level
	out.VersionCode = out.ModelPrefix + out.RegionCode + out.UpdateType + out.BinaryChar + strings.ToUpper(m[5])
	return out, true
}

func decodeSamsungBinaryChar(ch byte) (int, bool) {
	switch {
	case ch >= '0' && ch <= '9':
		return int(ch - '0'), true
	case ch >= 'A' && ch <= 'Z':
		return int(ch-'A') + 10, true
	default:
		return 0, false
	}
}
