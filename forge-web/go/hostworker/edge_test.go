package hostworker_test

// The edge's life (edge.py Edge.refresh, changed, keep_fresh): every job reloads Caddy, no trouble ends the
// tick, one load at a time.
//
// Ported from tests/test_host_edge.py:
//   - test_a_stopped_container_is_not_served -> TestAStoppedContainerIsNotServed
//   - test_caddy_being_away_does_not_fail_a_job -> TestCaddyBeingAwayDoesNotFailAJob
//   - test_only_live_apps_get_a_certificate is in edge_ask_test.go
// The rest are the port note's rules (decision 2: no error ends the tick) and API-UW07a.md.

import (
	"context"
	"errors"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/BigSkillIssue/Code-Agent/forge-web/go/hostworker"
)

func TestTheEdgesConstants(t *testing.T) {
	if hostworker.AskPort != 47201 || hostworker.CaddyAdmin != "http://127.0.0.1:2019" ||
		hostworker.CaddyData != "/var/lib/caddy/.local/share/caddy" || hostworker.EdgeEvery != 60*time.Second {
		t.Error("the edge's constants are not Python's")
	}
	e, err := hostworker.NewEdge(fixedSource(), edgeDomain, edgeLegal)
	if err != nil {
		t.Fatal(err)
	}
	if e.Admin != hostworker.CaddyAdmin || e.AskPort != hostworker.AskPort || e.Every != hostworker.EdgeEvery ||
		e.AppsDomain != edgeDomain || e.LegalBase != edgeLegal || e.Source == nil {
		t.Errorf("NewEdge = %+v", e)
	}
}

func TestAStoppedContainerIsNotServed(t *testing.T) {
	e, runner, d, caddy, _ := edgeOnRunner(t)
	releaseShop(t, runner)
	if !e.Allowed(shopHost) {
		t.Fatalf("%s is not allowed after its release", shopHost)
	}
	d.mu.Lock()
	d.containers["forge-shop-staging-api-r1"].running = false
	d.mu.Unlock()
	if apps, err := e.Refresh(context.Background()); err != nil || len(apps) != 0 {
		t.Errorf("Refresh = %v, %v; want no app", apps, err)
	}
	if e.Allowed(shopHost) || len(hostsIn(t, caddy.last(t))) != 0 {
		t.Errorf("the stopped app is still served")
	}
}

func TestCaddyBeingAwayDoesNotFailAJob(t *testing.T) {
	e, runner, _, caddy, out := edgeOnRunner(t)
	caddy.set(func(c *fakeCaddy) { c.away = true })
	releaseShop(t, runner) // fails the test unless the job is ok
	if !strings.Contains(out.String(), "the edge could not reach Caddy: ") {
		t.Errorf("log = %q", out.String())
	}
	if e.Allowed(shopHost) {
		t.Error("a host Caddy was never told about gets a certificate")
	}
	caddy.set(func(c *fakeCaddy) { c.away = false })
	e.Changed(context.Background())
	if got := hostsIn(t, caddy.last(t)); !slices.Equal(got, []string{shopHost}) {
		t.Errorf("hosts = %v", got)
	}
	if got := caddy.types[0]; got != "application/json" {
		t.Errorf("Content-Type = %q", got)
	}
}

// TestWhatIsNotLoadedChangesNothing: any answer but 2xx (a redirect is not followed) is an error; the hosts
// stay, and the error has the status and a little of the answer, but not the configuration.
func TestWhatIsNotLoadedChangesNothing(t *testing.T) {
	caddy := newFakeCaddy(t)
	apps := []hostworker.LiveApp{liveApp("shop")}
	source := sourceFunc(func(context.Context) ([]hostworker.LiveApp, error) { return apps, nil })
	e, _ := edgeOf(t, source, caddy)
	if _, err := e.Refresh(context.Background()); err != nil {
		t.Fatal(err)
	}
	apps = []hostworker.LiveApp{liveApp("blog")}
	for _, c := range []struct {
		status         int
		text, location string
	}{
		{status: 500, text: "loading config: no"},
		{status: 400, text: strings.Repeat("x", 1<<20)},
		{status: 303, location: "/config/"},
		{status: 307, location: "/config/"},
	} {
		caddy.set(func(f *fakeCaddy) { f.status, f.text, f.location = c.status, c.text, c.location })
		_, err := e.Refresh(context.Background())
		if err == nil {
			t.Errorf("status %d is no error", c.status)
			continue
		}
		if !strings.Contains(err.Error(), itoa(c.status)) || len(err.Error()) > 1000 || strings.Contains(err.Error(), "blog."+edgeDomain) {
			t.Errorf("status %d = %.200q (%d bytes)", c.status, err, len(err.Error()))
		}
		if !e.Allowed("shop."+edgeDomain) || e.Allowed("blog."+edgeDomain) {
			t.Errorf("status %d changed who gets a certificate", c.status)
		}
	}
	if len(caddy.loads()) != 1 {
		t.Errorf("%d loads, want one", len(caddy.loads()))
	}
}

// TestASourceThatFailsLeavesCaddyAlone: no list of apps is not an empty list.
func TestASourceThatFailsLeavesCaddyAlone(t *testing.T) {
	caddy := newFakeCaddy(t)
	broken := false
	e, out := edgeOf(t, sourceFunc(func(context.Context) ([]hostworker.LiveApp, error) {
		if broken {
			return nil, errors.New("docker is not running")
		}
		return []hostworker.LiveApp{liveApp("shop")}, nil
	}), caddy)
	e.Changed(context.Background())
	broken = true
	e.Changed(context.Background())
	if len(caddy.loads()) != 1 || !e.Allowed("shop."+edgeDomain) {
		t.Errorf("%d loads, allowed %v; want the first configuration kept", len(caddy.loads()), e.Allowed("shop."+edgeDomain))
	}
	if !strings.Contains(out.String(), "docker is not running") {
		t.Errorf("log = %q", out.String())
	}
}

// TestABadAppIsLeftOutAndTheOthersAreServed: one app must not take every other app off the web.
func TestABadAppIsLeftOutAndTheOthersAreServed(t *testing.T) {
	caddy := newFakeCaddy(t)
	bad := liveApp("evil")
	bad.Upstreams[0].Route = "/{env.SECRET}"
	other := liveApp("worse", "*.example.org")
	e, out := edgeOf(t, fixedSource(liveApp("shop"), bad, other, liveApp("blog")), caddy)
	apps, err := e.Refresh(context.Background())
	if err != nil || len(apps) != 2 {
		t.Errorf("Refresh = %v, %v; want shop and blog", apps, err)
	}
	if got := hostsIn(t, caddy.last(t)); !slices.Equal(got, []string{"shop.apps.example", "blog.apps.example"}) {
		t.Errorf("hosts = %v", got)
	}
	if e.Allowed("evil."+edgeDomain) || e.Allowed("*.example.org") {
		t.Error("an app that was left out gets a certificate")
	}
	if !strings.Contains(out.String(), "evil") || !strings.Contains(out.String(), "worse") {
		t.Errorf("the log does not name the apps left out: %q", out.String())
	}
}

// TestTheTickOutlivesEveryError (decision 2): Python's keep_fresh ended for good at a ValueError.
func TestTheTickOutlivesEveryError(t *testing.T) {
	caddy := newFakeCaddy(t)
	var calls atomic.Int32
	e, _ := edgeOf(t, sourceFunc(func(context.Context) ([]hostworker.LiveApp, error) {
		switch calls.Add(1) {
		case 1:
			return nil, errors.New("a plan that is no JSON")
		case 2:
			caddy.set(func(c *fakeCaddy) { c.away = true })
		case 3:
			caddy.set(func(c *fakeCaddy) { c.away, c.status = false, 500 })
		case 4:
			caddy.set(func(c *fakeCaddy) { c.status = 0 })
			return []hostworker.LiveApp{{App: "no app"}}, nil
		}
		return []hostworker.LiveApp{liveApp("shop")}, nil
	}), caddy)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	var mu sync.Mutex
	var waits []time.Duration
	e.Sleep = func(ctx context.Context, d time.Duration) {
		mu.Lock()
		waits = append(waits, d)
		n := len(waits)
		mu.Unlock()
		if n >= 6 {
			cancel()
			<-ctx.Done()
		}
	}
	done := make(chan struct{})
	go func() { defer close(done); e.KeepFresh(ctx) }()
	select {
	case <-done:
	case <-time.After(10 * time.Second):
		t.Fatal("KeepFresh did not end with its context")
	}
	if calls.Load() != 6 || !e.Allowed("shop."+edgeDomain) {
		t.Errorf("%d refreshes, allowed %v; want 6 and the app served", calls.Load(), e.Allowed("shop."+edgeDomain))
	}
	for _, wait := range waits {
		if wait != hostworker.EdgeEvery {
			t.Errorf("waited %v, want %v", wait, hostworker.EdgeEvery)
		}
	}
}

// TestAStopEndsALoadThatHangs: Caddy that takes the request and never answers must not hold a stop or a job.
func TestAStopEndsALoadThatHangs(t *testing.T) {
	caddy := newFakeCaddy(t)
	caddy.set(func(c *fakeCaddy) { c.hold = true })
	e, _ := edgeOf(t, fixedSource(liveApp("shop")), caddy)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	tick, job := make(chan struct{}), make(chan struct{})
	go func() { defer close(tick); e.KeepFresh(ctx) }()
	eventually(t, "the load", func() bool { caddy.mu.Lock(); defer caddy.mu.Unlock(); return caddy.now == 1 })
	// A job's own context ends while it waits for its turn.
	jobCtx, jobEnd := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer jobEnd()
	go func() { defer close(job); e.Changed(jobCtx) }()
	ended := func(name string, done chan struct{}) {
		t.Helper()
		select {
		case <-done:
		case <-time.After(5 * time.Second):
			t.Errorf("%s did not end with its context", name)
		}
	}
	ended("the job's reload", job)
	cancel()
	ended("the tick", tick)
}

// TestRefreshesDoNotOvertakeEachOther: the tick's older list must not be loaded after a job's newer one.
func TestRefreshesDoNotOvertakeEachOther(t *testing.T) {
	caddy := newFakeCaddy(t)
	caddy.set(func(c *fakeCaddy) { c.slow = 5 * time.Millisecond })
	var n atomic.Int32
	e, _ := edgeOf(t, sourceFunc(func(context.Context) ([]hostworker.LiveApp, error) {
		return []hostworker.LiveApp{numbered(int(n.Add(1)))}, nil
	}), caddy)
	var wg sync.WaitGroup
	for range 12 {
		wg.Go(func() { e.Changed(context.Background()) })
	}
	wg.Wait()
	loads := caddy.loads()
	last := 0
	for _, config := range loads {
		number := numberOf(t, hostsIn(t, config)[0])
		if number < last {
			t.Errorf("list %d was loaded after list %d", number, last)
		}
		last = number
	}
	if caddy.max != 1 || len(loads) == 0 || last != int(n.Load()) {
		t.Errorf("%d loads at once, the last list is %d of %d; want one at a time and the newest last", caddy.max, last, n.Load())
	}
	if !e.Allowed(numbered(last).Host) || e.Allowed(numbered(last-1).Host) {
		t.Error("the hosts are not those of the last load")
	}
}

// TestTheDownloadsAreFetchedBeforeTheAppsAreLoaded: and their trouble leaves the old files and the apps served.
func TestTheDownloadsAreFetchedBeforeTheAppsAreLoaded(t *testing.T) {
	e, runner, _, caddy, out := edgeOnRunner(t)
	downloads, s, _ := newDownloads(t)
	offerFiles(s, "shop", map[string][]byte{"shop.exe": []byte("MZ")})
	e.Downloads = downloads
	e.Source = &hostworker.LiveReleases{Runner: runner, AppsDomain: edgeDomain, Downloads: downloads}
	releaseShop(t, runner)
	offered := func() {
		t.Helper()
		handlers := dig(t, subroutes(t, caddy.last(t), shopHost)[1], "handle").([]any)
		if len(handlers) != 3 || dig(t, handlers, 2, "root") != downloads.Folder("shop") {
			t.Errorf("the files = %v, want from %s", handlers, downloads.Folder("shop"))
		}
	}
	offered()
	s.set(func(s *standIn) { s.listErr = 500 })
	if apps, err := e.Refresh(context.Background()); err != nil || len(apps) != 1 {
		t.Errorf("Refresh = %v, %v; want the app although the downloads failed", apps, err)
	}
	offered()
	if !strings.Contains(out.String(), "the downloads could not be brought up to date: ") {
		t.Errorf("log = %q", out.String())
	}
}
