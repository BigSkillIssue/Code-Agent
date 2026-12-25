package hostworker

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"strings"
	"sync"
	"time"
	"unicode/utf8"
)

// The deadlines of the worker's calls. There is no overall http.Client.Timeout, which would also cut off a
// blob of many gigabytes: each call has its own deadline, and the transport waits at most headerWait for
// the server to start its answer (the long poll is held 25 s).
const (
	connectWait  = 30 * time.Second
	headerWait   = 90 * time.Second
	jsonWait     = 90 * time.Second   // a poll, a result, secrets, metrics, the downloads list
	fileWait     = 600 * time.Second  // a job's source, one download file
	transferWait = 3600 * time.Second // a blob, an upload
	maxJSON      = 16 << 20           // the largest JSON answer read; a plan is far smaller
	maxDetail    = 64 << 10           // how much of a refusal's body is read for its reason
)

// API is one Forge Web server as the worker reaches it.
type API struct {
	Server  string       // Forge Web's URL; a trailing "/" is dropped before paths are added
	Token   string       // "Authorization: Bearer <Token>" on every request; "" sends none (the join)
	Version string       // "X-Forge-Host-Worker" on every request and PollRequest.version, cut to 40 characters
	HTTP    *http.Client // nil: a client without an overall timeout; per-call deadlines

	once     sync.Once
	fallback *http.Client
}

// version is the worker's version as the server stores it: at most 40 characters.
func (a *API) version() string { return cutRunes(a.Version, 40) }

// client is the HTTP client of every call; the fallback is made once so its connections are reused.
func (a *API) client() *http.Client {
	if a.HTTP != nil {
		return a.HTTP
	}
	a.once.Do(func() { a.fallback = newHTTPClient() })
	return a.fallback
}

// newHTTPClient is the worker's own client: deadlines for connecting and for the answer's start, none
// for the whole transfer.
func newHTTPClient() *http.Client {
	transport := &http.Transport{
		Proxy:                 http.ProxyFromEnvironment,
		DialContext:           (&net.Dialer{Timeout: connectWait, KeepAlive: 30 * time.Second}).DialContext,
		TLSHandshakeTimeout:   connectWait,
		ResponseHeaderTimeout: headerWait,
		IdleConnTimeout:       90 * time.Second,
		MaxIdleConnsPerHost:   4,
		ForceAttemptHTTP2:     true,
	}
	return &http.Client{Transport: transport}
}

// request is a request to the server with the worker's headers.
func (a *API) request(ctx context.Context, method, path string, body io.Reader, contentType string) (*http.Request, error) {
	req, err := http.NewRequestWithContext(ctx, method, strings.TrimRight(a.Server, "/")+path, body)
	if err != nil {
		return nil, err
	}
	if a.Token != "" {
		req.Header.Set("Authorization", "Bearer "+a.Token)
	}
	req.Header.Set("X-Forge-Host-Worker", a.version())
	if contentType != "" {
		req.Header.Set("Content-Type", contentType)
	}
	return req, nil
}

// send sends a request without following redirects: Python's client does not follow them either, and a
// redirect must not carry the host token elsewhere.
func (a *API) send(req *http.Request) (*http.Response, error) {
	client := *a.client()
	client.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	return client.Do(req)
}

// exchange sends a request and gives back any answer; the device sessions read its status themselves.
func (a *API) exchange(ctx context.Context, method, path string, body io.Reader, contentType string) (*http.Response, error) {
	req, err := a.request(ctx, method, path, body, contentType)
	if err != nil {
		return nil, err
	}
	return a.send(req)
}

// call sends a request and refuses any answer that is not a success, as httpx's raise_for_status does.
// The caller closes the body of the answer it gets.
func (a *API) call(ctx context.Context, method, path string, body io.Reader, contentType string) (*http.Response, error) {
	req, err := a.request(ctx, method, path, body, contentType)
	if err != nil {
		return nil, err
	}
	resp, err := a.send(req)
	if err != nil {
		return nil, err
	}
	if err := statusError(req, resp); err != nil {
		resp.Body.Close()
		return nil, err
	}
	return resp, nil
}

// callJSON sends v as JSON (nil: no body) and decodes a successful answer into out (nil: drained).
func (a *API) callJSON(ctx context.Context, method, path string, v, out any) error {
	ctx, cancel := context.WithTimeout(ctx, jsonWait)
	defer cancel()
	var body io.Reader
	contentType := ""
	if v != nil {
		data, err := json.Marshal(v)
		if err != nil {
			return err
		}
		body, contentType = bytes.NewReader(data), "application/json"
	}
	resp, err := a.call(ctx, method, path, body, contentType)
	if err != nil {
		return err
	}
	defer drain(resp)
	return readJSON(resp, out)
}

// readJSON decodes a JSON answer of bounded size into out (nil: nothing to decode).
func readJSON(resp *http.Response, out any) error {
	if out == nil {
		return nil
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, maxJSON+1))
	if err != nil {
		return err
	}
	if len(data) > maxJSON {
		return errors.New("the server's answer is too large")
	}
	if err := json.Unmarshal(data, out); err != nil {
		return fmt.Errorf("the server's answer is not valid: %w", err)
	}
	return nil
}

// statusError is a refusal (any status outside 2xx) with the server's reason; nil for a success.
func statusError(req *http.Request, resp *http.Response) error {
	if resp.StatusCode >= 200 && resp.StatusCode < 300 {
		return nil
	}
	reason := detail(resp)
	if reason != "" {
		reason = ": " + reason
	}
	return fmt.Errorf("Forge Web answered %s to %s %s%s", resp.Status, req.Method, req.URL.Path, reason)
}

// detail is the reason in a refusal: FastAPI's "detail" when it is a string, else the body, at most 500
// characters.
func detail(resp *http.Response) string {
	data, _ := io.ReadAll(io.LimitReader(resp.Body, maxDetail))
	var said struct {
		Detail any `json:"detail"`
	}
	if json.Unmarshal(data, &said) == nil {
		if text, ok := said.Detail.(string); ok {
			return cutRunes(text, 500)
		}
	}
	return cutRunes(strings.ToValidUTF8(string(data), "�"), 500)
}

// drain reads what is left of an answer (so the connection can be reused) and closes it.
func drain(resp *http.Response) {
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, maxDetail))
	resp.Body.Close()
}

// cutRunes keeps the first n characters of s, counted as pydantic counts them (code points).
func cutRunes(s string, n int) string {
	if utf8.RuneCountInString(s) <= n {
		return s
	}
	runes := []rune(s)
	return string(runes[:n])
}

// lastRunes keeps the last n characters of s.
func lastRunes(s string, n int) string {
	if utf8.RuneCountInString(s) <= n {
		return s
	}
	runes := []rune(s)
	return string(runes[len(runes)-n:])
}
