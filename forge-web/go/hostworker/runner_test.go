package hostworker_test

// The runner's dispatch (runner.py run and dispatch), its lock per app (decision 9), the clean-up at the
// start (decision 10) and Usage. Python has no test of its own for these; they follow runner.py and the
// orchestrator's decisions 3, 4, 9 and 10. Python's dispatch falls through to `stop` for an unknown kind or a
// sql job without its query; Go refuses instead and stops nothing (decision 4).

import (
	"context"
	"errors"
	"math"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/BigSkillIssue/Code-Agent/forge-web/go/hostworker"
	"github.com/BigSkillIssue/Code-Agent/forge-web/go/wire/host"
)

// released is a runner with release 1 of shop in staging live.
func released(t *testing.T) (*hostworker.HostRunner, *dockerStandIn, string) {
	t.Helper()
	dir := t.TempDir()
	d := newDockerStandIn()
	r := runnerFor(dir, d)
	if res := mustRun(t, r, deployJob(1, nil), tarball(t, filepath.Join(dir, "s.tgz"), nil), nil); !res.OK {
		t.Fatalf("release = %+v", res)
	}
	return r, d, dir
}

// stillRunning checks that no stop was sent and the live release runs.
func stillRunning(t *testing.T, what string, d *dockerStandIn) {
	t.Helper()
	if stops := d.callsOf("stop"); len(stops) != 0 || !d.running("forge-shop-staging-api-r1") {
		t.Errorf("%s stopped the app: %q", what, stops)
	}
}

func TestEveryKindOfAnAppRuns(t *testing.T) {
	r, d, dir := released(t)
	_, values := backupKey(t)
	source := tarball(t, filepath.Join(dir, "t.tgz"), nil)
	sql := sqlJob("select 1", false)
	for _, tc := range []struct {
		job    host.HostJob
		source string
		values map[string]string
	}{
		{shopJob(host.Check, 1, nil), source, nil},
		{shopJob(host.Archive, 0, nil), "", values},
		{shopJob(host.RestoreDrill, 0, nil), source, values},
		{sql, "", nil},
		{bundleJob(3), source, nil},
	} {
		result := mustRun(t, r, tc.job, tc.source, tc.values)
		if strings.Contains(result.Error, "this host worker cannot run") {
			t.Errorf("%s = %+v", tc.job.Kind, result)
		}
	}
	stillRunning(t, "a throwaway job", d)
}

func TestAJobWithoutItsPayloadStopsNothing(t *testing.T) {
	r, d, dir := released(t)
	source := tarball(t, filepath.Join(dir, "t.tgz"), nil)
	before := len(d.callsOf(""))
	for _, tc := range []struct {
		kind   host.JobKind
		source string
		want   string
	}{
		{host.SQL, "", "the sql job came without its query"},
		{host.Android, source, "the android job came without its build"},
	} {
		if result := mustRun(t, r, shopJob(tc.kind, 0, nil), tc.source, nil); result.OK || result.Error != tc.want {
			t.Errorf("%s without its payload = %+v, want %q", tc.kind, result, tc.want)
		}
	}
	for _, c := range d.callsOf("")[before:] {
		if c[0] != "info" {
			t.Errorf("a job without its payload ran docker %q", c)
		}
	}
	stillRunning(t, "a job without its payload", d)
}

func TestUnknownAndBlobKindsAreRefusedNotStops(t *testing.T) {
	r, d, _ := released(t)
	ref := &host.BlobRef{Owner: "p-1", ID: "0123456789abcdef0123456789abcdef", Size: 4, SHA256: sha256Hex([]byte("JPEG"))}
	for _, kind := range []host.JobKind{"explode", host.BlobPut, host.BlobGet, host.BlobDelete} {
		job := shopJob(kind, 0, nil)
		if kind.Blob() {
			job.Blob = ref
		}
		result := mustRun(t, r, job, "", nil)
		if want := "this host worker cannot run " + string(kind) + " jobs"; result.OK || result.Error != want {
			t.Errorf("%s = %+v, want %q", kind, result, want)
		}
	}
	stillRunning(t, "an unknown kind", d)
}

func TestAJobWithoutItsPlanOrSourceSaysSo(t *testing.T) {
	dir := t.TempDir()
	d := newDockerStandIn()
	r := runnerFor(dir, d)
	source := tarball(t, filepath.Join(dir, "s.tgz"), nil)
	noPlan := deployJob(1, nil)
	noPlan.Plan = nil
	noSourceMigrate := shopJob(host.Migrate, 1, nil)
	for _, tc := range []struct {
		job    host.HostJob
		source string
		want   string
	}{
		{deployJob(1, nil), "", "the release job came without its plan or source"},
		{noPlan, source, "the release job came without its plan or source"},
		{noSourceMigrate, "", "the migrate job came without its plan or source"},
		{shopJob(host.Check, 1, nil), "", "the check job came without its plan or source"},
		{shopJob(host.RestoreDrill, 0, nil), "", "the restore_drill job came without its plan or source"},
		{bundleJob(3), "", "the android job came without its plan or source"},
	} {
		if result := mustRun(t, r, tc.job, tc.source, nil); result.OK || result.Error != tc.want {
			t.Errorf("%s = %+v, want %q", tc.job.Kind, result, tc.want)
		}
	}
	if len(d.runs()) != 0 || len(d.callsOf("stop")) != 0 {
		t.Errorf("calls = %q", d.callsOf(""))
	}
}

func TestRunscIsAskedBeforeEveryJob(t *testing.T) {
	r, d, _ := released(t)
	before := len(d.callsOf("info"))
	mustRun(t, r, shopJob(host.Stop, 0, nil), "", nil)
	mustRun(t, r, shopJob(host.Start, 0, nil), "", nil)
	if got := len(d.callsOf("info")) - before; got != 2 {
		t.Errorf("docker info asked %d times for two jobs, want 2 (no cache)", got)
	}
	d.mu.Lock()
	d.runtimes = []string{"runc"}
	d.mu.Unlock()
	result := mustRun(t, r, shopJob(host.Stop, 0, nil), "", nil)
	if result.OK || result.Error != noRunsc || result.Hint != noRunscHint {
		t.Errorf("a job after runsc went away = %+v", result)
	}
}

func TestSecondsAreRoundedToATenth(t *testing.T) {
	dir := t.TempDir()
	d := newDockerStandIn()
	d.delay = func(args []string) time.Duration {
		if args[0] == "info" {
			return 130 * time.Millisecond
		}
		return 0
	}
	result := mustRun(t, runnerFor(dir, d), shopJob(host.Stop, 0, nil), "", nil)
	if result.Seconds < 0.1 || result.Seconds > 5 || math.Abs(result.Seconds*10-math.Round(result.Seconds*10)) > 1e-9 {
		t.Errorf("seconds = %v, want the time taken rounded to one decimal", result.Seconds)
	}
}

func TestUsageMeasuresTheAppsOnThisHost(t *testing.T) {
	r, d, _ := released(t)
	usage, err := r.Usage(context.Background())
	if err != nil {
		t.Fatalf("Usage = %v", err)
	}
	if len(usage.Apps) != 1 || usage.Apps[0].App != "shop" || usage.Apps[0].Environment != host.Staging ||
		usage.Apps[0].Containers != 3 || usage.Apps[0].Running != 3 || usage.DiskFreeGB != 100 {
		t.Errorf("usage = %+v, want shop in staging with api, web and its database, 100 GB free", usage)
	}
	if len(d.callsOf("ps")) == 0 || len(d.callsOf("system")) == 0 {
		t.Errorf("Usage did not ask docker: %q", d.callsOf(""))
	}
}

// gate is a hook that holds the first build until the test opens it.
type gate struct {
	entered chan struct{}
	open    chan struct{}
	once    sync.Once
}

func newGate() *gate { return &gate{entered: make(chan struct{}), open: make(chan struct{})} }

// wait waits until the first build is held.
func (g *gate) wait(t *testing.T) {
	t.Helper()
	select {
	case <-g.entered:
	case <-time.After(10 * time.Second):
		t.Fatal("the release did not reach its build within 10 s")
	}
}

func (g *gate) hook(_ context.Context, args []string) (hostworker.DockerResult, error, bool) {
	if args[0] == "run" && slices.Contains(args, "forge.role=build") {
		g.once.Do(func() { close(g.entered) })
		<-g.open
	}
	return hostworker.DockerResult{}, nil, false
}

type outcome struct {
	result host.JobResult
	err    error
}

func runAsync(r *hostworker.HostRunner, ctx context.Context, job host.HostJob, source string) chan outcome {
	done := make(chan outcome, 1)
	go func() {
		result, err := r.Run(ctx, job, source, map[string]string{})
		done <- outcome{result, err}
	}()
	return done
}

func waitFor(t *testing.T, what string, done chan outcome) outcome {
	t.Helper()
	select {
	case o := <-done:
		return o
	case <-time.After(10 * time.Second):
		t.Fatalf("%s did not end within 10 s", what)
	}
	return outcome{}
}

func TestJobsOfOneAppWaitForEachOther(t *testing.T) {
	dir := t.TempDir()
	d := newDockerStandIn()
	g := newGate()
	d.hook = g.hook
	r := runnerFor(dir, d)
	releasing := runAsync(r, context.Background(), deployJob(1, nil), tarball(t, filepath.Join(dir, "s.tgz"), nil))
	g.wait(t)
	before := len(d.callsOf("ps"))
	stopping := runAsync(r, context.Background(), shopJob(host.Stop, 0, nil), "")

	// logs takes no lock, and another environment has a lock of its own.
	if o := waitFor(t, "logs during a release", runAsync(r, context.Background(), shopJob(host.Logs, 0, nil), "")); o.err != nil ||
		o.result.Error != "the app has no live release on this host" {
		t.Errorf("logs during the release = %+v, %v", o.result, o.err)
	}
	other := envJob(host.Stop, "shop", host.Production, 0, nil)
	if o := waitFor(t, "production's stop", runAsync(r, context.Background(), other, "")); o.err != nil || !o.result.OK {
		t.Errorf("production's stop during staging's release = %+v, %v", o.result, o.err)
	}
	time.Sleep(200 * time.Millisecond)
	select {
	case o := <-stopping:
		t.Fatalf("the stop ran during the release: %+v", o.result)
	default:
	}
	for _, c := range d.callsOf("ps")[before:] {
		if slices.Contains(c, "label=forge.env=staging") {
			t.Errorf("the stop listed containers during the release: %q", c)
		}
	}
	close(g.open)
	if o := waitFor(t, "the release", releasing); o.err != nil || !o.result.OK {
		t.Fatalf("release = %+v, %v", o.result, o.err)
	}
	if o := waitFor(t, "the stop", stopping); o.err != nil || !o.result.OK || o.result.Release != 1 {
		t.Errorf("stop = %+v, %v; want ok and release 1 (it waited until the release was live)", o.result, o.err)
	}
	if d.running("forge-shop-staging-api-r1") {
		t.Errorf("the stop that waited did not stop the release")
	}
}

func TestWaitingForTheLockCountsTowardsTheJobsTime(t *testing.T) {
	dir := t.TempDir()
	d := newDockerStandIn()
	g := newGate()
	d.hook = g.hook
	r := runnerFor(dir, d)
	releasing := runAsync(r, context.Background(), deployJob(1, nil), tarball(t, filepath.Join(dir, "s.tgz"), nil))
	defer func() { close(g.open); waitFor(t, "the release", releasing) }()
	g.wait(t)
	ctx, cancel := context.WithTimeout(context.Background(), 300*time.Millisecond)
	defer cancel()
	began := time.Now()
	o := waitFor(t, "a stop that waits", runAsync(r, ctx, shopJob(host.Stop, 0, nil), ""))
	if !errors.Is(o.err, context.DeadlineExceeded) || time.Since(began) > 5*time.Second {
		t.Errorf("a stop whose time ran out while waiting = %+v, %v; want context.DeadlineExceeded", o.result, o.err)
	}
	if stops := d.callsOf("stop"); len(stops) != 0 {
		t.Errorf("it stopped anyway: %q", stops)
	}
}

func TestTwoBuildsDoNotRaceForTheBuildNetwork(t *testing.T) {
	dir := t.TempDir()
	d := newDockerStandIn()
	d.delay = func(args []string) time.Duration {
		if slices.Equal(args, []string{"network", "inspect", "forge-build"}) {
			return 100 * time.Millisecond
		}
		return 0
	}
	r := runnerFor(dir, d)
	shop := runAsync(r, context.Background(), deployJob(1, nil), tarball(t, filepath.Join(dir, "a.tgz"), nil))
	blog := runAsync(r, context.Background(), envJob(host.Release, "blog", host.Staging, 1, nil), tarball(t, filepath.Join(dir, "b.tgz"), nil))
	for _, done := range []chan outcome{shop, blog} {
		if o := waitFor(t, "a release", done); o.err != nil || !o.result.OK {
			t.Errorf("release = %+v, %v", o.result, o.err)
		}
	}
	made := 0
	for _, c := range d.callsOf("network") {
		if c[1] == "create" && c[len(c)-1] == "forge-build" {
			made++
		}
	}
	if made != 1 {
		t.Errorf("forge-build made %d times, want once", made)
	}
}

func TestCleanUpRemovesWhatNoJobOutlives(t *testing.T) {
	data := t.TempDir()
	files := map[string]string{
		"tmp/0123456789abcdef.env":              "SECRET=x\n",
		"checks/abc123/server/x.py":             "x",
		"drills/" + jobA + "/db.dump":           "PGDMP",
		"android/" + jobA + "/gradlew":          "#!",
		"archives/" + jobA + "/backup.tar":      "plain",
		"devices/" + jobA + "/android/gradlew":  "#!",
		"outgoing/" + jobA + ".fbk":             "FBK1",
		"outgoing/" + jobB + ".aab":             "aab",
		"outgoing/." + jobC + ".fbk.12345.part": "half",
		"apps/shop-staging/state.json":          `{"live":1,"previous":null}`,
		"blobs/p-1/" + jobA:                     "blob",
	}
	for name, text := range files {
		path := filepath.Join(data, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if err := hostworker.CleanUp(data); err != nil {
		t.Fatalf("CleanUp = %v", err)
	}
	for _, gone := range []string{"tmp", "checks", "drills", "android", "archives", "devices", "outgoing/." + jobC + ".fbk.12345.part"} {
		if _, err := os.Lstat(filepath.Join(data, filepath.FromSlash(gone))); !errors.Is(err, os.ErrNotExist) {
			t.Errorf("%s is still there", gone)
		}
	}
	for _, kept := range []string{"outgoing/" + jobA + ".fbk", "outgoing/" + jobB + ".aab", "apps/shop-staging/state.json", "blobs/p-1/" + jobA} {
		if _, err := os.Stat(filepath.Join(data, filepath.FromSlash(kept))); err != nil {
			t.Errorf("%s was removed: %v", kept, err)
		}
	}
	if err := hostworker.CleanUp(filepath.Join(t.TempDir(), "missing")); err != nil {
		t.Errorf("CleanUp of a missing data folder = %v, want nil", err)
	}
	if err := hostworker.CleanUp(t.TempDir()); err != nil {
		t.Errorf("CleanUp of an empty data folder = %v, want nil", err)
	}
}
