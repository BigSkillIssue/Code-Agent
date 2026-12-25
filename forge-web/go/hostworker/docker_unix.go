//go:build unix

package hostworker

import (
	"os"
	"os/exec"
	"syscall"
)

// ownProcessGroup puts the docker client into a process group of its own and makes a cancel kill that whole
// group: helpers the client started (plugins, credential helpers) end with it instead of holding its pipes.
func ownProcessGroup(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Cancel = func() error {
		// The group's id is the client's pid (Setpgid with Pgid 0); a negative pid names the group.
		return syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
	}
}

// exitCode is Python's returncode: the exit status, or minus the signal that ended the program.
func exitCode(state *os.ProcessState) int {
	if status, ok := state.Sys().(syscall.WaitStatus); ok && status.Signaled() {
		return -int(status.Signal())
	}
	return state.ExitCode()
}
