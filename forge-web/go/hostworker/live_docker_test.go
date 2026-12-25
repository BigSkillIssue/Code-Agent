package hostworker_test

// The worker against a real Docker with gVisor and userns-remap, set up as deploy/host/daemon.json says; the
// other tests use a stand-in. It needs root and FORGE_DOCKER_LIVE=1, makes the network forge-build when it is
// missing, and removes everything else it made. Run it with
//
//	FORGE_DOCKER_LIVE=1 go test -count=1 -run TestLiveDocker -v ./hostworker
//
// The docker program is the real one, nothing stands between it and the worker: apps reach their database by its
// address, since gVisor cannot ask Docker's name server, and the database counts as ready only once it answers
// over TCP (docs/umbau/uw06-port-note.md, "Fix round", points 3 to 8). Only TestLiveDockerBuildsFindNames needs
// the internet: UDP port 53 of a public name server, those of this machine or of FORGE_DOCKER_LIVE_DNS (as
// `run --dns`, with spaces between them).

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/BigSkillIssue/Code-Agent/forge-web/go/hostworker"
	"github.com/BigSkillIssue/Code-Agent/forge-web/go/wire/host"
)

// liveServer answers /healthz with what its environment, its release and its files hold.
const liveServer = `
import http.server, os, socket, urllib.parse
def database():  # Postgres answers an SSLRequest with N (or S)
    d = urllib.parse.urlsplit(os.environ["DATABASE_URL"])
    with socket.create_connection((d.hostname, d.port), 3) as s:
        s.settimeout(3)
        s.sendall(bytes([0, 0, 0, 8, 4, 210, 22, 47]))
        return "the database answers " + s.recv(1).decode()
class H(http.server.BaseHTTPRequestHandler):
    def do_GET(self):
        with open("/data/seen", "a") as f:
            f.write(self.path + "\n")
        body = " ".join([open("/app/built.txt").read().strip(), os.environ["LOG_LEVEL"], str(os.getuid()),
                         "secret" if os.environ.get("MAPS_KEY") == "s3cret" else "none"]).encode()
        if self.path == "/db":
            try: body = database().encode()
            except OSError as e: body = ("no database: %s" % e).encode()
        print("served", self.path, flush=True)
        self.send_response(200); self.send_header("Content-Length", str(len(body))); self.end_headers()
        self.wfile.write(body)
http.server.HTTPServer(("0.0.0.0", 8000), H).serve_forever()
`

// livePlan is a release that needs nothing from the internet: Python's own web server, a database, files.
func livePlan(p *host.DeployPlan) {
	p.App, p.StorageGB = "forgelive", 1
	api := &p.Services[0]
	api.Image = "python:3.12-slim"
	api.Build = []string{"sh", "-c", "echo release-" + string(rune('0'+p.Release)) + " > built.txt"}
	check := api.Build
	api.CheckBuild = &check
	api.Command = []string{"python", "main.py"}
	api.Test = []string{"python", "-c", "import os; assert os.path.exists('built.txt')"}
	api.Migrate = []string{"python", "-c", "import os, socket, urllib.parse as u; d = u.urlsplit(os.environ['DATABASE_URL']); " +
		"socket.create_connection((d.hostname, d.port or 5432), 10); print('reached the database')"}
	p.Services = p.Services[:1]
}

// liveDocker runs the docker program and returns what it printed.
func liveDocker(t *testing.T, args ...string) string {
	t.Helper()
	out, err := exec.Command("docker", args...).CombinedOutput()
	if err != nil {
		t.Logf("docker %s: %v: %s", strings.Join(args, " "), err, out)
	}
	return strings.TrimSpace(string(out))
}

// liveRunner is a runner on a data folder like the service's (0700, root's), cleaned up after the test.
func liveRunner(t *testing.T) *hostworker.HostRunner {
	t.Helper()
	if os.Getenv("FORGE_DOCKER_LIVE") != "1" {
		t.Skip("needs a real Docker with gVisor: set FORGE_DOCKER_LIVE=1")
	}
	data, err := os.MkdirTemp("/var/lib", "forge-live-")
	if err != nil {
		t.Fatal(err)
	}
	r := hostworker.NewHostRunner(hostworker.NewDockerCLI("docker"), data)
	t.Cleanup(func() {
		if ids := strings.Fields(liveDocker(t, "ps", "-aq", "--filter", "label=forge.app=forgelive")); len(ids) > 0 {
			liveDocker(t, append([]string{"rm", "-f", "-v"}, ids...)...)
		}
		if ids := strings.Fields(liveDocker(t, "network", "ls", "-q", "--filter", "label=forge.app=forgelive")); len(ids) > 0 {
			liveDocker(t, append([]string{"network", "rm"}, ids...)...)
		}
		os.RemoveAll(data)
	})
	servers, err := hostworker.NameServers(strings.Fields(os.Getenv("FORGE_DOCKER_LIVE_DNS")),
		"/run/systemd/resolve/resolv.conf", "/etc/resolv.conf") // as `run` does
	if err != nil {
		t.Fatal(err)
	}
	if err := hostworker.WriteResolvConf(data, servers); err != nil {
		t.Fatal(err)
	}
	if err := hostworker.HostPreflight(r, os.Geteuid() == 0, "/etc")(context.Background()); err != nil {
		t.Fatal(err)
	}
	return r
}

// TestLiveDockerBuildsFindNames: a build finds a public name although gVisor cannot ask Docker's name server,
// and doctor says so as well.
func TestLiveDockerBuildsFindNames(t *testing.T) {
	r := liveRunner(t)
	source := tarball(t, filepath.Join(t.TempDir(), "s.tgz"), map[string]string{"server/main.py": liveServer})
	job := envJob(host.Release, "forgelive", host.Staging, 1, func(p *host.DeployPlan) {
		livePlan(p)
		p.Services[0].Build = []string{"python", "-c", "import socket; socket.getaddrinfo('pypi.org', 443); open('built.txt', 'w').write('found')"}
	})
	if result := mustRun(t, r, job, source, nil); !result.OK {
		t.Errorf("a release whose build looks up pypi.org = %+v", result)
	}
	checks := hostworker.DockerChecks(context.Background(), r.Docker, hostworker.TestImage, os.Geteuid() == 0, hostworker.ResolvConf(r.Data))
	if last := checks[len(checks)-1]; last.Name != "names" || !last.OK {
		t.Errorf("doctor says\n%s", hostworker.Report(checks))
	}
}

// liveDatabaseAnswers waits until the app reaches its database: both have just been started.
func liveDatabaseAnswers(t *testing.T, when, name string) {
	t.Helper()
	got := ""
	for range 30 {
		got = liveDocker(t, "exec", name, "python", "-c", "import urllib.request as u; print(u.urlopen('http://127.0.0.1:8000/db').read().decode())")
		if strings.HasPrefix(got, "the database answers") {
			return
		}
		time.Sleep(2 * time.Second)
	}
	t.Errorf("%s the app says %q", when, got)
}

func TestLiveDockerRunsAnAppsWholeLife(t *testing.T) {
	r := liveRunner(t)
	source := tarball(t, filepath.Join(t.TempDir(), "s.tgz"), map[string]string{"server/main.py": liveServer})
	_, key := backupKey(t)
	run := func(kind host.JobKind, release int, source string, values map[string]string) host.JobResult {
		t.Helper()
		job := envJob(kind, "forgelive", host.Staging, release, livePlan)
		if !kind.Planned() {
			job.Plan = nil
		}
		result := mustRun(t, r, job, source, values)
		if !result.OK {
			t.Fatalf("%s %d = %+v", kind, release, result)
		}
		return result
	}
	secrets := map[string]string{"MAPS_KEY": "s3cret"}

	run(host.Check, 1, source, nil)
	if got := run(host.Migrate, 1, source, nil); !strings.Contains(got.LogTail, "reached the database") {
		t.Errorf("migrate printed %q", got.LogTail)
	}
	run(host.Release, 1, source, secrets)
	name := "forge-forgelive-staging-api-r1"
	ask := []string{"exec", name, "python", "-c",
		"import urllib.request as u; print(u.urlopen('http://127.0.0.1:8000/x').read().decode())"}
	if got, want := liveDocker(t, ask...), "release-1 info "+strings.Split(r.User, ":")[0]+" secret"; got != want {
		t.Errorf("the app says %q, want %q", got, want)
	}
	if got := liveDocker(t, "exec", name, "cat", "/proc/version"); !strings.Contains(got, "gvisor") {
		t.Errorf("the app does not run in gVisor: %q", got)
	}
	const db = "forge-forgelive-staging-db"
	liveDatabaseAnswers(t, "after the release", name)
	liveDocker(t, "restart", db, name)
	liveDatabaseAnswers(t, "after docker restart", name)
	liveDocker(t, "stop", name, db)
	liveDocker(t, "start", name, db) // the app first: it must not take the database's address
	liveDatabaseAnswers(t, "after a start in the other order", name)

	started := liveDocker(t, "inspect", "-f", "{{.Id}} {{.State.StartedAt}}", name)
	run(host.Release, 1, source, secrets) // the same release once more, as after a lost answer
	if again := liveDocker(t, "inspect", "-f", "{{.Id}} {{.State.StartedAt}}", name); again != started {
		t.Errorf("the live release again: container %q, before %q", again, started)
	}
	run(host.Release, 2, source, secrets)
	if got := run(host.Rollback, 0, "", nil); got.Release != 1 || !got.RolledBack {
		t.Errorf("rollback = %+v", got)
	}
	run(host.Stop, 0, "", nil)
	run(host.Start, 0, "", nil)
	if got := run(host.Logs, 0, "", nil); !strings.Contains(got.LogTail, "served /healthz") {
		t.Errorf("logs = %q", got.LogTail)
	}

	query := func(text string, write bool) string {
		job := envJob(host.SQL, "forgelive", host.Staging, 0, nil)
		job.Plan, job.SQL = nil, &host.SqlQuery{Query: text, Write: write, TimeoutS: 15}
		return mustRun(t, r, job, "", nil).LogTail
	}
	liveDocker(t, "exec", db, "psql", "-U", "app", "-d", "app", "-c", "create table t(n int)")
	query("insert into t values (7)", true)
	if got := query("select n from t", false); !strings.Contains(got, "7") {
		t.Errorf("select = %q", got)
	}
	if got := query("with w as (insert into t values (8) returning n) select n from w", false); !strings.Contains(got, "read-only") {
		t.Errorf("a read query could write: %q", got)
	}

	run(host.Archive, 0, "", key)
	backup := filepath.Join(r.Data, "outgoing", jobA+".fbk")
	if got := run(host.RestoreDrill, 0, backup, key).Checks; len(got) != 1 || !strings.HasPrefix(got[0].Detail, "1 tables") {
		t.Errorf("the drill found %+v, want one table", got)
	}
	if _, err := r.Usage(context.Background()); err != nil {
		t.Errorf("usage: %v", err)
	}

	run(host.Delete, 0, "", nil)
	for _, what := range [][]string{
		{"ps", "-aq", "--filter", "label=forge.app=forgelive"},
		{"network", "ls", "-q", "--filter", "name=forge-forgelive"},
		{"volume", "ls", "-q", "--filter", "name=forge-forgelive"},
		{"ps", "-aq", "--filter", "label=forge.job"},
		{"network", "ls", "-q", "--filter", "label=forge.job"},
	} {
		if left := liveDocker(t, what...); left != "" {
			t.Errorf("after delete: docker %s = %q", strings.Join(what, " "), left)
		}
	}
}
