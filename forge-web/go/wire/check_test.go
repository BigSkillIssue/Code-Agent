package wire_test

import (
	"crypto/sha256"
	"encoding/base64"
	"strings"
	"testing"

	"github.com/BigSkillIssue/Code-Agent/forge-web/go/wire"
)

// key32 is the tests' key helper (tests/mesh_standin.py): a base64 key of 32 bytes.
func key32(seed string) string {
	sum := sha256.Sum256([]byte(seed))
	return base64.StdEncoding.EncodeToString(sum[:])
}

// TestKey32 ports key32 (forge_hostworker.wire) with the keys of
// test_keys_and_endpoint_are_validated_before_the_code_is_spent and test_mesh.py.
func TestKey32(t *testing.T) {
	k := key32("a1b2")
	cases := map[string]bool{
		k:                             true,
		strings.Repeat("A", 43) + "=": true,
		"not base64!":                 false,
		"short":                       false,
		"":                            false,
		base64.StdEncoding.EncodeToString([]byte(strings.Repeat("x", 31))): false,
		base64.StdEncoding.EncodeToString([]byte(strings.Repeat("x", 33))): false,
		strings.TrimRight(k, "="): false, // Python's b64decode(validate=True) wants the padding
		k + "\n":                  false, // Go's decoder would skip the line break; Python refuses it
		k[:20] + "\n" + k[20:]:    false,
		k[:20] + "\r" + k[20:]:    false,
		" " + k:                   false,
		base64.URLEncoding.EncodeToString([]byte(strings.Repeat("\xff", 32))): false, // URL alphabet
	}
	for value, want := range cases {
		if got := wire.Key32(value); got != want {
			t.Errorf("Key32(%q) = %v, want %v", value, got, want)
		}
	}
}

// TestEndpointOK ports endpoint_ok: the endpoints of test_views_and_rules_are_validated and of
// test_keys_and_endpoint_are_validated_before_the_code_is_spent, and the edges of its rules.
func TestEndpointOK(t *testing.T) {
	cases := map[string]bool{
		"node.example.com:51820":   true,
		"[2001:db8::1]:51820":      true,
		"198.51.100.4:51820":       true,
		"1.2.3.4:65535":            true,
		"[::1]:1":                  true,
		"a.example.com:80":         true,
		"evil.example.com\n:51820": false,
		"a.example.com :1":         false,
		"203.0.113.7":              false,
		"203.0.113.7:0":            false,
		"203.0.113.7:70000":        false,
		"1.2.3.4:65536":            false,
		"[not-an-ip]:51820":        false,
		"bad host:51820":           false,
		"[198.51.100.4]:51820":     false, // IPv4 in brackets
		"2001:db8::1:51820":        false, // IPv6 without brackets
		"host:80":                  false, // no domain
		"localhost:80":             false,
		"é.com:80":                 false,
		"1.2.3.4:80\n":             false,
		"1.2.3.4:":                 false,
		"[::1]":                    false,
		"1.2.3:80":                 false,
		"1.2.3.4:+1":               false,
		"1.2.3.4:٨٠":               false, // Arabic-Indic digits
		"1.2.3.4:-1":               false,
		"Example.com:80":           false, // DOMAIN is lower case
		// Stricter than Python (orchestrator's decision after the UW03 review): ipaddress accepts an
		// IPv6 zone ("%eth0"), but a zone means nothing to a peer elsewhere, so Go refuses every zone.
		"[fe80::1%eth0]:51820": false,
		"[fe80::1%25eth0]:80":  false,
		"[fe80::1%a%b]:80":     false, // Python refuses this one too
		"[fe80::1%a/b]:80":     false, // and this one
		"[fe80::1]:51820":      true,
		"":                     false,
	}
	for value, want := range cases {
		if got := wire.EndpointOK(value); got != want {
			t.Errorf("EndpointOK(%q) = %v, want %v", value, got, want)
		}
	}
}
