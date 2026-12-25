package main

// The clean-up of a crashed worker's containers and networks at the start of `run` (review of UW06a, M4). That Docker
// trouble there does not stop the start is TestRunWithGvisorServes: its docker fails every `ps`.

import (
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
)

func TestRunRemovesWhatCutOffJobsLeft(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the fake docker is a shell script; the host worker runs on Linux")
	}
	folder := t.TempDir()
	calls, fake := filepath.Join(folder, "calls"), filepath.Join(folder, "docker")
	script := "#!/bin/sh\necho \"$*\" >> '" + calls + "'\ncase \"$*\" in\n" +
		"  *Runtimes*) echo '{\"runc\": {}, \"runsc\": {}}' ;;\n" +
		"  *SecurityOptions*) echo '[\"name=seccomp,profile=builtin\"]' ;;\n" +
		"  'ps -aq --filter label=forge.job') echo c0ffee; echo decade ;;\n" +
		"  'network ls -q --filter label=forge.job') echo 5eed; echo facade ;;\nesac\n"
	if err := os.WriteFile(fake, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	e, cancel := testEnv(t, nil)
	e.host = osEnv().host
	data := readyData(t, "fhw_"+hostID+"_x")
	if code, stderr := serveUntilPolled(t, e, cancel, pollCounter(t), "--data", data, "--docker", fake); code != 0 {
		t.Fatalf("run = exit %d (stderr %q)", code, stderr)
	}
	ran, _ := os.ReadFile(calls)
	lines := strings.Split(string(ran), "\n")
	list, remove := slices.Index(lines, "ps -aq --filter label=forge.job"), slices.Index(lines, "rm -f c0ffee decade")
	if list < 0 || remove < list {
		t.Errorf("docker ran %q, want the jobs' containers listed and removed", lines)
	}
	// Docker removes a network only when no container is left on it.
	if networks := slices.Index(lines, "network rm 5eed facade"); networks < remove {
		t.Errorf("docker ran %q, want the jobs' networks removed after the containers", lines)
	}
}
