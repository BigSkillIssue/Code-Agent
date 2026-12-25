package hostworker_test

// The plan, its job and its packed source for the runner's tests: tests/docker_standin.py's plan(),
// job_of(), release_job(), tarball() and runner_for(), with small helpers on results and env files.

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/BigSkillIssue/Code-Agent/forge-web/go/hostworker"
	"github.com/BigSkillIssue/Code-Agent/forge-web/go/wire/host"
)

const shopDB = "forge-shop-staging-db"

func strPtr(s string) *string { return &s }

// shopPlan is docker_standin.plan(): shop in staging with an api (python, a database, a secret, migrations)
// and a static web client; change edits it (nil: as it is).
func shopPlan(release int, change func(*host.DeployPlan)) *host.DeployPlan {
	checkBuild := []string{"uv", "sync", "--locked"}
	p := &host.DeployPlan{
		App: "shop", Environment: host.Staging, Release: release, Database: true,
		Limits: host.DefaultLimits(), BuildImageNetwork: "forge-build",
		Services: []host.ServicePlan{
			{
				Name: "api", Runtime: host.Python312, Image: "runtime/python:3.12", Root: "server",
				Build:   []string{"uv", "sync", "--locked", "--no-dev"},
				Command: []string{"uvicorn", "app.main:create_app", "--factory"},
				Output:  "dist", Port: 8000, Health: "/healthz", Route: strPtr("/api"),
				Env: map[string]string{"LOG_LEVEL": "info"}, Secrets: []string{"MAPS_KEY"},
				CheckBuild: &checkBuild, Test: []string{"pytest", "-q"},
				Migrate: []string{"alembic", "upgrade", "head"},
			},
			{
				Name: "web", Runtime: host.Static, Image: "runtime/static:1", Root: "web",
				Build:  []string{"sh", "-c", "npm ci && npm run build"},
				Output: "dist", Port: 8080, Health: "/", Route: strPtr("/"), Test: []string{"npm", "test"},
			},
		},
	}
	if change != nil {
		change(p)
	}
	return p
}

// shopJob is docker_standin.job_of(): a job of this kind for shop in staging, with the plan when the kind
// carries one.
func shopJob(kind host.JobKind, release int, change func(*host.DeployPlan)) host.HostJob {
	job := host.HostJob{ID: jobA, Kind: kind, App: "shop", Environment: host.Staging, TimeoutS: 1800}
	if kind.Planned() {
		job.Plan = shopPlan(release, change)
	}
	return job
}

// deployJob is docker_standin.release_job().
func deployJob(release int, change func(*host.DeployPlan)) host.HostJob {
	return shopJob(host.Release, release, change)
}

// envJob is a job of another app or environment.
func envJob(kind host.JobKind, app string, env host.Environment, release int, change func(*host.DeployPlan)) host.HostJob {
	job := shopJob(kind, release, func(p *host.DeployPlan) {
		p.App, p.Environment = app, env
		if change != nil {
			change(p)
		}
	})
	job.App, job.Environment = app, env
	return job
}

// tarEntry is one member of a packed source.
type tarEntry struct {
	hdr  tar.Header
	data []byte
}

// writeTarGz packs the entries as a .tar.gz at path.
func writeTarGz(t *testing.T, path string, entries []tarEntry) string {
	t.Helper()
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gz)
	for _, e := range entries {
		hdr := e.hdr
		if hdr.Typeflag == tar.TypeReg && hdr.Size == 0 {
			hdr.Size = int64(len(e.data))
		}
		if hdr.Mode == 0 {
			hdr.Mode = 0o644
		}
		if hdr.Format == 0 {
			hdr.Format = tar.FormatPAX
		}
		if err := tw.WriteHeader(&hdr); err != nil {
			t.Fatalf("tar header %s: %v", hdr.Name, err)
		}
		if len(e.data) > 0 {
			if _, err := tw.Write(e.data); err != nil {
				t.Fatalf("tar data %s: %v", hdr.Name, err)
			}
		}
	}
	if err := tw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := gz.Close(); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, buf.Bytes(), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

// file is a regular tar member.
func file(name, data string) tarEntry {
	return tarEntry{hdr: tar.Header{Name: name, Typeflag: tar.TypeReg}, data: []byte(data)}
}

// tarball is docker_standin.tarball(): a packed release with a server and a built web client, plus extra.
func tarball(t *testing.T, path string, extra map[string]string) string {
	t.Helper()
	files := map[string]string{"server/app/main.py": "app = 1\n", "web/dist/index.html": "<html></html>"}
	for k, v := range extra {
		files[k] = v
	}
	names := make([]string, 0, len(files))
	for name := range files {
		names = append(names, name)
	}
	slices.Sort(names)
	var entries []tarEntry
	for _, name := range names {
		entries = append(entries, file(name, files[name]))
	}
	return writeTarGz(t, path, entries)
}

// runnerFor is docker_standin.runner_for(): the runner on <dir>/host as 1500:1500, its health check the
// stand-in's (a URL holding one of unhealthy is not healthy), a fixed disk, and the resolv.conf that `run`
// writes at its start (the stand-in refuses to mount a file that is not there, as Docker does).
func runnerFor(dir string, d *dockerStandIn, unhealthy ...string) *hostworker.HostRunner {
	r := hostworker.NewHostRunner(d, filepath.Join(dir, "host"))
	r.User = "1500:1500"
	r.Disk = fixedDisk(100e9, 200e9)
	if err := errors.Join(os.MkdirAll(r.Data, 0o700), hostworker.WriteResolvConf(r.Data, []string{"9.9.9.9"})); err != nil {
		panic(err)
	}
	r.Health = func(_ context.Context, url string, timeout time.Duration) bool {
		d.mu.Lock()
		d.health = append(d.health, url)
		d.healthWait = append(d.healthWait, timeout)
		d.mu.Unlock()
		for _, port := range unhealthy {
			if strings.Contains(url, port) {
				return false
			}
		}
		return true
	}
	return r
}

// mustRun runs a job and fails the test when Run returns an error (that is only for a cancelled job).
func mustRun(t *testing.T, r *hostworker.HostRunner, job host.HostJob, source string, values map[string]string) host.JobResult {
	t.Helper()
	if values == nil {
		values = map[string]string{}
	}
	result, err := r.Run(context.Background(), job, source, values)
	if err != nil {
		t.Fatalf("Run(%s) = error %v, want a result", job.Kind, err)
	}
	return result
}

// mustState is the runner's state of shop in staging.
func mustState(t *testing.T, r *hostworker.HostRunner, env host.Environment) hostworker.AppState {
	t.Helper()
	s, err := r.State("shop", env)
	if err != nil {
		t.Fatalf("State: %v", err)
	}
	return s
}

// resolvMount are the arguments that give a container the worker's resolv.conf (UW06a's fix round, point 6).
func resolvMount(data string) []string {
	return []string{"--mount", "type=bind,source=" + filepath.Join(data, "resolv.conf") + ",target=/etc/resolv.conf,readonly"}
}

// intIs says whether p points at want.
func intIs(p *int, want int) bool { return p != nil && *p == want }

// lineSet are the lines of an env file.
func lineSet(text string) []string {
	lines := strings.Split(strings.TrimSuffix(text, "\n"), "\n")
	slices.Sort(lines)
	return lines
}
