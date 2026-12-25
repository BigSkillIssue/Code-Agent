package hostworker

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"

	fwcrypto "github.com/BigSkillIssue/Code-Agent/forge-web/go/crypto"
	"github.com/BigSkillIssue/Code-Agent/forge-web/go/wire/host"
)

// uploads are the kinds whose job makes a file for Forge Web: the file's extension and where it goes.
var uploads = map[host.JobKind]struct{ ext, route string }{
	host.Archive: {".fbk", "archive"},
	host.Android: {".aab", "artifact"},
}

// errNotNamesAndValues is secrets that are no JSON object of strings. The text says nothing of the
// plaintext, which a JSON error would quote.
var errNotNamesAndValues = errors.New("the secrets are not names and values")

// runApp is an app's job: its source and secrets, the runner within the job's time limit, then the upload
// of what an ok archive or android job made. Only the runner is under the time limit.
func (c *Client) runApp(ctx context.Context, job host.HostJob) (host.JobResult, error) {
	scratch, err := os.MkdirTemp("", "forge-host-")
	if err != nil {
		return host.JobResult{}, err
	}
	defer os.RemoveAll(scratch)
	source := ""
	if job.Kind.WithSource() {
		source = filepath.Join(scratch, "source.tar.gz")
		if err := c.download(ctx, job.ID, source); err != nil {
			return host.JobResult{}, err
		}
	}
	values := map[string]string{}
	if job.Kind.WithSecrets() {
		if values, err = c.Secrets(ctx, job.ID); err != nil {
			return host.JobResult{}, err
		}
	}
	runner := c.Runner
	if runner == nil {
		runner = PlaceholderRunner{}
	}
	runCtx, cancel := context.WithTimeout(ctx, seconds(job.TimeoutS))
	result, err := runner.Run(runCtx, job, source, values)
	over := timedOut(ctx, runCtx)
	cancel()
	switch {
	case over && (err != nil || !result.OK): // what did get done is reported as it is, or the server would offer it again
		return host.JobResult{}, errTooLong
	case err != nil:
		return host.JobResult{}, err
	}
	if upload, ok := uploads[job.Kind]; ok && result.OK {
		if err := c.upload(ctx, job.ID, upload.ext, upload.route); err != nil {
			return host.JobResult{}, err
		}
	}
	return result, nil
}

// jobPath is a job's route on the server.
func jobPath(id, what string) string {
	return "/api/host/jobs/" + url.PathEscape(id) + "/" + what
}

// download fetches the job's packed source into target.
func (c *Client) download(ctx context.Context, id, target string) error {
	ctx, cancel := context.WithTimeout(ctx, fileWait)
	defer cancel()
	resp, err := c.API.call(ctx, http.MethodGet, jobPath(id, "source"), nil, "")
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	out, err := os.OpenFile(target, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0o600)
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, resp.Body); err != nil {
		out.Close()
		return fmt.Errorf("fetching the source: %w", err)
	}
	return out.Close()
}

// upload sends what a job made (<DataDir>/outgoing/<id><ext>) to Forge Web; the file never stays on the
// host, whether the upload worked or not.
func (c *Client) upload(ctx context.Context, id, ext, route string) error {
	path := filepath.Join(c.DataDir, "outgoing", id+ext)
	defer os.Remove(path)
	file, err := os.Open(path)
	if err != nil {
		return err
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(ctx, transferWait)
	defer cancel()
	req, err := c.API.request(ctx, http.MethodPost, jobPath(id, route), file, "application/octet-stream")
	if err != nil {
		return err
	}
	req.ContentLength = info.Size()
	resp, err := c.API.send(req)
	if err != nil {
		return err
	}
	defer drain(resp)
	return statusError(req, resp)
}

// Secrets fetches GET /api/host/jobs/{id}/secrets and opens the box with Key. A box that does not open
// wraps crypto.ErrSealed; JSON that is not an object of strings is the error
// "the secrets are not names and values".
func (c *Client) Secrets(ctx context.Context, jobID string) (map[string]string, error) {
	var box host.SealedSecrets
	if err := c.API.callJSON(ctx, http.MethodGet, jobPath(jobID, "secrets"), nil, &box); err != nil {
		return nil, err
	}
	if err := box.Validate(); err != nil {
		return nil, fmt.Errorf("the sealed secrets are not valid: %w", err)
	}
	plain, err := fwcrypto.Open(c.Key, fwcrypto.Box{Ephemeral: box.Ephemeral, Nonce: box.Nonce, Sealed: box.Sealed})
	if err != nil {
		return nil, err
	}
	defer clear(plain)
	var found map[string]any
	if err := json.Unmarshal(plain, &found); err != nil || found == nil {
		return nil, errNotNamesAndValues
	}
	values := make(map[string]string, len(found))
	for name, value := range found {
		text, ok := value.(string)
		if !ok {
			return nil, errNotNamesAndValues
		}
		values[name] = text
	}
	return values, nil
}

// Report sends POST /api/host/jobs/{id}/result. Any 2xx is fine; 409 is nil (logged:
// "the server no longer waits for job <id>"); any other status >= 400 is an error. There is no retry:
// a result that never arrives makes the server offer the job again.
func (c *Client) Report(ctx context.Context, jobID string, result host.JobResult) error {
	ctx, cancel := context.WithTimeout(ctx, jsonWait)
	defer cancel()
	data, err := json.Marshal(result)
	if err != nil {
		return err
	}
	req, err := c.API.request(ctx, http.MethodPost, jobPath(jobID, "result"), bytes.NewReader(data), "application/json")
	if err != nil {
		return err
	}
	resp, err := c.API.send(req)
	if err != nil {
		return err
	}
	defer drain(resp)
	if resp.StatusCode == http.StatusConflict {
		c.log().Warn("the server no longer waits for job " + jobID)
		return nil
	}
	return statusError(req, resp)
}
