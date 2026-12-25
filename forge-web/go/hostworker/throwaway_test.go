package hostworker_test

// What throwaway containers and a volume that is just being made leave when something fails (review of
// UW06a, M4 and M5), and the clean-up of a crashed worker's containers at the start. No Python test.

import (
	"context"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/BigSkillIssue/Code-Agent/forge-web/go/hostworker"
	"github.com/BigSkillIssue/Code-Agent/forge-web/go/wire/host"
)

func withStorage(p *host.DeployPlan) { p.StorageGB = 1 }

func TestAThrowawayIsRemovedAfterEveryDockerFailure(t *testing.T) {
	for _, tc := range []struct {
		kind host.JobKind
		arg  string
	}{{host.Release, "forge.role=build"}, {host.Migrate, "forge.role=migrate"}, {host.Release, "chown"}} {
		for _, how := range []string{"exit 125", "no docker"} {
			t.Run(tc.arg+" "+how, func(t *testing.T) {
				dir := t.TempDir()
				d := newDockerStandIn()
				d.setHook(func(_ context.Context, args []string) (hostworker.DockerResult, error, bool) {
					if !isRun(args, tc.arg) {
						return pass()
					}
					d.add("orphan", true, labelsOf(args), valuesOf(args, "-v")...) // the client lost it, it runs on
					if how == "no docker" {
						return hostworker.DockerResult{}, errDocker, true
					}
					return res(125, "", "docker: error waiting for container: unexpected EOF"), nil, true
				})
				result, err := runnerFor(dir, d).Run(context.Background(), shopJob(tc.kind, 1, withStorage), sourceOf(t, dir, "1"), nil)
				if result.OK || (how == "exit 125" && err != nil) {
					t.Errorf("Run = %+v, %v", result, err)
				}
				if _, ok := d.container("orphan"); ok {
					t.Errorf("the container still runs")
				}
				if !d.called("ps", "-aq", "--filter", "label=forge.job="+jobA) || !d.called("rm", "-f", "orphan") {
					t.Errorf("no clean-up by the job's label: %q, %q", d.callsOf("ps"), d.callsOf("rm"))
				}
			})
		}
	}
}

// TestTheStartRemovesWhatCutOffJobsLeft: a crash leaves the containers of every kind of job (a build, a check's or a
// drill's database, an emulator, stopped ones too) and the networks of checks and drills; all carry forge.job.
func TestTheStartRemovesWhatCutOffJobsLeft(t *testing.T) {
	r, d, _ := releasedUpTo(t, 1)
	kept := d.containerNames()
	d.add("build-a", true, map[string]string{"forge.app": "shop", "forge.job": jobA})
	d.add("check-b-db", false, map[string]string{"forge.app": "blog", "forge.role": "database", "forge.job": jobB})
	d.add(phoneName, true, map[string]string{"forge.app": "lehm", "forge.role": "device", "forge.job": phoneID})
	d.addNetwork("forge-check-b", map[string]string{"forge.app": "blog", "forge.job": jobB}, "10.88.1.0/24")
	d.addNetwork("forge-drill-c", map[string]string{"forge.app": "shop", "forge.job": jobA}, "10.88.2.0/24")
	d.add("check-b-step", true, map[string]string{"forge.app": "blog", "forge.role": "check", "forge.job": jobB})
	d.mu.Lock()
	d.containers["check-b-step"].network = "forge-check-b" // Docker keeps the network until this one is gone
	d.mu.Unlock()
	d.addNetwork("a-neighbour", map[string]string{"com.docker.compose.project": "x"}, "10.88.3.0/24")
	if err := hostworker.CleanUpHost(context.Background(), r); err != nil {
		t.Errorf("CleanUp = %v", err)
	}
	if got := d.containerNames(); !slices.Equal(got, kept) {
		t.Errorf("containers = %q, want only the app's %q", got, kept)
	}
	if !d.called("ps", "-aq", "--filter", "label=forge.job") || !d.called("rm", "-f", "build-a", "check-b-db", phoneName, "check-b-step") {
		t.Errorf("calls = %q, %q", d.callsOf("ps"), d.callsOf("rm"))
	}
	for name, stays := range map[string]bool{"forge-check-b": false, "forge-drill-c": false, "forge-build": true, shopNet: true, "a-neighbour": true} {
		if d.hasNetwork(name) != stays {
			t.Errorf("the network %s is there: %v, want %v", name, !stays, stays)
		}
	}
	networkRemovals := func() int {
		return len(slices.DeleteFunc(d.callsOf("network"), func(c []string) bool { return c[1] != "rm" }))
	}
	networksGone := networkRemovals()
	removals := len(d.callsOf("rm"))
	if err := hostworker.CleanUpHost(context.Background(), r); err != nil || len(d.callsOf("rm")) != removals || networkRemovals() != networksGone {
		t.Errorf("a clean-up with nothing to do = %v, %q", err, d.callsOf("rm")[removals:])
	}
}

func TestDockerTroubleDoesNotKeepTheStartFromCleaningUp(t *testing.T) {
	for _, command := range []string{"ps", "rm", "network"} {
		for _, fails := range []answer{
			func(context.Context, []string) (hostworker.DockerResult, error, bool) {
				return res(1, "", "Cannot connect to the Docker daemon"), nil, true
			},
			func(context.Context, []string) (hostworker.DockerResult, error, bool) {
				return hostworker.DockerResult{}, errDocker, true
			},
		} {
			dir := t.TempDir()
			d := newDockerStandIn()
			d.add("build-a", true, map[string]string{"forge.job": jobA})
			d.setHook(func(ctx context.Context, args []string) (hostworker.DockerResult, error, bool) {
				if args[0] == command {
					return fails(ctx, args)
				}
				return pass()
			})
			r := runnerFor(dir, d)
			secret := filepath.Join(r.Data, "tmp", "0123456789abcdef.env")
			writeUnder(t, secret, "SECRET=x\n")
			_ = hostworker.CleanUpHost(context.Background(), r) // an error is only logged (cmd_cleanup_test.go)
			if exists(secret) {
				t.Errorf("docker %s fails: the env files stay", command)
			}
			if _, there := d.container("build-a"); there && command == "network" {
				t.Errorf("docker network fails: the job's container stays")
			}
		}
	}
}

// TestOneNetworkThatStaysDoesNotKeepTheOthers: something is still on it, as a container docker could not remove.
func TestOneNetworkThatStaysDoesNotKeepTheOthers(t *testing.T) {
	d := newDockerStandIn()
	r := runnerFor(t.TempDir(), d)
	for i, name := range []string{"forge-check-a", "forge-check-b", "forge-check-c"} {
		d.addNetwork(name, map[string]string{"forge.job": jobA}, "10.88."+itoa(i)+".0/24")
	}
	d.add("somebody", true, nil)
	d.mu.Lock()
	d.containers["somebody"].network = "forge-check-a"
	d.mu.Unlock()
	if err := hostworker.CleanUpHost(context.Background(), r); err == nil || !strings.Contains(err.Error(), "forge-check-a") {
		t.Errorf("CleanUp = %v, want docker's reason for the log", err)
	}
	if !d.hasNetwork("forge-check-a") || d.hasNetwork("forge-check-b") || d.hasNetwork("forge-check-c") {
		t.Errorf("networks left: %q", d.callsOf("network"))
	}
}

// TestEveryThrowawayCarriesItsJob: what is made for one job only, containers and networks, is found by its label
// after a crash, whatever job it was.
func TestEveryThrowawayCarriesItsJob(t *testing.T) {
	dr := newDrill(t)
	d, r, dir := dr.d, dr.r, dr.dir
	source := tarball(t, filepath.Join(dir, "s.tgz"), androidFiles())
	mustRun(t, r, shopJob(host.Check, 1, nil), source, nil)
	mustRun(t, r, shopJob(host.Migrate, 1, withStorage), source, nil)
	mustRun(t, r, deployJob(1, withStorage), source, nil)
	mustRun(t, r, shopJob(host.Archive, 0, nil), "", dr.values)
	mustRun(t, r, bundleJob(7), source, nil)
	dr.run(t, "a drill", dr.seal(t, goodBackup(t)))
	app := []string{shopDB, "forge-shop-staging-api-r1", "forge-shop-staging-web-r1"}
	for _, run := range d.runs() {
		labels := labelsOf(run)
		if kept := slices.Contains(app, argAfter(run, "--name")); kept != (labels["forge.job"] == "") || (!kept && labels["forge.job"] != jobA) {
			t.Errorf("forge.job is %q on %q", labels["forge.job"], run)
		}
	}
	for _, c := range d.callsOf("network") {
		if c[1] != "create" {
			continue
		}
		if kept := !slices.Contains(c, "--internal"); kept != (labelsOf(c)["forge.job"] == "") || (!kept && labelsOf(c)["forge.job"] != jobA) {
			t.Errorf("forge.job is %q on %q", labelsOf(c)["forge.job"], c)
		}
	}
	if len(d.internalNetworks()) != 2 {
		t.Errorf("internal networks = %q, want the check's and the drill's", d.internalNetworks())
	}
}

// TestAStepThatFailsKeepsTheChecksDatabase: M4's clean-up by the job's label takes the step's containers only.
func TestAStepThatFailsKeepsTheChecksDatabase(t *testing.T) {
	migrations := having("forge.role=check", "upgrade")
	for _, how := range []string{"its time is over", "exit 125"} {
		t.Run(how, func(t *testing.T) {
			dir := t.TempDir()
			d := newDockerStandIn()
			if how == "its time is over" {
				d.overtime = migrations
			}
			later := 0
			d.setHook(func(_ context.Context, args []string) (hostworker.DockerResult, error, bool) {
				if how == "exit 125" && migrations(args) {
					d.add("orphan", true, labelsOf(args), valuesOf(args, "-v")...)
					return res(125, "", "docker: error waiting for container: unexpected EOF"), nil, true
				}
				if isStep(args) && !migrations(args) {
					later++
					databases := 0
					for _, name := range d.containerNames() {
						c, _ := d.container(name)
						if c.labels["forge.role"] == "database" && c.running {
							databases++
						}
						if c.labels["forge.role"] == "check" {
							t.Errorf("the step's container %s is there when the next one starts", name)
						}
					}
					if databases != 1 {
						t.Errorf("%d databases run when the next step starts, want the check's", databases)
					}
				}
				return pass()
			})
			result := mustRun(t, runnerFor(dir, d), shopJob(host.Check, 1, nil), sourceOf(t, dir, "1"), nil)
			if result.OK || result.Error != "failed: api: migrations" || len(result.Checks) != 3 || later != 2 {
				t.Errorf("result = %+v after %d later steps; want only the migrations failed", result, later)
			}
			want := []string{"ps", "-aq", "--filter", "label=" + jobLabel, "--filter", "label=forge.role=check"}
			if !d.called(want...) {
				t.Errorf("ps calls = %q, want %q", d.callsOf("ps"), want)
			}
			nothingLeft(t, how, d, dir)
		})
	}
}

// chowns are the runs that hand a volume over.
func chowns(d *dockerStandIn) int { return len(withLabel(d.runs(), "chown")) }

func TestAVolumeThatWasNotHandedOverIsRemoved(t *testing.T) {
	for _, how := range []string{"cut off in volume create", "cut off in chown", "no docker for chown"} {
		t.Run(how, func(t *testing.T) {
			dir := t.TempDir()
			d := newDockerStandIn()
			r := runnerFor(dir, d)
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			d.setHook(func(_ context.Context, args []string) (hostworker.DockerResult, error, bool) {
				switch {
				case how == "cut off in volume create" && args[0] == "volume" && args[1] == "create":
					d.mu.Lock()
					d.volumes[filesOfShop] = true // the daemon made it; only the client was killed
					d.mu.Unlock()
					cancel()
					return hostworker.DockerResult{}, context.Canceled, true
				case how == "cut off in chown" && isRun(args, "chown"):
					d.add("chown", true, labelsOf(args), valuesOf(args, "-v")...) // in the volume's way until it is removed
					cancel()
					return hostworker.DockerResult{}, context.Canceled, true
				case how == "no docker for chown" && isRun(args, "chown"):
					return hostworker.DockerResult{}, errDocker, true
				}
				return pass()
			})
			source := sourceOf(t, dir, "1")
			if result, err := r.Run(ctx, deployJob(1, withStorage), source, nil); err == nil && result.OK {
				t.Errorf("Run = %+v, %v", result, err)
			}
			if left := d.volumeNames(); len(left) != 0 {
				t.Errorf("volumes = %q: the next job would take one nobody handed over", left)
			}
			d.setHook(nil)
			before := chowns(d)
			if again := mustRun(t, r, deployJob(1, withStorage), source, nil); !again.OK || chowns(d) != before+1 {
				t.Errorf("the next job = %+v with %d chown runs, want ok and one", again, chowns(d)-before)
			}
		})
	}
}

func TestAVolumeThatWasThereIsNeverRemoved(t *testing.T) {
	for name, inspect := range map[string]hostworker.DockerResult{
		"found":            res(0, "[{}]", ""),
		"daemon away":      res(1, "", "Cannot connect to the Docker daemon at unix:///var/run/docker.sock"),
		"inspect too slow": res(124, "", "docker volume took longer than 600s"),
	} {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			d := newDockerStandIn()
			d.volumes[filesOfShop] = true // the customers' files
			d.failing["chown"] = true
			d.setHook(func(_ context.Context, args []string) (hostworker.DockerResult, error, bool) {
				if slices.Equal(args, []string{"volume", "inspect", filesOfShop}) {
					return inspect, nil, true
				}
				return pass()
			})
			r := runnerFor(dir, d)
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			webHealth(r, cancel, false)
			if result, err := r.Run(ctx, deployJob(1, withStorage), sourceOf(t, dir, "1"), nil); err == nil && result.OK {
				t.Errorf("Run = %+v, %v", result, err)
			}
			if got := d.volumeNames(); !slices.Equal(got, []string{filesOfShop}) {
				t.Errorf("volumes = %q: the app's files are gone", got)
			}
		})
	}
}
