package winworker

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// The Windows Sandbox programs: the launcher a .wsb is handed to, and what is left of a sandbox to stop.
var (
	DefaultLauncher  = []string{"WindowsSandbox.exe"}
	SandboxProcesses = []string{"WindowsSandboxRemoteSession.exe", "WindowsSandboxClient.exe", "WindowsSandbox.exe"}
	DefaultStops     = stopsFor(SandboxProcesses)
)

func stopsFor(processes []string) [][]string {
	stops := make([][]string, 0, len(processes))
	for _, name := range processes {
		stops = append(stops, []string{"taskkill", "/F", "/IM", name})
	}
	return stops
}

// The sandbox's waits: its start, the pause between looks at the shared folder, its launcher's end.
const (
	defaultStartTimeout = 300 * time.Second
	defaultPoll         = 500 * time.Millisecond
	reapWait            = 10 * time.Second
	stopWait            = 30 * time.Second
)

// SandboxRunner runs each command of a build job in a throwaway Windows Sandbox of its own, one sandbox at
// a time: it sees the job's folder (read and write) and the tools (read only), and nothing else of this
// machine, not the worker's token. The jobs' folders are under Work, as DirectRunner keeps them. Make one
// with NewSandboxRunner: it makes the lock.
type SandboxRunner struct {
	Work         string
	Launcher     []string      // the launcher; the .wsb's path is appended
	Stops        [][]string    // run after every command: they close what is left of a sandbox
	Tools        []string      // the tools' folders the sandboxes get, read only
	MemoryMB     int           // a sandbox's memory
	StartTimeout time.Duration // how long a sandbox may take to start
	Poll         time.Duration // the pause between looks at the job's folder
	lock         chan struct{} // holds a token while the machine's one sandbox is taken
}

// NewSandboxRunner is a SandboxRunner with the job folders under work, the real launcher and stops, and
// the folders of the dotnet and vpk on PATH.
func NewSandboxRunner(work string) *SandboxRunner {
	return &SandboxRunner{Work: work, Launcher: append([]string{}, DefaultLauncher...),
		Stops: stopsFor(SandboxProcesses), Tools: ToolFolders(exec.LookPath), MemoryMB: DefaultMemoryMB,
		StartTimeout: defaultStartTimeout, Poll: defaultPoll, lock: make(chan struct{}, 1)}
}

// Prepare makes a fresh, empty folder for the job.
func (s *SandboxRunner) Prepare(_ context.Context, jobID string) (string, error) {
	return freshFolder(s.Work, jobID)
}

// Remove deletes a finished job's folder.
func (s *SandboxRunner) Remove(folder string) error {
	return os.RemoveAll(folder)
}

// Acquire takes the machine's one sandbox, waiting while a command or a device session has it.
func (s *SandboxRunner) Acquire(ctx context.Context) error {
	select {
	case s.lock <- struct{}{}:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

// Release gives the machine's sandbox back.
func (s *SandboxRunner) Release() {
	select {
	case <-s.lock:
	default:
	}
}

// Locked reports whether the machine's sandbox is taken.
func (s *SandboxRunner) Locked() bool {
	return len(s.lock) > 0
}

// Stop runs the stop commands, which close whatever is left of a sandbox; their failures are ignored (a
// process that is not there cannot be stopped).
func (s *SandboxRunner) Stop() {
	for _, stop := range s.Stops {
		if len(stop) == 0 {
			continue
		}
		ctx, cancel := context.WithTimeout(context.Background(), stopWait)
		_ = exec.CommandContext(ctx, stop[0], stop[1:]...).Run()
		cancel()
	}
}

// jobOf is the job's folder that cwd is in: <Work>/jobs/<first part of cwd below it>.
func (s *SandboxRunner) jobOf(cwd string) (string, error) {
	jobs := filepath.Join(s.Work, "jobs")
	rel, err := filepath.Rel(jobs, cwd)
	if err != nil || !filepath.IsLocal(rel) {
		realJobs, err1 := filepath.EvalSymlinks(jobs)
		realCwd, err2 := filepath.EvalSymlinks(cwd)
		if err1 != nil || err2 != nil {
			return "", fmt.Errorf("%s is in no job's folder", cwd)
		}
		if rel, err = filepath.Rel(realJobs, realCwd); err != nil || !filepath.IsLocal(rel) {
			return "", fmt.Errorf("%s is in no job's folder", cwd)
		}
	}
	first, _, _ := strings.Cut(filepath.ToSlash(rel), "/")
	return filepath.Join(jobs, first), nil
}

// Run runs a command in a sandbox of its own: it writes the command's request, script and .wsb into the
// job's .sandbox folder, waits for the machine's sandbox, launches it and waits for the exit code the
// script leaves. A sandbox that does not start, or a command that left links in the job's folder, gives
// code 1 and a message; the error is for ctx ending (the sandbox is stopped then too).
func (s *SandboxRunner) Run(ctx context.Context, argv []string, cwd string) (int, string, error) {
	job, err := s.jobOf(cwd)
	if err != nil {
		return 0, "", err
	}
	control := filepath.Join(job, sandboxControl)
	nonce, err := newNonce()
	if err != nil {
		return 0, "", err
	}
	wsb, err := s.writeCommand(control, nonce, argv, cwd, job)
	if err != nil {
		return 0, "", err
	}
	if err := s.Acquire(ctx); err != nil {
		return 0, "", err
	}
	code, output, launched, err := s.runLocked(ctx, control, nonce, wsb)
	s.Release()
	if err != nil || !launched {
		return code, output, err
	}
	return s.refuseLinks(job, code, output)
}

// newNonce names one command's files: 16 hex digits nobody can guess.
func newNonce() (string, error) {
	random := make([]byte, 8)
	if _, err := rand.Read(random); err != nil {
		return "", err
	}
	return hex.EncodeToString(random), nil
}

// writeCommand writes <nonce>.json, .ps1 (with a BOM) and .wsb; the .wsb's path.
func (s *SandboxRunner) writeCommand(control, nonce string, argv []string, cwd, job string) (string, error) {
	if err := os.MkdirAll(control, 0o755); err != nil {
		return "", err
	}
	base := filepath.Join(control, nonce)
	if err := os.WriteFile(base+".json", SandboxRequest(argv, cwd, job, s.Tools), 0o644); err != nil {
		return "", err
	}
	if err := writeScript(base+".ps1", SandboxScript(nonce)); err != nil {
		return "", err
	}
	wsb := base + ".wsb"
	return wsb, os.WriteFile(wsb, []byte(WsbConfig(job, s.Tools, nonce, s.MemoryMB)), 0o644)
}

// runLocked launches the sandbox, waits for its result and stops it, holding the machine's sandbox;
// launched is false when the launcher could not even start. The result is read only once the sandbox is
// stopped: until then it could swap .exit or .out for a link to this machine's files.
func (s *SandboxRunner) runLocked(ctx context.Context, control, nonce, wsb string) (int, string, bool, error) {
	sandbox, err := startLauncher(s.Launcher, wsb)
	if err != nil {
		return 1, "Windows Sandbox cannot be started here: " + err.Error(), false, nil
	}
	problem, err := s.wait(ctx, filepath.Join(control, nonce), sandbox)
	s.Stop()
	sandbox.reap()
	if err != nil {
		return 0, "", true, err
	}
	if problem != "" {
		return 1, problem, true, nil
	}
	code, output := readResult(filepath.Join(control, nonce))
	return code, output, true, nil
}

// refuseLinks fails a command that left links in the job's folder: they could point at this machine's
// files, which the next command (or the upload) would read.
func (s *SandboxRunner) refuseLinks(job string, code int, output string) (int, string, error) {
	links, err := LinksIn(job)
	if err != nil {
		return 1, "the job's folder cannot be checked for links: " + err.Error(), nil
	}
	if len(links) == 0 {
		return code, output, nil
	}
	names := make([]string, 0, 5)
	for _, link := range links[:min(5, len(links))] {
		rel, _ := filepath.Rel(job, link)
		names = append(names, rel)
	}
	return 1, "the command made links in the job's folder, which are refused: " + strings.Join(names, ", "), nil
}

// exitText is an exit code as the script writes it: digits, maybe negative.
var exitText = regexp.MustCompile(`^-?[0-9]+$`)

// wait waits for the command's exit code in <base>.exit; a problem when the sandbox did not start.
func (s *SandboxRunner) wait(ctx context.Context, base string, launched *launch) (string, error) {
	deadline := time.Now().Add(s.StartTimeout)
	for !isFile(base + ".exit") {
		if !isFile(base+".started") && (launched.failed() || time.Now().After(deadline)) {
			return "Windows Sandbox did not start (is the Windows Sandbox feature on?)", nil
		}
		if err := sleep(ctx, s.Poll); err != nil {
			return "", err
		}
	}
	return "", sleep(ctx, s.Poll) // the output is closed before the exit code is written
}

// readResult is the exit code in <base>.exit (1 unless it is a whole number) and the output in <base>.out.
func readResult(base string) (int, string) {
	raw, err := readTail(base+".exit", 64)
	code := 1
	if text := strings.TrimSpace(raw); err == nil && exitText.MatchString(text) {
		if n, err := strconv.Atoi(text); err == nil {
			code = n
		}
	}
	out, err := readTail(base+".out", tailBytes)
	if err != nil {
		return code, ""
	}
	return code, out
}

// readTail reads the end of a plain file the sandbox left (at most limit bytes); a link or anything else
// that is no plain file is not followed, and neither is a file swapped for a link between the look and the
// open (os.SameFile of the open file against the Lstat). For .out: the BOM goes, and the text is decoded as Python's
// utf-8-sig with "replace" does.
func readTail(path string, limit int64) (string, error) {
	info, err := os.Lstat(path)
	if err != nil {
		return "", err
	}
	if !info.Mode().IsRegular() || reparsePoint(path) {
		return "", errors.New(path + " is no plain file")
	}
	file, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer file.Close()
	opened, err := file.Stat()
	if err != nil || !opened.Mode().IsRegular() || !os.SameFile(info, opened) { // swapped since the Lstat
		return "", errors.New(path + " changed while it was read")
	}
	cut := opened.Size() > limit
	if cut {
		if _, err := file.Seek(opened.Size()-limit, io.SeekStart); err != nil {
			return "", err
		}
	}
	data, err := io.ReadAll(io.LimitReader(file, limit))
	if err != nil {
		return "", err
	}
	if !cut {
		data = withoutBOM(data)
	}
	return outputText(data, cut), nil
}

// sleep waits for d, or until ctx ends (its error then).
func sleep(ctx context.Context, d time.Duration) error {
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-timer.C:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

// launch is a started sandbox launcher; done closes once it ended, with its exit code in code.
type launch struct {
	cmd  *exec.Cmd
	done chan struct{}
	code int
}

// startLauncher starts the launcher with the .wsb, in the jobs' environment (without the worker's token)
// and in the .wsb's folder, so nothing it leaves behind lands in the worker's own folder.
func startLauncher(launcher []string, wsb string) (*launch, error) {
	if len(launcher) == 0 {
		return nil, errors.New("no launcher")
	}
	argv := append(append([]string{}, launcher...), wsb)
	cmd := exec.Command(argv[0], argv[1:]...)
	cmd.Env, cmd.Dir = JobEnvironment(os.Environ()), filepath.Dir(wsb)
	if err := cmd.Start(); err != nil {
		return nil, err
	}
	l := &launch{cmd: cmd, done: make(chan struct{})}
	go func() {
		err := cmd.Wait()
		l.code = -1
		if cmd.ProcessState != nil {
			l.code = cmd.ProcessState.ExitCode()
		}
		if err != nil && l.code == 0 {
			l.code = -1
		}
		close(l.done)
	}()
	return l, nil
}

// failed reports whether the launcher ended with a code other than 0 (a sandbox that will not come).
func (l *launch) failed() bool {
	select {
	case <-l.done:
		return l.code != 0
	default:
		return false
	}
}

// reap waits for the launcher to end once its sandbox is closed, and ends it if it does not.
func (l *launch) reap() {
	timer := time.NewTimer(reapWait)
	defer timer.Stop()
	select {
	case <-l.done:
	case <-timer.C:
		_ = l.cmd.Process.Kill()
		<-l.done
	}
}
