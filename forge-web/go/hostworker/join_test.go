package hostworker_test

// Joining Forge Web with a one-time code (forge_hostworker/cli.py: join, ensure_key, wireguard_key,
// wg_command, private_file, read_token).
//
// Ported from tests/test_host_join.py (the server's codes, roles, rate limit and placement stay in Python):
//   - test_the_worker_joins_against_the_real_router, the worker's part (exit, token, wg.key, modes, wg calls,
//     what the server is sent, a second join refused) -> TestTheWorkerJoins and TestAJoinedHostDoesNotJoinAgain;
//     the program's output is in cmd/forge-hostworker/cmd_test.go
//   - test_a_refused_join_writes_no_token -> TestARefusedJoinWritesNoToken and TestAJoinCodeStartsWithFjn
//   - FakeWg -> fakeWG
// The other cases follow the port note, sections 2 and 4 (wg failures, the endpoint, no answer).

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	fwcrypto "github.com/BigSkillIssue/Code-Agent/forge-web/go/crypto"
	"github.com/BigSkillIssue/Code-Agent/forge-web/go/hostworker"
	"github.com/BigSkillIssue/Code-Agent/forge-web/go/wire/host"
)

// fakeWG is test_host_join.py's FakeWg: `wg genkey` and `wg pubkey` without WireGuard installed.
type fakeWG struct {
	t      *testing.T
	mu     sync.Mutex
	calls  [][]string
	genkey string // what genkey prints (default key32("private") + "\n")
	pubkey string // what pubkey prints (default key32("public") + "\n")
	fail   error  // returned for every call
}

func (w *fakeWG) exec(ctx context.Context, argv []string, stdin string) (string, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.calls = append(w.calls, append([]string(nil), argv...))
	if w.fail != nil {
		return "", w.fail
	}
	if slices.Equal(argv, []string{"wg", "genkey"}) {
		if w.genkey != "" {
			return w.genkey, nil
		}
		return key32("private") + "\n", nil
	}
	if !slices.Equal(argv, []string{"wg", "pubkey"}) || strings.TrimSpace(stdin) != key32("private") {
		w.t.Errorf("wg called with %v and stdin %q", argv, stdin)
	}
	if w.pubkey != "" {
		return w.pubkey, nil
	}
	return key32("public") + "\n", nil
}

func (w *fakeWG) called() [][]string {
	w.mu.Lock()
	defer w.mu.Unlock()
	return append([][]string(nil), w.calls...)
}

// joinStandIn is a stand-in that answers a join for gpu-1 with the roles apps and ai.
func joinStandIn(t *testing.T) *standIn {
	t.Helper()
	s := newStandIn(t, newKey(t))
	s.set(func(s *standIn) {
		s.join = &host.JoinAnswer{HostID: testHostID, Name: "gpu-1", Roles: []host.Role{host.RoleApps, host.RoleAI}, Token: testToken}
	})
	return s
}

func joinAPI(s *standIn) *hostworker.API {
	return &hostworker.API{Server: s.srv.URL, Version: testVersion, HTTP: s.srv.Client()}
}

func TestTheWorkerJoins(t *testing.T) {
	s := joinStandIn(t)
	data := filepath.Join(t.TempDir(), "node") // made by the join
	wg := &fakeWG{t: t}
	answer, err := hostworker.Join(context.Background(), hostworker.JoinOptions{
		API: joinAPI(s), Code: "fjn_abc_secret", Data: data, Endpoint: "198.51.100.4:51820", Exec: wg.exec,
	})
	if err != nil {
		t.Fatalf("Join = %v", err)
	}
	if answer.Name != "gpu-1" || answer.HostID != testHostID || !reflect.DeepEqual(answer.Roles, []host.Role{"apps", "ai"}) {
		t.Errorf("answer = %+v", answer)
	}
	token, err := os.ReadFile(filepath.Join(data, hostworker.TokenFile))
	if err != nil || string(token) != testToken+"\n" {
		t.Errorf("token file = %q, %v; want the token and a newline", token, err)
	}
	wgKey, _ := os.ReadFile(filepath.Join(data, hostworker.WGKeyFile))
	if strings.TrimSpace(string(wgKey)) != key32("private") {
		t.Errorf("wg.key = %q, want genkey's key", wgKey)
	}
	for _, name := range []string{hostworker.TokenFile, hostworker.WGKeyFile, hostworker.KeyFile} {
		assertMode(t, filepath.Join(data, name), 0o600)
	}
	if got := wg.called(); !reflect.DeepEqual(got, [][]string{{"wg", "genkey"}, {"wg", "pubkey"}}) {
		t.Errorf("wg calls = %v, want genkey then pubkey", got)
	}
	joins := s.seen(http.MethodPost, "/api/host/join")
	if len(joins) != 1 {
		t.Fatalf("%d join requests, want 1", len(joins))
	}
	var body map[string]any
	if err := json.Unmarshal(joins[0].Body, &body); err != nil {
		t.Fatalf("join body %s: %v", joins[0].Body, err)
	}
	key, err := hostworker.LoadKey(filepath.Join(data, hostworker.KeyFile))
	if err != nil {
		t.Fatalf("LoadKey = %v", err)
	}
	want := map[string]any{"code": "fjn_abc_secret", "public_key": publicB64(t, key), "wg_public_key": key32("public"),
		"endpoint": "198.51.100.4:51820"}
	if !reflect.DeepEqual(body, want) {
		t.Errorf("join body = %v, want %v", body, want)
	}
	if h := joins[0].Header; h.Get("Authorization") != "" || h.Get("X-Forge-Host-Worker") != testVersion ||
		!strings.HasPrefix(h.Get("Content-Type"), "application/json") {
		t.Errorf("join headers = %v, want no Authorization, the version and JSON", h)
	}
}

func TestAJoinWithoutEndpointSendsNull(t *testing.T) {
	s := joinStandIn(t)
	data := t.TempDir()
	if _, err := hostworker.Join(context.Background(), hostworker.JoinOptions{
		API: joinAPI(s), Code: "fjn_x", Data: data, Exec: (&fakeWG{t: t}).exec,
	}); err != nil {
		t.Fatalf("Join = %v", err)
	}
	var body map[string]any
	_ = json.Unmarshal(s.seen(http.MethodPost, "/api/host/join")[0].Body, &body)
	if v, ok := body["endpoint"]; !ok || v != nil {
		t.Errorf("endpoint = %v (sent %v), want null", v, ok)
	}
}

// TestAJoinedHostDoesNotJoinAgain: the token is there; the code is kept for another server.
func TestAJoinedHostDoesNotJoinAgain(t *testing.T) {
	s := joinStandIn(t)
	data := t.TempDir()
	if err := os.WriteFile(filepath.Join(data, "token"), []byte("fhw_old\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	wg := &fakeWG{t: t}
	_, err := hostworker.Join(context.Background(), hostworker.JoinOptions{API: joinAPI(s), Code: "fjn_x", Data: data, Exec: wg.exec})
	want := filepath.Join(data, "token") + " exists: this host has joined (remove it to join again)"
	if err == nil || err.Error() != want {
		t.Errorf("Join = %v, want %q", err, want)
	}
	if len(s.all()) != 0 || len(wg.called()) != 0 {
		t.Errorf("a joined host asked the server or wg")
	}
	if got, _ := os.ReadFile(filepath.Join(data, "token")); string(got) != "fhw_old\n" {
		t.Errorf("token = %q, want it unchanged", got)
	}
}

func TestAJoinCodeStartsWithFjn(t *testing.T) {
	s := joinStandIn(t)
	for _, code := range []string{"fhw_not_a_join_code", "fjn", "fjnx_abc", ""} {
		data := t.TempDir()
		_, err := hostworker.Join(context.Background(), hostworker.JoinOptions{API: joinAPI(s), Code: code, Data: data, Exec: (&fakeWG{t: t}).exec})
		if err == nil || err.Error() != "a join code starts with fjn_; an admin makes one in Forge Web" {
			t.Errorf("Join(%q) = %v, want a join code starts with fjn_", code, err)
		}
		if entries, _ := os.ReadDir(data); len(entries) != 0 {
			t.Errorf("Join(%q) made %v before checking the code", code, entries)
		}
	}
	if n := len(s.all()); n != 0 {
		t.Errorf("%d requests for bad codes, want none", n)
	}
}

// TestARefusedJoinWritesNoToken ports test_a_refused_join_writes_no_token.
func TestARefusedJoinWritesNoToken(t *testing.T) {
	refusal := "this join code is not valid (wrong, used or expired); an admin makes a new one"
	cases := []struct {
		name   string
		status int
		text   string
		raw    string
		want   string
	}{
		{"detail", http.StatusForbidden, refusal, "", "Forge Web refused (403): " + refusal},
		{"rate limit", http.StatusTooManyRequests, "too many attempts; try again later", "",
			"Forge Web refused (429): too many attempts; try again later"},
		{"no JSON", http.StatusBadGateway, "", strings.Repeat("x", 600), "Forge Web refused (502): " + strings.Repeat("x", 500)},
		{"long detail", http.StatusForbidden, strings.Repeat("d", 700), "", "Forge Web refused (403): " + strings.Repeat("d", 500)},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			s := joinStandIn(t)
			s.set(func(s *standIn) { s.joinErr, s.joinText, s.joinRaw = tc.status, tc.text, tc.raw })
			data := filepath.Join(t.TempDir(), "node")
			_, err := hostworker.Join(context.Background(), hostworker.JoinOptions{API: joinAPI(s), Code: "fjn_nosuch_secret", Data: data, Exec: (&fakeWG{t: t}).exec})
			if err == nil || err.Error() != tc.want {
				t.Errorf("Join = %v, want %q", err, tc.want)
			}
			assertGone(t, filepath.Join(data, "token"))
		})
	}
}

func TestAServerThatDoesNotAnswer(t *testing.T) {
	s := joinStandIn(t)
	api := joinAPI(s)
	s.srv.Close()
	data := t.TempDir()
	_, err := hostworker.Join(context.Background(), hostworker.JoinOptions{API: api, Code: "fjn_x", Data: data, Exec: (&fakeWG{t: t}).exec})
	if err == nil || !strings.HasPrefix(err.Error(), "Forge Web did not answer: ") {
		t.Errorf("Join = %v, want Forge Web did not answer: ...", err)
	}
	assertGone(t, filepath.Join(data, "token"))
}

func TestABadEndpointIsRefusedBeforeAnything(t *testing.T) {
	s := joinStandIn(t)
	for _, endpoint := range []string{"198.51.100.4", "198.51.100.4:0", "::1:51820", "a b:1", "host:99999"} {
		data := t.TempDir()
		_, err := hostworker.Join(context.Background(), hostworker.JoinOptions{API: joinAPI(s), Code: "fjn_x", Data: data,
			Endpoint: endpoint, Exec: (&fakeWG{t: t}).exec})
		if err == nil || !strings.Contains(err.Error(), "must be IP:PORT, [IPv6]:PORT or a host name with :PORT") {
			t.Errorf("Join with endpoint %q = %v, want the wire's endpoint error", endpoint, err)
		}
		assertGone(t, filepath.Join(data, "token"))
	}
	if n := len(s.all()); n != 0 {
		t.Errorf("%d requests with bad endpoints, want none", n)
	}
}

func TestWireGuardTroubleStopsTheJoin(t *testing.T) {
	cases := []struct {
		name string
		wg   *fakeWG
		want string
	}{
		{"exec error", &fakeWG{fail: errors.New("`wg genkey` failed: no entropy")}, "`wg genkey` failed: no entropy"},
		{"no key", &fakeWG{pubkey: "not a key\n"}, "`wg pubkey` printed no key"},
		{"short key", &fakeWG{pubkey: "AAAA\n"}, "`wg pubkey` printed no key"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			s := joinStandIn(t)
			tc.wg.t = t
			data := t.TempDir()
			_, err := hostworker.Join(context.Background(), hostworker.JoinOptions{API: joinAPI(s), Code: "fjn_x", Data: data, Exec: tc.wg.exec})
			if err == nil || err.Error() != tc.want {
				t.Errorf("Join = %v, want %q", err, tc.want)
			}
			if n := len(s.all()); n != 0 {
				t.Errorf("%d requests after wg failed, want none", n)
			}
			assertGone(t, filepath.Join(data, "token"))
		})
	}
}

// TestKeysAreMadeOnce: a second join (after removing the token) keeps both keys.
func TestKeysAreMadeOnce(t *testing.T) {
	s := joinStandIn(t)
	data := t.TempDir()
	wg := &fakeWG{t: t}
	opts := hostworker.JoinOptions{API: joinAPI(s), Code: "fjn_x", Data: data, Exec: wg.exec}
	if _, err := hostworker.Join(context.Background(), opts); err != nil {
		t.Fatalf("Join = %v", err)
	}
	first, _ := os.ReadFile(filepath.Join(data, hostworker.KeyFile))
	if err := os.Remove(filepath.Join(data, hostworker.TokenFile)); err != nil {
		t.Fatal(err)
	}
	if _, err := hostworker.Join(context.Background(), opts); err != nil {
		t.Fatalf("second Join = %v", err)
	}
	second, _ := os.ReadFile(filepath.Join(data, hostworker.KeyFile))
	if len(first) != 32 || string(first) != string(second) {
		t.Errorf("host.key changed (%d bytes, then %d)", len(first), len(second))
	}
	want := [][]string{{"wg", "genkey"}, {"wg", "pubkey"}, {"wg", "pubkey"}}
	if got := wg.called(); !reflect.DeepEqual(got, want) {
		t.Errorf("wg calls = %v, want %v (genkey once)", got, want)
	}
	joins := s.seen(http.MethodPost, "/api/host/join")
	var a, b host.JoinRequest
	_ = json.Unmarshal(joins[0].Body, &a)
	_ = json.Unmarshal(joins[1].Body, &b)
	if a.PublicKey != b.PublicKey || a.PublicKey == "" {
		t.Errorf("public keys %q and %q, want the same", a.PublicKey, b.PublicKey)
	}
}

func TestEnsureKeyAndLoadKey(t *testing.T) {
	data := filepath.Join(t.TempDir(), "a", "b")
	key, err := hostworker.EnsureKey(data)
	if err != nil {
		t.Fatalf("EnsureKey = %v", err)
	}
	path := filepath.Join(data, hostworker.KeyFile)
	assertMode(t, path, 0o600)
	raw, _ := os.ReadFile(path)
	if len(raw) != 32 || string(raw) != string(key[:]) {
		t.Errorf("host.key holds %d bytes, want the 32 raw bytes of the key", len(raw))
	}
	again, err := hostworker.EnsureKey(data)
	if err != nil || again != key {
		t.Errorf("EnsureKey again = %v, want the same key", err)
	}
	loaded, err := hostworker.LoadKey(path)
	if err != nil || loaded != key {
		t.Errorf("LoadKey = %v, want the key", err)
	}
	if _, err := fwcrypto.PublicKey(loaded); err != nil {
		t.Errorf("the key is no X25519 key: %v", err)
	}
	if err := os.WriteFile(path, []byte("short"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := hostworker.LoadKey(path); err == nil {
		t.Errorf("LoadKey of 5 bytes = nil, want an error")
	}
	if _, err := hostworker.LoadKey(filepath.Join(data, "missing")); err == nil {
		t.Errorf("LoadKey of a missing file = nil, want an error")
	}
}

// TestReadTokenPrefersTheFile: --token-file (or DATA/token) first, then FORGE_HOST_TOKEN.
func TestReadTokenPrefersTheFile(t *testing.T) {
	data := t.TempDir()
	env := func(value string) func(string) string {
		return func(name string) string {
			if name == "FORGE_HOST_TOKEN" {
				return value
			}
			return ""
		}
	}
	if got := hostworker.ReadToken("", data, env("")); got != "" {
		t.Errorf("ReadToken with nothing = %q, want empty", got)
	}
	if got := hostworker.ReadToken("", data, env("  fhw_env \n")); got != "fhw_env" {
		t.Errorf("ReadToken from the environment = %q, want fhw_env", got)
	}
	if err := os.WriteFile(filepath.Join(data, "token"), []byte(" \n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if got := hostworker.ReadToken("", data, env("fhw_env")); got != "fhw_env" {
		t.Errorf("ReadToken with an empty file = %q, want the environment's", got)
	}
	if err := os.WriteFile(filepath.Join(data, "token"), []byte("fhw_file\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if got := hostworker.ReadToken("", data, env("fhw_env")); got != "fhw_file" {
		t.Errorf("ReadToken = %q, want the file's before the environment's", got)
	}
	other := filepath.Join(t.TempDir(), "other")
	if err := os.WriteFile(other, []byte("fhw_other"), 0o600); err != nil {
		t.Fatal(err)
	}
	if got := hostworker.ReadToken(other, data, env("fhw_env")); got != "fhw_other" {
		t.Errorf("ReadToken(--token-file) = %q, want fhw_other", got)
	}
	if got := hostworker.ReadToken(filepath.Join(data, "missing"), data, env("fhw_env")); got != "fhw_env" {
		t.Errorf("ReadToken of a missing --token-file = %q, want the environment's (not DATA/token)", got)
	}
}

// TestWireGuardExecSaysWhatWentWrong is wg_command: missing, failing and hanging `wg`. The failing and
// hanging ones are shell scripts, so they run on POSIX only.
func TestWireGuardExecSaysWhatWentWrong(t *testing.T) {
	t.Run("missing", func(t *testing.T) {
		t.Setenv("PATH", t.TempDir())
		_, err := hostworker.WireGuardExec(5*time.Second)(context.Background(), []string{"wg", "genkey"}, "")
		if err == nil || err.Error() != "`wg` is missing; install wireguard-tools" {
			t.Errorf("err = %v, want `wg` is missing; install wireguard-tools", err)
		}
	})
	if runtime.GOOS == "windows" {
		t.Skip("the fake wg is a shell script")
	}
	script := func(t *testing.T, body string) {
		t.Helper()
		dir := t.TempDir()
		if err := os.WriteFile(filepath.Join(dir, "wg"), []byte("#!/bin/sh\n"+body), 0o755); err != nil {
			t.Fatal(err)
		}
		t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	}
	t.Run("works", func(t *testing.T) {
		script(t, `if [ "$1" = pubkey ]; then read key; echo "pub-of-$key"; else echo genkey-out; fi`+"\n")
		out, err := hostworker.WireGuardExec(5*time.Second)(context.Background(), []string{"wg", "pubkey"}, "secret\n")
		if err != nil || out != "pub-of-secret\n" {
			t.Errorf("pubkey = %q, %v; want stdout with stdin passed", out, err)
		}
	})
	t.Run("fails", func(t *testing.T) {
		script(t, "echo '  something broke  ' >&2\nexit 3\n")
		_, err := hostworker.WireGuardExec(5*time.Second)(context.Background(), []string{"wg", "genkey"}, "")
		if err == nil || err.Error() != "`wg genkey` failed: something broke" {
			t.Errorf("err = %v, want `wg genkey` failed: something broke", err)
		}
	})
	t.Run("long stderr", func(t *testing.T) {
		script(t, "printf '%0700d' 0 >&2\nexit 1\n")
		_, err := hostworker.WireGuardExec(5*time.Second)(context.Background(), []string{"wg", "genkey"}, "")
		if want := "`wg genkey` failed: " + strings.Repeat("0", 500); err == nil || err.Error() != want {
			t.Errorf("err = %v, want the first 500 characters of stderr", err)
		}
	})
	t.Run("hangs", func(t *testing.T) {
		script(t, "exec sleep 30\n")
		began := time.Now()
		_, err := hostworker.WireGuardExec(200*time.Millisecond)(context.Background(), []string{"wg", "genkey"}, "")
		if err == nil || err.Error() != "`wg genkey` did not finish" {
			t.Errorf("err = %v, want `wg genkey` did not finish", err)
		}
		if took := time.Since(began); took > 5*time.Second {
			t.Errorf("the timeout took %v", took)
		}
	})
}

// TestAGenkeyThatPrintsNoKeyWritesNoWGKey (review decision 6): what `wg genkey` printed becomes the mesh's
// private key, so anything but 32 bytes of base64 fails the join before wg.key exists.
func TestAGenkeyThatPrintsNoKeyWritesNoWGKey(t *testing.T) {
	for _, printed := range []string{"", "\n", "not a key\n", "AAAA\n", "warning: low entropy\n" + key32("private") + "\n"} {
		s := joinStandIn(t)
		data := t.TempDir()
		wg := &fakeWG{t: t, genkey: printed}
		if printed == "" {
			wg.genkey = " " // fakeWG treats "" as its default key
		}
		_, err := hostworker.Join(context.Background(), hostworker.JoinOptions{API: joinAPI(s), Code: "fjn_x", Data: data, Exec: wg.exec})
		if err == nil || !strings.Contains(err.Error(), "wg genkey") {
			t.Errorf("genkey printed %q: Join = %v, want an error naming `wg genkey`", printed, err)
		}
		assertGone(t, filepath.Join(data, hostworker.WGKeyFile))
		assertGone(t, filepath.Join(data, hostworker.TokenFile))
		if n := len(s.all()); n != 0 {
			t.Errorf("genkey printed %q: %d requests, want none", printed, n)
		}
	}
}
