package hostworker_test

// The data part of `forge-host-worker doctor` (forge_hostworker/doctor.py: data_checks, report). The
// Docker, gVisor, sandbox, firewall and Caddy checks are UW06/UW07.
//
// Ported from tests/test_host_edge.py:
//   - test_doctor_names_every_missing_piece_with_its_fix, its data part (host key, token, disk fail, each with a
//     fix; "keygen" in the host key's; the report's FAIL and fix lines) -> TestDataChecksNameEveryMissingPiece
//   - test_a_ready_host_passes_every_check, its data part -> TestAReadyHostPassesTheDataChecks
//   - test_doctor_without_gvisor_says_how_to_install_it, test_under_userns_the_worker_must_be_root: left out,
//     Docker and the worker user are UW06.

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/BigSkillIssue/Code-Agent/forge-web/go/hostworker"
)

const gib = 1 << 30

func noEnv(string) string { return "" }

func TestDataChecksNameEveryMissingPiece(t *testing.T) {
	data := filepath.Join(t.TempDir(), "empty")
	checks := hostworker.DataChecks(data, 1e9, noEnv, fixedDisk(20*gib, 100*gib))
	byName := map[string]hostworker.Check{}
	for _, c := range checks {
		byName[c.Name] = c
	}
	if len(checks) != 3 || len(byName) != 3 {
		t.Fatalf("checks = %+v, want host key, token and disk", checks)
	}
	want := map[string]hostworker.Check{
		"host key": {Name: "host key", OK: false, Detail: "no host key", Fix: "forge-host-worker keygen --data " + data},
		"token": {Name: "token", OK: false, Detail: "no host token",
			Fix: "make one in Forge Web (Admin, Hosting) and save it as " + filepath.Join(data, "token")},
		"disk": {Name: "disk", OK: false, Detail: "20 GB free", Fix: "free at least 1e+09 GB"},
	}
	for name, w := range want {
		if got := byName[name]; got != w {
			t.Errorf("%s = %+v, want %+v", name, got, w)
		}
	}
	text := hostworker.Report(checks)
	for _, line := range []string{
		"FAIL host key: no host key\n     fix: forge-host-worker keygen --data " + data,
		"FAIL token: no host token\n     fix: make one in Forge Web",
		"FAIL disk: 20 GB free\n     fix: free at least 1e+09 GB",
	} {
		if !strings.Contains(text, line) {
			t.Errorf("report = %q, want %q", text, line)
		}
	}
	if strings.HasSuffix(text, "\n") {
		t.Errorf("report ends in a newline: %q", text)
	}
}

func TestAReadyHostPassesTheDataChecks(t *testing.T) {
	data := t.TempDir()
	if err := os.WriteFile(filepath.Join(data, "host.key"), []byte(strings.Repeat("k", 32)), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(data, "token"), []byte("fhw_x"), 0o600); err != nil {
		t.Fatal(err)
	}
	checks := hostworker.DataChecks(data, hostworker.MinFreeGB, noEnv, fixedDisk(10*gib, 100*gib))
	for _, c := range checks {
		if !c.OK || c.Fix != "" {
			t.Errorf("%+v, want ok without a fix", c)
		}
	}
	want := "ok   host key: there is a host key\nok   token: there is a host token\nok   disk: 10 GB free"
	if got := hostworker.Report(checks); got != want {
		t.Errorf("report = %q, want %q", got, want)
	}
}

func TestTheTokenMayComeFromTheEnvironment(t *testing.T) {
	data := t.TempDir()
	getenv := func(name string) string {
		if name == "FORGE_HOST_TOKEN" {
			return "fhw_from_env"
		}
		return ""
	}
	for _, c := range hostworker.DataChecks(data, 0, getenv, fixedDisk(0, 1)) {
		if c.Name == "token" && (!c.OK || c.Detail != "there is a host token") {
			t.Errorf("token = %+v, want ok from FORGE_HOST_TOKEN", c)
		}
		if c.Name == "disk" && (!c.OK || c.Detail != "0 GB free") {
			t.Errorf("disk = %+v, want ok with 0 GB free and no minimum", c)
		}
	}
}

func TestReportPutsTheFixBelowAFailure(t *testing.T) {
	checks := []hostworker.Check{
		{Name: "a", OK: true, Detail: "fine"},
		{Name: "b", OK: false, Detail: "broken", Fix: "mend it"},
		{Name: "c", OK: false, Detail: "broken, no fix"},
		{Name: "d", OK: true, Detail: "fine", Fix: "not shown"},
	}
	want := "ok   a: fine\nFAIL b: broken\n     fix: mend it\nFAIL c: broken, no fix\nok   d: fine"
	if got := hostworker.Report(checks); got != want {
		t.Errorf("report = %q, want %q", got, want)
	}
}
