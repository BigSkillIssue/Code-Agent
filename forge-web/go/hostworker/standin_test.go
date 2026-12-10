package hostworker_test

// standIn is Forge Web's host API for the worker's tests: an httptest server that answers like
// packages/server (deploy_api.py, snapshots/api.py, stores/windows_downloads.py), checks the token and the
// version header, seals the secrets with crypto.Seal and records every request. It is the Go side of the
// MockTransport server in tests/test_hostworker.py and the LiveServer of test_host_join.py,
// test_snapshots.py and test_windows_downloads.py; the server's own behaviour is tested in Python.

import (
	"bytes"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"

	fwcrypto "github.com/BigSkillIssue/Code-Agent/forge-web/go/crypto"
	"github.com/BigSkillIssue/Code-Agent/forge-web/go/hostworker"
	"github.com/BigSkillIssue/Code-Agent/forge-web/go/wire/host"
)

// The token's three parts: the server splits at "_" at most twice, and the secret may hold "_" and "-".
const (
	testHostID  = "0123456789abcdef"
	testToken   = "fhw_" + testHostID + "_s3_cr-et"
	testVersion = "1.2.3-test"
	jobA        = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	jobB        = "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"
	jobC        = "cccccccccccccccccccccccccccccccc"
)

// recorded is one request as the stand-in saw it.
type recorded struct {
	Method string
	Path   string
	Header http.Header
	Body   []byte
}

// reported is one job result the worker sent.
type reported struct {
	ID     string
	Result host.JobResult
	Raw    []byte
}

// standIn is the server. Set its fields before the worker starts; the mutex guards them afterwards.
type standIn struct {
	t   *testing.T
	srv *httptest.Server

	mu        sync.Mutex
	requests  []recorded
	hostKey   [32]byte          // the worker's private key; secrets are sealed to its public half
	roles     []string          // the poll answer's roles; nil: the field is left out (a server from before roles)
	revision  int64             // the poll answer's mesh_revision
	pollWait  time.Duration     // how long a poll waits for a job before it answers {"job": null}
	pollFails []int             // the statuses of the next polls (0: answer normally), used up in order
	pollRaw   []string          // raw answers of the next polls, used up after pollFails
	sources   map[string][]byte // job id -> its packed source
	secrets   map[string][]byte // job id -> the plaintext sealed to the host's key
	results   map[string]int    // job id -> the status /result answers (0: 200)
	blobs     map[string][]byte // blob id -> what GET /blob/{id} sends (missing: 409, not handed to this host)
	wanted    map[string]bool   // blob id -> PUT /blob/{id} is asked for (missing: 409)
	received  map[string][]byte // blob id -> what the worker PUT
	uploads   map[string][]byte // "<job id>/archive" or "<job id>/artifact" -> the body
	uploadErr int               // the status uploads answer (0: 200)
	downloads host.DownloadsList
	files     map[string][]byte // "<app>/<name>" -> the file
	listErr   int               // the status GET /downloads answers (0: 200)
	join      *host.JoinAnswer  // the join's answer
	joinErr   int               // the status a refused join answers (0: none)
	joinText  string            // the refusal's detail; joinRaw replaces the JSON body
	joinRaw   string
	handlers  map[string]http.HandlerFunc // "METHOD /path" -> a handler that replaces the stand-in's

	jobs     chan json.RawMessage // what the next polls hand out
	reports  chan reported
	metrics  chan host.HostUsage
	pollSeen chan host.PollRequest
}

// newStandIn starts a stand-in for a worker with this private key; it stops with the test.
func newStandIn(t *testing.T, key [32]byte) *standIn {
	t.Helper()
	s := &standIn{
		t:        t,
		hostKey:  key,
		roles:    []string{"apps"},
		pollWait: 20 * time.Millisecond,
		sources:  map[string][]byte{},
		secrets:  map[string][]byte{},
		results:  map[string]int{},
		blobs:    map[string][]byte{},
		wanted:   map[string]bool{},
		received: map[string][]byte{},
		uploads:  map[string][]byte{},
		files:    map[string][]byte{},
		handlers: map[string]http.HandlerFunc{},
		jobs:     make(chan json.RawMessage, 16),
		reports:  make(chan reported, 64),
		metrics:  make(chan host.HostUsage, 256),
		pollSeen: make(chan host.PollRequest, 1024),
	}
	s.srv = httptest.NewServer(http.HandlerFunc(s.serve))
	t.Cleanup(s.srv.Close)
	return s
}

// api is how the worker reaches the stand-in: its URL, the token and the version.
func (s *standIn) api() *hostworker.API {
	return &hostworker.API{Server: s.srv.URL, Token: testToken, Version: testVersion, HTTP: s.srv.Client()}
}

// offer queues a job for the next poll.
func (s *standIn) offer(job string) { s.jobs <- json.RawMessage(job) }

// handle replaces the stand-in's answer to "METHOD /path".
func (s *standIn) handle(route string, h http.HandlerFunc) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.handlers[route] = h
}

// set changes the stand-in's state under its lock.
func (s *standIn) set(change func(s *standIn)) {
	s.mu.Lock()
	defer s.mu.Unlock()
	change(s)
}

// seen are the recorded requests to one path (any method when method is "").
func (s *standIn) seen(method, path string) []recorded {
	s.mu.Lock()
	defer s.mu.Unlock()
	var found []recorded
	for _, r := range s.requests {
		if (method == "" || r.Method == method) && r.Path == path {
			found = append(found, r)
		}
	}
	return found
}

// all are every recorded request.
func (s *standIn) all() []recorded {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]recorded(nil), s.requests...)
}

// nextReport waits for the next job result.
func (s *standIn) nextReport(t *testing.T) reported {
	t.Helper()
	select {
	case r := <-s.reports:
		return r
	case <-time.After(10 * time.Second):
		t.Fatal("the worker reported no job result within 10 s")
		return reported{}
	}
}

// nextPoll waits for the next poll request.
func (s *standIn) nextPoll(t *testing.T) host.PollRequest {
	t.Helper()
	select {
	case p := <-s.pollSeen:
		return p
	case <-time.After(10 * time.Second):
		t.Fatal("the worker did not poll within 10 s")
		return host.PollRequest{}
	}
}

// nextMetrics waits for the next usage report.
func (s *standIn) nextMetrics(t *testing.T) host.HostUsage {
	t.Helper()
	select {
	case m := <-s.metrics:
		return m
	case <-time.After(10 * time.Second):
		t.Fatal("the worker reported no usage within 10 s")
		return host.HostUsage{}
	}
}

var (
	jobPath       = regexp.MustCompile(`^/api/host/jobs/([0-9a-f]{32})/(source|secrets|result|archive|artifact)$`)
	blobPath      = regexp.MustCompile(`^/api/host/blob/([0-9a-f]{32})$`)
	downloadPath  = regexp.MustCompile(`^/api/host/downloads/([^/]+)/([^/]+)$`)
	hostIDPattern = regexp.MustCompile(`^[0-9a-f]{16}$`)
)

func (s *standIn) serve(w http.ResponseWriter, r *http.Request) {
	body, err := io.ReadAll(r.Body)
	if err != nil {
		return // the worker gave up on the request
	}
	r.Body = io.NopCloser(bytes.NewReader(body))
	s.mu.Lock()
	s.requests = append(s.requests, recorded{r.Method, r.URL.Path, r.Header.Clone(), body})
	custom := s.handlers[r.Method+" "+r.URL.Path]
	s.mu.Unlock()
	if r.Header.Get("X-Forge-Host-Worker") == "" {
		s.t.Errorf("%s %s without X-Forge-Host-Worker", r.Method, r.URL.Path)
	}
	if r.URL.Path == "/api/host/join" && r.Method == http.MethodPost {
		s.joined(w, body)
		return
	}
	if !authorized(r.Header.Get("Authorization")) {
		detail(w, http.StatusUnauthorized, "not a valid host token")
		return
	}
	if custom != nil {
		custom(w, r)
		return
	}
	s.route(w, r, body)
}

// authorized is the server's token check: "Bearer fhw_<16 hex>_<secret>", the keyword in any case.
func authorized(header string) bool {
	scheme, token, ok := strings.Cut(header, " ")
	if !ok || !strings.EqualFold(scheme, "bearer") {
		return false
	}
	parts := strings.SplitN(token, "_", 3)
	return len(parts) == 3 && parts[0] == host.TokenPrefix && hostIDPattern.MatchString(parts[1]) && token == testToken
}

func (s *standIn) route(w http.ResponseWriter, r *http.Request, body []byte) {
	path := r.URL.Path
	switch {
	case r.Method == http.MethodPost && path == "/api/host/poll":
		s.polled(w, r, body)
	case r.Method == http.MethodPost && path == "/api/host/metrics":
		s.metered(w, body)
	case r.Method == http.MethodGet && path == "/api/host/downloads":
		s.listed(w)
	case jobPath.MatchString(path):
		m := jobPath.FindStringSubmatch(path)
		s.job(w, r, m[1], m[2], body)
	case blobPath.MatchString(path):
		s.blob(w, r, blobPath.FindStringSubmatch(path)[1], body)
	case r.Method == http.MethodGet && downloadPath.MatchString(path):
		m := downloadPath.FindStringSubmatch(path)
		s.mu.Lock()
		file, ok := s.files[m[1]+"/"+m[2]]
		s.mu.Unlock()
		if !ok {
			detail(w, http.StatusNotFound, "this host's apps offer no such file")
			return
		}
		_, _ = w.Write(file)
	default:
		detail(w, http.StatusNotFound, "Not Found")
	}
}

// polled answers a long poll: a queued job, or {"job": null} once pollWait is over.
func (s *standIn) polled(w http.ResponseWriter, r *http.Request, body []byte) {
	var req host.PollRequest
	if err := json.Unmarshal(body, &req); err != nil || req.Validate() != nil {
		detail(w, http.StatusUnprocessableEntity, "not a valid poll")
		return
	}
	select {
	case s.pollSeen <- req:
	default:
	}
	s.mu.Lock()
	status, raw := 0, ""
	if len(s.pollFails) > 0 {
		status, s.pollFails = s.pollFails[0], s.pollFails[1:]
	} else if len(s.pollRaw) > 0 {
		raw, s.pollRaw = s.pollRaw[0], s.pollRaw[1:]
	}
	wait, roles, revision := s.pollWait, s.roles, s.revision
	s.mu.Unlock()
	switch {
	case status != 0:
		detail(w, status, "the stand-in refuses this poll")
		return
	case raw != "":
		_, _ = io.WriteString(w, raw)
		return
	}
	answer := map[string]any{"job": nil, "mesh_revision": revision}
	if roles != nil {
		answer["roles"] = roles
	}
	select {
	case job := <-s.jobs:
		answer["job"] = job
	case <-time.After(wait):
	case <-r.Context().Done():
		return
	}
	writeJSON(w, http.StatusOK, answer)
}

func (s *standIn) metered(w http.ResponseWriter, body []byte) {
	var usage host.HostUsage
	if err := json.Unmarshal(body, &usage); err != nil || usage.Validate() != nil {
		detail(w, http.StatusUnprocessableEntity, "not a valid usage report")
		return
	}
	select {
	case s.metrics <- usage:
	default:
	}
	writeJSON(w, http.StatusOK, map[string]any{"kept": len(usage.Apps)})
}

func (s *standIn) listed(w http.ResponseWriter) {
	s.mu.Lock()
	status, list := s.listErr, s.downloads
	s.mu.Unlock()
	if status != 0 {
		detail(w, status, "the server is not well")
		return
	}
	writeJSON(w, http.StatusOK, list)
}

// job answers /jobs/{id}/source, secrets, result, archive and artifact.
func (s *standIn) job(w http.ResponseWriter, r *http.Request, id, what string, body []byte) {
	s.mu.Lock()
	source, hasSource := s.sources[id]
	plain, hasSecrets := s.secrets[id]
	resultStatus, uploadStatus, key := s.results[id], s.uploadErr, s.hostKey
	s.mu.Unlock()
	switch {
	case r.Method == http.MethodGet && what == "source" && hasSource:
		w.Header().Set("Content-Type", "application/gzip")
		_, _ = w.Write(source)
	case r.Method == http.MethodGet && what == "secrets" && hasSecrets:
		writeJSON(w, http.StatusOK, sealTo(s.t, key, plain))
	case r.Method == http.MethodPost && what == "result":
		s.result(w, id, body, resultStatus)
	case r.Method == http.MethodPost && (what == "archive" || what == "artifact"):
		if uploadStatus != 0 {
			detail(w, uploadStatus, "the backup is too large")
			return
		}
		s.mu.Lock()
		s.uploads[id+"/"+what] = body
		s.mu.Unlock()
		writeJSON(w, http.StatusOK, map[string]any{"size": len(body)})
	default:
		detail(w, http.StatusConflict, "this is not one of this host's jobs")
	}
}

// result takes a job's result as the server does: at most 1 MiB, a valid JobResult, 409 for a job gone.
func (s *standIn) result(w http.ResponseWriter, id string, body []byte, status int) {
	if len(body) > 1<<20 {
		detail(w, http.StatusRequestEntityTooLarge, "the result is too large")
		return
	}
	var res host.JobResult
	if err := json.Unmarshal(body, &res); err != nil || res.Validate() != nil {
		detail(w, http.StatusUnprocessableEntity, "not a valid result")
		return
	}
	s.reports <- reported{ID: id, Result: res, Raw: body}
	if status != 0 {
		detail(w, status, "the job is no longer waiting")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

// blob answers GET and PUT /blob/{id}: 409 for a blob not handed to this node or not asked for.
func (s *standIn) blob(w http.ResponseWriter, r *http.Request, id string, body []byte) {
	s.mu.Lock()
	defer s.mu.Unlock()
	switch r.Method {
	case http.MethodGet:
		data, ok := s.blobs[id]
		if !ok {
			detail(w, http.StatusConflict, "this blob is not handed to this node")
			return
		}
		w.Header().Set("Content-Type", "application/octet-stream")
		_, _ = w.Write(data)
	case http.MethodPut:
		if !s.wanted[id] {
			detail(w, http.StatusConflict, "this blob is not asked for")
			return
		}
		s.received[id] = body
		writeJSON(w, http.StatusOK, map[string]any{"ok": true})
	default:
		detail(w, http.StatusMethodNotAllowed, "Method Not Allowed")
	}
}

// joined answers POST /api/host/join: a valid request (unknown fields refused), then the answer or the refusal.
func (s *standIn) joined(w http.ResponseWriter, body []byte) {
	var req host.JoinRequest
	if err := json.Unmarshal(body, &req); err != nil || req.Validate() != nil {
		detail(w, http.StatusUnprocessableEntity, "not a valid join request")
		return
	}
	s.mu.Lock()
	status, text, raw, answer := s.joinErr, s.joinText, s.joinRaw, s.join
	s.mu.Unlock()
	switch {
	case status != 0 && raw != "":
		w.WriteHeader(status)
		_, _ = io.WriteString(w, raw)
	case status != 0:
		detail(w, status, text)
	case answer == nil:
		detail(w, http.StatusForbidden, "hosting is turned off on this server")
	default:
		writeJSON(w, http.StatusOK, answer)
	}
}

// sealTo seals plaintext to the public half of key, as the server seals a release's secrets.
func sealTo(t *testing.T, key [32]byte, plain []byte) fwcrypto.Box {
	t.Helper()
	pub, err := fwcrypto.PublicKey(key)
	if err != nil {
		t.Errorf("public key: %v", err)
		return fwcrypto.Box{}
	}
	box, err := fwcrypto.Seal(base64.StdEncoding.EncodeToString(pub[:]), plain, rand.Reader)
	if err != nil {
		t.Errorf("seal: %v", err)
	}
	return box
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

// detail is FastAPI's error body.
func detail(w http.ResponseWriter, status int, text string) {
	writeJSON(w, status, map[string]string{"detail": text})
}
