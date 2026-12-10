package winworker

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"path/filepath"
	"sync"
	"time"

	"github.com/BigSkillIssue/Code-Agent/forge-web/go/wire/devicewire"
	"github.com/BigSkillIssue/Code-Agent/forge-web/go/wire/win"
)

// The pauses after network trouble: the first, doubled each time up to the most.
const (
	defaultBackoff    = time.Second
	defaultMaxBackoff = 60 * time.Second
)

// Options set up a Client (and its DeviceClient); the zero value is the Python worker's defaults.
type Options struct {
	Slots        int           // jobs at once; 1 when 0
	SignTemplate string        // a signing machine's signing command, with {{file}}
	Devices      bool          // device sessions wanted (only with a SandboxRunner, never on a signing machine)
	HTTP         *http.Client  // nil: own client, 90 s per call (connecting 30 s), an hour for files
	Version      string        // the X-Forge-Win-Worker header and PollRequest.version
	Backoff      time.Duration // the first pause after network trouble; 1 s when 0
	MaxBackoff   time.Duration // the longest pause; 60 s when 0
	Logger       *slog.Logger  // nil: slog.Default()
	MakeDevice   DeviceMaker   // nil: NewWindowsDevice
}

// withDefaults fills in what is not set.
func (o Options) withDefaults() Options {
	if o.Slots <= 0 {
		o.Slots = 1
	}
	if o.Backoff <= 0 {
		o.Backoff = defaultBackoff
	}
	if o.MaxBackoff <= 0 {
		o.MaxBackoff = defaultMaxBackoff
	}
	if o.Logger == nil {
		o.Logger = slog.Default()
	}
	if o.MakeDevice == nil {
		o.MakeDevice = func(s *SandboxRunner, offer devicewire.DeviceOffer) Device { return NewWindowsDevice(s, offer) }
	}
	return o
}

// Client takes jobs from one Forge Web server and runs them with a runner. It only ever connects out, so
// the machine needs no open port. While a slot is free it asks for a job; each job runs on its own. A
// signing machine takes only pack jobs, a build machine only build jobs.
type Client struct {
	api    *api
	runner Runner
	opts   Options
	mu     sync.Mutex
	busy   int
	room   chan struct{} // a job ended: look for a free slot again
}

// NewClient is a client of server (a trailing "/" is dropped) with the worker's token.
func NewClient(server, token string, runner Runner, opts Options) *Client {
	opts = opts.withDefaults()
	return &Client{api: newAPI(server, token, opts), runner: runner, opts: opts, room: make(chan struct{}, 1)}
}

// Devices reports whether the client serves device sessions too: only when asked, in a Windows Sandbox,
// and never on a signing machine.
func (c *Client) Devices() bool {
	_, sandbox := c.runner.(*SandboxRunner)
	return c.opts.Devices && sandbox && c.opts.SignTemplate == ""
}

// Serve asks for jobs (and device sessions) until ctx ends; network trouble only slows it down. Then it
// ends the running jobs, waits for them and returns nil.
func (c *Client) Serve(ctx context.Context) error {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	var jobs sync.WaitGroup
	if sandbox, ok := c.runner.(*SandboxRunner); ok && c.Devices() {
		devices := &DeviceClient{api: c.api, sandbox: sandbox, opts: c.opts}
		jobs.Go(func() { _ = devices.Serve(ctx) })
	}
	backoff := c.opts.Backoff
	for c.waitForRoom(ctx) {
		offer, err := c.poll(ctx)
		if ctx.Err() != nil {
			break
		}
		if err != nil {
			c.api.log.Warn("asking the server for work failed", "error", err)
			if sleep(ctx, backoff) != nil {
				break
			}
			backoff = min(2*backoff, c.opts.MaxBackoff)
			continue
		}
		backoff = c.opts.Backoff
		if offer != nil {
			c.start(ctx, &jobs, *offer)
		}
	}
	cancel()
	jobs.Wait()
	return nil
}

// waitForRoom waits until a slot is free; false once ctx ended.
func (c *Client) waitForRoom(ctx context.Context) bool {
	for {
		c.mu.Lock()
		free := c.busy < c.opts.Slots
		c.mu.Unlock()
		if ctx.Err() != nil {
			return false
		}
		if free {
			return true
		}
		select {
		case <-ctx.Done():
			return false
		case <-c.room:
		}
	}
}

// poll is one long poll: a job, or nil.
func (c *Client) poll(ctx context.Context) (*win.JobOffer, error) {
	c.mu.Lock()
	body := win.PollRequest{FreeSlots: c.opts.Slots - c.busy, Version: c.opts.Version}
	c.mu.Unlock()
	status, data, err := c.api.call(ctx, http.MethodPost, "/api/win/poll", body)
	if err != nil {
		return nil, err
	}
	if !success(status) {
		return nil, statusError(http.MethodPost, "/api/win/poll", status)
	}
	var answer win.PollAnswer
	if err := decodeValid(data, &answer); err != nil {
		return nil, err
	}
	return answer.Job, nil
}

// start runs a job on its own, in one of the slots.
func (c *Client) start(ctx context.Context, jobs *sync.WaitGroup, offer win.JobOffer) {
	c.mu.Lock()
	c.busy++
	c.mu.Unlock()
	jobs.Go(func() {
		defer func() {
			c.mu.Lock()
			c.busy--
			c.mu.Unlock()
			select {
			case c.room <- struct{}{}:
			default:
			}
		}()
		c.Handle(ctx, offer)
	})
}

// Refusal says why this machine does not take the job ("" when it does).
func (c *Client) Refusal(offer win.JobOffer) string {
	if c.opts.SignTemplate != "" && offer.Build != nil {
		return "this is a signing machine: it never builds a product's code"
	}
	if c.opts.SignTemplate == "" && offer.Pack != nil {
		return "this machine has no signing command (--sign-template): it signs nothing"
	}
	return ""
}

// Handle fetches the job's input, runs the job within its time limit, sends what it made and the report,
// and removes the job's folder. The server hears about every job it handed out, unless the worker stops.
func (c *Client) Handle(ctx context.Context, offer win.JobOffer) {
	folder := ""
	result := c.outcome(ctx, offer, &folder)
	if folder != "" {
		defer func() {
			if err := c.runner.Remove(folder); err != nil {
				c.api.log.Warn("removing a job's folder failed", "job", offer.ID, "error", err)
			}
		}()
	}
	if ctx.Err() != nil {
		c.api.log.Info("the worker stopped during a job", "job", offer.ID)
		return
	}
	if err := c.report(ctx, offer.ID, result); err != nil {
		c.api.log.Warn("reporting a job failed", "job", offer.ID, "error", err)
	}
}

// outcome runs the job; its result. folder is set once the job has one.
func (c *Client) outcome(ctx context.Context, offer win.JobOffer, folder *string) win.JobResult {
	if refusal := c.Refusal(offer); refusal != "" {
		return c.couldNotRun(errors.New(refusal))
	}
	prepared, err := c.runner.Prepare(ctx, offer.ID)
	if err != nil {
		return c.couldNotRun(err)
	}
	*folder = prepared
	input := SourceFile
	if offer.Pack != nil {
		input = AppZip
	}
	path := "/api/win/jobs/" + offer.ID + "/source"
	if status, err := c.api.download(ctx, path, filepath.Join(prepared, input)); err != nil || status != http.StatusOK {
		if err == nil {
			err = statusError(http.MethodGet, path, status)
		}
		return c.couldNotRun(err)
	}
	jobCtx, cancel := context.WithTimeout(ctx, seconds(offer.TimeoutS))
	result, err := c.runJob(jobCtx, offer, prepared)
	cancel()
	if err != nil && jobCtx.Err() != nil && ctx.Err() == nil {
		return win.JobResult{Error: "the job took longer than its time limit"}
	}
	if err == nil && result.OK {
		err = c.api.upload(ctx, "/api/win/jobs/"+offer.ID+"/package", filepath.Join(prepared, UploadZip))
	}
	if err != nil {
		return c.couldNotRun(err)
	}
	return result
}

// couldNotRun is the result of a job the worker could not run.
func (c *Client) couldNotRun(err error) win.JobResult {
	c.api.log.Error("a job could not run", "error", err)
	return win.JobResult{Error: firstRunes("the Windows worker could not run the job: "+err.Error(), 2000)}
}

// runJob is the job itself.
func (c *Client) runJob(ctx context.Context, offer win.JobOffer, folder string) (win.JobResult, error) {
	if offer.Build != nil {
		return BuildJob(ctx, folder, *offer.Build, c.runner.Run)
	}
	if offer.Pack == nil {
		return win.JobResult{}, errors.New("the job has no parameters")
	}
	return PackJob(ctx, folder, *offer.Pack, c.keepLog(c.runner.Run), c.opts.SignTemplate)
}

// keepLog logs the output of a signing machine's commands here: the result does not carry it.
func (c *Client) keepLog(run Run) Run {
	return func(ctx context.Context, argv []string, cwd string) (int, string, error) {
		code, output, err := run(ctx, argv, cwd)
		c.api.log.Info("command on this signing machine", "command", argv[0], "code", code, "output", Tail(output))
		return code, output, err
	}
}

// report tells the server how the job ended; a server that no longer waits for it (409) is only logged.
func (c *Client) report(ctx context.Context, jobID string, result win.JobResult) error {
	path := "/api/win/jobs/" + jobID + "/result"
	status, _, err := c.api.call(ctx, http.MethodPost, path, result)
	if err != nil {
		return err
	}
	if status == http.StatusConflict {
		c.api.log.Warn("the server no longer waits for the job", "job", jobID)
		return nil
	}
	if !success(status) {
		return statusError(http.MethodPost, path, status)
	}
	return nil
}
