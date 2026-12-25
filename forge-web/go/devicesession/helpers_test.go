package devicesession_test

// web is Forge Web's side of a device session, in memory (no network, so the virtual clock of synctest can
// run): scripted answers per route, then the quiet default (a long poll of 25 s without news).

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/BigSkillIssue/Code-Agent/forge-web/go/devicesession"
	"github.com/BigSkillIssue/Code-Agent/forge-web/go/wire/devicewire"
)

const (
	prefix    = "/api/host/devices"
	sessionID = "dddddddddddddddddddddddddddddddd"
	secondID  = "cccccccccccccccccccccccccccccccc"
	commit    = "the packed commit"
)

var offer = devicewire.DeviceOffer{ID: sessionID, Platform: devicewire.PlatformAndroid,
	Project: strings.Repeat("e", 32), App: "lehm", StartTimeoutS: 900, MaxS: 1800}

// call is one request as the server saw it.
type call struct {
	what        string // "POST <last part of the path>"
	path        string
	body        string
	contentType string
	at          time.Time
	limit       time.Duration // until the request's deadline; 0: none
}

// step is one scripted answer.
type step func(ctx context.Context) (*http.Response, error)

type web struct {
	t      *testing.T
	mu     sync.Mutex
	calls  []call
	script map[string][]step // by the path's last part: source, poll, next, answer, ended
	open   int               // bodies handed out and not closed yet
}

func newWeb(t *testing.T) *web { return &web{t: t, script: map[string][]step{}} }

// say is an answer with this status and body.
func say(status int, body string) step {
	return func(ctx context.Context) (*http.Response, error) {
		return send(status, strings.NewReader(body), int64(len(body)))(ctx)
	}
}

// send is an answer whose body is read from r; size -1: not announced.
func send(status int, r io.Reader, size int64) step {
	return func(context.Context) (*http.Response, error) {
		return &http.Response{StatusCode: status, Status: fmt.Sprint(status), Header: http.Header{},
			Body: io.NopCloser(r), ContentLength: size}, nil
	}
}

// lost is a request the network lost.
func lost(context.Context) (*http.Response, error) {
	return nil, errors.New("connection reset by peer")
}

// hang answers nothing until the request's context ends.
func hang(ctx context.Context) (*http.Response, error) {
	<-ctx.Done()
	return nil, ctx.Err()
}

// quiet is a long poll without news.
func quiet(body string) step {
	return func(ctx context.Context) (*http.Response, error) {
		select {
		case <-time.After(25 * time.Second):
			return say(200, body)(ctx)
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
}

// act is the next action, as JSON.
func act(seq int, kind string) step {
	return say(200, fmt.Sprintf(`{"action": {"seq": %d, "kind": %q}, "ended": false}`, seq, kind))
}

// Send is the client's Send.
func (w *web) Send(ctx context.Context, method, where string, body io.Reader, contentType string) (*http.Response, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	seen := call{what: method + " " + path.Base(where), path: where, contentType: contentType, at: time.Now()}
	if body != nil {
		data, _ := io.ReadAll(body)
		seen.body = string(data)
	}
	if deadline, ok := ctx.Deadline(); ok {
		seen.limit = time.Until(deadline)
	}
	route := path.Base(where)
	answer := map[string]step{"source": say(200, commit), "poll": quiet(`{"session": null}`),
		"next": quiet(`{"action": null, "ended": false}`), "answer": say(200, `{"ended": false}`),
		"ended": say(200, `{"ok": true}`)}[route]
	w.mu.Lock()
	w.calls = append(w.calls, seen)
	if steps := w.script[route]; len(steps) > 0 {
		answer, w.script[route] = steps[0], steps[1:]
	}
	w.mu.Unlock()
	if answer == nil {
		return nil, fmt.Errorf("no such route: %s", where)
	}
	reply, err := answer(ctx)
	if reply != nil {
		w.mu.Lock()
		w.open++
		w.mu.Unlock()
		reply.Body = &tracked{ctx: ctx, Reader: reply.Body, web: w}
	}
	return reply, err
}

// tracked is a body that, as net/http's, cannot be read once its request's context ended.
type tracked struct {
	io.Reader
	ctx  context.Context
	web  *web
	once sync.Once
}

func (b *tracked) Read(p []byte) (int, error) {
	if err := b.ctx.Err(); err != nil {
		return 0, err
	}
	return b.Reader.Read(p)
}

func (b *tracked) Close() error {
	b.once.Do(func() {
		b.web.mu.Lock()
		b.web.open--
		b.web.mu.Unlock()
	})
	return nil
}

// whats are the requests in order, without their paths' ids.
func (w *web) whats() []string {
	w.mu.Lock()
	defer w.mu.Unlock()
	var found []string
	for _, c := range w.calls {
		found = append(found, c.what)
	}
	return found
}

// sent are the requests to one route.
func (w *web) sent(what string) []call {
	w.mu.Lock()
	defer w.mu.Unlock()
	return slices.DeleteFunc(slices.Clone(w.calls), func(c call) bool { return c.what != what })
}

// answersTo are the DeviceAnswers sent to a route; each must be valid.
func (w *web) answersTo(what string) []devicewire.DeviceAnswer {
	w.t.Helper()
	var found []devicewire.DeviceAnswer
	for _, c := range w.sent(what) {
		var a devicewire.DeviceAnswer
		if err := json.Unmarshal([]byte(c.body), &a); err != nil {
			w.t.Fatalf("%s sent %.200q: %v", what, c.body, err)
		}
		if err := a.Validate(); err != nil {
			w.t.Errorf("%s sent %.200q: %v", what, c.body, err)
		}
		found = append(found, a)
	}
	return found
}

// ended is the one report that the device stopped.
func (w *web) ended() devicewire.DeviceAnswer {
	w.t.Helper()
	found := w.answersTo("POST ended")
	if len(found) != 1 || found[0].OK || found[0].Seq != 0 {
		w.t.Fatalf("ended = %+v, want one report", found)
	}
	return found[0]
}

// device is a device that starts at once and answers every action.
type device struct {
	start   func(ctx context.Context) error // nil: starts
	act     func(ctx context.Context, a devicewire.DeviceAction) error
	close   error
	events  []string // start, act <kind>, close
	source  string
	content string
	limit   time.Duration // how long Start may take
}

func (d *device) Start(ctx context.Context, source string) (devicewire.DeviceAnswer, error) {
	d.events = append(d.events, "start")
	data, _ := os.ReadFile(source)
	d.source, d.content = source, string(data)
	if deadline, ok := ctx.Deadline(); ok {
		d.limit = time.Until(deadline)
	}
	if d.start != nil {
		if err := d.start(ctx); err != nil {
			return devicewire.DeviceAnswer{}, err
		}
	}
	return devicewire.DeviceAnswer{OK: true, Text: "started", ImageB64: "AAAA", MediaType: devicewire.PNG}, nil
}

func (d *device) Act(ctx context.Context, a devicewire.DeviceAction) (devicewire.DeviceAnswer, error) {
	d.events = append(d.events, "act "+string(a.Kind))
	if d.act != nil {
		if err := d.act(ctx, a); err != nil {
			return devicewire.DeviceAnswer{}, err
		}
	}
	return devicewire.DeviceAnswer{Seq: a.Seq, OK: true, Text: "did " + string(a.Kind), MediaType: devicewire.PNG}, nil
}

func (d *device) Close() error {
	d.events = append(d.events, "close")
	return d.close
}

// client is a client of w that makes d; the log is readable.
func client(t *testing.T, w *web, d devicesession.Device) (*devicesession.Client, *bytes.Buffer) {
	t.Helper()
	log := &bytes.Buffer{}
	return &devicesession.Client{Prefix: prefix, Work: filepath.Join(t.TempDir(), "work"), Send: w.Send,
		Make: func(devicewire.DeviceOffer) devicesession.Device { return d },
		Log:  slog.New(slog.NewTextHandler(log, nil))}, log
}

// run is one session of offer; afterwards the device is closed, last and once, and nothing is left.
func run(t *testing.T, w *web, d *device) (log string) {
	t.Helper()
	c, out := client(t, w, d)
	c.Run(context.Background(), offer)
	assertClean(t, c, w, d)
	return out.String()
}

func assertClean(t *testing.T, c *devicesession.Client, w *web, d *device) {
	t.Helper()
	if n := len(d.events); n == 0 || slices.Index(d.events, "close") != n-1 {
		t.Errorf("the device saw %v, want one close, last", d.events)
	}
	if left, _ := filepath.Glob(filepath.Join(c.Work, "devices", "*")); len(left) != 0 {
		t.Errorf("left on the disk: %v", left)
	}
	if w.open != 0 {
		t.Errorf("%d answers were not closed", w.open)
	}
}
