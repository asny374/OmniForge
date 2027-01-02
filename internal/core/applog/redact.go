package applog

import (
	"net/netip"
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

	// REQ-11 expanded privacy redaction patterns: supports key=val, JSON "key": "val", Android getprop [key]: [val], and underscore keys.
	serialPropRe    = regexp.MustCompile(`(?im)(\[?(?:\bro(?:\.boot)?\.serialno\b|\bandroidboot\.serialno\b|\bdevice_serial\b|\bserialno\b)\]?["']?[ \t]*[:=][ \t]*\[?["']?)([^\s,;}\]"']+)`)
	imeiLabelRe     = regexp.MustCompile(`(?im)(\[?(?:\b(?:(?:persist\.radio\.|ro\.ril\.oem\.|device_)?(?:imei|meid)[0-9_]*)\b)\]?["']?[ \t]*[:=][ \t]*\[?["']?)([A-Za-z0-9]{14,17})`)
	wifiSSIDLineRe  = regexp.MustCompile(`(?im)(^[ \t]*\[?(?:wifi[._]ssid|ssid)\]?[ \t]*:[ \t]*)(\[[^\]\r\n]+\]|` + quotedValue + `|[^\r\n,;}\]]+)`)
	wifiSSIDFieldRe = regexp.MustCompile(`(?im)(\[?(?:\bwifi[._]ssid\b|\bssid\b)\]?["']?[ \t]*[:=][ \t]*)(\[[^\]\r\n]+\]|` + quotedValue + `|[^\s,;}\]"']+)`)
	emailRe         = regexp.MustCompile(`\b[A-Za-z0-9._%+\-]+@[A-Za-z0-9.\-]+\.[A-Za-z]{2,}\b`)
	ipv4Re          = regexp.MustCompile(`\b(?:(?:25[0-5]|2[0-4]\d|1\d\d|[1-9]?\d)\.){3}(?:25[0-5]|2[0-4]\d|1\d\d|[1-9]?\d)\b`)
	// Broad IPv6 candidate scanner validated strictly with netip.ParseAddr so compressed :: addresses are masked with zero false positives.
	ipv6CandRe = regexp.MustCompile(`(?:\[)?[0-9a-fA-F:]{2,}(?::[0-9a-fA-F.:]+)+(?:%[A-Za-z0-9_.-]+)?(?:\])?`)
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

	// 2. Device serial numbers (ro.serialno / ro.boot.serialno / androidboot.serialno / [ro.serialno]: [VAL])
	out = serialPropRe.ReplaceAllStringFunc(out, func(m string) string {
		if strings.Contains(m, "<REDACTED") {
			return m
		}
		counts.Serials++
		return serialPropRe.ReplaceAllString(m, "${1}<REDACTED_SERIAL>")
	})

	// 3. IMEI / MEID (key=val, JSON "imei": "...", Android getprop [persist.radio.imei]: [...], device_imei=...)
	out = imeiLabelRe.ReplaceAllStringFunc(out, func(m string) string {
		if strings.Contains(m, "<REDACTED") {
			return m
		}
		counts.IMEIs++
		return imeiLabelRe.ReplaceAllString(m, "${1}<REDACTED_IMEI>")
	})

	// 4. Wi-Fi SSID (standalone "SSID: My Home WiFi", bracketed [SSID], quoted "SSID", or key=val)
	maskSSIDVal := func(re *regexp.Regexp, text string) string {
		return re.ReplaceAllStringFunc(text, func(m string) string {
			if strings.Contains(m, "<REDACTED") {
				return m
			}
			sub := re.FindStringSubmatch(m)
			if len(sub) < 3 {
				return m
			}
			prefix, val := sub[1], sub[2]
			counts.WiFiSSIDs++
			switch {
			case strings.HasPrefix(val, "[") && strings.HasSuffix(val, "]"):
				return prefix + "[<REDACTED_SSID>]"
			case strings.HasPrefix(val, `"`) && strings.HasSuffix(val, `"`):
				return prefix + `"<REDACTED_SSID>"`
			case strings.HasPrefix(val, `'`) && strings.HasSuffix(val, `'`):
				return prefix + `'<REDACTED_SSID>'`
			default:
				return prefix + "<REDACTED_SSID>"
			}
		})
	}
	out = maskSSIDVal(wifiSSIDLineRe, out)
	out = maskSSIDVal(wifiSSIDFieldRe, out)

	// 5. Email addresses
	out = emailRe.ReplaceAllStringFunc(out, func(m string) string {
		if strings.Contains(m, "<REDACTED") {
			return m
		}
		counts.Emails++
		return "<REDACTED_EMAIL>"
	})

	// 6. IPv4 (skip loopback 127.0.0.1, 0.0.0.0, ROM version numbers like 14.0.8.0.TMNCNXM / OS2.0.102.0 / v1.2.3.4, and OIDs like 1.3.6.1.4.1)
	if idxs := ipv4Re.FindAllStringIndex(out, -1); len(idxs) > 0 {
		var sb strings.Builder
		sb.Grow(len(out))
		last := 0
		for _, loc := range idxs {
			start, end := loc[0], loc[1]
			m := out[start:end]
			skip := m == "127.0.0.1" || m == "0.0.0.0"
			if !skip && start > 0 {
				prev := out[start-1]
				if (prev >= 'a' && prev <= 'z') || (prev >= 'A' && prev <= 'Z') || prev == '.' {
					skip = true
				}
			}
			if !skip && end+1 < len(out) && out[end] == '.' {
				next := out[end+1]
				if (next >= '0' && next <= '9') || (next >= 'a' && next <= 'z') || (next >= 'A' && next <= 'Z') {
					skip = true
				}
			}
			sb.WriteString(out[last:start])
			if skip {
				sb.WriteString(m)
			} else {
				counts.IPs++
				sb.WriteString("<REDACTED_IP>")
			}
			last = end
		}
		sb.WriteString(out[last:])
		out = sb.String()
	}

	// 7. IPv6 (full and compressed :: forms validated strictly with netip.ParseAddr; zero false positives on timestamps/MACs/hex dumps)
	if idxs := ipv6CandRe.FindAllStringIndex(out, -1); len(idxs) > 0 {
		var sb strings.Builder
		sb.Grow(len(out))
		last := 0
		for _, loc := range idxs {
			start, end := loc[0], loc[1]
			m := out[start:end]
			if strings.Count(m, ":") < 2 {
				continue
			}
			// Guard against slicing out the middle of a longer hex/identifier token.
			if start > 0 && isHexOrIdentChar(out[start-1]) && !strings.HasPrefix(m, "[") {
				continue
			}
			if end < len(out) && isHexOrIdentChar(out[end]) && !strings.HasSuffix(m, "]") {
				continue
			}
			bracketed := strings.HasPrefix(m, "[") && strings.HasSuffix(m, "]")
			raw := m
			if bracketed {
				raw = m[1 : len(m)-1]
			}
			addr, err := netip.ParseAddr(raw)
			if err != nil || !addr.Is6() || addr.IsLoopback() || addr.IsUnspecified() {
				continue
			}
			sb.WriteString(out[last:start])
			counts.IPs++
			if bracketed {
				sb.WriteString("[<REDACTED_IP>]")
			} else {
				sb.WriteString("<REDACTED_IP>")
			}
			last = end
		}
		sb.WriteString(out[last:])
		out = sb.String()
	}

	counts.Total = counts.Credentials + counts.Serials + counts.IMEIs + counts.IPs + counts.WiFiSSIDs + counts.Emails
	return out, counts
}

func isHexOrIdentChar(b byte) bool {
	return (b >= '0' && b <= '9') || (b >= 'a' && b <= 'z') || (b >= 'A' && b <= 'Z') || b == '_'
}
