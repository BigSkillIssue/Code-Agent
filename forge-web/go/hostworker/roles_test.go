package hostworker_test

// The loops of the host's roles (client.py: role_loops, report_usage, storage_usage), the mesh hook and the
// blob jobs a storage node runs. See client_test.go for the port list.

import (
	"bytes"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/BigSkillIssue/Code-Agent/forge-web/go/hostworker"
	"github.com/BigSkillIssue/Code-Agent/forge-web/go/wire/host"
)

// TestStorageNodeRunsNoAppsAndOnlyItsUsageLoop ports the storage half of
// test_the_worker_runs_only_the_loops_of_its_roles: an app's job is refused, the runner never measures, and
// the node reports the room it has for blobs.
func TestStorageNodeRunsNoAppsAndOnlyItsUsageLoop(t *testing.T) {
	c, s, runner, _ := newClient(t)
	c.UsageEvery = 10 * time.Millisecond
	c.Blobs.KeepFree = 0.10
	c.Blobs.Disk = fixedDisk(5e9, 10e9) // 5 GB free, 1 GB of it stays free
	s.set(func(s *standIn) { s.roles = []string{"storage"} })
	s.offer(plainJob(jobA, "logs", "shop", 30))
	serving(t, c)
	got := s.nextReport(t)
	if got.Result.OK || got.Result.Error != hostworker.NotApps {
		t.Errorf("report = %s, want %q", got.Raw, hostworker.NotApps)
	}
	usage := s.nextMetrics(t)
	if len(usage.Apps) != 0 || usage.DiskFreeGB != 4 {
		t.Errorf("usage = %+v, want no apps and 4 GB for blobs", usage)
	}
	metrics := s.seen(http.MethodPost, "/api/host/metrics")
	if !bytes.Contains(metrics[0].Body, []byte(`"apps":[]`)) {
		t.Errorf("metrics body = %s, want apps as an empty list", metrics[0].Body)
	}
	if !reflect.DeepEqual(c.Roles(), []host.Role{host.RoleStorage}) {
		t.Errorf("Roles = %v, want [storage]", c.Roles())
	}
	if runner.usages() != 0 || len(runner.ran()) != 0 {
		t.Errorf("the runner measured %d times and ran %v on a storage node", runner.usages(), runner.ran())
	}
}

// TestAppsHostReportsWhatItsAppsUse ports the apps half of test_the_worker_runs_only_the_loops_of_its_roles.
func TestAppsHostReportsWhatItsAppsUse(t *testing.T) {
	c, s, runner, _ := newClient(t)
	c.UsageEvery = 10 * time.Millisecond
	s.set(func(s *standIn) { s.roles = nil }) // a server from before roles: an apps host
	serving(t, c)
	first, second := s.nextMetrics(t), s.nextMetrics(t)
	for _, usage := range []host.HostUsage{first, second} {
		if len(usage.Apps) != 1 || usage.Apps[0].App != "shop" || usage.DiskFreeGB != 100 {
			t.Errorf("usage = %+v, want the runner's", usage)
		}
	}
	if !reflect.DeepEqual(c.Roles(), []host.Role{host.RoleApps}) {
		t.Errorf("Roles = %v, want [apps]", c.Roles())
	}
	if runner.usages() < 2 {
		t.Errorf("runner measured %d times, want every UsageEvery", runner.usages())
	}
}

func TestUsageTroubleIsOnlyLogged(t *testing.T) {
	c, s, runner, out := newClient(t)
	c.UsageEvery = 10 * time.Millisecond
	runner.usage = func(n int) (host.HostUsage, error) {
		if n == 1 {
			return host.HostUsage{}, errors.New("docker is away")
		}
		return host.HostUsage{DiskFreeGB: 7}, nil
	}
	serving(t, c)
	if usage := s.nextMetrics(t); usage.DiskFreeGB != 7 {
		t.Errorf("usage = %+v, want the second measurement", usage)
	}
	if !strings.Contains(out.String(), "reporting what the apps use failed") {
		t.Errorf("log = %q, want reporting what the apps use failed", out.String())
	}
}

// TestTheRoleLoopsStartOnce: the loops start with the first answer that names roles, not with every poll.
func TestTheRoleLoopsStartOnce(t *testing.T) {
	c, s, runner, _ := newClient(t)
	clock := &recordingSleep{every: time.Hour}
	c.UsageEvery, c.Sleep = time.Hour, clock.sleep
	serving(t, c)
	eventually(t, "five polls", func() bool { return len(s.seen(http.MethodPost, "/api/host/poll")) >= 5 })
	if n := runner.usages(); n != 1 {
		t.Errorf("runner measured %d times over five polls, want 1 (one usage loop)", n)
	}
}

func TestRolesWithNothingToRunAndDevicesWithoutApps(t *testing.T) {
	c, s, runner, out := newClient(t)
	c.Devices = true
	c.UsageEvery = 10 * time.Millisecond
	s.set(func(s *standIn) { s.roles = []string{"db", "ai"} })
	s.offer(plainJob(jobA, "logs", "shop", 30))
	serving(t, c)
	if got := s.nextReport(t); got.Result.Error != hostworker.NotApps {
		t.Errorf("report = %s, want %q", got.Raw, hostworker.NotApps)
	}
	time.Sleep(50 * time.Millisecond)
	if n := len(s.seen(http.MethodPost, "/api/host/metrics")); n != 0 || runner.usages() != 0 {
		t.Errorf("%d usage reports from a db/ai host, want none", n)
	}
	log := out.String()
	if !strings.Contains(log, "have nothing to run yet") {
		t.Errorf("log = %q, want the roles that have nothing to run yet", log)
	}
	if !strings.Contains(log, "--devices needs the apps role; no emulators run on this host") {
		t.Errorf("log = %q, want --devices needs the apps role", log)
	}
}

// TestTheMeshIsSyncedBeforeAJobStarts: every role is in the network; the mesh follows the answer's revision.
func TestTheMeshIsSyncedBeforeAJobStarts(t *testing.T) {
	c, s, runner, _ := newClient(t)
	events := &eventLog{}
	mesh := &fakeMesh{events: events}
	runner.events = events
	c.Mesh = mesh
	s.set(func(s *standIn) { s.revision = 7 })
	s.offer(plainJob(jobA, "logs", "shop", 30))
	serving(t, c)
	s.nextReport(t)
	got := events.list()
	mesh.mu.Lock()
	apis := append([]*hostworker.API(nil), mesh.apis...)
	mesh.mu.Unlock()
	run := slices.Index(got, "run "+jobA)
	if run < 1 || got[run-1] != "sync 7" {
		t.Errorf("events = %v, want sync 7 right before the job runs", got)
	}
	if len(apis) == 0 || apis[0] == nil || apis[0].Token != testToken {
		t.Errorf("the mesh got no API to reach the server")
	}
}

func TestNotStorageAndBlobJobsOfAStorageNode(t *testing.T) {
	data := []byte("sealed snapshot bytes")
	ref := host.BlobRef{ID: jobC, Owner: "p-1", Size: int64(len(data)), SHA256: sha256Hex(data)}
	t.Run("no storage role", func(t *testing.T) {
		c, s, _, _ := newClient(t)
		s.offer(blobJob(jobA, "blob_put", ref, 30))
		serving(t, c)
		if got := s.nextReport(t); got.Result.OK || got.Result.Error != hostworker.NotStorage {
			t.Errorf("report = %s, want %q", got.Raw, hostworker.NotStorage)
		}
	})
	t.Run("kept and sent back", func(t *testing.T) {
		c, s, _, _ := newClient(t)
		s.set(func(s *standIn) {
			s.roles = []string{"storage"}
			s.blobs[jobC] = data
			s.wanted[jobC] = true
		})
		s.offer(blobJob(jobA, "blob_put", ref, 30))
		serving(t, c)
		if got := s.nextReport(t); !got.Result.OK {
			t.Fatalf("put report = %s, want ok", got.Raw)
		}
		kept := filepath.Join(c.Blobs.Root, "p-1", jobC)
		if got, err := os.ReadFile(kept); err != nil || !bytes.Equal(got, data) {
			t.Fatalf("kept blob = %q, %v", got, err)
		}
		assertMode(t, kept, 0o600)
		s.offer(blobJob(jobB, "blob_get", ref, 30))
		if got := s.nextReport(t); !got.Result.OK {
			t.Fatalf("get report = %s, want ok", got.Raw)
		}
		s.mu.Lock()
		back := s.received[jobC]
		s.mu.Unlock()
		if !bytes.Equal(back, data) {
			t.Errorf("sent back %q, want %q", back, data)
		}
	})
	t.Run("not handed over", func(t *testing.T) {
		c, s, _, _ := newClient(t)
		s.set(func(s *standIn) { s.roles = []string{"storage"} }) // GET answers 409
		s.offer(blobJob(jobA, "blob_put", ref, 30))
		serving(t, c)
		if got := s.nextReport(t); got.Result.OK || !strings.HasPrefix(got.Result.Error, "the node could not run the job: ") {
			t.Errorf("report = %s, want the node could not run the job", got.Raw)
		}
	})
	t.Run("time limit", func(t *testing.T) {
		c, s, _, _ := newClient(t)
		s.set(func(s *standIn) { s.roles = []string{"storage"} })
		s.handle(http.MethodGet+" /api/host/blob/"+jobC, func(w http.ResponseWriter, r *http.Request) {
			<-r.Context().Done()
		})
		s.offer(blobJob(jobA, "blob_put", ref, 0.05))
		serving(t, c)
		if got := s.nextReport(t); got.Result.OK || got.Result.Error != "the job took longer than its time limit" {
			t.Errorf("report = %s, want the job took longer than its time limit", got.Raw)
		}
	})
}
