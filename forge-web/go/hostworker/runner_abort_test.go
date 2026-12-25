package hostworker_test

// Releases and rollbacks that end early (review of UW06a, M1 and M2). Until the new release is healthy, a
// failure takes back all it started and the live one stays; from then on the switch is finished, even when
// the job's context ends. No Python test: there a cut-off job left both releases running.

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/BigSkillIssue/Code-Agent/forge-web/go/hostworker"
	"github.com/BigSkillIssue/Code-Agent/forge-web/go/wire/host"
)

var errDocker = errors.New("fork/exec docker: too many open files")

// webHealth makes the health check of web call do and answer ok; api is healthy.
func webHealth(r *hostworker.HostRunner, do func(), ok bool) {
	r.Health = func(_ context.Context, url string, _ time.Duration) bool {
		if strings.Contains(url, ":8080") {
			do()
			return ok
		}
		return true
	}
}

func TestAReleaseThatFailsAfterItsFirstStartLeavesNoContainer(t *testing.T) {
	const web = "forge-shop-staging-web-r2"
	for _, tc := range []struct {
		name   string
		cutOff bool
		arm    func(t *testing.T, r *hostworker.HostRunner, d *dockerStandIn, cancel func())
	}{
		{"cut off in the second health check", true, func(_ *testing.T, r *hostworker.HostRunner, _ *dockerStandIn, cancel func()) {
			webHealth(r, cancel, false)
		}},
		{"cut off in the second docker run", true, func(_ *testing.T, _ *hostworker.HostRunner, d *dockerStandIn, cancel func()) {
			d.setHook(func(_ context.Context, args []string) (hostworker.DockerResult, error, bool) {
				if !isRun(args, web) {
					return pass()
				}
				d.add(web, true, labelsOf(args)) // the daemon made it; only the client was killed
				cancel()
				return hostworker.DockerResult{}, context.Canceled, true
			})
		}},
		{"cut off while the logs are read", true, func(_ *testing.T, r *hostworker.HostRunner, d *dockerStandIn, cancel func()) {
			webHealth(r, func() {}, false)
			d.setHook(func(_ context.Context, args []string) (hostworker.DockerResult, error, bool) {
				if args[0] != "logs" {
					return pass()
				}
				cancel()
				return hostworker.DockerResult{}, context.Canceled, true
			})
		}},
		{"docker cannot run the second service", false, func(_ *testing.T, _ *hostworker.HostRunner, d *dockerStandIn, _ func()) {
			d.setHook(func(_ context.Context, args []string) (hostworker.DockerResult, error, bool) {
				if !isRun(args, web) {
					return pass()
				}
				return hostworker.DockerResult{}, errDocker, true
			})
		}},
		{"docker cannot inspect the second service", false, func(_ *testing.T, _ *hostworker.HostRunner, d *dockerStandIn, _ func()) {
			d.setHook(func(_ context.Context, args []string) (hostworker.DockerResult, error, bool) {
				if args[0] != "inspect" || !slices.Contains(args, web) {
					return pass()
				}
				return hostworker.DockerResult{}, errDocker, true
			})
		}},
		{"the plan cannot be kept", false, func(t *testing.T, r *hostworker.HostRunner, _ *dockerStandIn, _ func()) {
			writeUnder(t, filepath.Join(r.Folder("shop", host.Staging), "plans", "2.json", "x"), "in the way")
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r, d, dir := releasedUpTo(t, 1)
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			tc.arm(t, r, d, cancel)
			result, err := r.Run(ctx, deployJob(2, nil), sourceOf(t, dir, "2"), nil)
			if result.OK || (tc.cutOff && !errors.Is(err, context.Canceled)) {
				t.Errorf("Run = %+v, %v", result, err)
			}
			if left := d.ofRelease(2); len(left) != 0 {
				t.Errorf("release 2 left %q", left)
			}
			assertRelease(t, d, 1, true)
			assertState(t, r, 1, 0)
		})
	}
}

func TestALinkInAnyServiceStopsTheReleaseBeforeItsFirstStart(t *testing.T) {
	r, d, dir := releasedUpTo(t, 1)
	d.setHook(func(_ context.Context, args []string) (hostworker.DockerResult, error, bool) {
		if isRun(args, "forge.role=build") && slices.Contains(args, "runtime/static:1") {
			plantLink(t, filepath.Join(releaseDir(dir, "2"), "web", "dist"))
		}
		return pass()
	})
	result := mustRun(t, r, deployJob(2, nil), sourceOf(t, dir, "2"), nil)
	if result.OK || result.Error != noMountWeb {
		t.Errorf("result = %+v, want %q", result, noMountWeb)
	}
	if started := withLabel(d.runs(), "forge.release=2"); len(started) != 0 {
		t.Errorf("started before every service was checked: %q", started)
	}
	if left := d.ofRelease(2); len(left) != 0 {
		t.Errorf("release 2 left %q", left)
	}
	assertRelease(t, d, 1, true)
	assertState(t, r, 1, 0)
}

func TestARollbackThatFailsStopsWhatItStarted(t *testing.T) {
	const web = "forge-shop-staging-web-r1"
	for _, how := range []string{"cut off in the health check", "cut off in docker start", "docker cannot start"} {
		t.Run(how, func(t *testing.T) {
			r, d, _ := releasedUpTo(t, 2)
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			if how == "cut off in the health check" {
				webHealth(r, cancel, false)
			}
			d.setHook(func(_ context.Context, args []string) (hostworker.DockerResult, error, bool) {
				if args[0] != "start" || args[len(args)-1] != web {
					return pass()
				}
				switch how {
				case "cut off in docker start":
					d.mu.Lock()
					d.containers[web].running = true // the daemon started it; only the client was killed
					d.mu.Unlock()
					cancel()
					return hostworker.DockerResult{}, context.Canceled, true
				case "docker cannot start":
					return hostworker.DockerResult{}, errDocker, true
				}
				return pass()
			})
			if result, err := r.Run(ctx, shopJob(host.Rollback, 0, nil), "", nil); result.OK || (ctx.Err() != nil && !errors.Is(err, context.Canceled)) {
				t.Errorf("Run = %+v, %v", result, err)
			}
			assertRelease(t, d, 1, false) // stopped again, and kept for the next rollback
			assertRelease(t, d, 2, true)
			assertState(t, r, 2, 1)
		})
	}
}

func TestAHealthyReleaseIsSwitchedToEvenWhenTheJobEnds(t *testing.T) {
	for _, tc := range []struct {
		kind     host.JobKind
		releases int
		from, to int
	}{{host.Release, 1, 1, 2}, {host.Rollback, 2, 2, 1}} {
		for _, moment := range []string{"health", "ps", "stop"} {
			t.Run(string(tc.kind)+" ends at "+moment, func(t *testing.T) {
				r, d, dir := releasedUpTo(t, tc.releases)
				ctx, cancel := context.WithCancel(context.Background())
				defer cancel()
				if moment == "health" {
					webHealth(r, cancel, true) // healthy, and the job's time is over
				}
				d.setHook(func(call context.Context, args []string) (hostworker.DockerResult, error, bool) {
					if args[0] == moment && (moment == "stop" || slices.Contains(args, "label=forge.release="+itoa(tc.from))) {
						cancel()
					}
					if call.Err() != nil {
						return hostworker.DockerResult{}, call.Err(), true
					}
					return pass()
				})
				told := []error{}
				r.OnChange = func(ctx context.Context) { told = append(told, ctx.Err()) }
				job, source := shopJob(tc.kind, 2, nil), ""
				if tc.kind == host.Release {
					source = sourceOf(t, dir, "2")
				}
				result, err := r.Run(ctx, job, source, nil)
				if ctx.Err() == nil {
					t.Fatalf("the job was not cut off")
				}
				if err != nil || !result.OK || result.Release != int64(tc.to) || len(result.Services) != 2 {
					t.Errorf("Run = %+v, %v; want ok, release %d", result, err, tc.to)
				}
				assertRelease(t, d, tc.from, false)
				assertRelease(t, d, tc.to, true)
				assertState(t, r, tc.to, tc.from)
				if len(told) != 1 || told[0] != nil {
					t.Errorf("the edge was told %v, want once, with a context that has not ended", told)
				}
			})
		}
	}
}

func TestAnOldestReleaseThatStaysDoesNotFailTheNewOne(t *testing.T) {
	for _, how := range []string{"docker ps", "docker rm", "its marker"} {
		t.Run(how, func(t *testing.T) {
			r, d, dir := releasedUpTo(t, 2)
			marker := filepath.Join(r.Folder("shop", host.Staging), "plans", "1.built")
			if how == "its marker" { // a folder that is not empty cannot be removed as a file
				if err := os.RemoveAll(marker); err != nil {
					t.Fatal(err)
				}
				writeUnder(t, filepath.Join(marker, "x"), "in the way")
			}
			d.setHook(func(_ context.Context, args []string) (hostworker.DockerResult, error, bool) {
				if (how == "docker ps" && args[0] == "ps" && slices.Contains(args, "label=forge.release=1")) ||
					(how == "docker rm" && args[0] == "rm" && slices.Contains(args, "forge-shop-staging-api-r1")) {
					return hostworker.DockerResult{}, errDocker, true
				}
				return pass()
			})
			var seen changes
			r.OnChange = seen.hook
			result, err := r.Run(context.Background(), deployJob(3, nil), sourceOf(t, dir, "3"), nil)
			if err != nil || !result.OK || result.Release != 3 || seen.count() != 1 {
				t.Errorf("Run = %+v, %v, edge told %d times; want ok and once", result, err, seen.count())
			}
			assertRelease(t, d, 3, true)
			assertRelease(t, d, 2, false)
			assertState(t, r, 3, 2)
			if how == "its marker" && !exists(releaseDir(dir, "1")) {
				t.Errorf("the folder of release 1 was removed before its build marker")
			}
		})
	}
}
