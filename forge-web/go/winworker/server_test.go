package winworker_test

// A stand-in Forge Web for the client tests: the routes /api/win/* and /api/win/devices/* with scripted
// answers, noting every request. The real server's side (which jobs a worker sees, check_release, the device
// API's long polls) is the server's own test; here only the format of the calls counts.

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/BigSkillIssue/Code-Agent/forge-web/go/winworker"
	"github.com/BigSkillIssue/Code-Agent/forge-web/go/wire/devicewire"
	"github.com/BigSkillIssue/Code-Agent/forge-web/go/wire/win"
)

const workerToken = "fww_abc_def"

type reply struct {
	status int
	body   string
}

type polled struct {
	at          time.Time
	body        win.PollRequest
	contentType string
}

type fakeServer struct {
	t   *testing.T
	srv *httptest.Server
	mu  sync.Mutex

	pollReplies  []reply // the first polls' answers, then offers, then no job
	offers       []win.JobOffer
	hold         bool // a poll without a job waits until the worker gives up
	polls        []polled
	sources      map[string][]byte
	sourceStatus int
	fetched      []string
	uploads      map[string][]byte
	uploadTypes  map[string]string
	results      map[string]win.JobResult
	resultStatus int
	resultSeen   chan string
	headers      []http.Header
	paths        []string

	sessions     []devicewire.DeviceOffer
	devicePolls  []reply // the first device polls' answers, then sessions
	devicePolled int
	deviceSource []byte
	deviceStatus int
	nexts        []reply // answers to /next, then no action
	nextCount    int
	answers      []devicewire.DeviceAnswer
	answerReply  map[int]string // by seq; else {"ended": false}
	ended        []devicewire.DeviceAnswer
}

func newServer(t *testing.T) *fakeServer {
	s := &fakeServer{t: t, sources: map[string][]byte{}, uploads: map[string][]byte{}, uploadTypes: map[string]string{},
		results: map[string]win.JobResult{}, resultSeen: make(chan string, 16), answerReply: map[int]string{}}
	mux := http.NewServeMux()
	mux.HandleFunc("POST /api/win/poll", s.poll)
	mux.HandleFunc("GET /api/win/jobs/{id}/source", s.source)
	mux.HandleFunc("POST /api/win/jobs/{id}/package", s.pkg)
	mux.HandleFunc("POST /api/win/jobs/{id}/result", s.result)
	mux.HandleFunc("POST /api/win/devices/poll", s.devicePoll)
	mux.HandleFunc("GET /api/win/devices/{sid}/source", s.deviceSourceRoute)
	mux.HandleFunc("POST /api/win/devices/{sid}/next", s.next)
	mux.HandleFunc("POST /api/win/devices/{sid}/answer", s.answer)
	mux.HandleFunc("POST /api/win/devices/{sid}/ended", s.end)
	s.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		s.mu.Lock()
		s.headers = append(s.headers, r.Header.Clone())
		s.paths = append(s.paths, r.Method+" "+r.URL.Path)
		s.mu.Unlock()
		mux.ServeHTTP(w, r)
	}))
	t.Cleanup(s.srv.Close)
	return s
}

func (s *fakeServer) snapshot(read func()) {
	s.mu.Lock()
	defer s.mu.Unlock()
	read()
}

func writeJSON(w http.ResponseWriter, status int, body string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	io.WriteString(w, body)
}

func (s *fakeServer) idle(r *http.Request) {
	wait := 50 * time.Millisecond
	if s.hold {
		wait = 10 * time.Second
	}
	select {
	case <-time.After(wait):
	case <-r.Context().Done():
	}
}

func (s *fakeServer) poll(w http.ResponseWriter, r *http.Request) {
	var body win.PollRequest
	raw, _ := io.ReadAll(r.Body)
	if err := json.Unmarshal(raw, &body); err != nil {
		s.t.Errorf("poll body %q: %v", raw, err)
	} else if err := body.Validate(); err != nil {
		s.t.Errorf("poll body %q: %v", raw, err)
	}
	s.mu.Lock()
	s.polls = append(s.polls, polled{time.Now(), body, r.Header.Get("Content-Type")})
	n := len(s.polls) - 1
	if n < len(s.pollReplies) {
		s.mu.Unlock()
		writeJSON(w, s.pollReplies[n].status, s.pollReplies[n].body)
		return
	}
	if len(s.offers) > 0 {
		offer := s.offers[0]
		s.offers = s.offers[1:]
		s.mu.Unlock()
		data, _ := json.Marshal(win.PollAnswer{Job: &offer})
		writeJSON(w, 200, string(data))
		return
	}
	s.mu.Unlock()
	s.idle(r)
	writeJSON(w, 200, `{"job": null}`)
}

func (s *fakeServer) source(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	id := r.PathValue("id")
	s.fetched = append(s.fetched, id)
	data, status := s.sources[id], s.sourceStatus
	s.mu.Unlock()
	if status != 0 {
		writeJSON(w, status, `{"detail": "gone"}`)
		return
	}
	w.Write(data)
}

func (s *fakeServer) pkg(w http.ResponseWriter, r *http.Request) {
	data, _ := io.ReadAll(r.Body)
	s.mu.Lock()
	s.uploads[r.PathValue("id")] = data
	s.uploadTypes[r.PathValue("id")] = r.Header.Get("Content-Type")
	s.mu.Unlock()
	writeJSON(w, 200, `{"size": 1}`)
}

func (s *fakeServer) result(w http.ResponseWriter, r *http.Request) {
	var result win.JobResult
	raw, _ := io.ReadAll(r.Body)
	if err := json.Unmarshal(raw, &result); err != nil {
		s.t.Errorf("result %q: %v", raw, err)
	} else if err := result.Validate(); err != nil {
		s.t.Errorf("result %q: %v", raw, err)
	}
	if ct := r.Header.Get("Content-Type"); ct != "application/json" {
		s.t.Errorf("result Content-Type = %q", ct)
	}
	s.mu.Lock()
	s.results[r.PathValue("id")] = result
	status := s.resultStatus
	s.mu.Unlock()
	if status != 0 {
		writeJSON(w, status, `{"detail": "no longer waiting"}`)
	} else {
		writeJSON(w, 200, `{"ok": true}`)
	}
	s.resultSeen <- r.PathValue("id")
}

func (s *fakeServer) devicePoll(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	s.devicePolled++
	n := s.devicePolled - 1
	if n < len(s.devicePolls) {
		s.mu.Unlock()
		writeJSON(w, s.devicePolls[n].status, s.devicePolls[n].body)
		return
	}
	if len(s.sessions) > 0 {
		offer := s.sessions[0]
		s.sessions = s.sessions[1:]
		s.mu.Unlock()
		data, _ := json.Marshal(devicewire.DevicePoll{Session: &offer})
		writeJSON(w, 200, string(data))
		return
	}
	s.mu.Unlock()
	s.idle(r)
	writeJSON(w, 200, `{"session": null}`)
}

func (s *fakeServer) deviceSourceRoute(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	data, status := s.deviceSource, s.deviceStatus
	s.mu.Unlock()
	if status != 0 {
		writeJSON(w, status, `{"detail": "no"}`)
		return
	}
	w.Write(data)
}

func (s *fakeServer) next(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	n := s.nextCount
	s.nextCount++
	s.mu.Unlock()
	if n < len(s.nexts) {
		writeJSON(w, s.nexts[n].status, s.nexts[n].body)
		return
	}
	time.Sleep(20 * time.Millisecond)
	writeJSON(w, 200, `{"action": null, "ended": false}`)
}

func (s *fakeServer) decodeAnswer(r *http.Request) devicewire.DeviceAnswer {
	var answer devicewire.DeviceAnswer
	raw, _ := io.ReadAll(r.Body)
	if err := json.Unmarshal(raw, &answer); err != nil {
		s.t.Errorf("answer %q: %v", raw, err)
	} else if err := answer.Validate(); err != nil {
		s.t.Errorf("answer %q: %v", raw, err)
	}
	return answer
}

func (s *fakeServer) answer(w http.ResponseWriter, r *http.Request) {
	answer := s.decodeAnswer(r)
	s.mu.Lock()
	s.answers = append(s.answers, answer)
	body, ok := s.answerReply[answer.Seq]
	s.mu.Unlock()
	if !ok {
		body = `{"ended": false}`
	}
	if body == "409" {
		writeJSON(w, 409, `{"detail": "gone"}`)
		return
	}
	writeJSON(w, 200, body)
}

func (s *fakeServer) end(w http.ResponseWriter, r *http.Request) {
	answer := s.decodeAnswer(r)
	s.mu.Lock()
	s.ended = append(s.ended, answer)
	s.mu.Unlock()
	writeJSON(w, 200, `{"ok": true}`)
}

// quiet is a logger for tests.
var quiet = slog.New(slog.NewTextHandler(io.Discard, nil))

func (s *fakeServer) options(o winworker.Options) winworker.Options {
	o.Version = "1.2.3"
	o.Logger = quiet
	o.HTTP = s.srv.Client()
	return o
}

// fakeRunner gives jobs folders under work and plays dotnet and vpk; with block set, Run waits for it.
type fakeRunner struct {
	*toolbox
	work     string
	block    chan struct{}
	running  chan struct{}
	mu       sync.Mutex
	prepared []string
	removed  []string
}

func newFakeRunner(t *testing.T, k knobs) *fakeRunner {
	return &fakeRunner{toolbox: &toolbox{k: k}, work: t.TempDir(), running: make(chan struct{}, 16)}
}

func (f *fakeRunner) Prepare(_ context.Context, id string) (string, error) {
	folder := filepath.Join(f.work, "jobs", id)
	os.RemoveAll(folder)
	f.mu.Lock()
	f.prepared = append(f.prepared, folder)
	f.mu.Unlock()
	return folder, os.MkdirAll(folder, 0o755)
}

func (f *fakeRunner) Run(ctx context.Context, argv []string, cwd string) (int, string, error) {
	if f.block != nil {
		f.running <- struct{}{}
		select {
		case <-f.block:
		case <-ctx.Done():
			return 0, "", ctx.Err()
		}
	}
	return f.toolbox.run(ctx, argv, cwd)
}

func (f *fakeRunner) Remove(folder string) error {
	f.mu.Lock()
	f.removed = append(f.removed, folder)
	f.mu.Unlock()
	return os.RemoveAll(folder)
}

// serving runs the client until the returned stop is called.
func serving(t *testing.T, c *winworker.Client) (stop func()) {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- c.Serve(ctx) }()
	return func() {
		t.Helper()
		cancel()
		select {
		case err := <-done:
			if err != nil {
				t.Errorf("Serve = %v, want nil once stopped", err)
			}
		case <-time.After(10 * time.Second):
			t.Fatalf("Serve did not stop")
		}
	}
}

func (s *fakeServer) waitResult(t *testing.T) string {
	t.Helper()
	select {
	case id := <-s.resultSeen:
		return id
	case <-time.After(30 * time.Second):
		t.Fatalf("no result reached the server")
	}
	return ""
}

// fakeDevice stands in for a WindowsDevice.
type fakeDevice struct {
	startErr   error
	startBlock bool
	actErr     error
	source     string
	content    string
	acts       []devicewire.DeviceAction
	started    bool
	closed     bool
}

func (d *fakeDevice) Start(ctx context.Context, source string) (devicewire.DeviceAnswer, error) {
	d.started, d.source = true, source
	data, _ := os.ReadFile(source)
	d.content = string(data)
	if d.startBlock {
		<-ctx.Done()
		return devicewire.DeviceAnswer{}, ctx.Err()
	}
	if d.startErr != nil {
		return devicewire.DeviceAnswer{}, d.startErr
	}
	return devicewire.DeviceAnswer{Seq: 0, OK: true, Text: "Lehm.exe runs", MediaType: devicewire.PNG}, nil
}

func (d *fakeDevice) Act(_ context.Context, a devicewire.DeviceAction) (devicewire.DeviceAnswer, error) {
	d.acts = append(d.acts, a)
	if d.actErr != nil {
		return devicewire.DeviceAnswer{}, d.actErr
	}
	return devicewire.DeviceAnswer{Seq: a.Seq, OK: true, Text: "did " + string(a.Kind), MediaType: devicewire.PNG}, nil
}

func (d *fakeDevice) Close() error {
	d.closed = true
	return nil
}
