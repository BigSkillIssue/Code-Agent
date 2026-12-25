package hostworker

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os/exec"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

// TailChars is how much of what a docker command printed DockerResult.Tail keeps, in characters (runes).
const TailChars = 20_000

// streamTail is how much of each stream DockerCLI keeps: a build can print gigabytes, and only the end of
// it is ever shown.
const streamTail = 64 << 10

// killWait is how long a cancelled docker client may take to let go of its pipes once its process group
// was killed (a helper that escaped the group could otherwise hold them open for ever).
const killWait = 5 * time.Second

// Tail is the end of what the command printed: Out and Err, each right-trimmed of white space, empty ones
// left out, joined by a line break; the last TailChars characters of that.
func (r DockerResult) Tail() string {
	var parts []string
	for _, text := range []string{r.Out, r.Err} {
		if trimmed := strings.TrimRightFunc(text, unicode.IsSpace); trimmed != "" {
			parts = append(parts, trimmed)
		}
	}
	return lastRunes(strings.Join(parts, "\n"), TailChars)
}

// HostError is an expected failure with a hint on what to do (Python's HostError): no Docker, no gVisor,
// a database that does not start. The runner reports it as a JobResult; the preflight prints both lines.
type HostError struct {
	Msg      string
	HintText string
}

// Error is the message.
func (e *HostError) Error() string { return e.Msg }

// Hint says what to do about it.
func (e *HostError) Hint() string { return e.HintText }

// DockerCLI is the real docker program.
type DockerCLI struct {
	Binary string
}

// NewDockerCLI is the docker program at binary (a name looked up in PATH, or a path).
func NewDockerCLI(binary string) *DockerCLI {
	return &DockerCLI{Binary: binary}
}

// Run runs Binary with args: no shell, an empty stdin, the worker's environment. It keeps the last 64 KiB of
// stdout and of stderr. A program that cannot start is an error; a non-zero exit is the result's Code with
// a nil error. When ctx ends, the whole process group is killed and the error is ctx.Err().
func (d *DockerCLI) Run(ctx context.Context, args ...string) (DockerResult, error) {
	var out, errOut tailBuffer
	code, err := d.run(ctx, &out, &errOut, args)
	if err != nil {
		return DockerResult{}, err
	}
	return DockerResult{Code: code, Out: out.String(), Err: errOut.String()}, nil
}

// RunOut is Run with stdout going to w unchanged (binary-safe, no limit); Out stays "".
func (d *DockerCLI) RunOut(ctx context.Context, w io.Writer, args ...string) (DockerResult, error) {
	var errOut tailBuffer
	code, err := d.run(ctx, w, &errOut, args)
	if err != nil {
		return DockerResult{}, err
	}
	return DockerResult{Code: code, Err: errOut.String()}, nil
}

// run starts docker with an empty stdin and waits for it.
func (d *DockerCLI) run(ctx context.Context, stdout, stderr io.Writer, args []string) (int, error) {
	return runProgram(ctx, d.Binary, args, nil, stdout, stderr)
}

// runProgram starts a program in its own process group and waits for it; the exit code, or why it did not
// run. A nil stdin is empty, a nil stdout or stderr is dropped.
func runProgram(ctx context.Context, binary string, args []string, stdin io.Reader, stdout, stderr io.Writer) (int, error) {
	if err := ctx.Err(); err != nil {
		return 0, err
	}
	cmd := exec.CommandContext(ctx, binary, args...)
	cmd.Stdin, cmd.Stdout, cmd.Stderr = stdin, stdout, stderr
	cmd.WaitDelay = killWait
	ownProcessGroup(cmd)
	err := cmd.Run()
	if err != nil && ctx.Err() != nil {
		return 0, ctx.Err()
	}
	var exit *exec.ExitError
	switch {
	case errors.As(err, &exit):
		return exitCode(exit.ProcessState), nil
	case errors.Is(err, exec.ErrWaitDelay) && cmd.ProcessState != nil:
		// The program ended, but something it started still held its output: what it printed counts.
		return exitCode(cmd.ProcessState), nil
	case err != nil:
		return 0, err
	}
	return 0, nil
}

// tailBuffer keeps the last streamTail bytes written to it.
type tailBuffer struct {
	buf []byte
}

// Write keeps p's end; it never fails, so the program never blocks on a full pipe.
func (t *tailBuffer) Write(p []byte) (int, error) {
	if len(p) >= streamTail {
		t.buf = append(t.buf[:0], p[len(p)-streamTail:]...)
		return len(p), nil
	}
	t.buf = append(t.buf, p...)
	if len(t.buf) > 2*streamTail { // compact now and then rather than on every write
		t.buf = append(t.buf[:0], t.buf[len(t.buf)-streamTail:]...)
	}
	return len(p), nil
}

// String is what was kept as text: cut at a character boundary, invalid UTF-8 replaced as Python's
// decode(errors="replace") does.
func (t *tailBuffer) String() string {
	b := t.buf
	if len(b) > streamTail {
		b = b[len(b)-streamTail:]
	}
	for i := 0; i < utf8.UTFMax-1 && len(b) > 0 && !utf8.RuneStart(b[0]); i++ {
		b = b[1:]
	}
	return strings.ToValidUTF8(string(b), "�")
}

// dockerFor runs one docker command under its own deadline. When only that deadline runs out, the result
// is Python's exit 124 ("docker <cmd> took longer than <n>s"); when ctx itself ends (the job's time limit, a
// stop), the error is ctx.Err(), so the job is reported as cut off rather than as failed.
func dockerFor(ctx context.Context, d Docker, timeout time.Duration, args ...string) (DockerResult, error) {
	return within(ctx, timeout, args, func(child context.Context) (DockerResult, error) {
		return d.Run(child, args...)
	})
}

// dockerOutFor is dockerFor with stdout going to w.
func dockerOutFor(ctx context.Context, d DockerStream, timeout time.Duration, w io.Writer, args ...string) (DockerResult, error) {
	return within(ctx, timeout, args, func(child context.Context) (DockerResult, error) {
		return d.RunOut(child, w, args...)
	})
}

// within calls call with a child context of ctx that ends after timeout and sorts out whose deadline ended it.
func within(ctx context.Context, timeout time.Duration, args []string, call func(context.Context) (DockerResult, error)) (DockerResult, error) {
	if err := ctx.Err(); err != nil {
		return DockerResult{}, err
	}
	child, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	result, err := call(child)
	if err == nil {
		return result, nil
	}
	if ctx.Err() != nil {
		return DockerResult{}, ctx.Err()
	}
	if errors.Is(child.Err(), context.DeadlineExceeded) {
		name := ""
		if len(args) > 0 {
			name = args[0]
		}
		return DockerResult{Code: 124, Err: fmt.Sprintf("docker %s took longer than %.0fs", name, timeout.Seconds())}, nil
	}
	return DockerResult{}, err
}
