package winworker

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

// TokenEnv holds the worker's token when no token file is given. It is the worker's own: no job sees it.
// Not FORGE_*, because Forge reads those as its own settings.
const TokenEnv = "WIN_WORKER_TOKEN"

// MaxOutput is how many characters of a command's output are kept.
const MaxOutput = 2_000_000

// Quiet are the variables that keep dotnet and Kiota from talking about themselves in every job.
var Quiet = map[string]string{"DOTNET_CLI_TELEMETRY_OPTOUT": "1", "DOTNET_NOLOGO": "1", "KIOTA_TUTORIAL_ENABLED": "false"}

// pipeGrace is how long the output may stay open after a command ended and its leftover processes were
// ended; past it the output is cut off (a process outside the tree may still hold it).
const pipeGrace = 10 * time.Second

// Runner gives each job a folder and runs its commands.
type Runner interface {
	// Prepare makes a fresh, empty folder for the job: <work>/jobs/<id>.
	Prepare(ctx context.Context, jobID string) (string, error)
	// Run runs a command in cwd; its exit code and output (stdout and stderr together). The error is for a
	// command that cannot run at all, or for ctx ending.
	Run(ctx context.Context, argv []string, cwd string) (int, string, error)
	// Remove deletes a finished job's folder.
	Remove(folder string) error
}

// JobEnvironment is the environment a job's commands get: environ without TokenEnv (in any case, as Windows
// treats names), plus Quiet, each name once.
func JobEnvironment(environ []string) []string {
	quiet := make([]string, 0, len(Quiet))
	for name := range Quiet {
		quiet = append(quiet, name)
	}
	sort.Strings(quiet)
	kept := make([]string, 0, len(environ)+len(quiet))
	for _, entry := range environ {
		name := envName(entry)
		if strings.EqualFold(name, TokenEnv) || containsFold(quiet, name) {
			continue
		}
		kept = append(kept, entry)
	}
	for _, name := range quiet {
		kept = append(kept, name+"="+Quiet[name])
	}
	return kept
}

// envName is the name of an environment entry; Windows keeps entries like "=C:=C:\x", whose name starts
// with "=".
func envName(entry string) string {
	if entry == "" {
		return ""
	}
	if i := strings.IndexByte(entry[1:], '='); i >= 0 {
		return entry[:i+1]
	}
	return entry
}

func containsFold(names []string, name string) bool {
	for _, n := range names {
		if strings.EqualFold(n, name) {
			return true
		}
	}
	return false
}

// DirectRunner runs the commands on this machine itself, each job in a folder of its own under Work, as
// the user the worker runs as, without the worker's token. For a machine without the Sandbox feature (a VM
// of its own that holds nothing else) and for signing machines, which run no product's code.
type DirectRunner struct {
	Work string
}

// NewDirectRunner is a DirectRunner with its job folders under work.
func NewDirectRunner(work string) *DirectRunner {
	return &DirectRunner{Work: work}
}

// Prepare makes a fresh, empty folder for the job.
func (d *DirectRunner) Prepare(_ context.Context, jobID string) (string, error) {
	return freshFolder(d.Work, jobID)
}

// Run runs the command in cwd; see runCommand.
func (d *DirectRunner) Run(ctx context.Context, argv []string, cwd string) (int, string, error) {
	return runCommand(ctx, argv, cwd, JobEnvironment(os.Environ()))
}

// Remove deletes a finished job's folder.
func (d *DirectRunner) Remove(folder string) error {
	return os.RemoveAll(folder)
}

// freshFolder is <work>/jobs/<id>, emptied.
func freshFolder(work, jobID string) (string, error) {
	folder := filepath.Join(work, "jobs", jobID)
	if err := os.RemoveAll(folder); err != nil {
		return "", err
	}
	if err := os.MkdirAll(folder, 0o755); err != nil {
		return "", err
	}
	return folder, nil
}

// runCommand runs argv in cwd with env. stdout and stderr go into one pipe the worker reads into a ring of
// the last bytes. When the command ends (or ctx does), its whole process tree is ended (a job object on
// Windows, the process group elsewhere): what dotnet leaves running (build servers) would hold the output
// open and the job's folder locked. The error is non-nil only when the command cannot start or ctx ends.
func runCommand(ctx context.Context, argv []string, cwd string, env []string) (int, string, error) {
	if len(argv) == 0 {
		return 0, "", errors.New("no command to run")
	}
	cmd := exec.CommandContext(ctx, argv[0], argv[1:]...)
	cmd.Dir, cmd.Env = cwd, env
	cmd.WaitDelay = pipeGrace // after Cancel: the process is killed outright if it is still there then
	reader, writer, err := os.Pipe()
	if err != nil {
		return 0, "", err
	}
	defer reader.Close()
	cmd.Stdout, cmd.Stderr = writer, writer
	tree := newTree(cmd)
	err = cmd.Start()
	writer.Close() // the command has its own copy; EOF comes once every process holding it is gone
	if err != nil {
		return 0, "", fmt.Errorf("%s cannot be started: %w", argv[0], err)
	}
	tree.started()
	output, err := collect(cmd, tree, reader)
	if ctx.Err() != nil {
		return 0, output, fmt.Errorf("%s was stopped: %w", argv[0], ctx.Err())
	}
	var exit *exec.ExitError
	if err != nil && !errors.As(err, &exit) {
		return 0, output, err
	}
	return cmd.ProcessState.ExitCode(), output, nil
}

// collect reads the command's output until it ended and what it left running is ended too (or pipeGrace
// passed after that); the output and Wait's error.
func collect(cmd *exec.Cmd, tree *tree, reader *os.File) (string, error) {
	out := newRing(tailBytes)
	copied := make(chan struct{})
	go func() {
		defer close(copied)
		_, _ = io.Copy(out, reader)
	}()
	err := cmd.Wait()
	tree.end()
	timer := time.NewTimer(pipeGrace)
	defer timer.Stop()
	select {
	case <-copied:
	case <-timer.C:
		reader.Close()
		<-copied
	}
	return out.text(), err
}
