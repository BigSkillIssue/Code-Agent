//go:build !unix

package hostworker

import (
	"os"
	"os/exec"
)

// ownProcessGroup leaves the default (kill the client only): the host worker runs on Linux, and this file
// only lets the package build on Windows, where CI cross-checks it.
func ownProcessGroup(*exec.Cmd) {}

// exitCode is the program's exit status.
func exitCode(state *os.ProcessState) int { return state.ExitCode() }
