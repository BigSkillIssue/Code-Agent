package main

// `run` with the edge and the mesh (forge_hostworker/cli.py serve): what serve.go wires together. The edge and
// the mesh have their own tests in hostworker; here a real client, runner, edge and mesh node run against
// small stand-ins of Forge Web, Caddy, docker and WireGuard.

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/BigSkillIssue/Code-Agent/forge-web/go/hostworker"
)

const (
	edgeShop    = "shop.staging.apps.example"
	stopShopJob = `{"id": "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa", "kind": "stop", "app": "shop", "environment": "staging", "timeout_s": 30}`
	shopPlanRaw = `{"app": "shop", "environment": "staging", "release": 1, "services": [{"name": "web", "runtime": "static",
		"image": "runtime/static:1", "root": "web", "port": 8080, "route": "/"}]}`
)

// edgeWorld is everything around a worker with an edge: Forge Web (with one job, once asked for), Caddy, docker
// and WireGuard.
type edgeWorld struct {
	web, caddy *httptest.Server

	mu       sync.Mutex
	job      string // what the next poll hands out, once
	results  []map[string]any
	loads    []map[string]any
	asked    []string // Forge Web's paths
	stopped  bool     // docker stopped the app
	commands []string
}

func newEdgeWorld(t *testing.T) *edgeWorld {
	t.Helper()
	w := &edgeWorld{}
	w.web = httptest.NewServer(http.HandlerFunc(w.serveWeb))
	w.caddy = httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		var config map[string]any
		_ = json.NewDecoder(r.Body).Decode(&config)
		w.mu.Lock()
		defer w.mu.Unlock()
		w.loads = append(w.loads, config)
	}))
	t.Cleanup(w.web.Close)
	t.Cleanup(w.caddy.Close)
	return w
}

func (w *edgeWorld) serveWeb(out http.ResponseWriter, r *http.Request) {
	w.mu.Lock()
	w.asked = append(w.asked, r.URL.Path)
	job := w.job
	if r.URL.Path == "/api/host/poll" {
		w.job = ""
	}
	w.mu.Unlock()
	out.Header().Set("Content-Type", "application/json")
	switch {
	case r.URL.Path == "/api/host/poll":
		if job == "" {
			job = "null"
			time.Sleep(10 * time.Millisecond)
		}
		_, _ = fmt.Fprintf(out, `{"job": %s, "roles": ["apps"], "mesh_revision": 5}`, job)
	case r.URL.Path == "/api/host/mesh":
		_, _ = io.WriteString(out, `{"revision": 5, "address": "10.90.0.2", "peers": [], "rules": []}`)
	case r.URL.Path == "/api/host/downloads":
		_, _ = io.WriteString(out, `{"apps": []}`)
	case strings.HasSuffix(r.URL.Path, "/result"):
		var result map[string]any
		_ = json.NewDecoder(r.Body).Decode(&result)
		w.mu.Lock()
		w.results = append(w.results, result)
		w.mu.Unlock()
		_, _ = io.WriteString(out, `{}`)
	case r.URL.Path == "/api/host/metrics":
		_, _ = io.WriteString(out, `{"kept": 0}`)
	default:
		out.WriteHeader(http.StatusNotFound)
	}
}

// Run is docker with one app's container.
func (w *edgeWorld) Run(_ context.Context, args ...string) (hostworker.DockerResult, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	switch {
	case args[0] == "info" && slices.ContainsFunc(args, func(a string) bool { return strings.Contains(a, "Runtimes") }):
		return hostworker.DockerResult{Out: `{"runc": {}, "runsc": {}}`}, nil
	case args[0] == "info":
		return hostworker.DockerResult{Out: `["name=seccomp,profile=builtin"]`}, nil
	case args[0] == "container":
		return hostworker.DockerResult{Out: fmt.Sprint(!w.stopped)}, nil
	case args[0] == "inspect":
		return hostworker.DockerResult{Out: "10.88.1.2\n"}, nil
	case args[0] == "ps" && slices.Contains(args, "-q"):
		return hostworker.DockerResult{Out: "c0ffee\n"}, nil
	case args[0] == "stop":
		w.stopped = true
	}
	return hostworker.DockerResult{}, nil
}

func (w *edgeWorld) RunOut(ctx context.Context, _ io.Writer, args ...string) (hostworker.DockerResult, error) {
	return w.Run(ctx, args...)
}

// command is iptables, wg and wg-quick.
func (w *edgeWorld) command(_ context.Context, argv []string, _ string) (int, string) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.commands = append(w.commands, strings.Join(argv, " "))
	if argv[0] == "wg" && argv[1] == "show" { // the interface is not up yet
		return 1, ""
	}
	return 0, ""
}

// hosts are the hosts of Caddy's newest configuration, joined; "none yet" before the first.
func (w *edgeWorld) hosts() string {
	w.mu.Lock()
	defer w.mu.Unlock()
	if len(w.loads) == 0 {
		return "none yet"
	}
	return strings.Join(hostNames(w.loads[len(w.loads)-1]), " ")
}

// hostNames are every "host" matcher in a configuration.
func hostNames(v any) []string {
	var found []string
	switch v := v.(type) {
	case map[string]any:
		for key, inner := range v {
			if list, ok := inner.([]any); ok && key == "host" {
				for _, name := range list {
					found = append(found, fmt.Sprint(name))
				}
				continue
			}
			found = append(found, hostNames(inner)...)
		}
	case []any:
		for _, inner := range v {
			found = append(found, hostNames(inner)...)
		}
	}
	return found
}

// askURL is where the newest configuration sends Caddy's TLS question.
func (w *edgeWorld) askURL(t *testing.T) string {
	t.Helper()
	w.mu.Lock()
	defer w.mu.Unlock()
	var config struct {
		Apps struct {
			TLS struct {
				Automation struct {
					OnDemand struct {
						Permission struct{ Endpoint string } `json:"permission"`
					} `json:"on_demand"`
				} `json:"automation"`
			} `json:"tls"`
		} `json:"apps"`
	}
	raw, _ := json.Marshal(w.loads[len(w.loads)-1])
	if err := json.Unmarshal(raw, &config); err != nil {
		t.Fatal(err)
	}
	return config.Apps.TLS.Automation.OnDemand.Permission.Endpoint
}

func askedFor(t *testing.T, endpoint, name string) int {
	t.Helper()
	resp, err := http.Get(endpoint + "?domain=" + url.QueryEscape(name))
	if err != nil {
		t.Fatalf("the TLS question: %v", err)
	}
	resp.Body.Close()
	return resp.StatusCode
}

// soon waits up to 10 s for a condition.
func soon(t *testing.T, what string, cond func() bool) {
	t.Helper()
	for end := time.Now().Add(10 * time.Second); !cond(); time.Sleep(5 * time.Millisecond) {
		if time.Now().After(end) {
			t.Fatalf("%s: not within 10 s", what)
		}
	}
}

// edgeEnv is an env in this world and a data folder with a live app and a WireGuard key; args are the options
// of `run`, every path a temporary one.
func edgeEnv(t *testing.T, w *edgeWorld) (e env, cancel context.CancelFunc, dir string, args []string) {
	t.Helper()
	e, cancel = testEnv(t, nil)
	data := readyData(t, "fhw_"+hostID+"_x")
	dir = t.TempDir()
	for name, text := range map[string]string{
		filepath.Join(data, "wg.key"):                                                    base64.StdEncoding.EncodeToString(bytes.Repeat([]byte{7}, 32)) + "\n",
		filepath.Join(data, "apps", "shop-staging", "state.json"):                        `{"live": 1, "previous": null}`,
		filepath.Join(data, "apps", "shop-staging", "plans", "1.json"):                   shopPlanRaw,
		filepath.Join(dir, "caddy", "certificates", "acme", "old.apps.example", "x.key"): "key",
	} {
		if err := os.MkdirAll(filepath.Dir(name), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(name, []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	e.host = func(_, data string) (hostworker.Preflight, hostworker.Runner) {
		return nil, hostworker.NewHostRunner(w, data)
	}
	e.command, e.caddyAdmin = w.command, w.caddy.URL
	return e, cancel, dir, []string{"run", "--server", w.web.URL, "--data", data, "--caddy-data", filepath.Join(dir, "caddy"),
		"--downloads", filepath.Join(dir, "downloads"), "--wg-config", filepath.Join(dir, "wireguard", "forge0.conf")}
}

func TestRunKeepsCaddyAndTheMeshInStep(t *testing.T) {
	w := newEdgeWorld(t)
	e, cancel, dir, args := edgeEnv(t, w)
	args = append(args, "--apps-domain", "apps.example", "--legal-base", "https://forge.example.com/legal")
	done := make(chan int, 1)
	var stderr bytes.Buffer
	go func() { done <- runIn(e, args, &bytes.Buffer{}, &stderr) }()

	soon(t, "the live app in Caddy", func() bool { return w.hosts() == edgeShop }) // at the start, without a job
	endpoint := w.askURL(t)
	if !strings.HasPrefix(endpoint, "http://127.0.0.1:") || !strings.HasSuffix(endpoint, "/ask") {
		t.Errorf("Caddy asks %q", endpoint)
	}
	soon(t, "the app's certificate", func() bool { return askedFor(t, endpoint, edgeShop) == 200 })
	if got := askedFor(t, endpoint, "evil.example"); got != 404 {
		t.Errorf("another host = %d", got)
	}
	soon(t, "the deleted app's certificate", func() bool {
		_, err := os.Stat(filepath.Join(dir, "caddy", "certificates", "acme", "old.apps.example"))
		return os.IsNotExist(err)
	})
	config := filepath.Join(dir, "wireguard", "forge0.conf")
	soon(t, "the interface", func() bool {
		w.mu.Lock()
		defer w.mu.Unlock()
		return slices.Contains(w.commands, "wg-quick up "+config)
	})
	posixMode(t, config, 0o600)

	w.mu.Lock()
	w.job = stopShopJob
	w.mu.Unlock()
	soon(t, "the stopped app out of Caddy", func() bool { return w.hosts() == "" }) // by OnChange, long before the next tick
	soon(t, "the job's result", func() bool { w.mu.Lock(); defer w.mu.Unlock(); return len(w.results) == 1 })
	if got := askedFor(t, endpoint, edgeShop); got != 404 {
		t.Errorf("a stopped app's host = %d", got)
	}
	cancel()
	select {
	case code := <-done:
		if code != 0 || w.results[0]["ok"] != true {
			t.Errorf("run = exit %d, result %v, stderr %q", code, w.results[0], stderr.String())
		}
	case <-time.After(10 * time.Second):
		t.Fatal("run did not stop within 10 s of the stop")
	}
	w.mu.Lock() // a request the worker gave up may still be written down
	asked := slices.Clone(w.asked)
	w.mu.Unlock()
	if !slices.Contains(asked, "/api/host/downloads") {
		t.Error("the downloads were not asked for")
	}
	if strings.Contains(stderr.String(), "no edge yet") {
		t.Errorf("stderr = %q", stderr.String())
	}
	address := strings.TrimSuffix(strings.TrimPrefix(endpoint, "http://"), "/ask")
	if conn, err := net.DialTimeout("tcp", address, time.Second); err == nil {
		conn.Close()
		t.Error("the port for Caddy's question is still open")
	}
}

// TestWithoutAnAppsDomainThereIsNoEdge: a database or storage node has no Caddy, but it has the mesh.
func TestWithoutAnAppsDomainThereIsNoEdge(t *testing.T) {
	w := newEdgeWorld(t)
	e, cancel, _, args := edgeEnv(t, w)
	w.job = stopShopJob
	done := make(chan int, 1)
	go func() { done <- runIn(e, args, &bytes.Buffer{}, &bytes.Buffer{}) }()
	soon(t, "the job's result", func() bool { w.mu.Lock(); defer w.mu.Unlock(); return len(w.results) == 1 && len(w.commands) > 0 })
	cancel()
	code := <-done
	w.mu.Lock() // a request the worker gave up may still be written down
	defer w.mu.Unlock()
	if code != 0 || len(w.loads) != 0 || slices.Contains(w.asked, "/api/host/downloads") {
		t.Errorf("run = exit %d, %d loads, asked for %v", code, len(w.loads), w.asked)
	}
}

// TestRunRefusesBadEdgeOptionsBeforeItPolls: root writes and runs with them.
func TestRunRefusesBadEdgeOptionsBeforeItPolls(t *testing.T) {
	busy, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer busy.Close()
	edge := []string{"--apps-domain", "apps.example", "--legal-base", "https://forge.example.com/legal"}
	for name, extra := range map[string][]string{
		"a relative --wg-config":           {"--wg-config", "forge0.conf"},
		"another interface":                {"--wg-config", filepath.Join(t.TempDir(), "wg0.conf")},
		"a placeholder in the apps domain": {"--apps-domain", "{env.X}", "--legal-base", "https://f.example/legal"},
		"no apps domain in it":             {"--apps-domain", ".", "--legal-base", "https://f.example/legal"},
		"a legal base without https":       {"--apps-domain", "apps.example", "--legal-base", "f.example/legal"},
		"a user name in the legal base":    {"--apps-domain", "apps.example", "--legal-base", "https://a:s3cret@f.example/legal"},
		"the port for questions in use":    edge,
	} {
		w := newEdgeWorld(t)
		e, _, _, args := edgeEnv(t, w)
		if name == "the port for questions in use" {
			e.askAddr = busy.Addr().String()
		}
		// A worker that serves anyway must not hang the test.
		ctx, cancel := context.WithTimeout(e.ctx, 10*time.Second)
		e.ctx = ctx
		code, _, stderr := call(e, append(args, extra...)...)
		cancel()
		if code != 2 || !strings.HasPrefix(stderr, "error: ") || strings.Contains(stderr, "s3cret") {
			t.Errorf("%s = exit %d, stderr %q; want 2 and a reason", name, code, stderr)
		}
		if slices.Contains(w.asked, "/api/host/poll") || len(w.commands) != 0 {
			t.Errorf("%s: the worker polled, or ran %v", name, w.commands)
		}
	}
}

// TestCaddyBeingAwayDoesNotStopTheWorker: jobs run, and the edge tries again.
func TestCaddyBeingAwayDoesNotStopTheWorker(t *testing.T) {
	w := newEdgeWorld(t)
	e, cancel, _, args := edgeEnv(t, w)
	e.caddyAdmin = "http://127.0.0.1:0"
	w.job = stopShopJob
	args = append(args, "--apps-domain", "apps.example", "--legal-base", "https://forge.example.com/legal")
	done := make(chan int, 1)
	var stderr bytes.Buffer
	go func() { done <- runIn(e, args, &bytes.Buffer{}, &stderr) }()
	soon(t, "the job's result", func() bool { w.mu.Lock(); defer w.mu.Unlock(); return len(w.results) == 1 })
	cancel()
	if code := <-done; code != 0 || w.results[0]["ok"] != true || !strings.Contains(stderr.String(), "the edge could not reach Caddy: ") {
		t.Errorf("run = exit %d, result %v, stderr %q", code, w.results[0], stderr.String())
	}
}
