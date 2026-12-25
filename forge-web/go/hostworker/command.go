package hostworker

import (
	"bytes"
	"context"
	"errors"
	"io/fs"
	"os/exec"
	"strings"
	"time"
)

// commandWait is how long one iptables, wg or wg-quick may take.
const commandWait = 60 * time.Second

// The exit codes of a command that gave none of its own, as a shell and timeout(1) use them.
const (
	codeTimeout   = 124
	codeNotRun    = 126
	codeNoProgram = 127
)

// Command runs argv with stdin (no shell): the exit code and stdout. 127: no such program, 126: it could not
// be started, 124: it took too long or ctx ended (never 0). stderr is dropped: wg prints a bad key there.
type Command func(ctx context.Context, argv []string, stdin string) (code int, out string)

// RunCommand is the real Command: at most 60 s, in its own process group, which is killed as a whole. stdout
// comes complete, not as a tail: a cut-off `wg-quick strip` would take peers off the network.
func RunCommand(ctx context.Context, argv []string, stdin string) (int, string) {
	if len(argv) == 0 {
		return codeNoProgram, ""
	}
	ctx, cancel := context.WithTimeout(ctx, commandWait)
	defer cancel()
	var out bytes.Buffer
	code, err := runProgram(ctx, argv[0], argv[1:], strings.NewReader(stdin), &out, nil)
	switch {
	case err == nil:
		return code, out.String()
	case ctx.Err() != nil:
		return codeTimeout, ""
	case errors.Is(err, exec.ErrNotFound) || errors.Is(err, fs.ErrNotExist):
		return codeNoProgram, ""
	}
	return codeNotRun, ""
}
