package devicesession_test

// One session: device_client.py's run, relay, download, send and report_end, as both workers do them. The
// Windows worker's own tests of the same (winworker/client_test.go) stay and must pass on this package.

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/BigSkillIssue/Code-Agent/forge-web/go/devicesession"
	"github.com/BigSkillIssue/Code-Agent/forge-web/go/wire/devicewire"
)

func TestASessionFromStartToStop(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		w, d := newWeb(t), &device{}
		w.script["next"] = []step{act(1, "tap"), say(200, `{"action": null, "ended": false}`), act(2, "stop")}
		c, _ := client(t, w, d)
		c.Run(context.Background(), offer)
		assertClean(t, c, w, d)
		if want := filepath.Join(c.Work, "devices", sessionID+".tar.gz"); d.source != want || d.content != commit {
			t.Errorf("started from %q with %q, want %q", d.source, d.content, want)
		}
		if !slices.Equal(d.events, []string{"start", "act tap", "close"}) {
			t.Errorf("the device saw %v", d.events)
		}
		want := []string{"GET source", "POST answer", "POST next", "POST answer", "POST next", "POST next"}
		if got := w.whats(); !slices.Equal(got, want) {
			t.Errorf("requests = %v, want %v", got, want)
		}
		for _, r := range w.calls {
			if !strings.HasPrefix(r.path, prefix+"/"+sessionID+"/") {
				t.Errorf("%s went to %s", r.what, r.path)
			}
			if hasBody := r.what == "POST answer"; hasBody != (r.body != "") || hasBody && r.contentType != "application/json" {
				t.Errorf("%s sent %q as %q", r.what, r.body, r.contentType)
			}
		}
		answers := w.answersTo("POST answer")
		if answers[0].Seq != 0 || answers[0].Text != "started" || answers[0].ImageB64 != "AAAA" ||
			answers[1].Seq != 1 || answers[1].Text != "did tap" {
			t.Errorf("answers = %+v", answers)
		}
	})
}

func TestASessionEndsQuietly(t *testing.T) {
	cases := map[string]map[string][]step{
		"the server forgot it": {"next": {say(409, `{}`)}},
		"the server ended it":  {"next": {say(200, `{"action": null, "ended": true}`)}},
		"ended wins over an action": {"next": {
			say(200, `{"action": {"seq": 1, "kind": "tap"}, "ended": true}`)}},
		"the answer ended it":  {"next": {act(1, "tap")}, "answer": {say(200, `{}`), say(200, `{"ended": true}`)}},
		"the answer met a 409": {"next": {act(1, "tap")}, "answer": {say(200, `[]`), say(409, `{}`)}},
	}
	for name, script := range cases {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				w := newWeb(t)
				w.script = script
				run(t, w, &device{})
				if len(w.sent("POST ended")) != 0 || len(w.sent("POST next")) != 1 {
					t.Errorf("requests = %v", w.whats())
				}
			})
		})
	}
}

func TestASessionThatGoesWrongSaysWhy(t *testing.T) {
	fails := func(err error) *device {
		return &device{start: func(context.Context) error { return err }}
	}
	cases := []struct {
		name        string
		script      map[string][]step
		device      *device
		error, hint string // error ends with "...": only its start
	}{
		{"a problem", nil, fails(&devicesession.Problem{Message: "no /dev/kvm", Hint: "turn on KVM"}), "no /dev/kvm", "turn on KVM"},
		{"a wrapped problem", nil, fails(fmt.Errorf("start: %w", &devicesession.Problem{Message: "no app"})), "no app", ""},
		{"a long problem", nil, fails(&devicesession.Problem{Message: strings.Repeat("ä", 3000), Hint: strings.Repeat("ö", 3000)}),
			strings.Repeat("ä", 2000), strings.Repeat("ö", 2000)},
		{"a bug", nil, fails(errors.New("nil map")), "the device stopped: nil map", ""},
		{"a source not handed over", map[string][]step{"source": {say(404, `{}`)}}, &device{},
			"the server did not hand over the source (404)", ""},
		{"a redirected source", map[string][]step{"source": {say(302, ``)}}, &device{},
			"the server did not hand over the source (302)", ""},
		{"a refused next", map[string][]step{"next": {say(500, `{}`)}}, &device{}, "the device stopped: ...", ""},
		{"a next that is no JSON", map[string][]step{"next": {say(200, `<html>`)}}, &device{}, "the device stopped: ...", ""},
		{"an unknown action", map[string][]step{"next": {act(1, "reboot")}}, &device{}, "the device stopped: ...", ""},
		{"an action out of range", map[string][]step{"next": {act(0, "tap")}}, &device{}, "the device stopped: ...", ""},
		{"a refused answer", map[string][]step{"answer": {say(422, `{}`)}}, &device{}, "the device stopped: ...", ""},
		{"an answer that is no JSON", map[string][]step{"answer": {say(200, `ok`)}}, &device{}, "the device stopped: ...", ""},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				w := newWeb(t)
				if c.script != nil {
					w.script = c.script
				}
				run(t, w, c.device)
				end := w.ended()
				start, open := strings.CutSuffix(c.error, "...")
				if open && !strings.HasPrefix(end.Error, start) || !open && end.Error != c.error || end.Hint != c.hint {
					t.Errorf("ended = %.300q, %.300q; want %.300q, %.300q", end.Error, end.Hint, c.error, c.hint)
				}
				if slices.ContainsFunc(c.device.events, func(e string) bool { return strings.HasPrefix(e, "act") }) {
					t.Errorf("the device saw %v", c.device.events)
				}
			})
		})
	}
	t.Run("a long bug", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			w := newWeb(t)
			run(t, w, fails(errors.New(strings.Repeat("ä", 1000))))
			if end := w.ended(); len(end.Error) > 500 || len(end.Error) < 490 || strings.Contains(end.Error, "�") {
				t.Errorf("ended = %d bytes: %q", len(end.Error), end.Error)
			}
		})
	})
}

func TestAProblemDuringAnActionIsItsAnswer(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		w := newWeb(t)
		w.script["next"] = []step{act(4, "tap"), act(5, "read"), act(6, "stop")}
		d := &device{act: func(_ context.Context, a devicewire.DeviceAction) error {
			if a.Seq == 4 {
				return &devicesession.Problem{Message: strings.Repeat("ä", 2001), Hint: "device_read lists what is there"}
			}
			return nil
		}}
		run(t, w, d)
		want := devicewire.DeviceAnswer{Seq: 4, Error: strings.Repeat("ä", 2000), Hint: "device_read lists what is there",
			MediaType: devicewire.PNG}
		if got := w.answersTo("POST answer"); len(got) != 3 || got[1] != want || got[2].Text != "did read" {
			t.Errorf("answers = %.500v", got)
		}
		if len(w.sent("POST ended")) != 0 {
			t.Error("one problem ended the session")
		}
	})
}

// TestASessionsTimeLimits: the start's, and the whole session's from the first answer on.
func TestASessionsTimeLimits(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		w, began := newWeb(t), time.Now()
		d := &device{start: func(ctx context.Context) error { <-ctx.Done(); return ctx.Err() }}
		run(t, w, d)
		if end := w.ended(); end.Error != "the device did not start in time" || time.Since(began) != 900*time.Second {
			t.Errorf("ended = %q after %v, want 900 s", end.Error, time.Since(began))
		}
		if d.limit != 900*time.Second {
			t.Errorf("Start had %v", d.limit)
		}
	})
	synctest.Test(t, func(t *testing.T) {
		w := newWeb(t)
		d := &device{start: func(context.Context) error { time.Sleep(100 * time.Second); return nil }}
		began := time.Now()
		run(t, w, d)
		if end := w.ended(); end.Error != "the session's time is up" || time.Since(began) != 1900*time.Second {
			t.Errorf("ended = %q after %v, want 1900 s", end.Error, time.Since(began))
		}
	})
}

// TestLosingTheConnectionEndsTheSession: the device is closed and the source gone, whatever was lost.
func TestLosingTheConnectionEndsTheSession(t *testing.T) {
	cut := func(ctx context.Context) (*http.Response, error) {
		return send(200, &cutOff{data: "half the comm"}, int64(len(commit)))(ctx)
	}
	cases := map[string]struct {
		script map[string][]step
		starts bool
	}{
		"before the source":     {map[string][]step{"source": {lost}}, false},
		"in the source":         {map[string][]step{"source": {cut}}, false},
		"at the first answer":   {map[string][]step{"answer": {lost}}, true},
		"while waiting":         {map[string][]step{"next": {lost}}, true},
		"at an action's answer": {map[string][]step{"next": {act(1, "tap")}, "answer": {say(200, `{}`), lost}}, true},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				w, d := newWeb(t), &device{}
				w.script = c.script
				w.script["ended"] = []step{lost} // still away
				log := run(t, w, d)
				if slices.Contains(d.events, "start") != c.starts {
					t.Errorf("the device saw %v", d.events)
				}
				if end := w.ended(); !strings.HasPrefix(end.Error, "the device stopped: ") {
					t.Errorf("ended = %q", end.Error)
				}
				if !strings.Contains(log, sessionID) {
					t.Errorf("log = %q, want the session", log)
				}
			})
		})
	}
}

// TestStoppingTheWorkerEndsTheSessionAtOnce: nothing is reported (the server sees the worker is gone), and
// everything is cleaned up.
func TestStoppingTheWorkerEndsTheSessionAtOnce(t *testing.T) {
	block := func(ctx context.Context) error { <-ctx.Done(); return ctx.Err() }
	cases := map[string]struct {
		script map[string][]step
		device *device
	}{
		"in the source":   {map[string][]step{"source": {hang}}, &device{}},
		"in the start":    {map[string][]step{}, &device{start: block}},
		"while waiting":   {map[string][]step{"next": {hang}}, &device{}},
		"in an action":    {map[string][]step{"next": {act(1, "tap")}}, &device{act: func(ctx context.Context, _ devicewire.DeviceAction) error { return block(ctx) }}},
		"in the answer":   {map[string][]step{"answer": {hang}}, &device{}},
		"close fails too": {map[string][]step{"next": {hang}}, &device{close: errors.New("docker is away")}},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				w := newWeb(t)
				w.script = c.script
				cl, _ := client(t, w, c.device)
				ctx, cancel := context.WithTimeout(context.Background(), 7*time.Second)
				defer cancel()
				began := time.Now()
				cl.Run(ctx, offer)
				if took := time.Since(began); took != 7*time.Second {
					t.Errorf("Run ended after %v, want 7 s", took)
				}
				assertClean(t, cl, w, c.device)
				if len(w.sent("POST ended")) != 0 {
					t.Error("a stopped worker reported an end")
				}
			})
		})
	}
}

func TestADeviceThatDoesNotCloseIsLogged(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		w := newWeb(t)
		w.script["next"] = []step{act(1, "stop")}
		if log := run(t, w, &device{close: errors.New("docker is away")}); !strings.Contains(log, "docker is away") {
			t.Errorf("log = %q", log)
		}
	})
}
