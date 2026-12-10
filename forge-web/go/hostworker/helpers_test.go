package hostworker_test

// Helpers of the worker's tests: jobs as the server sends them, a fake runner, mesh and clock, a readable
// log, keys, and a client of the stand-in (standin_test.go).

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	fwcrypto "github.com/BigSkillIssue/Code-Agent/forge-web/go/crypto"
	"github.com/BigSkillIssue/Code-Agent/forge-web/go/hostworker"
	"github.com/BigSkillIssue/Code-Agent/forge-web/go/wire/host"
)

// releaseJob is docker_standin.release_job(): a release of shop in staging whose api has the secret MAPS_KEY.
func releaseJob(id string) string {
	return fmt.Sprintf(`{"id": %q, "kind": "release", "app": "shop", "environment": "staging", "timeout_s": 30,
		"plan": {"app": "shop", "environment": "staging", "release": 1, "services": [{"name": "api",
		"runtime": "python3.12", "image": "runtime/python:3.12", "root": "server",
		"command": ["uvicorn", "app.main:create_app", "--factory"], "port": 8000, "secrets": ["MAPS_KEY"]}]}}`, id)
}

// plainJob is a job of a kind that needs neither a source nor secrets nor a payload (logs, stop, ...).
func plainJob(id, kind, app string, timeout float64) string {
	return fmt.Sprintf(`{"id": %q, "kind": %q, "app": %q, "environment": "staging", "timeout_s": %g}`,
		id, kind, app, timeout)
}

// androidJob is an android job: it needs the source and uploads its bundle.
func androidJob(id string) string {
	return fmt.Sprintf(`{"id": %q, "kind": "android", "app": "shop", "environment": "staging", "timeout_s": 30,
		"android": {"image": "forge/android:1", "version_code": 3, "version_name": "1.0.3"}}`, id)
}

// blobJob is a blob job of a storage node.
func blobJob(id, kind string, ref host.BlobRef, timeout float64) string {
	data, _ := json.Marshal(ref)
	return fmt.Sprintf(`{"id": %q, "kind": %q, "app": "blobs", "environment": "production", "timeout_s": %g,
		"blob": %s}`, id, kind, timeout, data)
}

// fakeRunner is HostStandIn's part as a Runner: it remembers what it was given and answers as told.
type fakeRunner struct {
	mu         sync.Mutex
	jobs       []host.HostJob
	sources    map[string][]byte // job id -> the source as it was while the job ran
	paths      map[string]string // job id -> where the source was
	values     map[string]map[string]string
	usageCalls int
	events     *eventLog // shared with a fake mesh: the order of syncs and runs

	run   func(ctx context.Context, job host.HostJob) (host.JobResult, error) // nil: ok, release of the plan
	usage func(n int) (host.HostUsage, error)                                 // nil: one app, disk 100 GB
}

func newRunner() *fakeRunner {
	return &fakeRunner{sources: map[string][]byte{}, paths: map[string]string{}, values: map[string]map[string]string{}}
}

func (r *fakeRunner) Run(ctx context.Context, job host.HostJob, source string, values map[string]string) (host.JobResult, error) {
	r.mu.Lock()
	r.jobs = append(r.jobs, job)
	r.values[job.ID] = values
	if source != "" {
		r.paths[job.ID] = source
		data, err := os.ReadFile(source)
		if err != nil {
			r.mu.Unlock()
			return host.JobResult{}, fmt.Errorf("the source is not there: %w", err)
		}
		r.sources[job.ID] = data
	}
	if r.events != nil {
		r.events.add("run " + job.ID)
	}
	run := r.run
	r.mu.Unlock()
	if run != nil {
		return run(ctx, job)
	}
	result := host.JobResult{OK: true}
	if job.Plan != nil {
		result.Release = int64(job.Plan.Release)
	}
	return result, nil
}

func (r *fakeRunner) Usage(ctx context.Context) (host.HostUsage, error) {
	r.mu.Lock()
	r.usageCalls++
	n, usage := r.usageCalls, r.usage
	r.mu.Unlock()
	if usage != nil {
		return usage(n)
	}
	return host.HostUsage{Apps: []host.AppUsage{{App: "shop", Environment: host.Staging, Containers: 2, Running: 2}},
		DiskFreeGB: 100}, nil
}

func (r *fakeRunner) ran() []host.HostJob {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]host.HostJob(nil), r.jobs...)
}

func (r *fakeRunner) usages() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.usageCalls
}

// eventLog is what happened, in order, across goroutines.
type eventLog struct {
	mu     sync.Mutex
	events []string
}

func (e *eventLog) add(event string) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.events = append(e.events, event)
}

func (e *eventLog) list() []string {
	e.mu.Lock()
	defer e.mu.Unlock()
	return append([]string(nil), e.events...)
}

// fakeMesh records every sync.
type fakeMesh struct {
	mu     sync.Mutex
	events *eventLog
	apis   []*hostworker.API
}

func (m *fakeMesh) Sync(ctx context.Context, api *hostworker.API, revision int64) error {
	m.events.add(fmt.Sprintf("sync %d", revision))
	m.mu.Lock()
	defer m.mu.Unlock()
	m.apis = append(m.apis, api)
	return nil
}

// logs is a logger whose output the test reads.
type logs struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (l *logs) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.buf.Write(p)
}

func (l *logs) String() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.buf.String()
}

func (l *logs) logger() *slog.Logger { return slog.New(slog.NewTextHandler(l, nil)) }

// fixedDisk is a DiskFunc that reports the same disk for every path.
func fixedDisk(free, total uint64) hostworker.DiskFunc {
	return func(string) (uint64, uint64, error) { return free, total, nil }
}

// newClient is a client of the stand-in with a fresh key, a fake runner and a quiet, readable log.
func newClient(t *testing.T) (*hostworker.Client, *standIn, *fakeRunner, *logs) {
	t.Helper()
	key := newKey(t)
	s := newStandIn(t, key)
	runner := newRunner()
	data := t.TempDir()
	c := hostworker.NewClient(s.api(), key, runner, data)
	out := &logs{}
	c.Log = out.logger()
	c.Blobs = hostworker.NewBlobStore(filepath.Join(data, "blobs"))
	c.Blobs.Disk = fixedDisk(1e12, 2e12)
	return c, s, runner, out
}

// recordingSleep records each wait except those of the usage loop (every UsageEvery), which block until
// the stop: so a backoff is seen as it is, without waiting for it.
type recordingSleep struct {
	mu     sync.Mutex
	every  time.Duration
	waited []time.Duration
}

func (r *recordingSleep) sleep(ctx context.Context, d time.Duration) {
	if d == r.every {
		<-ctx.Done()
		return
	}
	r.mu.Lock()
	r.waited = append(r.waited, d)
	r.mu.Unlock()
}

func (r *recordingSleep) waits() []time.Duration {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]time.Duration(nil), r.waited...)
}

// newKey is a fresh X25519 private key.
func newKey(t *testing.T) [32]byte {
	t.Helper()
	key, err := fwcrypto.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatalf("generate key: %v", err)
	}
	return key
}

// publicB64 is a key's public half as the server stores it.
func publicB64(t *testing.T, key [32]byte) string {
	t.Helper()
	pub, err := fwcrypto.PublicKey(key)
	if err != nil {
		t.Fatalf("public key: %v", err)
	}
	return base64.StdEncoding.EncodeToString(pub[:])
}

// key32 is tests/test_host_join.py's key32: a base64 key of 32 bytes, as `wg pubkey` prints one.
func key32(seed string) string {
	sum := sha256.Sum256([]byte(seed))
	return base64.StdEncoding.EncodeToString(sum[:])
}

// sha256Hex is the lower-case SHA-256 of data (a blob's).
func sha256Hex(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

// serving runs a client until the returned stop is called; stop waits for Serve and fails the test if it
// does not return within 10 s or returns an error.
func serving(t *testing.T, c *hostworker.Client) (stop func()) {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- c.Serve(ctx) }()
	var once sync.Once
	stop = func() {
		once.Do(func() {
			cancel()
			select {
			case err := <-done:
				if err != nil {
					t.Errorf("Serve = %v, want nil after a stop", err)
				}
			case <-time.After(10 * time.Second):
				t.Errorf("Serve did not return within 10 s of the stop")
			}
		})
	}
	t.Cleanup(stop)
	return stop
}

// eventually polls cond until it holds or 10 s are over.
func eventually(t *testing.T, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for !cond() {
		if time.Now().After(deadline) {
			t.Fatalf("%s: not within 10 s", what)
		}
		time.Sleep(5 * time.Millisecond)
	}
}
