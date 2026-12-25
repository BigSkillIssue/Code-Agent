package hostworker_test

// The live apps of a runner's data folder (edge.py live_apps, upstreams).
//
// Ported from tests/test_host_edge.py:
//   - test_the_longest_route_comes_first_from_a_real_release -> TestTheLongestRouteComesFirstFromARealRelease

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/BigSkillIssue/Code-Agent/forge-web/go/hostworker"
	"github.com/BigSkillIssue/Code-Agent/forge-web/go/wire/host"
)

func TestTheLongestRouteComesFirstFromARealRelease(t *testing.T) {
	_, runner, _, caddy, _ := edgeOnRunner(t)
	releaseShop(t, runner)
	var got []string
	for _, route := range subroutes(t, caddy.last(t), shopHost) {
		got = append(got, dig(t, route, "match", 0, "path", 0).(string))
	}
	if want := "/impressum /downloads/windows/* /downloads/* /api /*"; strings.Join(got, " ") != want {
		t.Errorf("routes = %v, want %s", got, want)
	}
}

// releasesOf is a runner with a LiveReleases on it.
func releasesOf(t *testing.T) (*hostworker.LiveReleases, *hostworker.HostRunner, *dockerStandIn, *logs) {
	t.Helper()
	d, out := newDockerStandIn(), &logs{}
	runner := runnerFor(t.TempDir(), d)
	return &hostworker.LiveReleases{Runner: runner, AppsDomain: "Apps.Example.", Log: out.logger()}, runner, d, out
}

// TestLiveAppsAsksDockerAsPython: the exact arguments, only for live releases, and what comes of them.
func TestLiveAppsAsksDockerAsPython(t *testing.T) {
	live, runner, d, _ := releasesOf(t)
	if apps, err := live.LiveApps(context.Background()); err != nil || len(apps) != 0 {
		t.Errorf("without an apps folder = %v, %v; want none", apps, err)
	}
	releaseShop(t, runner)
	okJob(t, runner, domainsJob("www.example.org", ownDomain), "")
	okJob(t, runner, envJob(host.Release, "blog", host.Production, 3, func(p *host.DeployPlan) {
		p.Services[0].Route = nil // the api answers only inside
	}), tarball(t, filepath.Join(t.TempDir(), "b.tgz"), nil))
	okJob(t, runner, envJob(host.Release, "old", host.Staging, 1, nil), tarball(t, filepath.Join(t.TempDir(), "o.tgz"), nil))
	okJob(t, runner, envJob(host.Stop, "old", host.Staging, 0, nil), "")
	d.mu.Lock()
	d.calls = nil
	d.mu.Unlock()
	apps, err := live.LiveApps(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	domains := hostworker.SavedDomains(runner.Folder("shop", host.Staging))
	if len(domains) != 2 {
		t.Fatalf("SavedDomains = %v", domains)
	}
	want := []hostworker.LiveApp{
		{App: "blog", Environment: host.Production, Host: "blog.apps.example",
			Upstreams: []hostworker.Upstream{{Route: "/", Address: "10.88.1.130:8080"}}},
		{App: "shop", Environment: host.Staging, Host: shopHost, Domains: domains,
			Upstreams: []hostworker.Upstream{{Route: "/api", Address: "10.88.0.129:8000"}, {Route: "/", Address: "10.88.0.130:8080"}}},
	}
	for i := range apps {
		if len(apps[i].Domains) == 0 {
			apps[i].Domains = nil
		}
	}
	if !reflect.DeepEqual(apps, want) {
		t.Errorf("LiveApps = %+v\nwant %+v", apps, want)
	}
	address := func(network, name string) []string {
		return []string{"inspect", "-f", `{{(index .NetworkSettings.Networks "` + network + `").IPAddress}}`, name}
	}
	calls := [][]string{
		{"container", "inspect", "-f", "{{.State.Running}}", "forge-blog-production-api-r3"},
		address("forge-blog-production", "forge-blog-production-web-r3"),
		{"container", "inspect", "-f", "{{.State.Running}}", "forge-old-staging-api-r1"}, // stopped: no more questions
		{"container", "inspect", "-f", "{{.State.Running}}", "forge-shop-staging-api-r1"},
		address("forge-shop-staging", "forge-shop-staging-api-r1"),
		address("forge-shop-staging", "forge-shop-staging-web-r1"),
	}
	if got := d.callsOf(""); !reflect.DeepEqual(got, calls) {
		t.Errorf("docker = %q\nwant %q", got, calls)
	}
}

// TestRoutesOfTheSameLengthKeepThePlansOrder: a final slash does not count, as in Python's sort key.
func TestRoutesOfTheSameLengthKeepThePlansOrder(t *testing.T) {
	live, runner, _, _ := releasesOf(t)
	okJob(t, runner, deployJob(1, func(p *host.DeployPlan) {
		for i, route := range []string{"/", "/api/", "/api/v2", "/web"} {
			if i > 1 {
				p.Services = append(p.Services, p.Services[1])
				p.Services[i].Name = "s" + itoa(i)
			}
			p.Services[i].Route = strPtr(route)
		}
	}), tarball(t, filepath.Join(t.TempDir(), "s.tgz"), nil))
	apps, err := live.LiveApps(context.Background())
	if err != nil || len(apps) != 1 {
		t.Fatalf("LiveApps = %v, %v", apps, err)
	}
	var got []string
	for _, u := range apps[0].Upstreams {
		got = append(got, u.Route)
	}
	if strings.Join(got, " ") != "/api/v2 /api/ /web /" {
		t.Errorf("routes = %v", got)
	}
}

// TestAServiceWithoutAnAddressIsLeftOut: docker prints nothing (a container that is gone), or a word, for a
// container that has just stopped; neither is an address to dial.
func TestAServiceWithoutAnAddressIsLeftOut(t *testing.T) {
	for _, printed := range []string{"", "\n", "invalid IP", "<no value>", "10.0.0.9 10.0.0.10"} {
		live, runner, d, _ := releasesOf(t)
		releaseShop(t, runner)
		d.mu.Lock()
		d.hook = func(_ context.Context, args []string) (hostworker.DockerResult, error, bool) {
			return res(0, printed, ""), nil, args[0] == "inspect" && args[len(args)-1] == "forge-shop-staging-api-r1"
		}
		d.mu.Unlock()
		apps, err := live.LiveApps(context.Background())
		if err != nil || len(apps) != 1 || len(apps[0].Upstreams) != 1 || apps[0].Upstreams[0].Route != "/" {
			t.Errorf("docker printed %q: %+v, %v; want only the web service", printed, apps, err)
		}
	}
}

// TestOneBrokenAppFolderDoesNotTakeTheOthersDown: a state or plan that cannot be read (a power cut).
func TestOneBrokenAppFolderDoesNotTakeTheOthersDown(t *testing.T) {
	for i, broken := range []map[string]string{
		{"state.json": `{"live": 7, "previous": null}`}, // no plan 7: not live, and no trouble (saved_plan)
		{"state.json": "{"},
		{"state.json": `{"live": 1, "previous": null}`, "plans/1.json": "not a plan"},
	} {
		live, runner, _, out := releasesOf(t)
		releaseShop(t, runner)
		apps := filepath.Join(runner.Data, "apps")
		writeTree(t, filepath.Join(apps, "bad-production"), broken)
		writeTree(t, apps, map[string]string{"a file": "x", "noenv/x": "x", "shop-elsewhere/x": "x"})
		got, err := live.LiveApps(context.Background())
		if err != nil || len(got) != 1 || got[0].App != "shop" {
			t.Errorf("%v: LiveApps = %+v, %v; want shop", broken, got, err)
		}
		if i > 0 && !strings.Contains(out.String(), "bad") {
			t.Errorf("%v: the log does not name the app: %q", broken, out.String())
		}
	}
}

// TestWhenDockerDoesNotRunThereIsNoList: an error, so the edge keeps what it serves.
func TestWhenDockerDoesNotRunThereIsNoList(t *testing.T) {
	live, runner, d, _ := releasesOf(t)
	releaseShop(t, runner)
	d.mu.Lock()
	d.hook = func(context.Context, []string) (hostworker.DockerResult, error, bool) {
		return hostworker.DockerResult{}, errors.New("docker: not found"), true
	}
	d.mu.Unlock()
	if apps, err := live.LiveApps(context.Background()); err == nil {
		t.Errorf("LiveApps = %v, want an error", apps)
	}
	if err := os.RemoveAll(filepath.Join(runner.Data, "apps")); err != nil {
		t.Fatal(err)
	}
	if apps, err := live.LiveApps(context.Background()); err != nil || len(apps) != 0 {
		t.Errorf("without apps docker is not asked: %v, %v", apps, err)
	}
}
