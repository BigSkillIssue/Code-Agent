package winworker

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"os"
	"strings"
	"time"
)

// The time limits of the server calls, as the Python worker's: 90 s a call (connecting 30 s of them), an
// hour to send or fetch a job's files.
const (
	callTimeout     = 90 * time.Second
	connectTimeout  = 30 * time.Second
	transferTimeout = 3600 * time.Second
	maxAnswerBytes  = 16 << 20 // a JSON answer of the server is far smaller
)

// api is the worker's side of /api/win: every call carries the worker's token and version.
type api struct {
	base, token, version string
	http                 *http.Client
	log                  *slog.Logger
}

func newAPI(server, token string, opts Options) *api {
	client := opts.HTTP
	if client == nil {
		client = defaultHTTP()
	}
	logger := opts.Logger
	if logger == nil {
		logger = slog.Default()
	}
	return &api{base: strings.TrimRight(server, "/"), token: token, version: opts.Version, http: client, log: logger}
}

// defaultHTTP connects within 30 s and never follows a redirect, as httpx: the token stays with the server
// it was made for.
func defaultHTTP() *http.Client {
	transport := http.DefaultTransport.(*http.Transport).Clone()
	transport.DialContext = (&net.Dialer{Timeout: connectTimeout, KeepAlive: 30 * time.Second}).DialContext
	return &http.Client{Transport: transport, CheckRedirect: func(*http.Request, []*http.Request) error {
		return http.ErrUseLastResponse
	}}
}

// newRequest is a request to the server with the worker's headers.
func (a *api) newRequest(ctx context.Context, method, path string, body io.Reader, contentType string) (*http.Request, error) {
	if body == nil {
		body = http.NoBody
	}
	request, err := http.NewRequestWithContext(ctx, method, a.base+path, body)
	if err != nil {
		return nil, err
	}
	request.Header.Set("Authorization", "Bearer "+a.token)
	request.Header.Set("X-Forge-Win-Worker", a.version)
	if contentType != "" {
		request.Header.Set("Content-Type", contentType)
	}
	return request, nil
}

// send sends one request and gives back whatever the server answers; the device loop reads it.
func (a *api) send(ctx context.Context, method, path string, body io.Reader, contentType string) (*http.Response, error) {
	request, err := a.newRequest(ctx, method, path, body, contentType)
	if err != nil {
		return nil, err
	}
	return a.http.Do(request)
}

// call sends payload as JSON (nothing when nil) and reads the answer; its status and body.
func (a *api) call(ctx context.Context, method, path string, payload any) (int, []byte, error) {
	ctx, cancel := context.WithTimeout(ctx, callTimeout)
	defer cancel()
	var body io.Reader
	contentType := ""
	if payload != nil {
		data, err := json.Marshal(payload)
		if err != nil {
			return 0, nil, err
		}
		body, contentType = bytes.NewReader(data), "application/json"
	}
	request, err := a.newRequest(ctx, method, path, body, contentType)
	if err != nil {
		return 0, nil, err
	}
	reply, err := a.http.Do(request)
	if err != nil {
		return 0, nil, err
	}
	defer reply.Body.Close()
	data, err := io.ReadAll(io.LimitReader(reply.Body, maxAnswerBytes))
	return reply.StatusCode, data, err
}

// download writes what path answers with to target when the server answers 200; the status.
func (a *api) download(ctx context.Context, path, target string) (int, error) {
	ctx, cancel := context.WithTimeout(ctx, transferTimeout)
	defer cancel()
	request, err := a.newRequest(ctx, http.MethodGet, path, nil, "")
	if err != nil {
		return 0, err
	}
	reply, err := a.http.Do(request)
	if err != nil {
		return 0, err
	}
	defer reply.Body.Close()
	if reply.StatusCode != http.StatusOK {
		return reply.StatusCode, nil
	}
	out, err := os.Create(target)
	if err != nil {
		return 0, err
	}
	if _, err := io.Copy(out, reply.Body); err != nil {
		out.Close()
		return 0, err
	}
	return reply.StatusCode, out.Close()
}

// upload sends the file at source to path, as a stream.
func (a *api) upload(ctx context.Context, path, source string) error {
	ctx, cancel := context.WithTimeout(ctx, transferTimeout)
	defer cancel()
	file, err := os.Open(source)
	if err != nil {
		return err
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil {
		return err
	}
	request, err := a.newRequest(ctx, http.MethodPost, path, file, "application/octet-stream")
	if err != nil {
		return err
	}
	request.ContentLength = info.Size()
	reply, err := a.http.Do(request)
	if err != nil {
		return err
	}
	defer reply.Body.Close()
	_, _ = io.Copy(io.Discard, io.LimitReader(reply.Body, maxAnswerBytes))
	if !success(reply.StatusCode) {
		return statusError(http.MethodPost, path, reply.StatusCode)
	}
	return nil
}

// success is what httpx's raise_for_status lets pass: a 2xx status.
func success(status int) bool { return status >= 200 && status < 300 }

// statusError says the server refused a call.
func statusError(method, path string, status int) error {
	return fmt.Errorf("the server answered %d %s to %s %s", status, http.StatusText(status), method, path)
}

// decodeValid reads a JSON answer into v and checks it as the Python model would.
func decodeValid(data []byte, v interface{ Validate() error }) error {
	if err := json.Unmarshal(data, v); err != nil {
		return fmt.Errorf("the server's answer cannot be read: %w", err)
	}
	if err := v.Validate(); err != nil {
		return fmt.Errorf("the server's answer is not valid: %w", err)
	}
	return nil
}
