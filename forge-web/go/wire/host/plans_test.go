package host_test

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"github.com/BigSkillIssue/Code-Agent/forge-web/go/wire/host"
)

// base is the service of test_plans_hold_names_not_values.
var base = object{"name": "api", "runtime": "python3.12", "image": "runtime/python:3.12",
	"command": list("x"), "port": 8000}

// api and web are the services of tests/docker_standin.py's plan().
var api = object{"name": "api", "runtime": "python3.12", "image": "runtime/python:3.12", "root": "server",
	"build": list("uv", "sync", "--locked", "--no-dev"), "command": list("uvicorn", "app.main:create_app", "--factory"),
	"port": 8000, "health": "/healthz", "route": "/api", "env": object{"LOG_LEVEL": "info"},
	"secrets": list("MAPS_KEY"), "check_build": list("uv", "sync", "--locked"), "test": list("pytest", "-q"),
	"migrate": list("alembic", "upgrade", "head")}
var web = object{"name": "web", "runtime": "static", "image": "runtime/static:1", "root": "web",
	"build": list("sh", "-c", "npm ci && npm run build"), "port": 8080, "health": "/", "route": "/",
	"test": list("npm", "test")}
var plan = object{"app": "shop", "environment": "staging", "release": 1, "services": list(api, web),
	"database": true}

// TestPlansHoldNamesNotValues ports tests/test_hostworker.py::test_plans_hold_names_not_values.
func TestPlansHoldNamesNotValues(t *testing.T) {
	for _, wrong := range []object{
		{"secrets": list("sk_live_123")},
		{"env": object{"PORT": "1"}},
		{"root": "../x"},
		{"root": "/etc"},
		{"image": "Bad Image"},
		{"command": list()},
		{"runtime": "ruby"},
		{"health": "healthz"},
	} {
		var changes []any
		for k, v := range wrong {
			changes = append(changes, k, v)
		}
		if check[host.ServicePlan](with(base, changes...)) == nil {
			t.Errorf("ServicePlan accepts %v", wrong)
		}
	}
	static := dump[host.ServicePlan](t, `{"name": "web", "runtime": "static", "image": "runtime/static:1", "port": 8080}`)
	jsonEqual(t, "static command", static["command"], list())
	job := object{"id": jobID, "kind": "release", "app": "other", "environment": "staging", "plan": plan}
	if check[host.HostJob](with(job)) == nil {
		t.Error("HostJob accepts the plan of another app")
	}
	if check[host.HostJob](with(job, "kind", "stop", "app", "shop")) == nil {
		t.Error("a stop job accepts a plan")
	}
	if check[host.HostJob](with(job, "app", "shop")) != nil {
		t.Error("the release job of plan() is refused")
	}
	if check[host.DeployPlan](with(plan, "services", list(api, api))) == nil {
		t.Error("DeployPlan accepts the same service twice")
	}
}

// TestFoldersStayInsideTheProduct: root and output (the validator `inside`).
func TestFoldersStayInsideTheProduct(t *testing.T) {
	cases := map[string]bool{
		"server": true, "./web": true, "a..b": true, "web/dist": true, ".": true,
		"../x": false, "/etc": false, "C:x": false, "c:/x": false, "a/../b": false, "..": false,
		`a\..\b`: false, `\x`: false, "server/..": false,
	}
	for folder, ok := range cases {
		for _, field := range []string{"root", "output"} {
			err := check[host.ServicePlan](with(base, field, folder))
			if (err == nil) != ok {
				t.Errorf("%s %q: error %v, want ok=%v", field, folder, err, ok)
			}
		}
	}
	if check[host.ServicePlan](with(base, "root", strings.Repeat("é", 200))) != nil {
		t.Error("root of 200 code points is refused")
	}
	if check[host.ServicePlan](with(base, "root", strings.Repeat("é", 201))) == nil {
		t.Error("root of 201 code points is accepted")
	}
}

// TestEnvAndSecretNames: plain_names and secret_names.
func TestEnvAndSecretNames(t *testing.T) {
	names := map[string]bool{
		"LOG_LEVEL": true, "A": true, strings.Repeat("A", 64): true, "MAPS_KEY_2": true,
		strings.Repeat("A", 65): false, "1A": false, "log_level": false, "A-B": false, "": false,
		"PORT": false, "DATABASE_URL": false, "PATH": false, "HOME": false,
		// Stricter than Python: re.match(ENV_NAME, ...) lets a final line break through.
		"FOO\n": false,
	}
	for name, ok := range names {
		if err := check[host.ServicePlan](with(base, "env", object{name: "v"})); (err == nil) != ok {
			t.Errorf("env %q: error %v, want ok=%v", name, err, ok)
		}
		if err := check[host.ServicePlan](with(base, "secrets", list(name))); (err == nil) != ok {
			t.Errorf("secret %q: error %v, want ok=%v", name, err, ok)
		}
	}
	env := object{}
	for i := range 64 {
		env[fmt.Sprintf("K%d", i)] = "v"
	}
	if err := check[host.ServicePlan](with(base, "env", env)); err != nil {
		t.Errorf("64 settings are refused: %v", err)
	}
	env["K64"] = "v"
	if check[host.ServicePlan](with(base, "env", env)) == nil {
		t.Error("65 settings are accepted")
	}
	secrets := make([]any, 65)
	for i := range secrets {
		secrets[i] = fmt.Sprintf("S%d", i)
	}
	if check[host.ServicePlan](with(base, "secrets", secrets[:64])) != nil {
		t.Error("64 secrets are refused")
	}
	if check[host.ServicePlan](with(base, "secrets", secrets)) == nil {
		t.Error("65 secrets are accepted")
	}
}

// TestServicesNeedACommandUnlessStatic: startable.
func TestServicesNeedACommandUnlessStatic(t *testing.T) {
	cases := []struct {
		runtime string
		command []any
		ok      bool
	}{
		{"python3.12", list("x"), true}, {"node22", list("node", "server.js"), true}, {"static", list(), true},
		{"static", list("x"), true}, {"python3.12", list(), false}, {"node22", list(), false},
	}
	for _, c := range cases {
		err := check[host.ServicePlan](with(base, "runtime", c.runtime, "command", c.command))
		if (err == nil) != c.ok {
			t.Errorf("%s with command %v: error %v, want ok=%v", c.runtime, c.command, err, c.ok)
		}
	}
}

func TestServicePlanPatterns(t *testing.T) {
	cases := []struct {
		field string
		value any
		ok    bool
	}{
		{"image", "ghcr.io/forge/py:3.12@sha256:" + strings.Repeat("a", 64), true},
		{"image", "runtime/python:" + strings.Repeat("t", 129), false},
		{"image", "runtime/python:3.12\n", false},
		{"health", "/" + strings.Repeat("x", 199), true},
		{"health", "/" + strings.Repeat("x", 200), false},
		{"health", "/a b", false},
		{"route", nil, true},
		{"route", "/api/v1", true},
		{"route", "/api?x", false},
		{"port", 1024, true}, {"port", 65535, true}, {"port", 1023, false}, {"port", 65536, false},
		{"port", 8000.5, false},
		{"build", nil, false}, // a list is never null in Python
		{"name", "a" + strings.Repeat("b", 39), true}, {"name", "a" + strings.Repeat("b", 40), false},
	}
	for _, c := range cases {
		if err := check[host.ServicePlan](with(base, c.field, c.value)); (err == nil) != c.ok {
			t.Errorf("%s %v: error %v, want ok=%v", c.field, c.value, err, c.ok)
		}
	}
}

// TestCheckBuildNoneIsNotEmpty: None means "use build", [] means "build nothing for the checks".
func TestCheckBuildNoneIsNotEmpty(t *testing.T) {
	jsonEqual(t, "check_build not sent", dump[host.ServicePlan](t, with(base))["check_build"], nil)
	jsonEqual(t, "check_build []", dump[host.ServicePlan](t, with(base, "check_build", list()))["check_build"], list())
	jsonEqual(t, "route not sent", dump[host.ServicePlan](t, with(base))["route"], nil)
}

func TestDeployPlanDefaultsAndLimits(t *testing.T) {
	got := dump[host.DeployPlan](t, `{"app": "shop", "environment": "production", "release": 3,
		"services": [{"name": "web", "runtime": "static", "image": "runtime/static:1", "port": 8080}]}`)
	jsonEqual(t, "limits", got["limits"], object{"cpus": 1.0, "memory_mb": 512, "pids": 256})
	jsonEqual(t, "database", got["database"], false)
	jsonEqual(t, "storage_gb", got["storage_gb"], 0)
	jsonEqual(t, "build_image_network", got["build_image_network"], "forge-build")
	other := object{"name": "web", "runtime": "static", "image": "runtime/static:1", "port": 8000}
	if check[host.DeployPlan](with(plan, "services", list(api, other))) == nil {
		t.Error("two services on one port are accepted")
	}
	for _, app := range []string{"staging", "www"} {
		if check[host.DeployPlan](with(plan, "app", app)) == nil {
			t.Errorf("app %q is accepted (reserved for the edge)", app)
		}
	}
	nine := make([]any, 9)
	for i := range nine {
		nine[i] = object{"name": fmt.Sprintf("s%d", i), "runtime": "static", "image": "i", "port": 9000 + i}
	}
	if check[host.DeployPlan](with(plan, "services", nine[:8])) != nil {
		t.Error("eight services are refused")
	}
	if check[host.DeployPlan](with(plan, "services", nine)) == nil {
		t.Error("nine services are accepted")
	}
	if check[host.DeployPlan](with(plan, "release", 1_000_000_000)) != nil {
		t.Error("release 10^9 is refused")
	}
	limits := dump[host.Limits](t, `{}`)
	jsonEqual(t, "Limits{}", limits, object{"cpus": 1.0, "memory_mb": 512, "pids": 256})
}

func TestIntegersAreWholeNumbers(t *testing.T) {
	// Stricter than Python (orchestrator's decision 3): pydantic reads 1.0, true and "1" into an int
	// field; 1.5 it refuses too.
	for _, release := range []any{1.5, json.Number("1.0"), "1", true} {
		if check[host.DeployPlan](with(plan, "release", release)) == nil {
			t.Errorf("release %v is accepted", release)
		}
	}
}
