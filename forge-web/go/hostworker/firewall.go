package hostworker

import (
	"context"
	"errors"
	"fmt"
	"net/netip"
	"strings"

	"github.com/BigSkillIssue/Code-Agent/forge-web/go/wire/host"
)

// The networks and chains of the host's firewall. The addresses are fixed, so the rules can be: Docker puts
// every app's network into appPool (deploy/host/daemon.json), and builds run in buildSubnet.
const (
	appPool     = "10.88.0.0/16"
	egressChain = "FORGE-EGRESS" // jumped to from DOCKER-USER
	hostChain   = "FORGE-HOST"   // jumped to from INPUT
	meshChain   = "FORGE-MESH"   // jumped to from INPUT and FORWARD for what comes in on forge0
	miningPorts = "3333,4444,5555,7777,8888,9999,14444,45700"
	newRate     = "20/sec" // new outgoing connections per container
	newBurst    = "100"
)

// containerSources are where containers' traffic comes from; privateNetworks what they never reach.
var (
	containerSources = []string{appPool, buildSubnet}
	privateNetworks  = []string{"10.0.0.0/8", "172.16.0.0/12", "192.168.0.0/16", "100.64.0.0/10", "127.0.0.0/8",
		"169.254.0.0/16", "224.0.0.0/4", "0.0.0.0/8"}
)

// answers lets a chain pass what belongs to a connection that was allowed to begin.
const answers = " -m conntrack --ctstate RELATED,ESTABLISHED -j RETURN"

// EgressRules are the egress chain's rules in iptables-save form: apps reach the internet but no private
// network, no cloud metadata, no port 25 and no other app; builds only DNS, HTTP and HTTPS. Containers also
// reach the addresses in allow.
func EgressRules(allow []string) []string {
	add := "-A " + egressChain
	lines := []string{add + answers, add + " -m physdev --physdev-is-bridged -j RETURN"}
	for _, source := range containerSources {
		for _, address := range allow {
			lines = append(lines, add+" -s "+source+" -d "+address+" -j RETURN")
		}
		for _, network := range privateNetworks {
			lines = append(lines, add+" -s "+source+" -d "+network+" -j DROP")
		}
	}
	builds, apps := add+" -s "+buildSubnet, add+" -s "+appPool
	return append(lines,
		builds+" -p udp --dport 53 -j RETURN",
		builds+" -p tcp -m multiport --dports 53,80,443 -j RETURN",
		builds+" -j DROP",
		apps+" -p tcp --dport 25 -j DROP",
		apps+" -p tcp -m multiport --dports "+miningPorts+" -j DROP",
		apps+" -m conntrack --ctstate NEW -m hashlimit --hashlimit-above "+newRate+" --hashlimit-burst "+newBurst+
			" --hashlimit-mode srcip --hashlimit-name forge-new -j DROP",
		add+" -j RETURN")
}

// HostRules are the host chain's rules: containers may answer the host but not start talking to it (SSH,
// Caddy's admin API, the worker), except to the addresses in allow.
func HostRules(allow []string) []string {
	add := "-A " + hostChain
	lines := []string{add + answers}
	for _, source := range containerSources {
		for _, address := range allow {
			lines = append(lines, add+" -s "+source+" -d "+address+" -j RETURN")
		}
		lines = append(lines, add+" -s "+source+" -j DROP")
	}
	return append(lines, add+" -j RETURN")
}

// RestoreScript is the input of `iptables-restore --noflush`: both chains made anew, nothing else touched. It
// takes allow as it is; ParseAllow and ApplyFirewall check it.
func RestoreScript(allow []string) string {
	lines := []string{"*filter", ":" + egressChain + " - [0:0]", ":" + hostChain + " - [0:0]", "-F " + egressChain, "-F " + hostChain}
	lines = append(append(lines, EgressRules(allow)...), HostRules(allow)...)
	return strings.Join(append(lines, "COMMIT", ""), "\n")
}

// ParseAllow checks an address apps may reach: an IPv4 address or prefix, returned as written. Python took any
// text, and a line break in it was a rule of its own.
func ParseAllow(value string) (string, error) {
	addr, err := netip.ParseAddr(value)
	if err != nil {
		var prefix netip.Prefix
		prefix, err = netip.ParsePrefix(value)
		addr = prefix.Addr()
	}
	if err != nil || !addr.Is4() { // the rules are IPv4's
		return "", fmt.Errorf("not an address: %q", value)
	}
	return value, nil
}

// firewallJumps are how packets get into the apps' chains.
func firewallJumps() [][]string {
	return [][]string{{"DOCKER-USER", "-j", egressChain}, {"INPUT", "-j", hostChain}}
}

// ApplyFirewall loads both chains and jumps to them from DOCKER-USER and INPUT (once); what it ran. It checks
// allow again, since each line of the script is a command root runs.
func ApplyFirewall(ctx context.Context, run Command, allow []string) ([]string, error) {
	for _, value := range allow {
		if _, err := ParseAllow(value); err != nil {
			return nil, err
		}
	}
	return restore(ctx, run, RestoreScript(allow), "rules", firewallJumps())
}

// MeshRules are the rules for what comes in on forge0: answers, what the policy allows, nothing else.
func MeshRules(rules []host.MeshRule) []string {
	add := "-A " + meshChain
	lines := []string{add + answers}
	for _, rule := range rules {
		ports := fmt.Sprint(rule.PortFrom)
		if rule.PortTo != rule.PortFrom {
			ports += fmt.Sprintf(":%d", rule.PortTo)
		}
		lines = append(lines, fmt.Sprintf("%s -s %s/32 -p %s --dport %s -j RETURN", add, rule.Source, rule.Protocol, ports))
	}
	return append(lines, add+" -j DROP")
}

// MeshRestoreScript is the input of `iptables-restore --noflush`: the mesh chain made anew, nothing else
// touched.
func MeshRestoreScript(rules []host.MeshRule) string {
	lines := append([]string{"*filter", ":" + meshChain + " - [0:0]", "-F " + meshChain}, MeshRules(rules)...)
	return strings.Join(append(lines, "COMMIT", ""), "\n")
}

// ApplyMeshRules loads the mesh chain and jumps to it for forge0 from INPUT and FORWARD (once); what it ran. The
// jumps work before the interface exists, so nothing passes unfiltered once it is up. It checks each rule again.
func ApplyMeshRules(ctx context.Context, run Command, rules []host.MeshRule) ([]string, error) {
	for i := range rules {
		if err := rules[i].Validate(); err != nil {
			return nil, fmt.Errorf("mesh rule %d: %s", i+1, oneLine(err))
		}
	}
	jumps := [][]string{{"INPUT", "-i", host.MeshInterface, "-j", meshChain}, {"FORWARD", "-i", host.MeshInterface, "-j", meshChain}}
	return restore(ctx, run, MeshRestoreScript(rules), "mesh rules", jumps)
}

// restore loads a script and adds each jump that is not there yet at the top of its chain; what it ran.
func restore(ctx context.Context, run Command, script, what string, jumps [][]string) ([]string, error) {
	load := []string{"iptables-restore", "--noflush"}
	if code, _ := run(ctx, load, script); code != 0 {
		return nil, errors.New("iptables-restore refused the " + what + " (is this root, with iptables?)")
	}
	done := []string{strings.Join(load, " ")}
	for _, jump := range jumps {
		if code, _ := run(ctx, append([]string{"iptables", "-C"}, jump...), ""); code == 0 {
			continue
		}
		insert := append([]string{"iptables", "-I"}, jump...)
		if code, _ := run(ctx, insert, ""); code != 0 {
			return done, errors.New("iptables could not add the jump from " + jump[0])
		}
		done = append(done, strings.Join(insert, " "))
	}
	return done, nil
}
