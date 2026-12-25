package hostworker_test

// gVisor and Docker's user remapping (docker.py require_runsc, uses_userns, mapped_id, container_owner;
// cli.py serve's preflight; runner.default_user).
//
// Ported from tests/test_host_edge.py:
//   - test_release_folders_go_to_the_containers_host_user -> TestReleaseFoldersGoToTheContainersHostUser
// Ported from tests/test_hostworker.py:
//   - test_the_command_line_needs_a_token_a_key_and_gvisor, the gVisor part -> TestHostPreflightChecksGvisorThenTheOwner
//     (and in cmd/forge-hostworker, TestRunRefusesAHostWithoutGvisor, with a docker program as in Python)
// The doctor's Docker checks (test_doctor_*, test_under_userns_the_worker_must_be_root) are UW06b's.

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"testing"

	"github.com/BigSkillIssue/Code-Agent/forge-web/go/hostworker"
)

const (
	noRunsc     = "gVisor (runsc) is not a Docker runtime on this host"
	noRunscHint = "install gVisor and register it (`sudo runsc install`, then restart Docker); see docs/EINRICHTUNG.md §11"
	noAnswer    = "start Docker, and add the worker's user to the docker group"
	noRangeHint = `set "userns-remap": "default" in /etc/docker/daemon.json and restart Docker`
)

// hostErr checks that err is a *HostError with this text and hint.
func hostErr(t *testing.T, what string, err error, msg, hint string) {
	t.Helper()
	var he *hostworker.HostError
	if !errors.As(err, &he) {
		t.Errorf("%s: %v is no *HostError", what, err)
		return
	}
	if he.Error() != msg || he.Hint() != hint || he.Msg != msg || he.HintText != hint {
		t.Errorf("%s: %q / hint %q, want %q / hint %q", what, he.Error(), he.Hint(), msg, hint)
	}
}

// answering is a Docker whose `docker info` prints out (code 0), or fails with code and err.
func answering(code int, out, errText string) *dockerStandIn {
	d := newDockerStandIn()
	d.hook = func(_ context.Context, args []string) (hostworker.DockerResult, error, bool) {
		if args[0] == "info" {
			return res(code, out, errText), nil, true
		}
		return hostworker.DockerResult{}, nil, false
	}
	return d
}

func TestRequireRunsc(t *testing.T) {
	d := newDockerStandIn()
	if err := hostworker.RequireRunsc(context.Background(), d); err != nil {
		t.Errorf("with runsc = %v", err)
	}
	if !reflect.DeepEqual(d.callsOf(""), [][]string{{"info", "--format", "{{json .Runtimes}}"}}) {
		t.Errorf("calls = %q", d.callsOf(""))
	}
	runc := newDockerStandIn()
	runc.runtimes = []string{"runc"}
	hostErr(t, "runc only", hostworker.RequireRunsc(context.Background(), runc), noRunsc, noRunscHint)
	for _, out := range []string{"", "nope", `["runsc"]`, "null", `{"runc": {}}`} {
		hostErr(t, "info prints "+out, hostworker.RequireRunsc(context.Background(), answering(0, out, "")), noRunsc, noRunscHint)
	}
	daemon := "Cannot connect to the Docker daemon at unix:///var/run/docker.sock. Is the docker daemon running?\n"
	hostErr(t, "no daemon", hostworker.RequireRunsc(context.Background(), answering(1, "", daemon)),
		"Docker does not answer: "+strings.TrimSpace(daemon), noAnswer)
	long := strings.Repeat("ä", 400) + "END"
	hostErr(t, "a long answer", hostworker.RequireRunsc(context.Background(), answering(1, "", long)),
		"Docker does not answer: "+string([]rune(long)[103:]), noAnswer)
	gone := newDockerStandIn()
	gone.hook = func(context.Context, []string) (hostworker.DockerResult, error, bool) {
		return hostworker.DockerResult{}, errors.New("exec: \"docker\": executable file not found in $PATH"), true
	}
	if err := hostworker.RequireRunsc(context.Background(), gone); err == nil {
		t.Errorf("without a docker program RequireRunsc = nil")
	}
}

func TestUsesUserns(t *testing.T) {
	for _, userns := range []bool{false, true} {
		d := newDockerStandIn()
		d.userns = userns
		got, err := hostworker.UsesUserns(context.Background(), d)
		if err != nil || got != userns {
			t.Errorf("userns %v: UsesUserns = %v, %v", userns, got, err)
		}
		if !d.called("info", "--format", "{{json .SecurityOptions}}") {
			t.Errorf("calls = %q", d.callsOf(""))
		}
	}
	if got, err := hostworker.UsesUserns(context.Background(), answering(1, `["name=userns"]`, "")); got || err != nil {
		t.Errorf("a failed docker info = %v, %v; want false", got, err)
	}
}

func TestMappedID(t *testing.T) {
	subuid := "someone:100000:65536\ndockremap:231072:65536\n"
	if got, err := hostworker.MappedID(1000, subuid, "dockremap"); err != nil || got != 232072 {
		t.Errorf("MappedID(1000) = %d, %v; want 232072", got, err)
	}
	if got, err := hostworker.MappedID(0, "  dockremap:231072:65536  \r\n", "dockremap"); err != nil || got != 231072 {
		t.Errorf("a line with spaces = %d, %v", got, err)
	}
	if got, err := hostworker.MappedID(5, "dockremap:x:1\ndockremap:1:2:3\ndockremap:300000:10\n", "dockremap"); err != nil || got != 300005 {
		t.Errorf("malformed lines are skipped: %d, %v", got, err)
	}
	for _, text := range []string{"someone:100000:65536\n", "dockremap:231072:1000\n", ""} {
		_, err := hostworker.MappedID(1000, text, "dockremap")
		hostErr(t, fmt.Sprintf("subids %q", text), err, "/etc/subuid or /etc/subgid has no range for dockremap", noRangeHint)
	}
}

func TestReleaseFoldersGoToTheContainersHostUser(t *testing.T) {
	etc := filepath.Join(t.TempDir(), "etc")
	if err := os.MkdirAll(etc, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(etc, "subuid"), []byte("someone:100000:65536\ndockremap:231072:65536\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(etc, "subgid"), []byte("dockremap:231072:65536\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	userns := newDockerStandIn()
	userns.userns = true
	if owner, err := hostworker.ContainerOwner(ctx, userns, "1000:1000", true, etc); err != nil || owner == nil || *owner != (hostworker.UserIDs{UID: 232072, GID: 232072}) {
		t.Errorf("root under userns = %+v, %v; want 232072:232072", owner, err)
	}
	if owner, err := hostworker.ContainerOwner(ctx, newDockerStandIn(), "1000:1000", true, etc); err != nil || owner == nil || *owner != (hostworker.UserIDs{UID: 1000, GID: 1000}) {
		t.Errorf("root without userns = %+v, %v; want 1000:1000", owner, err)
	}
	if owner, err := hostworker.ContainerOwner(ctx, newDockerStandIn(), "1500:1500", false, etc); err != nil || owner != nil {
		t.Errorf("not root without userns = %+v, %v; want nil", owner, err)
	}
	_, err := hostworker.ContainerOwner(ctx, userns, "1500:1500", false, etc)
	hostErr(t, "not root under userns", err, "Docker remaps users (userns-remap), so the worker must run as root",
		"start it with deploy/host/forge-host-worker.service")
	if err == nil || !strings.Contains(err.Error(), "root") {
		t.Errorf("%v does not say root", err)
	}
	empty := t.TempDir()
	if err := os.WriteFile(filepath.Join(empty, "subuid"), []byte("someone:100000:65536\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(empty, "subgid"), []byte("someone:100000:65536\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	_, err = hostworker.ContainerOwner(ctx, userns, "1000:1000", true, empty)
	hostErr(t, "no dockremap range", err, "/etc/subuid or /etc/subgid has no range for dockremap", noRangeHint)
}

func TestDefaultUser(t *testing.T) {
	want := "1000:1000"
	if runtime.GOOS != "windows" && os.Getuid() != 0 {
		want = fmt.Sprintf("%d:%d", os.Getuid(), os.Getgid())
	}
	if got := hostworker.DefaultUser(); got != want {
		t.Errorf("DefaultUser = %q, want %q", got, want)
	}
	if r := hostworker.NewHostRunner(newDockerStandIn(), t.TempDir()); r.User != want || r.HealthTimeout != hostworker.HealthTimeout ||
		hostworker.HealthTimeout.Seconds() != 120 || r.Health == nil || r.Owner != nil {
		t.Errorf("NewHostRunner = %+v", r)
	}
}

func TestHostPreflightChecksGvisorThenTheOwner(t *testing.T) {
	etc := t.TempDir()
	for _, f := range []string{"subuid", "subgid"} {
		if err := os.WriteFile(filepath.Join(etc, f), []byte("dockremap:231072:65536\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	ctx := context.Background()

	runc := newDockerStandIn()
	runc.runtimes = []string{"runc"}
	r := runnerFor(t.TempDir(), runc)
	hostErr(t, "without runsc", hostworker.HostPreflight(r, true, etc)(ctx), noRunsc, noRunscHint)
	if r.Owner != nil || len(runc.callsOf("")) != 1 {
		t.Errorf("after a failed runsc check: owner %+v, calls %q", r.Owner, runc.callsOf(""))
	}

	userns := newDockerStandIn()
	userns.userns = true
	r = runnerFor(t.TempDir(), userns)
	r.User = "1000:1000"
	if err := hostworker.HostPreflight(r, true, etc)(ctx); err != nil || r.Owner == nil || *r.Owner != (hostworker.UserIDs{UID: 232072, GID: 232072}) {
		t.Errorf("root under userns: %v, owner %+v", err, r.Owner)
	}
	want := [][]string{{"info", "--format", "{{json .Runtimes}}"}, {"info", "--format", "{{json .SecurityOptions}}"}}
	if !reflect.DeepEqual(userns.callsOf(""), want) {
		t.Errorf("calls = %q, want %q", userns.callsOf(""), want)
	}

	r = runnerFor(t.TempDir(), userns)
	hostErr(t, "not root under userns", hostworker.HostPreflight(r, false, etc)(ctx),
		"Docker remaps users (userns-remap), so the worker must run as root", "start it with deploy/host/forge-host-worker.service")

	r = runnerFor(t.TempDir(), newDockerStandIn())
	if err := hostworker.HostPreflight(r, true, etc)(ctx); err != nil || r.Owner == nil || *r.Owner != (hostworker.UserIDs{UID: 1500, GID: 1500}) {
		t.Errorf("root without userns: %v, owner %+v; want 1500:1500 (the runner's user)", err, r.Owner)
	}
	r = runnerFor(t.TempDir(), newDockerStandIn())
	if err := hostworker.HostPreflight(r, false, etc)(ctx); err != nil || r.Owner != nil {
		t.Errorf("not root without userns: %v, owner %+v; want nil", err, r.Owner)
	}
}
