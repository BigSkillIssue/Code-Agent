package hostworker_test

// The Docker part of `forge-host-worker doctor` (doctor.py docker_checks, worker_check, sandbox_check): gVisor,
// user namespaces, the worker's user, one container with every flag an app gets, and the build network, each
// missing piece with its fix. The firewall and Caddy checks are UW07's, the data folder's in doctor_test.go.
//
// Ported from tests/test_host_edge.py:
//   - test_a_ready_host_passes_every_check, its Docker part -> TestAReadyHostPassesTheDockerChecks
//   - test_doctor_names_every_missing_piece_with_its_fix, its Docker part -> TestTheDockerChecksNameEveryMissingPiece
//   - test_doctor_without_gvisor_says_how_to_install_it -> TestWithoutGvisorTheDoctorSaysHowToInstallIt
//   - test_under_userns_the_worker_must_be_root -> TestUnderUsernsTheWorkerMustBeRoot

import (
	"context"
	"errors"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/BigSkillIssue/Code-Agent/forge-web/go/hostworker"
)

// The checks of a ready host, and what is said where something is missing.
var (
	okGvisor  = hostworker.Check{Name: "gVisor", OK: true, Detail: "Docker has the runsc runtime"}
	okUserns  = hostworker.Check{Name: "user namespaces", OK: true, Detail: "containers run in their own user namespace"}
	okWorker  = hostworker.Check{Name: "worker user", OK: true, Detail: "the worker can hand release folders to the containers' user"}
	okSandbox = hostworker.Check{Name: "sandbox", OK: true, Detail: "a hardened gVisor container starts"}
	okNetwork = hostworker.Check{Name: "build network", OK: true, Detail: "forge-build is 10.89.0.0/24"}

	noUserns = hostworker.Check{Name: "user namespaces", Detail: "Docker runs without userns-remap",
		Fix: `set "userns-remap": "default" in daemon.json (docs/EINRICHTUNG.md §11)`}
	noRoot = hostworker.Check{Name: "worker user", Detail: "Docker remaps users, but the worker does not run as root",
		Fix: "run the worker as root (deploy/host/forge-host-worker.service)"}
	noNetwork = hostworker.Check{Name: "build network", Detail: "the network forge-build is missing or has another subnet",
		Fix: "docker network create --subnet 10.89.0.0/24 forge-build"}
)

// okNames is the check of names under gVisor (UW06a's fix round, point 9; not in Python).
var okNames = hostworker.Check{Name: "names", OK: true, Detail: "a gVisor container finds pypi.org"}

func noSandbox(why string) hostworker.Check {
	return hostworker.Check{Name: "sandbox", Detail: "a hardened gVisor container does not start: " + why,
		Fix: "see Docker's log (journalctl -u docker) and docs/EINRICHTUNG.md §11"}
}

// readyDocker is a Docker with gVisor, userns-remap and the build network.
func readyDocker() *dockerStandIn {
	d := newDockerStandIn()
	d.userns = true
	d.addNetwork("forge-build", nil, "10.89.0.0/24")
	return d
}

// dockerChecks are doctor's Docker checks with a resolv.conf as `run` writes it.
func dockerChecks(t *testing.T, d hostworker.Docker, image string, root bool) []hostworker.Check {
	t.Helper()
	data := t.TempDir()
	if err := hostworker.WriteResolvConf(data, []string{"9.9.9.9"}); err != nil {
		t.Fatal(err)
	}
	return hostworker.DockerChecks(context.Background(), d, image, root, hostworker.ResolvConf(data))
}

// checksAre compares doctor's checks one by one, in order.
func checksAre(t *testing.T, what string, got []hostworker.Check, want ...hostworker.Check) {
	t.Helper()
	if !reflect.DeepEqual(got, want) {
		t.Errorf("%s:\n%s\nwant\n%s", what, hostworker.Report(got), hostworker.Report(want))
	}
}

func TestAReadyHostPassesTheDockerChecks(t *testing.T) {
	if hostworker.TestImage != "mirror.gcr.io/library/busybox:1.37" {
		t.Errorf("TestImage = %q", hostworker.TestImage)
	}
	d := readyDocker()
	checksAre(t, "a ready host", dockerChecks(t, d, hostworker.TestImage, true),
		okGvisor, okUserns, okWorker, okSandbox, okNetwork, okNames)
	want := [][]string{
		{"info", "--format", "{{json .Runtimes}}"},
		{"info", "--format", "{{json .SecurityOptions}}"},
		cat([]string{"run", "--rm"}, hardenedAs("1000:1000"), []string{"--read-only", "--network", "none",
			"--pids-limit", "64", "--memory", "64m", hostworker.TestImage, "true"}),
		{"network", "inspect", "forge-build", "-f", "{{(index .IPAM.Config 0).Subnet}}"},
	}
	got := d.callsOf("")
	if len(got) != len(want)+1 || !reflect.DeepEqual(got[:len(want)], want) { // the last is the names' (below)
		t.Errorf("calls =\n%q\nwant\n%q and a look-up", got, want)
	}
	if got := d.limitOf(having("true")); got != 300 {
		t.Errorf("the test container has %d s, want 300", got)
	}
}

func TestTheDockerChecksNameEveryMissingPiece(t *testing.T) {
	d := newDockerStandIn()
	d.fail[hostworker.TestImage] = true
	checksAre(t, "a bare host", dockerChecks(t, d, hostworker.TestImage, true),
		okGvisor, noUserns, okWorker, noSandbox("npm ERR! build failed"), noNetwork)
	if slices.ContainsFunc(d.callsOf("network"), func(c []string) bool { return c[1] != "inspect" }) {
		t.Errorf("the doctor changed networks: %q", d.callsOf("network"))
	}

	d = readyDocker()
	d.addNetwork("forge-build", nil, "172.18.0.0/16")
	checksAre(t, "another subnet, not root", dockerChecks(t, d, hostworker.TestImage, false),
		okGvisor, okUserns, noRoot, okSandbox, noNetwork)

	d = readyDocker()
	d.hook = answers(reply{having("network", "inspect"), res(0, "10.89.0.0/24\n", "")},
		reply{having("example.org/test:1"), res(1, "", strings.Repeat("ß", 400)+"END")})
	checksAre(t, "another image", dockerChecks(t, d, "example.org/test:1", true),
		okGvisor, okUserns, okWorker, noSandbox(strings.Repeat("ß", 297)+"END"), okNetwork)

	d = readyDocker()
	d.overtime = having("true")
	checksAre(t, "a container that hangs", dockerChecks(t, d, hostworker.TestImage, true),
		okGvisor, okUserns, okWorker, noSandbox("docker run took longer than 300s"), okNetwork)
}

func TestWithoutGvisorTheDoctorSaysHowToInstallIt(t *testing.T) {
	d := readyDocker()
	d.runtimes = []string{"runc"}
	checksAre(t, "runc only", dockerChecks(t, d, hostworker.TestImage, true),
		hostworker.Check{Name: "gVisor", Detail: noRunsc, Fix: noRunscHint})
	if calls := d.callsOf(""); len(calls) != 1 {
		t.Errorf("without gVisor docker was still asked %q", calls)
	}
	checksAre(t, "no daemon", dockerChecks(t, answering(1, "", "Cannot connect to the Docker daemon"), hostworker.TestImage, true),
		hostworker.Check{Name: "gVisor", Detail: "Docker does not answer: Cannot connect to the Docker daemon", Fix: noAnswer})

	// No docker program at all: Python's doctor broke off with a traceback; here it is a failed check.
	missing := newDockerStandIn()
	why := `exec: "docker": executable file not found in $PATH`
	missing.hook = func(context.Context, []string) (hostworker.DockerResult, error, bool) {
		return hostworker.DockerResult{}, errors.New(why), true
	}
	checksAre(t, "no docker program", dockerChecks(t, missing, hostworker.TestImage, true),
		hostworker.Check{Name: "gVisor", Detail: "Docker does not answer: " + why, Fix: noAnswer})
}

func TestUnderUsernsTheWorkerMustBeRoot(t *testing.T) {
	for _, tc := range []struct {
		userns, root bool
		want         hostworker.Check
	}{
		{false, false, okWorker}, {false, true, okWorker}, {true, true, okWorker}, {true, false, noRoot},
	} {
		d := readyDocker()
		d.userns = tc.userns
		checks := dockerChecks(t, d, hostworker.TestImage, tc.root)
		if len(checks) != 6 || checks[2] != tc.want {
			t.Errorf("userns %v, root %v: %s, want %+v", tc.userns, tc.root, hostworker.Report(checks), tc.want)
		}
	}
}
