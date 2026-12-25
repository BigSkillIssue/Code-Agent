package hostworker_test

// Releases (forge_hostworker/runner.py, build.py, storage.py): built in throwaway gVisor containers without
// secrets, run only under gVisor, hardened and limited, with a network and a PostgreSQL per app.
//
// Ported from tests/test_hostworker.py:
//   - test_a_release_runs_every_service_under_gvisor_hardened_and_limited -> TestAReleaseRunsEveryServiceUnderGvisorHardenedAndLimited
//   - test_builds_get_no_secrets_and_only_the_build_network -> TestBuildsGetNoSecretsAndOnlyTheBuildNetwork
//   - test_a_failed_build_starts_nothing -> TestAFailedBuildStartsNothing
//   - test_an_unhealthy_release_is_removed_and_the_previous_one_keeps_running -> TestAnUnhealthyReleaseIsRemovedAndThePreviousOneKeepsRunning
//   - test_one_network_and_one_database_per_app -> TestOneNetworkAndOneDatabasePerApp
//   - test_without_gvisor_nothing_runs -> TestWithoutGvisorNothingRuns
//   - test_the_apps_files_are_mounted_only_where_they_belong -> TestTheAppsFilesAreMountedOnlyWhereTheyBelong
// The argv of every role is checked word for word against Python's run_args, build_args and ensure_files
// (TestTheServicesArgvIsPythons, TestTheBuildArgvIsPythons); the forge.job label is decision 7.

import (
	"context"
	"encoding/json"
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

const pathEnv = "PATH=/app/.venv/bin:/usr/local/sbin:/usr/local/bin:/usr/sbin:/usr/bin:/sbin:/bin"

// hardenedAs is Python's hardened(user).
func hardenedAs(user string) []string {
	return []string{"--runtime=runsc", "--cap-drop", "ALL", "--security-opt", "no-new-privileges", "--user", user}
}

// cat joins argument lists.
func cat(parts ...[]string) []string {
	var all []string
	for _, p := range parts {
		all = append(all, p...)
	}
	return all
}

// releaseDir is where the runner unpacks a release of shop in staging.
func releaseDir(dir string, n string) string {
	return filepath.Join(dir, "host", "apps", "shop-staging", "releases", n)
}

// envFileOut replaces the --env-file's value with "<env-file>" and returns it.
func envFileOut(t *testing.T, call []string) ([]string, string) {
	t.Helper()
	i := slices.Index(call, "--env-file")
	if i < 0 {
		t.Fatalf("no --env-file in %v", call)
	}
	out := slices.Clone(call)
	path := out[i+1]
	out[i+1] = "<env-file>"
	return out, path
}

// runNamed is the `docker run -d --name name` call.
func runNamed(t *testing.T, d *dockerStandIn, name string) []string {
	t.Helper()
	for _, c := range d.runs() {
		if argAfter(c, "--name") == name {
			return c
		}
	}
	t.Fatalf("no docker run of %s in %v", name, d.runs())
	return nil
}

func TestAReleaseRunsEveryServiceUnderGvisorHardenedAndLimited(t *testing.T) {
	dir := t.TempDir()
	d := newDockerStandIn()
	r := runnerFor(dir, d)
	result := mustRun(t, r, deployJob(1, nil), tarball(t, filepath.Join(dir, "s.tgz"), nil), map[string]string{"MAPS_KEY": "s3cr3t"})
	if !result.OK || result.Release != 1 {
		t.Fatalf("result = %+v, want ok and release 1", result)
	}
	want := []host.ServiceState{
		{Name: "api", Container: "forge-shop-staging-api-r1", Healthy: true},
		{Name: "web", Container: "forge-shop-staging-web-r1", Healthy: true},
	}
	if !reflect.DeepEqual(result.Services, want) {
		t.Errorf("services = %+v, want %+v", result.Services, want)
	}
	for _, call := range d.runs() {
		if !slices.Contains(call, "--runtime=runsc") || argAfter(call, "--security-opt") != "no-new-privileges" ||
			!slices.Contains(call, "--read-only") {
			t.Errorf("not hardened: %v", call)
		}
	}
	var apps [][]string
	for _, c := range d.runs() {
		if slices.Contains(c, "-d") && !slices.Contains(c, "forge.role=database") {
			apps = append(apps, c)
		}
	}
	if len(apps) != 2 {
		t.Fatalf("service runs = %v, want 2", apps)
	}
	for _, call := range apps {
		if argAfter(call, "--cap-drop") != "ALL" || slices.Contains(call, "--cap-add") ||
			argAfter(call, "--user") != "1500:1500" || argAfter(call, "--network") != "forge-shop-staging" {
			t.Errorf("service run %v", call)
		}
		for _, flag := range []string{"--memory", "--cpus", "--pids-limit"} {
			if !slices.Contains(call, flag) {
				t.Errorf("no %s in %v", flag, call)
			}
		}
	}
	api := d.envFile("forge-shop-staging-api-r1")
	for _, line := range []string{"PORT=8000\n", "MAPS_KEY=s3cr3t\n", "LOG_LEVEL=info\n"} {
		if !strings.Contains(api, line) {
			t.Errorf("api's env file %q has no %q", api, line)
		}
	}
	if !strings.Contains(api, "DATABASE_URL=postgresql://app:") || !strings.Contains(api, "@forge-shop-staging-db:5432/app") {
		t.Errorf("api's env file %q has no database URL", api)
	}
	web := runNamed(t, d, "forge-shop-staging-web-r1")
	if mount := argAfter(web, "-v"); !strings.HasSuffix(mount, string(os.PathSeparator)+"web"+string(os.PathSeparator)+"dist:/srv:ro") {
		t.Errorf("web's mount = %q", mount)
	}
	if left, _ := os.ReadDir(filepath.Join(dir, "host", "tmp")); len(left) != 0 {
		t.Errorf("env files are left: %v", left)
	}
	for _, c := range d.callsOf("") {
		if c[0] == "build" || c[0] == "buildx" || c[0] == "compose" {
			t.Errorf("docker %v: images are never built by docker build", c)
		}
	}
	raw, err := os.ReadFile(filepath.Join(dir, "host", "apps", "shop-staging", "state.json"))
	if err != nil {
		t.Fatal(err)
	}
	var state map[string]any
	if err := json.Unmarshal(raw, &state); err != nil || !reflect.DeepEqual(state, map[string]any{"live": 1.0, "previous": nil}) {
		t.Errorf("state.json = %s (%v), want {\"live\": 1, \"previous\": null}", raw, err)
	}
}

func TestTheServicesArgvIsPythons(t *testing.T) {
	dir := t.TempDir()
	d := newDockerStandIn()
	r := runnerFor(dir, d)
	mustRun(t, r, deployJob(1, nil), tarball(t, filepath.Join(dir, "s.tgz"), nil), map[string]string{"MAPS_KEY": "s3cr3t"})
	rel := releaseDir(dir, "1")
	head := func(name string) []string {
		return cat([]string{"run", "-d", "--name", name}, hardenedAs("1500:1500"), []string{
			"--read-only", "--tmpfs", "/tmp:rw,size=256m", "--restart", "unless-stopped",
			"--network", "forge-shop-staging", "--memory", "512m", "--cpus", "1.0", "--pids-limit", "256",
			"--env-file", "<env-file>"})
	}
	labels := func(service, port, route string) []string {
		return []string{"--label", "forge.app=shop", "--label", "forge.env=staging", "--label", "forge.release=1",
			"--label", "forge.service=" + service, "--label", "forge.port=" + port, "--label", "forge.route=" + route}
	}
	wantAPI := cat(head("forge-shop-staging-api-r1"),
		[]string{"-v", filepath.Join(rel, "server") + ":/app:ro", "-w", "/app"}, labels("api", "8000", "/api"),
		[]string{"runtime/python:3.12", "uvicorn", "app.main:create_app", "--factory"})
	wantWeb := cat(head("forge-shop-staging-web-r1"),
		[]string{"-v", filepath.Join(rel, "web", "dist") + ":/srv:ro"}, labels("web", "8080", "/"),
		[]string{"runtime/static:1"})
	tmp := filepath.Join(dir, "host", "tmp")
	for name, want := range map[string][]string{"forge-shop-staging-api-r1": wantAPI, "forge-shop-staging-web-r1": wantWeb} {
		got, path := envFileOut(t, runNamed(t, d, name))
		if !reflect.DeepEqual(got, want) {
			t.Errorf("docker run of %s =\n%q\nwant\n%q", name, got, want)
		}
		if filepath.Dir(path) != tmp || !hex16Env(filepath.Base(path)) {
			t.Errorf("env file of %s = %s, want <data>/tmp/<16 hex>.env", name, path)
		}
	}
	url := ""
	for _, line := range lineSet(d.envFile("forge-shop-staging-api-r1")) {
		if strings.HasPrefix(line, "DATABASE_URL=") {
			url = line
		}
	}
	wantEnv := []string{url, "HOME=/tmp", "LOG_LEVEL=info", "MAPS_KEY=s3cr3t", pathEnv, "PORT=8000"}
	slices.Sort(wantEnv)
	if got := lineSet(d.envFile("forge-shop-staging-api-r1")); url == "" || !reflect.DeepEqual(got, wantEnv) {
		t.Errorf("api's env = %q, want %q", got, wantEnv)
	}
	wantEnv = []string{url, "HOME=/tmp", pathEnv, "PORT=8080"}
	slices.Sort(wantEnv)
	if got := lineSet(d.envFile("forge-shop-staging-web-r1")); !reflect.DeepEqual(got, wantEnv) {
		t.Errorf("web's env = %q, want %q (no secrets it does not name)", got, wantEnv)
	}
}

// hex16Env says whether name is <16 lower-case hex>.env.
func hex16Env(name string) bool {
	stem, ok := strings.CutSuffix(name, ".env")
	return ok && len(stem) == 16 && strings.Trim(stem, "0123456789abcdef") == ""
}

func TestPythonsCPUsAreKeptAsPythonWritesThem(t *testing.T) {
	for cpus, want := range map[float64]string{1.0: "1.0", 0.25: "0.25", 2.0: "2.0", 1.5: "1.5"} {
		dir := t.TempDir()
		d := newDockerStandIn()
		r := runnerFor(dir, d)
		mustRun(t, r, deployJob(1, func(p *host.DeployPlan) { p.Limits.CPUs = cpus }), tarball(t, filepath.Join(dir, "s.tgz"), nil), nil)
		if got := argAfter(runNamed(t, d, "forge-shop-staging-api-r1"), "--cpus"); got != want {
			t.Errorf("--cpus for %v = %q, want %q (Python's str(float))", cpus, got, want)
		}
	}
}

func TestBuildsGetNoSecretsAndOnlyTheBuildNetwork(t *testing.T) {
	dir := t.TempDir()
	d := newDockerStandIn()
	mustRun(t, runnerFor(dir, d), deployJob(1, nil), tarball(t, filepath.Join(dir, "s.tgz"), nil), map[string]string{"MAPS_KEY": "s3cr3t"})
	var builds [][]string
	for _, c := range d.runs() {
		if slices.Contains(c, "--rm") {
			builds = append(builds, c)
		}
	}
	if len(builds) != 2 {
		t.Fatalf("builds = %v, want 2", builds)
	}
	for _, call := range builds {
		if slices.Contains(call, "--env-file") || strings.Contains(strings.Join(call, " "), "s3cr3t") ||
			argAfter(call, "--network") != "forge-build" {
			t.Errorf("build %v", call)
		}
		var envs []string
		for i := 1; i < len(call); i++ {
			if call[i-1] == "-e" {
				envs = append(envs, call[i])
			}
		}
		if !slices.Equal(envs, []string{"HOME=/tmp"}) {
			t.Errorf("build's -e = %v, want only HOME=/tmp", envs)
		}
	}
}

func TestTheBuildArgvIsPythons(t *testing.T) {
	dir := t.TempDir()
	d := newDockerStandIn()
	mustRun(t, runnerFor(dir, d), deployJob(1, nil), tarball(t, filepath.Join(dir, "s.tgz"), nil), nil)
	rel := releaseDir(dir, "1")
	build := func(folder, image string, command ...string) []string {
		return cat([]string{"run", "--rm"}, hardenedAs("1500:1500"), []string{
			"--read-only", "--tmpfs", "/tmp:rw,exec,size=1024m", "--network", "forge-build",
			"--memory", "2048m", "--cpus", "2", "--pids-limit", "1024", "-v", folder + ":/app", "-w", "/app",
			"-e", "HOME=/tmp", "--label", "forge.app=shop", "--label", "forge.role=build", "--label", "forge.job=" + jobA,
			image}, command)
	}
	want := [][]string{
		build(filepath.Join(rel, "server"), "runtime/python:3.12", "uv", "sync", "--locked", "--no-dev"),
		build(filepath.Join(rel, "web"), "runtime/static:1", "sh", "-c", "npm ci && npm run build"),
	}
	if got := withLabel(d.runs(), "forge.role=build"); !reflect.DeepEqual(got, want) {
		t.Errorf("builds =\n%q\nwant\n%q", got, want)
	}
}

func TestAFailedBuildStartsNothing(t *testing.T) {
	dir := t.TempDir()
	d := newDockerStandIn()
	d.fail["runtime/static:1"] = true
	result := mustRun(t, runnerFor(dir, d), deployJob(1, nil), tarball(t, filepath.Join(dir, "s.tgz"), nil), nil)
	if result.OK || result.Error != "the build of web failed" || result.LogTail != "npm ERR! build failed" || result.Release != 0 {
		t.Errorf("result = %+v", result)
	}
	for _, c := range d.runs() {
		if slices.Contains(c, "-d") {
			t.Errorf("started after a failed build: %v", c)
		}
	}
	if _, err := os.Stat(filepath.Join(dir, "host", "apps", "shop-staging", "plans", "1.built")); err == nil {
		t.Errorf("a failed build left its marker")
	}
}

func TestAnUnhealthyReleaseIsRemovedAndThePreviousOneKeepsRunning(t *testing.T) {
	dir := t.TempDir()
	d := newDockerStandIn()
	good := runnerFor(dir, d)
	if r := mustRun(t, good, deployJob(1, nil), tarball(t, filepath.Join(dir, "1.tgz"), nil), nil); !r.OK {
		t.Fatalf("release 1 = %+v", r)
	}
	d.logs["forge-shop-staging-api-r2"] = strings.Repeat("x", 5000) + "Traceback: boom"
	bad := runnerFor(dir, d, ":8000")
	result := mustRun(t, bad, deployJob(2, nil), tarball(t, filepath.Join(dir, "2.tgz"), nil), nil)
	if result.OK || !result.RolledBack || result.Release != 1 ||
		result.Error != "api did not get healthy; the release was removed" {
		t.Errorf("result = %+v", result)
	}
	wantTail := "--- api\n" + (strings.Repeat("x", 5000) + "Traceback: boom")[5015-4000:]
	if result.LogTail != wantTail {
		t.Errorf("log tail = %q..., want --- api and the last 4000 characters", result.LogTail[:min(40, len(result.LogTail))])
	}
	if !d.called("logs", "--tail", "100", "forge-shop-staging-api-r2") {
		t.Errorf("the unhealthy service's log was not read")
	}
	if !d.called("rm", "-f", "forge-shop-staging-api-r2", "forge-shop-staging-web-r2") {
		t.Errorf("the release was not removed: %v", d.callsOf("rm"))
	}
	if _, ok := d.container("forge-shop-staging-api-r2"); ok {
		t.Errorf("forge-shop-staging-api-r2 is still there")
	}
	if !d.running("forge-shop-staging-api-r1") {
		t.Errorf("release 1 does not run any more")
	}
	if s := mustState(t, good, host.Staging); !intIs(s.Live, 1) || s.Previous != nil {
		t.Errorf("state = %+v, want live 1", s)
	}
}

func TestAnUnhealthyFirstReleaseRollsNothingBack(t *testing.T) {
	dir := t.TempDir()
	d := newDockerStandIn()
	result := mustRun(t, runnerFor(dir, d, ":8080"), deployJob(1, nil), tarball(t, filepath.Join(dir, "1.tgz"), nil), nil)
	if result.OK || result.RolledBack || result.Release != 0 ||
		result.Error != "web did not get healthy; the release was removed" || result.LogTail != "--- web\n" {
		t.Errorf("result = %+v", result)
	}
}

func TestOneNetworkAndOneDatabasePerApp(t *testing.T) {
	dir := t.TempDir()
	d := newDockerStandIn()
	r := runnerFor(dir, d)
	for _, n := range []int{1, 2} {
		if res := mustRun(t, r, deployJob(n, nil), tarball(t, filepath.Join(dir, itoa(n)+".tgz"), nil), nil); !res.OK {
			t.Fatalf("release %d = %+v", n, res)
		}
	}
	var created [][]string
	for _, c := range d.callsOf("network") {
		if c[1] == "create" {
			created = append(created, c)
		}
	}
	want := [][]string{
		{"network", "create", "--driver", "bridge", "--subnet", "10.89.0.0/24", "forge-build"},
		{"network", "create", "--driver", "bridge", "--label", "forge.app=shop", "forge-shop-staging"},
	}
	if !reflect.DeepEqual(created, want) {
		t.Errorf("networks made = %q, want %q", created, want)
	}
	databases := withLabel(d.runs(), "forge.role=database")
	if len(databases) != 1 || !slices.Contains(databases[0], "forge-shop-staging-db-data:/var/lib/postgresql/data") {
		t.Fatalf("database runs = %v", databases)
	}
	got, path := envFileOut(t, databases[0])
	wantDB := []string{"run", "-d", "--name", shopDB, "--runtime=runsc", "--cap-drop", "ALL",
		"--cap-add", "CHOWN", "--cap-add", "DAC_OVERRIDE", "--cap-add", "FOWNER", "--cap-add", "SETGID", "--cap-add", "SETUID",
		"--security-opt", "no-new-privileges", "--restart", "unless-stopped", "--network", "forge-shop-staging",
		"--memory", "512m", "--pids-limit", "256", "--read-only", "--tmpfs", "/tmp", "--tmpfs", "/var/run/postgresql",
		"-v", "forge-shop-staging-db-data:/var/lib/postgresql/data", "--env-file", "<env-file>",
		"--label", "forge.app=shop", "--label", "forge.role=database", "postgres:16"}
	if !reflect.DeepEqual(got, wantDB) {
		t.Errorf("database run =\n%q\nwant\n%q", got, wantDB)
	}
	if filepath.Dir(path) != filepath.Join(dir, "host", "tmp") {
		t.Errorf("the database's env file is %s, want it in <data>/tmp", path)
	}
	var url string
	for _, line := range strings.Split(d.envFile("forge-shop-staging-api-r1"), "\n") {
		if strings.HasPrefix(line, "DATABASE_URL=") {
			url = line
		}
	}
	if url == "" || !strings.Contains(d.envFile("forge-shop-staging-api-r2"), url) {
		t.Errorf("release 2 got another database URL than %q", url)
	}
	assertMode(t, filepath.Join(dir, "host", "apps", "shop-staging", "db.json"), 0o600)
}

func TestWithoutGvisorNothingRuns(t *testing.T) {
	dir := t.TempDir()
	d := newDockerStandIn()
	d.runtimes = []string{"runc"}
	result := mustRun(t, runnerFor(dir, d), deployJob(1, nil), tarball(t, filepath.Join(dir, "s.tgz"), nil), nil)
	if result.OK || result.Error != "gVisor (runsc) is not a Docker runtime on this host" ||
		result.Hint != "install gVisor and register it (`sudo runsc install`, then restart Docker); see docs/EINRICHTUNG.md §11" {
		t.Errorf("result = %+v", result)
	}
	if calls := d.callsOf(""); !reflect.DeepEqual(calls, [][]string{{"info", "--format", "{{json .Runtimes}}"}}) {
		t.Errorf("calls = %q, want only docker info", calls)
	}
}

func TestTheAppsFilesAreMountedOnlyWhereTheyBelong(t *testing.T) {
	dir := t.TempDir()
	d := newDockerStandIn()
	r := runnerFor(dir, d)
	withFiles := func(p *host.DeployPlan) { p.StorageGB = 1 }
	if res := mustRun(t, r, deployJob(1, withFiles), tarball(t, filepath.Join(dir, "s.tgz"), nil), nil); !res.OK {
		t.Fatalf("release = %+v", res)
	}
	if got := d.volumeNames(); !slices.Equal(got, []string{"forge-shop-staging-files"}) {
		t.Errorf("volumes = %v", got)
	}
	if !d.called("volume", "create", "--label", "forge.app=shop", "forge-shop-staging-files") {
		t.Errorf("volume create: %v", d.callsOf("volume"))
	}
	var given [][]string
	for _, c := range d.runs() {
		if slices.Equal(c[len(c)-3:], []string{"chown", "1500:1500", "/data"}) {
			given = append(given, c)
		}
	}
	wantChown := []string{"run", "--rm", "--runtime=runsc", "--cap-drop", "ALL", "--cap-add", "CHOWN",
		"--security-opt", "no-new-privileges", "--network", "none", "--user", "0:0",
		"-v", "forge-shop-staging-files:/data", "--label", "forge.job=" + jobA, "runtime/python:3.12", "chown", "1500:1500", "/data"}
	if len(given) != 1 || !reflect.DeepEqual(given[0], wantChown) {
		t.Errorf("chown runs = %q, want %q", given, wantChown)
	}
	if !slices.Contains(runNamed(t, d, "forge-shop-staging-api-r1"), "forge-shop-staging-files:/data") {
		t.Errorf("the api has no /data")
	}
	if slices.Contains(runNamed(t, d, "forge-shop-staging-web-r1"), "forge-shop-staging-files:/data") {
		t.Errorf("a static service got /data")
	}
	if res := mustRun(t, r, deployJob(2, withFiles), tarball(t, filepath.Join(dir, "t.tgz"), nil), nil); !res.OK {
		t.Fatalf("release 2 = %+v", res)
	}
	n := 0
	for _, c := range d.runs() {
		if c[len(c)-1] == "/data" {
			n++
		}
	}
	if n != 1 {
		t.Errorf("the files were set up %d times, want once", n)
	}
}

func TestFilesThatCannotBeSetUpAreRemovedAgain(t *testing.T) {
	dir := t.TempDir()
	d := newDockerStandIn()
	d.failing["chown"] = true
	result := mustRun(t, runnerFor(dir, d), deployJob(1, func(p *host.DeployPlan) { p.StorageGB = 1 }),
		tarball(t, filepath.Join(dir, "s.tgz"), nil), nil)
	if result.OK || result.Error != "the app's files could not be set up: FAILED tests/test_auth.py::test_sign_in - 1 failed" ||
		result.Hint != "see the Docker daemon's log" {
		t.Errorf("result = %+v", result)
	}
	if !d.called("volume", "rm", "forge-shop-staging-files") || len(d.volumeNames()) != 0 {
		t.Errorf("the volume stays: %v", d.volumeNames())
	}
}

func TestTheHealthCheckAsksEachServiceOnItsNetwork(t *testing.T) {
	dir := t.TempDir()
	d := newDockerStandIn()
	mustRun(t, runnerFor(dir, d), deployJob(1, nil), tarball(t, filepath.Join(dir, "s.tgz"), nil), nil)
	template := `{{(index .NetworkSettings.Networks "forge-shop-staging").IPAddress}}`
	for _, name := range []string{"forge-shop-staging-api-r1", "forge-shop-staging-web-r1"} {
		if !d.called("inspect", "-f", template, name) {
			t.Errorf("no inspect of %s: %q", name, d.callsOf("inspect"))
		}
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	if want := []string{"http://10.0.0.25:8000/healthz", "http://10.0.0.25:8080/"}; !slices.Equal(d.health, want) {
		t.Errorf("health URLs = %q, want %q", d.health, want)
	}
	for _, wait := range d.healthWait {
		if wait != 120*time.Second {
			t.Errorf("health timeout = %v, want 120 s", wait)
		}
	}
}

func TestNetworksThatCannotBeMadeFailTheRelease(t *testing.T) {
	for _, tc := range []struct{ name, text string }{
		{"forge-build", "the build network could not be made: no address pool left"},
		{"forge-shop-staging", "the app's network could not be made: no address pool left"},
	} {
		dir := t.TempDir()
		d := newDockerStandIn()
		d.hook = func(_ context.Context, args []string) (hostworker.DockerResult, error, bool) {
			if len(args) > 2 && args[0] == "network" && args[1] == "create" && args[len(args)-1] == tc.name {
				return res(1, "", "no address pool left"), nil, true
			}
			return hostworker.DockerResult{}, nil, false
		}
		result := mustRun(t, runnerFor(dir, d), deployJob(1, nil), tarball(t, filepath.Join(dir, "s.tgz"), nil), nil)
		if result.OK || result.Error != tc.text || result.Hint != "see the Docker daemon's log" {
			t.Errorf("%s: result = %+v", tc.name, result)
		}
	}
}
