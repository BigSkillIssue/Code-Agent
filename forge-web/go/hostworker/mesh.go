package hostworker

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"strings"
	"time"

	"github.com/BigSkillIssue/Code-Agent/forge-web/go/wire/host"
)

// Where wg-quick looks for the network's file, and how long a view that could not be applied waits.
const (
	WireGuardConfig = "/etc/wireguard/" + configName
	MeshRetry       = 300 * time.Second
	configName      = host.MeshInterface + ".conf"
)

// MeshNode keeps forge0 as the server's newest view says: this node's side of Forge's WireGuard network. The
// client calls it from its one poll loop; it is not for use by several goroutines.
type MeshNode struct {
	Data   string // wg.key is in it
	Config string // forge0.conf
	Run    Command
	Now    func() time.Time
	Log    *slog.Logger // nil: slog.Default()

	applied int64 // the revision that is in place; 0: none
	failed  int64 // the revision that could not be applied, and when to try it again
	retryAt time.Time
}

// NewMeshNode is a node with its keys in data. config must be an absolute path (as Unix or this system sees it)
// that ends in forge0.conf: wg-quick takes the interface from the file's name.
func NewMeshNode(data, config string) (*MeshNode, error) {
	_, name := filepath.Split(config)
	if name != configName || !(path.IsAbs(config) || filepath.IsAbs(config)) {
		return nil, &HostError{Msg: fmt.Sprintf("%q is not the WireGuard file of %s", config, host.MeshInterface),
			HintText: "give an absolute path that ends in " + configName + ", like " + WireGuardConfig +
				": wg-quick takes the interface from the file's name"}
	}
	return &MeshNode{Data: data, Config: config, Run: RunCommand, Now: time.Now}, nil
}

// Sync fetches and applies this node's view when the revision is new (0: a server without the network). A view
// that could not be applied is tried again after MeshRetry; another revision at once.
func (m *MeshNode) Sync(ctx context.Context, api *API, revision int64) error {
	if revision == 0 || revision == m.applied || revision == m.failed && m.Now().Before(m.retryAt) {
		return nil
	}
	view, err := m.fetch(ctx, api)
	if err == nil {
		_, err = m.Apply(ctx, view)
	}
	if err != nil {
		// What was in place may be half replaced, so the revision before counts as new again.
		m.applied, m.failed, m.retryAt = 0, revision, m.Now().Add(MeshRetry)
		return fmt.Errorf("Forge's WireGuard network could not be set up (again in %.0f s): %w", MeshRetry.Seconds(), err)
	}
	m.applied, m.failed = revision, 0
	if view.Address == nil {
		m.log().Info("Forge's WireGuard network: this node has no address in it")
		return nil
	}
	m.log().Info(fmt.Sprintf("Forge's WireGuard network: %s with %d peers", *view.Address, len(view.Peers)))
	return nil
}

// fetch is this node's view as the server has it now, checked.
func (m *MeshNode) fetch(ctx context.Context, api *API) (host.MeshView, error) {
	var view host.MeshView
	if err := api.callJSON(ctx, http.MethodGet, "/api/host/mesh", nil, &view); err != nil {
		return host.MeshView{}, err
	}
	if err := view.Validate(); err != nil {
		return host.MeshView{}, errors.New("the server's answer is not valid: " + oneLine(err))
	}
	return view, nil
}

// Apply puts the view in place and returns what it did; nothing without an address. The firewall comes before
// the interface, and new peers go to a running interface without taking it down.
func (m *MeshNode) Apply(ctx context.Context, view host.MeshView) ([]string, error) {
	if view.Address == nil {
		return nil, nil
	}
	key, err := m.privateKey()
	if err != nil {
		return nil, err
	}
	text, err := NodeConfig(key, view)
	if err != nil {
		return nil, err
	}
	done, err := ApplyMeshRules(ctx, m.Run, view.Rules)
	if err != nil {
		return done, err
	}
	shown, _ := m.Run(ctx, []string{"wg", "show", host.MeshInterface}, "")
	up := shown == 0
	if up && addressIn(m.Config) != nodeAddress(*view.Address) {
		if err := m.takeDown(ctx, text); err != nil {
			return done, err
		}
		done, up = append(done, "wg-quick down"), false
	}
	if err := writeAtomic(m.Config, []byte(text)); err != nil {
		return done, err
	}
	if up {
		if err := m.syncPeers(ctx); err != nil {
			return done, err
		}
		return append(done, "wg syncconf"), nil
	}
	if err := m.must(ctx, "wg-quick", "up", m.Config); err != nil {
		return done, err
	}
	return append(done, "wg-quick up"), nil
}

// takeDown takes the interface down with the file it came up with. wg-quick needs a file for that, so a missing
// one is written first; without it the node could not get back into the network on its own.
func (m *MeshNode) takeDown(ctx context.Context, text string) error {
	if _, err := os.Stat(m.Config); errors.Is(err, os.ErrNotExist) {
		if err := writeAtomic(m.Config, []byte(text)); err != nil {
			return err
		}
	}
	return m.must(ctx, "wg-quick", "down", m.Config)
}

// syncPeers is `wg syncconf forge0 <(wg-quick strip forge0)` without a shell. The stripped file holds the private
// key: it is 0600 from the start and gone afterwards, also when ctx ends. It is in the data folder's tmp, which
// CleanUp empties after a crash.
func (m *MeshNode) syncPeers(ctx context.Context) error {
	code, stripped := m.Run(ctx, []string{"wg-quick", "strip", m.Config}, "")
	if code != 0 {
		return commandFailed(code, "wg-quick", "strip")
	}
	dir, err := filepath.Abs(filepath.Join(m.Data, "tmp"))
	if err != nil {
		return err
	}
	if err := privateDir(dir); err != nil {
		return err
	}
	file, err := os.CreateTemp(dir, "forge0.strip.*") // O_EXCL, 0600
	if err != nil {
		return err
	}
	defer os.Remove(file.Name())
	_, err = file.WriteString(stripped)
	if closeErr := file.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		return err
	}
	return m.must(ctx, "wg", "syncconf", host.MeshInterface, file.Name())
}

// must runs a command that has to work.
func (m *MeshNode) must(ctx context.Context, argv ...string) error {
	if code, _ := m.Run(ctx, argv, ""); code != 0 {
		return commandFailed(code, argv...)
	}
	return nil
}

// commandFailed names the command and its exit code, never what it printed: that may be a key.
func commandFailed(code int, argv ...string) error {
	return fmt.Errorf("`%s` failed (exit %d)", strings.Join(argv[:2], " "), code)
}

// privateKey is the node's WireGuard private key, which `join` made.
func (m *MeshNode) privateKey() (string, error) {
	path := filepath.Join(m.Data, WGKeyFile)
	raw, err := os.ReadFile(path)
	if err != nil {
		return "", fmt.Errorf("no WireGuard key in %s; this node joined without one (`forge-host-worker join` makes it)", path)
	}
	return strings.TrimSpace(string(raw)), nil
}

// addressIn is the address in an existing forge0.conf ("": no file, no address).
func addressIn(path string) string {
	raw, err := os.ReadFile(path)
	if err != nil {
		return ""
	}
	for line := range strings.Lines(string(raw)) {
		if name, value, ok := strings.Cut(line, "="); ok && strings.TrimSpace(name) == "Address" {
			return strings.TrimSpace(value)
		}
	}
	return ""
}

func (m *MeshNode) log() *slog.Logger {
	if m.Log != nil {
		return m.Log
	}
	return slog.Default()
}
