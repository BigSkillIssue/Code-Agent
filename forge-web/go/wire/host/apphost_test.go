package host_test

import (
	"encoding/json"
	"os"
	"testing"

	"github.com/BigSkillIssue/Code-Agent/forge-web/go/wire/host"
)

// TestHostNamesPerEnvironment ports tests/test_host_edge.py::test_host_names_per_environment, with the cases
// Python wrote to contracts/vectors/app_host.json (scripts/export_caddy_golden.py).
func TestHostNamesPerEnvironment(t *testing.T) {
	if got := host.AppHost("shop", host.Production, "Apps.Example."); got != "shop.apps.example" {
		t.Errorf("production = %q", got)
	}
	if got := host.AppHost("shop", host.Staging, "apps.example"); got != "shop.staging.apps.example" {
		t.Errorf("staging = %q", got)
	}
	data, err := os.ReadFile("../../../contracts/vectors/app_host.json")
	if err != nil {
		t.Fatal(err)
	}
	var vectors struct {
		Cases []struct {
			App         string           `json:"app"`
			Environment host.Environment `json:"environment"`
			AppsDomain  string           `json:"apps_domain"`
			Host        string           `json:"host"`
		} `json:"cases"`
	}
	if err := json.Unmarshal(data, &vectors); err != nil || len(vectors.Cases) == 0 {
		t.Fatalf("app_host.json: %d cases, %v", len(vectors.Cases), err)
	}
	for _, c := range vectors.Cases {
		if got := host.AppHost(c.App, c.Environment, c.AppsDomain); got != c.Host {
			t.Errorf("AppHost(%q, %q, %q) = %q, want %q", c.App, c.Environment, c.AppsDomain, got, c.Host)
		}
	}
}

func TestTheMeshsConstants(t *testing.T) {
	if host.MeshPrefixBits != 24 || host.MeshListenPort != 51820 || host.MeshInterface != "forge0" {
		t.Errorf("mesh = /%d, port %d, %s", host.MeshPrefixBits, host.MeshListenPort, host.MeshInterface)
	}
}
