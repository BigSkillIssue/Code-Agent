package hostworker_test

// forge0.conf as text (forge_hostworker/mesh_wire.py wg_quick_config, mesh.py node_config), against the files
// Python wrote (contracts/vectors/wg_quick.json, scripts/export_host_net.py).
//
// Ported from tests/test_mesh.py:
//   - test_the_rendered_configuration -> TestTheRenderedConfiguration (revision_of is the server's: left out)
//   - test_nothing_from_the_server_breaks_into_the_configuration -> TestNothingBreaksIntoTheConfiguration: the
//     same bad values against the renderer (decision 3; against MeshPeer they are in wire/host already)
//   - test_views_and_rules_are_validated: in wire/host

import (
	"strings"
	"testing"

	"github.com/BigSkillIssue/Code-Agent/forge-web/go/hostworker"
	"github.com/BigSkillIssue/Code-Agent/forge-web/go/wire/host"
)

const forgeWebIP = "10.90.0.1"

// peerOf is mesh_standin.peer(): endpoint "" is none.
func peerOf(label, address, endpoint string) host.MeshPeer {
	p := host.MeshPeer{Label: label, PublicKey: key32(label), AllowedIP: address + "/32", KeepaliveS: 25}
	if endpoint != "" {
		p.Endpoint = &endpoint
	}
	return p
}

func viewOf(address string, peers ...host.MeshPeer) host.MeshView {
	return host.MeshView{Address: &address, Peers: peers}
}

func TestTheRenderedConfiguration(t *testing.T) {
	view := viewOf("10.90.0.3", peerOf("forge-web", forgeWebIP, ""), peerOf("a1b2", "10.90.0.2", "198.51.100.4:51820"))
	text, err := hostworker.NodeConfig(key32("secret"), view)
	if err != nil {
		t.Fatal(err)
	}
	head := "# Forge's WireGuard network, written by forge-host-worker; changes are overwritten.\n[Interface]\n" +
		"Address = 10.90.0.3/24\nListenPort = 51820\nPrivateKey = " + key32("secret") + "\n"
	if !strings.HasPrefix(text, head) {
		t.Errorf("text = %q, want it to start with %q", text, head)
	}
	for part, times := range map[string]int{"[Peer]": 2, "PersistentKeepalive = 25": 2, "PublicKey = " + key32("a1b2"): 1,
		"AllowedIPs = 10.90.0.2/32": 1, "Endpoint = 198.51.100.4:51820": 1, "Endpoint": 1} {
		if got := strings.Count(text, part); got != times {
			t.Errorf("%q is there %d times, want %d", part, got, times)
		}
	}
	for _, bad := range []string{"s3cr3t-value", "", "s3cr3t\nPostUp = x", key32("secret") + "\n", key32("secret")[:43]} {
		_, err := hostworker.NodeConfig(bad, view)
		if err == nil || err.Error() != "the WireGuard private key is not a key of 32 bytes in base64" {
			t.Errorf("a bad key = %v", err)
		}
	}
	if text, err := hostworker.NodeConfig(key32("secret"), host.MeshView{}); text != "" || err == nil ||
		err.Error() != "this node has no address in Forge's network" {
		t.Errorf("without an address = %q, %v", text, err)
	}
}

func TestTheConfigurationFileIsPythonsByteForByte(t *testing.T) {
	var vectors struct {
		PrivateKey string `json:"private_key"`
		Cases      []struct {
			Why  string        `json:"why"`
			View host.MeshView `json:"view"`
			Text string        `json:"text"`
		} `json:"cases"`
	}
	readVectors(t, "wg_quick.json", &vectors)
	if len(vectors.Cases) == 0 {
		t.Fatal("wg_quick.json has no cases")
	}
	for _, c := range vectors.Cases {
		if got, err := hostworker.NodeConfig(vectors.PrivateKey, c.View); err != nil || got != c.Text {
			t.Errorf("%s: %v\n%s\nwant\n%s", c.Why, err, got, c.Text)
		}
	}
}

// TestNothingBreaksIntoTheConfiguration: wg-quick runs PostUp as root, "#" begins a comment, and a stray value
// is a failed start of the interface. The renderer does not rely on MeshView.Validate.
func TestNothingBreaksIntoTheConfiguration(t *testing.T) {
	fields := map[string]struct {
		set func(p *host.MeshPeer, v string)
		bad []string
	}{
		"label": {func(p *host.MeshPeer, v string) { p.Label = v }, []string{"x\nPostUp = rm -rf /", "Forge Web", "", "x\r", strings.Repeat("a", 41)}},
		"public_key": {func(p *host.MeshPeer, v string) { p.PublicKey = v },
			[]string{"short", "", key32("ok") + "\nPostUp = x", key32("ok") + "#", " " + key32("ok")}},
		"allowed_ip": {func(p *host.MeshPeer, v string) { p.AllowedIP = v }, []string{"10.91.0.2/32", "10.90.0.0/24", "10.90.0.255/32",
			"10.90.0.9", "0.0.0.0/0", "10.90.0.9/32, 0.0.0.0/0", "10.90.0.9/32\nPostUp = x", "10.90.0.9/032"}},
		"endpoint": {func(p *host.MeshPeer, v string) { p.Endpoint = &v }, []string{"evil.example.com\n:51820", "203.0.113.4", "",
			"evil.example.com:51820\nPostUp = x", "a.example.com:51820\r", "a.example.com :1", "a.example.com:1 ", "a#b.example.com:1",
			"a.example.com:1#x", "a;b.example.com:1", "a{b}.example.com:1", "[1.2.3.4:80", "1.2.3.4]:80", "[1.2.3.4]:80", "[fe80::1%a#b]:80",
			"[fe80::1%eth0]:80", "2001:db8::1:80", "a.example.com:0", "a.example.com:65536", "a.example.com:x", "a_b.example.com:1", "\u00e4.example.com:1"}},
	}
	good := func() host.MeshPeer { return peerOf("ok", "10.90.0.9", "node.example.com:51820") }
	refused := func(what string, view host.MeshView) {
		t.Helper()
		text, err := hostworker.NodeConfig(key32("secret"), view)
		if err == nil || text != "" {
			t.Errorf("%s is taken: %q", what, text)
		} else if strings.Contains(err.Error(), key32("secret")) || strings.ContainsAny(err.Error(), "\r\n") {
			t.Errorf("%s: the error is %q", what, err)
		}
	}
	for name, field := range fields {
		for _, value := range field.bad {
			p := good()
			field.set(&p, value)
			refused(name+" "+value, viewOf("10.90.0.3", good(), p))
		}
	}
	for _, seconds := range []int{-1, 3601} {
		p := good()
		p.KeepaliveS = seconds
		refused("keepalive "+itoa(seconds), viewOf("10.90.0.3", p))
	}
	for _, address := range []string{"10.89.0.2", forgeWebIP, "10.90.0.0", "10.90.0.255", "300.1.1.1", "10.90.0.2/24", "10.90.0.2\nPostUp = x", ""} {
		refused("address "+address, viewOf(address, good()))
	}
	for _, endpoint := range []string{"203.0.113.4:51820", "[2001:db8::1]:51820", "node.example.com:51820", "node.example.com:1"} {
		p := good()
		p.Endpoint = &endpoint
		if text, err := hostworker.NodeConfig(key32("secret"), viewOf("10.90.0.3", p)); err != nil || !strings.Contains(text, "\nEndpoint = "+endpoint+"\n") {
			t.Errorf("endpoint %s = %q, %v", endpoint, text, err)
		}
	}
}
