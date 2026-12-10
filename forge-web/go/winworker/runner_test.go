package winworker_test

// runners.py: job_environment (test_the_steps_and_checks_on_their_own, and the token checks of
// test_a_build_is_tested_packed_and_kept) and DirectRunner, which Python covers only through FakeTools. New in
// Go (decision 6): the time limit ends the whole process tree; on Windows runner_windows_test.go checks the job
// object.

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/BigSkillIssue/Code-Agent/forge-web/go/winworker"
)

func envMap(t *testing.T, environ []string) map[string]string {
	t.Helper()
	found := map[string]string{}
	for _, kv := range environ {
		name, value, _ := strings.Cut(kv, "=")
		if _, twice := found[name]; twice {
			t.Errorf("%s is in the environment twice", name)
		}
		found[name] = value
	}
	return found
}

func TestJobEnvironment(t *testing.T) {
	environ := []string{"PATH=/bin", "WIN_WORKER_TOKEN=fww_secret", "win_worker_token=fww_lower",
		"Win_Worker_Token=fww_mixed", "DOTNET_NOLOGO=0", "HOME=/home/me", "WIN_WORKER_TOKENS=kept"}
	got := envMap(t, winworker.JobEnvironment(environ))
	for name := range got {
		if strings.EqualFold(name, "WIN_WORKER_TOKEN") {
			t.Errorf("%s reached the job", name)
		}
	}
	want := map[string]string{"PATH": "/bin", "HOME": "/home/me", "WIN_WORKER_TOKENS": "kept",
		"DOTNET_CLI_TELEMETRY_OPTOUT": "1", "DOTNET_NOLOGO": "1", "KIOTA_TUTORIAL_ENABLED": "false"}
	for name, value := range want {
		if got[name] != value {
			t.Errorf("%s = %q, want %q", name, got[name], value)
		}
	}
	if len(got) != len(want) {
		t.Errorf("environment = %v, want %v", got, want)
	}
	if len(winworker.Quiet) != 3 || winworker.TokenEnv != "WIN_WORKER_TOKEN" {
		t.Errorf("Quiet = %v, TokenEnv = %q", winworker.Quiet, winworker.TokenEnv)
	}
}

func TestDirectRunnerFolders(t *testing.T) {
	work := t.TempDir()
	runner := winworker.NewDirectRunner(work)
	folder, err := runner.Prepare(context.Background(), "a1")
	if err != nil || folder != filepath.Join(work, "jobs", "a1") {
		t.Fatalf("Prepare = %q, %v", folder, err)
	}
	writeFile(t, filepath.Join(folder, "old", "file"), "left over")
	again, err := runner.Prepare(context.Background(), "a1")
	if err != nil || again != folder {
		t.Fatalf("Prepare again = %q, %v", again, err)
	}
	if left, _ := os.ReadDir(folder); len(left) != 0 {
		t.Errorf("Prepare left %d entries, want a fresh folder", len(left))
	}
	if err := runner.Remove(folder); err != nil || exists(folder) {
		t.Errorf("Remove = %v, folder still there: %v", err, exists(folder))
	}
}

func TestDirectRunnerRuns(t *testing.T) {
	useHelpers(t)
	t.Setenv("WIN_WORKER_TOKEN", "fww_never_in_a_job")
	cwd := t.TempDir()
	code, output, err := winworker.NewDirectRunner(t.TempDir()).Run(context.Background(), helper("echo", "3"), cwd)
	if err != nil || code != 3 {
		t.Fatalf("Run = %d, %v; want 3", code, err)
	}
	if !strings.Contains(output, "to stderr") || !strings.Contains(output, "env:DOTNET_NOLOGO=1") {
		t.Errorf("output = %q, want stderr and the quiet variables in it", output)
	}
	if strings.Contains(output, "fww_never_in_a_job") {
		t.Errorf("the worker's token reached the command")
	}
	real, _ := filepath.EvalSymlinks(cwd)
	if !strings.Contains(output, "cwd="+cwd) && !strings.Contains(output, "cwd="+real) {
		t.Errorf("output = %q, want it run in %s", output, cwd)
	}
}

func TestDirectRunnerKeepsTheOutputsEnd(t *testing.T) {
	useHelpers(t)
	runner := winworker.NewDirectRunner(t.TempDir())
	_, output, err := runner.Run(context.Background(), helper("big", "2000010"), t.TempDir())
	if err != nil || len(output) != winworker.MaxOutput || !strings.HasSuffix(output, "END") {
		t.Errorf("output has %d characters (%v), want the last 2000000", len(output), err)
	}
	_, output, err = runner.Run(context.Background(), helper("badutf8"), t.TempDir())
	if err != nil || output != "ok \uFFFD\uFFFD end" {
		t.Errorf("output = %q, %v; want invalid UTF-8 replaced", output, err)
	}
}

func TestDirectRunnerPassesArgumentsAsTheyAre(t *testing.T) {
	useHelpers(t)
	template := `signtool sign /fd sha256 /d "My Shop" /du "a\b c" {{file}}`
	args := []string{"--signTemplate", template, "--skipVeloAppCheck", "", `C:\with space\x`}
	_, output, err := winworker.NewDirectRunner(t.TempDir()).Run(context.Background(), helper("args", args...), t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	if err := json.Unmarshal([]byte(strings.TrimSpace(output)), &got); err != nil || strings.Join(got, "|") != strings.Join(args, "|") {
		t.Errorf("the command saw %q (%v), want %q", got, err, args)
	}
}

func TestDirectRunnerCannotStart(t *testing.T) {
	_, _, err := winworker.NewDirectRunner(t.TempDir()).Run(context.Background(),
		[]string{filepath.Join(t.TempDir(), "no-such-dotnet")}, t.TempDir())
	if err == nil {
		t.Errorf("a missing program ran")
	}
}

// treeTimeout runs a process that starts a grandchild, which beats into a file and holds the output pipe,
// and checks that the time limit ends both, and that Run returns anyway.
func treeTimeout(t *testing.T) {
	useHelpers(t)
	beat := filepath.Join(t.TempDir(), "beat")
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	began := time.Now()
	_, _, err := winworker.NewDirectRunner(t.TempDir()).Run(ctx, helper("tree", beat), t.TempDir())
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("error = %v, want the deadline", err)
	}
	if took := time.Since(began); took > 15*time.Second {
		t.Errorf("Run took %v after its time ran out", took)
	}
	time.Sleep(300 * time.Millisecond)
	first, err := os.Stat(beat)
	if err != nil || first.Size() == 0 {
		t.Fatalf("the grandchild never beat: %v", err)
	}
	time.Sleep(700 * time.Millisecond)
	second, _ := os.Stat(beat)
	if second.Size() != first.Size() {
		t.Errorf("the grandchild still runs (%d, then %d beats)", first.Size(), second.Size())
	}
}

func TestDirectRunnerTimeLimitEndsTheProcessTree(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Windows: TestJobObjectEndsTheGrandchild in runner_windows_test.go")
	}
	treeTimeout(t)
}
