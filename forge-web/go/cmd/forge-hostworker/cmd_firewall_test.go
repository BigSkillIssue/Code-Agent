package main

// `forge-host-worker firewall` and doctor's order (forge_hostworker/cli.py: the firewall command, doctor).
//
// Ported from tests/test_host_edge.py:
//   - test_the_firewall_command_prints_the_rules -> TestTheFirewallCommandPrintsTheRules
//   - test_doctor_names_every_missing_piece_with_its_fix, the order -> TestDoctorPrintsTheHostsChecksBeforeTheDataFolders

import (
	"context"
	"strings"
	"testing"

	"github.com/BigSkillIssue/Code-Agent/forge-web/go/hostworker"
)

func TestTheFirewallCommandPrintsTheRules(t *testing.T) {
	e, _ := testEnv(t, nil) // its command fails the test: printing runs nothing
	code, out, stderr := call(e, "firewall", "--allow", "10.1.2.3")
	if code != 0 || stderr != "" {
		t.Fatalf("firewall = exit %d, stderr %q", code, stderr)
	}
	for _, line := range []string{"-A FORGE-EGRESS -s 10.88.0.0/16 -d 10.1.2.3 -j RETURN", "-A FORGE-HOST -s 10.88.0.0/16 -j DROP"} {
		if !strings.Contains(out, line+"\n") {
			t.Errorf("firewall printed no %q:\n%s", line, out)
		}
	}
	if want := hostworker.RestoreScript([]string{"10.1.2.3"}); strings.TrimSpace(out) != strings.TrimSpace(want) {
		t.Errorf("firewall printed\n%s\nwant\n%s", out, want)
	}
	code, out, _ = call(e, "firewall", "--allow", "10.1.2.3", "--allow", "10.9.0.0/16")
	if want := hostworker.RestoreScript([]string{"10.1.2.3", "10.9.0.0/16"}); code != 0 || strings.TrimSpace(out) != strings.TrimSpace(want) {
		t.Errorf("two addresses = exit %d\n%s", code, out)
	}
}

func TestFirewallApplySaysWhatItRan(t *testing.T) {
	e, _ := testEnv(t, nil)
	var stdin string
	e.command = func(_ context.Context, argv []string, in string) (int, string) {
		if argv[0] == "iptables-restore" {
			stdin = in
		}
		if argv[0] == "iptables" && argv[1] == "-C" {
			return 1, ""
		}
		return 0, "what it printed"
	}
	code, out, stderr := call(e, "firewall", "--apply", "--allow", "10.1.2.3")
	want := "ran: iptables-restore --noflush\nran: iptables -I DOCKER-USER -j FORGE-EGRESS\nran: iptables -I INPUT -j FORGE-HOST\n"
	if code != 0 || out != want || stderr != "" {
		t.Errorf("firewall --apply = exit %d, %q, stderr %q; want %q", code, out, stderr, want)
	}
	if stdin != hostworker.RestoreScript([]string{"10.1.2.3"}) {
		t.Errorf("iptables-restore got %q", stdin)
	}
	e.command = func(context.Context, []string, string) (int, string) { return 1, "" }
	code, _, stderr = call(e, "firewall", "--apply")
	if want := "error: iptables-restore refused the rules (is this root, with iptables?)\n"; code != 2 || stderr != want {
		t.Errorf("a refusal = exit %d, %q; want 2 and %q", code, stderr, want)
	}
}

// TestFirewallAllowsOnlyAddresses: Python put the value into iptables-restore's stdin as it was.
func TestFirewallAllowsOnlyAddresses(t *testing.T) {
	e, _ := testEnv(t, nil) // its command fails the test: nothing may run
	for _, bad := range []string{"", "relay.example.com", "10.1.2.3\nCOMMIT", "10.1.2.3 -j ACCEPT", "10.1.2.3/33"} {
		for _, args := range [][]string{{"firewall"}, {"firewall", "--apply"}} {
			code, out, stderr := call(e, append(args, "--allow", "10.1.2.3", "--allow", bad)...)
			if code != 2 || out != "" || !strings.Contains(stderr, "not an address: ") {
				t.Errorf("%v --allow %q = exit %d, %q, stderr %q", args, bad, code, out, stderr)
			}
		}
	}
}

func TestDoctorPrintsTheHostsChecksBeforeTheDataFolders(t *testing.T) {
	data := readyData(t, "fhw_"+hostID+"_x")
	e, _ := testEnv(t, nil)
	e.hostChecks = func(context.Context) []hostworker.Check {
		return []hostworker.Check{{Name: "firewall", OK: false, Detail: "missing: x", Fix: "do y"}, {Name: "Caddy", OK: true, Detail: "answers"}}
	}
	code, out, _ := call(e, "doctor", "--data", data)
	want := "FAIL firewall: missing: x\n     fix: do y\nok   Caddy: answers\nok   host key: there is a host key\n"
	if code != 1 || !strings.HasPrefix(out, want) {
		t.Errorf("doctor = exit %d, %q; want 1 and first %q", code, out, want)
	}
}

func TestOsEnvHasTheRealCommandsAndChecks(t *testing.T) {
	e := osEnv()
	if e.command == nil || e.hostChecks == nil || e.caddyAdmin != hostworker.CaddyAdmin || e.askAddr != "127.0.0.1:47201" {
		t.Errorf("osEnv: command %v, hostChecks %v, Caddy at %q, questions at %q", e.command != nil, e.hostChecks != nil, e.caddyAdmin, e.askAddr)
	}
}
