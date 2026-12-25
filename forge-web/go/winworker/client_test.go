package winworker_test

// client.py and device_client.py against a stand-in server (server_test.go): the worker's side of
// test_a_build_is_tested_packed_and_kept, test_a_signing_machine_packs_and_signs_and_never_builds,
// test_each_machine_refuses_the_other_kind_of_job, and of the device loop test_devices.py drives through the real
// server. Left out of test_winworker.py: test_a_worker_sees_only_its_own_running_jobs (server routes; the
// offer's checks are wire/win's) and test_a_release_must_be_what_it_says (check_release, signature_size,
// unpack_release are server code).

import (
	"archive/zip"
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/BigSkillIssue/Code-Agent/forge-web/go/winworker"
	"github.com/BigSkillIssue/Code-Agent/forge-web/go/wire/devicewire"
	"github.com/BigSkillIssue/Code-Agent/forge-web/go/wire/win"
)

func buildOffer(id string, timeout float64) win.JobOffer {
	params := buildParams
	return win.JobOffer{ID: strings.Repeat(id, 32), Kind: win.Build, Project: strings.Repeat("b", 32), Build: &params, TimeoutS: timeout}
}

func packOffer(id string) win.JobOffer {
	params := packParams
	return win.JobOffer{ID: strings.Repeat(id, 32), Kind: win.Pack, Project: strings.Repeat("b", 32), Pack: &params, TimeoutS: 60}
}

func sourceBytes(t *testing.T) []byte {
	t.Helper()
	path := windowsSource(t, filepath.Join(t.TempDir(), "s.tar.gz"))
	data, _ := os.ReadFile(path)
	return data
}

func zipEntryNames(t *testing.T, data []byte) []string {
	t.Helper()
	r, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		t.Fatalf("the upload is no ZIP: %v", err)
	}
	var names []string
	for _, f := range r.File {
		names = append(names, f.Name)
	}
	return names
}

func TestABuildJobFromTheServer(t *testing.T) {
	server := newServer(t)
	offer := buildOffer("a", 600)
	server.offers = []win.JobOffer{offer}
	server.sources[offer.ID] = sourceBytes(t)
	runner := newFakeRunner(t, knobs{})
	stop := serving(t, winworker.NewClient(server.srv.URL+"/", workerToken, runner, server.options(winworker.Options{})))
	server.waitResult(t)
	stop()
	server.snapshot(func() {
		for i, h := range server.headers {
			if h.Get("Authorization") != "Bearer "+workerToken || h.Get("X-Forge-Win-Worker") != "1.2.3" {
				t.Errorf("request %s: Authorization %q, X-Forge-Win-Worker %q", server.paths[i], h.Get("Authorization"), h.Get("X-Forge-Win-Worker"))
			}
		}
		first := server.polls[0]
		if first.body != (win.PollRequest{FreeSlots: 1, Version: "1.2.3"}) || first.contentType != "application/json" {
			t.Errorf("first poll = %+v", first)
		}
		if server.uploadTypes[offer.ID] != "application/octet-stream" {
			t.Errorf("upload Content-Type = %q", server.uploadTypes[offer.ID])
		}
		names := zipEntryNames(t, server.uploads[offer.ID])
		if !reflect.DeepEqual(names, []string{"Shop-win-Setup.exe", "Shop-win-Portable.zip", "Shop-1.0.1-full.nupkg", "releases.win.json"}) {
			t.Errorf("uploaded %q", names)
		}
		result := server.results[offer.ID]
		if !result.OK || result.TestsPassed != 3 || result.PackID != "Shop" || result.Signed || result.Size != int64(len(server.uploads[offer.ID])) {
			t.Errorf("result = %+v", result)
		}
		for _, path := range server.paths {
			if strings.Contains(path, "//") {
				t.Errorf("path %q: the server's trailing / was not dropped", path)
			}
		}
	})
	commands := runner.commandList()
	if len(commands) != 3 || !strings.Contains(strings.Join(commands[1], " "), "-p:Version=1.0.1") {
		t.Fatalf("commands = %q", commands)
	}
	pack := commands[2]
	if strings.Contains(strings.Join(pack, " "), "--signTemplate") || pack[11] != "Shop" {
		t.Errorf("vpk = %q, want it unsigned, titled Shop", pack)
	}
	if left, _ := os.ReadDir(filepath.Join(runner.work, "jobs")); len(left) != 0 {
		t.Errorf("%d job folders stayed: nothing stays on the machine", len(left))
	}
}

func TestASigningMachinePacksJobsFromTheServer(t *testing.T) {
	server := newServer(t)
	offer := packOffer("c")
	server.offers = []win.JobOffer{offer}
	var app bytes.Buffer
	w := zip.NewWriter(&app)
	put(w, "app/Shop.exe", string(program(false)))
	put(w, "icon.ico", "icon")
	w.Close()
	server.sources[offer.ID] = app.Bytes()
	runner := newFakeRunner(t, knobs{})
	template := "signtool sign /fd sha256 {{file}}"
	stop := serving(t, winworker.NewClient(server.srv.URL, workerToken, runner, server.options(winworker.Options{SignTemplate: template})))
	server.waitResult(t)
	stop()
	server.snapshot(func() {
		result := server.results[offer.ID]
		if !result.OK || !result.Signed || result.LogTail != "(the signing machine keeps its log)" {
			t.Errorf("result = %+v", result)
		}
	})
	commands := runner.commandList()
	if len(commands) != 1 || commands[0][0] != "vpk" {
		t.Fatalf("commands = %q, want only vpk on a signing machine", commands)
	}
	c := commands[0]
	if c[len(c)-1] != "--skipVeloAppCheck" || c[len(c)-2] != template || c[len(c)-3] != "--signTemplate" {
		t.Errorf("vpk = %q", c)
	}
}

func TestEachMachineRefusesTheOtherKindOfJob(t *testing.T) {
	server := newServer(t)
	builder := winworker.NewClient(server.srv.URL, workerToken, newFakeRunner(t, knobs{}), server.options(winworker.Options{}))
	signer := winworker.NewClient(server.srv.URL, workerToken, newFakeRunner(t, knobs{}), server.options(winworker.Options{SignTemplate: "s {{file}}"}))
	build, pack := buildOffer("a", 60), packOffer("c")
	if builder.Refusal(build) != "" || builder.Refusal(pack) != "this machine has no signing command (--sign-template): it signs nothing" {
		t.Errorf("builder: %q, %q", builder.Refusal(build), builder.Refusal(pack))
	}
	if signer.Refusal(pack) != "" || signer.Refusal(build) != "this is a signing machine: it never builds a product's code" {
		t.Errorf("signer: %q, %q", signer.Refusal(pack), signer.Refusal(build))
	}
	runner := newFakeRunner(t, knobs{})
	winworker.NewClient(server.srv.URL, workerToken, runner, server.options(winworker.Options{})).Handle(context.Background(), pack)
	server.snapshot(func() {
		result := server.results[pack.ID]
		if result.OK || result.Error != "the Windows worker could not run the job: this machine has no signing command (--sign-template): it signs nothing" {
			t.Errorf("result = %+v", result)
		}
		if len(server.fetched) != 0 {
			t.Errorf("a refused job's source was fetched")
		}
	})
	if len(runner.prepared) != 0 {
		t.Errorf("a refused job got a folder")
	}
}

func handled(t *testing.T, server *fakeServer, runner *fakeRunner, offer win.JobOffer) win.JobResult {
	t.Helper()
	client := winworker.NewClient(server.srv.URL, workerToken, runner, server.options(winworker.Options{}))
	client.Handle(context.Background(), offer)
	var result win.JobResult
	server.snapshot(func() { result = server.results[offer.ID] })
	if len(runner.removed) != 1 || exists(runner.removed[0]) {
		t.Errorf("the job's folder was not removed: %q", runner.removed)
	}
	return result
}

func TestAJobThatRunsOutOfTime(t *testing.T) {
	server := newServer(t)
	offer := buildOffer("d", 0.3)
	server.sources[offer.ID] = sourceBytes(t)
	runner := newFakeRunner(t, knobs{})
	runner.block = make(chan struct{})
	result := handled(t, server, runner, offer)
	if result.OK || result.Error != "the job took longer than its time limit" {
		t.Errorf("result = %+v", result)
	}
}

// brokenRunner is a machine on which no program starts.
type brokenRunner struct{ *fakeRunner }

func (brokenRunner) Run(context.Context, []string, string) (int, string, error) {
	return 0, "", errors.New("dotnet is not installed")
}

func TestAProgramThatDoesNotStartIsNotATimeLimit(t *testing.T) {
	server := newServer(t)
	offer := buildOffer("f", 60)
	server.sources[offer.ID] = sourceBytes(t)
	runner := brokenRunner{newFakeRunner(t, knobs{})}
	winworker.NewClient(server.srv.URL, workerToken, runner, server.options(winworker.Options{})).Handle(context.Background(), offer)
	server.snapshot(func() {
		if got := server.results[offer.ID].Error; !strings.Contains(got, "dotnet is not installed") {
			t.Errorf("error = %q", got)
		}
	})
}

func TestFailuresAreReported(t *testing.T) {
	server := newServer(t)
	offer := buildOffer("e", 60)
	server.sources[offer.ID] = sourceBytes(t)
	result := handled(t, server, newFakeRunner(t, knobs{testsFail: true}), offer)
	if result.OK || result.Error != "the Windows app's tests failed" || result.TestsFailed != 1 {
		t.Errorf("result = %+v", result)
	}
	gone := newServer(t)
	gone.sourceStatus = 409
	result = handled(t, gone, newFakeRunner(t, knobs{}), offer)
	if result.OK || !strings.HasPrefix(result.Error, "the Windows worker could not run the job: ") {
		t.Errorf("source gone: %+v", result)
	}
	server.snapshot(func() {
		if len(server.uploads)+len(gone.uploads) != 0 {
			t.Errorf("a failed job uploaded something")
		}
	})
}

func TestAReportTheServerNoLongerWaitsFor(t *testing.T) {
	server := newServer(t)
	server.resultStatus = 409
	offer := buildOffer("f", 60)
	server.sources[offer.ID] = sourceBytes(t)
	if result := handled(t, server, newFakeRunner(t, knobs{}), offer); !result.OK {
		t.Errorf("result = %+v", result)
	}
}

func TestNetworkTroubleOnlySlowsThePollsDown(t *testing.T) {
	server := newServer(t)
	server.pollReplies = []reply{{500, `{}`}, {401, `{"detail": "who"}`}, {200, `not json`},
		{200, `{"job": {"id": "x", "kind": "build"}}`}}
	opts := server.options(winworker.Options{Backoff: 40 * time.Millisecond, MaxBackoff: 80 * time.Millisecond})
	stop := serving(t, winworker.NewClient(server.srv.URL, workerToken, newFakeRunner(t, knobs{}), opts))
	waitFor(t, "six polls", 10*time.Second, func() bool {
		var n int
		server.snapshot(func() { n = len(server.polls) })
		return n >= 6
	})
	stop()
	server.snapshot(func() {
		at := server.polls
		least := []time.Duration{40, 80, 80, 80}
		for i, want := range least {
			gap := at[i+1].at.Sub(at[i].at)
			if gap < want*time.Millisecond {
				t.Errorf("pause after poll %d = %v, want at least %v", i+1, gap, want*time.Millisecond)
			}
			if gap > 2*time.Second {
				t.Errorf("pause after poll %d = %v, want at most MaxBackoff and a bit", i+1, gap)
			}
		}
	})
}

func TestAPollWaitsForAFreeSlot(t *testing.T) {
	server := newServer(t)
	offer := buildOffer("a", 60)
	server.offers = []win.JobOffer{offer}
	server.sources[offer.ID] = sourceBytes(t)
	runner := newFakeRunner(t, knobs{})
	runner.block = make(chan struct{})
	stop := serving(t, winworker.NewClient(server.srv.URL, workerToken, runner, server.options(winworker.Options{})))
	<-runner.running
	time.Sleep(300 * time.Millisecond)
	var polls int
	server.snapshot(func() { polls = len(server.polls) })
	if polls != 1 {
		t.Errorf("%d polls while the one slot was busy, want 1", polls)
	}
	close(runner.block)
	server.waitResult(t)
	waitFor(t, "a poll once the slot is free", 3*time.Second, func() bool {
		server.snapshot(func() { polls = len(server.polls) })
		return polls >= 2
	})
	stop()
}

func TestTwoSlotsPollWithOneFree(t *testing.T) {
	server := newServer(t)
	offer := buildOffer("a", 60)
	server.offers = []win.JobOffer{offer}
	server.sources[offer.ID] = sourceBytes(t)
	runner := newFakeRunner(t, knobs{})
	runner.block = make(chan struct{})
	stop := serving(t, winworker.NewClient(server.srv.URL, workerToken, runner, server.options(winworker.Options{Slots: 2})))
	<-runner.running
	waitFor(t, "a second poll", 3*time.Second, func() bool {
		var n int
		server.snapshot(func() { n = len(server.polls) })
		return n >= 2
	})
	server.snapshot(func() {
		if server.polls[0].body.FreeSlots != 2 || server.polls[1].body.FreeSlots != 1 {
			t.Errorf("free slots = %d, then %d; want 2, then 1", server.polls[0].body.FreeSlots, server.polls[1].body.FreeSlots)
		}
	})
	stop() // the running job is ended with the worker
}

func TestStoppingGivesUpTheLongPoll(t *testing.T) {
	server := newServer(t)
	server.hold = true
	stop := serving(t, winworker.NewClient(server.srv.URL, workerToken, newFakeRunner(t, knobs{}), server.options(winworker.Options{})))
	waitFor(t, "a poll", 3*time.Second, func() bool {
		var n int
		server.snapshot(func() { n = len(server.polls) })
		return n >= 1
	})
	began := time.Now()
	stop()
	if took := time.Since(began); took > 3*time.Second {
		t.Errorf("stopping took %v", took)
	}
}

func session(t *testing.T, server *fakeServer, device *fakeDevice, offer devicewire.DeviceOffer) *winworker.SandboxRunner {
	t.Helper()
	sandbox := winworker.NewSandboxRunner(t.TempDir())
	sandbox.Tools = nil
	server.deviceSource = []byte("the packed commit")
	opts := server.options(winworker.Options{MakeDevice: func(s *winworker.SandboxRunner, o devicewire.DeviceOffer) winworker.Device {
		if s != sandbox || o.ID != offer.ID {
			t.Errorf("MakeDevice got another sandbox or offer")
		}
		return device
	}})
	winworker.NewDeviceClient(server.srv.URL, workerToken, sandbox, opts).Run(context.Background(), offer)
	if !device.closed {
		t.Errorf("the device was not closed")
	}
	if source := filepath.Join(sandbox.Work, "devices", offer.ID+".tar.gz"); exists(source) {
		t.Errorf("the session's source stayed")
	}
	return sandbox
}

func action(seq int, kind string) string {
	return `{"action": {"seq": ` + string(rune('0'+seq)) + `, "kind": "` + kind + `"}, "ended": false}`
}

func TestADeviceSession(t *testing.T) {
	server := newServer(t)
	server.nexts = []reply{{200, action(1, "tap")}, {200, `{"action": null, "ended": false}`}, {200, action(2, "stop")}}
	device := &fakeDevice{}
	sandbox := session(t, server, device, deviceOffer)
	if device.content != "the packed commit" || device.source != filepath.Join(sandbox.Work, "devices", deviceOffer.ID+".tar.gz") {
		t.Errorf("the device started from %q with %q", device.source, device.content)
	}
	server.snapshot(func() {
		if len(server.answers) != 2 || server.answers[0].Seq != 0 || server.answers[1].Seq != 1 || server.answers[1].Text != "did tap" {
			t.Errorf("answers = %+v", server.answers)
		}
		if len(server.ended) != 0 || server.nextCount != 3 {
			t.Errorf("ended %+v after %d nexts; want none after 3", server.ended, server.nextCount)
		}
		for i, h := range server.headers {
			if h.Get("Authorization") != "Bearer "+workerToken || h.Get("X-Forge-Win-Worker") != "1.2.3" {
				t.Errorf("request %s lacks the worker's headers", server.paths[i])
			}
		}
	})
	if len(device.acts) != 1 || device.acts[0].Kind != devicewire.Tap {
		t.Errorf("acts = %+v", device.acts)
	}
}

func TestADeviceSessionEndsQuietly(t *testing.T) {
	cases := map[string]func(s *fakeServer){
		"the server forgot it": func(s *fakeServer) { s.nexts = []reply{{409, `{}`}} },
		"the server ended it":  func(s *fakeServer) { s.nexts = []reply{{200, `{"action": null, "ended": true}`}} },
		"the answer ended it": func(s *fakeServer) {
			s.nexts = []reply{{200, action(1, "tap")}}
			s.answerReply[1] = `{"ended": true}`
		},
		"the answer met a 409": func(s *fakeServer) {
			s.nexts = []reply{{200, action(1, "tap")}}
			s.answerReply[1] = "409"
		},
	}
	for name, script := range cases {
		t.Run(name, func(t *testing.T) {
			server := newServer(t)
			script(server)
			session(t, server, &fakeDevice{}, deviceOffer)
			server.snapshot(func() {
				if len(server.ended) != 0 || server.nextCount != len(server.nexts) {
					t.Errorf("ended %+v after %d nexts", server.ended, server.nextCount)
				}
			})
		})
	}
}

func endedWith(t *testing.T, server *fakeServer) devicewire.DeviceAnswer {
	t.Helper()
	var ended []devicewire.DeviceAnswer
	server.snapshot(func() { ended = server.ended })
	if len(ended) != 1 || ended[0].OK || ended[0].Seq != 0 {
		t.Fatalf("ended = %+v, want one report", ended)
	}
	return ended[0]
}

func TestADeviceSessionThatGoesWrong(t *testing.T) {
	server := newServer(t)
	session(t, server, &fakeDevice{startErr: &winworker.DeviceProblem{Message: "the Windows app did not build", Hint: "CS1002"}}, deviceOffer)
	if end := endedWith(t, server); end.Error != "the Windows app did not build" || end.Hint != "CS1002" {
		t.Errorf("ended = %+v", end)
	}
	server = newServer(t)
	slow := deviceOffer
	slow.StartTimeoutS = 0.3
	session(t, server, &fakeDevice{startBlock: true}, slow)
	if end := endedWith(t, server); end.Error != "the device did not start in time" {
		t.Errorf("ended = %+v", end)
	}
	server = newServer(t)
	session(t, server, &fakeDevice{startErr: errors.New("a bug " + strings.Repeat("x", 1000))}, deviceOffer)
	if end := endedWith(t, server); !strings.HasPrefix(end.Error, "the device stopped: ") || !strings.Contains(end.Error, "a bug") || len(end.Error) > 500 {
		t.Errorf("ended = %q", end.Error)
	}
	server = newServer(t)
	server.nexts = []reply{{200, action(1, "tap")}, {200, action(2, "stop")}}
	session(t, server, &fakeDevice{actErr: &winworker.DeviceProblem{Message: "no such button", Hint: "read the screen first"}}, deviceOffer)
	server.snapshot(func() {
		if len(server.answers) != 2 || server.answers[1] != (devicewire.DeviceAnswer{Seq: 1, OK: false, Error: "no such button",
			Hint: "read the screen first", MediaType: devicewire.PNG}) {
			t.Errorf("answers = %+v", server.answers)
		}
	})
	server = newServer(t)
	short := deviceOffer
	short.MaxS = 0.3
	session(t, server, &fakeDevice{}, short)
	if end := endedWith(t, server); end.Error != "the session's time is up" {
		t.Errorf("ended = %+v", end)
	}
	server = newServer(t)
	server.deviceStatus = 404
	device := &fakeDevice{}
	sandbox := winworker.NewSandboxRunner(t.TempDir())
	opts := server.options(winworker.Options{MakeDevice: func(*winworker.SandboxRunner, devicewire.DeviceOffer) winworker.Device { return device }})
	winworker.NewDeviceClient(server.srv.URL, workerToken, sandbox, opts).Run(context.Background(), deviceOffer)
	if end := endedWith(t, server); end.Error != "the server did not hand over the source (404)" || device.started || !device.closed {
		t.Errorf("ended = %+v, started %v, closed %v", end, device.started, device.closed)
	}
}

func TestTheWorkerServesDeviceSessions(t *testing.T) {
	server := newServer(t)
	server.devicePolls = []reply{{500, `{}`}, {200, `not json`}}
	server.sessions = []devicewire.DeviceOffer{deviceOffer}
	server.deviceSource = []byte("the packed commit")
	server.nexts = []reply{{200, action(1, "stop")}}
	device := &fakeDevice{}
	sandbox := winworker.NewSandboxRunner(t.TempDir())
	sandbox.Tools = nil
	opts := server.options(winworker.Options{Devices: true, Backoff: 10 * time.Millisecond,
		MakeDevice: func(*winworker.SandboxRunner, devicewire.DeviceOffer) winworker.Device { return device }})
	stop := serving(t, winworker.NewClient(server.srv.URL, workerToken, sandbox, opts))
	waitFor(t, "the session's first answer", 10*time.Second, func() bool {
		var n int
		server.snapshot(func() { n = len(server.answers) })
		return n >= 1
	})
	stop()
	server.snapshot(func() {
		if server.devicePolled < 3 || len(server.polls) == 0 {
			t.Errorf("device polls %d, job polls %d; want both loops, the device's past its trouble", server.devicePolled, len(server.polls))
		}
	})
}
