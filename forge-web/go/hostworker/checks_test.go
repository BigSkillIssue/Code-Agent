package hostworker_test

// The host's own checks of a release (checks.py): the source is unpacked and built with its dev dependencies
// in <data>/checks/<12 hex>, then every service's migrations and tests run against a throwaway PostgreSQL on a
// throwaway internal network. Nothing of it stays, however the job ends.
//
// Ported from tests/test_hostworker.py:
//   - test_a_check_runs_migrations_and_tests_on_a_throwaway_database ->
//     TestACheckRunsMigrationsAndTestsOnAThrowawayDatabase
//   - test_failing_tests_are_a_failed_check_with_their_log -> TestFailingTestsAreAFailedCheckWithTheirLog
// The argv (step_args, build_args), the lengths and a plan without a database follow checks.py. Go is stricter:
// links a build or test plants are not mounted, and the forge.job label (decision 7).

import (
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/BigSkillIssue/Code-Agent/forge-web/go/hostworker"
	"github.com/BigSkillIssue/Code-Agent/forge-web/go/wire/host"
)

// checkPath is checks.py's PATH: also what npm installed.
const checkPath = "PATH=/app/.venv/bin:/app/node_modules/.bin:/usr/local/sbin:/usr/local/bin:/usr/sbin:/usr/bin:/sbin:/bin"

const oneFailed = "FAILED tests/test_auth.py::test_sign_in - 1 failed"

var (
	isBuild = having("forge.role=build")
	isStep  = having("forge.role=check")
)

// checked runs one check of shop in a fresh folder; hook-less unless prepare sets something.
func checked(t *testing.T, prepare func(d *dockerStandIn), change func(*host.DeployPlan)) (host.JobResult, *dockerStandIn, string) {
	t.Helper()
	dir := t.TempDir()
	d := newDockerStandIn()
	if prepare != nil {
		prepare(d)
	}
	result := mustRun(t, runnerFor(dir, d), shopJob(host.Check, 1, change), tarball(t, filepath.Join(dir, "s.tgz"), nil), nil)
	nothingLeft(t, "after a check", d, dir)
	return result, d, dir
}

func TestACheckRunsMigrationsAndTestsOnAThrowawayDatabase(t *testing.T) {
	result, d, dir := checked(t, nil, nil)
	want := []host.CheckState{{Name: "api: migrations", OK: true, Detail: "built"},
		{Name: "api: tests", OK: true, Detail: "built"}, {Name: "web: tests", OK: true, Detail: "built"}}
	if !result.OK || result.Error != "" || !reflect.DeepEqual(result.Checks, want) {
		t.Fatalf("check = %+v, want ok and %+v", result, want)
	}
	if want := "--- api: migrations\nbuilt\n--- api: tests\nbuilt\n--- web: tests\nbuilt"; result.LogTail != want {
		t.Errorf("log = %q, want %q", result.LogTail, want)
	}
	builds := withLabel(d.runs(), "forge.role=build")
	if len(builds) != 2 || !slices.Equal(builds[0][len(builds[0])-3:], []string{"uv", "sync", "--locked"}) {
		t.Fatalf("builds = %q, want two, the api's with the dev dependencies", builds)
	}
	for _, b := range builds {
		if argAfter(b, "--network") != "forge-build" {
			t.Errorf("a build on another network: %q", b)
		}
	}
	if !d.called("network", "create", "--driver", "bridge", "--subnet", "10.89.0.0/24", "forge-build") {
		t.Errorf("the build network was not made: %q", d.callsOf("network"))
	}
	network := onlyInternalNetwork(t, d, "forge-check-")
	if db, _ := envFileOut(t, databaseRun(t, d)); !reflect.DeepEqual(db, inMemoryDatabase(network)) {
		t.Errorf("database =\n%q\nwant\n%q", db, inMemoryDatabase(network))
	}
	var commands [][]string
	for _, s := range withLabel(d.runs(), "forge.role=check") {
		commands = append(commands, s[len(s)-2:])
	}
	if want := [][]string{{"upgrade", "head"}, {"pytest", "-q"}, {"npm", "test"}}; !reflect.DeepEqual(commands, want) {
		t.Errorf("steps = %q, want %q", commands, want)
	}
	removedInOrder(t, d, network)
	if d.hasNetwork("forge-shop-staging") || slices.ContainsFunc(d.callsOf(""), having(shopDB)) {
		t.Errorf("the check touched the app's own network or database")
	}
	if _, err := os.Stat(filepath.Join(dir, "host", "apps")); err == nil {
		t.Errorf("the check wrote into the apps' folders")
	}
}

func TestTheCheckArgvIsBuildArgsAndStepArgs(t *testing.T) {
	_, d, dir := checked(t, nil, nil)
	network := onlyInternalNetwork(t, d, "forge-check-")
	_, dbFile := envFileOut(t, databaseRun(t, d))
	if filepath.Dir(dbFile) != filepath.Join(dir, "host", "tmp") || !hex16Env(filepath.Base(dbFile)) {
		t.Errorf("the database's env file is %s, want <data>/tmp/<16 hex>.env", dbFile)
	}
	d.mu.Lock()
	password := ""
	for _, seen := range d.envSeen {
		for _, line := range lineSet(seen.text) {
			password = strings.TrimPrefix(line, "POSTGRES_PASSWORD=")
			if password != line {
				break
			}
		}
	}
	d.mu.Unlock()
	if len(password) != 22 {
		t.Fatalf("the database's password = %q, want a token_urlsafe(16)", password)
	}
	url := "postgresql://app:" + password + "@10.88.0.2:5432/app" // its address; Python has the container's name

	// The folder is read from the first build: <data>/checks/<12 hex>/server.
	var folder string
	if builds := withLabel(d.runs(), "forge.role=build"); len(builds) > 0 {
		folder = filepath.Dir(strings.TrimSuffix(argAfter(builds[0], "-v"), ":/app"))
	}
	token := filepath.Base(folder)
	if filepath.Dir(folder) != filepath.Join(dir, "host", "checks") || len(token) != 12 || strings.Trim(token, "0123456789abcdef") != "" {
		t.Errorf("the check worked in %s, want <data>/checks/<12 hex>", folder)
	}
	build := func(root, image string, command ...string) []string {
		return cat([]string{"run", "--rm"}, hardenedAs("1500:1500"), []string{"--read-only", "--tmpfs", "/tmp:rw,exec,size=1024m",
			"--network", "forge-build"}, resolvMount(filepath.Join(dir, "host")), []string{"--memory", "2048m", "--cpus", "2",
			"--pids-limit", "1024", "-v", filepath.Join(folder, root) + ":/app", "-w", "/app", "-e", "HOME=/tmp",
			"--label", "forge.app=shop", "--label", "forge.role=build", "--label", jobLabel, image}, command)
	}
	step := func(root, image string, env []string, command ...string) []string {
		args := cat([]string{"run", "--rm"}, hardenedAs("1500:1500"), []string{"--read-only", "--tmpfs", "/tmp:rw,exec,size=1024m",
			"--tmpfs", "/data:rw,size=256m", "--network", network, "--memory", "2048m", "--cpus", "2", "--pids-limit", "1024",
			"-v", filepath.Join(folder, root) + ":/app", "-w", "/app"})
		for _, e := range env {
			args = append(args, "-e", e)
		}
		return cat(args, []string{"--label", "forge.app=shop", "--label", "forge.role=check", "--label", jobLabel, image}, command)
	}
	api := []string{"DATABASE_URL=" + url, "HOME=/tmp", "LOG_LEVEL=info", checkPath, "PORT=8000", "TEST_DATABASE_URL=" + url}
	web := []string{"DATABASE_URL=" + url, "HOME=/tmp", checkPath, "PORT=8080", "TEST_DATABASE_URL=" + url}
	want := [][]string{
		build("server", "runtime/python:3.12", "uv", "sync", "--locked"),
		build("web", "runtime/static:1", "sh", "-c", "npm ci && npm run build"),
		step("server", "runtime/python:3.12", api, "alembic", "upgrade", "head"),
		step("server", "runtime/python:3.12", api, "pytest", "-q"),
		step("web", "runtime/static:1", web, "npm", "test"),
	}
	got := slices.DeleteFunc(d.runs(), having("forge.role=database"))
	if len(got) != len(want) {
		t.Fatalf("runs = %q, want %d", got, len(want))
	}
	for i := range want {
		if !slices.Equal(got[i], want[i]) {
			t.Errorf("run %d =\n%q\nwant\n%q", i, got[i], want[i])
		}
	}
}

func TestFailingTestsAreAFailedCheckWithTheirLog(t *testing.T) {
	result, d, _ := checked(t, func(d *dockerStandIn) { d.failing["pytest"] = true }, nil)
	if result.OK || result.Error != "failed: api: tests" || len(result.Checks) != 3 {
		t.Fatalf("result = %+v", result)
	}
	if c := result.Checks[1]; c.OK || c.Detail != oneFailed || !result.Checks[0].OK || !result.Checks[2].OK {
		t.Errorf("checks = %+v, want only api: tests failed (the others still run)", result.Checks)
	}
	if !strings.Contains(result.LogTail, "--- api: tests\n"+oneFailed) {
		t.Errorf("log = %q", result.LogTail)
	}
	removedInOrder(t, d, onlyInternalNetwork(t, d, "forge-check-"))

	result, _, _ = checked(t, func(d *dockerStandIn) { d.failing["pytest"], d.failing["upgrade"] = true, true }, nil)
	if result.OK || result.Error != "failed: api: migrations, api: tests" {
		t.Errorf("two failures = %+v", result)
	}

	result, d, _ = checked(t, func(d *dockerStandIn) { d.fail["runtime/python:3.12"] = true }, nil)
	want := []host.CheckState{{Name: "api: build", OK: false, Detail: "npm ERR! build failed"}}
	if result.OK || !reflect.DeepEqual(result.Checks, want) || result.Error != "the build of api failed" ||
		result.LogTail != "npm ERR! build failed" {
		t.Errorf("a broken build = %+v", result)
	}
	if runs := d.runs(); len(runs) != 1 {
		t.Errorf("after a broken build docker still ran %q", runs)
	}
}

func TestACheckTakesTheCheckBuildEvenAnEmptyOne(t *testing.T) {
	empty := []string{}
	_, d, _ := checked(t, nil, func(p *host.DeployPlan) { p.Services[0].CheckBuild = &empty })
	builds := withLabel(d.runs(), "forge.role=build")
	if len(builds) != 1 || !slices.Contains(builds[0], "runtime/static:1") {
		t.Errorf("builds = %q, want only web's: an empty check build builds nothing", builds)
	}
}

func TestACheckWithoutADatabaseRunsOnlyTheTests(t *testing.T) {
	result, d, _ := checked(t, nil, func(p *host.DeployPlan) { p.Database = false })
	if !result.OK || len(result.Checks) != 2 || result.Checks[0].Name != "api: tests" || result.Checks[1].Name != "web: tests" {
		t.Fatalf("result = %+v, want the two tests", result)
	}
	if len(withLabel(d.runs(), "forge.role=database")) != 0 {
		t.Errorf("a database for a plan without one")
	}
	for _, s := range withLabel(d.runs(), "forge.role=check") {
		if strings.Contains(strings.Join(s, " "), "DATABASE_URL") {
			t.Errorf("a database URL without a database: %q", s)
		}
	}
	network := onlyInternalNetwork(t, d, "forge-check-")
	if d.indexOf(func(c []string) bool { return slices.Equal(c, []string{"network", "rm", network}) }) < 0 {
		t.Errorf("the network %s was not removed", network)
	}
}

func TestTheChecksOwnSettingsWinAndNoSecretGoesIn(t *testing.T) {
	dir := t.TempDir()
	d := newDockerStandIn()
	job := shopJob(host.Check, 1, func(p *host.DeployPlan) {
		p.Services[0].Env = map[string]string{"PATH": "/evil", "PORT": "1", "HOME": "/root", "DATABASE_URL": "postgresql://prod", "LOG_LEVEL": "info"}
	})
	result := mustRun(t, runnerFor(dir, d), job, tarball(t, filepath.Join(dir, "s.tgz"), nil), map[string]string{"MAPS_KEY": "s3cr3t"})
	if !result.OK {
		t.Fatalf("result = %+v", result)
	}
	neverShown(t, "a check", d, result, "s3cr3t", "MAPS_KEY", "/evil", "postgresql://prod")
	for _, s := range withLabel(d.runs(), "forge.role=check") {
		keys := map[string]int{}
		for i, a := range s {
			if a == "-e" {
				key, _, _ := strings.Cut(s[i+1], "=")
				keys[key]++
			}
		}
		if keys["PATH"] != 1 || keys["PORT"] != 1 || keys["HOME"] != 1 || keys["DATABASE_URL"] != 1 || !slices.Contains(s, checkPath) {
			t.Errorf("env of a step = %v in %q", keys, s)
		}
	}
}

func TestLongOutputsAreCutInCharacters(t *testing.T) {
	long := strings.Repeat("ä", 7000) + "END"
	result, _, _ := checked(t, func(d *dockerStandIn) { d.hook = answers(reply{isStep, res(0, long, "")}) }, nil)
	if len(result.Checks) != 3 {
		t.Fatalf("result = %+v", result)
	}
	for _, c := range result.Checks {
		if want := strings.Repeat("ä", 1497) + "END"; c.Detail != want {
			t.Errorf("%s: the detail has %d characters, want the last 1500", c.Name, len([]rune(c.Detail)))
		}
	}
	part := strings.Repeat("ä", 5997) + "END"
	if want := fmt.Sprintf("--- api: migrations\n%s\n--- api: tests\n%s\n--- web: tests\n%s", part, part, part); result.LogTail != want {
		t.Errorf("the log has %d characters, want the last 6000 of each step", len([]rune(result.LogTail)))
	}

	four := func(p *host.DeployPlan) {
		second := p.Services[0]
		second.Name, second.Port, second.Migrate = "worker", 8001, nil
		p.Services = append(p.Services, second)
	}
	result, _, _ = checked(t, func(d *dockerStandIn) { d.hook = answers(reply{isStep, res(0, long, "")}) }, four)
	if got := []rune(result.LogTail); len(got) != 20_000 || !strings.HasSuffix(result.LogTail, "--- worker: tests\n"+part) {
		t.Errorf("the log has %d characters, want the last 20000", len(got))
	}
	if err := result.Validate(); err != nil {
		t.Errorf("the server would refuse the result: %v", err)
	}
}

func TestACheckThatCannotRunSaysWhy(t *testing.T) {
	result, d, _ := checked(t, func(d *dockerStandIn) { d.fail["postgres:16"] = true }, nil)
	if result.OK || result.Error != "the check's database could not start: npm ERR! build failed" || result.Hint != "see the Docker daemon's log" {
		t.Errorf("without a database: %+v", result)
	}
	if len(withLabel(d.runs(), "forge.role=check")) != 0 {
		t.Errorf("the steps ran without their database")
	}

	dir := t.TempDir()
	d = newDockerStandIn()
	evil := tarball(t, filepath.Join(dir, "evil.tgz"), map[string]string{"../x": "x"})
	result = mustRun(t, runnerFor(dir, d), shopJob(host.Check, 1, nil), evil, nil)
	if result.OK || result.Error != "the source was refused: ../x: leaves the release's folder" || len(d.runs()) != 0 {
		t.Errorf("an evil source: %+v, runs %q", result, d.runs())
	}
	nothingLeft(t, "an evil source", d, dir)

	for want, change := range map[string]func(*host.DeployPlan){
		"the plan names another build network":                     func(p *host.DeployPlan) { p.BuildImageNetwork = "host" },
		"the value of LOG_LEVEL holds a line break or a NUL":       func(p *host.DeployPlan) { p.Services[0].Env["LOG_LEVEL"] = "s3cr3t\nX=1" },
		"the service api has a root or output Docker cannot mount": func(p *host.DeployPlan) { p.Services[0].Root = "server:rw" },
	} {
		result, d, _ := checked(t, nil, change)
		if result.OK || result.Error != want || len(d.runs()) != 0 {
			t.Errorf("result = %+v, want %q and no run; runs %q", result, want, d.runs())
		}
	}
}

// plantWebLink replaces the folder web beside the mounted folder by a link to a folder of the host, as the code
// of a service whose root is "." can.
func plantWebLink(t *testing.T, victim string) func(args []string) {
	return func(args []string) {
		base := strings.TrimSuffix(argAfter(args, "-v"), ":/app")
		web := filepath.Join(base, "web")
		if _, err := os.Stat(web); err != nil {
			t.Errorf("no folder web in %s", base)
			return
		}
		if err := os.RemoveAll(web); err != nil {
			t.Error(err)
		}
		if err := os.Symlink(victim, web); err != nil {
			t.Error(err)
		}
	}
}

func TestALinkACheckPlantsIsNeverMounted(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("making links needs a right on Windows; the host worker runs on Linux")
	}
	api := func(p *host.DeployPlan) { p.Services[0].Root = "." }
	for _, tc := range []struct {
		name  string
		plant func([]string) bool
	}{
		{"in the api's build", having("forge.role=build", "runtime/python:3.12")},
		{"in the api's tests", having("forge.role=check", "pytest")},
	} {
		victim := t.TempDir()
		if err := os.WriteFile(filepath.Join(victim, "keep"), []byte("keep"), 0o600); err != nil {
			t.Fatal(err)
		}
		result, d, _ := checked(t, func(d *dockerStandIn) { d.hook = before(tc.plant, plantWebLink(t, victim)) }, api)
		if result.OK || result.Error != "the service web has a root or output Docker cannot mount" {
			t.Errorf("%s: result = %+v", tc.name, result)
		}
		if runs := d.runs(); len(runs) == 0 || slices.Contains(runs[len(runs)-1], "runtime/static:1") {
			t.Errorf("%s: want the link refused before its mount; runs %q", tc.name, runs)
		}
		if _, err := os.Stat(filepath.Join(victim, "keep")); err != nil {
			t.Errorf("%s: cleaning up followed the link: %v", tc.name, err)
		}
	}
}

func TestEveryPartOfACheckHasItsTimeLimit(t *testing.T) {
	result, d, _ := checked(t, func(d *dockerStandIn) { d.overtime = having("pytest") }, nil)
	if result.OK || result.Error != "failed: api: tests" || len(result.Checks) != 3 || result.Checks[1].Detail != "docker run took longer than 1800s" {
		t.Errorf("tests that take too long = %+v", result)
	}
	for name, match := range map[string]func([]string) bool{"build": isBuild, "step": isStep} {
		if got := d.limitOf(match); got != 1800 {
			t.Errorf("a %s has %d s, want 1800", name, got)
		}
	}
	// The container that outlived its limit is gone before the next step starts.
	gone := d.indexOf(func(c []string) bool {
		return c[0] == "rm" && slices.ContainsFunc(c, func(a string) bool { return strings.HasPrefix(a, "rm-") })
	})
	if next := d.indexOf(having("npm", "test")); gone < 0 || next < gone {
		t.Errorf("rm of the overlong tests is call %d, the next step call %d", gone, next)
	}
	result, _, _ = checked(t, func(d *dockerStandIn) { d.overtime = isBuild }, nil)
	if c := oneCheck(t, "a build that takes too long", result); c.Name != "api: build" || c.Detail != "docker run took longer than 1800s" {
		t.Errorf("a build that takes too long = %+v", result)
	}
}

func TestACancelledCheckLeavesNothing(t *testing.T) {
	for what, at := range map[string]func([]string) bool{
		"during a build":         isBuild,
		"waiting for its db":     having("pg_isready"),
		"during the migrations":  having("forge.role=check", "upgrade"),
		"during the web's tests": having("forge.role=check", "npm"),
	} {
		dir := t.TempDir()
		d := newDockerStandIn()
		cutOff(t, what, runnerFor(dir, d), d, dir, at, shopJob(host.Check, 1, nil), tarball(t, filepath.Join(dir, "s.tgz"), nil), map[string]string{})
	}
}

func TestTwoChecksDoNotShareANetwork(t *testing.T) {
	dir := t.TempDir()
	d := newDockerStandIn()
	r := runnerFor(dir, d)
	source := tarball(t, filepath.Join(dir, "s.tgz"), nil)
	mustRun(t, r, shopJob(host.Check, 1, nil), source, nil)
	mustRun(t, r, shopJob(host.Check, 1, nil), source, nil)
	made := d.internalNetworks()
	if len(made) != 2 || made[0] == made[1] {
		t.Errorf("networks of two checks = %q, want two different ones", made)
	}
}

var _ hostworker.DockerWithStream = (*dockerStandIn)(nil)
