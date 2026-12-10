package main

// UW08 review round 1: the service never runs as LocalSystem (fix 5, the plain check and service install), and
// the help says that the signing command holds no secrets (fix 6).

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestLocalSystemIsRefused(t *testing.T) {
	for _, account := range []string{"LocalSystem", "localsystem", "LOCALSYSTEM", `.\LocalSystem`, `.\localsystem`,
		`NT AUTHORITY\SYSTEM`, `nt authority\system`, `Nt Authority\System`} {
		if problem := accountProblem(account); !strings.Contains(problem, "LocalSystem") {
			t.Errorf("accountProblem(%q) = %q, want a refusal that names LocalSystem", account, problem)
		}
	}
	for _, account := range []string{"", `NT SERVICE\ForgeWinWorker`, `.\forge`, "forge-builder", `HOST\LocalSystemUser`} {
		if problem := accountProblem(account); problem != "" {
			t.Errorf("accountProblem(%q) = %q, want none", account, problem)
		}
	}
}

func TestServiceInstallRefusesLocalSystem(t *testing.T) {
	token := filepath.Join(t.TempDir(), "token")
	os.WriteFile(token, []byte("fww_a_b\n"), 0o600)
	for _, account := range []string{"LocalSystem", `.\localsystem`, `NT AUTHORITY\SYSTEM`} {
		code, _, errText := call("service", "install", "--server", "https://forge.example", "--direct",
			"--token-file", token, "--account", account)
		if code != 2 || !strings.Contains(errText, accountProblem(account)) || accountProblem(account) == "" {
			t.Errorf("--account %q: exit %d, stderr %q; want 2 and the refusal, before anything that needs Windows",
				account, code, errText)
		}
	}
}

func TestTheHelpSaysTheSigningCommandHoldsNoSecrets(t *testing.T) {
	for _, args := range [][]string{{"run", "-h"}, {"service", "install", "-h"}} {
		_, out, errText := call(args...)
		help := strings.ToLower(out + errText)
		for _, part := range []string{"secret", "certificate store", "/p"} {
			if !strings.Contains(help, part) {
				t.Errorf("%q: the help lacks %q (no secrets in --sign-template: a certificate from the store, never /p)",
					args, part)
			}
		}
	}
}
