package hostworker_test

// The worker's server connection (forge_hostworker/client.py): long poll, slots and running jobs, source,
// secrets, runner, uploads, results, backoff, the roles' loops and the mesh hook.
//
// Ported from tests/test_hostworker.py:
//   - test_the_client_runs_a_job_from_the_server        -> TestClientRunsAJobFromTheServer
//   - test_wrongly_sealed_secrets_fail_the_job_and_say_so -> TestWronglySealedSecretsFailTheJobAndSaySo
//   - test_the_command_line_needs_a_token_a_key_and_gvisor -> cmd/forge-hostworker/cmd_test.go
//   - test_plans_hold_names_not_values: left out here, ported by UW03 (wire/host/plans_test.go).
//   - test_sealed_secrets_open_only_with_the_hosts_key: left out here, ported by UW04 (crypto/sealed_test.go).
//   - the runner, Docker, check, backup and image tests: UW06.
// Ported from tests/test_host_join.py:
//   - test_the_worker_runs_only_the_loops_of_its_roles -> TestStorageNodeRunsNoAppsAndOnlyItsUsageLoop and
//     TestAppsHostReportsWhatItsAppsUse (the stand-in server replaces LiveServer)
//   - test_the_poll_answer_names_the_roles_and_an_old_answer_means_apps -> TestPollKeepsTheRoles (the
//     decoding itself is UW03's, wire/host/job_test.go)
//   - the join tests: join_test.go; the rest of the file (codes, rate limit, placement) is the server's.
// The other tests follow the port note, section 4 (backoff, running, 409, time limit, uploads, mesh).

import (
	"bytes"
	"context"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	fwcrypto "github.com/BigSkillIssue/Code-Agent/forge-web/go/crypto"
	"github.com/BigSkillIssue/Code-Agent/forge-web/go/hostworker"
	"github.com/BigSkillIssue/Code-Agent/forge-web/go/wire/host"
)

func TestNewClientDefaults(t *testing.T) {
	c := hostworker.NewClient(&hostworker.API{Server: "https://forge.example"}, [32]byte{}, newRunner(), t.TempDir())
	if c.Slots != 2 {
		t.Errorf("Slots = %d, want 2", c.Slots)
	}
	if c.UsageEvery != 300*time.Second {
		t.Errorf("UsageEvery = %v, want 300s (USAGE_EVERY_S)", c.UsageEvery)
	}
	if c.Mesh != nil || c.Devices {
		t.Errorf("Mesh = %v, Devices = %v, want neither", c.Mesh, c.Devices)
	}
}

func TestErrorTextsAreWordForWord(t *testing.T) {
	if hostworker.NotApps != "this host does not have the apps role, so it runs no apps" {
		t.Errorf("NotApps = %q", hostworker.NotApps)
	}
	if hostworker.NotStorage != "this host does not have the storage role, so it keeps no blobs" {
		t.Errorf("NotStorage = %q", hostworker.NotStorage)
	}
}

// TestClientRunsAJobFromTheServer ports test_the_client_runs_a_job_from_the_server: the source and the
// sealed secrets come over HTTP, the runner gets both, the result goes back, the secrets are fetched once.
func TestClientRunsAJobFromTheServer(t *testing.T) {
	c, s, runner, _ := newClient(t)
	source := []byte("\x1f\x8b a packed source")
	s.set(func(s *standIn) {
		s.sources[jobA] = source
		s.secrets[jobA] = []byte(`{"MAPS_KEY": "s3cr3t"}`)
	})
	s.offer(releaseJob(jobA))
	stop := serving(t, c)
	got := s.nextReport(t)
	stop()
	if got.ID != jobA || !got.Result.OK || got.Result.Release != 1 {
		t.Fatalf("report = %s for %s, want ok with release 1 for %s", got.Raw, got.ID, jobA)
	}
	if n := len(s.seen(http.MethodGet, "/api/host/jobs/"+jobA+"/secrets")); n != 1 {
		t.Errorf("secrets fetched %d times, want 1", n)
	}
	ran := runner.ran()
	if len(ran) != 1 || ran[0].ID != jobA || ran[0].Kind != host.Release {
		t.Fatalf("runner ran %v, want the release", ran)
	}
	if want := map[string]string{"MAPS_KEY": "s3cr3t"}; !reflect.DeepEqual(runner.values[jobA], want) {
		t.Errorf("runner values = %v, want %v", runner.values[jobA], want)
	}
	if !bytes.Equal(runner.sources[jobA], source) {
		t.Errorf("runner source = %q, want %q", runner.sources[jobA], source)
	}
	path := runner.paths[jobA]
	if filepath.Base(path) != "source.tar.gz" || !strings.HasPrefix(filepath.Base(filepath.Dir(path)), "forge-host-") {
		t.Errorf("source path = %q, want forge-host-*/source.tar.gz", path)
	}
	if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("the source %s is still there after the job (err %v)", path, err)
	}
	for _, r := range s.all() {
		if r.Header.Get("Authorization") != "Bearer "+testToken {
			t.Errorf("%s %s: Authorization = %q", r.Method, r.Path, r.Header.Get("Authorization"))
		}
		if r.Header.Get("X-Forge-Host-Worker") != testVersion {
			t.Errorf("%s %s: X-Forge-Host-Worker = %q", r.Method, r.Path, r.Header.Get("X-Forge-Host-Worker"))
		}
	}
	report := s.seen(http.MethodPost, "/api/host/jobs/"+jobA+"/result")
	if len(report) != 1 || !strings.HasPrefix(report[0].Header.Get("Content-Type"), "application/json") {
		t.Errorf("result requests = %d, Content-Type %v; want one JSON request", len(report), report)
	}
}

// TestWronglySealedSecretsFailTheJobAndSaySo ports test_wrongly_sealed_secrets_fail_the_job_and_say_so.
func TestWronglySealedSecretsFailTheJobAndSaySo(t *testing.T) {
	c, s, runner, _ := newClient(t)
	other := newKey(t)
	s.set(func(s *standIn) {
		s.hostKey = other // the server sealed them to another host
		s.secrets[jobA] = []byte(`{}`)
		s.sources[jobA] = []byte("source")
	})
	_, err := c.Secrets(context.Background(), jobA)
	if !errors.Is(err, fwcrypto.ErrSealed) {
		t.Fatalf("Secrets = %v, want crypto.ErrSealed", err)
	}
	s.offer(releaseJob(jobA))
	serving(t, c)
	got := s.nextReport(t)
	if got.Result.OK || !strings.HasPrefix(got.Result.Error, "the host could not run the job: ") {
		t.Errorf("report = %s, want the host could not run the job", got.Raw)
	}
	if len(runner.ran()) != 0 {
		t.Errorf("the runner ran %v without its secrets", runner.ran())
	}
}

func TestSecretsMustBeNamesAndValues(t *testing.T) {
	for _, plain := range []string{`["MAPS_KEY"]`, `{"MAPS_KEY": 1}`, `"s3cr3t"`, `{"A": null}`} {
		c, s, _, _ := newClient(t)
		s.set(func(s *standIn) { s.secrets[jobA] = []byte(plain) })
		_, err := c.Secrets(context.Background(), jobA)
		if err == nil || err.Error() != "the secrets are not names and values" {
			t.Errorf("Secrets of %s = %v, want the secrets are not names and values", plain, err)
		}
	}
	c, s, _, _ := newClient(t)
	s.set(func(s *standIn) { s.secrets[jobA] = []byte(`{"MAPS_KEY": "s3cr3t", "EMPTY": ""}`) })
	values, err := c.Secrets(context.Background(), jobA)
	if want := map[string]string{"MAPS_KEY": "s3cr3t", "EMPTY": ""}; err != nil || !reflect.DeepEqual(values, want) {
		t.Errorf("Secrets = %v, %v; want %v", values, err, want)
	}
	if _, err := c.Secrets(context.Background(), jobB); err == nil {
		t.Errorf("Secrets of a job the server refuses (409) = nil, want an error")
	}
}

func TestAResultTheServerNoLongerWaitsForIsNoFailure(t *testing.T) {
	c, s, _, out := newClient(t)
	s.set(func(s *standIn) { s.results[jobA] = http.StatusConflict })
	s.offer(plainJob(jobA, "logs", "shop", 30))
	serving(t, c)
	s.nextReport(t)
	polls := len(s.seen(http.MethodPost, "/api/host/poll"))
	eventually(t, "polling on", func() bool { return len(s.seen(http.MethodPost, "/api/host/poll")) > polls })
	if err := c.Report(context.Background(), jobA, host.JobResult{OK: true}); err != nil {
		t.Errorf("Report answered 409 = %v, want nil (only a warning)", err)
	}
	if !strings.Contains(out.String(), "no longer waits for job") {
		t.Errorf("log = %q, want the server no longer waits for job", out.String())
	}
	s.set(func(s *standIn) { s.results[jobB] = http.StatusInternalServerError })
	if err := c.Report(context.Background(), jobB, host.JobResult{OK: true}); err == nil {
		t.Errorf("Report answered 500 = nil, want an error")
	}
}

func TestAJobOverItsTimeLimitFails(t *testing.T) {
	c, s, runner, _ := newClient(t)
	runner.run = func(ctx context.Context, job host.HostJob) (host.JobResult, error) {
		<-ctx.Done()
		return host.JobResult{}, ctx.Err()
	}
	s.offer(plainJob(jobA, "logs", "shop", 0.05))
	serving(t, c)
	got := s.nextReport(t)
	if got.Result.OK || got.Result.Error != "the job took longer than its time limit" {
		t.Errorf("report = %s, want the job took longer than its time limit", got.Raw)
	}
}

// M2: a release that got healthy is switched to even when its time is over; the server must hear that it is live.
func TestAJobThatWasFinishedAfterItsTimeLimitIsReportedAsItIs(t *testing.T) {
	c, s, runner, _ := newClient(t)
	runner.run = func(ctx context.Context, _ host.HostJob) (host.JobResult, error) {
		<-ctx.Done()
		return host.JobResult{OK: true, Release: 7}, nil
	}
	s.offer(plainJob(jobA, "rollback", "shop", 0.05))
	serving(t, c)
	if got := s.nextReport(t); !got.Result.OK || got.Result.Release != 7 || got.Result.Error != "" {
		t.Errorf("report = %s, want ok and release 7", got.Raw)
	}
}

func TestEveryJobGetsAnAnswer(t *testing.T) {
	t.Run("runner error", func(t *testing.T) {
		c, s, runner, _ := newClient(t)
		runner.run = func(context.Context, host.HostJob) (host.JobResult, error) {
			return host.JobResult{}, errors.New("boom")
		}
		s.offer(plainJob(jobA, "logs", "shop", 30))
		serving(t, c)
		if got := s.nextReport(t); got.Result.OK || got.Result.Error != "the host could not run the job: boom" {
			t.Errorf("report = %s, want the host could not run the job: boom", got.Raw)
		}
	})
	t.Run("source refused", func(t *testing.T) {
		c, s, runner, _ := newClient(t)
		s.set(func(s *standIn) { s.secrets[jobA] = []byte(`{}`) }) // but no source: 409
		s.offer(releaseJob(jobA))
		serving(t, c)
		got := s.nextReport(t)
		if got.Result.OK || !strings.HasPrefix(got.Result.Error, "the host could not run the job: ") {
			t.Errorf("report = %s, want the host could not run the job", got.Raw)
		}
		if len(runner.ran()) != 0 {
			t.Errorf("the runner ran without a source")
		}
	})
	t.Run("a long error still fits the result", func(t *testing.T) {
		c, s, runner, _ := newClient(t)
		runner.run = func(context.Context, host.HostJob) (host.JobResult, error) {
			return host.JobResult{}, errors.New(strings.Repeat("e", 5000))
		}
		s.offer(plainJob(jobA, "logs", "shop", 30))
		serving(t, c) // the stand-in refuses (422) a result whose error is over 2000 characters
		got := s.nextReport(t)
		if got.Result.OK || !strings.HasPrefix(got.Result.Error, "the host could not run the job: eee") ||
			len([]rune(got.Result.Error)) > 2000 {
			t.Errorf("report error has %d characters, want the start of it, at most 2000", len(got.Result.Error))
		}
	})
}

// TestUploadsLeaveNothingOnTheHost: an archive job's backup and an android job's bundle go to Forge Web from
// <data>/outgoing and are removed afterwards.
func TestUploadsLeaveNothingOnTheHost(t *testing.T) {
	cases := []struct{ name, job, file, route string }{
		{"archive", plainJob(jobA, "archive", "shop", 30), jobA + ".fbk", "archive"},
		{"android", androidJob(jobA), jobA + ".aab", "artifact"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			c, s, runner, _ := newClient(t)
			made := filepath.Join(c.DataDir, "outgoing", tc.file)
			payload := []byte("FBK1 sealed bytes of " + tc.name)
			runner.run = func(context.Context, host.HostJob) (host.JobResult, error) {
				if err := os.MkdirAll(filepath.Dir(made), 0o700); err != nil {
					return host.JobResult{}, err
				}
				return host.JobResult{OK: true}, os.WriteFile(made, payload, 0o600)
			}
			s.set(func(s *standIn) {
				s.sources[jobA] = []byte("source")
				s.secrets[jobA] = []byte(`{"FORGE_BACKUP_KEY": "k"}`)
			})
			s.offer(tc.job)
			serving(t, c)
			if got := s.nextReport(t); !got.Result.OK {
				t.Fatalf("report = %s, want ok", got.Raw)
			}
			sent := s.seen(http.MethodPost, "/api/host/jobs/"+jobA+"/"+tc.route)
			if len(sent) != 1 || !bytes.Equal(sent[0].Body, payload) {
				t.Fatalf("uploads to %s = %d, want one with the file", tc.route, len(sent))
			}
			if ct := sent[0].Header.Get("Content-Type"); ct != "application/octet-stream" {
				t.Errorf("Content-Type = %q, want application/octet-stream", ct)
			}
			if _, err := os.Stat(made); !errors.Is(err, os.ErrNotExist) {
				t.Errorf("%s is still on the host (err %v)", made, err)
			}
		})
	}
}

func TestARefusedUploadFailsTheJobAndRemovesTheFile(t *testing.T) {
	c, s, runner, _ := newClient(t)
	made := filepath.Join(c.DataDir, "outgoing", jobA+".fbk")
	runner.run = func(context.Context, host.HostJob) (host.JobResult, error) {
		_ = os.MkdirAll(filepath.Dir(made), 0o700)
		return host.JobResult{OK: true}, os.WriteFile(made, []byte("too big"), 0o600)
	}
	s.set(func(s *standIn) {
		s.secrets[jobA] = []byte(`{}`)
		s.uploadErr = http.StatusRequestEntityTooLarge
	})
	s.offer(plainJob(jobA, "archive", "shop", 30))
	serving(t, c)
	if got := s.nextReport(t); got.Result.OK || !strings.HasPrefix(got.Result.Error, "the host could not run the job: ") {
		t.Errorf("report = %s, want the host could not run the job", got.Raw)
	}
	if _, err := os.Stat(made); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("%s is still on the host (err %v)", made, err)
	}
}

func TestAFailedJobUploadsNothing(t *testing.T) {
	c, s, runner, _ := newClient(t)
	runner.run = func(context.Context, host.HostJob) (host.JobResult, error) {
		return host.JobResult{OK: false, Error: "the dump failed"}, nil
	}
	s.set(func(s *standIn) { s.secrets[jobA] = []byte(`{}`) })
	s.offer(plainJob(jobA, "archive", "shop", 30))
	serving(t, c)
	if got := s.nextReport(t); got.Result.OK || got.Result.Error != "the dump failed" {
		t.Errorf("report = %s, want the runner's own failure", got.Raw)
	}
	if n := len(s.seen(http.MethodPost, "/api/host/jobs/"+jobA+"/archive")); n != 0 {
		t.Errorf("%d uploads after a failed job, want none", n)
	}
}

// TestTheStopEndsRunningJobs: Serve cancels its jobs and waits for them (the server offers them again).
func TestTheStopEndsRunningJobs(t *testing.T) {
	c, s, runner, _ := newClient(t)
	var ended sync.WaitGroup
	ended.Add(1)
	var sawStop bool
	runner.run = func(ctx context.Context, job host.HostJob) (host.JobResult, error) {
		defer ended.Done()
		<-ctx.Done()
		sawStop = true
		return host.JobResult{}, ctx.Err()
	}
	s.offer(plainJob(jobA, "logs", "shop", 600))
	stop := serving(t, c)
	eventually(t, "the job running", func() bool { return len(runner.ran()) == 1 })
	stop()
	ended.Wait()
	if !sawStop {
		t.Errorf("the job did not see the stop")
	}
}

// TestPlaceholderRunnerAnswersEveryAppsJob: UW05's program has no runner yet; the server still hears back.
func TestPlaceholderRunnerAnswersEveryAppsJob(t *testing.T) {
	key := newKey(t)
	s := newStandIn(t, key)
	c := hostworker.NewClient(s.api(), key, hostworker.PlaceholderRunner{}, t.TempDir())
	c.Log = (&logs{}).logger()
	c.Sleep = (&recordingSleep{every: c.UsageEvery}).sleep
	s.offer(plainJob(jobA, "stop", "shop", 30))
	serving(t, c)
	got := s.nextReport(t)
	if got.Result.OK || got.Result.Error != "the host could not run the job: this host worker cannot run apps yet" {
		t.Errorf("report = %s, want the placeholder's answer", got.Raw)
	}
}
