//go:build linux

package hostworker_test

// DockerCLI kills the whole process group when its context ends (decision 1): a docker client that started
// helpers of its own (or a plugin) leaves nothing behind, and Run does not hang on a grandchild that holds
// its stdout. Linux only: whether a process is gone is read from /proc (a zombie counts as gone, since PID 1
// of a container may not reap it).

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
)

// alive says whether pid runs (exists and is no zombie).
func alive(pid int) bool {
	stat, err := os.ReadFile(filepath.Join("/proc", strconv.Itoa(pid), "stat"))
	if err != nil {
		return false
	}
	_, after, ok := strings.Cut(string(stat), ") ")
	return ok && !strings.HasPrefix(after, "Z") && !strings.HasPrefix(after, "X")
}

func TestACancelledDockerCLIKillsItsProcessGroup(t *testing.T) {
	cli := fakeCLI(t)
	pidFile := filepath.Join(t.TempDir(), "child.pid")
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan error, 1)
	go func() {
		_, err := cli.Run(ctx, "spawn", pidFile)
		done <- err
	}()
	var pid int
	deadline := time.Now().Add(10 * time.Second)
	for pid == 0 {
		if time.Now().After(deadline) {
			t.Fatal("the fake docker did not start its child within 10 s")
		}
		if data, err := os.ReadFile(pidFile); err == nil && len(data) > 0 {
			pid, _ = strconv.Atoi(string(data))
		}
		time.Sleep(10 * time.Millisecond)
	}
	if !alive(pid) {
		t.Fatalf("the grandchild %d is not running", pid)
	}
	cancel()
	select {
	case err := <-done:
		if !errors.Is(err, context.Canceled) {
			t.Errorf("Run = %v, want context.Canceled", err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("Run did not return within 10 s of the cancel (the grandchild holds stdout: WaitDelay)")
	}
	deadline = time.Now().Add(5 * time.Second)
	for alive(pid) {
		if time.Now().After(deadline) {
			t.Fatalf("the grandchild %d still runs: the process group was not killed", pid)
		}
		time.Sleep(10 * time.Millisecond)
	}
}
