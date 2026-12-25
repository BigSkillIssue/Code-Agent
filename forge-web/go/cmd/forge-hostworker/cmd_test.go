package main

// The program forge-host-worker (forge_hostworker/cli.py): commands, exit codes, word-for-word errors, the
// token's sources, keygen, join, doctor and run. The texts say forge-host-worker (the orchestrator's
// decision 1); the stand-in servers here are small httptest handlers, hostworker's own tests have the full one.
//
// Ported from tests/test_hostworker.py:
//   - test_the_command_line_needs_a_token_a_key_and_gvisor -> TestRunNeedsATokenAKeyAndPassesThePreflight
//     (the gVisor check is UW06's; here an injected Preflight fails with its text and hint, as require_runsc does)
// Ported from tests/test_host_join.py:
//   - test_the_worker_joins_against_the_real_router, the program's part -> TestJoinPrintsWhatComesNext
//   - test_a_refused_join_writes_no_token, the program's part -> TestJoinErrorsAreWordForWord
// Ported from tests/test_host_edge.py:
//   - test_the_edge_needs_both_its_options -> TestTheEdgeNeedsBothItsOptions
//   - test_doctor_names_every_missing_piece_with_its_fix, the exit code -> TestDoctorExitCodes
//   - test_the_firewall_command_prints_the_rules: in cmd_firewall_test.go (UW07a)
// The rest follows the port note, section 2 (--version, --slots, token order, keygen, .part clean-up).

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	fwcrypto "github.com/BigSkillIssue/Code-Agent/forge-web/go/crypto"
	"github.com/BigSkillIssue/Code-Agent/forge-web/go/hostworker"
)

const noToken = "error: no host token (it starts with fhw); make one in Forge Web's admin pages and put it " +
	"into --token-file or FORGE_HOST_TOKEN\n"

// testEnv is the real environment with nothing taken from the machine: no variables, a wg that fails the
// test when called, a large disk and a context the test ends.
func testEnv(t *testing.T, vars map[string]string) (env, context.CancelFunc) {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	e := osEnv()
	e.ctx = ctx
	e.getenv = func(name string) string { return vars[name] }
	e.hostChecks = nil // no iptables, no Caddy (UW07a)
	e.command = func(_ context.Context, argv []string, _ string) (int, string) {
		t.Errorf("command run: %v", argv)
		return 127, ""
	}
	e.caddyAdmin, e.askAddr = "http://127.0.0.1:0", "127.0.0.1:0"
	e.exec = func(_ context.Context, argv []string, _ string) (string, error) {
		t.Errorf("wg called: %v", argv)
		return "", errors.New("no wg in this test")
	}
	e.preflight = nil
	e.runner = hostworker.PlaceholderRunner{}
	e.host = nil        // no Docker: the preflight and runner above are used as they are (UW06a)
	e.checks = nil      // nor for doctor (UW06b, cmd_doctor_test.go)
	e.resolvConfs = nil // not this machine's name servers (cmd_dns_test.go)
	e.disk = func(string) (uint64, uint64, error) { return 100 << 30, 200 << 30, nil }
	return e, cancel
}

// call runs the program and returns its exit code, stdout and stderr.
func call(e env, args ...string) (int, string, string) {
	var stdout, stderr bytes.Buffer
	code := runIn(e, args, &stdout, &stderr)
	return code, stdout.String(), stderr.String()
}

func posixMode(t *testing.T, path string, want os.FileMode) {
	t.Helper()
	if runtime.GOOS == "windows" {
		return
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Errorf("stat %s: %v", path, err)
		return
	}
	if got := info.Mode().Perm(); got != want {
		t.Errorf("mode of %s = %o, want %o", path, got, want)
	}
}

func TestVersionNamesTheProgram(t *testing.T) {
	e, _ := testEnv(t, nil)
	code, out, _ := call(e, "--version")
	if code != 0 || out != "forge-host-worker 0.0.0-dev\n" {
		t.Errorf("--version = %d, %q; want 0 and forge-host-worker 0.0.0-dev", code, out)
	}
	if progName != "forge-host-worker" {
		t.Errorf("progName = %q", progName)
	}
}

func TestCommandsAndExitCodes(t *testing.T) {
	e, _ := testEnv(t, nil)
	data := t.TempDir()
	cases := []struct {
		args []string
		want int
	}{
		{nil, 2},                // a command is required
		{[]string{"nope"}, 2},   // an unknown command
		{[]string{"--help"}, 0}, // help is no error
		{[]string{"run", "--help"}, 0},
		{[]string{"join", "--help"}, 0},
		{[]string{"keygen"}, 2},                               // --data is required
		{[]string{"run", "--data", data}, 2},                  // --server is required
		{[]string{"run", "--server", "https://f.example"}, 2}, // --data is required
		{[]string{"join", "--server", "https://f.example", "--data", data}, 2}, // --code is required
		{[]string{"run", "--server", "https://f.example", "--data", data, "--slots", "x"}, 2},
		{[]string{"run", "--server", "https://f.example", "--data", data, "--blob-quota-gb", "x"}, 2},
		{[]string{"keygen", "--data", data, "--nope"}, 2},
	}
	for _, tc := range cases {
		if code, _, _ := call(e, tc.args...); code != tc.want {
			t.Errorf("%v = exit %d, want %d", tc.args, code, tc.want)
		}
	}
}

// TestSlotsAreOneToEight: the server refuses free_slots above 8 and below 1.
func TestSlotsAreOneToEight(t *testing.T) {
	data := readyData(t, "fhw_"+hostID+"_x")
	polls := pollCounter(t)
	e, _ := testEnv(t, nil)
	for _, slots := range []string{"0", "9", "-1"} {
		code, _, stderr := call(e, "run", "--server", polls.url, "--data", data, "--slots", slots)
		if code != 2 || stderr == "" {
			t.Errorf("--slots %s = exit %d, stderr %q; want 2 and a reason", slots, code, stderr)
		}
	}
	if polls.count() != 0 {
		t.Errorf("%d polls with bad slots, want none", polls.count())
	}
}

func TestTheEdgeNeedsBothItsOptions(t *testing.T) {
	data := readyData(t, "fhw_"+hostID+"_x")
	e, _ := testEnv(t, nil)
	for _, extra := range [][]string{{"--apps-domain", "apps.example"}, {"--legal-base", "https://f.example/legal"}} {
		args := append([]string{"run", "--server", "https://f.example", "--data", data}, extra...)
		if code, _, _ := call(e, args...); code != 2 {
			t.Errorf("%v = exit %d, want 2", extra, code)
		}
	}
}

func TestKeygenMakesTheKeyOnce(t *testing.T) {
	e, _ := testEnv(t, nil)
	data := filepath.Join(t.TempDir(), "data")
	path := filepath.Join(data, "host.key")
	code, out, stderr := call(e, "keygen", "--data", data)
	if code != 0 {
		t.Fatalf("keygen = exit %d, stderr %q", code, stderr)
	}
	raw, err := os.ReadFile(path)
	if err != nil || len(raw) != 32 {
		t.Fatalf("host.key = %d bytes, %v; want 32", len(raw), err)
	}
	pub, err := fwcrypto.PublicKey([32]byte(raw))
	if err != nil {
		t.Fatal(err)
	}
	b64 := base64.StdEncoding.EncodeToString(pub[:])
	if want := "made " + path + "; register this public key in Forge Web: " + b64 + "\n"; out != want {
		t.Errorf("keygen printed %q, want %q", out, want)
	}
	posixMode(t, path, 0o600)
	code, out, _ = call(e, "keygen", "--data", data)
	if want := path + " exists; its public key: " + b64 + "\n"; code != 0 || out != want {
		t.Errorf("second keygen = %d, %q; want 0 and %q", code, out, want)
	}
	if again, _ := os.ReadFile(path); !bytes.Equal(again, raw) {
		t.Errorf("the second keygen changed the key")
	}
}

const hostID = "0123456789abcdef"

// readyData is a data folder with a host key and, unless token is "", a token file.
func readyData(t *testing.T, token string) string {
	t.Helper()
	data := t.TempDir()
	key, err := fwcrypto.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(data, "host.key"), key[:], 0o600); err != nil {
		t.Fatal(err)
	}
	if token != "" {
		if err := os.WriteFile(filepath.Join(data, "token"), []byte(token+"\n"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	return data
}

// pollServer is a Forge Web that answers every poll with no job for a storage node and remembers the tokens
// it was polled with.
type pollServer struct {
	url    string
	mu     sync.Mutex
	tokens []string
	polled chan struct{}
}

func pollCounter(t *testing.T) *pollServer {
	t.Helper()
	p := &pollServer{polled: make(chan struct{}, 1)}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/api/host/poll":
			p.mu.Lock()
			p.tokens = append(p.tokens, strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer "))
			p.mu.Unlock()
			select {
			case p.polled <- struct{}{}:
			default:
			}
			time.Sleep(10 * time.Millisecond)
			_ = json.NewEncoder(w).Encode(map[string]any{"job": nil, "roles": []string{"storage"}, "mesh_revision": 0})
		case "/api/host/metrics":
			_ = json.NewEncoder(w).Encode(map[string]any{"kept": 0})
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	t.Cleanup(srv.Close)
	p.url = srv.URL
	return p
}

func (p *pollServer) count() int {
	p.mu.Lock()
	defer p.mu.Unlock()
	return len(p.tokens)
}

// serveOnce runs `run` until the first poll, then stops it as SIGTERM would; it returns the exit code, the
// stderr and the token the server saw.
func serveOnce(t *testing.T, vars map[string]string, args ...string) (int, string, string) {
	t.Helper()
	p := pollCounter(t)
	e, cancel := testEnv(t, vars)
	done := make(chan struct{})
	var code int
	var stderr bytes.Buffer
	go func() {
		defer close(done)
		code = runIn(e, append([]string{"run", "--server", p.url}, args...), &bytes.Buffer{}, &stderr)
	}()
	select {
	case <-p.polled:
	case <-done:
		return code, stderr.String(), ""
	case <-time.After(10 * time.Second):
		t.Fatal("run did not poll within 10 s")
	}
	cancel()
	select {
	case <-done:
	case <-time.After(10 * time.Second):
		t.Fatal("run did not stop within 10 s of the stop")
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	return code, stderr.String(), p.tokens[0]
}

// TestRunNeedsATokenAKeyAndPassesThePreflight ports test_the_command_line_needs_a_token_a_key_and_gvisor.
func TestRunNeedsATokenAKeyAndPassesThePreflight(t *testing.T) {
	e, _ := testEnv(t, nil)
	data := filepath.Join(t.TempDir(), "data")
	run := []string{"run", "--server", "https://forge.example", "--data", data}
	if code, out, stderr := call(e, run...); code != 2 || stderr != noToken || out != "" {
		t.Errorf("without a token = %d, %q; want 2 and %q", code, stderr, noToken)
	}
	if err := os.MkdirAll(data, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(data, "token"), []byte("fhw_abc_x\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	noKey := "error: no host key; run `forge-host-worker keygen --data ...` first\n"
	if code, _, stderr := call(e, run...); code != 2 || stderr != noKey {
		t.Errorf("without a key = %d, %q; want 2 and %q", code, stderr, noKey)
	}
	if code, out, _ := call(e, "keygen", "--data", data); code != 0 || !strings.Contains(out, "register this public key") {
		t.Fatalf("keygen = %d, %q", code, out)
	}
	posixMode(t, filepath.Join(data, "host.key"), 0o600)
	polls := pollCounter(t)
	e.preflight = func(context.Context) error {
		return hinted{"gVisor (runsc) is not a Docker runtime", "install gVisor: runsc install, then restart Docker"}
	}
	code, _, stderr := call(e, "run", "--server", polls.url, "--data", data)
	want := "error: gVisor (runsc) is not a Docker runtime\nhint: install gVisor: runsc install, then restart Docker\n"
	if code != 2 || stderr != want {
		t.Errorf("a failed preflight = %d, %q; want 2 and %q", code, stderr, want)
	}
	if polls.count() != 0 {
		t.Errorf("the worker polled after a failed preflight")
	}
	e.preflight = func(context.Context) error { return errors.New("docker is not running") }
	if code, _, stderr := call(e, "run", "--server", polls.url, "--data", data); code != 2 ||
		stderr != "error: docker is not running\n" {
		t.Errorf("a preflight error without a hint = %d, %q", code, stderr)
	}
}

// hinted is an error with a hint, as docker.HostError is.
type hinted struct{ text, hint string }

func (h hinted) Error() string { return h.text }
func (h hinted) Hint() string  { return h.hint }

// TestTheTokenMustStartWithFhw: Go checks the whole prefix "fhw_" (decision 4), with the same text.
func TestTheTokenMustStartWithFhw(t *testing.T) {
	for _, token := range []string{"fhwabc", "fjn_abc", "FHW_abc", "token"} {
		data := readyData(t, token)
		e, _ := testEnv(t, nil)
		if code, _, stderr := call(e, "run", "--server", "https://f.example", "--data", data); code != 2 || stderr != noToken {
			t.Errorf("token %q = %d, %q; want 2 and no host token", token, code, stderr)
		}
	}
}

// TestTheTokenFileComesBeforeTheEnvironment: --token-file or DATA/token, then FORGE_HOST_TOKEN.
func TestTheTokenFileComesBeforeTheEnvironment(t *testing.T) {
	fromFile, fromEnv := "fhw_"+hostID+"_file", "fhw_"+hostID+"_env"
	vars := map[string]string{"FORGE_HOST_TOKEN": fromEnv}

	code, stderr, seen := serveOnce(t, vars, "--data", readyData(t, fromFile), "--slots", "1")
	if code != 0 || seen != fromFile {
		t.Errorf("token file and environment = exit %d, token %q (stderr %q); want 0 and the file's", code, seen, stderr)
	}
	code, stderr, seen = serveOnce(t, vars, "--data", readyData(t, ""))
	if code != 0 || seen != fromEnv {
		t.Errorf("environment only = exit %d, token %q (stderr %q); want 0 and the environment's", code, seen, stderr)
	}
	code, stderr, seen = serveOnce(t, vars, "--data", readyData(t, "   "))
	if code != 0 || seen != fromEnv {
		t.Errorf("an empty token file = exit %d, token %q (stderr %q); want the environment's", code, seen, stderr)
	}
	other := filepath.Join(t.TempDir(), "elsewhere")
	if err := os.WriteFile(other, []byte("fhw_"+hostID+"_other\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	code, stderr, seen = serveOnce(t, vars, "--data", readyData(t, fromFile), "--token-file", other)
	if code != 0 || seen != "fhw_"+hostID+"_other" {
		t.Errorf("--token-file = exit %d, token %q (stderr %q); want its token", code, seen, stderr)
	}
}

// TestRunRemovesStaleBlobPartsAndStopsCleanly: a stop is exit 0 (systemd's Restart=on-failure relies on it).
func TestRunRemovesStaleBlobPartsAndStopsCleanly(t *testing.T) {
	data := readyData(t, "fhw_"+hostID+"_x")
	owner := filepath.Join(data, "blobs", "p-1")
	if err := os.MkdirAll(owner, 0o700); err != nil {
		t.Fatal(err)
	}
	part := filepath.Join(owner, strings.Repeat("a", 32)+".part")
	blob := filepath.Join(owner, strings.Repeat("b", 32))
	for _, f := range []string{part, blob} {
		if err := os.WriteFile(f, []byte("x"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	code, stderr, _ := serveOnce(t, nil, "--data", data, "--blob-quota-gb", "1.5")
	if code != 0 {
		t.Errorf("run stopped with exit %d (stderr %q), want 0", code, stderr)
	}
	if _, err := os.Stat(part); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("%s is still there", part)
	}
	if _, err := os.Stat(blob); err != nil {
		t.Errorf("the blob %s was removed: %v", blob, err)
	}
}

func TestDoctorExitCodes(t *testing.T) {
	e, _ := testEnv(t, nil)
	empty := filepath.Join(t.TempDir(), "empty")
	code, out, _ := call(e, "doctor", "--data", empty)
	if code != 1 {
		t.Errorf("doctor of an empty host = exit %d, want 1", code)
	}
	for _, line := range []string{"FAIL host key: no host key\n", "     fix: forge-host-worker keygen --data " + empty + "\n", "FAIL token: no host token\n"} {
		if !strings.Contains(out, line) {
			t.Errorf("doctor printed %q, want %q", out, line)
		}
	}
	ready := readyData(t, "fhw_"+hostID+"_x")
	code, out, _ = call(e, "doctor", "--data", ready)
	if code != 0 || !strings.Contains(out, "ok   host key: there is a host key\n") || !strings.HasSuffix(out, "\n") {
		t.Errorf("doctor of a ready host = %d, %q; want 0 and every check ok", code, out)
	}
	e.getenv = func(name string) string {
		if name == "FORGE_HOST_TOKEN" {
			return "fhw_from_env"
		}
		return ""
	}
	keyOnly := readyData(t, "")
	if code, out, _ := call(e, "doctor", "--data", keyOnly); code != 0 {
		t.Errorf("doctor with the token in the environment = %d, %q; want 0", code, out)
	}
}
