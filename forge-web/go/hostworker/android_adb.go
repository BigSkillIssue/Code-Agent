package hostworker

import (
	"context"
	"errors"
	"fmt"
	"time"
)

// How a session talks to its emulator: adb in the emulator's container, through docker exec.

// shell runs one command line in the phone's shell; its parts must be quoted for it.
func (d *AndroidDevice) shell(ctx context.Context, command string) error {
	_, err := d.adb(ctx, adbWait, "shell", command)
	return err
}

// adb runs adb in the emulator's container; a failed command is a *devicesession.Problem.
func (d *AndroidDevice) adb(ctx context.Context, timeout time.Duration, args ...string) (DockerResult, error) {
	done, err := d.try(ctx, timeout, args...)
	if err != nil {
		return done, err
	}
	return done, adbFailed(args[0], done)
}

// try is adb for a command that may fail.
func (d *AndroidDevice) try(ctx context.Context, timeout time.Duration, args ...string) (DockerResult, error) {
	return dockerFor(ctx, d.host.Docker, timeout, append([]string{"exec", d.name, "adb"}, args...)...)
}

// capture is what a command on the phone prints, byte for byte, at most most bytes.
func (d *AndroidDevice) capture(ctx context.Context, command string, most int, what string) ([]byte, error) {
	out := &limitedBuffer{most: most}
	done, err := dockerOutFor(ctx, d.host.Docker, adbWait, out, "exec", d.name, "adb", "exec-out", command)
	if out.over { // before err: refusing the rest is what ended docker
		return nil, problem(fmt.Sprintf("%s larger than %d bytes", what, most))
	}
	if err != nil {
		return nil, err
	}
	return out.data, adbFailed("exec-out", done)
}

// adbFailed is the problem of an adb command that failed (nil: it did not). It names only the command, since
// its arguments may be what the agent typed.
func adbFailed(command string, done DockerResult) error {
	if done.Code == 0 {
		return nil
	}
	return problem("adb " + command + " failed: " + lastRunes(done.Tail(), 500))
}

// limitedBuffer keeps what is written to it until that is more than most bytes; then it takes nothing more.
type limitedBuffer struct {
	data []byte
	most int
	over bool
}

// Write keeps p, or refuses it whole when it goes over the limit.
func (b *limitedBuffer) Write(p []byte) (int, error) {
	if b.over || len(p) > b.most-len(b.data) {
		b.over = true
		return 0, errors.New("more output than the limit")
	}
	b.data = append(b.data, p...)
	return len(p), nil
}

// pause waits d, or returns ctx's error when it ends first.
func pause(ctx context.Context, d time.Duration) error {
	select {
	case <-time.After(d):
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}
