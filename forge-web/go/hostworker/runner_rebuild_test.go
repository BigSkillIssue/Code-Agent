package hostworker_test

// Building a release number again, and starting what a build left (review of UW06a, M3): a release's
// containers go before its folder is emptied, the live and the previous release are never built anew, and
// a kept release is checked for links before it starts again. No Python test: Python did none of this.

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/BigSkillIssue/Code-Agent/forge-web/go/hostworker"
	"github.com/BigSkillIssue/Code-Agent/forge-web/go/wire/host"
)

func TestAReleaseBuiltAgainLosesItsContainersFirst(t *testing.T) {
	for _, kind := range []host.JobKind{host.Release, host.Migrate} {
		t.Run(string(kind), func(t *testing.T) {
			r, d, dir := releasedUpTo(t, 1)
			// A worker that crashed while it started release 2 left these; the plan no longer names worker.
			old := filepath.Join(releaseDir(dir, "2"), "old.txt")
			writeUnder(t, old, "old")
			for _, service := range []string{"api", "worker"} {
				d.add("forge-shop-staging-"+service+"-r2", true, map[string]string{"forge.app": "shop", "forge.env": "staging",
					"forge.release": "2", "forge.service": service})
			}
			d.setHook(func(_ context.Context, args []string) (hostworker.DockerResult, error, bool) {
				if left := d.ofRelease(2); isRun(args, "forge.role=build") && len(left) != 0 {
					t.Errorf("release 2 is built while %q still mount its folder", left)
				} else if args[0] == "rm" && len(left) == 2 && !exists(old) {
					t.Errorf("the folder of release 2 was emptied before its containers were removed")
				}
				return pass()
			})
			if result := mustRun(t, r, shopJob(kind, 2, nil), sourceOf(t, dir, "2"), nil); !result.OK {
				t.Errorf("result = %+v", result)
			}
			if _, ok := d.container("forge-shop-staging-worker-r2"); ok || exists(old) {
				t.Errorf("something of the old release 2 is left")
			}
			if !d.running("forge-shop-staging-api-r1") && kind == host.Migrate {
				t.Errorf("a migration stopped the live release")
			}
		})
	}
}

func TestAReleaseInUseIsNotBuiltFromAnotherSource(t *testing.T) {
	for _, kind := range []host.JobKind{host.Release, host.Migrate} {
		for n, use := range map[int]string{2: "live", 1: "previous"} {
			for _, why := range []string{"another source", "no marker"} {
				t.Run(string(kind)+" of the "+use+" release, "+why, func(t *testing.T) {
					r, d, dir := releasedUpTo(t, 2)
					marker := filepath.Join(r.Folder("shop", host.Staging), "plans", itoa(n)+".built")
					source := sourceOf(t, dir, "other")
					if why == "no marker" { // nobody knows what it was built from, so it would be built anew too
						source = sourceOf(t, dir, itoa(n))
						if err := os.Remove(marker); err != nil {
							t.Fatal(err)
						}
					}
					was, _ := os.ReadFile(marker)
					before := len(d.callsOf(""))
					result := mustRun(t, r, shopJob(kind, n, nil), source, nil)
					if result.OK || result.Error != "release "+itoa(n)+" is in use and was built from another source" ||
						result.Hint != "deploy again to get a new release number" {
						t.Errorf("result = %+v", result)
					}
					if touched := d.changing(before); len(touched) != 0 {
						t.Errorf("docker ran %q", touched)
					}
					if data, err := os.ReadFile(filepath.Join(releaseDir(dir, itoa(n)), "server", "release.txt")); string(data) != itoa(n) {
						t.Errorf("the folder of release %d was touched: %q, %v", n, data, err)
					}
					if now, _ := os.ReadFile(marker); string(now) != string(was) {
						t.Errorf("plans/%d.built = %q, want it as it was: %q", n, now, was)
					}
					assertRelease(t, d, 2, true)
					assertRelease(t, d, 1, false)
					assertState(t, r, 2, 1)
				})
			}
		}
	}
}

func TestAKeptReleaseWithALinkIsNotStartedAgain(t *testing.T) {
	for _, kind := range []host.JobKind{host.Rollback, host.Start} {
		for link, want := range map[string]string{"web/dist": noMountWeb, "web": noMountWeb, "server": noMountAPI} {
			t.Run(string(kind)+" with a link at "+link, func(t *testing.T) {
				r, d, dir := releasedUpTo(t, 2)
				release, liveRuns := "1", true
				if kind == host.Start {
					release, liveRuns = "2", false
					mustRun(t, r, shopJob(host.Stop, 0, nil), "", nil)
				}
				plantLink(t, filepath.Join(releaseDir(dir, release), filepath.FromSlash(link)))
				result := mustRun(t, r, shopJob(kind, 0, nil), "", nil)
				if result.OK || result.Error != want {
					t.Errorf("result = %+v, want %q", result, want)
				}
				if started := d.callsOf("start"); len(started) != 0 {
					t.Errorf("started %q", started)
				}
				assertRelease(t, d, 1, false)
				assertRelease(t, d, 2, liveRuns)
				assertState(t, r, 2, 1)
			})
		}
	}
}
