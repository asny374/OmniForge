package applog

import (
	"strings"
	"testing"
)

func TestRedactPrivacyDataIPv6GetpropAndROMVersionPreservation(t *testing.T) {
	input := strings.Join([]string{
		`[ro.serialno]: [SN99887766]`,
		`[persist.radio.imei]: [861234567890123]`,
		`{"ro.boot.serialno": "BOOTSN1234", "device_imei": "869876543210987", "wifi_ssid": "My Home 5G"}`,
		`SSID: Guest WiFi Lounge`,
		`v6_a=fe80::1 v6_b=2001:db8::abcd v6_c=[fe80::1%wlan0] v6_d=::ffff:192.0.2.1`,
		`loopback_v4=127.0.0.1 loopback_v6=::1 time=12:34:56`,
		`rom=14.0.8.0.TMNCNXM os=OS2.0.102.0 semver=v1.2.3.4 oid=1.3.6.1.4.1`,
		`public_v4=10.20.30.40 email=dev.user@example.org`,
	}, "\n")

	out, counts := RedactPrivacyData(input)

	// Sensitive values MUST NOT leak.
	for _, secret := range []string{
		"SN99887766",
		"861234567890123",
		"BOOTSN1234",
		"869876543210987",
		"My Home 5G",
		"Guest WiFi Lounge",
		"fe80::1",
		"2001:db8::abcd",
		"192.0.2.1",
		"10.20.30.40",
		"dev.user@example.org",
	} {
		if strings.Contains(out, secret) {
			t.Fatalf("secret %q leaked in redacted output:\n%s", secret, out)
		}
	}

	// Non-sensitive ROM versions, OIDs, loopback addresses, and timestamps MUST be preserved intact!
	for _, preserve := range []string{
		"14.0.8.0.TMNCNXM",
		"OS2.0.102.0",
		"v1.2.3.4",
		"1.3.6.1.4.1",
		"127.0.0.1",
		"::1",
		"12:34:56",
	} {
		if !strings.Contains(out, preserve) {
			t.Fatalf("expected non-sensitive token %q to be preserved, got:\n%s", preserve, out)
		}
	}

	if counts.Serials < 2 || counts.IMEIs < 2 || counts.WiFiSSIDs < 2 || counts.IPs < 5 || counts.Emails != 1 {
		t.Fatalf("unexpected redaction counts: %+v\noutput:\n%s", counts, out)
	}
}
