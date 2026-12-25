package main

// doctor with its Docker checks (cli.py doctor): --docker is the program that is asked, --test-image the image
// of the test container; the Docker checks come first, the data folder's last, and any failed one is exit 1.
//
// Ported from tests/test_host_edge.py:
//   - test_a_ready_host_passes_every_check and test_doctor_names_every_missing_piece_with_its_fix, the program's
//     part -> TestDoctorChecksDockerThenTheDataFolder
//   - test_doctor_without_gvisor_says_how_to_install_it, the program's part -> TestDoctorWithoutGvisor
// The checks themselves are in hostworker/dockerchecks_test.go.

import (
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
)

// doctorDocker writes a docker program with gVisor and the build network, whose containers start; it keeps
// its calls in the returned log.
func doctorDocker(t *testing.T) (program, log string) {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("the fake docker is a shell script; the host worker runs on Linux")
	}
	dir := t.TempDir()
	program, log = filepath.Join(dir, "docker"), filepath.Join(dir, "calls")
	script := "#!/bin/sh\necho \"$*\" >> '" + log + "'\ncase \"$*\" in\n" +
		"  *Runtimes*) echo '{\"runc\": {}, \"runsc\": {}}' ;;\n" +
		"  *SecurityOptions*) echo '[\"name=seccomp,profile=builtin\"]' ;;\n" +
		"  \"network inspect forge-build\"*) echo 10.89.0.0/24 ;;\n" +
		"  \"run --rm \"*) ;;\n" +
		"  *) echo \"unexpected: $*\" >&2; exit 1 ;;\nesac\n"
	if err := os.WriteFile(program, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	return program, log
}

// realChecks is testEnv with doctor's own Docker checks.
func realChecks(t *testing.T) env {
	t.Helper()
	e, _ := testEnv(t, nil)
	e.checks = osEnv().checks
	if e.checks == nil {
		t.Fatal("osEnv has no checks: doctor would not look at Docker")
	}
	return e
}

// checkNames are the checks of a report, in order, each with its mark.
func checkNames(report string) []string {
	var names []string
	for _, line := range strings.Split(report, "\n") {
		if strings.HasPrefix(line, "ok   ") || strings.HasPrefix(line, "FAIL ") {
			name, _, _ := strings.Cut(line, ":")
			names = append(names, name)
		}
	}
	return names
}

func TestDoctorChecksDockerThenTheDataFolder(t *testing.T) {
	program, log := doctorDocker(t)
	data := readyData(t, "fhw_"+hostID+"_x")
	code, out, stderr := call(realChecks(t), "doctor", "--data", data, "--docker", program)
	want := []string{"ok   gVisor", "FAIL user namespaces", "ok   worker user", "ok   sandbox", "ok   build network",
		"ok   names", "ok   host key", "ok   token", "ok   disk"}
	if code != 1 || stderr != "" || !slices.Equal(checkNames(out), want) {
		t.Errorf("doctor = exit %d, %q\n%s\nwant 1 (no userns-remap) and %q", code, stderr, out, want)
	}
	if fix := "     fix: set \"userns-remap\": \"default\" in daemon.json (docs/EINRICHTUNG.md §11)\n"; !strings.Contains(out, fix) {
		t.Errorf("doctor printed %q, want %q", out, fix)
	}
	calls, _ := os.ReadFile(log)
	if !strings.Contains(string(calls), " mirror.gcr.io/library/busybox:1.37 true\n") {
		t.Errorf("without --test-image docker ran %q", calls)
	}
	code, _, _ = call(realChecks(t), "doctor", "--data", data, "--docker", program, "--test-image", "example.org/test:1")
	calls, _ = os.ReadFile(log)
	if code != 1 || !strings.Contains(string(calls), " example.org/test:1 true\n") {
		t.Errorf("with --test-image docker ran %q", calls)
	}
}

func TestDoctorWithoutGvisor(t *testing.T) {
	data := readyData(t, "fhw_"+hostID+"_x")
	code, out, _ := call(realChecks(t), "doctor", "--data", data, "--docker", fakeDockerScript(t, `{"runc": {}}`))
	if want := []string{"FAIL gVisor", "ok   host key", "ok   token", "ok   disk"}; code != 1 || !slices.Equal(checkNames(out), want) {
		t.Errorf("doctor without runsc = exit %d\n%s\nwant 1 and %q", code, out, want)
	}
	if !strings.Contains(out, "sudo runsc install") {
		t.Errorf("doctor printed %q, want how to install gVisor", out)
	}
	code, out, _ = call(realChecks(t), "doctor", "--data", data, "--docker", filepath.Join(t.TempDir(), "no-docker"))
	if code != 1 || !strings.HasPrefix(out, "FAIL gVisor: Docker does not answer: ") {
		t.Errorf("doctor without a docker program = exit %d, %q", code, out)
	}
}
