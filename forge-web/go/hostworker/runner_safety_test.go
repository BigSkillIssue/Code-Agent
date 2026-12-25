package hostworker_test

// Where Go is stricter than Python (the orchestrator's decisions; no Python test, Python accepts all this):
//   - 5: only the build network forge-build;
//   - 6: no root or output Docker would read as more than a path (":", ",", control characters), and no env
//     value that could add a line to an env file ("\n", "\r", NUL); the error names the key, never the value;
//   - 7: throwaway containers carry --label forge.job=<id>, and a cancelled job removes what still runs.

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/BigSkillIssue/Code-Agent/forge-web/go/wire/host"
)

func TestOnlyTheForgeBuildNetworkIsAllowed(t *testing.T) {
	for _, network := range []string{"host", "bridge", "none", "forge-shop-staging"} {
		dir := t.TempDir()
		d := newDockerStandIn()
		job := deployJob(1, func(p *host.DeployPlan) { p.BuildImageNetwork = network })
		result := mustRun(t, runnerFor(dir, d), job, tarball(t, filepath.Join(dir, "s.tgz"), nil), nil)
		if result.OK || result.Error != "the plan names another build network" {
			t.Errorf("%s: result = %+v", network, result)
		}
		if runs := d.runs(); len(runs) != 0 {
			t.Errorf("%s: docker ran %q", network, runs)
		}
	}
}

func TestARootOrOutputDockerCannotMountIsRefused(t *testing.T) {
	for _, tc := range []struct {
		change  func(*host.DeployPlan)
		service string
	}{
		{func(p *host.DeployPlan) { p.Services[0].Root = "server:rw" }, "api"},
		{func(p *host.DeployPlan) { p.Services[0].Root = "server,readonly=false" }, "api"},
		{func(p *host.DeployPlan) { p.Services[0].Root = "ser\nver" }, "api"},
		{func(p *host.DeployPlan) { p.Services[0].Root = "ser\x00ver" }, "api"},
		{func(p *host.DeployPlan) { p.Services[1].Output = "dist:/etc" }, "web"},
		{func(p *host.DeployPlan) { p.Services[1].Output = "dist,bind-propagation=shared" }, "web"},
		{func(p *host.DeployPlan) { p.Services[1].Output = "dist\t" }, "web"},
	} {
		dir := t.TempDir()
		d := newDockerStandIn()
		result := mustRun(t, runnerFor(dir, d), deployJob(1, tc.change), tarball(t, filepath.Join(dir, "s.tgz"), nil), nil)
		want := "the service " + tc.service + " has a root or output Docker cannot mount"
		if result.OK || result.Error != want {
			t.Errorf("result = %+v, want %q", result, want)
		}
		if runs := d.runs(); len(runs) != 0 {
			t.Errorf("docker ran %q", runs)
		}
	}
}

func TestEnvValuesThatWouldAddALineAreRefusedByName(t *testing.T) {
	for _, tc := range []struct {
		name   string
		change func(*host.DeployPlan)
		values map[string]string
		key    string
	}{
		{"setting with \\n", func(p *host.DeployPlan) { p.Services[0].Env["LOG_LEVEL"] = "info\nEVIL=injected" }, nil, "LOG_LEVEL"},
		{"secret with \\r", nil, map[string]string{"MAPS_KEY": "s3cr3t\rEVIL=injected"}, "MAPS_KEY"},
		{"secret with NUL", nil, map[string]string{"MAPS_KEY": "s3cr3t\x00EVIL=injected"}, "MAPS_KEY"},
	} {
		dir := t.TempDir()
		d := newDockerStandIn()
		result := mustRun(t, runnerFor(dir, d), deployJob(1, tc.change), tarball(t, filepath.Join(dir, "s.tgz"), nil), tc.values)
		want := "the value of " + tc.key + " holds a line break or a NUL"
		if result.OK || result.Error != want {
			t.Errorf("%s: result = %+v, want %q", tc.name, result, want)
		}
		all := result.Error + result.Hint + result.LogTail
		if strings.Contains(all, "EVIL") || strings.Contains(all, "s3cr3t") || strings.Contains(all, "injected") {
			t.Errorf("%s: the result shows the value: %+v", tc.name, result)
		}
		d.mu.Lock()
		for _, seen := range d.envSeen {
			if strings.Contains(seen.text, "EVIL") {
				t.Errorf("%s: docker read an env file with the value: %q", tc.name, seen.text)
			}
		}
		d.mu.Unlock()
		for _, name := range []string{"forge-shop-staging-api-r1", "forge-shop-staging-web-r1"} {
			if d.running(name) {
				t.Errorf("%s: %s runs", tc.name, name)
			}
		}
		if left, _ := os.ReadDir(filepath.Join(dir, "host", "tmp")); len(left) != 0 {
			t.Errorf("%s: env files are left: %v", tc.name, left)
		}
	}
}

func TestASecretTheServiceDoesNotNameIsLeftOut(t *testing.T) {
	dir := t.TempDir()
	d := newDockerStandIn()
	values := map[string]string{"MAPS_KEY": "s3cr3t", "OTHER": "not\nmine"}
	result := mustRun(t, runnerFor(dir, d), deployJob(1, nil), tarball(t, filepath.Join(dir, "s.tgz"), nil), values)
	if !result.OK {
		t.Fatalf("result = %+v", result)
	}
	for _, name := range []string{"forge-shop-staging-api-r1", "forge-shop-staging-web-r1"} {
		if strings.Contains(d.envFile(name), "OTHER") {
			t.Errorf("%s got a secret it does not name", name)
		}
	}
}

func TestThrowawayContainersCarryTheJobsLabel(t *testing.T) {
	dir := t.TempDir()
	d := newDockerStandIn()
	r := runnerFor(dir, d)
	files := func(p *host.DeployPlan) { p.StorageGB = 1 }
	mustRun(t, r, shopJob(host.Migrate, 1, files), tarball(t, filepath.Join(dir, "s.tgz"), nil), nil)
	mustRun(t, r, deployJob(1, files), tarball(t, filepath.Join(dir, "s.tgz"), nil), nil)
	label := "forge.job=" + jobA
	for _, call := range d.runs() {
		throwaway := slices.Contains(call, "--rm")
		has := slices.Contains(call, label)
		if throwaway != has {
			t.Errorf("throwaway %v, label %v: %q", throwaway, has, call)
		}
		if has && call[slices.Index(call, label)-1] != "--label" {
			t.Errorf("forge.job is not a label: %q", call)
		}
	}
	if n := len(withLabel(d.runs(), label)); n != 4 {
		t.Errorf("%d throwaway runs carry the label, want 4 (two builds, the migration, the files' chown)", n)
	}
}

func TestACancelledJobRemovesItsThrowawayContainers(t *testing.T) {
	for _, how := range []string{"cancel", "deadline"} {
		dir := t.TempDir()
		d := newDockerStandIn()
		d.block = func(args []string) bool { return slices.Contains(args, "forge.role=build") }
		d.blocked = make(chan []string, 1)
		r := runnerFor(dir, d)
		var ctx context.Context
		var cancel context.CancelFunc
		if how == "deadline" {
			ctx, cancel = context.WithTimeout(context.Background(), 500*time.Millisecond)
		} else {
			ctx, cancel = context.WithCancel(context.Background())
		}
		done := runAsync(r, ctx, deployJob(1, nil), tarball(t, filepath.Join(dir, "s.tgz"), nil))
		select {
		case <-d.blocked:
		case <-time.After(10 * time.Second):
			t.Fatalf("%s: the build did not start", how)
		}
		if how == "cancel" {
			cancel()
		}
		o := waitFor(t, "a cancelled release", done)
		cancel()
		want := context.Canceled
		if how == "deadline" {
			want = context.DeadlineExceeded
		}
		if !errors.Is(o.err, want) {
			t.Errorf("%s: Run = %+v, %v; want %v", how, o.result, o.err, want)
		}
		if !d.called("ps", "-aq", "--filter", "label=forge.job="+jobA) || !d.called("rm", "-f", "rm-1") {
			t.Errorf("%s: no clean-up with a fresh context: %q", how, d.callsOf(""))
		}
		for _, name := range d.containerNames() {
			if c, _ := d.container(name); c.labels["forge.job"] != "" {
				t.Errorf("%s: %s of the job is left", how, name)
			}
		}
	}
}

// M6: shop's service production-web in staging would have the container of shop-staging's web in production.
func TestAServiceNameThatReadsAsAnEnvironmentIsReserved(t *testing.T) {
	for _, kind := range []host.JobKind{host.Release, host.Migrate} {
		for _, name := range []string{"staging-web", "production-web", "production-"} {
			dir := t.TempDir()
			d := newDockerStandIn()
			job := shopJob(kind, 1, func(p *host.DeployPlan) { p.Services[1].Name = name })
			result := mustRun(t, runnerFor(dir, d), job, sourceOf(t, dir, "1"), nil)
			if result.OK || result.Error != "the service name "+name+" is reserved" ||
				result.Hint != "a service name must not start with staging- or production-" {
				t.Errorf("%s of %s: result = %+v", kind, name, result)
			}
			if touched := d.changing(0); len(touched) != 0 {
				t.Errorf("%s of %s: docker ran %q", kind, name, touched)
			}
		}
	}
	for _, name := range []string{"staging", "production", "stagingweb", "web-staging-x"} {
		dir := t.TempDir()
		job := deployJob(1, func(p *host.DeployPlan) { p.Services[1].Name = name })
		if result := mustRun(t, runnerFor(dir, newDockerStandIn()), job, sourceOf(t, dir, "1"), nil); !result.OK {
			t.Errorf("a service named %s: result = %+v, want ok", name, result)
		}
	}
}
