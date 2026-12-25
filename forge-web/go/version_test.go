package arch_test

import (
	"os/exec"
	"path/filepath"
	"runtime"
	"testing"
)

// TestTheVersionIsStamped builds both programs with the switches of docker/server.Dockerfile (UW09a): the
// server's version is set at link time, and the admin page shows what the workers report.
func TestTheVersionIsStamped(t *testing.T) {
	if testing.Short() {
		t.Skip("builds both programs")
	}
	t.Setenv("CGO_ENABLED", "0")
	for command, name := range map[string]string{"forge-hostworker": "forge-host-worker", "forge-winworker": "forge-win-worker"} {
		program := filepath.Join(t.TempDir(), name)
		if runtime.GOOS == "windows" {
			program += ".exe"
		}
		goCommand(t, "build", "-trimpath", "-buildvcs=false", "-ldflags", "-s -w -X main.version=9.8.7",
			"-o", program, "./cmd/"+command)
		out, err := exec.CommandContext(t.Context(), program, "--version").Output()
		if err != nil || string(out) != name+" 9.8.7\n" {
			t.Errorf("%s --version = %q, %v; want %s 9.8.7", command, out, err, name)
		}
	}
}
