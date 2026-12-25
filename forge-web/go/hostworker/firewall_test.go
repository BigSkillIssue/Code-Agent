package hostworker_test

// The host's firewall (forge_hostworker/firewall.py): its rules as data, against the scripts Python wrote
// (contracts/vectors/firewall.json, scripts/export_host_net.py) and through a small simulator.
//
// Ported from tests/test_host_edge.py:
//   - Packet, options, matches, verdict -> packet, ruleOptions, matchesRule, verdict (one difference: an option
//     the simulator does not know fails the test instead of matching everything)
//   - test_the_firewall_for_each_case -> TestTheFirewallForEachCase
//   - test_containers_cannot_start_talking_to_the_host -> TestContainersCannotStartTalkingToTheHost
//   - test_allowed_addresses_open_only_themselves -> TestAllowedAddressesOpenOnlyThemselves
//   - test_applying_loads_both_chains_and_jumps_once -> TestApplyingLoadsBothChainsAndJumpsOnce
// Ported from tests/test_mesh.py:
//   - test_firewall_rules_on_forge0_as_data -> TestFirewallRulesOnForge0AsData

import (
	"context"
	"net/netip"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/BigSkillIssue/Code-Agent/forge-web/go/hostworker"
	"github.com/BigSkillIssue/Code-Agent/forge-web/go/wire/host"
)

// packet is a packet through the host, as far as the rules look at it (zero values: tcp, 443, NEW).
type packet struct {
	src, dst string
	proto    string
	port     int
	state    string
	bridged  bool // within one Docker network (an app's services and its database)
	overRate bool // past the per-container rate of new connections
}

func (p packet) filled() packet {
	if p.proto == "" {
		p.proto = "tcp"
	}
	if p.port == 0 {
		p.port = 443
	}
	if p.state == "" {
		p.state = "NEW"
	}
	return p
}

// ruleOptions are a rule's options by name, e.g. {"-s": "10.88.0.0/16", "-j": "DROP"}.
func ruleOptions(rule string) map[string]string {
	found := map[string]string{}
	words := strings.Fields(rule)[2:]
	for i, word := range words {
		if strings.HasPrefix(word, "-") {
			value := ""
			if i+1 < len(words) && !strings.HasPrefix(words[i+1], "-") {
				value = words[i+1]
			}
			found[word] = value
		}
	}
	return found
}

// inNet says whether an address is in a network or is this one address.
func inNet(t *testing.T, network, address string) bool {
	t.Helper()
	if !strings.Contains(network, "/") {
		network += "/32"
	}
	prefix, err := netip.ParsePrefix(network)
	if err != nil {
		t.Fatal(err)
	}
	return prefix.Contains(netip.MustParseAddr(address))
}

// matchesRule says whether one rule matches the packet.
func matchesRule(t *testing.T, rule map[string]string, p packet) bool {
	t.Helper()
	ok := true
	for name, value := range rule {
		switch name {
		case "-s":
			ok = ok && inNet(t, value, p.src)
		case "-d":
			ok = ok && inNet(t, value, p.dst)
		case "-p":
			ok = ok && value == p.proto
		case "--dport":
			from, to, ranged := strings.Cut(value, ":")
			if !ranged {
				to = from
			}
			low, err1 := strconv.Atoi(from)
			high, err2 := strconv.Atoi(to)
			if err1 != nil || err2 != nil {
				t.Fatalf("--dport %s", value)
			}
			ok = ok && low <= p.port && p.port <= high
		case "--dports":
			ok = ok && slices.Contains(strings.Split(value, ","), strconv.Itoa(p.port))
		case "--ctstate":
			ok = ok && slices.Contains(strings.Split(value, ","), p.state)
		case "--physdev-is-bridged":
			ok = ok && p.bridged
		case "--hashlimit-above":
			ok = ok && p.overRate
		case "-j", "-m", "--hashlimit-burst", "--hashlimit-mode", "--hashlimit-name":
		default:
			t.Fatalf("the simulator does not know %s", name)
		}
	}
	return ok
}

// verdict is what the chain does with the packet: RETURN (Docker's own rules go on) or DROP.
func verdict(t *testing.T, lines []string, p packet) string {
	t.Helper()
	p = p.filled()
	for _, line := range lines {
		if rule := ruleOptions(line); matchesRule(t, rule, p) {
			return rule["-j"]
		}
	}
	return "RETURN"
}

const appIP, otherAppIP, buildIP = "10.88.1.2", "10.88.2.2", "10.89.0.5"

func TestTheFirewallForEachCase(t *testing.T) {
	for _, c := range []struct {
		why  string
		p    packet
		want string
	}{
		{"the internet", packet{src: appIP, dst: "93.184.216.34"}, "RETURN"},
		{"cloud metadata", packet{src: appIP, dst: "169.254.169.254", port: 80}, "DROP"},
		{"cloud metadata (carrier-grade NAT)", packet{src: appIP, dst: "100.100.100.200", port: 80}, "DROP"},
		{"a private network", packet{src: appIP, dst: "10.0.0.5"}, "DROP"},
		{"a private network's SSH", packet{src: appIP, dst: "192.168.1.1", port: 22}, "DROP"},
		{"Docker's default bridge", packet{src: appIP, dst: "172.17.0.1", port: 2375}, "DROP"},
		{"another app (routed between networks)", packet{src: appIP, dst: otherAppIP, port: 5432}, "DROP"},
		{"its own database", packet{src: appIP, dst: "10.88.1.3", port: 5432, bridged: true}, "RETURN"},
		{"no mail but through the relay", packet{src: appIP, dst: "93.184.216.34", port: 25}, "DROP"},
		{"mail submission", packet{src: appIP, dst: "93.184.216.34", port: 587}, "RETURN"},
		{"a mining pool", packet{src: appIP, dst: "93.184.216.34", port: 3333}, "DROP"},
		{"scanning", packet{src: appIP, dst: "93.184.216.34", overRate: true}, "DROP"},
		{"an answer to the edge", packet{src: appIP, dst: "10.0.0.5", state: "ESTABLISHED"}, "RETURN"},
		{"a package registry", packet{src: buildIP, dst: "104.16.0.1"}, "RETURN"},
		{"a build's DNS", packet{src: buildIP, dst: "8.8.8.8", proto: "udp", port: 53}, "RETURN"},
		{"builds reach only DNS and HTTP(S)", packet{src: buildIP, dst: "93.184.216.34", port: 22}, "DROP"},
		{"a build and a private network", packet{src: buildIP, dst: "10.0.0.5"}, "DROP"},
		{"no app from a build", packet{src: buildIP, dst: appIP, port: 8000}, "DROP"},
	} {
		if got := verdict(t, hostworker.EgressRules(nil), c.p); got != c.want {
			t.Errorf("%s: %s, want %s", c.why, got, c.want)
		}
	}
}

func TestContainersCannotStartTalkingToTheHost(t *testing.T) {
	const gateway = "10.88.1.1"
	for _, c := range []struct {
		p    packet
		want string
	}{
		{packet{src: appIP, dst: gateway, port: 22}, "DROP"},
		{packet{src: buildIP, dst: "10.89.0.1", port: 2019}, "DROP"},
		{packet{src: appIP, dst: gateway, state: "ESTABLISHED"}, "RETURN"},
		{packet{src: "203.0.113.9", dst: gateway, port: 22}, "RETURN"},
	} {
		if got := verdict(t, hostworker.HostRules(nil), c.p); got != c.want {
			t.Errorf("%+v: %s, want %s", c.p, got, c.want)
		}
	}
}

func TestAllowedAddressesOpenOnlyThemselves(t *testing.T) {
	allow := []string{"10.1.2.3"}
	for _, rules := range [][]string{hostworker.EgressRules(allow), hostworker.HostRules(allow)} {
		if got := verdict(t, rules, packet{src: appIP, dst: "10.1.2.3", port: 8025}); got != "RETURN" {
			t.Errorf("the allowed address: %s", got)
		}
		if got := verdict(t, rules, packet{src: appIP, dst: "10.1.2.4", port: 8025}); got != "DROP" {
			t.Errorf("its neighbour: %s", got)
		}
	}
}

// firewallVectors is firewall.json.
type firewallVectors struct {
	Restore []struct {
		Allow  []string `json:"allow"`
		Script string   `json:"script"`
	} `json:"restore"`
	Mesh []struct {
		Rules  []host.MeshRule `json:"rules"`
		Script string          `json:"script"`
	} `json:"mesh"`
}

func TestTheScriptsArePythonsByteForByte(t *testing.T) {
	var vectors firewallVectors
	readVectors(t, "firewall.json", &vectors)
	if len(vectors.Restore) == 0 || len(vectors.Mesh) == 0 {
		t.Fatal("firewall.json has no cases")
	}
	for _, c := range vectors.Restore {
		if got := hostworker.RestoreScript(c.Allow); got != c.Script {
			t.Errorf("RestoreScript(%v) =\n%s\nwant\n%s", c.Allow, got, c.Script)
		}
	}
	for _, c := range vectors.Mesh {
		if got := hostworker.MeshRestoreScript(c.Rules); got != c.Script {
			t.Errorf("MeshRestoreScript(%v) =\n%s\nwant\n%s", c.Rules, got, c.Script)
		}
	}
}

// ranCommand is one command a recorder was given.
type ranCommand struct {
	argv  string
	stdin string
}

// iptablesRecorder answers 0, but 1 to `iptables -C` of a jump that `-I` has not added, and code to an argv
// that starts with one of failing.
type iptablesRecorder struct {
	ran     []ranCommand
	present map[string]bool
	failing map[string]int
}

func (r *iptablesRecorder) run(_ context.Context, argv []string, stdin string) (int, string) {
	line := strings.Join(argv, " ")
	r.ran = append(r.ran, ranCommand{line, stdin})
	for prefix, code := range r.failing {
		if strings.HasPrefix(line, prefix) {
			return code, "what it printed"
		}
	}
	jump, checks := strings.CutPrefix(line, "iptables -C ")
	if checks && !r.present[jump] {
		return 1, ""
	}
	if jump, adds := strings.CutPrefix(line, "iptables -I "); adds {
		if r.present == nil {
			r.present = map[string]bool{}
		}
		r.present[jump] = true
	}
	return 0, ""
}

func TestApplyingLoadsBothChainsAndJumpsOnce(t *testing.T) {
	ctx, r := context.Background(), &iptablesRecorder{}
	first, err := hostworker.ApplyFirewall(ctx, r.run, nil)
	want := []string{"iptables-restore --noflush", "iptables -I DOCKER-USER -j FORGE-EGRESS", "iptables -I INPUT -j FORGE-HOST"}
	if err != nil || !slices.Equal(first, want) {
		t.Fatalf("ApplyFirewall = %q, %v; want %q", first, err, want)
	}
	script := hostworker.RestoreScript(nil)
	if !strings.HasPrefix(script, "*filter\n:FORGE-EGRESS - [0:0]\n:FORGE-HOST - [0:0]\n") ||
		!strings.HasSuffix(script, "COMMIT\n") || !strings.Contains(script, "-F FORGE-EGRESS") {
		t.Errorf("script = %q", script)
	}
	ran := []ranCommand{{"iptables-restore --noflush", script}, {"iptables -C DOCKER-USER -j FORGE-EGRESS", ""},
		{"iptables -I DOCKER-USER -j FORGE-EGRESS", ""}, {"iptables -C INPUT -j FORGE-HOST", ""}, {"iptables -I INPUT -j FORGE-HOST", ""}}
	if !reflect.DeepEqual(r.ran, ran) {
		t.Errorf("ran %q\nwant %q", r.ran, ran)
	}
	again, err := hostworker.ApplyFirewall(ctx, r.run, []string{"10.1.2.3"}) // the jumps exist already
	if err != nil || !slices.Equal(again, want[:1]) || r.ran[5].stdin != hostworker.RestoreScript([]string{"10.1.2.3"}) {
		t.Errorf("again = %q, %v", again, err)
	}
}

func TestARefusedRuleSetIsAnErrorWithTheNextStep(t *testing.T) {
	ctx := context.Background()
	refused := "iptables-restore refused the rules (is this root, with iptables?)"
	r := &iptablesRecorder{failing: map[string]int{"iptables-restore": 1}}
	if done, err := hostworker.ApplyFirewall(ctx, r.run, nil); err == nil || err.Error() != refused || len(done) != 0 || len(r.ran) != 1 {
		t.Errorf("ApplyFirewall = %v, %v after %d commands", done, err, len(r.ran))
	}
	r = &iptablesRecorder{failing: map[string]int{"iptables -I INPUT": 4}}
	if _, err := hostworker.ApplyFirewall(ctx, r.run, nil); err == nil || err.Error() != "iptables could not add the jump from INPUT" {
		t.Errorf("a refused jump = %v", err)
	}
	r = &iptablesRecorder{failing: map[string]int{"iptables-restore": 127}}
	if _, err := hostworker.ApplyMeshRules(ctx, r.run, nil); err == nil ||
		err.Error() != "iptables-restore refused the mesh rules (is this root, with iptables?)" {
		t.Errorf("ApplyMeshRules = %v", err)
	}
}

// TestOnlyAddressesAreAllowed: --allow goes into iptables-restore's stdin, where a line is a command.
func TestOnlyAddressesAreAllowed(t *testing.T) {
	for _, good := range []string{"10.1.2.3", "10.1.0.0/16", "192.0.2.1/32"} {
		if got, err := hostworker.ParseAllow(good); err != nil || got != good {
			t.Errorf("ParseAllow(%q) = %q, %v", good, got, err)
		}
	}
	for _, bad := range []string{"", "relay.example.com", "10.1.2", "10.1.2.3 -j ACCEPT", "10.1.2.3\n-A INPUT -j ACCEPT", "10.1.2.3\nCOMMIT",
		" 10.1.2.3", "10.1.2.3/33", "10.1.2.3/", "10.1.2.3,10.1.2.4", "10.01.2.3", "10.1.2.3#x", "!10.1.2.3", "-j", "2001:db8::1", "::ffff:10.1.2.3"} {
		_, err := hostworker.ParseAllow(bad)
		if err == nil {
			t.Errorf("ParseAllow takes %q", bad)
		} else if !strings.HasPrefix(err.Error(), "not an address: ") || strings.Contains(err.Error(), "\n") {
			t.Errorf("ParseAllow(%q) = %q", bad, err)
		}
		r := &iptablesRecorder{}
		if _, err := hostworker.ApplyFirewall(context.Background(), r.run, []string{"10.1.2.3", bad}); err == nil || len(r.ran) != 0 {
			t.Errorf("ApplyFirewall with %q = %v after %d commands; want an error before any", bad, err, len(r.ran))
		}
	}
}

func TestFirewallRulesOnForge0AsData(t *testing.T) {
	allowed := []host.MeshRule{
		{Source: "10.90.0.2", Protocol: "tcp", PortFrom: 5432, PortTo: 5532},
		{Source: "10.90.0.1", Protocol: "tcp", PortFrom: 11434, PortTo: 11434},
	}
	answers, drop := "-A FORGE-MESH -m conntrack --ctstate RELATED,ESTABLISHED -j RETURN", "-A FORGE-MESH -j DROP"
	want := []string{answers, "-A FORGE-MESH -s 10.90.0.2/32 -p tcp --dport 5432:5532 -j RETURN",
		"-A FORGE-MESH -s 10.90.0.1/32 -p tcp --dport 11434 -j RETURN", drop}
	if got := hostworker.MeshRules(allowed); !slices.Equal(got, want) {
		t.Errorf("MeshRules = %q", got)
	}
	if got := hostworker.MeshRules(nil); !slices.Equal(got, []string{answers, drop}) {
		t.Errorf("MeshRules(nil) = %q", got)
	}
	script := hostworker.MeshRestoreScript(allowed)
	if !strings.HasPrefix(script, "*filter\n:FORGE-MESH - [0:0]\n-F FORGE-MESH\n") || !strings.HasSuffix(script, "COMMIT\n") ||
		strings.Contains(script, "FORGE-EGRESS") { // the apps' rules stay
		t.Errorf("script = %q", script)
	}
	r := &iptablesRecorder{}
	done, err := hostworker.ApplyMeshRules(context.Background(), r.run, allowed)
	if err != nil || r.ran[0] != (ranCommand{"iptables-restore --noflush", script}) || !slices.Equal(done, []string{
		"iptables-restore --noflush", "iptables -I INPUT -i forge0 -j FORGE-MESH", "iptables -I FORWARD -i forge0 -j FORGE-MESH"}) {
		t.Errorf("ApplyMeshRules = %q, %v; ran %q", done, err, r.ran)
	}
	if done, err := hostworker.ApplyMeshRules(context.Background(), r.run, allowed); err != nil || !slices.Equal(done, []string{"iptables-restore --noflush"}) {
		t.Errorf("again = %q, %v", done, err)
	}
}

// TestTheMeshLetsOnlyThePolicyIn: the same rules through the simulator.
func TestTheMeshLetsOnlyThePolicyIn(t *testing.T) {
	rules := hostworker.MeshRules([]host.MeshRule{{Source: "10.90.0.2", Protocol: "tcp", PortFrom: 5432, PortTo: 5532}})
	for _, c := range []struct {
		p    packet
		want string
	}{
		{packet{src: "10.90.0.2", dst: "10.90.0.3", port: 5500}, "RETURN"},
		{packet{src: "10.90.0.2", dst: "10.90.0.3", port: 5533}, "DROP"},
		{packet{src: "10.90.0.2", dst: "10.90.0.3", port: 5500, proto: "udp"}, "DROP"},
		{packet{src: "10.90.0.4", dst: "10.90.0.3", port: 5500}, "DROP"},
		{packet{src: "10.90.0.4", dst: "10.90.0.3", port: 9, state: "ESTABLISHED"}, "RETURN"},
	} {
		if got := verdict(t, rules, c.p); got != c.want {
			t.Errorf("%+v: %s, want %s", c.p, got, c.want)
		}
	}
}

// TestABadMeshRuleReachesNoCommand (decision 3): checked again next to iptables, whatever the caller did.
func TestABadMeshRuleReachesNoCommand(t *testing.T) {
	good := host.MeshRule{Source: "10.90.0.2", Protocol: "tcp", PortFrom: 1, PortTo: 2}
	for _, change := range []func(*host.MeshRule){
		func(m *host.MeshRule) { m.Source = "10.90.0.2 -j RETURN\n-A FORGE-MESH -s 0.0.0.0" },
		func(m *host.MeshRule) { m.Source = "0.0.0.0/0" },
		func(m *host.MeshRule) { m.Source = "192.168.1.2" },
		func(m *host.MeshRule) { m.Protocol = "tcp -j RETURN" },
		func(m *host.MeshRule) { m.Protocol = "" },
		func(m *host.MeshRule) { m.PortFrom = 0 },
		func(m *host.MeshRule) { m.PortTo = 65536 },
		func(m *host.MeshRule) { m.PortFrom, m.PortTo = 6000, 5000 },
	} {
		bad, r := good, &iptablesRecorder{}
		change(&bad)
		if _, err := hostworker.ApplyMeshRules(context.Background(), r.run, []host.MeshRule{good, bad}); err == nil || len(r.ran) != 0 {
			t.Errorf("%+v = %v after %d commands; want an error before any", bad, err, len(r.ran))
		}
	}
}
