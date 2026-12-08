package host_test

import (
	"encoding/base64"
	"strings"
	"testing"

	"github.com/BigSkillIssue/Code-Agent/forge-web/go/wire"
	"github.com/BigSkillIssue/Code-Agent/forge-web/go/wire/host"
)

// joinBody is tests/test_host_join.py's keys(code, endpoint): a join request with keys.
func joinBody(endpoint any) object {
	body := object{"code": "fjn_code", "public_key": key32("x25519"), "wg_public_key": key32("fjn_code")}
	if endpoint != nil {
		body["endpoint"] = endpoint
	}
	return body
}

// TestKeysAndEndpointAreValidated ports the model part of tests/test_host_join.py::
// test_keys_and_endpoint_are_validated_before_the_code_is_spent (the HTTP part stays in Python).
func TestKeysAndEndpointAreValidated(t *testing.T) {
	b64 := func(n int) string { return base64.StdEncoding.EncodeToString([]byte(strings.Repeat("x", n))) }
	bad := []string{
		with(joinBody(nil), "wg_public_key", "not base64!"),
		with(joinBody(nil), "wg_public_key", b64(31)),
		with(joinBody(nil), "public_key", b64(33)),
		with(joinBody("203.0.113.7")),
		with(joinBody("203.0.113.7:0")),
		with(joinBody("203.0.113.7:70000")),
		with(joinBody("[not-an-ip]:51820")),
		with(joinBody("bad host:51820")),
		with(joinBody(nil), "wg_public_key", key32("wg")+"\n"),
		with(joinBody(nil), "code", strings.Repeat("c", 201)),
		with(joinBody(nil), "name", "x"), // extra="forbid"
	}
	for _, body := range bad {
		if check[host.JoinRequest](body) == nil {
			t.Errorf("JoinRequest accepts %s", body)
		}
	}
	joined := dump[host.JoinRequest](t, with(joinBody("[2001:db8::1]:51820")))
	jsonEqual(t, "endpoint", joined["endpoint"], "[2001:db8::1]:51820")
	jsonEqual(t, "no endpoint", dump[host.JoinRequest](t, with(joinBody(nil)))["endpoint"], nil)
}

// peerFields is test_nothing_from_the_server_breaks_into_the_configuration's valid peer.
var peerFields = object{"label": "ok", "public_key": key32("ok"), "allowed_ip": "10.90.0.9/32"}

// TestNothingFromTheServerBreaksIntoTheConfiguration ports the parametrized test of tests/test_mesh.py:
// every value ends up in a file wg-quick reads as root.
func TestNothingFromTheServerBreaksIntoTheConfiguration(t *testing.T) {
	if err := check[host.MeshPeer](with(peerFields)); err != nil {
		t.Fatalf("the valid peer is refused: %v", err)
	}
	for _, bad := range []object{
		{"label": "x\nPostUp = rm -rf /"},
		{"label": "Forge Web"},
		{"public_key": "short"},
		{"allowed_ip": "10.91.0.2/32"},
		{"allowed_ip": "10.90.0.0/24"},
		{"allowed_ip": "10.90.0.255/32"},
		{"endpoint": "evil.example.com\n:51820"},
		{"endpoint": "203.0.113.4"},
		// beyond the Python test
		{"public_key": key32("ok") + "\n"},
		{"allowed_ip": "10.90.0.0/32"},
		{"allowed_ip": "10.90.0.3/31"},
		{"allowed_ip": "10.90.0.3"},
		{"allowed_ip": "10.90.0.07/32"},
		{"allowed_ip": "10.90.0.3/32\n"},
		{"label": strings.Repeat("a", 41)},
		{"keepalive_s": 3601},
		{"keepalive_s": -1},
		{"extra": 1},
	} {
		var changes []any
		for k, v := range bad {
			changes = append(changes, k, v)
		}
		if check[host.MeshPeer](with(peerFields, changes...)) == nil {
			t.Errorf("MeshPeer accepts %v", bad)
		}
	}
	got := dump[host.MeshPeer](t, with(peerFields, "label", strings.Repeat("a", 40)))
	jsonEqual(t, "keepalive_s default", got["keepalive_s"], 25)
	jsonEqual(t, "endpoint default", got["endpoint"], nil)
}

// TestViewsAndRulesAreValidated ports tests/test_mesh.py::test_views_and_rules_are_validated.
func TestViewsAndRulesAreValidated(t *testing.T) {
	if wire.EndpointOK("evil.example.com\n:51820") || wire.EndpointOK("a.example.com :1") {
		t.Error("EndpointOK accepts a line break or a space")
	}
	if !wire.EndpointOK("node.example.com:51820") {
		t.Error("EndpointOK refuses node.example.com:51820")
	}
	for _, address := range []string{"10.89.0.2", "10.90.0.1", "10.90.0.0", "300.1.1.1", "10.90.0.2/24",
		"10.90.0.255", " 10.90.0.3", "10.90.0.3\n"} {
		if check[host.MeshView](with(object{"address": address})) == nil {
			t.Errorf("MeshView accepts the address %q", address)
		}
	}
	for _, address := range []string{"10.90.0.2", "10.90.0.254"} {
		if err := check[host.MeshView](with(object{"address": address})); err != nil {
			t.Errorf("MeshView refuses the address %q: %v", address, err)
		}
	}
	rule := object{"source": "10.90.0.2", "protocol": "tcp", "port_from": 6000, "port_to": 5000}
	if check[host.MeshRule](with(rule)) == nil {
		t.Error("a rule whose first port is after its last is accepted")
	}
	if check[host.MeshRule](with(rule, "source", "192.168.1.2", "port_from", 1, "port_to", 2)) == nil {
		t.Error("a rule from outside the network is accepted")
	}
	for _, source := range []string{"10.90.0.255", "10.90.0.2/32", "10.90.0.0"} {
		if check[host.MeshRule](with(rule, "source", source, "port_from", 1, "port_to", 2)) == nil {
			t.Errorf("a rule from %q is accepted", source)
		}
	}
	if err := check[host.MeshRule](with(rule, "source", "10.90.0.1", "port_from", 443, "port_to", 443)); err != nil {
		t.Errorf("a rule from Forge Web (one port) is refused: %v", err)
	}
	jsonEqual(t, "mesh_revision of an older server", dump[host.PollAnswer](t, `{"job": null}`)["mesh_revision"], 0)
}

// TestMeshViewRefusesUnknownFieldsAllTheWayDown: MeshView, MeshPeer and MeshRule are extra="forbid",
// also inside the view.
func TestMeshViewRefusesUnknownFieldsAllTheWayDown(t *testing.T) {
	peer := with2(peerFields)
	rule := object{"source": "10.90.0.2", "protocol": "udp", "port_from": 1, "port_to": 2}
	view := object{"revision": 1, "address": "10.90.0.3", "peers": list(peer), "rules": list(rule)}
	if err := check[host.MeshView](with(view)); err != nil {
		t.Fatalf("the view is refused: %v", err)
	}
	for _, bad := range []string{
		with(view, "x", 1),
		with(view, "peers", list(with2(peer, "x", 1))),
		with(view, "rules", list(with2(rule, "x", 1))),
	} {
		if check[host.MeshView](bad) == nil {
			t.Errorf("MeshView accepts %s", bad)
		}
	}
	empty := dump[host.MeshView](t, `{}`)
	jsonEqual(t, "MeshView{}", empty, object{"revision": 0, "address": nil, "peers": list(), "rules": list()})
}
