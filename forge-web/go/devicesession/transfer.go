package devicesession

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"time"
)

// The limits of the client's requests; the times hold for the answer's body too.
const (
	callWait         = 90 * time.Second // the server holds a long poll for 25 s
	sourceWait       = 3600 * time.Second
	maxJSON          = 16 << 20 // the largest JSON answer read; a real one is far smaller
	maxRefusal       = 64 << 10 // how much of a refusal is read, so that its connection can be used again
	defaultMaxSource = 2 << 30
)

// answered is the server's answer to an answer. Any valid JSON will do; only {"ended": true} says more.
type answered struct{ Ended bool }

// UnmarshalJSON takes what is no object as an answer that says nothing, as Python does.
func (a *answered) UnmarshalJSON(data []byte) error {
	var found map[string]any
	_ = json.Unmarshal(data, &found) // the decoder has made sure that it is JSON
	a.Ended = found["ended"] == true
	return nil
}

// ask posts payload as JSON (nil: no body) and reads the server's answer into out, checked as the Python model
// would (nil: not read). The status is 0 when no answer came; one that is no success is an error too, which
// never quotes the body: a refusal may echo the request with the worker's token.
func (c *Client) ask(ctx context.Context, path string, payload, out any) (int, error) {
	ctx, cancel := context.WithTimeout(ctx, callWait)
	defer cancel()
	var body io.Reader
	contentType := ""
	if payload != nil {
		data, err := json.Marshal(payload)
		if err != nil {
			return 0, err
		}
		body, contentType = bytes.NewReader(data), "application/json"
	}
	reply, err := c.Send(ctx, http.MethodPost, path, body, contentType)
	if err != nil {
		return 0, err
	}
	defer reply.Body.Close()
	if reply.StatusCode < 200 || reply.StatusCode > 299 {
		_, _ = io.CopyN(io.Discard, reply.Body, maxRefusal)
		return reply.StatusCode, fmt.Errorf("the server answered %d %s to %s %s", reply.StatusCode,
			http.StatusText(reply.StatusCode), http.MethodPost, path)
	}
	return reply.StatusCode, read(reply.Body, out)
}

// read decodes a JSON answer of bounded size into out and checks it.
func read(body io.Reader, out any) error {
	data, err := io.ReadAll(io.LimitReader(body, maxJSON+1))
	switch {
	case err != nil:
		return err
	case len(data) > maxJSON:
		return errors.New("the server's answer is too large")
	case out == nil:
		return nil
	}
	if err := json.Unmarshal(data, out); err != nil {
		return fmt.Errorf("the server's answer cannot be read: %w", err)
	}
	if model, ok := out.(interface{ Validate() error }); ok {
		if err := model.Validate(); err != nil {
			return fmt.Errorf("the server's answer is not valid: %w", err)
		}
	}
	return nil
}

// fetch writes the packed source at path to target.
func (c *Client) fetch(ctx context.Context, path, target string) error {
	ctx, cancel := context.WithTimeout(ctx, sourceWait)
	defer cancel()
	reply, err := c.Send(ctx, http.MethodGet, path, nil, "")
	if err != nil {
		return err
	}
	defer reply.Body.Close()
	if reply.StatusCode != http.StatusOK {
		return &Problem{Message: fmt.Sprintf("the server did not hand over the source (%d)", reply.StatusCode)}
	}
	most := c.MaxSource
	if most <= 0 {
		most = defaultMaxSource
	}
	if reply.ContentLength > most {
		return tooLarge(most)
	}
	return save(reply.Body, target, most)
}

// save writes at most most bytes of body to a new file that only the worker can read: it is a customer's code.
// A file or link that is there already (a crash left it) is replaced, never written through.
func save(body io.Reader, target string, most int64) error {
	if err := os.MkdirAll(filepath.Dir(target), 0o700); err != nil {
		return err
	}
	if err := os.Remove(target); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	out, err := os.OpenFile(target, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return err
	}
	written, err := io.Copy(out, io.LimitReader(body, most+1))
	if closeErr := out.Close(); err == nil {
		err = closeErr
	}
	if err == nil && written > most {
		err = tooLarge(most)
	}
	return err
}

// tooLarge is a source over the limit.
func tooLarge(most int64) error {
	return &Problem{Message: fmt.Sprintf("the source is larger than %d bytes", most)}
}
