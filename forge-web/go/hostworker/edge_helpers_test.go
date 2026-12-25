package hostworker_test

// Helpers of the edge's tests: tests/test_host_edge.py's Caddy, hosts_in, subroutes, ask and
// edge_with_live_shop, and certificate() of tests/test_domains.py and test_hosting_gdpr.py.

import (
	"context"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/BigSkillIssue/Code-Agent/forge-web/go/hostworker"
	"github.com/BigSkillIssue/Code-Agent/forge-web/go/wire/host"
)

const (
	edgeDomain = "apps.example"
	edgeLegal  = "https://forge.example.com/legal"
	shopHost   = "shop.staging.apps.example"
	ownDomain  = "shop.example.org"
	acmeFolder = "acme-v02.api.letsencrypt.org-directory"
)

// fakeCaddy is Caddy's admin API: it remembers every configuration it was given.
type fakeCaddy struct {
	srv *httptest.Server

	mu       sync.Mutex
	away     bool   // it hangs up on every request
	status   int    // what /load answers (0: 200)
	text     string // the answer's body
	location string // the answer's Location
	hold     bool   // /load does not answer until the client gives up
	slow     time.Duration
	loaded   []map[string]any
	types    []string
	now, max int // loads at the same time, and the most there were
}

func newFakeCaddy(t *testing.T) *fakeCaddy {
	t.Helper()
	c := &fakeCaddy{}
	c.srv = httptest.NewServer(http.HandlerFunc(c.serve))
	t.Cleanup(c.srv.Close)
	return c
}

func (c *fakeCaddy) serve(w http.ResponseWriter, r *http.Request) {
	body, _ := io.ReadAll(r.Body)
	c.mu.Lock()
	c.now++
	c.max = max(c.max, c.now)
	away, status, text, location, hold, slow := c.away, c.status, c.text, c.location, c.hold, c.slow
	c.mu.Unlock()
	defer func() {
		c.mu.Lock()
		c.now--
		c.mu.Unlock()
	}()
	if away {
		panic(http.ErrAbortHandler)
	}
	if hold {
		<-r.Context().Done()
		return
	}
	time.Sleep(slow)
	if r.Method == http.MethodGet && r.URL.Path == "/config/" {
		_, _ = io.WriteString(w, "null\n")
		return
	}
	if r.Method != http.MethodPost || r.URL.Path != "/load" {
		w.WriteHeader(http.StatusNotFound)
		return
	}
	if status != 0 {
		if location != "" {
			w.Header().Set("Location", location)
		}
		w.WriteHeader(status)
		_, _ = io.WriteString(w, text)
		return
	}
	var config map[string]any
	if json.Unmarshal(body, &config) != nil {
		w.WriteHeader(http.StatusBadRequest)
		return
	}
	c.mu.Lock()
	c.loaded = append(c.loaded, config)
	c.types = append(c.types, r.Header.Get("Content-Type"))
	c.mu.Unlock()
}

func (c *fakeCaddy) set(change func(c *fakeCaddy)) {
	c.mu.Lock()
	defer c.mu.Unlock()
	change(c)
}

func (c *fakeCaddy) loads() []map[string]any {
	c.mu.Lock()
	defer c.mu.Unlock()
	return slices.Clone(c.loaded)
}

// last is the configuration Caddy has now.
func (c *fakeCaddy) last(t *testing.T) map[string]any {
	t.Helper()
	loads := c.loads()
	if len(loads) == 0 {
		t.Fatal("Caddy was given no configuration")
	}
	return loads[len(loads)-1]
}

// dig follows keys and list indexes into decoded JSON.
func dig(t *testing.T, v any, path ...any) any {
	t.Helper()
	for i, step := range path {
		switch key := step.(type) {
		case string:
			object, _ := v.(map[string]any)
			next, ok := object[key]
			if !ok {
				t.Fatalf("no %v (step %d of %v)", key, i, path)
			}
			v = next
		case int:
			list, _ := v.([]any)
			if key >= len(list) {
				t.Fatalf("no item %d (step %d of %v)", key, i, path)
			}
			v = list[key]
		}
	}
	return v
}

func edgeRoutes(t *testing.T, config map[string]any) []any {
	t.Helper()
	routes, ok := dig(t, config, "apps", "http", "servers", "apps", "routes").([]any)
	if !ok {
		t.Fatal("routes is not a list (null?)")
	}
	return routes
}

// hostsIn are the hosts a Caddy configuration serves.
func hostsIn(t *testing.T, config map[string]any) []string {
	t.Helper()
	hosts := []string{}
	for _, route := range edgeRoutes(t, config) {
		for _, name := range dig(t, route, "match", 0, "host").([]any) {
			hosts = append(hosts, name.(string))
		}
	}
	return hosts
}

// subroutes are the routes inside one host's route, in Caddy's order.
func subroutes(t *testing.T, config map[string]any, name string) []any {
	t.Helper()
	for _, route := range edgeRoutes(t, config) {
		if dig(t, route, "match", 0, "host", 0) == name {
			return dig(t, route, "handle", 1, "routes").([]any)
		}
	}
	t.Fatalf("%s is not served", name)
	return nil
}

// configOf is CaddyConfig, decoded.
func configOf(t *testing.T, apps []hostworker.LiveApp, legal string, port int) map[string]any {
	t.Helper()
	data, err := hostworker.CaddyConfig(apps, legal, port)
	if err != nil {
		t.Fatalf("CaddyConfig = %v", err)
	}
	var config map[string]any
	if err := json.Unmarshal(data, &config); err != nil {
		t.Fatalf("CaddyConfig wrote no JSON: %v", err)
	}
	return config
}

// sourceFunc is a LiveSource.
type sourceFunc func(ctx context.Context) ([]hostworker.LiveApp, error)

func (f sourceFunc) LiveApps(ctx context.Context) ([]hostworker.LiveApp, error) { return f(ctx) }

// liveApp is an app in production with one service at /.
func liveApp(name string, domains ...string) hostworker.LiveApp {
	return hostworker.LiveApp{App: name, Environment: host.Production, Host: name + "." + edgeDomain,
		Upstreams: []hostworker.Upstream{{Route: "/", Address: "10.88.1.3:8080"}}, Domains: domains}
}

func fixedSource(apps ...hostworker.LiveApp) sourceFunc {
	return func(context.Context) ([]hostworker.LiveApp, error) { return apps, nil }
}

// edgeOf is an edge on this source and Caddy with a data folder of its own and a readable log.
func edgeOf(t *testing.T, source hostworker.LiveSource, caddy *fakeCaddy) (*hostworker.Edge, *logs) {
	t.Helper()
	e, err := hostworker.NewEdge(source, edgeDomain, edgeLegal)
	if err != nil {
		t.Fatalf("NewEdge = %v", err)
	}
	out := &logs{}
	e.Admin, e.Data, e.Log = caddy.srv.URL, t.TempDir(), out.logger()
	return e, out
}

// edgeOnRunner is an edge on a runner, reloaded by its jobs; Caddy's storage is <dir>/caddy.
func edgeOnRunner(t *testing.T) (*hostworker.Edge, *hostworker.HostRunner, *dockerStandIn, *fakeCaddy, *logs) {
	t.Helper()
	dir, d, caddy := t.TempDir(), newDockerStandIn(), newFakeCaddy(t)
	runner := runnerFor(dir, d)
	e, out := edgeOf(t, &hostworker.LiveReleases{Runner: runner, AppsDomain: edgeDomain}, caddy)
	e.Data, e.Certificates = runner.Data, filepath.Join(dir, "caddy")
	runner.OnChange = e.Changed
	return e, runner, d, caddy, out
}

// releaseShop makes release 1 of shop live in staging.
func releaseShop(t *testing.T, r *hostworker.HostRunner) {
	t.Helper()
	okJob(t, r, deployJob(1, nil), tarball(t, filepath.Join(t.TempDir(), "s.tgz"), nil))
}

func okJob(t *testing.T, r *hostworker.HostRunner, job host.HostJob, source string) {
	t.Helper()
	if result := mustRun(t, r, job, source, nil); !result.OK {
		t.Fatalf("%s = %+v", job.Kind, result)
	}
}

func domainsJob(domains ...string) host.HostJob {
	job := shopJob(host.Domains, 0, nil)
	job.Domains = domains
	return job
}

// serveAsk answers Caddy's TLS questions until the returned stop, which also checks that it ends well.
func serveAsk(t *testing.T, e *hostworker.Edge) (base string, stop func()) {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- e.ServeAsk(ctx, l) }()
	stop = sync.OnceFunc(func() {
		cancel()
		select {
		case err := <-done:
			if err != nil {
				t.Errorf("ServeAsk = %v, want nil after a stop", err)
			}
		case <-time.After(10 * time.Second):
			t.Error("ServeAsk did not return within 10 s of the stop")
		}
	})
	t.Cleanup(stop)
	return "http://" + l.Addr().String(), stop
}

// askEdge is Caddy's TLS question; the status it gets.
func askEdge(t *testing.T, base, target, method string) int {
	t.Helper()
	req, err := http.NewRequest(method, base+target, nil)
	if err != nil {
		t.Fatal(err)
	}
	resp, err := http.DefaultTransport.RoundTrip(req) // follows no redirect
	if err != nil {
		t.Fatalf("%s %s: %v", method, target, err)
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(resp.Body)
	if len(body) != 0 || !resp.Close || (method != http.MethodHead && resp.ContentLength != 0) {
		t.Errorf("%s %s answered %q, length %d, close %v; want nothing, and close", method, target, body, resp.ContentLength, resp.Close)
	}
	return resp.StatusCode
}

// certificate is a host's certificate and key as Caddy stores them.
func certificate(t *testing.T, storage, name string) string {
	t.Helper()
	folder := filepath.Join(storage, "certificates", acmeFolder, name)
	writeTree(t, folder, map[string]string{name + ".key": "-----BEGIN EC PRIVATE KEY-----"})
	return folder
}

// writeTree writes files (slash paths) below dir.
func writeTree(t *testing.T, dir string, files map[string]string) {
	t.Helper()
	for name, text := range files {
		path := filepath.Join(dir, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
}

func isThere(path string) bool {
	_, err := os.Lstat(path)
	return err == nil
}

// numbered is a live app whose name carries n.
func numbered(n int) hostworker.LiveApp { return liveApp("a" + strconv.Itoa(n)) }

func numberOf(t *testing.T, name string) int {
	t.Helper()
	n, err := strconv.Atoi(strings.TrimSuffix(strings.TrimPrefix(name, "a"), "."+edgeDomain))
	if err != nil {
		t.Fatal(err)
	}
	return n
}
