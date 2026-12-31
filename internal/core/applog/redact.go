package applog

import (
	"regexp"
	"strings"
)

// Quoted values may contain spaces and escaped quotes. A log preview may
// end in the middle of a value, so consume that value up to the line end.
const (
	secretKey   = `(?:authorization|access[_-]?token|refresh[_-]?token|api[_-]?key|token|password|client[_-]?secret|secret|superkey)`
	quotedValue = `"(?:\\[^\r\n]|[^"\\\r\n])*(?:"|\\?\r?$)|'(?:\\[^\r\n]|[^'\\\r\n])*(?:'|\\?\r?$)`
	secretValue = `(?:` + quotedValue + `|[^\s&;,}\]"']+)`
)

var (
	secretField = regexp.MustCompile(`(?im)(\b` + secretKey + `\b["']?[ \t]*[:=][ \t]*(?:(?:bearer|basic)[ \t]+)?)` + secretValue)
	// Both --password value and the Go-formatted argv ["--password" "value"].
	secretArg    = regexp.MustCompile(`(?m)((?:-S|--(?i:` + secretKey + `))["']?(?:,?[ \t]+|,|=))(?:` + quotedValue + `|[^\s"'\]]+)`)
	secretFlag   = regexp.MustCompile(`^(?:-S|--(?i:` + secretKey + `))$`)
	cookieHeader = regexp.MustCompile(`(?im)(\b(?:set-)?cookie\b["']?[ \t]*[:=][ \t]*)(?:` + quotedValue + `|[^\r\n]+)`)
	bearerToken  = regexp.MustCompile(`(?i)(\bbearer[ \t]+)[^\s&;,}\]"']+`)
)

// Mask argv before quoting: --password=one two can be a single argument,
// and an escaped quote or a space must not expose its suffix in the log.
func safeArgs(args []string) []string {
	out := append([]string(nil), args...)
	for i := 0; i < len(out); i++ {
		key, _, inline := strings.Cut(out[i], "=")
		switch {
		case secretFlag.MatchString(key):
			if inline {
				out[i] = key + "=<REDACTED>"
			} else if i+1 < len(out) {
				i++
				out[i] = "<REDACTED>"
			}
		case strings.HasPrefix(out[i], "-S") && len(out[i]) > 2:
			out[i] = "-S<REDACTED>"
		default:
			out[i] = RedactCredentials(out[i])
		}
	}
	return out
}

// RedactCredentials runs before disk, ring and subscriber publication and
// is reapplied on diagnostic export to cover logs from earlier releases.
func RedactCredentials(s string) string {
	if s == "" {
		return s
	}
	const masked = "${1}<REDACTED>"
	s = cookieHeader.ReplaceAllString(s, masked)
	s = secretArg.ReplaceAllString(s, masked)
	s = secretField.ReplaceAllString(s, masked)
	return bearerToken.ReplaceAllString(s, masked)
}
