package main

// UW06a's wiring of `run` (cli.py serve): the real runner over --docker, the preflight (require_runsc, then
// container_owner) and the clean-up of what no job outlives (decision 10).
//
// Ported from tests/test_hostworker.py:
//   - test_the_command_line_needs_a_token_a_key_and_gvisor, the gVisor part with a docker program that knows
//     only runc -> TestRunRefusesAHostWithoutGvisor (the token and key parts are in cmd_test.go)

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/BigSkillIssue/Code-Agent/forge-web/go/hostworker"
)

func TestOsEnvRunsTheRealRunnerAndPreflight(t *testing.T) {
	e := osEnv()
	if e.host == nil {
		t.Fatal("osEnv has no host: run would serve with the placeholder")
	}
	data := t.TempDir()
	preflight, runner := e.host("/usr/local/bin/docker-x", data)
	if preflight == nil {
		t.Errorf("the real host has no preflight")
	}
	r, ok := runner.(*hostworker.HostRunner)
	if !ok {
		t.Fatalf("runner = %T, want *hostworker.HostRunner", runner)
	}
	if r.Data != data || r.User != hostworker.DefaultUser() || r.HealthTimeout != hostworker.HealthTimeout {
		t.Errorf("runner = %+v", r)
	}
	if cli, ok := r.Docker.(*hostworker.DockerCLI); !ok || cli.Binary != "/usr/local/bin/docker-x" {
		t.Errorf("the runner's docker = %#v, want DockerCLI of --docker", r.Docker)
	}
}

// fakeDockerScript writes a docker program that answers `docker info` with these runtimes.
func fakeDockerScript(t *testing.T, runtimes string) string {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("the fake docker is a shell script; the host worker runs on Linux")
	}
	path := filepath.Join(t.TempDir(), "docker")
	script := "#!/bin/sh\ncase \"$*\" in\n" +
		"  *Runtimes*) echo '" + runtimes + "' ;;\n" +
		"  *SecurityOptions*) echo '[\"name=seccomp,profile=builtin\"]' ;;\n" +
		"  *) echo \"unexpected: $*\" >&2; exit 1 ;;\nesac\n"
	if err := os.WriteFile(path, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestRunRefusesAHostWithoutGvisor(t *testing.T) {
	fake := fakeDockerScript(t, `{"runc": {}}`)
	e, _ := testEnv(t, nil)
	e.host = osEnv().host
	if e.host == nil {
		t.Fatal("osEnv has no host: run would serve without a preflight")
	}
	// A worker that serves anyway must not hang the test: it stops after 10 s and fails below.
	ctx, cancel := context.WithTimeout(e.ctx, 10*time.Second)
	defer cancel()
	e.ctx = ctx
	polls := pollCounter(t)
	data := readyData(t, "fhw_"+hostID+"_x")
	code, _, stderr := call(e, "run", "--server", polls.url, "--data", data, "--docker", fake)
	want := "error: gVisor (runsc) is not a Docker runtime on this host\n" +
		"hint: install gVisor and register it (`sudo runsc install`, then restart Docker); see docs/EINRICHTUNG.md §11\n"
	if code != 2 || stderr != want {
		t.Errorf("run without runsc = %d, %q; want 2 and %q", code, stderr, want)
	}
	if polls.count() != 0 {
		t.Errorf("the worker polled without gVisor")
	}
}

// serveUntilPolled runs `run` with e until the first poll, then stops it; it returns the exit code and stderr.
func serveUntilPolled(t *testing.T, e env, cancel context.CancelFunc, p *pollServer, args ...string) (int, string) {
	t.Helper()
	done := make(chan struct{})
	var code int
	var stderr bytes.Buffer
	go func() {
		defer close(done)
		code = runIn(e, append([]string{"run", "--server", p.url}, args...), &bytes.Buffer{}, &stderr)
	}()
	select {
	case <-p.polled:
	case <-done:
		return code, stderr.String()
	case <-time.After(10 * time.Second):
		t.Fatal("run did not poll within 10 s")
	}
	cancel()
	select {
	case <-done:
	case <-time.After(10 * time.Second):
		t.Fatal("run did not stop within 10 s of the stop")
	}
	return code, stderr.String()
}

func TestRunWithGvisorServes(t *testing.T) {
	fake := fakeDockerScript(t, `{"runc": {}, "runsc": {}}`)
	e, cancel := testEnv(t, nil)
	e.host = osEnv().host
	data := readyData(t, "fhw_"+hostID+"_x")
	code, stderr := serveUntilPolled(t, e, cancel, pollCounter(t), "--data", data, "--docker", fake)
	if code != 0 {
		t.Errorf("run with runsc = exit %d (stderr %q), want 0 after the stop", code, stderr)
	}
}

func TestRunCleansUpWhatNoJobOutlives(t *testing.T) {
	data := readyData(t, "fhw_"+hostID+"_x")
	jobID := strings.Repeat("a", 32)
	for name, text := range map[string]string{
		"tmp/0123456789abcdef.env":           "SECRET=x\n",
		"checks/abc123/x.py":                 "x",
		"drills/" + jobID + "/db.dump":       "PGDMP",
		"android/" + jobID + "/gradlew":      "#!",
		"archives/" + jobID + "/backup.tar":  "plain",
		"outgoing/" + jobID + ".fbk":         "FBK1",
		"outgoing/." + jobID + ".fbk.7.part": "half",
	} {
		path := filepath.Join(data, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	e, cancel := testEnv(t, nil)
	if code, stderr := serveUntilPolled(t, e, cancel, pollCounter(t), "--data", data); code != 0 {
		t.Fatalf("run = exit %d (stderr %q)", code, stderr)
	}
	for _, gone := range []string{"tmp", "checks", "drills", "android", "archives", "outgoing/." + jobID + ".fbk.7.part"} {
		if _, err := os.Lstat(filepath.Join(data, filepath.FromSlash(gone))); !errors.Is(err, os.ErrNotExist) {
			t.Errorf("%s is still there after the start", gone)
		}
	}
	if _, err := os.Stat(filepath.Join(data, "outgoing", jobID+".fbk")); err != nil {
		t.Errorf("a finished archive was removed: %v", err)
	}
}
