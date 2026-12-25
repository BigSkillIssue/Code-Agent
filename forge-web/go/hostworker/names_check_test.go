package hostworker_test

// Doctor's check of names under gVisor (UW06a's fix round, point 9): a container with every flag an app gets, on the
// build network and with the worker's resolv.conf, looks a public name up. It is asked only where the checks before
// it say that such a container can run at all. No Python test: Python's doctor passed hosts whose builds could not
// find a package index.

import (
	"context"
	"errors"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/BigSkillIssue/Code-Agent/forge-web/go/hostworker"
)

// looksUp matches the container that looks a name up.
func looksUp(args []string) bool {
	return args[0] == "run" && argAfter(args, "--network") == "forge-build" && strings.Contains(strings.Join(args, " "), "pypi.org")
}

func TestDoctorLooksANameUpUnderGvisor(t *testing.T) {
	d := readyDocker()
	data := t.TempDir()
	if err := hostworker.WriteResolvConf(data, []string{"9.9.9.9"}); err != nil {
		t.Fatal(err)
	}
	checksAre(t, "a ready host", hostworker.DockerChecks(context.Background(), d, "example.org/test:1", true, hostworker.ResolvConf(data)),
		okGvisor, okUserns, okWorker, okSandbox, okNetwork, okNames)
	calls := d.callsOf("run")
	last := calls[len(calls)-1]
	want := cat([]string{"run", "--rm"}, hardenedAs("1000:1000"), []string{"--read-only", "--network", "forge-build"}, resolvMount(data),
		[]string{"--pids-limit", "64", "--memory", "64m", "example.org/test:1"})
	// The command is the image's own; which one is the implementation's choice, but it names pypi.org.
	if len(last) <= len(want) || !slices.Equal(last[:len(want)], want) || !looksUp(last) {
		t.Errorf("the look-up =\n%q\nwant\n%q and a command with pypi.org", last, want)
	}
	if got := d.limitOf(looksUp); got <= 0 || got > 300 {
		t.Errorf("the look-up has %d s, want a limit of at most 300", got)
	}
}

func TestDoctorSaysWhatToDoWithoutNames(t *testing.T) {
	long := strings.Repeat("ß", 400) + "can't resolve 'pypi.org'"
	for name, tc := range map[string]struct {
		prepare func(d *dockerStandIn)
		why     string
	}{
		"not found": {func(d *dockerStandIn) { d.hook = answers(reply{looksUp, res(1, "", long)}) }, long[len(long)-len("can't resolve 'pypi.org'"):]},
		"it hangs": {func(d *dockerStandIn) {
			d.hook = func(ctx context.Context, args []string) (hostworker.DockerResult, error, bool) {
				return tookTooLong(ctx, "run"), nil, looksUp(args)
			}
		}, "docker run took longer than "},
		"no docker any more": {func(d *dockerStandIn) {
			d.hook = func(_ context.Context, args []string) (hostworker.DockerResult, error, bool) {
				return hostworker.DockerResult{}, errDocker, looksUp(args)
			}
		}, errDocker.Error()},
	} {
		t.Run(name, func(t *testing.T) {
			d := readyDocker()
			tc.prepare(d)
			checks := dockerChecks(t, d, hostworker.TestImage, true)
			if len(checks) != 6 {
				t.Fatalf("checks =\n%s", hostworker.Report(checks))
			}
			checksAre(t, "the others", checks[:5], okGvisor, okUserns, okWorker, okSandbox, okNetwork)
			c := checks[5]
			if c.Name != "names" || c.OK || !strings.HasPrefix(c.Detail, "a gVisor container does not find pypi.org: ") ||
				!strings.Contains(c.Detail, tc.why) || len([]rune(c.Detail)) > 400 {
				t.Errorf("check = %+v", c)
			}
			if !strings.Contains(c.Fix, "--dns") || !strings.Contains(c.Fix, "firewall") {
				t.Errorf("fix = %q, want run's --dns and the firewall named", c.Fix)
			}
		})
	}

	// No resolv.conf: docker says so, and the container never starts.
	checks := hostworker.DockerChecks(context.Background(), readyDocker(), hostworker.TestImage, true, filepath.Join(t.TempDir(), "resolv.conf"))
	if len(checks) != 6 || checks[5].OK || !strings.Contains(checks[5].Detail, "bind source path does not exist") {
		t.Errorf("without a resolv.conf:\n%s", hostworker.Report(checks))
	}
}

func TestNamesAreAskedOnlyWhereTheRestWorks(t *testing.T) {
	for name, prepare := range map[string]func(d *dockerStandIn){
		"no gVisor":            func(d *dockerStandIn) { d.runtimes = []string{"runc"} },
		"the sandbox fails":    func(d *dockerStandIn) { d.fail[hostworker.TestImage] = true },
		"no build network":     func(d *dockerStandIn) { d.mu.Lock(); defer d.mu.Unlock(); delete(d.networks, "forge-build") },
		"another build subnet": func(d *dockerStandIn) { d.addNetwork("forge-build", nil, "172.18.0.0/16") },
		"no docker for networks": func(d *dockerStandIn) {
			d.hook = func(_ context.Context, args []string) (hostworker.DockerResult, error, bool) {
				return hostworker.DockerResult{}, errors.New("docker: gone"), args[0] == "network"
			}
		},
	} {
		d := readyDocker()
		prepare(d)
		checks := dockerChecks(t, d, hostworker.TestImage, true)
		if d.indexOf(looksUp) >= 0 || slices.ContainsFunc(checks, func(c hostworker.Check) bool { return c.Name == "names" }) {
			t.Errorf("%s: names were asked:\n%s", name, hostworker.Report(checks))
		}
	}
	// Without userns-remap or as the wrong user containers do run, so names are asked.
	d := readyDocker()
	d.userns = false
	checksAre(t, "without userns-remap", dockerChecks(t, d, hostworker.TestImage, true),
		okGvisor, noUserns, okWorker, okSandbox, okNetwork, okNames)
}
