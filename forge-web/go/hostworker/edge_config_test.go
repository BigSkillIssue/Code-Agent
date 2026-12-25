package hostworker_test

// Caddy's configuration (edge.py caddy_config, app_route, download_routes), against the files Python wrote
// (contracts/vectors/caddy.json, scripts/export_caddy_golden.py) and against values that are none.
//
// Ported from tests/test_host_edge.py:
//   - test_the_edges_legal_pages_win_over_the_apps_routes -> TestTheEdgesLegalPagesWinOverTheAppsRoutes
//   - test_the_edge_serves_an_apps_windows_downloads_from_its_own_copy ->
//     TestTheEdgeServesAnAppsWindowsDownloadsFromItsOwnCopy

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/BigSkillIssue/Code-Agent/forge-web/go/hostworker"
	"github.com/BigSkillIssue/Code-Agent/forge-web/go/wire/host"
)

// readVectors decodes contracts/vectors/<name>.
func readVectors(t *testing.T, name string, into any) {
	t.Helper()
	data, err := os.ReadFile(filepath.Join("..", "..", "contracts", "vectors", name))
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(data, into); err != nil {
		t.Fatalf("%s: %v", name, err)
	}
}

// caddyVectors is caddy.json.
type caddyVectors struct {
	Cases []struct {
		Why  string `json:"why"`
		Apps []struct {
			App         string           `json:"app"`
			Environment host.Environment `json:"environment"`
			Host        string           `json:"host"`
			Upstreams   []struct{ Route, Address string }
			Domains     []string `json:"domains"`
			Downloads   string   `json:"downloads"`
		} `json:"apps"`
		LegalBase string         `json:"legal_base"`
		AskPort   int            `json:"ask_port"`
		Config    map[string]any `json:"config"`
	} `json:"cases"`
	ProductBugs []struct {
		Bug       string  `json:"product_bug"`
		LegalBase string  `json:"legal_base"`
		Right     *string `json:"right"`
	} `json:"product_bugs"`
}

func TestTheConfigurationIsPythons(t *testing.T) {
	var vectors caddyVectors
	readVectors(t, "caddy.json", &vectors)
	if len(vectors.Cases) < 10 {
		t.Fatalf("%d cases in caddy.json", len(vectors.Cases))
	}
	for _, c := range vectors.Cases {
		var apps []hostworker.LiveApp
		for _, a := range c.Apps {
			app := hostworker.LiveApp{App: a.App, Environment: a.Environment, Host: a.Host, Domains: a.Domains, Downloads: a.Downloads}
			for _, u := range a.Upstreams {
				app.Upstreams = append(app.Upstreams, hostworker.Upstream{Route: u.Route, Address: u.Address})
			}
			apps = append(apps, app)
		}
		if got := configOf(t, apps, c.LegalBase, c.AskPort); !reflect.DeepEqual(got, c.Config) {
			g, _ := json.MarshalIndent(got, "", " ")
			w, _ := json.MarshalIndent(c.Config, "", " ")
			t.Errorf("%s:\n%s\nwant\n%s", c.Why, g, w)
		}
	}
}

// legalProxy is the legal pages' reverse proxy with this legal base.
func legalProxy(t *testing.T, legal string) any {
	t.Helper()
	config := configOf(t, []hostworker.LiveApp{liveApp("shop")}, legal, hostworker.AskPort)
	return dig(t, subroutes(t, config, "shop."+edgeDomain)[0], "handle", 0)
}

// TestLegalBasesPythonGotWrong (decision 8): a port for IPv6 too, and no user info.
func TestLegalBasesPythonGotWrong(t *testing.T) {
	var vectors caddyVectors
	readVectors(t, "caddy.json", &vectors)
	for _, bug := range vectors.ProductBugs {
		if bug.Right == nil {
			refusedLegalBase(t, bug.LegalBase)
		} else if got := dig(t, legalProxy(t, bug.LegalBase), "upstreams", 0, "dial"); got != *bug.Right {
			t.Errorf("%s: dial = %v, want %s", bug.LegalBase, got, *bug.Right)
		}
	}
	proxy := legalProxy(t, "http://[2001:db8::1]:8080/legal")
	if dial, name := dig(t, proxy, "upstreams", 0, "dial"), dig(t, proxy, "headers", "request", "set", "Host", 0); dial != "[2001:db8::1]:8080" || name != dial {
		t.Errorf("IPv6 with a port: dial %v, Host %v", dial, name)
	}
}

func refusedLegalBase(t *testing.T, legal string) {
	t.Helper()
	if data, err := hostworker.CaddyConfig(nil, legal, hostworker.AskPort); err == nil || data != nil {
		t.Errorf("CaddyConfig takes the legal base %q", legal)
	} else if strings.Contains(err.Error(), "s3cret") {
		t.Errorf("the refusal shows the password: %v", err)
	}
	if e, err := hostworker.NewEdge(fixedSource(), edgeDomain, legal); err == nil || e != nil {
		t.Errorf("NewEdge takes the legal base %q", legal)
	} else if strings.Contains(err.Error(), "s3cret") {
		t.Errorf("the refusal shows the password: %v", err)
	}
}

func TestOnlyAPlainWebAddressIsALegalBase(t *testing.T) {
	for _, legal := range []string{
		"", "forge.example.com/legal", "//forge.example.com/legal", "ftp://forge.example.com/legal",
		"unix:///run/x.sock", "https:///legal", "https://admin:s3cret@forge.example.com/legal",
		"https://forge.example.com/{env.SECRET}", "https://{env.SECRET}/legal", "https://forge.example.com/legal}",
		"https://forge.example.com/le gal", "https://forge.example.com/legal\n", "https://forge.example.com:x/legal",
	} {
		refusedLegalBase(t, legal)
	}
}

func TestOnlyADomainIsAnAppsDomain(t *testing.T) {
	for _, bad := range []string{"", ".", "apps.example{x}", "apps example", "apps.example\n", "apps/example", "*",
		"*.example", "apps..example", "apps.example:443", "apps#example", "apps;example"} {
		if _, err := hostworker.NewEdge(fixedSource(), bad, edgeLegal); err == nil {
			t.Errorf("NewEdge takes the apps domain %q", bad)
		}
	}
	for _, good := range []string{"apps.example", "Apps.Example.", "test"} {
		if _, err := hostworker.NewEdge(fixedSource(), good, edgeLegal); err != nil {
			t.Errorf("NewEdge(%q) = %v", good, err)
		}
	}
}

func TestTheEdgesLegalPagesWinOverTheAppsRoutes(t *testing.T) {
	app := liveApp("shop")
	app.Upstreams = []hostworker.Upstream{{Route: "/api", Address: "10.88.1.2:8000"}, {Route: "/", Address: "10.88.1.3:8080"}}
	config := configOf(t, []hostworker.LiveApp{app}, edgeLegal, 47201)
	routes := subroutes(t, config, "shop.apps.example")
	if len(routes) != 5 {
		t.Fatalf("%d routes, want legal, files, reserved, api and web", len(routes))
	}
	paths := []string{"/impressum /datenschutz /melden /downloads", "/downloads/windows/*", "/downloads/*", "/api /api/*", "/*"}
	for i, route := range routes {
		var got []string
		for _, p := range dig(t, route, "match", 0, "path").([]any) {
			got = append(got, p.(string))
		}
		if strings.Join(got, " ") != paths[i] || dig(t, route, "terminal") != true {
			t.Errorf("route %d = %v, terminal %v; want %s", i, got, dig(t, route, "terminal"), paths[i])
		}
	}
	// An app with no Windows downloads gets nothing under /downloads, not even its own pages.
	missing := []any{map[string]any{"handler": "static_response", "status_code": 404.0}}
	for _, i := range []int{1, 2} {
		if got := dig(t, routes[i], "handle"); !reflect.DeepEqual(got, missing) {
			t.Errorf("%s = %v, want 404", paths[i], got)
		}
	}
	proxy := dig(t, routes[0], "handle", 0)
	for _, want := range []struct {
		value any
		path  []any
	}{
		{"forge.example.com:443", []any{"upstreams", 0, "dial"}},
		{map[string]any{}, []any{"transport", "tls"}},
		{"/legal/shop{http.request.uri.path}", []any{"rewrite", "uri"}},
		{"forge.example.com", []any{"headers", "request", "set", "Host", 0}},
		{"shop", []any{"headers", "request", "set", "X-Forge-App", 0}},
	} {
		if got := dig(t, proxy, want.path...); !reflect.DeepEqual(got, want.value) {
			t.Errorf("legal %v = %v, want %v", want.path, got, want.value)
		}
	}
	if got := dig(t, routes[3], "handle", 0, "upstreams", 0, "dial"); got != "10.88.1.2:8000" {
		t.Errorf("/api goes to %v", got)
	}
	if got := dig(t, config, "apps", "tls", "automation", "on_demand", "permission", "endpoint"); got != "http://127.0.0.1:47201/ask" {
		t.Errorf("the TLS question goes to %v", got)
	}
	if got := dig(t, config, "admin", "listen"); got != "127.0.0.1:2019" {
		t.Errorf("Caddy's admin API listens on %v", got)
	}
}

func TestTheEdgeServesAnAppsWindowsDownloadsFromItsOwnCopy(t *testing.T) {
	app := liveApp("shop")
	app.Downloads = "/var/lib/caddy/forge-downloads/shop/windows"
	files := subroutes(t, configOf(t, []hostworker.LiveApp{app}, edgeLegal, hostworker.AskPort), "shop.apps.example")[1]
	want := []any{
		map[string]any{"handler": "rewrite", "strip_path_prefix": "/downloads/windows"},
		map[string]any{"handler": "headers", "response": map[string]any{"set": map[string]any{"Cache-Control": []any{"no-cache"}}}},
		map[string]any{"handler": "file_server", "hide": []any{".files.json"}, "root": app.Downloads},
	}
	if got := dig(t, files, "handle"); !reflect.DeepEqual(got, want) {
		t.Errorf("files = %v, want %v", got, want)
	}
}

// TestNothingOfAnAppBreaksIntoTheConfiguration: {...} is a Caddy placeholder also inside JSON strings, a "*"
// matches every host or path, and an address decides where Caddy connects. The renderer checks on its own,
// whatever the wire types let through.
func TestNothingOfAnAppBreaksIntoTheConfiguration(t *testing.T) {
	good := liveApp("shop", ownDomain)
	configOf(t, []hostworker.LiveApp{good}, edgeLegal, hostworker.AskPort) // it is taken as it is
	fields := map[string]func(a *hostworker.LiveApp, v string){
		"app":    func(a *hostworker.LiveApp, v string) { a.App = v },
		"host":   func(a *hostworker.LiveApp, v string) { a.Host = v },
		"domain": func(a *hostworker.LiveApp, v string) { a.Domains = []string{ownDomain, v} },
		"route": func(a *hostworker.LiveApp, v string) {
			a.Upstreams = []hostworker.Upstream{{Route: v, Address: "10.88.1.3:80"}}
		},
		"address": func(a *hostworker.LiveApp, v string) { a.Upstreams = []hostworker.Upstream{{Route: "/", Address: v}} },
	}
	start := map[string]string{"app": "shop", "host": "shop.apps.example", "domain": "shop.example.org", "route": "/api", "address": "10.88.1.3:80"}
	bad := map[string][]string{
		"app":     {"", "Shop", "../shop", "shop/x", "shop.x", strings.Repeat("a", 41)},
		"host":    {"", "*", "*.apps.example", "shop.apps.example/x", "shop.apps.example:80", "shop..example"},
		"domain":  {"", "*", "*.example.org", "shop.example.org/evil", "shop..example.org", "localhost"},
		"route":   {"", "api", "*", "/*", "/a/*", "/a?b", "/a%2f", "/a.b"},
		"address": {"", "10.88.1.3", ":80", "10.88.1.3:", "10.88.1.3:0x50", "10.88.1.3:70000", "localhost:80", "unix//run/docker.sock", "10.88.1.3:80-90", "[fe80::1%eth0]:80", "10.88.1.3/80"},
	}
	for field, set := range fields {
		values := bad[field]
		for _, piece := range []string{"{env.SECRET}", "{", "}", "\n", "\r\n", "#", ";", " ", "\t", "\x00", "\u00a0", "\u2028", "\"", "\\"} {
			values = append(values, start[field]+piece, piece+start[field])
		}
		for _, value := range values {
			app := liveApp("shop", ownDomain)
			set(&app, value)
			data, err := hostworker.CaddyConfig([]hostworker.LiveApp{liveApp("blog"), app}, edgeLegal, hostworker.AskPort)
			if err == nil || data != nil {
				t.Errorf("%s %q is taken", field, value)
			} else if strings.ContainsAny(err.Error(), "\r\n") {
				t.Errorf("%s %q: the refusal has a line break: %q", field, value, err)
			}
		}
	}
	for _, folder := range []string{"/srv/{env.SECRET}", "/srv/}", "/srv/a\nb", "/srv/a\x00b"} {
		app := liveApp("shop")
		app.Downloads = folder
		if _, err := hostworker.CaddyConfig([]hostworker.LiveApp{app}, edgeLegal, hostworker.AskPort); err == nil {
			t.Errorf("the downloads folder %q is taken", folder)
		}
	}
}
