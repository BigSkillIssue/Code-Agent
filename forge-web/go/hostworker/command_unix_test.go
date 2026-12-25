//go:build unix

package hostworker_test

// RunCommand, the real program behind iptables, wg and wg-quick (firewall.py _run, mesh.py capture). Python has
// no test of it; these are the port note's rules: no shell, no stderr, a stop that leaves nothing running. The
// 60 s limit itself is not waited for.

import (
	"context"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/BigSkillIssue/Code-Agent/forge-web/go/hostworker"
)

func TestRunCommandGivesTheExitCodeAndStdout(t *testing.T) {
	ctx := context.Background()
	big := strings.Repeat("AllowedIPs = 10.90.0.2/32\n", 20_000) // wg-quick strip of many peers comes whole
	for _, c := range []struct {
		argv  []string
		stdin string
		code  int
		out   string
	}{
		{[]string{"sh", "-c", "cat; echo a key >&2"}, "from stdin", 0, "from stdin"},
		{[]string{"cat"}, big, 0, big},
		{[]string{"sh", "-c", "echo printed; exit 3"}, "", 3, "printed\n"},
		{[]string{"printf", "%s", "$HOME;x"}, "", 0, "$HOME;x"}, // no shell of its own
		{[]string{"true"}, big, 0, ""},                          // it does not read its stdin
		{[]string{"forge-no-such-program"}, "", 127, ""},
	} {
		if code, out := hostworker.RunCommand(ctx, c.argv, c.stdin); code != c.code || out != c.out {
			t.Errorf("%.80q = %d, %.80q; want %d, %.80q", c.argv, code, out, c.code, c.out)
		}
	}
}

func TestAStopKillsACommandAndItsChildren(t *testing.T) {
	pidFile := filepath.Join(t.TempDir(), "pid")
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan int, 1)
	go func() {
		code, _ := hostworker.RunCommand(ctx, []string{"sh", "-c", `sleep 60 & echo $! > "$1.part"; mv "$1.part" "$1"; wait`, "sh", pidFile}, "")
		done <- code
	}()
	eventually(t, "the child", func() bool { return isThere(pidFile) })
	raw, err := os.ReadFile(pidFile)
	if err != nil {
		t.Fatal(err)
	}
	child, err := strconv.Atoi(strings.TrimSpace(string(raw)))
	if err != nil {
		t.Fatal(err)
	}
	cancel()
	select {
	case code := <-done:
		if code != 124 {
			t.Errorf("a stopped command = %d, want 124", code)
		}
	case <-time.After(10 * time.Second):
		_ = syscall.Kill(child, syscall.SIGKILL)
		t.Fatal("RunCommand did not end with its context")
	}
	eventually(t, "the child's end", func() bool { return !stillRuns(child) })
}

// stillRuns says whether a process is there and not only waiting for its parent to collect it.
func stillRuns(pid int) bool {
	if syscall.Kill(pid, 0) != nil {
		return false
	}
	stat, err := os.ReadFile("/proc/" + strconv.Itoa(pid) + "/stat")
	return err != nil || !strings.Contains(string(stat), ") Z ")
}

func TestNoCommandStartsAfterAStop(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	made := filepath.Join(t.TempDir(), "made")
	if code, out := hostworker.RunCommand(ctx, []string{"touch", made}, ""); code != 124 || out != "" || isThere(made) {
		t.Errorf("after a stop = %d, %q, ran %v; want 124 and nothing run", code, out, isThere(made))
	}
}
