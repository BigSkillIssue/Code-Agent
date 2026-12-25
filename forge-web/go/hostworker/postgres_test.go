package hostworker_test

// One PostgreSQL per app (postgres.py): the password made once, the container, waiting until it is ready,
// the throwaway database of checks and drills, and the dump before a migration (the backup job).
//
// Ported from tests/test_hostworker.py:
//   - test_a_backup_dumps_the_database -> TestABackupDumpsTheDatabase
// The rest follows postgres.py (texts word for word); the forge.job label of the throwaway is decision 7,
// its env file in <data>/tmp the fixed rule of the decisions.

import (
	"context"
	"encoding/json"
	"errors"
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

func backupsOf(t *testing.T, dir string) []string {
	t.Helper()
	entries, _ := os.ReadDir(filepath.Join(dir, "host", "apps", "shop-staging", "backups"))
	var names []string
	for _, e := range entries {
		names = append(names, e.Name())
	}
	return names
}

func TestABackupDumpsTheDatabase(t *testing.T) {
	dir := t.TempDir()
	d := newDockerStandIn()
	r := runnerFor(dir, d)
	nothing := mustRun(t, r, shopJob(host.Backup, 0, nil), "", nil)
	if nothing.OK || nothing.Error != "the app has no database on this host yet" || nothing.Hint != "nothing to back up" {
		t.Errorf("a backup without a database = %+v", nothing)
	}
	mustRun(t, r, deployJob(1, nil), tarball(t, filepath.Join(dir, "s.tgz"), nil), nil)
	backed := mustRun(t, r, shopJob(host.Backup, 0, nil), "", nil)
	if !backed.OK || backed.Release != 1 {
		t.Fatalf("backup = %+v", backed)
	}
	dumps := backupsOf(t, dir)
	if len(dumps) != 1 || !strings.HasSuffix(dumps[0], "-r1.dump") {
		t.Fatalf("backups = %v, want one <unix>-r1.dump", dumps)
	}
	path := filepath.Join(dir, "host", "apps", "shop-staging", "backups", dumps[0])
	if data, err := os.ReadFile(path); err != nil || !strings.HasPrefix(string(data), "PGDMP") {
		t.Errorf("the dump = %q, %v", data, err)
	}
	assertMode(t, path, 0o600)
	if !d.called("exec", shopDB, "pg_dump", "-U", "app", "-d", "app", "-Fc") {
		t.Errorf("no pg_dump: %q", d.callsOf("exec"))
	}
}

func TestABackupKeepsTheNewestFiveDumps(t *testing.T) {
	dir := t.TempDir()
	d := newDockerStandIn()
	r := runnerFor(dir, d)
	mustRun(t, r, deployJob(1, nil), tarball(t, filepath.Join(dir, "s.tgz"), nil), nil)
	backups := filepath.Join(dir, "host", "apps", "shop-staging", "backups")
	if err := os.MkdirAll(backups, 0o700); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"1000-r0.dump", "1001-r0.dump", "1002-r0.dump", "1003-r0.dump", "1004-r0.dump", "1005-r0.dump", "notes.txt"} {
		if err := os.WriteFile(filepath.Join(backups, name), []byte("old"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if res := mustRun(t, r, shopJob(host.Backup, 0, nil), "", nil); !res.OK {
		t.Fatalf("backup = %+v", res)
	}
	got := backupsOf(t, dir)
	if len(got) != 6 || !slices.Equal(got[:4], []string{"1002-r0.dump", "1003-r0.dump", "1004-r0.dump", "1005-r0.dump"}) ||
		!strings.HasSuffix(got[4], "-r1.dump") || got[5] != "notes.txt" {
		t.Errorf("backups = %v, want the newest five dumps by name and notes.txt", got)
	}
}

func TestAFailedDumpLeavesNoFile(t *testing.T) {
	dir := t.TempDir()
	d := newDockerStandIn()
	r := runnerFor(dir, d)
	mustRun(t, r, deployJob(1, nil), tarball(t, filepath.Join(dir, "s.tgz"), nil), nil)
	d.hook = func(_ context.Context, args []string) (hostworker.DockerResult, error, bool) {
		if slices.Contains(args, "pg_dump") {
			return res(1, "", "pg_dump: error: connection refused"), nil, true
		}
		return hostworker.DockerResult{}, nil, false
	}
	result := mustRun(t, r, shopJob(host.Backup, 0, nil), "", nil)
	if result.OK || result.Error != "pg_dump failed: pg_dump: error: connection refused" ||
		result.Hint != "see `docker logs forge-shop-staging-db`" {
		t.Errorf("result = %+v", result)
	}
	if got := backupsOf(t, dir); len(got) != 0 {
		t.Errorf("backups = %v, want none", got)
	}
}

func TestAStoppedDatabaseIsStartedBeforeItsDump(t *testing.T) {
	dir := t.TempDir()
	d := newDockerStandIn()
	r := runnerFor(dir, d)
	mustRun(t, r, deployJob(1, nil), tarball(t, filepath.Join(dir, "s.tgz"), nil), nil)
	d.mu.Lock()
	db, ok := d.containers[shopDB]
	if ok {
		db.running = false
	}
	d.mu.Unlock()
	if !ok {
		t.Fatalf("the release made no database")
	}
	before := len(d.callsOf("")) // the release has already asked pg_isready once
	if res := mustRun(t, r, shopJob(host.Backup, 0, nil), "", nil); !res.OK {
		t.Fatalf("backup = %+v", res)
	}
	calls := d.callsOf("")[before:]
	start := slices.IndexFunc(calls, func(c []string) bool { return slices.Equal(c, []string{"start", shopDB}) })
	ready := slices.IndexFunc(calls, func(c []string) bool {
		return slices.Equal(c, []string{"exec", shopDB, "pg_isready", "-h", "127.0.0.1", "-U", "app", "-d", "app"})
	})
	dump := slices.IndexFunc(calls, func(c []string) bool { return slices.Contains(c, "pg_dump") })
	if start < 0 || ready < start || dump < ready {
		t.Errorf("start %d, pg_isready %d, pg_dump %d: want them in that order", start, ready, dump)
	}
}

func TestWaitReadyGivesUpAfterItsTime(t *testing.T) {
	d := newDockerStandIn()
	d.hook = func(_ context.Context, args []string) (hostworker.DockerResult, error, bool) {
		if slices.Contains(args, "pg_isready") {
			return res(2, "", "no response"), nil, true
		}
		return hostworker.DockerResult{}, nil, false
	}
	began := time.Now()
	err := hostworker.WaitReady(context.Background(), d, "forge-x-db", 1500*time.Millisecond)
	took := time.Since(began)
	var he *hostworker.HostError
	if !errors.As(err, &he) || he.Error() != "the database did not get ready" || he.Hint() != "see `docker logs forge-x-db`" {
		t.Fatalf("WaitReady = %v", err)
	}
	if took < 1400*time.Millisecond || took > 6*time.Second {
		t.Errorf("WaitReady gave up after %v, want about 1.5 s (asking every second)", took)
	}
	asked := d.callsOf("exec")
	if len(asked) < 2 || len(asked) > 4 {
		t.Errorf("pg_isready asked %d times, want 2 or 3 in 1.5 s", len(asked))
	}
	for _, c := range asked {
		if !slices.Equal(c, []string{"exec", "forge-x-db", "pg_isready", "-h", "127.0.0.1", "-U", "app", "-d", "app"}) {
			t.Errorf("asked %q", c)
		}
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := hostworker.WaitReady(ctx, d, "forge-x-db", time.Minute); !errors.Is(err, context.Canceled) {
		t.Errorf("WaitReady after a cancel = %v, want context.Canceled", err)
	}
}

func TestTheThrowawayDatabaseIsInMemoryAndLabelled(t *testing.T) {
	dir := t.TempDir()
	d := newDockerStandIn()
	r := runnerFor(dir, d)
	d.addNetwork("forge-check-abc123", nil, "10.88.7.0/24")
	url, err := r.ThrowawayDatabase(context.Background(), jobA, "forge-check-abc123-db", "forge-check-abc123", "shop",
		[]string{"/work/db.dump:/restore/db.dump:ro"})
	if err != nil {
		t.Fatalf("ThrowawayDatabase = %v", err)
	}
	runs := d.runs()
	if len(runs) != 1 {
		t.Fatalf("runs = %q", runs)
	}
	got, path := envFileOut(t, runs[0])
	want := []string{"run", "-d", "--name", "forge-check-abc123-db", "--runtime=runsc", "--cap-drop", "ALL",
		"--cap-add", "CHOWN", "--cap-add", "DAC_OVERRIDE", "--cap-add", "FOWNER", "--cap-add", "SETGID", "--cap-add", "SETUID",
		"--security-opt", "no-new-privileges", "--restart", "unless-stopped", "--network", "forge-check-abc123",
		"--memory", "512m", "--pids-limit", "256", "--read-only", "--tmpfs", "/tmp", "--tmpfs", "/var/run/postgresql",
		"--tmpfs", "/var/lib/postgresql/data", "-v", "/work/db.dump:/restore/db.dump:ro", "--env-file", "<env-file>",
		"--label", "forge.app=shop", "--label", "forge.role=database", "--label", "forge.job=" + jobA, "postgres:16"}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("throwaway run =\n%q\nwant\n%q", got, want)
	}
	if filepath.Dir(path) != filepath.Join(dir, "host", "tmp") {
		t.Errorf("env file %s, want it in <data>/tmp", path)
	}
	if _, err := os.Stat(path); err == nil {
		t.Errorf("the env file %s is left", path)
	}
	password, ok := strings.CutPrefix(url, "postgresql://app:")
	password, ok2 := strings.CutSuffix(password, "@10.88.7.2:5432/app")
	if !ok || !ok2 || len(password) != 22 || strings.Trim(password, urlSafe) != "" {
		t.Errorf("url = %q, want a token_urlsafe(16) password", url)
	}
	d.mu.Lock()
	var env []string
	if len(d.envSeen) > 0 {
		env = lineSet(d.envSeen[0].text)
	}
	d.mu.Unlock()
	if !slices.Equal(env, []string{"POSTGRES_DB=app", "POSTGRES_PASSWORD=" + password, "POSTGRES_USER=app"}) {
		t.Errorf("the database's env = %q", env)
	}
	if !d.called("exec", "forge-check-abc123-db", "pg_isready", "-h", "127.0.0.1", "-U", "app", "-d", "app") {
		t.Errorf("the throwaway database was not waited for")
	}
	d.fail["postgres:16"] = true
	_, err = r.ThrowawayDatabase(context.Background(), jobA, "forge-check-x-db", "forge-check-x", "shop", nil)
	var he *hostworker.HostError
	if !errors.As(err, &he) || he.Error() != "the check's database could not start: npm ERR! build failed" ||
		he.Hint() != "see the Docker daemon's log" {
		t.Errorf("a throwaway that does not start = %v", err)
	}
}

const urlSafe = "ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789-_"

func TestTheDatabasePasswordIsMadeOnceAndKept(t *testing.T) {
	dir := t.TempDir()
	d := newDockerStandIn()
	mustRun(t, runnerFor(dir, d), deployJob(1, nil), tarball(t, filepath.Join(dir, "s.tgz"), nil), nil)
	raw, err := os.ReadFile(filepath.Join(dir, "host", "apps", "shop-staging", "db.json"))
	if err != nil {
		t.Fatal(err)
	}
	var kept map[string]string
	if err := json.Unmarshal(raw, &kept); err != nil || len(kept["password"]) != 32 || strings.Trim(kept["password"], urlSafe) != "" {
		t.Fatalf("db.json = %s, want {\"password\": token_urlsafe(24)}", raw)
	}
	want := "DATABASE_URL=postgresql://app:" + kept["password"] + "@" + shopDBAddress + ":5432/app\n"
	if !strings.Contains(d.envFile("forge-shop-staging-api-r1"), want) {
		t.Errorf("the api's env has not %q", want)
	}
	d.mu.Lock()
	var dbEnv string
	for _, seen := range d.envSeen {
		if strings.Contains(seen.text, "POSTGRES_PASSWORD=") {
			dbEnv = seen.text
		}
	}
	d.mu.Unlock()
	if got := lineSet(dbEnv); !slices.Equal(got, []string{"POSTGRES_DB=app", "POSTGRES_PASSWORD=" + kept["password"], "POSTGRES_USER=app"}) {
		t.Errorf("the database's env = %q", got)
	}

	// A db.json the Python worker wrote is kept and used.
	other := t.TempDir()
	app := filepath.Join(other, "host", "apps", "shop-staging")
	if err := os.MkdirAll(app, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(app, "db.json"), []byte(`{"password": "pw-from-python"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	d2 := newDockerStandIn()
	mustRun(t, runnerFor(other, d2), deployJob(1, nil), tarball(t, filepath.Join(other, "s.tgz"), nil), nil)
	if !strings.Contains(d2.envFile("forge-shop-staging-api-r1"), "postgresql://app:pw-from-python@") {
		t.Errorf("the Python worker's password was not used: %q", d2.envFile("forge-shop-staging-api-r1"))
	}
}

func TestADatabaseThatDoesNotStartFailsTheRelease(t *testing.T) {
	dir := t.TempDir()
	d := newDockerStandIn()
	d.fail["postgres:16"] = true
	result := mustRun(t, runnerFor(dir, d), deployJob(1, nil), tarball(t, filepath.Join(dir, "s.tgz"), nil), nil)
	if result.OK || result.Error != "the database could not start: npm ERR! build failed" ||
		result.Hint != "see `docker logs` of the database container" {
		t.Errorf("result = %+v", result)
	}
	if left, _ := os.ReadDir(filepath.Join(dir, "host", "tmp")); len(left) != 0 {
		t.Errorf("env files are left: %v", left)
	}
}

func TestAStoppedDatabaseIsStartedNotMadeAgain(t *testing.T) {
	dir := t.TempDir()
	d := newDockerStandIn()
	d.addNetwork("forge-shop-staging", map[string]string{"forge.app": "shop"}, "172.18.0.0/16")
	d.containers[shopDB] = &standInContainer{network: "forge-shop-staging", labels: map[string]string{"forge.app": "shop", "forge.role": "database"}}
	d.order = []string{shopDB}
	if res := mustRun(t, runnerFor(dir, d), deployJob(1, nil), tarball(t, filepath.Join(dir, "s.tgz"), nil), nil); !res.OK {
		t.Fatalf("release = %+v", res)
	}
	if !d.called("start", shopDB) || len(withLabel(d.runs(), "forge.role=database")) != 0 {
		t.Errorf("the stopped database was not started, or made again")
	}
	if !d.called("container", "inspect", "-f", "{{.State.Running}}", shopDB) {
		t.Errorf("no container inspect: %q", d.callsOf("container"))
	}
}

// Half-written dumps of a worker that was killed hold customer data and no job names them again (N2).
func TestHalfWrittenDumpsAreRemoved(t *testing.T) {
	r, _, _ := releasedUpTo(t, 1)
	backups := filepath.Join(r.Folder("shop", host.Staging), "backups")
	part := filepath.Join(backups, ".dump-123.part")
	writeUnder(t, filepath.Join(backups, "1000-r0.dump"), "old")
	writeUnder(t, filepath.Join(backups, "notes.txt"), "keep")
	writeUnder(t, part, "customer data")
	if res := mustRun(t, r, shopJob(host.Backup, 0, nil), "", nil); !res.OK {
		t.Fatalf("backup = %+v", res)
	}
	if got := backupsOf(t, filepath.Dir(r.Data)); len(got) != 3 || got[0] != "1000-r0.dump" || got[2] != "notes.txt" {
		t.Errorf("after a backup: %q, want both dumps and notes.txt", got)
	}
	for name, cleanUp := range map[string]func() error{
		"CleanUp":            func() error { return hostworker.CleanUp(r.Data) },
		"HostRunner.CleanUp": func() error { return hostworker.CleanUpHost(context.Background(), r) },
	} {
		writeUnder(t, part, "customer data")
		if err := cleanUp(); err != nil {
			t.Errorf("%s = %v", name, err)
		}
		if got := backupsOf(t, filepath.Dir(r.Data)); len(got) != 3 || exists(part) {
			t.Errorf("after %s: %q, want both dumps and notes.txt", name, got)
		}
	}
}

func TestABackupLeavesTheDumpAnotherAppIsWriting(t *testing.T) {
	r, d, dir := releasedUpTo(t, 1)
	if res := mustRun(t, r, envJob(host.Release, "shop", host.Production, 1, nil), sourceOf(t, dir, "p"), nil); !res.OK {
		t.Fatalf("production = %+v", res)
	}
	during := 0
	d.setHook(func(_ context.Context, args []string) (hostworker.DockerResult, error, bool) {
		if slices.Contains(args, "pg_dump") && args[1] == "forge-shop-production-db" {
			during++ // production's dump is half written while staging is backed up and pruned
			if res := mustRun(t, r, shopJob(host.Backup, 0, nil), "", nil); !res.OK {
				t.Errorf("staging's backup = %+v", res)
			}
		}
		return pass()
	})
	result := mustRun(t, r, envJob(host.Backup, "shop", host.Production, 0, nil), "", nil)
	dumps, _ := filepath.Glob(filepath.Join(r.Folder("shop", host.Production), "backups", "*-r1.dump"))
	if !result.OK || during != 1 || len(dumps) != 1 {
		t.Errorf("production's backup = %+v, dumps %q", result, dumps)
	}
}
