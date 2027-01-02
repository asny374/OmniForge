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

	// REQ-11 expanded privacy redaction patterns.
	serialPropRe = regexp.MustCompile(`(?im)((?:\bro(?:\.boot)?\.serialno\b|\bserialno\b)["']?[ \t]*[:=][ \t]*)[^\s,;}\]"']+`)
	imeiLabelRe  = regexp.MustCompile(`(?im)(\b(?:imei|meid)[0-9_]*\b["']?[ \t]*[:=][ \t]*)[A-Za-z0-9]{14,17}`)
	wifiSSIDRe   = regexp.MustCompile(`(?im)((?:\bwifi\.ssid\b|\bssid\b)["']?[ \t]*[:=][ \t]*)(?:` + quotedValue + `|[^\s,;}\]"']+)`)
	emailRe      = regexp.MustCompile(`\b[A-Za-z0-9._%+\-]+@[A-Za-z0-9.\-]+\.[A-Za-z]{2,}\b`)
	ipv4Re       = regexp.MustCompile(`\b(?:(?:25[0-5]|2[0-4]\d|1\d\d|[1-9]?\d)\.){3}(?:25[0-5]|2[0-4]\d|1\d\d|[1-9]?\d)\b`)
	ipv6Re       = regexp.MustCompile(`\b(?:[0-9a-fA-F]{1,4}:){3,7}[0-9a-fA-F]{1,4}\b`)
)

// RedactionCounts records how many sensitive tokens were masked per category (REQ-11).
type RedactionCounts struct {
	Total       int `json:"total"`
	Credentials int `json:"credentials"`
	Serials     int `json:"serials"`
	IMEIs       int `json:"imeis"`
	IPs         int `json:"ips"`
	WiFiSSIDs   int `json:"wifiSsids"`
	Emails      int `json:"emails"`
}

// Add accumulates another RedactionCounts into c.
func (c *RedactionCounts) Add(other RedactionCounts) {
	c.Total += other.Total
	c.Credentials += other.Credentials
	c.Serials += other.Serials
	c.IMEIs += other.IMEIs
	c.IPs += other.IPs
	c.WiFiSSIDs += other.WiFiSSIDs
	c.Emails += other.Emails
}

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

// RedactPrivacyData masks credentials plus device serial numbers, IMEI/MEID,
// IPv4/IPv6 addresses, Wi-Fi SSIDs, and email addresses, returning exact hit counts (REQ-11).
func RedactPrivacyData(s string) (string, RedactionCounts) {
	if s == "" {
		return s, RedactionCounts{}
	}
	var counts RedactionCounts

	// 1. Credentials
	afterCred := RedactCredentials(s)
	if afterCred != s {
		counts.Credentials = strings.Count(afterCred, "<REDACTED>") - strings.Count(s, "<REDACTED>")
		if counts.Credentials < 0 {
			counts.Credentials = 0
		}
	}
	out := afterCred

	// 2. Device serial numbers (ro.serialno / ro.boot.serialno / serialno=)
	out = serialPropRe.ReplaceAllStringFunc(out, func(m string) string {
		if strings.Contains(m, "<REDACTED") {
			return m
		}
		counts.Serials++
		return serialPropRe.ReplaceAllString(m, "${1}<REDACTED_SERIAL>")
	})

	// 3. IMEI / MEID
	out = imeiLabelRe.ReplaceAllStringFunc(out, func(m string) string {
		if strings.Contains(m, "<REDACTED") {
			return m
		}
		counts.IMEIs++
		return imeiLabelRe.ReplaceAllString(m, "${1}<REDACTED_IMEI>")
	})

	// 4. Wi-Fi SSID
	out = wifiSSIDRe.ReplaceAllStringFunc(out, func(m string) string {
		if strings.Contains(m, "<REDACTED") {
			return m
		}
		counts.WiFiSSIDs++
		return wifiSSIDRe.ReplaceAllString(m, "${1}<REDACTED_SSID>")
	})

	// 5. Email addresses
	out = emailRe.ReplaceAllStringFunc(out, func(m string) string {
		counts.Emails++
		return "<REDACTED_EMAIL>"
	})

	// 6. IPv4 (skip loopback 127.0.0.1 and 0.0.0.0) & IPv6
	out = ipv4Re.ReplaceAllStringFunc(out, func(m string) string {
		if m == "127.0.0.1" || m == "0.0.0.0" {
			return m
		}
		counts.IPs++
		return "<REDACTED_IP>"
	})
	out = ipv6Re.ReplaceAllStringFunc(out, func(m string) string {
		counts.IPs++
		return "<REDACTED_IP>"
	})

	counts.Total = counts.Credentials + counts.Serials + counts.IMEIs + counts.IPs + counts.WiFiSSIDs + counts.Emails
	return out, counts
}
