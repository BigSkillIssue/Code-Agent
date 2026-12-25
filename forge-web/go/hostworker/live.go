package hostworker

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"net/netip"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/BigSkillIssue/Code-Agent/forge-web/go/wire/host"
)

// inspectWait is how long one question about a container may take; the edge and the jobs wait for it.
const inspectWait = 60 * time.Second

// noDaemon is what docker prints when it reaches no daemon (the older and the newer text). It then exits 1, as
// for a container that is not there, but it says nothing about any app.
var noDaemon = regexp.MustCompile(`(?i)(cannot|failed to) connect to the docker`)

// LiveReleases are the live apps of the runner's data folder; it is the edge's LiveSource.
type LiveReleases struct {
	Runner     *HostRunner
	AppsDomain string
	Downloads  *Downloads   // nil: none
	Log        *slog.Logger // nil: slog.Default()
}

// LiveApps is every app with a running live release on this host, with its services' addresses, in the order of
// the folders' names. A folder that cannot be read is logged and left out; docker that does not answer is an
// error, since it says nothing about what runs.
func (l *LiveReleases) LiveApps(ctx context.Context) ([]LiveApp, error) {
	folders, err := appFolders(l.Runner.Data)
	if err != nil {
		return nil, err
	}
	var found []LiveApp
	for _, folder := range folders {
		app, env, ok := appOfFolder(filepath.Base(folder))
		if !ok {
			continue
		}
		plan, err := l.livePlan(app, env)
		if err != nil {
			l.log().Warn(fmt.Sprintf("the edge does not serve %s: its folder cannot be read: %s", filepath.Base(folder), oneLine(err)))
			continue
		}
		if plan == nil {
			continue
		}
		upstreams, err := l.upstreams(ctx, plan)
		if err != nil {
			return nil, err
		}
		if len(upstreams) == 0 {
			continue
		}
		live := LiveApp{App: app, Environment: env, Host: host.AppHost(app, env, l.AppsDomain), Upstreams: upstreams,
			Domains: SavedDomains(folder)}
		if l.Downloads != nil {
			live.Downloads, _ = l.Downloads.Offered(app)
		}
		found = append(found, live)
	}
	return found, nil
}

// appFolders are the apps' folders in the data folder, sorted by name. A folder of apps that cannot be listed is
// an error rather than none: certificates go when their app's folder is gone.
func appFolders(data string) ([]string, error) {
	apps := filepath.Join(data, "apps")
	entries, err := os.ReadDir(apps)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var folders []string
	for _, entry := range entries {
		path := filepath.Join(apps, entry.Name())
		if info, err := os.Stat(path); err == nil && info.IsDir() {
			folders = append(folders, path)
		}
	}
	return folders, nil
}

// appOfFolder reads <app>-<env>; ok false for any other name.
func appOfFolder(name string) (app string, env host.Environment, ok bool) {
	cut := strings.LastIndexByte(name, '-')
	if cut < 0 {
		return "", "", false
	}
	app, env = name[:cut], host.Environment(name[cut+1:])
	return app, env, appSlug.MatchString(app) && slices.Contains(host.Environments, env)
}

// livePlan is the plan of an app's live release; nil without one.
func (l *LiveReleases) livePlan(app string, env host.Environment) (*host.DeployPlan, error) {
	state, err := l.Runner.State(app, env)
	if err != nil {
		return nil, err
	}
	plan, err := l.Runner.savedPlan(app, env, state.Live)
	if err != nil || plan == nil {
		return nil, err
	}
	if plan.App != app || plan.Environment != env || len(plan.Services) == 0 {
		return nil, errors.New("the live release's plan is not this app's")
	}
	return plan, nil
}

// upstreams are the addresses of the routed services, the longest route first; none when the release's first
// service does not run (a stopped or suspended app is not served).
func (l *LiveReleases) upstreams(ctx context.Context, plan *host.DeployPlan) ([]Upstream, error) {
	name := func(s host.ServicePlan) string {
		return serviceContainer(plan.App, plan.Environment, s.Name, plan.Release)
	}
	running, err := l.ask(ctx, "container", "inspect", "-f", "{{.State.Running}}", name(plan.Services[0]))
	if err != nil || running != "true" {
		return nil, err
	}
	template := `{{(index .NetworkSettings.Networks "` + appNetwork(plan.App, plan.Environment) + `").IPAddress}}`
	var found []Upstream
	for _, service := range plan.Services {
		if service.Route == nil {
			continue
		}
		printed, err := l.ask(ctx, "inspect", "-f", template, name(service))
		if err != nil {
			return nil, err
		}
		// A container that has just stopped has no address, and docker may print a word for it.
		if ip, err := netip.ParseAddr(printed); err == nil && ip.Zone() == "" {
			found = append(found, Upstream{Route: *service.Route, Address: netip.AddrPortFrom(ip, uint16(service.Port)).String()})
		}
	}
	slices.SortStableFunc(found, func(a, b Upstream) int {
		return cmp.Compare(len(strings.TrimRight(b.Route, "/")), len(strings.TrimRight(a.Route, "/")))
	})
	return found, nil
}

// ask is what docker prints about a container ("" when there is none). An error means docker did not answer.
func (l *LiveReleases) ask(ctx context.Context, args ...string) (string, error) {
	result, err := dockerFor(ctx, l.Runner.Docker, inspectWait, args...)
	switch {
	case err != nil:
		return "", err
	case result.Code == codeTimeout || result.Code != 0 && noDaemon.MatchString(result.Err):
		return "", errors.New("docker does not answer: " + oneLine(errors.New(lastRunes(result.Tail(), 300))))
	case result.Code != 0:
		return "", nil
	}
	return strings.TrimSpace(result.Out), nil
}

func (l *LiveReleases) log() *slog.Logger {
	if l.Log != nil {
		return l.Log
	}
	return slog.Default()
}

// oneLine is an error's text on one line; joined errors have one each.
func oneLine(err error) string {
	return strings.Join(strings.FieldsFunc(err.Error(), isLineBreak), "; ")
}

func isLineBreak(r rune) bool { return r == '\n' || r == '\r' }
