package hostworker_test

// Helpers of the tests of UW06a's review, round 1 (API-UW06a.md, Round 1): releases with a source of their
// own, containers and links planted in between, and what a job may not have touched.

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/BigSkillIssue/Code-Agent/forge-web/go/hostworker"
	"github.com/BigSkillIssue/Code-Agent/forge-web/go/wire/host"
)

const (
	filesOfShop = "forge-shop-staging-files"
	noMountWeb  = "the service web has a root or output Docker cannot mount"
	noMountAPI  = "the service api has a root or output Docker cannot mount"
)

// answer is what a hook returns.
type answer func(ctx context.Context, args []string) (hostworker.DockerResult, error, bool)

// pass leaves the call to the stand-in.
func pass() (hostworker.DockerResult, error, bool) { return hostworker.DockerResult{}, nil, false }

// sourceOf is a source that no other name has: its server/release.txt holds the name.
func sourceOf(t *testing.T, dir, name string) string {
	t.Helper()
	return tarball(t, filepath.Join(dir, name+".tgz"), map[string]string{"server/release.txt": name})
}

// releasedUpTo is a runner after the releases 1 to n of shop in staging, each from sourceOf its number.
func releasedUpTo(t *testing.T, n int) (*hostworker.HostRunner, *dockerStandIn, string) {
	t.Helper()
	dir := t.TempDir()
	d := newDockerStandIn()
	r := runnerFor(dir, d)
	for i := 1; i <= n; i++ {
		if res := mustRun(t, r, deployJob(i, nil), sourceOf(t, dir, itoa(i)), nil); !res.OK {
			t.Fatalf("release %d = %+v", i, res)
		}
	}
	return r, d, dir
}

// add puts a container into the stand-in, as one that docker made without the runner's knowing.
func (d *dockerStandIn) add(name string, running bool, labels map[string]string, mounts ...string) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.containers[name] = &standInContainer{labels: labels, running: running, mounts: mounts}
	d.order = append(d.order, name)
}

// setHook replaces the stand-in's hook.
func (d *dockerStandIn) setHook(hook answer) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.hook = hook
}

// ofRelease are shop's service containers in staging of this release.
func (d *dockerStandIn) ofRelease(release int) []string {
	var names []string
	for _, name := range d.containerNames() {
		if c, _ := d.container(name); c.labels["forge.release"] == itoa(release) {
			names = append(names, name)
		}
	}
	return names
}

// assertRelease checks that both services of the release exist and run (or are kept stopped).
func assertRelease(t *testing.T, d *dockerStandIn, release int, running bool) {
	t.Helper()
	names := d.ofRelease(release)
	if len(names) != 2 {
		t.Errorf("containers of release %d = %q, want api and web", release, names)
	}
	for _, name := range names {
		if d.running(name) != running {
			t.Errorf("%s runs = %v, want %v", name, !running, running)
		}
	}
}

// assertState checks which releases are live and previous (0: none).
func assertState(t *testing.T, r *hostworker.HostRunner, live, previous int) {
	t.Helper()
	is := func(p *int, want int) bool { return (p == nil && want == 0) || intIs(p, want) }
	if s := mustState(t, r, host.Staging); !is(s.Live, live) || !is(s.Previous, previous) {
		t.Errorf("state = %+v, want live %d, previous %d", s, live, previous)
	}
}

// changing are the calls since the first n that start, stop, make or remove a container.
func (d *dockerStandIn) changing(n int) [][]string {
	var found [][]string
	for _, c := range d.callsOf("")[n:] {
		if slices.Contains([]string{"run", "rm", "start", "stop"}, c[0]) {
			found = append(found, c)
		}
	}
	return found
}

// isRun says whether args are a `docker run` with this argument.
func isRun(args []string, with string) bool { return args[0] == "run" && slices.Contains(args, with) }

// plantLink replaces what is at path with a link to a folder outside that looks like it.
func plantLink(t *testing.T, path string) {
	t.Helper()
	outside := t.TempDir()
	if err := os.MkdirAll(filepath.Join(outside, "dist"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.RemoveAll(path); err != nil {
		t.Fatal(err)
	}
	symlinkOrSkip(t, outside, path)
}

// writeUnder writes a small file and the folders above it.
func writeUnder(t *testing.T, path, text string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
		t.Fatal(err)
	}
}

// exists says whether something is at path (a link counts).
func exists(path string) bool {
	_, err := os.Lstat(path)
	return err == nil
}
