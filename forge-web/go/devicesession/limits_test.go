package devicesession_test

// The loop over sessions (serve), and what the client never does: wait or read without end, follow a link,
// run an offer that is not valid, or tell a secret.

import (
	"context"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/BigSkillIssue/Code-Agent/forge-web/go/devicesession"
	"github.com/BigSkillIssue/Code-Agent/forge-web/go/wire/devicewire"
)

// cutOff is a body whose connection breaks after data.
type cutOff struct{ data string }

func (c *cutOff) Read(p []byte) (int, error) {
	if c.data == "" {
		return 0, io.ErrUnexpectedEOF
	}
	n := copy(p, c.data)
	c.data = c.data[n:]
	return n, nil
}

// endless is a body that never ends (it gives up at 64 MiB, so a client without a limit still ends).
type endless struct{ read int }

func (e *endless) Read(p []byte) (int, error) {
	if e.read >= 64<<20 {
		return 0, io.EOF
	}
	for i := range p {
		p[i] = ' '
	}
	e.read += len(p)
	return len(p), nil
}

// session is a poll's answer with an offer.
func session(id string) step {
	return say(200, `{"session": {"id": "`+id+`", "platform": "android", "project": "`+strings.Repeat("e", 32)+`"}}`)
}

// serve runs Serve for a while; it must return nil at once when its context ends.
func serve(t *testing.T, c *devicesession.Client, d time.Duration) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), d)
	defer cancel()
	began := time.Now()
	if err := c.Serve(ctx); err != nil || time.Since(began) != d {
		t.Errorf("Serve = %v after %v, want nil after %v", err, time.Since(began), d)
	}
}

func TestNetworkTroubleOnlySlowsThePollsDown(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		w := newWeb(t)
		w.script["poll"] = []step{lost, say(500, `{}`), say(200, `not json`), say(200, `{"session": {"id": "x"}}`),
			lost, lost, lost, lost, say(200, `{"session": null}`), lost, hang}
		c, log := client(t, w, &device{})
		serve(t, c, 400*time.Second)
		var waits []time.Duration
		polls := w.sent("POST poll")
		for i := 1; i < len(polls); i++ {
			waits = append(waits, polls[i].at.Sub(polls[i-1].at)/time.Second)
		}
		// 1, 2, 4 ... 60 s, and from 1 s again after a good answer; the poll that hangs is given up after 90 s
		if want := []time.Duration{1, 2, 4, 8, 16, 32, 60, 60, 0, 1, 92}; len(waits) < 11 || !slices.Equal(waits[:11], want) {
			t.Errorf("waits = %v s, want %v", waits, want)
		}
		if polls[0].path != prefix+"/poll" || polls[0].body != "" {
			t.Errorf("polled %s with %q", polls[0].path, polls[0].body)
		}
		if !strings.Contains(log.String(), "asking for device sessions failed") {
			t.Errorf("log = %q", log)
		}
	})
}

func TestOneSessionAtATime(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		w := newWeb(t)
		w.script["poll"] = []step{session(sessionID), session(secondID)}
		w.script["next"] = []step{act(1, "tap"), lost, act(1, "stop")} // the first session is lost
		var made []*device
		c, _ := client(t, w, nil)
		c.Make = func(o devicewire.DeviceOffer) devicesession.Device {
			if len(made) > 0 && !slices.Contains(made[0].events, "close") {
				t.Error("the second session began before the first one's device was closed")
			}
			if o.StartTimeoutS != 900 || o.MaxS != 1800 {
				t.Errorf("offer = %+v, want Python's defaults", o)
			}
			made = append(made, &device{})
			return made[len(made)-1]
		}
		serve(t, c, 60*time.Second)
		if len(made) != 2 || filepath.Base(made[1].source) != secondID+".tar.gz" {
			t.Fatalf("made %d devices, want 2", len(made))
		}
		assertClean(t, c, w, made[1])
	})
}

// TestAnOfferThatIsNotValidRunsNothing: an id becomes a path and a container's name.
func TestAnOfferThatIsNotValidRunsNothing(t *testing.T) {
	for _, id := range []string{"../../../../etc/cron.d/x", "", strings.Repeat("d", 31) + "/", sessionID + `\n`} {
		synctest.Test(t, func(t *testing.T) {
			w, d := newWeb(t), &device{}
			w.script["poll"] = []step{session(id)}
			c, _ := client(t, w, d)
			serve(t, c, 10*time.Second)
			if len(d.events) != 0 || len(w.sent("GET source")) != 0 {
				t.Errorf("the id %q: the device saw %v, requests %v", id, d.events, w.whats())
			}
			if _, err := os.Stat(c.Work); err == nil {
				t.Errorf("the id %q made folders", id)
			}
		})
	}
}

func TestEveryCallHasItsDeadline(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		w := newWeb(t)
		w.script["poll"] = []step{session(sessionID)}
		w.script["next"] = []step{say(500, ``)}
		c, _ := client(t, w, &device{})
		serve(t, c, 10*time.Hour)
		for _, r := range w.calls[:5] {
			if want := map[bool]time.Duration{true: 3600 * time.Second, false: 90 * time.Second}[r.what == "GET source"]; r.limit != want {
				t.Errorf("%s had %v, want %v", r.what, r.limit, want)
			}
		}
	})
	synctest.Test(t, func(t *testing.T) { // the deadline holds for the body too
		w, began := newWeb(t), time.Now()
		w.script["next"] = []step{func(ctx context.Context) (*http.Response, error) {
			r, stuck := io.Pipe()
			context.AfterFunc(ctx, func() { stuck.CloseWithError(ctx.Err()) })
			return send(200, r, -1)(ctx)
		}}
		run(t, w, &device{})
		if end := w.ended(); !strings.HasPrefix(end.Error, "the device stopped: ") || time.Since(began) != 90*time.Second {
			t.Errorf("ended = %q after %v, want 90 s", end.Error, time.Since(began))
		}
	})
}

func TestTheServersAnswersAreReadToALimit(t *testing.T) {
	for _, route := range []string{"next", "answer"} {
		synctest.Test(t, func(t *testing.T) {
			w, body := newWeb(t), &endless{}
			w.script[route] = []step{send(200, body, -1)}
			run(t, w, &device{})
			if end := w.ended(); !strings.HasPrefix(end.Error, "the device stopped: ") || body.read > 17<<20 {
				t.Errorf("%s: ended = %q after %d bytes, want at most 16 MiB", route, end.Error, body.read)
			}
		})
	}
}

// TestASourceOverTheLimitIsRefused: announced or not, before or while it is written.
func TestASourceOverTheLimitIsRefused(t *testing.T) {
	for _, size := range []int64{-1, 1001} {
		synctest.Test(t, func(t *testing.T) {
			w, d := newWeb(t), &device{}
			w.script["source"] = []step{send(200, strings.NewReader(strings.Repeat("x", 1001)), size)}
			c, _ := client(t, w, d)
			c.MaxSource = 1000
			c.Run(context.Background(), offer)
			assertClean(t, c, w, d)
			if end := w.ended(); !strings.Contains(end.Error, "the source is larger than") || len(d.events) != 1 {
				t.Errorf("announced %d: ended = %q, the device saw %v", size, end.Error, d.events)
			}
		})
	}
	synctest.Test(t, func(t *testing.T) {
		w, d := newWeb(t), &device{}
		w.script["source"] = []step{send(200, strings.NewReader(strings.Repeat("x", 1000)), -1)}
		w.script["next"] = []step{act(1, "stop")}
		c, _ := client(t, w, d)
		c.MaxSource = 1000
		c.Run(context.Background(), offer)
		if len(d.content) != 1000 {
			t.Errorf("a source of just the limit came as %d bytes", len(d.content))
		}
	})
}

// TestTheSourceIsTheWorkersOnlyAndReplacesALink: it is a customer's code; a link left at its place is not
// written through.
func TestTheSourceIsTheWorkersOnlyAndReplacesALink(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		w := newWeb(t)
		w.script["next"] = []step{act(1, "stop")}
		d := &device{}
		c, _ := client(t, w, d)
		folder, starts := filepath.Join(c.Work, "devices"), 0
		d.start = func(context.Context) error {
			starts++
			for path, want := range map[string]os.FileMode{folder: 0o700, d.source: 0o600} {
				info, err := os.Lstat(path)
				if err != nil || runtime.GOOS != "windows" && info.Mode().Perm() != want {
					t.Errorf("%s: %v, %v; want %v", filepath.Base(path), info, err, want)
				}
			}
			return nil
		}
		c.Run(context.Background(), offer)
		assertClean(t, c, w, d)

		precious := filepath.Join(t.TempDir(), "precious")
		if err := os.WriteFile(precious, []byte("keep me"), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(precious, filepath.Join(folder, sessionID+".tar.gz")); err != nil {
			t.Skipf("this machine makes no symbolic links: %v", err)
		}
		w.script["next"] = []step{act(1, "stop")}
		c.Run(context.Background(), offer)
		if data, _ := os.ReadFile(precious); string(data) != "keep me" || starts != 2 {
			t.Errorf("the source was written through a link (%q), or the leftover stopped the session: %d starts", data, starts)
		}
	})
}

// TestNothingSecretIsToldOrLogged: a refusal's body may echo the token; the agent may type a password.
func TestNothingSecretIsToldOrLogged(t *testing.T) {
	const secret = "fhw_0123_s3cret"
	echo := say(500, `{"detail": "bad token Bearer `+secret+`"}`)
	for route, steps := range map[string][]step{"poll": {echo}, "source": {echo}, "answer": {echo}, "next": {echo},
		"ended": {echo}, "typed": nil} {
		t.Run(route, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				w := newWeb(t)
				w.script[route] = steps
				w.script["poll"] = append(w.script["poll"], session(sessionID))
				w.script["source"] = append(w.script["source"], say(200, secret))
				w.script["next"] = append(w.script["next"],
					say(200, `{"action": {"seq": 1, "kind": "type", "text": "`+secret+`", "target": "`+secret+`"}}`), lost)
				c, log := client(t, w, &device{})
				serve(t, c, 100*time.Second)
				if strings.Contains(log.String(), secret) {
					t.Errorf("the log tells it: %s", log)
				}
				for _, r := range w.calls {
					if strings.Contains(r.body, secret) {
						t.Errorf("%s tells it: %s", r.what, r.body)
					}
				}
			})
		})
	}
}
