package hostworker

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"time"

	"github.com/BigSkillIssue/Code-Agent/forge-web/go/wire/host"
)

const tooLong = "the job took longer than its time limit"

// Poll is one long poll (POST /api/host/poll, JSON PollRequest{free_slots: max(Slots-running, 1), version,
// running: the running job ids, sorted, [] and never null}). It keeps the answer's roles and mesh revision
// and returns its job (nil: none). Any status >= 400, a broken answer or an invalid job is an error.
func (c *Client) Poll(ctx context.Context) (*host.HostJob, error) {
	running := c.runningIDs()
	request := host.PollRequest{
		FreeSlots: min(max(c.slots()-len(running), 1), maxSlots),
		Version:   c.API.version(),
		Running:   &running,
	}
	if err := request.Validate(); err != nil {
		return nil, fmt.Errorf("the poll is not valid: %w", err)
	}
	var answer host.PollAnswer
	if err := c.API.callJSON(ctx, http.MethodPost, "/api/host/poll", request, &answer); err != nil {
		return nil, err
	}
	if err := answer.Validate(); err != nil {
		return nil, fmt.Errorf("the server's answer is not valid: %w", err)
	}
	c.mu.Lock()
	c.roles, c.revision = answer.Roles, answer.MeshRevision
	c.mu.Unlock()
	return answer.Job, nil
}

// handle answers one job: a blob job, an app's job, or the refusal of a role this host does not have.
// A job the stop cut short gets no answer; the server offers it again.
func (c *Client) handle(ctx context.Context, job host.HostJob) {
	var result host.JobResult
	switch {
	case job.Kind.Blob():
		result = c.blobResult(ctx, job)
	case !c.hasRole(host.RoleApps): // every other kind of job is an app's
		result = host.JobResult{OK: false, Error: NotApps}
	default:
		result = c.appResult(ctx, job)
	}
	if ctx.Err() != nil {
		return
	}
	if err := c.Report(ctx, job.ID, fitResult(result)); err != nil {
		c.log().Warn(fmt.Sprintf("reporting job %s failed: %s", job.ID, err))
	}
}

// blobResult runs a storage node's job: keep, send back or remove a blob.
func (c *Client) blobResult(ctx context.Context, job host.HostJob) host.JobResult {
	if !c.hasRole(host.RoleStorage) {
		return host.JobResult{OK: false, Error: NotStorage}
	}
	runCtx, cancel := context.WithTimeout(ctx, seconds(job.TimeoutS))
	defer cancel()
	result, err := c.Blobs.Run(runCtx, c.API, job)
	switch {
	case timedOut(ctx, runCtx):
		return host.JobResult{OK: false, Error: tooLong}
	case err != nil:
		c.log().Warn(fmt.Sprintf("blob job %s failed: %s", job.ID, err))
		return host.JobResult{OK: false, Error: "the node could not run the job: " + err.Error()}
	}
	return result
}

// appResult fetches what an app's job needs, runs it within its time limit and uploads what it made.
func (c *Client) appResult(ctx context.Context, job host.HostJob) host.JobResult {
	result, err := c.runApp(ctx, job)
	if errors.Is(err, errTooLong) {
		return host.JobResult{OK: false, Error: tooLong}
	}
	if err != nil {
		c.log().Warn(fmt.Sprintf("job %s failed: %s", job.ID, err))
		return host.JobResult{OK: false, Error: "the host could not run the job: " + err.Error()}
	}
	return result
}

// errTooLong is a runner that was still busy when the job's time limit was over.
var errTooLong = errors.New(tooLong)

// timedOut says whether the job's own deadline ended it, not the worker's stop.
func timedOut(ctx, runCtx context.Context) bool {
	return ctx.Err() == nil && errors.Is(runCtx.Err(), context.DeadlineExceeded)
}

// seconds is a wire time limit as a duration.
func seconds(s float64) time.Duration { return time.Duration(s * float64(time.Second)) }

// fitResult cuts the result's texts to their wire limits, so the server never refuses it with 422 and the
// job is answered after all.
func fitResult(r host.JobResult) host.JobResult {
	r.Error = cutRunes(r.Error, 2_000)
	r.Hint = cutRunes(r.Hint, 2_000)
	r.LogTail = lastRunes(r.LogTail, host.MaxLogChars) // a log tail keeps its end
	return r
}
