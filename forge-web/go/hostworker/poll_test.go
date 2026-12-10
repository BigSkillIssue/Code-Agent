package hostworker_test

// The long poll (client.py: serve, poll, poll_unless): what the worker says, what it keeps of the
// answer, the backoff, the stop, the slots and the running jobs. See client_test.go for the port list.

import (
	"context"
	"encoding/json"
	"net/http"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/BigSkillIssue/Code-Agent/forge-web/go/wire/host"
)

func TestPollSaysFreeSlotsVersionAndRunningAsAList(t *testing.T) {
	c, s, _, _ := newClient(t)
	if _, err := c.Poll(context.Background()); err != nil {
		t.Fatalf("Poll = %v", err)
	}
	polls := s.seen(http.MethodPost, "/api/host/poll")
	if len(polls) != 1 {
		t.Fatalf("%d polls, want 1", len(polls))
	}
	var body map[string]any
	if err := json.Unmarshal(polls[0].Body, &body); err != nil {
		t.Fatalf("poll body %s: %v", polls[0].Body, err)
	}
	want := map[string]any{"free_slots": 2.0, "version": testVersion, "running": []any{}}
	if !reflect.DeepEqual(body, want) {
		t.Errorf("poll body = %s, want free_slots 2, the version and running [] (never null)", polls[0].Body)
	}
	if ct := polls[0].Header.Get("Content-Type"); !strings.HasPrefix(ct, "application/json") {
		t.Errorf("Content-Type = %q", ct)
	}
}

func TestVersionIsCutTo40Characters(t *testing.T) {
	c, s, _, _ := newClient(t)
	long := "1.2.3-" + strings.Repeat("x", 44)
	c.API.Version = long
	if _, err := c.Poll(context.Background()); err != nil {
		t.Fatalf("Poll = %v (the server refuses a version over 40 characters)", err)
	}
	poll := s.seen(http.MethodPost, "/api/host/poll")[0]
	if got := poll.Header.Get("X-Forge-Host-Worker"); got != long[:40] {
		t.Errorf("X-Forge-Host-Worker = %q, want %q", got, long[:40])
	}
	var body host.PollRequest
	if err := json.Unmarshal(poll.Body, &body); err != nil || body.Version != long[:40] {
		t.Errorf("poll version = %q (%v), want %q", body.Version, err, long[:40])
	}
}

func TestServerURLMayEndInASlash(t *testing.T) {
	c, s, _, _ := newClient(t)
	c.API.Server += "/"
	if _, err := c.Poll(context.Background()); err != nil {
		t.Fatalf("Poll = %v", err)
	}
	if len(s.seen(http.MethodPost, "/api/host/poll")) != 1 {
		t.Errorf("requests = %v, want one to /api/host/poll", s.all())
	}
}

// TestPollKeepsTheRoles: an answer without roles is an apps host (a server from before roles); a role this
// worker does not know is left out.
func TestPollKeepsTheRoles(t *testing.T) {
	c, s, _, _ := newClient(t)
	s.set(func(s *standIn) { s.roles = nil })
	job, err := c.Poll(context.Background())
	if err != nil || job != nil {
		t.Fatalf("Poll = %v, %v; want no job", job, err)
	}
	if got := c.Roles(); !reflect.DeepEqual(got, []host.Role{host.RoleApps}) {
		t.Errorf("Roles = %v, want [apps]", got)
	}
	s.set(func(s *standIn) { s.roles = []string{"storage", "future"} })
	if _, err := c.Poll(context.Background()); err != nil {
		t.Fatalf("Poll = %v", err)
	}
	if got := c.Roles(); !reflect.DeepEqual(got, []host.Role{host.RoleStorage}) {
		t.Errorf("Roles = %v, want [storage]", got)
	}
	s.offer(plainJob(jobA, "logs", "shop", 30))
	job, err = c.Poll(context.Background())
	if err != nil || job == nil || job.ID != jobA || job.Kind != host.Logs {
		t.Errorf("Poll = %v, %v; want the logs job", job, err)
	}
}

func TestPollFailsOnRefusalsAndBrokenAnswers(t *testing.T) {
	c, s, _, _ := newClient(t)
	s.set(func(s *standIn) {
		s.pollFails = []int{http.StatusForbidden}
		s.pollRaw = []string{"not json", `{"job": {"id": "not-an-id"}}`}
	})
	for i := range 3 {
		if job, err := c.Poll(context.Background()); err == nil {
			t.Errorf("poll %d = %v, nil; want an error", i, job)
		}
	}
	c.API.Token = "fhw_" + testHostID + "_wrong"
	if _, err := c.Poll(context.Background()); err == nil {
		t.Errorf("Poll with a wrong token = nil, want an error (401)")
	}
}

// TestBackoffDoublesToAMinuteAndStartsOverAfterASuccess: every failed poll (401 too) waits 1, 2, 4 ... 60 s;
// a good answer starts over at 1 s.
func TestBackoffDoublesToAMinuteAndStartsOverAfterASuccess(t *testing.T) {
	c, s, _, _ := newClient(t)
	clock := &recordingSleep{every: time.Hour}
	c.UsageEvery, c.Sleep = time.Hour, clock.sleep
	s.set(func(s *standIn) {
		s.pollFails = []int{401, 500, 403, 503, 401, 500, 502, 500, 0, 401}
	})
	serving(t, c)
	eventually(t, "nine backoffs", func() bool { return len(clock.waits()) >= 9 })
	time.Sleep(100 * time.Millisecond) // later polls succeed: no more waits
	want := []time.Duration{1, 2, 4, 8, 16, 32, 60, 60, 1}
	for i := range want {
		want[i] *= time.Second
	}
	if got := clock.waits(); !slices.Equal(got, want) {
		t.Errorf("waits = %v, want %v", got, want)
	}
}

func TestBrokenPollAnswersBackOffToo(t *testing.T) {
	c, s, _, out := newClient(t)
	clock := &recordingSleep{every: time.Hour}
	c.UsageEvery, c.Sleep = time.Hour, clock.sleep
	s.set(func(s *standIn) { s.pollRaw = []string{"not json", `{"job": {"id": "not-an-id"}}`} })
	serving(t, c)
	eventually(t, "two backoffs", func() bool { return len(clock.waits()) >= 2 })
	time.Sleep(50 * time.Millisecond)
	if got := clock.waits(); !slices.Equal(got, []time.Duration{time.Second, 2 * time.Second}) {
		t.Errorf("waits = %v, want [1s 2s]", got)
	}
	if !strings.Contains(out.String(), "asking the server for work failed") {
		t.Errorf("log = %q, want asking the server for work failed", out.String())
	}
}

// TestABackoffEndsAtTheStop: the real wait gives way to the stop (the first backoff is 1 s).
func TestABackoffEndsAtTheStop(t *testing.T) {
	c, s, _, _ := newClient(t)
	s.set(func(s *standIn) { s.pollFails = []int{500, 500, 500} })
	stop := serving(t, c)
	s.nextPoll(t)
	time.Sleep(50 * time.Millisecond)
	began := time.Now()
	stop()
	if took := time.Since(began); took > 900*time.Millisecond {
		t.Errorf("Serve took %v to stop during a backoff, want well under its 1 s", took)
	}
}

// TestAStopGivesUpTheLongPoll: the server holds a poll up to 25 s; a stop does not wait for it.
func TestAStopGivesUpTheLongPoll(t *testing.T) {
	c, s, _, _ := newClient(t)
	s.set(func(s *standIn) { s.pollWait = time.Minute })
	stop := serving(t, c)
	s.nextPoll(t)
	began := time.Now()
	stop()
	if took := time.Since(began); took > 2*time.Second {
		t.Errorf("Serve took %v to stop during a long poll", took)
	}
}

// TestRunningNamesTheJobsSortedAndFreeSlotsCount: the server offers again a job that is not in running.
func TestRunningNamesTheJobsSortedAndFreeSlotsCount(t *testing.T) {
	c, s, runner, _ := newClient(t)
	c.Slots = 3
	release := make(chan struct{})
	runner.run = func(ctx context.Context, job host.HostJob) (host.JobResult, error) {
		select {
		case <-release:
		case <-ctx.Done():
		}
		return host.JobResult{OK: true}, nil
	}
	s.offer(plainJob(jobB, "logs", "shop", 30))
	s.offer(plainJob(jobA, "logs", "blog", 30))
	serving(t, c)
	eventually(t, "both jobs running", func() bool { return len(runner.ran()) == 2 })
	for {
		poll := s.nextPoll(t)
		if poll.Running != nil && len(*poll.Running) == 2 {
			if !slices.Equal(*poll.Running, []string{jobA, jobB}) {
				t.Errorf("running = %v, want sorted %v", *poll.Running, []string{jobA, jobB})
			}
			if poll.FreeSlots != 1 {
				t.Errorf("free_slots = %d, want max(3-2, 1) = 1", poll.FreeSlots)
			}
			break
		}
	}
	close(release)
	s.nextReport(t)
	s.nextReport(t)
	for {
		poll := s.nextPoll(t)
		if poll.Running != nil && len(*poll.Running) == 0 {
			if poll.FreeSlots != 3 {
				t.Errorf("free_slots = %d with nothing running, want 3", poll.FreeSlots)
			}
			break
		}
	}
}

// TestFullSlotsWaitForAJobToEnd: with every slot busy the worker does not ask for more.
func TestFullSlotsWaitForAJobToEnd(t *testing.T) {
	c, s, runner, _ := newClient(t)
	c.Slots = 1
	release := make(chan struct{})
	runner.run = func(ctx context.Context, job host.HostJob) (host.JobResult, error) {
		<-release
		return host.JobResult{OK: true}, nil
	}
	s.offer(plainJob(jobA, "logs", "shop", 30))
	serving(t, c)
	eventually(t, "the job running", func() bool { return len(runner.ran()) == 1 })
	time.Sleep(150 * time.Millisecond)
	if n := len(s.seen(http.MethodPost, "/api/host/poll")); n != 1 {
		t.Errorf("%d polls while the only slot was busy, want 1", n)
	}
	close(release)
	s.nextReport(t)
	eventually(t, "a poll after the job", func() bool { return len(s.seen(http.MethodPost, "/api/host/poll")) >= 2 })
	var second host.PollRequest
	if err := json.Unmarshal(s.seen(http.MethodPost, "/api/host/poll")[1].Body, &second); err != nil {
		t.Fatal(err)
	}
	if second.FreeSlots != 1 || second.Running == nil || len(*second.Running) != 0 {
		t.Errorf("poll after the job = free %d running %v, want 1 and []", second.FreeSlots, second.Running)
	}
}
