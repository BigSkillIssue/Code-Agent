package hostworker_test

// The node's side of Forge's WireGuard network (forge_hostworker/mesh.py MeshNode).
//
// Ported from tests/test_mesh.py (the server, its policy and routes stay in Python):
//   - test_the_worker_applies_the_config_and_reapplies_only_on_a_new_revision ->
//     TestTheWorkerAppliesTheConfigAndReappliesOnlyOnANewRevision (the views come from the stand-in; that a new
//     peer changes the revision is the server's)
//   - test_a_new_address_restarts_the_interface_and_failures_are_retried_later ->
//     TestANewAddressRestartsTheInterface, TestFailuresAreRetriedLater, TestAMissingKeyNamesItsPath
//   - test_a_worker_without_an_address_changes_nothing -> TestAWorkerWithoutAnAddressChangesNothing
//   - test_the_worker_loop_syncs_the_network -> TestTheWorkerLoopSyncsTheNetwork

import (
	"context"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/BigSkillIssue/Code-Agent/forge-web/go/hostworker"
	"github.com/BigSkillIssue/Code-Agent/forge-web/go/wire/host"
)

// firewallFirst are the commands before WireGuard's own.
var firewallFirst = []string{"iptables-restore --noflush", "iptables -C", "iptables -I", "iptables -C", "iptables -I"}

func TestTheWorkerAppliesTheConfigAndReappliesOnlyOnANewRevision(t *testing.T) {
	ctx, s := context.Background(), newStandIn(t, newKey(t))
	m, wg, _, out := meshNode(t)
	// A temporary folder of its own, so that nothing may stay in it.
	tmp := t.TempDir()
	for _, name := range []string{"TMPDIR", "TMP", "TEMP"} {
		t.Setenv(name, tmp)
	}
	if err := m.Sync(ctx, s.api(), 0); err != nil || len(s.all()) != 0 { // a server without a mesh
		t.Errorf("revision 0 = %v after %d requests", err, len(s.all()))
	}
	offerView(s, viewOf("10.90.0.2", peerOf("forge-web", forgeWebIP, "")))
	if err := m.Sync(ctx, s.api(), 1); err != nil {
		t.Fatalf("Sync = %v", err)
	}
	if want := append(slices.Clone(firewallFirst), "wg show", "wg-quick up"); !slices.Equal(wg.commands(), want) {
		t.Errorf("commands = %q, want %q", wg.commands(), want)
	}
	if show := wg.calls[5]; !slices.Equal(show, []string{"wg", "show", "forge0"}) {
		t.Errorf("wg show = %q", show)
	}
	text := readText(t, m.Config)
	if !strings.Contains(text, "Address = 10.90.0.2/24") || !strings.Contains(text, "PrivateKey = "+key32("node-private")) ||
		strings.Count(text, "[Peer]") != 1 || wg.atUp != text {
		t.Errorf("the configuration is %q", text)
	}
	assertMode(t, m.Config, 0o600)
	assertMode(t, filepath.Dir(m.Config), 0o700)
	wg.forget()
	if err := m.Sync(ctx, s.api(), 1); err != nil || len(wg.commands()) != 0 || len(s.seen("GET", "/api/host/mesh")) != 1 {
		t.Errorf("the same revision = %v, commands %q; want nothing to do", err, wg.commands())
	}
	offerView(s, viewOf("10.90.0.2", peerOf("forge-web", forgeWebIP, ""), peerOf("db-1", "10.90.0.3", "198.51.100.9:51820")))
	if err := m.Sync(ctx, s.api(), 2); err != nil {
		t.Fatalf("Sync = %v", err)
	}
	if got := wg.commands(); !slices.Equal(got[len(got)-3:], []string{"wg show", "wg-quick strip", "wg syncconf"}) {
		t.Errorf("commands = %q", got)
	}
	if strings.Count(readText(t, m.Config), "[Peer]") != 2 || !strings.Contains(wg.synced, "Endpoint = 198.51.100.9:51820") ||
		strings.Contains(wg.synced, "Address") {
		t.Errorf("wg syncconf got %q", wg.synced)
	}
	if runtime.GOOS != "windows" && wg.syncedMode != 0o600 {
		t.Errorf("the stripped configuration's mode = %v, want 0600", wg.syncedMode)
	}
	onlyFile(t, m.Config)
	if left, _ := os.ReadDir(tmp); len(left) != 0 || isThere(wg.syncedFile) {
		t.Errorf("%v is left, and %s: %v", left, wg.syncedFile, isThere(wg.syncedFile))
	}
	if strings.Contains(out.String(), key32("node-private")) || !strings.Contains(out.String(), "Forge's WireGuard network: 10.90.0.2 with 2 peers") {
		t.Errorf("log = %q", out.String())
	}
}

func TestANewAddressRestartsTheInterface(t *testing.T) {
	ctx := context.Background()
	m, wg, _, _ := meshNode(t)
	first, err := m.Apply(ctx, viewOf("10.90.0.5", peerOf("forge-web", forgeWebIP, "")))
	want := []string{"iptables-restore --noflush", "iptables -I INPUT -i forge0 -j FORGE-MESH", "iptables -I FORWARD -i forge0 -j FORGE-MESH", "wg-quick up"}
	if err != nil || !slices.Equal(first, want) {
		t.Fatalf("Apply = %q, %v; want %q", first, err, want)
	}
	wg.forget()
	moved, err := m.Apply(ctx, viewOf("10.90.0.6", peerOf("forge-web", forgeWebIP, "")))
	if err != nil || !slices.Equal(moved[3:], []string{"wg-quick down", "wg-quick up"}) {
		t.Errorf("Apply = %q, %v", moved, err)
	}
	if got := wg.commands(); !slices.Equal(got[len(got)-3:], []string{"wg show", "wg-quick down", "wg-quick up"}) {
		t.Errorf("commands = %q", got)
	}
	if !strings.Contains(wg.atUp, "Address = 10.90.0.6/24") {
		t.Errorf("wg-quick up read %q", wg.atUp)
	}
	again, err := m.Apply(ctx, viewOf("10.90.0.6"))
	if err != nil || again[len(again)-1] != "wg syncconf" {
		t.Errorf("the same address = %q, %v", again, err)
	}
	// The file is gone but the interface is up: its address is not known, so it starts anew.
	if err := os.Remove(m.Config); err != nil {
		t.Fatal(err)
	}
	if done, err := m.Apply(ctx, viewOf("10.90.0.6")); err != nil || !slices.Contains(done, "wg-quick down") {
		t.Errorf("without the file = %q, %v", done, err)
	}
}

func TestFailuresAreRetriedLater(t *testing.T) {
	ctx, s := context.Background(), newStandIn(t, newKey(t))
	m, wg, clock, out := meshNode(t)
	if _, err := m.Apply(ctx, viewOf("10.90.0.6")); err != nil {
		t.Fatal(err)
	}
	offerView(s, viewOf("10.90.0.7", peerOf("forge-web", forgeWebIP, "")))
	wg.fail = "wg-quick down"
	err := m.Sync(ctx, s.api(), 41)
	want := "Forge's WireGuard network could not be set up (again in 300 s): `wg-quick down` failed (exit 1)"
	if err == nil || err.Error() != want {
		t.Fatalf("Sync = %v, want %s", err, want)
	}
	if text := err.Error() + out.String(); strings.Contains(text, key32("node-private")) || strings.Contains(text, "PrivateKey") {
		t.Errorf("a key is in %q", text) // the fake prints the whole file, as a real program may
	}
	tries := len(wg.commands())
	clock.now = clock.now.Add(299 * time.Second)
	if err := m.Sync(ctx, s.api(), 41); err != nil || len(wg.commands()) != tries || len(s.seen("GET", "/api/host/mesh")) != 1 {
		t.Errorf("before 300 s = %v, %d commands; want nothing", err, len(wg.commands())-tries)
	}
	if err := m.Sync(ctx, s.api(), 42); err == nil { // another revision is tried at once
		t.Error("revision 42 is not tried")
	}
	clock.now = clock.now.Add(301 * time.Second)
	wg.fail = ""
	if err := m.Sync(ctx, s.api(), 42); err != nil || !strings.Contains(wg.atUp, "Address = 10.90.0.7/24") {
		t.Errorf("after 300 s = %v; wg-quick up read %q", err, wg.atUp)
	}
}

// TestABadAnswerIsRetriedLater: a refusal, no JSON, a view that breaks a rule; no command runs.
func TestABadAnswerIsRetriedLater(t *testing.T) {
	for name, answer := range map[string]http.HandlerFunc{
		"a refusal": func(w http.ResponseWriter, _ *http.Request) { detail(w, 500, "the server is not well") },
		"no JSON":   func(w http.ResponseWriter, _ *http.Request) { _, _ = io.WriteString(w, "<html>") },
		"an extra field": func(w http.ResponseWriter, _ *http.Request) {
			_, _ = io.WriteString(w, `{"address": "10.90.0.2", "x": 1}`)
		},
		"a bad peer": func(w http.ResponseWriter, _ *http.Request) {
			_, _ = io.WriteString(w, `{"address": "10.90.0.2", "peers": [{"label": "x\nPostUp = x", "public_key": "`+key32("x")+`", "allowed_ip": "10.90.0.3/32"}]}`)
		},
		"Forge Web's own address": func(w http.ResponseWriter, _ *http.Request) { _, _ = io.WriteString(w, `{"address": "10.90.0.1"}`) },
	} {
		s := newStandIn(t, newKey(t))
		m, wg, _, _ := meshNode(t)
		s.handle("GET /api/host/mesh", answer)
		for i := range 2 {
			err := m.Sync(context.Background(), s.api(), 7)
			if (err != nil) != (i == 0) || err != nil && !strings.HasPrefix(err.Error(), "Forge's WireGuard network could not be set up (again in 300 s): ") {
				t.Errorf("%s, try %d = %v; want an error once", name, i+1, err)
			}
		}
		if len(wg.commands()) != 0 || isThere(m.Config) {
			t.Errorf("%s: commands %q, a file: %v", name, wg.commands(), isThere(m.Config))
		}
	}
}

func TestAMissingKeyNamesItsPath(t *testing.T) {
	m, wg, _, _ := meshNode(t)
	key := filepath.Join(m.Data, "wg.key")
	if err := os.Remove(key); err != nil {
		t.Fatal(err)
	}
	want := "no WireGuard key in " + key + "; this node joined without one (`forge-host-worker join` makes it)"
	if _, err := m.Apply(context.Background(), viewOf("10.90.0.8")); err == nil || err.Error() != want {
		t.Errorf("Apply = %v, want %s", err, want)
	}
	writeTree(t, m.Data, map[string]string{"wg.key": "s3cr3t-value\n"})
	if _, err := m.Apply(context.Background(), viewOf("10.90.0.8")); err == nil || strings.Contains(err.Error(), "s3cr3t") {
		t.Errorf("a key that is none = %v", err)
	}
	if len(wg.commands()) != 0 {
		t.Errorf("commands = %q, want none without a key", wg.commands())
	}
}

func TestAWorkerWithoutAnAddressChangesNothing(t *testing.T) {
	m, wg, _, _ := meshNode(t)
	if err := os.Remove(filepath.Join(m.Data, "wg.key")); err != nil { // a node without a key has no address
		t.Fatal(err)
	}
	if done, err := m.Apply(context.Background(), host.MeshView{}); err != nil || len(done) != 0 {
		t.Errorf("Apply = %q, %v", done, err)
	}
	if len(wg.commands()) != 0 || isThere(m.Config) {
		t.Errorf("commands = %q, a file: %v", wg.commands(), isThere(m.Config))
	}
}

// TestEveryStepsFailureNamesItOnly: and an unwritable firewall means no interface.
func TestEveryStepsFailureNamesItOnly(t *testing.T) {
	for _, c := range []struct {
		fail, want string
		was        string // the address before; "": the interface is down
		up         bool   // whether the interface is up afterwards
	}{
		{"iptables-restore", "iptables-restore refused the mesh rules (is this root, with iptables?)", "", false},
		{"iptables -I FORWARD", "iptables could not add the jump from FORWARD", "", false},
		{"wg-quick up", "`wg-quick up` failed (exit 1)", "", false},
		{"wg-quick strip", "`wg-quick strip` failed (exit 1)", "10.90.0.6", true},
		{"wg syncconf", "`wg syncconf` failed (exit 1)", "10.90.0.6", true},
	} {
		m, wg, _, _ := meshNode(t)
		tmp := t.TempDir()
		for _, name := range []string{"TMPDIR", "TMP", "TEMP"} {
			t.Setenv(name, tmp)
		}
		if c.was != "" {
			if _, err := m.Apply(context.Background(), viewOf(c.was)); err != nil {
				t.Fatal(err)
			}
		}
		wg.fail = c.fail
		if _, err := m.Apply(context.Background(), viewOf("10.90.0.6")); err == nil || err.Error() != c.want {
			t.Errorf("%s = %v, want %s", c.fail, err, c.want)
		}
		if left, _ := os.ReadDir(tmp); wg.isUp() != c.up || len(left) != 0 {
			t.Errorf("%s: up %v, left %v", c.fail, wg.isUp(), left)
		}
	}
}

// TestAStopLeavesNoKeyBehind: the stripped configuration has the private key; it goes, also when the context
// ends while wg reads it.
func TestAStopLeavesNoKeyBehind(t *testing.T) {
	m, wg, _, _ := meshNode(t)
	tmp := t.TempDir()
	for _, name := range []string{"TMPDIR", "TMP", "TEMP"} {
		t.Setenv(name, tmp)
	}
	if _, err := m.Apply(context.Background(), viewOf("10.90.0.6")); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	file := ""
	wg.hook = func(argv []string) (int, bool) {
		if argv[1] != "syncconf" {
			return 0, false
		}
		file = argv[3]
		cancel()
		return 124, true
	}
	if _, err := m.Apply(ctx, viewOf("10.90.0.6")); err == nil || strings.Contains(err.Error(), key32("node-private")) {
		t.Errorf("Apply = %v, want an error without the key", err)
	}
	if left, _ := os.ReadDir(tmp); file == "" || isThere(file) || len(left) != 0 {
		t.Errorf("%q is left (%v)", file, left)
	}
	onlyFile(t, m.Config)
}

// TestTheConfigurationReplacesALink: a link where forge0.conf goes is replaced, not written through.
func TestTheConfigurationReplacesALink(t *testing.T) {
	m, _, _, _ := meshNode(t)
	target := filepath.Join(m.Data, "elsewhere")
	writeTree(t, m.Data, map[string]string{"elsewhere": "mine"})
	if err := os.MkdirAll(filepath.Dir(m.Config), 0o700); err != nil {
		t.Fatal(err)
	}
	symlinkOrSkip(t, target, m.Config)
	if _, err := m.Apply(context.Background(), viewOf("10.90.0.6")); err != nil {
		t.Fatal(err)
	}
	info, err := os.Lstat(m.Config)
	if readText(t, target) != "mine" || err != nil || !info.Mode().IsRegular() {
		t.Errorf("the link's target is %q, forge0.conf %v (%v)", readText(t, target), info, err)
	}
}

// TestTheConfigsNameIsTheInterface: wg-quick takes the interface from the file's name, and a value without a
// slash as a name in /etc/wireguard.
func TestTheConfigsNameIsTheInterface(t *testing.T) {
	if hostworker.WireGuardConfig != "/etc/wireguard/forge0.conf" || hostworker.MeshRetry != 300*time.Second {
		t.Errorf("constants = %s, %v", hostworker.WireGuardConfig, hostworker.MeshRetry)
	}
	for _, good := range []string{hostworker.WireGuardConfig, filepath.Join(t.TempDir(), "forge0.conf")} {
		if m, err := hostworker.NewMeshNode("data", good); err != nil || m.Config != good || m.Data != "data" || m.Run == nil || m.Now == nil {
			t.Errorf("NewMeshNode(%s) = %+v, %v", good, m, err)
		}
	}
	for _, bad := range []string{"", "forge0", "forge0.conf", "./forge0.conf", "/etc/wireguard/wg0.conf", "/etc/wireguard/forge0", "/etc/wireguard/", "/etc/forge0.conf/x",
		"-forge0.conf"} {
		_, err := hostworker.NewMeshNode("data", bad)
		if hint, ok := err.(interface{ Hint() string }); err == nil || !ok || hint.Hint() == "" {
			t.Errorf("NewMeshNode(%q) = %v, want an error with a hint", bad, err)
		}
	}
}

func TestTheWorkerLoopSyncsTheNetwork(t *testing.T) {
	c, s, _, _ := newClient(t)
	m, wg, _, _ := meshNode(t)
	c.Mesh = m
	offerView(s, viewOf("10.90.0.2", peerOf("forge-web", forgeWebIP, "")))
	s.set(func(s *standIn) { s.revision = 1<<59 + 7 })
	stop := serving(t, c)
	eventually(t, "the interface", wg.isUp)
	stop()
	if !isThere(m.Config) || len(s.seen("GET", "/api/host/mesh")) != 1 {
		t.Errorf("a file: %v, %d views fetched; want one", isThere(m.Config), len(s.seen("GET", "/api/host/mesh")))
	}
}
