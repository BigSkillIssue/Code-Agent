package hostworker_test

// Helpers of the WireGuard network's tests: tests/mesh_standin.py's FakeWireGuard and worker_data.

import (
	"context"
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/BigSkillIssue/Code-Agent/forge-web/go/hostworker"
	"github.com/BigSkillIssue/Code-Agent/forge-web/go/wire/host"
)

// fakeWireGuard is wg, wg-quick and iptables without WireGuard: it records every command, and prints secrets
// where the real programs do.
type fakeWireGuard struct {
	mu         sync.Mutex
	config     string
	calls      [][]string
	up         bool
	fail       string // a command that fails
	synced     string // what `wg syncconf` was given
	syncedFile string
	syncedMode os.FileMode
	atUp       string                          // the configuration as wg-quick up read it
	hook       func(argv []string) (int, bool) // answers a call instead
}

func (w *fakeWireGuard) run(_ context.Context, argv []string, _ string) (int, string) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.calls = append(w.calls, slices.Clone(argv))
	line := strings.Join(argv, " ")
	raw, _ := os.ReadFile(w.config)
	if w.hook != nil {
		if code, ok := w.hook(argv); ok {
			return code, string(raw)
		}
	}
	if w.fail != "" && strings.HasPrefix(line, w.fail) {
		return 1, string(raw)
	}
	switch strings.Join(argv[:2], " ") {
	case "wg show":
		if !w.up {
			return 1, ""
		}
		return 0, "private key: (hidden)"
	case "wg-quick up":
		if argv[2] != w.config || len(raw) == 0 || w.up {
			return 1, ""
		}
		w.up, w.atUp = true, string(raw)
	case "wg-quick down":
		if !w.up {
			return 1, ""
		}
		w.up = false
	case "wg-quick strip":
		var kept []string
		for _, l := range strings.Split(strings.TrimSuffix(string(raw), "\n"), "\n") {
			if !strings.HasPrefix(l, "Address") && !strings.HasPrefix(l, "#") {
				kept = append(kept, l)
			}
		}
		return 0, strings.Join(kept, "\n")
	case "wg syncconf":
		data, err := os.ReadFile(argv[3])
		if err != nil || argv[2] != "forge0" || !filepath.IsAbs(argv[3]) {
			return 1, ""
		}
		w.synced, w.syncedFile = string(data), argv[3]
		if info, err := os.Lstat(argv[3]); err == nil {
			w.syncedMode = info.Mode()
		}
	case "iptables -C":
		return 1, ""
	}
	return 0, ""
}

// commands are the first two words of every call.
func (w *fakeWireGuard) commands() []string {
	w.mu.Lock()
	defer w.mu.Unlock()
	var found []string
	for _, argv := range w.calls {
		found = append(found, strings.Join(argv[:2], " "))
	}
	return found
}

func (w *fakeWireGuard) forget() {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.calls = nil
}

func (w *fakeWireGuard) isUp() bool {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.up
}

// fakeClock is a clock that only moves when told.
type fakeClock struct{ now time.Time }

func (c *fakeClock) time() time.Time { return c.now }

// meshNode is a node with a WireGuard key, a configuration that does not exist yet and a fake WireGuard.
func meshNode(t *testing.T) (*hostworker.MeshNode, *fakeWireGuard, *fakeClock, *logs) {
	t.Helper()
	dir := t.TempDir()
	data, config := filepath.Join(dir, "node"), filepath.Join(dir, "wireguard", "forge0.conf")
	writeTree(t, data, map[string]string{"wg.key": key32("node-private") + "\n"})
	m, err := hostworker.NewMeshNode(data, config)
	if err != nil {
		t.Fatalf("NewMeshNode = %v", err)
	}
	wg, clock, out := &fakeWireGuard{config: config}, &fakeClock{now: time.Unix(1_900_000_000, 0)}, &logs{}
	m.Run, m.Now, m.Log = wg.run, clock.time, out.logger()
	return m, wg, clock, out
}

// offerView makes the stand-in answer GET /api/host/mesh with this view.
func offerView(s *standIn, view host.MeshView) {
	s.handle("GET /api/host/mesh", func(w http.ResponseWriter, _ *http.Request) {
		data, _ := json.Marshal(view)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write(data)
	})
}

func readText(t *testing.T, path string) string {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

// onlyFile checks that a folder holds this one file: no temporary file stayed behind.
func onlyFile(t *testing.T, path string) {
	t.Helper()
	entries, err := os.ReadDir(filepath.Dir(path))
	if err != nil || len(entries) != 1 || entries[0].Name() != filepath.Base(path) {
		t.Errorf("%s holds %v (%v), want only %s", filepath.Dir(path), entries, err, filepath.Base(path))
	}
}
