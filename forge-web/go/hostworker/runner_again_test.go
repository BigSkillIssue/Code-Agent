package hostworker_test

// Deploying the live release once more, from the same source (UW06a's fix round, point 1): its containers start
// where they do not run, their health is checked, and nothing is removed or built, so an app that runs is never
// down for it. Another source is refused (runner_rebuild_test.go). Python removed and made them again.

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"testing"

	"github.com/BigSkillIssue/Code-Agent/forge-web/go/hostworker"
	"github.com/BigSkillIssue/Code-Agent/forge-web/go/wire/host"
)

// liveServices are both services of release 2.
func liveServices(api, web bool) []host.ServiceState {
	return []host.ServiceState{{Name: "api", Container: "forge-shop-staging-api-r2", Healthy: api},
		{Name: "web", Container: "forge-shop-staging-web-r2", Healthy: web}}
}

// onlyStarts checks that since the first n calls docker started containers and changed nothing else.
func onlyStarts(t *testing.T, d *dockerStandIn, n int) {
	t.Helper()
	for _, c := range d.changing(n) {
		if c[0] != "start" {
			t.Errorf("docker %q: nothing may be removed, stopped or made", c)
		}
	}
	for _, c := range d.callsOf("")[n:] {
		if (c[0] == "network" || c[0] == "volume") && c[1] != "inspect" && c[1] != "ls" {
			t.Errorf("docker %q", c)
		}
	}
}

func TestTheLiveReleaseAgainOnlyStarts(t *testing.T) {
	for _, was := range []string{"running", "stopped by a job", "stopped with its database"} {
		t.Run(was, func(t *testing.T) {
			r, d, dir := releasedUpTo(t, 2)
			switch was {
			case "stopped by a job":
				mustRun(t, r, shopJob(host.Stop, 0, nil), "", nil)
			case "stopped with its database":
				for _, name := range []string{shopDB, "forge-shop-staging-api-r2", "forge-shop-staging-web-r2"} {
					d.setRunning(t, name, false)
				}
			}
			marker := filepath.Join(r.Folder("shop", host.Staging), "plans", "2.built")
			built, _ := os.ReadFile(marker)
			var seen changes
			r.OnChange = seen.hook
			d.mu.Lock()
			d.health = nil
			d.mu.Unlock()
			n := len(d.callsOf(""))
			result := mustRun(t, r, deployJob(2, nil), sourceOf(t, dir, "2"), map[string]string{"MAPS_KEY": "s3cr3t"})
			if !result.OK || result.Release != 2 || result.RolledBack || !reflect.DeepEqual(result.Services, liveServices(true, true)) {
				t.Errorf("result = %+v, want ok with both services", result)
			}
			onlyStarts(t, d, n)
			assertRelease(t, d, 2, true)
			assertRelease(t, d, 1, false)
			assertState(t, r, 2, 1)
			if !d.running(shopDB) {
				t.Errorf("the database does not run")
			}
			d.mu.Lock()
			asked := len(d.health)
			d.mu.Unlock()
			if asked != 2 {
				t.Errorf("the health of %d services was checked, want 2", asked)
			}
			if now, err := os.ReadFile(marker); err != nil || !slices.Equal(now, built) {
				t.Errorf("plans/2.built = %q, %v; want it as it was", now, err)
			}
			if !exists(filepath.Join(releaseDir(dir, "2"), "server", "release.txt")) {
				t.Errorf("the release's folder was emptied")
			}
			if seen.count() != 1 {
				t.Errorf("the edge was told %d times, want once", seen.count())
			}
		})
	}
}

// TestTheLiveReleaseAgainStaysWhenItIsNotHealthy: what is wrong is said, and the live release is left alone; no
// other release could take its place.
func TestTheLiveReleaseAgainStaysWhenItIsNotHealthy(t *testing.T) {
	for _, tc := range []struct {
		name string
		arm  func(r *hostworker.HostRunner, d *dockerStandIn)
		left int // containers of release 2 that are there and run
	}{
		{"not healthy", func(r *hostworker.HostRunner, _ *dockerStandIn) { webHealth(r, func() {}, false) }, 2},
		{"docker cannot start it", func(_ *hostworker.HostRunner, d *dockerStandIn) {
			d.setHook(answers(reply{having("start", "forge-shop-staging-web-r2"), res(1, "", "Error response from daemon: no space left on device")}))
		}, 2},
		{"its container is gone", func(_ *hostworker.HostRunner, d *dockerStandIn) {
			d.mu.Lock()
			defer d.mu.Unlock()
			delete(d.containers, "forge-shop-staging-web-r2")
		}, 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r, d, dir := releasedUpTo(t, 2)
			tc.arm(r, d)
			n := len(d.callsOf(""))
			result := mustRun(t, r, deployJob(2, nil), sourceOf(t, dir, "2"), nil)
			if result.OK || result.RolledBack || result.Release != 2 || !reflect.DeepEqual(result.Services, liveServices(true, false)) ||
				result.Error != "web did not get healthy; the live release stays as it is" {
				t.Errorf("result = %+v", result)
			}
			onlyStarts(t, d, n)
			running := 0
			for _, name := range d.ofRelease(2) {
				if d.running(name) {
					running++
				}
			}
			if running != tc.left {
				t.Errorf("%d containers of the live release run, want %d", running, tc.left)
			}
			assertRelease(t, d, 1, false)
			assertState(t, r, 2, 1)
		})
	}
}

func TestTheLiveReleaseAgainCutOffKeepsRunning(t *testing.T) {
	r, d, dir := releasedUpTo(t, 2)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	webHealth(r, cancel, false)
	n := len(d.callsOf(""))
	if result, err := r.Run(ctx, deployJob(2, nil), sourceOf(t, dir, "2"), nil); result.OK || !errors.Is(err, context.Canceled) {
		t.Errorf("Run = %+v, %v", result, err)
	}
	onlyStarts(t, d, n)
	assertRelease(t, d, 2, true)
	assertState(t, r, 2, 1)
}

func TestTheLiveReleaseAgainWithALinkIsNotStarted(t *testing.T) {
	r, d, dir := releasedUpTo(t, 2)
	plantLink(t, filepath.Join(releaseDir(dir, "2"), "web", "dist"))
	n := len(d.callsOf(""))
	if result := mustRun(t, r, deployJob(2, nil), sourceOf(t, dir, "2"), nil); result.OK || result.Error != noMountWeb {
		t.Errorf("result = %+v, want %q", result, noMountWeb)
	}
	if starts := withLabel(d.callsOf("")[n:], "start"); len(starts) != 0 {
		t.Errorf("started %q", starts)
	}
	onlyStarts(t, d, n)
	assertRelease(t, d, 2, true)
	assertState(t, r, 2, 1)
}
