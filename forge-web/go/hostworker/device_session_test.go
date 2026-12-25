package hostworker_test

// The host's device loop inside Client.Serve (client.py: role_loops; device_client.py on /api/host/devices):
// ports test_the_host_relays_a_session_between_the_agent_and_its_device against the stand-in server. The loop
// itself is tested in go/devicesession.

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/BigSkillIssue/Code-Agent/forge-web/go/devicesession"
	"github.com/BigSkillIssue/Code-Agent/forge-web/go/hostworker"
	"github.com/BigSkillIssue/Code-Agent/forge-web/go/wire/devicewire"
)

const devicesRoute = "/api/host/devices/"

// relayedPhone is test_android_device.py's FakeDevice: it starts at once and answers every action.
type relayedPhone struct {
	mu     sync.Mutex
	offer  devicewire.DeviceOffer
	source string
	acts   []string
	closed int
	acting chan struct{} // not nil: Act tells it, then waits for its context
}

func (p *relayedPhone) Start(_ context.Context, source string) (devicewire.DeviceAnswer, error) {
	data, err := os.ReadFile(source)
	p.mu.Lock()
	defer p.mu.Unlock()
	p.source = string(data)
	return devicewire.DeviceAnswer{OK: true, Text: "started", ImageB64: "AAAA", MediaType: devicewire.PNG}, err
}

func (p *relayedPhone) Act(ctx context.Context, a devicewire.DeviceAction) (devicewire.DeviceAnswer, error) {
	p.mu.Lock()
	p.acts = append(p.acts, string(a.Kind)+" "+a.Target)
	p.mu.Unlock()
	if p.acting != nil {
		p.acting <- struct{}{}
		<-ctx.Done()
		return devicewire.DeviceAnswer{}, ctx.Err()
	}
	return devicewire.DeviceAnswer{Seq: a.Seq, OK: true, Text: "did " + string(a.Kind), MediaType: devicewire.PNG}, nil
}

func (p *relayedPhone) Close() error {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.closed++
	return nil
}

func (p *relayedPhone) closes() int {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.closed
}

// deviceClient is a client with --devices whose server has one session with these answers to /next.
func deviceClient(t *testing.T, nexts ...string) (*hostworker.Client, *standIn, *relayedPhone, *logs) {
	t.Helper()
	c, s, _, out := newClient(t)
	phone := &relayedPhone{}
	c.Devices = true
	c.MakeDevice = func(offer devicewire.DeviceOffer) devicesession.Device {
		phone.offer = offer
		return phone
	}
	session, _ := json.Marshal(devicewire.DevicePoll{Session: &phoneOffer})
	script := func(route, then string, answers ...string) {
		s.handle(http.MethodPost+" "+route, func(w http.ResponseWriter, r *http.Request) {
			s.mu.Lock()
			answer := then
			if len(answers) > 0 {
				answer, answers = answers[0], answers[1:]
			}
			s.mu.Unlock()
			if answer == then {
				time.Sleep(20 * time.Millisecond) // a short long poll
			}
			_, _ = io.WriteString(w, answer)
		})
	}
	script(devicesRoute+"poll", `{"session": null}`, string(session))
	script(devicesRoute+phoneID+"/next", `{"action": null, "ended": false}`, nexts...)
	script(devicesRoute+phoneID+"/answer", `{"ended": false}`)
	script(devicesRoute+phoneID+"/ended", `{"ok": true}`)
	s.handle(http.MethodGet+" "+devicesRoute+phoneID+"/source", func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte("\x1f\x8bthe packed commit"))
	})
	return c, s, phone, out
}

func TestTheHostRelaysASessionBetweenTheAgentAndItsDevice(t *testing.T) {
	c, s, phone, _ := deviceClient(t, `{"action": {"seq": 1, "kind": "tap", "target": "Sign in"}}`,
		`{"action": {"seq": 2, "kind": "stop"}}`)
	stop := serving(t, c)
	eventually(t, "the device closes", func() bool { return phone.closes() > 0 })
	polls := len(s.seen(http.MethodPost, devicesRoute+"poll"))
	eventually(t, "the host asks for the next session", func() bool { return len(s.seen(http.MethodPost, devicesRoute+"poll")) > polls })
	stop()
	if phone.offer != phoneOffer || !strings.HasPrefix(phone.source, "\x1f\x8b") || !slices.Equal(phone.acts, []string{"tap Sign in"}) || phone.closed != 1 {
		t.Errorf("the device had %+v", phone)
	}
	sent := s.seen(http.MethodPost, devicesRoute+phoneID+"/answer")
	if len(sent) != 2 || !strings.Contains(string(sent[0].Body), `"started"`) || !strings.Contains(string(sent[1].Body), `"did tap"`) {
		t.Errorf("answers = %s", sent)
	}
	if n := len(s.seen("", devicesRoute+phoneID+"/ended")); n != 0 {
		t.Errorf("%d reports of a session that was stopped", n)
	}
	if left, _ := filepath.Glob(filepath.Join(c.DataDir, "devices", "*")); len(left) != 0 {
		t.Errorf("left: %v", left)
	}
}

func TestDevicesRunOnlyWhereTheyAreAskedForOnAnAppsHost(t *testing.T) {
	cases := map[string]struct {
		change func(c *hostworker.Client, s *standIn)
		log    string
	}{
		"not asked for": {func(c *hostworker.Client, _ *standIn) { c.Devices = false }, ""},
		"no apps role": {func(_ *hostworker.Client, s *standIn) { s.roles = []string{"storage"} },
			"--devices needs the apps role; no emulators run on this host"},
		"no device": {func(c *hostworker.Client, _ *standIn) { c.MakeDevice = nil }, "--devices: this worker runs no emulators yet"},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			c, s, _, out := deviceClient(t)
			tc.change(c, s)
			stop := serving(t, c)
			eventually(t, "five polls", func() bool { return len(s.seen(http.MethodPost, "/api/host/poll")) >= 5 })
			stop()
			if n := len(s.seen("", devicesRoute+"poll")); n != 0 {
				t.Errorf("asked %d times for a session", n)
			}
			if !strings.Contains(out.String(), tc.log) {
				t.Errorf("log = %q, want %q", out, tc.log)
			}
		})
	}
}

// TestStoppingTheWorkerClosesTheDevice: Serve returns only once the emulator is gone.
func TestStoppingTheWorkerClosesTheDevice(t *testing.T) {
	c, s, phone, _ := deviceClient(t, `{"action": {"seq": 1, "kind": "tap", "target": "Sign in"}}`)
	phone.acting = make(chan struct{}, 1)
	stop := serving(t, c)
	select {
	case <-phone.acting:
	case <-time.After(10 * time.Second):
		t.Fatal("the action did not reach the device within 10 s")
	}
	stop()
	if phone.closes() != 1 {
		t.Errorf("the device was closed %d times", phone.closes())
	}
	if n := len(s.seen("", devicesRoute+phoneID+"/ended")); n != 0 {
		t.Errorf("a stopped worker reported %d ends", n)
	}
}

// TestTheHostTokenStaysWithForgeWeb: a redirect does not carry it elsewhere, and a refusal that echoes it
// brings it neither into the log nor into a report.
func TestTheHostTokenStaysWithForgeWeb(t *testing.T) {
	var elsewhere sync.Map
	other := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) { elsewhere.Store(r.URL.Path, true) }))
	t.Cleanup(other.Close)
	for name, answer := range map[string]http.HandlerFunc{
		"redirect": func(w http.ResponseWriter, r *http.Request) {
			http.Redirect(w, r, other.URL+r.URL.Path, http.StatusTemporaryRedirect)
		},
		"echo": func(w http.ResponseWriter, r *http.Request) {
			detail(w, http.StatusInternalServerError, "refused "+r.Header.Get("Authorization"))
		},
	} {
		for _, route := range []string{"GET " + devicesRoute + phoneID + "/source", "POST " + devicesRoute + phoneID + "/next"} {
			c, s, _, out := deviceClient(t)
			s.handle(route, answer)
			stop := serving(t, c)
			ended := devicesRoute + phoneID + "/ended"
			eventually(t, "the end's report", func() bool { return len(s.seen("", ended)) > 0 })
			stop()
			if text := out.String() + string(s.seen("", ended)[0].Body); strings.Contains(text, "s3_cr-et") {
				t.Errorf("%s of %s: the token is told: %s", name, route, text)
			}
		}
	}
	elsewhere.Range(func(path, _ any) bool { t.Errorf("a redirect to %v was followed", path); return true })
}
