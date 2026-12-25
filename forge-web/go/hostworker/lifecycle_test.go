package hostworker_test

// What an admin does with a running app (lifecycle.py, runner.stop): stop, start, logs, the app's own
// domains, deleting it; and which jobs make the edge reload (CHANGES_WHAT_RUNS).
//
// Ported from tests/test_hosting_gdpr.py:
//   - test_deleting_leaves_nothing_of_the_app_on_its_host -> TestDeletingLeavesNothingOfTheAppOnItsHost
// Ported from tests/test_domains.py, the host's part (the edge and Caddy are UW07):
//   - test_only_a_verified_domain_gets_a_certificate_and_the_legal_pages -> TestTheDomainsJobKeepsTheAppsOwnDomains
//     (the runner writes domains.json and the edge is told; what the edge does with it is UW07's)
//   - test_the_edge_forgets_the_certificate_of_a_deleted_app: left out, Caddy's certificates are UW07.
// Stop, start and logs follow runner.py and lifecycle.py (no Python test of their own).

import (
	"context"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/BigSkillIssue/Code-Agent/forge-web/go/hostworker"
	"github.com/BigSkillIssue/Code-Agent/forge-web/go/wire/host"
)

// changes counts the runner's OnChange calls.
type changes struct {
	mu sync.Mutex
	n  int
}

func (c *changes) hook(context.Context) { c.mu.Lock(); c.n++; c.mu.Unlock() }
func (c *changes) count() int           { c.mu.Lock(); defer c.mu.Unlock(); return c.n }

func TestDeletingLeavesNothingOfTheAppOnItsHost(t *testing.T) {
	dir := t.TempDir()
	d := newDockerStandIn()
	r := runnerFor(dir, d)
	files := func(p *host.DeployPlan) { p.StorageGB = 1 }
	for _, env := range []host.Environment{host.Staging, host.Production} {
		made := mustRun(t, r, envJob(host.Release, "shop", env, 1, files), tarball(t, filepath.Join(dir, string(env)+".tgz"), nil), nil)
		if !made.OK {
			t.Fatalf("release in %s = %+v", env, made)
		}
	}
	d.mu.Lock()
	d.volumes["forge-shop-staging-db-data"], d.volumes["forge-shop-production-db-data"] = true, true
	d.mu.Unlock()
	var seen changes
	r.OnChange = seen.hook
	del := envJob(host.Delete, "shop", host.Staging, 0, nil)
	del.ID = jobC
	deleted := mustRun(t, r, del, "", nil)
	if !deleted.OK {
		t.Fatalf("delete = %+v", deleted)
	}
	for _, name := range d.containerNames() {
		if strings.HasPrefix(name, "forge-shop-staging-") {
			t.Errorf("%s is left", name)
		}
	}
	if d.hasNetwork("forge-shop-staging") {
		t.Errorf("the network is left")
	}
	for _, v := range d.volumeNames() {
		if strings.HasPrefix(v, "forge-shop-staging-") {
			t.Errorf("the volume %s is left", v)
		}
	}
	if _, err := os.Stat(r.Folder("shop", host.Staging)); err == nil || seen.count() != 1 {
		t.Errorf("the folder is left (%v) or the edge was told %d times, want once", err, seen.count())
	}
	if _, ok := d.container("forge-shop-production-db"); !ok || !d.hasNetwork("forge-shop-production") {
		t.Errorf("production of the same app was touched")
	}
	vols := d.volumeNames()
	if !slices.Contains(vols, "forge-shop-production-files") || !slices.Contains(vols, "forge-shop-production-db-data") {
		t.Errorf("production's volumes = %v", vols)
	}
	if s := mustState(t, r, host.Production); !intIs(s.Live, 1) {
		t.Errorf("production's state = %+v", s)
	}
	if again := mustRun(t, r, del, "", nil); !again.OK {
		t.Errorf("deleting again = %+v, want ok (nothing left to delete is fine)", again)
	}
}

func TestDeleteSaysWhatItRuns(t *testing.T) {
	dir := t.TempDir()
	d := newDockerStandIn()
	r := runnerFor(dir, d)
	mustRun(t, r, deployJob(1, nil), tarball(t, filepath.Join(dir, "s.tgz"), nil), nil)
	mustRun(t, r, shopJob(host.Delete, 0, nil), "", nil)
	list := []string{"ps", "-a", "-q", "--filter", "label=forge.app=shop", "--filter", "label=forge.env=staging"}
	for _, call := range [][]string{
		list,
		{"rm", "-f", "forge-shop-staging-api-r1", "forge-shop-staging-web-r1", shopDB},
		{"network", "rm", "forge-shop-staging"},
		{"volume", "rm", "-f", "forge-shop-staging-files", "forge-shop-staging-db-data"},
		{"volume", "inspect", "forge-shop-staging-files"},
	} {
		if !d.called(call...) {
			t.Errorf("no docker %q", call)
		}
	}
	d.hook = func(_ context.Context, args []string) (hostworker.DockerResult, error, bool) {
		if slices.Equal(args, []string{"volume", "inspect", "forge-shop-staging-files"}) {
			return res(0, "[{}]", ""), nil, true // the volume is still in use
		}
		return hostworker.DockerResult{}, nil, false
	}
	stuck := mustRun(t, r, shopJob(host.Delete, 0, nil), "", nil)
	if stuck.OK || stuck.Error != "parts of the app could not be removed" {
		t.Errorf("a volume that stays = %+v", stuck)
	}
}

func TestTheDomainsJobKeepsTheAppsOwnDomains(t *testing.T) {
	dir := t.TempDir()
	d := newDockerStandIn()
	r := runnerFor(dir, d)
	var seen changes
	r.OnChange = seen.hook
	job := shopJob(host.Domains, 0, nil)
	job.Domains = []string{"shop.example.org", "a.example.org", "shop.example.org"}
	if res := mustRun(t, r, job, "", nil); !res.OK {
		t.Fatalf("domains = %+v", res)
	}
	folder := r.Folder("shop", host.Staging)
	if got := hostworker.SavedDomains(folder); !slices.Equal(got, []string{"a.example.org", "shop.example.org"}) {
		t.Errorf("saved domains = %q, want sorted and once each", got)
	}
	if seen.count() != 1 {
		t.Errorf("the edge was told %d times, want once", seen.count())
	}
	job.Domains = nil // given up
	if res := mustRun(t, r, job, "", nil); !res.OK {
		t.Fatalf("domains given up = %+v", res)
	}
	if got := hostworker.SavedDomains(folder); got == nil || len(got) != 0 {
		t.Errorf("saved domains after giving them up = %#v, want []", got)
	}
	for _, c := range d.callsOf("") {
		if c[0] != "info" {
			t.Errorf("a domains job ran docker %q", c)
		}
	}
}

func TestSavedDomainsReadsOnlyStrings(t *testing.T) {
	folder := t.TempDir()
	if got := hostworker.SavedDomains(filepath.Join(folder, "missing")); got == nil || len(got) != 0 {
		t.Errorf("no file = %#v, want []", got)
	}
	for text, want := range map[string][]string{
		`["a.example.org", "b.example.org"]`:          {"a.example.org", "b.example.org"}, // as Python's json.dumps wrote it
		`["a.example.org", 3, null, "b.example.org"]`: {"a.example.org", "b.example.org"},
		`not json`: {},
		``:         {},
	} {
		if err := os.WriteFile(filepath.Join(folder, "domains.json"), []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
		if got := hostworker.SavedDomains(folder); got == nil || !slices.Equal(got, want) {
			t.Errorf("SavedDomains of %q = %#v, want %q", text, got, want)
		}
	}
}

func TestStopStopsTheAppButNotItsDatabase(t *testing.T) {
	dir := t.TempDir()
	d := newDockerStandIn()
	r := runnerFor(dir, d)
	empty := mustRun(t, r, shopJob(host.Stop, 0, nil), "", nil)
	if !empty.OK || empty.Release != 0 || len(d.callsOf("stop")) != 0 {
		t.Errorf("stopping nothing = %+v, stops %q", empty, d.callsOf("stop"))
	}
	mustRun(t, r, deployJob(1, nil), tarball(t, filepath.Join(dir, "s.tgz"), nil), nil)
	stopped := mustRun(t, r, shopJob(host.Stop, 0, nil), "", nil)
	if !stopped.OK || stopped.Release != 1 {
		t.Errorf("stop = %+v", stopped)
	}
	if !d.called("ps", "-q", "--filter", "label=forge.app=shop", "--filter", "label=forge.env=staging") ||
		!d.called("stop", "forge-shop-staging-api-r1", "forge-shop-staging-web-r1") {
		t.Errorf("calls = %q", d.callsOf(""))
	}
	if d.running("forge-shop-staging-api-r1") || !d.running(shopDB) {
		t.Errorf("after stop the services must be stopped and the database run")
	}
}

func TestStartStartsTheLiveReleaseAgain(t *testing.T) {
	dir := t.TempDir()
	d := newDockerStandIn()
	r := runnerFor(dir, d)
	none := mustRun(t, r, shopJob(host.Start, 0, nil), "", nil)
	if none.OK || none.Error != "the app has no live release on this host" {
		t.Errorf("start without a release = %+v", none)
	}
	mustRun(t, r, deployJob(1, nil), tarball(t, filepath.Join(dir, "s.tgz"), nil), nil)
	mustRun(t, r, shopJob(host.Stop, 0, nil), "", nil)
	started := mustRun(t, r, shopJob(host.Start, 0, nil), "", nil)
	if !started.OK || started.Release != 1 || !d.running("forge-shop-staging-api-r1") || !d.running("forge-shop-staging-web-r1") {
		t.Errorf("start = %+v", started)
	}
	list := []string{"ps", "-a", "--format", "{{.Names}}", "--filter", "label=forge.app=shop",
		"--filter", "label=forge.env=staging", "--filter", "label=forge.release=1"}
	if !d.called(list...) || !d.called("start", "forge-shop-staging-api-r1", "forge-shop-staging-web-r1") {
		t.Errorf("calls = %q", d.callsOf(""))
	}
	d.hook = func(_ context.Context, args []string) (hostworker.DockerResult, error, bool) {
		if args[0] == "start" {
			return res(1, "", "Error: cannot start container\n"), nil, true
		}
		return hostworker.DockerResult{}, nil, false
	}
	failed := mustRun(t, r, shopJob(host.Start, 0, nil), "", nil)
	if failed.OK || failed.Release != 1 || failed.Error != "the app could not start" || failed.LogTail != "Error: cannot start container" {
		t.Errorf("a start that fails = %+v", failed)
	}
}

func TestLogsShowTheEndOfEachLiveService(t *testing.T) {
	dir := t.TempDir()
	d := newDockerStandIn()
	r := runnerFor(dir, d)
	none := mustRun(t, r, shopJob(host.Logs, 0, nil), "", nil)
	if none.OK || none.Error != "the app has no live release on this host" || none.LogTail != "" || none.Release != 0 {
		t.Errorf("logs without a release = %+v", none)
	}
	mustRun(t, r, deployJob(1, nil), tarball(t, filepath.Join(dir, "s.tgz"), nil), nil)
	d.logs["forge-shop-staging-api-r1"] = strings.Repeat("a", 7000) + "\n"
	d.logs["forge-shop-staging-web-r1"] = "web ok\n"
	got := mustRun(t, r, shopJob(host.Logs, 0, nil), "", nil)
	want := "--- forge-shop-staging-api-r1\n" + strings.Repeat("a", 6000) + "\n--- forge-shop-staging-web-r1\nweb ok"
	if !got.OK || got.Release != 1 || got.Error != "" || got.LogTail != want {
		t.Errorf("logs = ok %v, release %d, error %q, %d characters; want the last 6000 of each", got.OK, got.Release, got.Error, len(got.LogTail))
	}
	if !d.called("logs", "--tail", "200", "forge-shop-staging-api-r1") {
		t.Errorf("logs calls = %q", d.callsOf("logs"))
	}

	// Four services of 6000 characters each: the whole is cut to its last 20 000.
	d.mu.Lock()
	for _, s := range []string{"c", "d"} {
		name := "forge-shop-staging-" + s + "-r1"
		d.containers[name] = &standInContainer{running: true, labels: map[string]string{
			"forge.app": "shop", "forge.env": "staging", "forge.release": "1"}}
		d.order = append(d.order, name)
		d.logs[name] = strings.Repeat(s, 6000)
	}
	d.logs["forge-shop-staging-web-r1"] = strings.Repeat("w", 6000)
	d.mu.Unlock()
	long := mustRun(t, r, shopJob(host.Logs, 0, nil), "", nil)
	var parts []string
	for _, s := range []string{"api", "web", "c", "d"} {
		fill := map[string]string{"api": "a", "web": "w"}[s]
		if fill == "" {
			fill = s
		}
		parts = append(parts, "--- forge-shop-staging-"+s+"-r1\n"+strings.Repeat(fill, 6000))
	}
	whole := strings.Join(parts, "\n")
	if long.LogTail != whole[len(whole)-20000:] {
		t.Errorf("logs of four services = %d characters, want the last 20000 of %d", len(long.LogTail), len(whole))
	}
}

func TestOnlyChangesOfWhatRunsTellTheEdge(t *testing.T) {
	dir := t.TempDir()
	d := newDockerStandIn()
	r := runnerFor(dir, d)
	var seen changes
	r.OnChange = seen.hook
	source := tarball(t, filepath.Join(dir, "s.tgz"), nil)
	steps := []struct {
		job    host.HostJob
		source string
		told   bool
	}{
		{shopJob(host.Migrate, 1, nil), source, false},
		{deployJob(1, nil), source, true},
		{shopJob(host.Backup, 0, nil), "", false},
		{shopJob(host.Logs, 0, nil), "", false},
		{shopJob(host.Rollback, 0, nil), "", false}, // fails: no previous release
		{deployJob(2, nil), source, true},
		{shopJob(host.Rollback, 0, nil), "", true},
		{shopJob(host.Stop, 0, nil), "", true},
		{shopJob(host.Start, 0, nil), "", true},
		{shopJob(host.Domains, 0, nil), "", true},
		{shopJob(host.Delete, 0, nil), "", true},
		{shopJob(host.Start, 0, nil), "", false}, // fails: deleted
	}
	for i, step := range steps {
		before := seen.count()
		result := mustRun(t, r, step.job, step.source, nil)
		if told := seen.count() > before; told != step.told {
			t.Errorf("step %d (%s, ok %v): edge told = %v, want %v", i, step.job.Kind, result.OK, told, step.told)
		}
	}
	if !reflect.DeepEqual(seen.count(), 7) {
		t.Errorf("the edge was told %d times, want 7", seen.count())
	}
}
