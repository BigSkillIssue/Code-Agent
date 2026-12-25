package hostworker_test

// The docker command line (docker.py DockerCli, DockerResult.tail) and the runner's per-call deadline
// (decision 1). No real docker: the test binary is its own fake docker program (TestMain runs
// fakeDockerProgram when FORGE_FAKE_DOCKER is set), so these tests run on every OS. Killing the process
// group is in docker_linux_test.go.
//
// Python has no test of DockerCli itself (FakeDocker stands in everywhere); these follow the port note,
// section 6, and the orchestrator's decision 1: exit 124 for the call's own deadline, ctx.Err() for the
// job's, 64 KiB ring buffers, binary-safe RunOut, no stdin.

import (
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/BigSkillIssue/Code-Agent/forge-web/go/hostworker"
)

func TestMain(m *testing.M) {
	if os.Getenv("FORGE_FAKE_DOCKER") != "" {
		os.Exit(fakeDockerProgram(os.Args[1:]))
	}
	os.Exit(m.Run())
}

// fakeDockerProgram is the fake docker: its first argument says what it does.
func fakeDockerProgram(args []string) int {
	if len(args) == 0 {
		return 2
	}
	switch args[0] {
	case "echo": // echo <stdout> <stderr> <exit code>
		_, _ = os.Stdout.WriteString(args[1])
		_, _ = os.Stderr.WriteString(args[2])
		code, _ := strconv.Atoi(args[3])
		return code
	case "flood": // 200 000 bytes of "ä" and an end mark on each stream, in odd pieces
		for _, w := range []struct {
			f   *os.File
			end string
		}{{os.Stdout, "END-OUT"}, {os.Stderr, "END-ERR"}} {
			data := []byte(strings.Repeat("ä", 100_000) + w.end)
			for len(data) > 0 {
				n := min(4093, len(data))
				_, _ = w.f.Write(data[:n])
				data = data[n:]
			}
		}
		return 0
	case "binary": // 1 MiB of every byte value
		_, _ = os.Stdout.Write(binaryData())
		_, _ = os.Stderr.WriteString("note\n")
		return 0
	case "stdin":
		data, _ := io.ReadAll(os.Stdin)
		_, _ = os.Stdout.WriteString("stdin:" + strconv.Itoa(len(data)))
		return 0
	case "env":
		_, _ = os.Stdout.WriteString(os.Getenv("FORGE_PROBE"))
		return 0
	case "sleep":
		time.Sleep(60 * time.Second)
		return 0
	case "spawn": // spawn <pid file>: a grandchild that holds stdout, then wait
		child := exec.Command(os.Args[0], "sleep")
		child.Stdout, child.Stderr = os.Stdout, os.Stderr
		if err := child.Start(); err != nil {
			return 3
		}
		_ = os.WriteFile(args[1], []byte(strconv.Itoa(child.Process.Pid)), 0o600)
		time.Sleep(60 * time.Second)
		return 0
	}
	return 2
}

func binaryData() []byte {
	data := make([]byte, 1<<20)
	for i := range data {
		data[i] = byte(i % 256)
	}
	return data
}

// fakeCLI is DockerCLI running the fake docker program.
func fakeCLI(t *testing.T) *hostworker.DockerCLI {
	t.Helper()
	t.Setenv("FORGE_FAKE_DOCKER", "1")
	cli := hostworker.NewDockerCLI(os.Args[0])
	if cli.Binary != os.Args[0] {
		t.Fatalf("NewDockerCLI(%q).Binary = %q", os.Args[0], cli.Binary)
	}
	return cli
}

func TestDockerCLIReturnsWhatTheProgramPrintedAndItsExitCode(t *testing.T) {
	cli := fakeCLI(t)
	got, err := cli.Run(context.Background(), "echo", "hello\n", "oops", "3")
	if err != nil || got != (hostworker.DockerResult{Code: 3, Out: "hello\n", Err: "oops"}) {
		t.Errorf("Run = %+v, %v; want code 3 with both streams and no error", got, err)
	}
	got, err = cli.Run(context.Background(), "echo", "ok", "", "0")
	if err != nil || got != (hostworker.DockerResult{Out: "ok"}) {
		t.Errorf("Run = %+v, %v", got, err)
	}
}

func TestDockerCLIGivesNoStdinAndPassesTheEnvironmentOn(t *testing.T) {
	cli := fakeCLI(t)
	if got, err := cli.Run(context.Background(), "stdin"); err != nil || got.Out != "stdin:0" {
		t.Errorf("stdin = %+v, %v; want an empty stdin", got, err)
	}
	t.Setenv("FORGE_PROBE", "probe-1")
	if got, err := cli.Run(context.Background(), "env"); err != nil || got.Out != "probe-1" {
		t.Errorf("env = %+v, %v; want the worker's environment (DOCKER_HOST and the like)", got, err)
	}
}

func TestDockerCLIWithoutItsProgramIsAnError(t *testing.T) {
	cli := hostworker.NewDockerCLI(t.TempDir() + string(os.PathSeparator) + "no-docker")
	if got, err := cli.Run(context.Background(), "info"); err == nil {
		t.Errorf("Run of a missing program = %+v, nil; want an error", got)
	}
}

func TestDockerCLIKeepsTheLast64KiBOfEachStream(t *testing.T) {
	got, err := fakeCLI(t).Run(context.Background(), "flood")
	if err != nil || got.Code != 0 {
		t.Fatalf("flood = %v, %v", got.Code, err)
	}
	for name, text := range map[string]string{"END-OUT": got.Out, "END-ERR": got.Err} {
		if len(text) > 64<<10 || len(text) < 64<<10-3 {
			t.Errorf("%s: kept %d bytes, want the last 64 KiB", name, len(text))
		}
		if !utf8.ValidString(text) || !strings.HasSuffix(text, name) {
			t.Errorf("%s: not valid UTF-8 or not the end of what was printed", name)
		}
	}
}

func TestRunOutStreamsStdoutByteForByte(t *testing.T) {
	var out bytes.Buffer
	got, err := fakeCLI(t).RunOut(context.Background(), &out, "binary")
	if err != nil || got.Code != 0 || got.Out != "" || got.Err != "note\n" {
		t.Errorf("RunOut = %+v, %v; want code 0, no Out, stderr in Err", got, err)
	}
	if !bytes.Equal(out.Bytes(), binaryData()) {
		t.Errorf("RunOut wrote %d bytes, want the 1 MiB as printed (no ring buffer, no UTF-8 repair)", out.Len())
	}
}

func TestACancelledDockerCLIReturnsTheContextsError(t *testing.T) {
	cli := fakeCLI(t)
	ctx, cancel := context.WithCancel(context.Background())
	time.AfterFunc(200*time.Millisecond, cancel)
	began := time.Now()
	_, err := cli.Run(ctx, "sleep")
	if !errors.Is(err, context.Canceled) || time.Since(began) > 10*time.Second {
		t.Errorf("a cancelled Run = %v after %v; want context.Canceled at once", err, time.Since(began))
	}
	ctx, cancel = context.WithTimeout(context.Background(), 200*time.Millisecond)
	defer cancel()
	if _, err := cli.RunOut(ctx, io.Discard, "sleep"); !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("RunOut past its deadline = %v, want context.DeadlineExceeded", err)
	}
}

// waiting is a Docker that waits for its context and returns its error.
type waiting struct{}

func (waiting) Run(ctx context.Context, _ ...string) (hostworker.DockerResult, error) {
	<-ctx.Done()
	return hostworker.DockerResult{}, ctx.Err()
}

func TestDockerForTurnsItsOwnDeadlineInto124(t *testing.T) {
	got, err := hostworker.DockerFor(context.Background(), waiting{}, time.Second, "run", "--rm", "x")
	if err != nil || got != (hostworker.DockerResult{Code: 124, Err: "docker run took longer than 1s"}) {
		t.Errorf("DockerFor past its own deadline = %+v, %v", got, err)
	}
	got, err = hostworker.DockerFor(context.Background(), fakeCLI(t), 300*time.Millisecond, "sleep")
	if err != nil || got != (hostworker.DockerResult{Code: 124, Err: "docker sleep took longer than 0s"}) {
		t.Errorf("DockerFor of the real CLI past its deadline = %+v, %v", got, err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	time.AfterFunc(100*time.Millisecond, cancel)
	if _, err := hostworker.DockerFor(ctx, waiting{}, time.Minute, "exec"); !errors.Is(err, context.Canceled) {
		t.Errorf("DockerFor when the job is cancelled = %v, want context.Canceled", err)
	}
	ctx, cancel = context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancel()
	if _, err := hostworker.DockerFor(ctx, waiting{}, time.Minute, "exec"); !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("DockerFor past the job's deadline = %v, want the job's context.DeadlineExceeded, not 124", err)
	}
	d := newDockerStandIn()
	if got, err := hostworker.DockerFor(context.Background(), d, time.Minute, "volume", "inspect", "x"); err != nil || got.Code != 1 {
		t.Errorf("DockerFor of a quick command = %+v, %v; want its own result", got, err)
	}
}

func TestTailIsTheEndOfBothStreamsInCharacters(t *testing.T) {
	cases := []struct {
		r    hostworker.DockerResult
		want string
	}{
		{hostworker.DockerResult{Out: "a\n\n", Err: "b\n"}, "a\nb"},
		{hostworker.DockerResult{Out: "  \n", Err: "only err\n"}, "only err"},
		{hostworker.DockerResult{Out: "only out"}, "only out"},
		{hostworker.DockerResult{}, ""},
	}
	for _, tc := range cases {
		if got := tc.r.Tail(); got != tc.want {
			t.Errorf("Tail of %+v = %q, want %q", tc.r, got, tc.want)
		}
	}
	long := hostworker.DockerResult{Out: strings.Repeat("ä", 15_000), Err: strings.Repeat("ö", 15_000)}
	got := long.Tail()
	if utf8.RuneCountInString(got) != 20_000 || hostworker.TailChars != 20_000 ||
		got != strings.Repeat("ä", 4_999)+"\n"+strings.Repeat("ö", 15_000) {
		t.Errorf("Tail of 30 001 characters = %d characters, want the last 20 000", utf8.RuneCountInString(got))
	}
}
